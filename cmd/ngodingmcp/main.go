// Command ngodingmcp runs a sandboxed text-editor MCP server over HTTP, with an
// embedded web UI and an optional terminal control panel.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"ngodingmcp/internal/app"
	"ngodingmcp/internal/buildinfo"
	"ngodingmcp/internal/config"
	"ngodingmcp/internal/mcpserver"
	"ngodingmcp/internal/service"
	"ngodingmcp/internal/tui"
)

const usageText = `NgodingMCP by NeflaLabs — sandboxed text-editor MCP server

Usage:
  ngodingmcp <command> [flags]

App commands:
  serve [flags]      Start the HTTP server in the foreground
  tui [flags]        Open the terminal control panel (--root, --addr, --token, --lan)
  password <cmd>     Set or reset the Web UI admin password (set, reset)
  key [subcommand]   Manage API keys
  export [--out f]   Export portable config bundle (no workspaces)
  import [flags] f   Import portable config bundle (dry-run supported)
  version            Print the version, commit and build time
  help               Show this help

Service commands (systemd user service, no root needed):
  install  (-d)      Install/refresh the service, start it and print the web UI
                     Flags: --lan (bind 0.0.0.0 and print a 6-digit setup PIN)
  status             Show service status and URLs
  logs [flags]       Show service logs (-n 50, --no-follow)
  restart            Restart the service (e.g. after a rebuild)
  stop               Stop the service (stays enabled for next login)
  uninstall [flags]  Remove the service unit (interactive in TTY)
                     Flags: --purge, --yes/-y, --dry-run

Run "ngodingmcp serve --help" to see all server, security, and env flags.
Settings are loaded from ~/.config/ngodingmcp/config.json; flags and
NGODINGMCP_* environment variables override it.
`

func main() {
	args := os.Args[1:]

	if len(args) == 0 {
		fmt.Print(usageText)
		return
	}

	switch args[0] {
	case "serve":
		runServerOrDie(args[1:])
	case "tui":
		runTUIOrDie(args[1:])
	case "password":
		os.Exit(runPasswordCommand(args[1:], os.Stdin, os.Stdout, os.Stderr))
	case "key":
		os.Exit(runKeyCommand(args[1:], os.Stdout, os.Stderr))
	case "export":
		os.Exit(runExportCommand(args[1:], os.Stdout, os.Stderr))
	case "import":
		os.Exit(runImportCommand(args[1:], os.Stdin, os.Stdout, os.Stderr))
	case "install", "-d", "--daemon", "uninstall", "stop", "restart", "status", "logs":
		os.Exit(runServiceCommand(args[0], args[1:], os.Stdout, os.Stderr))
	case "version", "-version", "--version", "-v":
		fmt.Print(buildinfo.Get().Details())
	case "help", "-h", "--help":
		fmt.Print(usageText)
	default:
		if strings.HasPrefix(args[0], "-") {
			// Backward compatibility: `ngodingmcp --addr ...` starts the server.
			runServerOrDie(args)
			return
		}
		fmt.Fprintf(os.Stderr, "error: unknown command %q\n\n%s", args[0], usageText)
		os.Exit(2)
	}
}

