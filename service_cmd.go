package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"ngodingmcp/internal/config"
	"ngodingmcp/internal/service"
)

// serviceManager is the part of service.Manager the subcommands use, so the
// output can be tested without systemd.
type serviceManager interface {
	Install(ctx context.Context) (*service.InstallResult, error)
	InstallWithOptions(ctx context.Context, opts service.InstallOptions) (*service.InstallResult, error)
	Uninstall(ctx context.Context, opts service.UninstallOptions) (*service.UninstallResult, error)
	Stop(ctx context.Context) error
	Restart(ctx context.Context) error
	Logs(ctx context.Context, lines int, follow bool) error
	Status(ctx context.Context) *service.Status
	EnableLinger(ctx context.Context) error
	Addr() string
	EnvFile() string
	ConfigDir() string
	BinaryPath() string
}

// stdinReader and isInteractiveTTY are swapped in tests.
var (
	stdinReader      io.Reader = os.Stdin
	isInteractiveTTY           = func() bool {
		fi, err := os.Stdin.Stat()
		return err == nil && (fi.Mode()&os.ModeCharDevice) != 0
	}
)

// newServiceManager is swapped in tests.
var newServiceManager = func() (serviceManager, error) { return service.New() }

// runServiceCommand runs install/-d, stop, restart, status, logs or uninstall
// and returns the exit code.
func runServiceCommand(cmd string, args []string, out, errOut io.Writer) int {
	lines, follow := 50, true
	var purge, yes, dryRun, lan bool
	switch cmd {
	case "install", "-d", "--daemon":
		fs := flag.NewFlagSet("ngodingmcp "+cmd, flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.BoolVar(&lan, "lan", false, "bind to 0.0.0.0 so devices on the LAN can reach the service")
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			return 2
		}
		if fs.NArg() > 0 {
			fmt.Fprintf(errOut, "error: unexpected argument %q\n", fs.Arg(0))
			return 2
		}
	case "logs":
		fs := flag.NewFlagSet("ngodingmcp logs", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.IntVar(&lines, "n", 50, "number of past lines to show")
		noFollow := fs.Bool("no-follow", false, "print the lines and exit instead of following")
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			return 2
		}
		if fs.NArg() > 0 {
			fmt.Fprintf(errOut, "error: unexpected argument %q\n", fs.Arg(0))
			return 2
		}
		follow = !*noFollow
	case "uninstall":
		fs := flag.NewFlagSet("ngodingmcp uninstall", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.BoolVar(&purge, "purge", false, "also remove config, token, keys, audit, history and snapshots")
		fs.BoolVar(&yes, "yes", false, "skip interactive confirmation prompts")
		fs.BoolVar(&yes, "y", false, "shorthand for --yes")
		fs.BoolVar(&dryRun, "dry-run", false, "show what would be removed without making changes")
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			return 2
		}
		if fs.NArg() > 0 {
			fmt.Fprintf(errOut, "error: unexpected argument %q\n", fs.Arg(0))
			return 2
		}
	default:
		if len(args) > 0 {
			fmt.Fprintf(errOut, "error: %s takes no arguments (got %q)\n", cmd, args[0])
			return 2
		}
	}

	m, err := newServiceManager()
	if err != nil {
		fmt.Fprintln(errOut, "error:", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch cmd {
	case "install", "-d", "--daemon":
		return cmdInstall(ctx, m, service.InstallOptions{LAN: lan}, out, errOut)
	case "uninstall":
		return cmdUninstall(ctx, m, service.UninstallOptions{Purge: purge, DryRun: dryRun}, yes, out, errOut)
	case "stop":
		if err := m.Stop(ctx); err != nil {
			fmt.Fprintln(errOut, "error:", err)
			return 1
		}
		fmt.Fprintln(out, "NgodingMCP service stopped.")
		fmt.Fprintln(out, "It is still enabled, so it starts again at your next login (or boot, with lingering).")
		fmt.Fprintln(out, "Start it now with `ngodingmcp install`; turn it off for good with `ngodingmcp uninstall`.")
		return 0
	case "restart":
		if err := m.Restart(ctx); err != nil {
			fmt.Fprintln(errOut, "error:", err)
			return 1
		}
		fmt.Fprintf(out, "NgodingMCP service restarted. Web UI: %s\n", service.UIURL(m.Addr()))
		return 0
	case "status":
		return cmdStatus(ctx, m, out)
	case "logs":
		if err := m.Logs(ctx, lines, follow); err != nil && ctx.Err() == nil {
			fmt.Fprintln(errOut, "error:", err)
			return 1
		}
		return 0
	}
	fmt.Fprintf(errOut, "error: unknown service command %q\n", cmd)
	return 2
}

func promptYesNo(r *bufio.Reader, out io.Writer, question string) bool {
	fmt.Fprintf(out, "%s [y/N]: ", question)
	line, err := r.ReadString('\n')
	if err != nil && len(line) == 0 {
		return false
	}
	ans := strings.ToLower(strings.TrimSpace(line))
	return ans == "y" || ans == "yes"
}

func cmdUninstall(ctx context.Context, m serviceManager, opts service.UninstallOptions, yes bool, out, errOut io.Writer) int {
	if !opts.DryRun && !yes && isInteractiveTTY() {
		reader := bufio.NewReader(stdinReader)
		st := m.Status(ctx)
		if st.Installed {
			if !promptYesNo(reader, out, "Stop, disable, and remove systemd user unit ngodingmcp.service?") {
				fmt.Fprintln(out, "Cancelled.")
				return 0
			}
		}
		if !opts.Purge {
			opts.Purge = promptYesNo(reader, out, fmt.Sprintf("Also delete config, token, keys, history & snapshots (%s)?", m.ConfigDir()))
		} else {
			if !promptYesNo(reader, out, fmt.Sprintf("Permanently delete %s?", m.ConfigDir())) {
				fmt.Fprintln(out, "Cancelled.")
				return 0
			}
		}
	}

	res, err := m.Uninstall(ctx, opts)
	if err != nil {
		fmt.Fprintln(errOut, "error:", err)
		return 1
	}

	if res.DryRun {
		fmt.Fprintln(out, "Dry run — no changes made:")
		if res.UnitExisted {
			fmt.Fprintf(out, "  would stop, disable and remove %s\n", res.UnitPath)
		} else {
			fmt.Fprintf(out, "  unit not found (%s)\n", res.UnitPath)
		}
		if opts.Purge {
			if res.ConfigExisted {
				fmt.Fprintf(out, "  would remove %s\n", res.ConfigDir)
			} else {
				fmt.Fprintf(out, "  config dir not found (%s)\n", res.ConfigDir)
			}
		} else if res.ConfigExisted {
			fmt.Fprintf(out, "  would keep %s (use --purge to remove)\n", res.ConfigDir)
		}
		return 0
	}

	if res.UnitRemoved {
		fmt.Fprintf(out, "Removed systemd user unit: %s\n", res.UnitPath)
	} else {
		fmt.Fprintln(out, "NgodingMCP service unit was not installed.")
	}
	switch {
	case res.ConfigRemoved:
		fmt.Fprintf(out, "Removed config directory: %s\n", res.ConfigDir)
	case opts.Purge && !res.ConfigExisted:
		fmt.Fprintf(out, "Config directory was not present: %s\n", res.ConfigDir)
	case res.ConfigExisted:
		fmt.Fprintf(out, "Kept config directory: %s (re-run with --purge to remove it)\n", res.ConfigDir)
	}
	if res.BinaryPath != "" {
		fmt.Fprintf(out, "Binary was kept. To delete it too: rm %q\n", res.BinaryPath)
	}
	return 0
}

func cmdInstall(ctx context.Context, m serviceManager, opts service.InstallOptions, out, errOut io.Writer) int {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	res, err := m.InstallWithOptions(ctx, opts)
	if res != nil {
		switch res.Unit {
		case service.UnitCreated:
			fmt.Fprintln(out, "Wrote the systemd user unit ngodingmcp.service.")
		case service.UnitUpdated:
			if res.OldExe != "" {
				fmt.Fprintf(out, "Updated the unit: binary moved from %s.\n", res.OldExe)
			} else {
				fmt.Fprintln(out, "Updated the unit file.")
			}
		}
		if res.EnvCreated {
			fmt.Fprintln(out, "Created the env file with your token (owner-only).")
		}
		if res.EnvUpdated {
			fmt.Fprintf(out, "Set NGODINGMCP_ADDR=%s in %s for LAN access.\n", res.Addr, m.EnvFile())
		}
	}
	if err != nil {
		fmt.Fprintln(errOut, "error:", err)
		return 1
	}

	switch {
	case res.Restarted:
		fmt.Fprintln(out, "NgodingMCP service restarted with the new settings.")
	case res.WasActive:
		fmt.Fprintln(out, "NgodingMCP service is already running.")
	default:
		fmt.Fprintln(out, "NgodingMCP service started and enabled.")
	}
	// Status gets its own short timeout instead of inheriting whatever is
	// left of the 60s install budget.
	statusCtx, statusCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer statusCancel()
	st := m.Status(statusCtx)
	printAddresses(out, res.Addr, st)
	if config.LoadForRead().NeedsOnboarding() || res.PairingPIN != "" {
		if res.PairingPIN != "" {
			if lanURLs := service.LANURLs(res.Addr); len(lanURLs) > 0 {
				fmt.Fprintf(out, "  setup:     %s/onboarding\n", lanURLs[0])
				for _, u := range lanURLs[1:] {
					fmt.Fprintf(out, "             %s/onboarding\n", u)
				}
			} else {
				fmt.Fprintf(out, "  setup:     %s/onboarding\n", strings.TrimRight(service.UIURL(res.Addr), "/"))
			}
			fmt.Fprintf(out, "  pair PIN:  %s  (expires in 30m)\n", res.PairingPIN)
		} else {
			fmt.Fprintf(out, "  setup:     %s/onboarding\n", strings.TrimRight(service.UIURL(res.Addr), "/"))
			if opts.LAN {
				fmt.Fprintln(out, "  note:      re-run `ngodingmcp -d --lan` to generate a fresh 6-digit pairing PIN")
			}
		}
	}
	if opts.LAN {
		fmt.Fprintln(out, "  warning:   LAN mode binds HTTP without TLS on "+res.Addr+"; use only on trusted networks")
	}
	fmt.Fprintf(out, "  token:     NGODINGMCP_TOKEN in %s\n", m.EnvFile())
	for _, w := range st.Warnings {
		fmt.Fprintln(out, "  warning:  ", w)
	}
	if st.LingerKnown && !st.Linger {
		fmt.Fprintln(out)
		lingerCtx, lingerCancel := context.WithTimeout(context.Background(), 10*time.Second)
		err := m.EnableLinger(lingerCtx)
		lingerCancel()
		if err == nil {
			fmt.Fprintln(out, "Enabled systemd lingering so NgodingMCP stays running after logout and starts at boot.")
		} else {
			fmt.Fprintf(out, "Could not enable lingering automatically (%v).\n", err)
			fmt.Fprintln(out, "To keep it running after logout and start it at boot, run once:")
			fmt.Fprintln(out, "  sudo loginctl enable-linger $USER")
		}
	}
	fmt.Fprintln(out)
	fmt.Fprintln(out, "Manage it with: ngodingmcp status | ngodingmcp logs | ngodingmcp restart | ngodingmcp stop")
	return 0
}

func cmdStatus(ctx context.Context, m serviceManager, out io.Writer) int {
	st := m.Status(ctx)
	if !st.Installed {
		fmt.Fprintln(out, "NgodingMCP service: not set up. Run `ngodingmcp -d` to start it in the background.")
		return 3
	}
	state := st.State
	if st.Running() {
		state = "running"
	}
	fmt.Fprintf(out, "NgodingMCP service: %s (%s)\n", state, st.Enabled)
	if st.Running() {
		printAddresses(out, st.Addr, st)
	} else {
		fmt.Fprintf(out, "  address:   %s (not serving)\n", st.Addr)
	}
	if st.UnitExe != "" {
		fmt.Fprintf(out, "  binary:    %s\n", st.UnitExe)
	}
	switch {
	case st.LingerKnown && st.Linger:
		fmt.Fprintln(out, "  linger:    on (keeps running after logout)")
	case st.LingerKnown:
		fmt.Fprintln(out, "  linger:    off (stops at logout; `loginctl enable-linger $USER` to change)")
	}
	for _, w := range st.Warnings {
		fmt.Fprintln(out, "  warning:  ", w)
	}
	if !st.Running() {
		fmt.Fprintln(out, "Start it with `ngodingmcp -d`; see why it stopped with `ngodingmcp logs`.")
		return 3
	}
	return 0
}

func printAddresses(out io.Writer, addr string, st *service.Status) {
	fmt.Fprintf(out, "  web UI:    %s\n", service.UIURL(addr))
	fmt.Fprintf(out, "  MCP:       %s\n", service.MCPURL(addr))
	if st != nil && st.Workspace != "" {
		fmt.Fprintf(out, "  workspace: %s\n", st.Workspace)
	}
}
