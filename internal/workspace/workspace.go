// Package workspace provides sandboxed, safe file operations inside a root
// directory. Every path accepted by this package is relative to the workspace
// root and is validated so it cannot escape the root (including via symlinks).
package workspace

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"ngodingmcp/internal/changehistory"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
)

var (
	// ErrOutsideRoot is returned when a path would escape the workspace root.
	ErrOutsideRoot = errors.New("path is outside the workspace root")
	// ErrIsDir is returned when a file operation targets a directory.
	ErrIsDir = errors.New("path is a directory")
	// ErrSpecialFile is returned for FIFOs, devices and sockets: opening them
	// as files can block forever and a rename would silently replace them.
	ErrSpecialFile = errors.New("special files are not supported")
	// ErrRenameExists is returned when a move would overwrite an existing path.
	ErrRenameExists = errors.New("destination already exists; refusing to overwrite")
	// ErrNotDir is returned when a directory operation targets a file.
	ErrNotDir = errors.New("path is not a directory")
	// ErrTooLarge is returned when a file exceeds the maximum readable size.
	ErrTooLarge = errors.New("file is too large to read")
	// ErrBinary is returned when a file looks binary.
	ErrBinary = errors.New("file appears to be binary")
)

// Workspace is a sandboxed root directory. The root and its settings can be
// switched at runtime (see switch.go); callers that need one consistent root
// for a whole operation hold the workspace with Hold.
type Workspace struct {
	st atomic.Pointer[state]
	// gate is held for reading by every tool call or API request (Hold) and
	// for writing while the workspace is switched (Switch).
	gate sync.RWMutex
	// writeMu serializes whole-file writes and read-modify-write operations,
	// so concurrent edits on one file cannot overwrite each other.
	// ponytail: process-local only; add expected_hash to edit tools when
	// clients need stale detection across separate read/edit calls.
	writeMu sync.Mutex
	hub     changeHub
	idx     workspaceIndex
	history atomic.Pointer[changehistory.Buffer]
}

// state is the immutable root and settings of one workspace. A switch
// replaces the whole value.
type state struct {
	root    string
	maxRead int64
	// allowSensitive disables the sensitive-path guard (see sensitive.go).
	allowSensitive bool
	// lockScripts blocks mutations to build manifests, Makefiles, and hook dirs.
	lockScripts bool
}

// New creates (if needed) and returns a Workspace rooted at root.
func New(root string, maxRead int64) (*Workspace, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve root: %w", err)
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return nil, fmt.Errorf("create root: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, fmt.Errorf("resolve root symlinks: %w", err)
	}
	w := &Workspace{}
	w.st.Store(&state{root: resolved, maxRead: normalizeMaxRead(maxRead)})
	return w, nil
}

// DefaultMaxRead is the per-file limit used when none is given.
const DefaultMaxRead int64 = 2 << 20

func normalizeMaxRead(n int64) int64 {
	if n <= 0 {
		return DefaultMaxRead
	}
	return n
}

// Root returns the absolute, symlink-resolved workspace root.
func (w *Workspace) Root() string { return w.st.Load().root }

// MaxRead returns the maximum readable file size in bytes.
func (w *Workspace) MaxRead() int64 { return w.st.Load().maxRead }

// relPath converts an absolute path into a slash-separated path relative to
// the workspace root.
func (w *Workspace) relPath(full string) string {
	rel, err := filepath.Rel(w.Root(), full)
	if err != nil || rel == "." {
		return ""
	}
	return filepath.ToSlash(rel)
}

func isOutside(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return true
	}
	return rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// resolve validates rel and returns the absolute path inside the root.
