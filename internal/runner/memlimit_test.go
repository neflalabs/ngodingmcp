package runner

import (
	"context"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
)

func TestParseMemoryLimitBytes(t *testing.T) {
	cases := []struct {
		raw      string
		want     int64
		disabled bool
		wantErr  bool
	}{
		{"", DefaultChildMemoryMaxBytes, false, false},
		{"2G", 2 << 30, false, false},
		{"512m", 512 << 20, false, false},
		{"1024Ki", 1024 << 10, false, false},
		{"0", 0, true, false},
		{"off", 0, true, false},
		{"disabled", 0, true, false},
		{"-1M", 0, false, true},
		{"abc", 0, false, true},
	}
	for _, tc := range cases {
		got, disabled, err := ParseMemoryLimitBytes(tc.raw)
		if (err != nil) != tc.wantErr {
			t.Errorf("ParseMemoryLimitBytes(%q) err=%v wantErr=%v", tc.raw, err, tc.wantErr)
			continue
		}
		if got != tc.want || disabled != tc.disabled {
			t.Errorf("ParseMemoryLimitBytes(%q) = (%d, %v), want (%d, %v)", tc.raw, got, disabled, tc.want, tc.disabled)
		}
	}
}

func TestAppendDefaultGoMemLimit(t *testing.T) {
	t.Setenv(ChildMemoryMaxEnv, "")
	env := AppendDefaultGoMemLimit([]string{"PATH=/usr/bin"})
	if len(env) != 2 || env[1] != "GOMEMLIMIT=1536MiB" {
		t.Fatalf("default env = %v, want GOMEMLIMIT=1536MiB", env)
	}

	t.Setenv(ChildMemoryMaxEnv, "512M")
	env = AppendDefaultGoMemLimit([]string{"PATH=/usr/bin"})
	if len(env) != 2 || env[1] != "GOMEMLIMIT=384MiB" {
		t.Fatalf("512M env = %v, want GOMEMLIMIT=384MiB", env)
	}

	existing := []string{"PATH=/usr/bin", "GOMEMLIMIT=100MiB"}
	got := AppendDefaultGoMemLimit(existing)
	if !reflect.DeepEqual(got, existing) {
		t.Fatalf("existing GOMEMLIMIT should be preserved: got %v", got)
	}

	t.Setenv(ChildMemoryMaxEnv, "off")
	got = AppendDefaultGoMemLimit([]string{"PATH=/usr/bin"})
	if len(got) != 1 {
		t.Fatalf("disabled limit should not append GOMEMLIMIT: got %v", got)
	}
}

func TestWrapArgvWithSystemd(t *testing.T) {
	hardened := HardenGitArgv([]string{"git", "status"})
	wrapped := wrapArgvWithSystemd("/usr/bin/systemd-run", 2<<30, hardened)
	wantPrefix := []string{
		"/usr/bin/systemd-run", "--user", "--scope", "-q",
		"-p", "MemoryMax=2G", "-p", "MemorySwapMax=0", "--",
		"git", "-c",
	}
	if len(wrapped) < len(wantPrefix) || !reflect.DeepEqual(wrapped[:len(wantPrefix)], wantPrefix) {
		t.Fatalf("wrapped = %v, want prefix %v", wrapped, wantPrefix)
	}
}

func TestMemLimitHelperProcess(t *testing.T) {
	if os.Getenv("NGODINGMCP_MEMLIMIT_HELPER") != "1" {
		return
	}
	// Allocate and touch 128 MiB of pages so RSS actually crosses a 32M MemoryMax scope.
	const total = 128 << 20
	buf := make([]byte, total)
	for i := 0; i < total; i += 4096 {
		buf[i] = byte(i/4096 + 1)
	}
	// Prevent compiler optimization from eliding the allocation.
	if buf[total-4096] == 0 {
		os.Exit(2)
	}
	os.Exit(0)
}

func TestProveMemoryLimitIsolatesRunawayChild(t *testing.T) {
	bin := probeSystemdRun()
	if bin == "" {
		t.Skip("[PROOF] systemd-run --user --scope unavailable on this host; GOMEMLIMIT fallback only")
	}
	t.Logf("[PROOF] systemd-run available: %s", bin)

	t.Setenv(ChildMemoryMaxEnv, "32M")
	selfExe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	argv := WrapMemoryLimitArgv([]string{selfExe, "-test.run=^TestMemLimitHelperProcess$"})
	if argv[0] != bin {
		t.Fatalf("expected WrapMemoryLimitArgv to wrap with %s, got %v", bin, argv)
	}
	t.Logf("[PROOF] wrapped argv: %v", argv)

	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), "NGODINGMCP_MEMLIMIT_HELPER=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("[PROOF] expected child to be OOM-killed inside 32M scope, but it exited 0: %s", string(out))
	}
	t.Logf("[PROOF] child killed in isolated scope while parent survived: err=%v output=%q", err, strings.TrimSpace(string(out)))
}

func TestRunnerPassesGoMemLimit(t *testing.T) {
	if prev, ok := os.LookupEnv("GOMEMLIMIT"); ok {
		if err := os.Unsetenv("GOMEMLIMIT"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Setenv("GOMEMLIMIT", prev) })
	}
	t.Setenv(ChildMemoryMaxEnv, "512M")
	r, err := New(Options{
		Root:      t.TempDir(),
		Allowlist: []string{"env"},
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := r.Run(context.Background(), []string{"env"})
	if err != nil {
		t.Fatalf("Run env: %v", err)
	}
	if !strings.Contains(res.Output, "GOMEMLIMIT=384MiB") {
		t.Fatalf("expected GOMEMLIMIT=384MiB in child env, got:\n%s", res.Output)
	}
	t.Logf("[PROOF] runner injected GOMEMLIMIT=384MiB (systemd-run=%q)", probeSystemdRun())
}
