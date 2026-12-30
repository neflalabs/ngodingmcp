package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"ngodingmcp/internal/service"
)

type fakeManager struct {
	res           *service.InstallResult
	uninstallRes  *service.UninstallResult
	uninstallOpts service.UninstallOptions
	uninstalled   bool
	err           error
	status        service.Status
	stopped       bool
	lingerErr     error
	lingerCalled  bool
	logLines      int
	follow        bool
	installOpts   service.InstallOptions
}

func (f *fakeManager) EnableLinger(context.Context) error {
	f.lingerCalled = true
	return f.lingerErr
}

func (f *fakeManager) Install(context.Context) (*service.InstallResult, error) {
	return f.res, f.err
}

func (f *fakeManager) InstallWithOptions(_ context.Context, opts service.InstallOptions) (*service.InstallResult, error) {
	f.installOpts = opts
	return f.res, f.err
}

func (f *fakeManager) Uninstall(_ context.Context, opts service.UninstallOptions) (*service.UninstallResult, error) {
	f.uninstalled = true
	f.uninstallOpts = opts
	if f.err != nil {
		return nil, f.err
	}
	if f.uninstallRes != nil {
		return f.uninstallRes, nil
	}
	return &service.UninstallResult{
		UnitExisted:   true,
		UnitRemoved:   !opts.DryRun,
		ConfigExisted: true,
		ConfigRemoved: opts.Purge && !opts.DryRun,
		UnitPath:      "/home/user/.config/systemd/user/ngodingmcp.service",
		ConfigDir:     f.ConfigDir(),
		BinaryPath:    f.BinaryPath(),
		DryRun:        opts.DryRun,
	}, nil
}

func (f *fakeManager) Stop(context.Context) error {
	f.stopped = true
	return f.err
}

func (f *fakeManager) Restart(context.Context) error { return f.err }

func (f *fakeManager) Logs(_ context.Context, n int, follow bool) error {
	f.logLines, f.follow = n, follow
	return f.err
}

func (f *fakeManager) Status(context.Context) *service.Status {
	s := f.status
	return &s
}

func (f *fakeManager) Addr() string { return "127.0.0.1:8080" }

func (f *fakeManager) EnvFile() string { return "/home/user/.config/ngodingmcp/env" }

func (f *fakeManager) ConfigDir() string { return "/home/user/.config/ngodingmcp" }

func (f *fakeManager) BinaryPath() string { return "/home/user/bin/ngodingmcp" }

func useFakeManager(t *testing.T, f *fakeManager) {
	t.Helper()
	prev := newServiceManager
	newServiceManager = func() (serviceManager, error) { return f, nil }
	t.Cleanup(func() { newServiceManager = prev })
}