func (w *Workspace) resolve(rel string) (string, error) {
	rel = strings.TrimSpace(strings.ReplaceAll(rel, "\\", "/"))
	rel = strings.TrimPrefix(rel, "/")
	if rel == "" {
		rel = "."
	}
	full := filepath.Join(w.Root(), filepath.FromSlash(path.Clean(rel)))
	if isOutside(w.Root(), full) {
		return "", ErrOutsideRoot
	}
	// Lexical checks are not enough: a symlink inside the workspace may point
	// outside it. Resolve the deepest existing ancestor and re-check.
	if err := w.checkSymlinkEscape(full); err != nil {
		return "", err
	}
	if w.blocked(full) {
		return "", ErrSensitive
	}
	// A path whose resolved target is itself sensitive (e.g. `link.txt ->
	// .env`) must be refused the same way the target would be. Paths inside
	// a symlinked sensitive directory are covered by checkSymlinkEscape.
	if resolved, err := filepath.EvalSymlinks(full); err == nil && resolved != full {
		if w.blocked(resolved) {
			return "", ErrSensitive
		}
	}
	// Stat follows symlinks, so `link -> pipe` is refused too. Opening a
	// FIFO for reading waits forever without a writer, and writing through
	// it would silently replace the pipe with a regular file.
	if info, err := os.Stat(full); err == nil && !info.IsDir() && !info.Mode().IsRegular() {
		return "", ErrSpecialFile
	}
	return full, nil
}

// ResolveFile validates rel and returns its absolute path and clean relative
// path, refusing directories and sensitive/special files.
func (w *Workspace) ResolveFile(rel string) (string, string, error) {
	full, err := w.resolve(rel)
	if err != nil {
		return "", "", err
	}
	info, err := os.Stat(full)
	if err != nil {
		return "", "", err
	}
	if info.IsDir() {
		return "", "", ErrIsDir
	}
	return full, w.relPath(full), nil
}

// writeTarget returns the real path a file write must land on. A symlink as
// the final component has to be followed: renaming over it would replace the
// link instead of updating the file it points at. resolve has already checked
// the link target for escapes and sensitive paths.
func (w *Workspace) writeTarget(full string) (string, error) {
	info, err := os.Lstat(full)
	if errors.Is(err, os.ErrNotExist) {
		return full, nil
	}
	if err != nil {
		return "", err
	}
	if info.Mode()&fs.ModeSymlink == 0 {
		return full, nil
	}
	target, err := filepath.EvalSymlinks(full)
	if err != nil {
		return "", fmt.Errorf("resolve symlink: %w", err)
	}
	if isOutside(w.Root(), target) {
		return "", ErrOutsideRoot
	}
	return target, nil
}

// CleanPath validates rel exactly like every file operation does (inside the
// root, no symlink escape, not sensitive) and returns it as a clean,
// slash-separated path relative to the root ("." for the root itself).
func (w *Workspace) CleanPath(rel string) (string, error) {
	full, err := w.resolve(rel)
	if err != nil {
		return "", err
	}
	if r := w.relPath(full); r != "" {
		return r, nil
	}
	return ".", nil
}