func runTUIOrDie(args []string) {
	root, addr, token, err := parseTUIFlags(args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(2)
	}
	if err := runTUI(root, addr, token); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
func runTUI(root, addr, token string) error {
	model := tui.NewWithPreset(buildinfo.Version(), root, addr, token)
	if err := model.ConfigError(); err != nil {
		// Same rule as `serve`: a malformed NGODINGMCP_* variable is
		// reported, not silently ignored.
		return err
	}
	if mgr, err := service.New(); err == nil {
		// Only consulted when the port is taken, to say the service holds it.
		model.SetServiceProbe(func() bool {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			return mgr.Running(ctx)
		})
	}
	p := tea.NewProgram(model, tea.WithAltScreen())
	_, err := p.Run()
	return err
}

// serverOptions holds the parsed server configuration.
type serverOptions struct {
	addr           string
	root           string
	token          string
	maxFileBytes   int64
	allowRun       bool
	runTier        string
	runTierLocked  bool
	runCustomAllow []string
	runCustomDeny  []string
	runAllow       string
	runExact       string
	runTimeout     time.Duration
	// allowSensitive disables the sensitive-file guard (.env, keys, .git).
	allowSensitive bool
	// lockScripts blocks mutations to package.json, Makefile, *.mk, and hook dirs.
	lockScripts bool
	// download_file (opt-in) and web UI upload limits.
	allowDownload    bool
	downloadHosts    string
	downloadMaxBytes int64
	uploadMaxBytes   int64
	// OAuth (enabled by default) and the external base URL for its issuer.
	publicURL      string
	oauth          bool
	trustedProxies string
	// Core tool modules left out of tools/list (comma-separated).
	disableTools string
	authMode     string
	uiReadOnly   bool
	auditFile    string
	quickTunnel  bool
}

func parseServerFlags(args []string) (*serverOptions, error) {
	cleanupStore, _, serr := attachConfigStore(false)
	if serr != nil {
		return nil, serr
	}
	defer cleanupStore()

	opts := &serverOptions{}
	fs := flag.NewFlagSet("ngodingmcp serve", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)

	// Defaults come from the environment, then config.json, then built-ins
	// (config.Resolve, shared with the TUI); flags override them. A
	// malformed variable aborts startup with its name instead of silently
	// falling back (e.g. NGODINGMCP_OAUTH=yes used to silently disable
	// OAuth).
	s, err := config.Resolve(config.LoadForRead())
	if err != nil {
		return nil, err
	}

	fs.StringVar(&opts.addr, "addr", s.Addr, "HTTP listen address")
	fs.StringVar(&opts.root, "root", s.Root, "workspace root directory (created if missing)")
	fs.StringVar(&opts.token, "token", s.Token, "shared auth token (generated if empty)")
	fs.Int64Var(&opts.maxFileBytes, "max-file-bytes", 2<<20, "maximum file size read by tools, in bytes")

	fs.BoolVar(&opts.allowRun, "allow-run", s.AllowRun, "enable the opt-in run_command and background process tools")
	fs.StringVar(&opts.runTier, "run-tier", s.RunTier, "cumulative command tier for run_command: read, build, or ops (default ops)")
	opts.runCustomAllow = s.RunCustomAllow
	opts.runCustomDeny = s.RunCustomDeny
	fs.StringVar(&opts.runAllow, "run-allow", s.RunAllow, "override the built-in command prefixes allowed for run_command")
	fs.StringVar(&opts.runExact, "run-allow-exact", s.RunExact, "override the built-in exact commands allowed for run_command")
	fs.DurationVar(&opts.runTimeout, "run-timeout", s.RunTimeout, "per-command timeout for run_command")
	fs.BoolVar(&opts.allowSensitive, "allow-sensitive", s.AllowSensitive, "allow tools to read, list and edit sensitive files (.env, keys, .git internals)")
	fs.BoolVar(&opts.lockScripts, "lock-scripts", s.LockScripts, "block writes to build manifests, Makefiles, and hook dirs (package.json, Makefile, *.mk, .husky, .githooks)")

	fs.BoolVar(&opts.allowDownload, "allow-download", s.AllowDownload, "enable the opt-in download_file tool (https, public hosts only)")
	fs.StringVar(&opts.downloadHosts, "download-allow-host", s.DownloadHosts, "limit download_file to these hosts (comma-separated); empty means any public host")
	fs.Int64Var(&opts.downloadMaxBytes, "download-max-bytes", s.DownloadMaxBytes, "maximum size per download_file call, in bytes")
	fs.Int64Var(&opts.uploadMaxBytes, "upload-max-bytes", s.UploadMaxBytes, "maximum size per file uploaded through the web UI, in bytes")
	fs.StringVar(&opts.publicURL, "public-url", s.PublicURL, "external base URL of this server (e.g. \"https://mcp.example.com\"); used as the OAuth issuer/resource identifier")
	fs.BoolVar(&opts.oauth, "oauth", s.OAuth, "enable the embedded OAuth authorization server for /mcp (static token still works)")
	fs.StringVar(&opts.trustedProxies, "trusted-proxy", s.TrustedProxies, "comma-separated peers whose X-Forwarded-Proto header is honored when deriving the OAuth issuer behind a TLS-terminating proxy (default \"loopback\"); keywords: loopback, private, none; otherwise CIDR blocks or IPs")

	fs.StringVar(&opts.disableTools, "disable-tools", s.DisableTools, "comma-separated core tool modules to leave out of tools/list: "+strings.Join(mcpserver.ModuleNames(), ", "))
	fs.StringVar(&opts.authMode, "auth-mode", s.AuthMode, "accepted auth methods: mixed (default), token, apikey, oauth")
	fs.BoolVar(&opts.uiReadOnly, "ui-read-only", false, "restrict Web UI sessions to workspace:read")
	fs.StringVar(&opts.auditFile, "audit-file", s.AuditFile, "path to audit JSONL file (\"off\" to disable)")
	fs.BoolVar(&opts.quickTunnel, "quick-tunnel", false, "start an optional ephemeral Cloudflare Quick Tunnel for this foreground run (requires cloudflared in PATH or ~/.local/bin)")

	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	opts.runTierLocked = s.RunTierLocked
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "run-tier" {
			opts.runTierLocked = true
		}
	})
	if fs.NArg() > 0 {
		return nil, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if opts.downloadMaxBytes <= 0 || opts.uploadMaxBytes <= 0 {
		return nil, errors.New("-download-max-bytes and -upload-max-bytes must be positive")
	}
	return opts, nil
}

