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
// /dev/*, and recursive rm targeting /, /*, ~, or $HOME — including when
// invoked through common wrappers (env, busybox, sh -c, etc.).
func checkYoloFatalDeny(argv []string) error {
	return checkYoloFatalDenyDepth(argv, 0)
}

var yoloShells = map[string]bool{
	"sh": true, "bash": true, "dash": true, "zsh": true, "ash": true, "ksh": true,
}

var yoloWrappers = map[string]bool{
	"env": true, "busybox": true, "toybox": true, "command": true,
	"exec": true, "nohup": true, "nice": true, "ionice": true,
	"time": true, "timeout": true, "stdbuf": true, "setsid": true,
}

func checkYoloFatalDenyDepth(argv []string, depth int) error {
	if len(argv) == 0 {
		return ErrEmptyCommand
	}
	if depth > 4 {
		return fmt.Errorf("%w: blocked in yolo mode: %q (wrapper nesting too deep)", ErrNotAllowed, FormatArgv(argv))
	}
	cmd := strings.ToLower(filepath.Base(argv[0]))
	if yoloWrappers[cmd] {
		inner := unwrapYoloCommand(cmd, argv[1:])
		if len(inner) > 0 {
			if err := checkYoloFatalDenyDepth(inner, depth+1); err != nil {
				return err
			}
		}
	}
	if yoloShells[cmd] {
		if script := extractShellCommand(argv[1:]); script != "" {
			if err := checkYoloShellScript(script, argv, depth+1); err != nil {
				return err
			}
		}
	}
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

func unwrapYoloCommand(wrapper string, args []string) []string {
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "--" {
			return args[i+1:]
		}
		if strings.HasPrefix(a, "-") {
			// Flags that consume a following argument for env/nice/timeout/stdbuf.
			if (wrapper == "env" && (a == "-u" || a == "-C" || a == "-S")) ||
				(wrapper == "nice" && a == "-n") ||
				(wrapper == "timeout" && (a == "-k" || a == "-s")) {
				i += 2
				continue
			}
			i++
			continue
		}
		if wrapper == "env" && strings.Contains(a, "=") {
			i++
			continue
		}
		if wrapper == "timeout" && isDurationToken(a) {
			i++
			continue
		}
		return args[i:]
	}
	return nil
}

func isDurationToken(s string) bool {
	if s == "" {
		return false
	}
	if s[0] < '0' || s[0] > '9' {
		return false
	}
	return true
}

func extractShellCommand(args []string) string {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		if a == "-c" || (strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.ContainsRune(a[1:], 'c')) {
			if i+1 < len(args) {
				return args[i+1]
			}
			break
		}
	}
	return ""
}

func checkYoloShellScript(script string, origArgv []string, depth int) error {
	for _, seg := range splitShellSegments(script) {
		toks := splitShellWords(seg)
		if len(toks) == 0 {
			continue
		}
		if err := checkYoloFatalDenyDepth(toks, depth); err != nil {
			return fmt.Errorf("%w: blocked in yolo mode: %q (dangerous shell command)", ErrNotAllowed, FormatArgv(origArgv))
		}
	}
	return nil
}

func splitShellSegments(s string) []string {
	var out []string
	var cur strings.Builder
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			cur.WriteByte(c)
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			cur.WriteByte(c)
			continue
		}
		if c == ';' || c == '|' || c == '&' || c == '\n' {
			if t := strings.TrimSpace(cur.String()); t != "" {
				out = append(out, t)
			}
			cur.Reset()
			continue
		}
		cur.WriteByte(c)
	}
	if t := strings.TrimSpace(cur.String()); t != "" {
		out = append(out, t)
	}
	return out
}

func splitShellWords(s string) []string {
	var out []string
	var cur strings.Builder
	var quote byte
	inTok := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			} else {
				cur.WriteByte(c)
			}
			inTok = true
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			inTok = true
			continue
		}
		if c == ' ' || c == '\t' || c == '\r' {
			if inTok {
				out = append(out, cur.String())
				cur.Reset()
				inTok = false
			}
			continue
		}
		cur.WriteByte(c)
		inTok = true
	}
	if inTok {
		out = append(out, cur.String())
	}
	return out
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
