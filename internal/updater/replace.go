package updater

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const (
	// BackupSuffix distinguishes NgodingMCP updater backups from generic .prev files.
	BackupSuffix = ".nfla.prev"
	// DefaultBackupKeepLast caps retained backups after Apply unless pruned manually.
	DefaultBackupKeepLast = 3
)

var unsafeBackupVersionRE = regexp.MustCompile(`[^a-zA-Z0-9._+-]+`)

// sanitizeBackupVersion turns a version string into a safe single path segment token.
func sanitizeBackupVersion(version string) string {
	v := strings.TrimSpace(version)
	if v == "" {
		return "unknown"
	}
	v = unsafeBackupVersionRE.ReplaceAllString(v, "-")
	v = strings.Trim(v, ".-_")
	if v == "" {
		return "unknown"
	}
	if len(v) > 64 {
		v = v[:64]
	}
	return v
}

func backupFileName(targetExe, version string, now time.Time) string {
	base := filepath.Base(targetExe)
	ver := sanitizeBackupVersion(version)
	return fmt.Sprintf("%s.%s.%d%s", base, ver, now.UTC().Unix(), BackupSuffix)
}

// ResolveExecutable returns the absolute, symlink-resolved path of the running
// binary so portable installs always stage and replace in place.
func ResolveExecutable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("resolve executable: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return filepath.Abs(exe)
}

// CheckWritable verifies that a staging file can be created and removed in the
// target executable's directory before downloading anything.
func CheckWritable(targetExe string) error {
	dir := filepath.Dir(targetExe)
	f, err := os.CreateTemp(dir, ".ngodingmcp-probe-*")
	if err != nil {
		return fmt.Errorf("binary directory is not writable: %w", err)
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return nil
}

// PreflightExecutable runs `<binPath> version` with a short timeout and verifies
// it exits 0 and prints a line starting with "ngodingmcp ". Returns the reported version token.
func PreflightExecutable(ctx context.Context, binPath string) (string, error) {
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(pctx, binPath, "version").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("preflight version check failed: %w", err)
	}
	firstLine := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	if !strings.HasPrefix(firstLine, "ngodingmcp ") {
		return "", fmt.Errorf("preflight version mismatch: got %q, want prefix %q", firstLine, "ngodingmcp ")
	}
	rest := strings.TrimSpace(strings.TrimPrefix(firstLine, "ngodingmcp "))
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return "unknown", nil
	}
	return fields[0], nil
}

// PreflightVersion runs `<binPath> version` with a short timeout to verify that
// the downloaded file executes cleanly on this host and reports wantTag.
func PreflightVersion(ctx context.Context, binPath, wantTag string) error {
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(pctx, binPath, "version").Output()
	if err != nil {
		return fmt.Errorf("preflight version check failed: %w", err)
	}
	firstLine := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	fields := strings.Fields(firstLine)
	if len(fields) < 2 || fields[0] != "ngodingmcp" {
		return fmt.Errorf("preflight version mismatch: got %q, want %q", firstLine, "ngodingmcp "+wantTag)
	}
	base, _, _ := strings.Cut(fields[1], "+")
	if base != wantTag {
		return fmt.Errorf("preflight version mismatch: got %q, want %q", firstLine, "ngodingmcp "+wantTag)
	}
	return nil
}

// AtomicReplace swaps tmpPath onto targetExe within the same directory and
// keeps a .nfla.prev backup of the previous binary.
func AtomicReplace(targetExe, tmpPath string) (string, error) {
	return AtomicReplaceWithVersion(targetExe, tmpPath, "")
}

// AtomicReplaceWithVersion swaps tmpPath onto targetExe within the same directory.
// On Unix, it keeps a hardlink backup named `<base>.<version>.<unix-ts>.nfla.prev`
// and skips creating a duplicate if an existing backup already has the same SHA-256.
// On Windows, it moves the running binary aside first since Windows refuses to
// overwrite an active image.
func AtomicReplaceWithVersion(targetExe, tmpPath, version string) (string, error) {
	if err := os.Chmod(tmpPath, 0o755); err != nil {
		return "", fmt.Errorf("chmod staged binary: %w", err)
	}
	dir := filepath.Dir(targetExe)
	if runtime.GOOS == "windows" {
		if existing, ok := findMatchingBackup(targetExe, targetExe); ok {
			backup := existing
			if err := os.Rename(tmpPath, targetExe); err != nil {
				return backup, fmt.Errorf("install new binary: %w", err)
			}
			return backup, nil
		}
		backup := uniqueBackupPath(targetExe, version, time.Now())
		if err := os.Rename(targetExe, backup); err != nil {
			return "", fmt.Errorf("move old binary aside: %w", err)
		}
		if err := os.Rename(tmpPath, targetExe); err != nil {
			if rbErr := os.Rename(backup, targetExe); rbErr != nil {
				return backup, fmt.Errorf("install new binary: %w (rollback failed: %v)", err, rbErr)
			}
			return "", fmt.Errorf("install new binary: %w", err)
		}
		return backup, nil
	}

	backup := ""
	createdBackup := false
	if fi, err := os.Lstat(targetExe); err == nil && fi.Mode().IsRegular() {
		if existing, ok := findMatchingBackup(targetExe, targetExe); ok {
			backup = existing
		} else {
			cand := uniqueBackupPath(targetExe, version, time.Now())
			if err := os.Link(targetExe, cand); err != nil {
				// Fallback to copy when filesystem does not support hardlinks.
				staged, copyErr := copyFileToTemp(targetExe, dir)
				if copyErr != nil {
					return "", fmt.Errorf("create backup snapshot: %w (copy fallback: %v)", err, copyErr)
				}
				if renErr := os.Rename(staged, cand); renErr != nil {
					_ = os.Remove(staged)
					return "", fmt.Errorf("create backup snapshot: %w (copy rename: %v)", err, renErr)
				}
			}
			backup = cand
			createdBackup = true
		}
	}
	if err := os.Rename(tmpPath, targetExe); err != nil {
		if createdBackup {
			_ = os.Remove(backup)
			backup = ""
		}
		return backup, fmt.Errorf("replace binary: %w", err)
	}
	syncDir(dir)
	return backup, nil
}

func uniqueBackupPath(targetExe, version string, now time.Time) string {
	dir := filepath.Dir(targetExe)
	base := filepath.Base(targetExe)
	ver := sanitizeBackupVersion(version)
	ts := now.UTC().Unix()
	cand := filepath.Join(dir, fmt.Sprintf("%s.%s.%d%s", base, ver, ts, BackupSuffix))
	if _, err := os.Lstat(cand); os.IsNotExist(err) {
		return cand
	}
	for i := 1; i < 1000; i++ {
		next := filepath.Join(dir, fmt.Sprintf("%s.%s.%d-%d%s", base, ver, ts, i, BackupSuffix))
		if _, err := os.Lstat(next); os.IsNotExist(err) {
			return next
		}
	}
	return cand
}

func syncDir(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	defer d.Close()
	_ = d.Sync()
}
