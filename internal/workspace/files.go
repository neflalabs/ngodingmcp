package workspace

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Entry describes a file or directory.
type Entry struct {
	Name           string `json:"name"`
	Path           string `json:"path"`
	IsDir          bool   `json:"isDir"`
	Size           int64  `json:"size"`
	FileCount      int    `json:"fileCount,omitempty"`
	StatsTruncated bool   `json:"statsTruncated,omitempty"`
}

// DirStats sums file sizes and counts regular files inside rel, skipping
// blocked paths. Traversal stops once maxFiles is reached (when maxFiles > 0)
// and sets truncated=true so large trees stay responsive.
func (w *Workspace) DirStats(rel string, maxFiles int) (size int64, files int, truncated bool) {
	full, err := w.resolve(rel)
	if err != nil {
		return 0, 0, false
	}
	_ = filepath.WalkDir(full, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if p == full {
			return nil
		}
		if skip, err := w.skipBlocked(full, p, d); skip {
			return err
		}
		if skipHeavy(full, p, d) {
			return filepath.SkipDir
		}
		if d.IsDir() {
			return nil
		}
		if !w.walkFileSafe(p, d) {
			return nil
		}
		if maxFiles > 0 && files >= maxFiles {
			truncated = true
			return filepath.SkipAll
		}
		files++
		if d.Type()&fs.ModeSymlink != 0 {
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
				size += fi.Size()
			}
		} else if di, err := d.Info(); err == nil {
			size += di.Size()
		}
		return nil
	})
	return size, files, truncated
}

const (
	// MaxListEntries is the hard cap for one listing.
	MaxListEntries = 2000
	// DefaultRecursiveListEntries keeps a recursive walk (or a depth-limited
	// one) small unless the caller asks for more.
	DefaultRecursiveListEntries = 300
)

// ListOptions tunes ListFilesWithOptions.
type ListOptions struct {
	Recursive  bool
	Depth      int // levels below rel; 0 means no depth limit
	MaxEntries int // 0 means the mode default, capped at MaxListEntries
}

// EntryLimit returns the effective entry cap for the options. Zero means no
// cap: a flat listing keeps its historical unlimited behavior, while a
// recursive walk defaults to DefaultRecursiveListEntries.
func (o ListOptions) EntryLimit() int {
	limit := o.MaxEntries
	if limit <= 0 {
		if !o.Recursive && o.Depth <= 0 {
			return 0
		}
		limit = DefaultRecursiveListEntries
	}
	if limit > MaxListEntries {
		limit = MaxListEntries
	}
	return limit
}

// ListFiles lists entries in rel. If recursive, it walks the whole subtree.
// Recursive listings are capped at MaxListEntries entries (dependency and
// build-cache directories are skipped; point path directly at one to list it)
// and report truncated when that cap is hit.
func (w *Workspace) ListFiles(rel string, recursive bool) ([]Entry, bool, error) {
	// Preserve the historical behavior for callers that do not opt into the
	// token-oriented defaults used by the MCP tool: recursive listings keep
	// the 2000-entry cap, flat listings stay unlimited.
	opts := ListOptions{Recursive: recursive}
	if recursive {
		opts.MaxEntries = MaxListEntries
	}
	return w.ListFilesWithOptions(rel, opts)
}