// skipBlocked is shared by the directory walkers: it hides sensitive entries
// below base and reports whether the walker should stop at p.
// walkFileSafe reports whether a WalkDir entry may be read without escaping
// the workspace. Entries that are not symlinks are always fine; symlinks
// are accepted only when their target resolves inside the root, so a
// workspace cannot smuggle host files (.ssh, config files, …) into reads or
// rewrites. Broken, unresolvable links are refused, as are targets that are
// themselves sensitive (a symlink to `.env` leaks it by any other name).
func (w *Workspace) walkFileSafe(p string, d fs.DirEntry) bool {
	if d.Type()&fs.ModeSymlink == 0 {
		return true
	}
	target, err := filepath.EvalSymlinks(p)
	if err != nil {
		return false
	}
	if w.blocked(target) {
		return false
	}
	rel, err := filepath.Rel(w.Root(), target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (w *Workspace) skipBlocked(base, p string, d fs.DirEntry) (bool, error) {
	if p == base || !w.blocked(p) {
		return false, nil
	}
	if d.IsDir() {
		return true, filepath.SkipDir
	}
	return true, nil
}

// heavyDirs are dependency and build-cache directories that are skipped by the
// bulk walkers (search, search_and_replace, stats, count_tokens). They hold
// third-party or generated files that dominate walk time and drown out project
// code. The names are unambiguous on purpose: ordinary source folders such as
// build/, dist/ or vendor/ are NOT skipped. Pointing a walker directly at one
// of these directories (path=node_modules/foo) still works, because the walk
// root itself is never skipped. Names are matched case-sensitively; on
// case-insensitive filesystems (macOS, Windows) e.g. ".CACHE" is not skipped.
// Note: skipping is silent by design and is independent of --allow-sensitive;
// it is a performance guard, not a security boundary.
var heavyDirs = map[string]struct{}{
	"node_modules":     {},
	"bower_components": {},
	".next":            {},
	".nuxt":            {},
	".svelte-kit":      {},
	".turbo":           {},
	".cache":           {},
	".venv":            {},
	"__pycache__":      {},
}

// skipHeavy reports whether the walker should skip the directory d below base.
func skipHeavy(base, p string, d fs.DirEntry) bool {
	if p == base || !d.IsDir() {
		return false
	}
	_, heavy := heavyDirs[d.Name()]
	return heavy
}

func (w *Workspace) checkSymlinkEscape(full string) error {
	p := full
	for {
		if _, err := os.Lstat(p); err == nil {
			resolved, err := filepath.EvalSymlinks(p)
			if err != nil {
				return fmt.Errorf("resolve symlinks: %w", err)
			}
			if isOutside(w.Root(), resolved) {
				return ErrOutsideRoot
			}
			// The deepest existing ancestor is a symlink: its target is the
			// real parent of the requested path. A symlink into a sensitive
			// directory (e.g. notes -> .ssh) must be treated as sensitive
			// even when the requested file itself does not exist yet.
			if resolved != p && w.blocked(resolved) {
				return ErrSensitive
			}
			return nil
		}
		parent := filepath.Dir(p)
		if parent == p {
			return nil
		}
		p = parent
	}
}

func countLines(s string) int {
	if s == "" {
		return 0
	}
	n := strings.Count(s, "\n")
	if !strings.HasSuffix(s, "\n") {
		n++
	}
	return n
}

func countLinesBytes(data []byte) int {
	if len(data) == 0 {
		return 0
	}
	n := bytes.Count(data, []byte{'\n'})
	if data[len(data)-1] != '\n' {
		n++
	}
	return n
}

// lineStartOffset returns the byte offset where the given 1-based line starts,
// or -1 if the line does not exist.
func lineStartOffset(content string, line int) int {
	if line <= 1 {
		return 0
	}
	cur := 1
	for i := 0; i < len(content); i++ {
		if content[i] == '\n' {
			cur++
			if cur == line {
				return i + 1
			}
		}
	}
	return -1
}

func looksBinary(data []byte) bool {
	probe := data
	if len(probe) > 8192 {
		probe = probe[:8192]
	}
	return changehistory.IsBinary(probe)
}

// OpenRead resolves rel safely inside the workspace (blocking traversal and
// symlink escapes) and opens it for reading only if it is a regular file.
func (w *Workspace) OpenRead(rel string) (*os.File, os.FileInfo, error) {
	full, err := w.resolve(rel)
	if err != nil {
		return nil, nil, err
	}
	f, err := os.Open(full)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, nil, errors.New("source path must be a regular file")
	}
	return f, info, nil
}

func (w *Workspace) readAll(rel string) (string, string, error) {
	full, data, err := w.readAllBytes(rel)
	if err != nil {
		return "", "", err
	}
	return full, string(data), nil
}

func (w *Workspace) readAllBytes(rel string) (string, []byte, error) {
	full, err := w.resolve(rel)
	if err != nil {
		return "", nil, err
	}
	info, err := os.Stat(full)
	if err != nil {
		return "", nil, err
	}
	if info.IsDir() {
		return "", nil, ErrIsDir
	}
	// Enforce the limit while reading: the file may have grown (or been
	// swapped for a bigger one) since the Stat above.
	f, err := os.Open(full)
	if err != nil {
		return "", nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return "", nil, err
	}
	if fi.IsDir() {
		_ = f.Close()
		return "", nil, ErrIsDir
	}
	if !fi.Mode().IsRegular() {
		_ = f.Close()
		return "", nil, errors.New("source path must be a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, w.MaxRead()+1))
	_ = f.Close()
	if err != nil {
		return "", nil, err
	}
	if int64(len(data)) > w.MaxRead() {
		return "", nil, fmt.Errorf("%w: file exceeds limit %d bytes", ErrTooLarge, w.MaxRead())
	}
	if looksBinary(data) {
		return "", nil, ErrBinary
	}
	return full, data, nil
}
