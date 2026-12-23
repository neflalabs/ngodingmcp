package workspace

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"ngodingmcp/internal/changehistory"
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
	h.RecordWithSnapshot(changehistory.Change{
		Op:      op,
		Source:  source,
		Path:    relPath,
		OldPath: oldPath,
		Added:   res.Added,
		Removed: res.Removed,
		Diff:    res.Diff,
		Binary:  res.Binary,
	}, oldData)
}

// UndoResult describes the outcome of UndoFile.
type UndoResult struct {
	Path     string `json:"path"`
	ChangeID string `json:"change_id"`
	Op       string `json:"op"`
	Hash     string `json:"hash,omitempty"`
}

// ListHistory returns recent change history entries, optionally filtered by rel path.
func (w *Workspace) ListHistory(rel string, limit int) ([]changehistory.Change, error) {
	h := w.history.Load()
	if h == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = 20
	}
	var cleanRel string
	if rel != "" && rel != "." {
		full, err := w.resolve(rel)
		if err != nil {
			return nil, err
		}
		cleanRel = w.relPath(full)
	}
	return h.List(limit, "", cleanRel), nil
}

// UndoFile restores rel to its state before the most recent change (or changeID).
func (w *Workspace) UndoFile(rel, changeID string) (UndoResult, error) {
	h := w.history.Load()
	if h == nil {
		return UndoResult{}, errors.New("change history is not enabled")
	}
	w.writeMu.Lock()
	defer w.writeMu.Unlock()

	full, err := w.resolve(rel)
	if err != nil {
		return UndoResult{}, err
	}
	relp := w.relPath(full)
	if w.blocked(full) {
		return UndoResult{}, ErrSensitive
	}

	entries := h.List(100, "", relp)
	var target *changehistory.Change
	for i := range entries {
		if entries[i].Path != relp {
			continue
		}
		if changeID != "" && entries[i].ID != changeID {
			continue
		}
		target = &entries[i]
		break
	}
	if target == nil {
		return UndoResult{}, fmt.Errorf("no matching history entry for %s", relp)
	}

	switch target.Op {
	case "create":
		if err := w.deleteFromLocked("mcp", relp); err != nil {
			return UndoResult{}, err
		}
		return UndoResult{Path: relp, ChangeID: target.ID, Op: "removed"}, nil
	case "edit", "delete":
		if w.scriptWriteBlocked(full) {
			return UndoResult{}, ErrScriptLocked
		}
		snap, ok := h.LoadSnapshot(target.ID)
		if !ok {
			return UndoResult{}, fmt.Errorf("no snapshot available for %s (%s)", relp, target.ID)
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return UndoResult{}, err
		}
		if _, _, err := w.writeFileLocked(relp, string(snap)); err != nil {
			return UndoResult{}, err
		}
		return UndoResult{Path: relp, ChangeID: target.ID, Op: "restored", Hash: contentHash(string(snap))}, nil
	default:
		return UndoResult{}, fmt.Errorf("cannot undo operation %q for %s", target.Op, relp)
	}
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
