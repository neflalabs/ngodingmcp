package updater

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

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

// PreflightVersion runs `<binPath> version` with a short timeout to verify that
// the downloaded file executes cleanly on this host and reports wantTag.
func PreflightVersion(ctx context.Context, binPath, wantTag string) error {
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(pctx, binPath, "version").CombinedOutput()
	if err != nil {
		return fmt.Errorf("preflight version check failed: %w", err)
	}
	firstLine := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	wantPrefix := "ngodingmcp " + wantTag
	if !strings.HasPrefix(firstLine, wantPrefix) {
		return fmt.Errorf("preflight version mismatch: got %q, want prefix %q", firstLine, wantPrefix)
	}
	return nil
}

// AtomicReplace swaps tmpPath onto targetExe within the same directory.
// On Unix, it keeps a single-generation hardlink backup at targetExe+".prev"
// and fsyncs the parent directory. On Windows, it moves the running binary to
// targetExe+".old" first since Windows refuses to overwrite an active image.
func AtomicReplace(targetExe, tmpPath string) (string, error) {
	if err := os.Chmod(tmpPath, 0o755); err != nil {
		return "", fmt.Errorf("chmod staged binary: %w", err)
	}
	if runtime.GOOS == "windows" {
		backup := targetExe + ".old"
		_ = os.Remove(backup)
		if err := os.Rename(targetExe, backup); err != nil {
			return "", fmt.Errorf("move old binary aside: %w", err)
		}
		if err := os.Rename(tmpPath, targetExe); err != nil {
			_ = os.Rename(backup, targetExe)
			return "", fmt.Errorf("install new binary: %w", err)
		}
		return backup, nil
	}

	backup := targetExe + ".prev"
	if _, err := os.Stat(targetExe); err == nil {
		_ = os.Remove(backup)
		if err := os.Link(targetExe, backup); err != nil {
			backup = ""
		}
	} else {
		backup = ""
	}
	if err := os.Rename(tmpPath, targetExe); err != nil {
		return backup, fmt.Errorf("replace binary: %w", err)
	}
	syncDir(filepath.Dir(targetExe))
	return backup, nil
}

func syncDir(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	defer d.Close()
	_ = d.Sync()
}