func runSvc(cmd string, args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := runServiceCommand(cmd, args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestDaemonFlagPrintsWebUIAndLingerHint(t *testing.T) {
	f := &fakeManager{
		res:    &service.InstallResult{Unit: service.UnitCreated, EnvCreated: true, Addr: "127.0.0.1:8080"},
		status: service.Status{Installed: true, State: "active", Workspace: "/home/user/ngodingmcp", LingerKnown: true},
	}
	useFakeManager(t, f)
	code, out, errOut := runSvc("-d")
	if code != 0 || errOut != "" {
		t.Fatalf("code=%d err=%q", code, errOut)
	}
	for _, want := range []string{
		"Wrote the systemd user unit",
		"Created the env file",
		"started and enabled",
		"web UI:    http://127.0.0.1:8080/",
		"MCP:       http://127.0.0.1:8080/mcp",
		"workspace: /home/user/ngodingmcp",
		"NGODINGMCP_TOKEN in /home/user/.config/ngodingmcp/env",
		"Enabled systemd lingering",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output misses %q:\n%s", want, out)
		}
	}
	if !f.lingerCalled {
		t.Error("expected EnableLinger to be called when lingering is off")
	}

	// If enabling linger fails (e.g. polkit requires root), install still
	// succeeds and prints the manual sudo command.
	f.lingerCalled = false
	f.lingerErr = errors.New("access denied")
	code, out, errOut = runSvc("-d")
	if code != 0 || errOut != "" {
		t.Fatalf("code=%d err=%q", code, errOut)
	}
	if !f.lingerCalled || !strings.Contains(out, "sudo loginctl enable-linger $USER") {
		t.Errorf("expected manual sudo linger hint on failure:\n%s", out)
	}

	// With lingering on, no hint and EnableLinger is skipped; a moved binary is reported.
	f.lingerCalled = false
	f.lingerErr = nil
	f.status.Linger = true
	f.res = &service.InstallResult{Unit: service.UnitUpdated, OldExe: "/old/ngodingmcp", WasActive: true, Restarted: true, Addr: "127.0.0.1:8080"}
	_, out, _ = runSvc("-d")
	if f.lingerCalled {
		t.Error("EnableLinger must not be called when lingering is already on")
	}
	if strings.Contains(out, "enable-linger") || !strings.Contains(out, "binary moved from /old/ngodingmcp") ||
		!strings.Contains(out, "restarted") {
		t.Errorf("second -d output:\n%s", out)
	}
}

func TestDaemonFlagError(t *testing.T) {
	useFakeManager(t, &fakeManager{err: &service.PortBusyError{Addr: "127.0.0.1:8080"}})
	code, _, errOut := runSvc("-d")
	if code != 1 || !strings.Contains(errOut, "port 127.0.0.1:8080 is already in use") {
		t.Fatalf("code=%d err=%q", code, errOut)
	}
}

func TestStatusCommand(t *testing.T) {
	f := &fakeManager{status: service.Status{}}
	useFakeManager(t, f)
	if code, out, _ := runSvc("status"); code != 3 || !strings.Contains(out, "not set up") {
		t.Errorf("not installed: code=%d out=%q", code, out)
	}

	f.status = service.Status{Installed: true, State: "active", Enabled: "enabled", Addr: "127.0.0.1:8080",
		Listening: true, UnitExe: "/home/user/bin/ngodingmcp", LingerKnown: true, Linger: true,
		Warnings: []string{"something to fix"}}
	code, out, _ := runSvc("status")
	if code != 0 {
		t.Errorf("running: code=%d", code)
	}
	for _, want := range []string{"service: running (enabled)", "web UI:    http://127.0.0.1:8080/", "linger:    on", "warning:   something to fix"} {
		if !strings.Contains(out, want) {
			t.Errorf("status output misses %q:\n%s", want, out)
		}
	}

	f.status.State = "failed"
	if code, out, _ := runSvc("status"); code != 3 || !strings.Contains(out, "service: failed") || !strings.Contains(out, "ngodingmcp logs") {
		t.Errorf("failed: code=%d out=%q", code, out)
	}
}

func TestStopAndLogsCommands(t *testing.T) {
	f := &fakeManager{}
	useFakeManager(t, f)
	if code, out, _ := runSvc("stop"); code != 0 || !f.stopped || !strings.Contains(out, "stopped") {
		t.Errorf("stop: code=%d out=%q", code, out)
	}
	if code, _, _ := runSvc("logs"); code != 0 || f.logLines != 50 || !f.follow {
		t.Errorf("logs: code=%d lines=%d follow=%v", code, f.logLines, f.follow)
	}
	if code, _, _ := runSvc("logs", "-n", "200", "--no-follow"); code != 0 || f.logLines != 200 || f.follow {
		t.Errorf("logs flags: code=%d lines=%d follow=%v", code, f.logLines, f.follow)
	}
	if code, _, errOut := runSvc("stop", "now"); code != 2 || !strings.Contains(errOut, "takes no arguments") {
		t.Errorf("stop with arg: code=%d err=%q", code, errOut)
	}

	f.err = service.ErrNotInstalled
	if code, _, errOut := runSvc("stop"); code != 1 || !strings.Contains(errOut, "ngodingmcp -d") {
		t.Errorf("stop not installed: code=%d err=%q", code, errOut)
	}
}

func TestServiceCommandUnsupported(t *testing.T) {
	prev := newServiceManager
	newServiceManager = func() (serviceManager, error) { return nil, service.ErrUnsupported }
	t.Cleanup(func() { newServiceManager = prev })
	code, _, errOut := runSvc("status")
	if code != 1 || !strings.Contains(errOut, "systemd") {
		t.Errorf("code=%d err=%q", code, errOut)
	}
}

func TestInstallAliasAndUninstallCommands(t *testing.T) {
	f := &fakeManager{
		res:    &service.InstallResult{Unit: service.UnitCreated, Addr: "127.0.0.1:8080"},
		status: service.Status{Installed: true, State: "active", LingerKnown: true, Linger: true},
	}
	useFakeManager(t, f)
	if code, out, errOut := runSvc("install"); code != 0 || errOut != "" || !strings.Contains(out, "started and enabled") {
		t.Fatalf("install: code=%d err=%q out=%q", code, errOut, out)
	}

	// Non-interactive dry-run keeps everything and skips prompts.
	code, out, errOut := runSvc("uninstall", "--dry-run", "--purge")
	if code != 0 || errOut != "" || !f.uninstallOpts.DryRun || !f.uninstallOpts.Purge || !strings.Contains(out, "would remove /home/user/.config/ngodingmcp") {
		t.Fatalf("uninstall dry-run: code=%d err=%q out=%q opts=%+v", code, errOut, out, f.uninstallOpts)
	}

	// --purge --yes skips prompts and reports removed paths.
	f.uninstalled = false
	code, out, errOut = runSvc("uninstall", "--purge", "-y")
	if code != 0 || errOut != "" || !f.uninstalled || !f.uninstallOpts.Purge || !strings.Contains(out, "Removed config directory") {
		t.Fatalf("uninstall purge: code=%d err=%q out=%q", code, errOut, out)
	}

	// Interactive TTY: cancel on first prompt.
	prevTTY, prevIn := isInteractiveTTY, stdinReader
	t.Cleanup(func() { isInteractiveTTY, stdinReader = prevTTY, prevIn })
	isInteractiveTTY = func() bool { return true }
	stdinReader = strings.NewReader("n\n")
	f.uninstalled = false
	code, out, errOut = runSvc("uninstall")
	if code != 0 || errOut != "" || f.uninstalled || !strings.Contains(out, "Cancelled.") {
		t.Fatalf("uninstall cancel: code=%d err=%q uninstalled=%v out=%q", code, errOut, f.uninstalled, out)
	}

	// Interactive TTY: accept service removal, decline purge.
	stdinReader = strings.NewReader("y\nn\n")
	code, out, errOut = runSvc("uninstall")
	if code != 0 || errOut != "" || !f.uninstalled || f.uninstallOpts.Purge || !strings.Contains(out, "Kept config directory") {
		t.Fatalf("uninstall interactive keep: code=%d err=%q opts=%+v out=%q", code, errOut, f.uninstallOpts, out)
	}
}

func TestInstallLANFlag(t *testing.T) {
	f := &fakeManager{
		res: &service.InstallResult{
			Unit:       service.UnitCreated,
			EnvCreated: true,
			EnvUpdated: true,
			Addr:       "0.0.0.0:8080",
			PairingPIN: "482913",
		},
		status: service.Status{Installed: true, State: "active", Listening: true, Addr: "0.0.0.0:8080"},
	}
	useFakeManager(t, f)

	code, out, errOut := runSvc("-d", "--lan")
	if code != 0 || errOut != "" {
		t.Fatalf("-d --lan: code=%d err=%q out=%q", code, errOut, out)
	}
	if !f.installOpts.LAN {
		t.Fatal("expected InstallOptions.LAN=true")
	}
	if !strings.Contains(out, "NGODINGMCP_ADDR=0.0.0.0:8080") ||
		!strings.Contains(out, "pair PIN:  482913") ||
		!strings.Contains(out, "/onboarding") ||
		!strings.Contains(out, "LAN mode binds HTTP without TLS") {
		t.Fatalf("unexpected output:\n%s", out)
	}
	if code, _, _ := runSvc("install", "--lan", "extra"); code != 2 {
		t.Fatalf("expected exit 2 for extra arg, got %d", code)
	}
}

func TestParseTUIFlagsLAN(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("NGODINGMCP_ADDR", "127.0.0.1:9191")
	_, addr, _, err := parseTUIFlags([]string{"--lan"})
	if err != nil {
		t.Fatalf("parseTUIFlags(--lan): %v", err)
	}
	if addr != "0.0.0.0:9191" {
		t.Fatalf("addr = %q, want 0.0.0.0:9191", addr)
	}
}
