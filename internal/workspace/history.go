package workspace

import (
	"errors"
	"io"
	"ngodingmcp/internal/changehistory"
	"os"
)

// SetChangeHistory attaches an optional change history buffer that records
// workspace mutations (create, edit, delete, rename, mkdir) with compact diffs.
func (w *Workspace) SetChangeHistory(h *changehistory.Buffer) {
	w.history.Store(h)
}

// ChangeHistory returns the attached change history buffer, or nil if unset.
func (w *Workspace) ChangeHistory() *changehistory.Buffer {
	return w.history.Load()
}

// readSnapshotForHistory reads up to MaxSnapshotBytes+1 bytes from target for
// before/after diffing. Missing files or directories return (nil, false).
func (w *Workspace) readSnapshotForHistory(target string) ([]byte, bool) {
	if w.history.Load() == nil {
		return nil, false
	}
	if w.blocked(target) {
		return nil, false
	}
	f, err := os.Open(target)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, changehistory.MaxSnapshotBytes+1))
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, false
	}
	return data, true
}

func (w *Workspace) recordFileDiff(source, op, relPath, oldPath string, oldData, newData []byte) {
	h := w.history.Load()
	if h == nil {
		return
	}
	var diffOld, diffNew string
	switch op {
	case "create":
		diffNew = relPath
	case "delete":
		diffOld = relPath
	default:
		diffOld = relPath
		diffNew = relPath
	}
		res := changehistory.ComputeDiffWithMeta(diffOld, diffNew, oldData, newData)
		// Skip recording no-op edits where nothing actually changed.
		if op == "edit" && res.Diff == "" && !res.Truncated && !res.Binary {
			return
		}
		h.Record(changehistory.Change{
			Op:        op,
			Source:    source,
			Path:      relPath,
			OldPath:   oldPath,
			Added:     res.Added,
			Removed:   res.Removed,
			Diff:      res.Diff,
			Binary:    res.Binary,
		})
	}
func (w *Workspace) recordMetaChange(source, op, relPath, oldPath string) {
	h := w.history.Load()
	if h == nil {
		return
	}
	h.Record(changehistory.Change{
		Op:      op,
		Source:  source,
		Path:    relPath,
		OldPath: oldPath,
	})
}