// ListFilesWithOptions is ListFiles with a depth limit and a configurable
// entry cap. A positive Depth implies a recursive walk and limits how many
// levels below rel are listed. Dependency and build-cache directories are
// still skipped unless rel points at one directly.
func (w *Workspace) ListFilesWithOptions(rel string, o ListOptions) ([]Entry, bool, error) {
	full, err := w.resolve(rel)
	if err != nil {
		return nil, false, err
	}
	info, err := os.Stat(full)
	if err != nil {
		return nil, false, err
	}
	if !info.IsDir() {
		return nil, false, ErrNotDir
	}
	limit := o.EntryLimit()
	recursive := o.Recursive || o.Depth > 0
	var entries []Entry
	var truncated bool
	if recursive {
		err = filepath.WalkDir(full, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if skip, err := w.skipBlocked(full, p, d); skip {
				return err
			}
			if skipHeavy(full, p, d) {
				return filepath.SkipDir
			}
			if p == full {
				return nil
			}
			if o.Depth > 0 {
				relp, err := filepath.Rel(full, p)
				if err != nil || listDepth(relp) > o.Depth {
					if d.IsDir() {
						return filepath.SkipDir
					}
					return nil
				}
			}
			if limit > 0 && len(entries) >= limit {
				truncated = true
				return filepath.SkipAll
			}
			if !d.IsDir() && !w.walkFileSafe(p, d) {
				return nil // symlink escaping the root (or broken link)
			}
			isDir := d.IsDir()
			var size int64
			if d.Type()&fs.ModeSymlink != 0 {
				if fi, err := os.Stat(p); err == nil {
					isDir = fi.IsDir()
					size = fi.Size()
				}
			} else if di, err := d.Info(); err == nil {
				size = di.Size()
			} else {
				return nil // skip unreadable entries instead of aborting the walk
			}
			entries = append(entries, Entry{
				Name:  d.Name(),
				Path:  w.relPath(p),
				IsDir: isDir,
				Size:  size,
			})
			return nil
		})
		if err != nil {
			return nil, false, err
		}
	} else {
		des, err := os.ReadDir(full)
		if err != nil {
			return nil, false, err
		}
		for _, d := range des {
			p := filepath.Join(full, d.Name())
			if skip, _ := w.skipBlocked(full, p, d); skip {
				continue
			}
			if !d.IsDir() && !w.walkFileSafe(p, d) {
				continue
			}
			if limit > 0 && len(entries) >= limit {
				truncated = true
				break
			}
			isDir := d.IsDir()
			var size int64
			if d.Type()&fs.ModeSymlink != 0 {
				if fi, err := os.Stat(p); err == nil {
					isDir = fi.IsDir()
					size = fi.Size()
				}
			} else if di, err := d.Info(); err == nil {
				size = di.Size()
			} else {
				continue
			}
			entries = append(entries, Entry{
				Name:  d.Name(),
				Path:  w.relPath(p),
				IsDir: isDir,
				Size:  size,
			})
		}
	}
	sortEntries(entries)
	return entries, truncated, nil
}

// sortEntries orders directories first, then case-insensitive name. Lowercase
// keys are precomputed once so large listings do not allocate per comparison.
func sortEntries(entries []Entry) {
	type keyed struct {
		entry Entry
		key   string
	}
	keys := make([]keyed, len(entries))
	for i, e := range entries {
		keys[i] = keyed{entry: e, key: strings.ToLower(e.Name)}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].entry.IsDir != keys[j].entry.IsDir {
			return keys[i].entry.IsDir
		}
		return keys[i].key < keys[j].key
	})
	for i := range keys {
		entries[i] = keys[i].entry
	}
}

// listDepth is the number of path segments in rel, where the direct children
// of the listing root are depth 1.
func listDepth(rel string) int {
	rel = filepath.ToSlash(rel)
	if rel == "." || rel == "" {
		return 0
	}
	return strings.Count(rel, "/") + 1
}

// Info describes a path.
type Info struct {
	Path    string    `json:"path"`
	IsDir   bool      `json:"isDir"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"modTime"`
	Lines   int       `json:"lines"`
}

// Stat returns metadata about rel.
func (w *Workspace) Stat(rel string) (Info, error) {
	full, err := w.resolve(rel)
	if err != nil {
		return Info{}, err
	}
	info, err := os.Stat(full)
	if err != nil {
		return Info{}, err
	}
	out := Info{
		Path:    w.relPath(full),
		IsDir:   info.IsDir(),
		Size:    info.Size(),
		ModTime: info.ModTime(),
	}
	if !info.IsDir() {
		if data, _, put, ok := w.readForBulkPooled(full); ok {
			if !looksBinary(data) {
				out.Lines = countLinesBytes(data)
			}
			if put != nil {
				put()
			}
		}
	}
	return out, nil
}

// Mkdir creates a directory (and parents) inside the workspace.
func (w *Workspace) Mkdir(rel string) (string, error) {
	return w.MkdirFrom("mcp", rel)
}

