package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

var (
	// ErrExists is returned when a streamed write targets an existing file
	// and overwrite was not requested.
	ErrExists = errors.New("destination already exists (set overwrite to replace it)")
	// ErrStreamTooLarge is returned when a streamed write passes its size limit.
	ErrStreamTooLarge = errors.New("file exceeds the size limit")
)

// StreamOptions controls WriteStream.
type StreamOptions struct {
	// MaxBytes caps the number of bytes written; more input aborts the write.
	MaxBytes int64
	// Overwrite allows replacing an existing file.
	Overwrite bool
	// Verify, when set, receives the hex SHA-256 of the complete data before
	// the file is put in place; a non-nil error aborts the write.
	Verify func(sum string) error
	// Source tags the change-history entry ("mcp" when empty, or "webui").
	Source string
}

// StreamResult describes a completed streamed write.
type StreamResult struct {
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// CheckWritable validates rel as a destination file for WriteStream (inside
// the root, not sensitive, not a directory, not the root itself) and, unless
// overwrite is set, that nothing exists there yet. It returns the clean
// relative path. Callers use it to fail fast before fetching any data.
func (w *Workspace) CheckWritable(rel string, overwrite bool) (string, error) {
	full, err := w.resolve(rel)
	if err != nil {
		return "", err
	}
	if full == w.Root() {
		return "", ErrIsDir
	}
	if w.scriptWriteBlocked(full) {
		return "", ErrScriptLocked
	}
	info, err := os.Stat(full)
	switch {
	case err == nil && info.IsDir():
		return "", ErrIsDir
	case err == nil && !overwrite:
		return "", ErrExists
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return "", err
	}
	return w.relPath(full), nil
}

// WriteStream copies r into rel atomically: the data goes to a temp file in
// the destination directory, which is renamed into place only after the whole
// stream was read within opts.MaxBytes and passed opts.Verify. On any failure
// the temp file is removed, so no partial file is ever left behind. Content
// length headers are never trusted: the limit is enforced on the bytes read.
func (w *Workspace) WriteStream(rel string, r io.Reader, opts StreamOptions) (StreamResult, error) {
	if opts.MaxBytes <= 0 {
		return StreamResult{}, errors.New("stream size limit must be positive")
	}
	relp, err := w.CheckWritable(rel, opts.Overwrite)
	if err != nil {
		return StreamResult{}, err
	}
	full := filepath.Join(w.Root(), filepath.FromSlash(relp))
	dir := filepath.Dir(full)
	tmpDir := dir
	if opts.Overwrite {
		if tgt, terr := w.writeTarget(full); terr == nil {
			tmpDir = filepath.Dir(tgt)
		}
	}
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return StreamResult{}, err
	}
	tmp, err := os.CreateTemp(tmpDir, ".ngodingmcp-*")
	if err != nil {
		return StreamResult{}, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after a successful rename

	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(r, opts.MaxBytes+1))
	if err != nil {
		tmp.Close()
		return StreamResult{}, err
	}
	if n > opts.MaxBytes {
		tmp.Close()
		return StreamResult{}, fmt.Errorf("%w of %d bytes", ErrStreamTooLarge, opts.MaxBytes)
	}
	if err := tmp.Close(); err != nil {
		return StreamResult{}, err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if opts.Verify != nil {
		if err := opts.Verify(sum); err != nil {
			return StreamResult{}, err
		}
	}
	// Serialize the placement with other mutations (edits, writes) so a
	// concurrent read-modify-write cannot clobber the just-uploaded file.
	w.writeMu.Lock()
	locked := true
	defer func() {
		if locked {
			w.writeMu.Unlock()
		}
	}()
	target := full
	if opts.Overwrite {
		target, err = w.writeTarget(full)
		if err != nil {
			return StreamResult{}, err
		}
	}
	if w.scriptWriteBlocked(full) || w.scriptWriteBlocked(target) {
		return StreamResult{}, ErrScriptLocked
	}
	existed := false
	chmod := os.FileMode(0o644)
	if st, statErr := os.Stat(target); statErr == nil {
		existed = true
		chmod = st.Mode().Perm()
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return StreamResult{}, statErr
	}
	oldData, _ := w.readSnapshotForHistory(target)
	newData, _ := w.readSnapshotForHistory(tmpName)
	if err := os.Chmod(tmpName, chmod); err != nil {
		return StreamResult{}, err
	}
	// Put the file in place atomically. With overwrite off the link(2)
	// fails with EEXIST, closing the race between an earlier existence
	// check and putting the file in place; with overwrite on, rename
	// replaces atomically.
	if !opts.Overwrite {
		if _, err := w.CheckWritable(relp, false); err != nil {
			return StreamResult{}, err
		}
		if err := os.Link(tmpName, full); err != nil {
			if errors.Is(err, os.ErrExist) {
				return StreamResult{}, ErrExists
			}
			return StreamResult{}, err
		}
		// File is already linked in place; defer handles temp cleanup.
		_ = os.Remove(tmpName)
	} else {
		if _, err := w.CheckWritable(relp, true); err != nil {
			return StreamResult{}, err
		}
		if err := os.Rename(tmpName, target); err != nil {
			return StreamResult{}, err
		}
	}
	locked = false
	w.writeMu.Unlock()
	source := strings.TrimSpace(opts.Source)
	if source == "" {
		source = "mcp"
	}
	op := "create"
	if existed {
		op = "edit"
	}
	w.recordFileDiff(source, op, relp, "", oldData, newData)
	w.hub.notify("write", relp, "")
	return StreamResult{Path: relp, Bytes: n, SHA256: sum}, nil
}
