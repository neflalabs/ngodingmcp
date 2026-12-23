package workspace

import (
	"errors"
	"io/fs"
	"path"
	"path/filepath"
	"strings"
)

// ErrScriptLocked is returned when a mutation targets a build manifest,
// Makefile, or git hook script while LockScripts is enabled.
var ErrScriptLocked = errors.New("write to locked build/script path is blocked (lockScripts enabled)")

// lockedScriptDirs are directory names whose whole subtree is write-protected
// when LockScripts is enabled.
var lockedScriptDirs = map[string]bool{
	".husky":    true,
	".githooks": true,
}

// lockedScriptNames are exact file names (case-insensitive) that are
// write-protected when LockScripts is enabled.
var lockedScriptNames = map[string]bool{
	"package.json": true,
	"makefile":     true,
	"gnumakefile":  true,
}

// lockedScriptExts are file extensions (case-insensitive) that are
// write-protected when LockScripts is enabled.
var lockedScriptExts = map[string]bool{
	".mk": true,
}

// IsLockedScript reports whether the slash-separated relative path rel names a
// build manifest, Makefile, or git hook file covered by LockScripts.
func IsLockedScript(rel string) bool {
	rel = strings.ReplaceAll(rel, "\\", "/")
	rel = strings.Trim(path.Clean(rel), "/")
	if rel == "" || rel == "." {
		return false
	}
	parts := strings.Split(rel, "/")
	for _, dir := range parts[:len(parts)-1] {
		if lockedScriptDirs[strings.ToLower(dir)] {
			return true
		}
	}
	name := strings.ToLower(parts[len(parts)-1])
	if lockedScriptDirs[name] || lockedScriptNames[name] {
		return true
	}
	return lockedScriptExts[path.Ext(name)]
}

// SetLockScripts enables (true) or disables (false) write protection for build
// manifests, Makefiles, and git hook directories. It is off by default so
// normal coding workflows stay unobstructed; enable it for review/refactor
// sessions where the model must not modify executable build scripts.
func (w *Workspace) SetLockScripts(lock bool) {
	w.gate.Lock()
	defer w.gate.Unlock()
	next := *w.st.Load()
	next.lockScripts = lock
	w.st.Store(&next)
}

// LockScripts reports whether build manifests and hook scripts are locked.
func (w *Workspace) LockScripts() bool { return w.st.Load().lockScripts }

// scriptWriteBlocked reports whether mutations to the absolute path full are
// rejected because LockScripts is enabled.
func (w *Workspace) scriptWriteBlocked(full string) bool {
	return w.LockScripts() && IsLockedScript(w.relPath(full))
}

func (w *Workspace) checkNoLockedScriptInside(full string) error {
	if !w.LockScripts() {
		return nil
	}
	if w.scriptWriteBlocked(full) {
		return ErrScriptLocked
	}
	found := false
	_ = filepath.WalkDir(full, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if p != full && w.scriptWriteBlocked(p) {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	if found {
		return ErrScriptLocked
	}
	return nil
}
