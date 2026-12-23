package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// AllowedYoloDurations lists the only durations accepted by EnableYolo.
var AllowedYoloDurations = []time.Duration{
	5 * time.Minute,
	10 * time.Minute,
	15 * time.Minute,
	20 * time.Minute,
}

func isAllowedYoloDuration(d time.Duration) bool {
	for _, ok := range AllowedYoloDurations {
		if d == ok {
			return true
		}
	}
	return false
}

// EnableYolo activates in-memory time-boxed YOLO mode for one of the allowed
// durations (5m, 10m, 15m, 20m). State is never persisted to disk, so a
// restart always returns the runner to its configured tier.
func (r *Runner) EnableYolo(duration time.Duration) error {
	if !isAllowedYoloDuration(duration) {
		return fmt.Errorf("invalid yolo duration %s (allowed: 5m, 10m, 15m, 20m)", duration)
	}
	r.yoloUntil.Store(time.Now().Add(duration).UnixNano())
	return nil
}

// DisableYolo immediately turns YOLO mode off.
func (r *Runner) DisableYolo() {
	r.yoloUntil.Store(0)
}

// YoloStatus reports whether YOLO mode is currently active and when it expires.
func (r *Runner) YoloStatus() (active bool, expiresAt time.Time) {
	until := r.yoloUntil.Load()
	if until <= 0 {
		return false, time.Time{}
	}
	if time.Now().UnixNano() >= until {
		r.yoloUntil.CompareAndSwap(until, 0)
		return false, time.Time{}
	}
	return true, time.Unix(0, until)
}

var yoloBlockedBinaries = map[string]bool{
	"sudo":   true,
	"su":     true,
	"pkexec": true,
	"doas":   true,
}

// checkYoloFatalDeny enforces the hard denylist that remains active even
// during a YOLO session: privilege escalation binaries, mkfs*, dd targeting
// /dev/*, and recursive rm targeting /, /*, ~, or $HOME.
func checkYoloFatalDeny(argv []string) error {
	if len(argv) == 0 {
		return ErrEmptyCommand
	}
	cmd := strings.ToLower(filepath.Base(argv[0]))
	if yoloBlockedBinaries[cmd] {
		return fmt.Errorf("%w: blocked in yolo mode: %q (privilege escalation is denied)", ErrNotAllowed, FormatArgv(argv))
	}
	if cmd == "mkfs" || strings.HasPrefix(cmd, "mkfs.") {
		return fmt.Errorf("%w: blocked in yolo mode: %q (filesystem formatting is denied)", ErrNotAllowed, FormatArgv(argv))
	}
	if cmd == "dd" {
		for _, arg := range argv[1:] {
			if strings.HasPrefix(strings.ToLower(arg), "of=") {
				target := filepath.Clean(arg[3:])
				if strings.HasPrefix(strings.ToLower(target), "/dev/") {
					return fmt.Errorf("%w: blocked in yolo mode: %q (raw device write is denied)", ErrNotAllowed, FormatArgv(argv))
				}
			}
		}
	}
	if cmd == "rm" && isRecursiveRM(argv[1:]) {
		home, _ := os.UserHomeDir()
		home = filepath.Clean(home)
		for _, arg := range argv[1:] {
			if arg == "--" || strings.HasPrefix(arg, "-") {
				continue
			}
			if isFatalRMTarget(arg, home) {
				return fmt.Errorf("%w: blocked in yolo mode: %q (destructive rm target is denied)", ErrNotAllowed, FormatArgv(argv))
			}
		}
	}
	return nil
}

func isRecursiveRM(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		if arg == "--recursive" {
			return true
		}
		if strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") {
			if strings.ContainsAny(arg[1:], "rR") {
				return true
			}
		}
	}
	return false
}

func isFatalRMTarget(target, home string) bool {
	t := strings.TrimSpace(target)
	if t == "" {
		return false
	}
	switch t {
	case "/", "/*", "~", "~/", "~/*", "$HOME", "${HOME}", "$HOME/", "${HOME}/":
		return true
	}
	cleaned := filepath.Clean(t)
	if cleaned == "/" {
		return true
	}
	if home != "" && home != "." && (cleaned == home || cleaned == home+"/*") {
		return true
	}
	return false
}