// MkdirFrom is Mkdir tagged with a mutation source ("mcp" or "webui").
func (w *Workspace) MkdirFrom(source, rel string) (string, error) {
	full, err := w.resolve(rel)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(full, 0o755); err != nil {
		return "", err
	}
	relp := w.relPath(full)
	w.recordMetaChange(source, "mkdir", relp, "")
	w.hub.notify("mkdir", relp, "")
	return relp, nil
}

// Rename moves from to to inside the workspace. An existing destination is
// never overwritten, and the destination parent is created only after the
// source is known to exist.
func (w *Workspace) Rename(from, to string) (string, error) {
	return w.RenameFrom("mcp", from, to)
}

// RenameFrom is Rename tagged with a mutation source ("mcp" or "webui").
func (w *Workspace) RenameFrom(source, from, to string) (string, error) {
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	return w.renameFromLocked(source, from, to)
}

// RenameIfHash validates expected on from and renames from to to under writeMu.
func (w *Workspace) RenameIfHash(from, to, expected string) (string, error) {
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	if err := w.CheckHash(from, expected); err != nil {
		return "", err
	}
	return w.renameFromLocked("mcp", from, to)
}

func (w *Workspace) renameFromLocked(source, from, to string) (string, error) {
	src, err := w.resolve(from)
	if err != nil {
		return "", err
	}
	dst, err := w.resolve(to)
	if err != nil {
		return "", err
	}
	srcInfo, err := os.Lstat(src)
	if err != nil {
		return "", err
	}
	fromRel := w.relPath(src)
	if w.scriptWriteBlocked(src) || w.scriptWriteBlocked(dst) {
		return "", ErrScriptLocked
	}
	if srcInfo.IsDir() {
		if err := w.checkNoLockedScriptInside(src); err != nil {
			return "", err
		}
	}
	if _, err := os.Lstat(dst); err == nil {
		return "", ErrRenameExists
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	// ponytail: check-then-rename is not atomic. A concurrent creator can
	// still slip between Lstat and Rename; RENAME_NOREPLACE would close that
	// race but needs x/sys (a new dependency).
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	if err := os.Rename(src, dst); err != nil {
		return "", err
	}
	toRel := w.relPath(dst)
	op := classifyMoveOp(fromRel, toRel)
	w.recordMetaChange(source, op, toRel, fromRel)
	w.hub.notify(op, toRel, fromRel)
	return toRel, nil
}

// classifyMoveOp returns "rename" when only the basename changed inside the
// same directory, or "move" when the parent directory changed.
func classifyMoveOp(fromRel, toRel string) string {
	if path.Dir(fromRel) == path.Dir(toRel) {
		return "rename"
	}
	return "move"
}

// Copy duplicates a file or directory inside the workspace without overwriting
// an existing destination.
func (w *Workspace) Copy(from, to string) (string, error) {
	return w.CopyFrom("mcp", from, to)
}

// CopyFrom is Copy tagged with a mutation source ("mcp" or "webui").
func (w *Workspace) CopyFrom(source, from, to string) (string, error) {
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	src, err := w.resolve(from)
	if err != nil {
		return "", err
	}
	dst, err := w.resolve(to)
	if err != nil {
		return "", err
	}
	if w.scriptWriteBlocked(dst) {
		return "", ErrScriptLocked
	}
	srcInfo, err := os.Lstat(src)
	if err != nil {
		return "", err
	}
	if !srcInfo.Mode().IsRegular() && !srcInfo.IsDir() {
		return "", ErrSpecialFile
	}
	fromRel := w.relPath(src)
	if _, err := os.Lstat(dst); err == nil {
		return "", ErrRenameExists
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if srcInfo.IsDir() {
		if dst == src || strings.HasPrefix(dst, src+string(os.PathSeparator)) {
			return "", errors.New("cannot copy a directory into itself")
		}
		if err := w.checkNoSensitiveInside(src); err != nil {
			return "", err
		}
		if err := w.copyDirLocked(src, dst, srcInfo.Mode().Perm()); err != nil {
			return "", err
		}
		toRel := w.relPath(dst)
		w.recordMetaChange(source, "copy", toRel, fromRel)
		w.hub.notify("copy", toRel, fromRel)
		return toRel, nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	if err := copyRegularFile(src, dst, srcInfo.Mode().Perm()); err != nil {
		return "", err
	}
	toRel := w.relPath(dst)
	if data, ok := w.readSnapshotForHistory(dst); ok {
		w.recordFileDiff(source, "copy", toRel, fromRel, nil, data)
	} else {
		w.recordMetaChange(source, "copy", toRel, fromRel)
	}
	w.hub.notify("copy", toRel, fromRel)
	return toRel, nil
}

func (w *Workspace) copyDirLocked(src, dst string, rootPerm fs.FileMode) error {
	if err := os.MkdirAll(dst, rootPerm|0o700); err != nil {
		return err
	}
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if p == src {
			return nil
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if w.scriptWriteBlocked(target) {
			return ErrScriptLocked
		}
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if info.IsDir() {
			return os.MkdirAll(target, info.Mode().Perm()|0o700)
		}
		if !info.Mode().IsRegular() {
			return nil // skip symlinks and special files
		}
		return copyRegularFile(p, target, info.Mode().Perm())
	})
}

func copyRegularFile(src, dst string, perm fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".copy-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := io.Copy(tmp, in); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// Delete removes a file or directory. If recursive is true and rel is a directory,
// the entire subtree is removed. The workspace root itself can never be deleted.
func (w *Workspace) Delete(rel string, recursive ...bool) error {
	return w.DeleteFrom("mcp", rel, recursive...)
}

// DeleteFrom is Delete tagged with a mutation source ("mcp" or "webui").
func (w *Workspace) DeleteFrom(source, rel string, recursive ...bool) error {
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	return w.deleteFromLocked(source, rel, recursive...)
}

// DeleteIfHash validates expected and deletes rel under the workspace write
// lock so the precondition cannot be bypassed by a concurrent writer.
func (w *Workspace) DeleteIfHash(rel string, recursive bool, expected string) error {
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	if err := w.CheckHash(rel, expected); err != nil {
		return err
	}
	return w.deleteFromLocked("mcp", rel, recursive)
}

func (w *Workspace) deleteFromLocked(source, rel string, recursive ...bool) error {
	full, err := w.resolve(rel)
	if err != nil {
		return err
	}
	if full == w.Root() {
		return errors.New("refusing to delete the workspace root")
	}
	relp := w.relPath(full)
	if w.scriptWriteBlocked(full) {
		return ErrScriptLocked
	}
	if len(recursive) > 0 && recursive[0] {
		if err := w.checkNoSensitiveInside(full); err != nil {
			return err
		}
		if err := w.checkNoLockedScriptInside(full); err != nil {
			return err
		}
		oldData, hadFile := w.readSnapshotForHistory(full)
		if err := os.RemoveAll(full); err != nil {
			return err
		}
		if hadFile {
			w.recordFileDiff(source, "delete", relp, "", oldData, nil)
		} else {
			w.recordMetaChange(source, "delete", relp, "")
		}
		w.hub.notify("delete", relp, "")
		return nil
	}
	oldData, hadFile := w.readSnapshotForHistory(full)
	if err := os.Remove(full); err != nil {
		return err
	}
	if hadFile {
		w.recordFileDiff(source, "delete", relp, "", oldData, nil)
	} else {
		w.recordMetaChange(source, "delete", relp, "")
	}
	w.hub.notify("delete", relp, "")
	return nil
}

// checkNoSensitiveInside refuses to touch a directory tree that contains a
// blocked entry, so a recursive delete cannot wipe a .git or .env by accident.
func (w *Workspace) checkNoSensitiveInside(full string) error {
	if w.AllowSensitive() {
		return nil
	}
	info, err := os.Lstat(full)
	if err != nil || !info.IsDir() {
		return nil
	}
	found := errors.New("found")
	err = filepath.WalkDir(full, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if p != full && w.blocked(p) {
			return found
		}
		return nil
	})
	if errors.Is(err, found) {
		return fmt.Errorf("%w: directory contains a protected entry", ErrSensitive)
	}
	return err
}