func parseTUIFlags(args []string) (root, addr, token string, err error) {
	fs := flag.NewFlagSet("ngodingmcp tui", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)

	fs.StringVar(&root, "root", "", "preset workspace root")
	fs.StringVar(&addr, "addr", "", "preset listen address")
	fs.StringVar(&token, "token", "", "preset auth token")
	var lan bool
	fs.BoolVar(&lan, "lan", false, "bind to 0.0.0.0 so devices on the LAN can reach the server")

	if err := fs.Parse(args); err != nil {
		return "", "", "", err
	}
	if fs.NArg() > 0 {
		return "", "", "", fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if lan && strings.TrimSpace(addr) == "" {
		addr = "0.0.0.0:8080"
		cleanupStore, _, serr := attachConfigStore(false)
		if serr != nil {
			return "", "", "", serr
		}
		if s, rerr := config.Resolve(config.LoadForRead()); rerr == nil && strings.TrimSpace(s.Addr) != "" {
			if _, port, perr := net.SplitHostPort(strings.TrimSpace(s.Addr)); perr == nil && port != "" {
				addr = "0.0.0.0:" + port
			}
		}
		cleanupStore()
	}
	return root, addr, token, nil
}

func runServerOrDie(args []string) {
	opts, err := parseServerFlags(args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(2)
	}
	if err := runServer(opts); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func runServer(opts *serverOptions) error {
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	srv, err := app.New(app.Config{
		Addr:               opts.addr,
		Root:               opts.root,
		Token:              opts.token,
		AdminPasswordHash:  "",
		MaxFileBytes:       opts.maxFileBytes,
		AllowRun:           opts.allowRun,
		RunTier:            opts.runTier,
		RunTierLocked:      opts.runTierLocked,
		RunCustomAllow:     opts.runCustomAllow,
		RunCustomDeny:      opts.runCustomDeny,
		AllowSensitive:     opts.allowSensitive,
		LockScripts:        opts.lockScripts,
		RunAllowlist:       config.SplitList(opts.runAllow),
		RunExactAllowlist:  config.SplitList(opts.runExact),
		RunTimeout:         opts.runTimeout,
		AllowDownload:      opts.allowDownload,
		DownloadAllowHosts: config.SplitList(opts.downloadHosts),
		DownloadMaxBytes:   opts.downloadMaxBytes,
		UploadMaxBytes:     opts.uploadMaxBytes,
		PublicURL:          opts.publicURL,
		OAuthDisabled:      !opts.oauth,
		TrustedProxies:     config.SplitList(opts.trustedProxies),
		DisableTools:       config.SplitList(opts.disableTools),
		AuthMode:           opts.authMode,
		UIReadOnly:         opts.uiReadOnly,
		AuditFile:          opts.auditFile,
		Version:            buildinfo.Version(),
		Logger:             logger,
	})
	if err != nil {
		return err
	}
	if err := srv.Start(); err != nil {
		if app.IsAddrInUse(err) {
			return fmt.Errorf("port %s is already in use; if the background service runs, "+
				"use it (ngodingmcp status) or stop it first (ngodingmcp stop): %w", opts.addr, err)
		}
		return err
	}

	printBanner(srv)

	if opts.quickTunnel {
		st, terr := srv.StartQuickTunnel()
		if terr != nil {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = srv.Shutdown(shutdownCtx)
			return fmt.Errorf("quick tunnel: %w", terr)
		}
		logger.Info("quick tunnel started (ephemeral)", "url", st.URL, "mcp_url", st.MCPURL)
		fmt.Fprintf(os.Stderr, "  tunnel:    %s (ephemeral)\n", st.URL)
		fmt.Fprintf(os.Stderr, "  tunnel MCP:%s\n", " "+st.MCPURL)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv.StartUpdateChecker(ctx)

	select {
	case <-ctx.Done():
		logger.Info("shutting down")
	case err := <-srv.Err():
		// The HTTP listener died; shut down background workers/processes before
		// exiting so the service manager can restart cleanly.
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
		return fmt.Errorf("HTTP listener failed: %w", err)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

func printBanner(srv *app.Server) {
	info := buildinfo.Get()
	fmt.Fprintf(os.Stderr, "\nNgodingMCP %s (NeflaLabs)\n", info.Version())
	if built := info.Built(); built != "" {
		fmt.Fprintf(os.Stderr, "  built:     %s\n", built)
	}
	fmt.Fprintf(os.Stderr, "  workspace: %s\n", srv.Root())
	fmt.Fprintf(os.Stderr, "  web UI:    %s\n", srv.UIURL())
	fmt.Fprintf(os.Stderr, "  MCP:       %s\n", srv.MCPURL())
	if srv.DownloadEnabled() {
		fmt.Fprintf(os.Stderr, "  download:  download_file enabled (https, public hosts only)\n")
	}
	if srv.TokenGenerated() {
		fmt.Fprintf(os.Stderr, "  token:     %s  (generated for this run)\n", srv.Token())
	} else if srv.Token() == "" {
		fmt.Fprintf(os.Stderr, "  auth:      admin password active (use API keys or client tokens for /mcp)\n")
	} else {
		fmt.Fprintf(os.Stderr, "  token:     (from flag/env)\n")
	}
	fmt.Fprintf(os.Stderr, "\n  Tip: run `ngodingmcp tui` for an interactive control panel.\n\n")
}
