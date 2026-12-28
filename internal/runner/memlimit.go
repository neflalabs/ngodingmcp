package runner

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// ChildMemoryMaxEnv overrides the per-command memory cap (e.g. "2G", "512M",
	// or "0"/"off" to disable isolation).
	ChildMemoryMaxEnv = "NGODINGMCP_CHILD_MEMORY_MAX"

	// DefaultChildMemoryMaxBytes caps each spawned child command scope at 2 GiB
	// so a leaking test or tool hits its own cgroup limit instead of OOM-killing
	// the ngodingmcp service process.
	DefaultChildMemoryMaxBytes int64 = 2 << 30
)

var (
	systemdProbeOnce sync.Once
	systemdRunBin    string
)

// probeSystemdRun checks once whether systemd-run --user --scope is usable in
// this runtime environment. On non-Linux hosts or environments without a user
// D-Bus/systemd session, it returns "" and callers fall back to GOMEMLIMIT only.
func probeSystemdRun() string {
	systemdProbeOnce.Do(func() {
		if runtime.GOOS != "linux" {
			return
		}
		bin, err := exec.LookPath("systemd-run")
		if err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, "--user", "--scope", "-q", "-p", "MemoryMax=64M", "-p", "MemorySwapMax=0", "--", "/bin/true")
		if err := cmd.Run(); err != nil {
			return
		}
		systemdRunBin = bin
	})
	return systemdRunBin
}

// ParseMemoryLimitBytes parses a byte size with optional K/M/G suffix (base 2).
// "0", "off", "none", or "disabled" returns (0, true, nil) to disable limits.
func ParseMemoryLimitBytes(raw string) (bytes int64, disabled bool, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return DefaultChildMemoryMaxBytes, false, nil
	}
	lower := strings.ToLower(s)
	if lower == "0" || lower == "off" || lower == "none" || lower == "disabled" {
		return 0, true, nil
	}
	var mult int64 = 1
	numPart := lower
	switch {
	case strings.HasSuffix(lower, "gi"), strings.HasSuffix(lower, "gb"):
		mult = 1 << 30
		numPart = lower[:len(lower)-2]
	case strings.HasSuffix(lower, "g"):
		mult = 1 << 30
		numPart = lower[:len(lower)-1]
	case strings.HasSuffix(lower, "mi"), strings.HasSuffix(lower, "mb"):
		mult = 1 << 20
		numPart = lower[:len(lower)-2]
	case strings.HasSuffix(lower, "m"):
		mult = 1 << 20
		numPart = lower[:len(lower)-1]
	case strings.HasSuffix(lower, "ki"), strings.HasSuffix(lower, "kb"):
		mult = 1 << 10
		numPart = lower[:len(lower)-2]
	case strings.HasSuffix(lower, "k"):
		mult = 1 << 10
		numPart = lower[:len(lower)-1]
	case strings.HasSuffix(lower, "b"):
		numPart = lower[:len(lower)-1]
	}
	n, perr := strconv.ParseInt(strings.TrimSpace(numPart), 10, 64)
	if perr != nil || n <= 0 {
		return 0, false, fmt.Errorf("invalid memory limit %q", raw)
	}
	if n > (1<<62)/mult {
		return 0, false, fmt.Errorf("memory limit overflow %q", raw)
	}
	return n * mult, false, nil
}

func resolveChildMemoryLimit() (bytes int64, disabled bool) {
	n, off, err := ParseMemoryLimitBytes(os.Getenv(ChildMemoryMaxEnv))
	if err != nil {
		return DefaultChildMemoryMaxBytes, false
	}
	return n, off
}

func formatSystemdMemoryLimit(bytes int64) string {
	switch {
	case bytes >= (1<<30) && bytes%(1<<30) == 0:
		return strconv.FormatInt(bytes/(1<<30), 10) + "G"
	case bytes >= (1<<20) && bytes%(1<<20) == 0:
		return strconv.FormatInt(bytes/(1<<20), 10) + "M"
	case bytes >= (1<<10) && bytes%(1<<10) == 0:
		return strconv.FormatInt(bytes/(1<<10), 10) + "K"
	default:
		return strconv.FormatInt(bytes, 10)
	}
}

func formatGoMemLimit(cgroupBytes int64) string {
	// Target 75% of the cgroup cap so Go GC pushes back before hitting the hard limit.
	softMiB := (cgroupBytes * 3 / 4) / (1 << 20)
	if softMiB < 16 {
		softMiB = 16
	}
	return strconv.FormatInt(softMiB, 10) + "MiB"
}

// WrapMemoryLimitArgv isolates argv in a transient systemd user scope with
// MemoryMax and MemorySwapMax=0 when systemd-run --user --scope is available.
// If unavailable or disabled via NGODINGMCP_CHILD_MEMORY_MAX=0, argv is returned unchanged.
func WrapMemoryLimitArgv(argv []string) []string {
	if len(argv) == 0 {
		return argv
	}
	limitBytes, disabled := resolveChildMemoryLimit()
	if disabled || limitBytes <= 0 {
		return argv
	}
	bin := probeSystemdRun()
	if bin == "" {
		return argv
	}
	return wrapArgvWithSystemd(bin, limitBytes, argv)
}

func wrapArgvWithSystemd(systemdBin string, limitBytes int64, argv []string) []string {
	memArg := "MemoryMax=" + formatSystemdMemoryLimit(limitBytes)
	out := make([]string, 0, len(argv)+9)
	out = append(out, systemdBin, "--user", "--scope", "-q", "-p", memArg, "-p", "MemorySwapMax=0", "--")
	out = append(out, argv...)
	return out
}

// AppendDefaultGoMemLimit appends a GOMEMLIMIT soft cap derived from the
// configured child memory limit unless GOMEMLIMIT is already set in env or
// isolation is disabled via NGODINGMCP_CHILD_MEMORY_MAX=0.
func AppendDefaultGoMemLimit(env []string) []string {
	for _, kv := range env {
		if strings.HasPrefix(kv, "GOMEMLIMIT=") {
			return env
		}
	}
	limitBytes, disabled := resolveChildMemoryLimit()
	if disabled || limitBytes <= 0 {
		return env
	}
	return append(env, "GOMEMLIMIT="+formatGoMemLimit(limitBytes))
}
