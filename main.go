// Command ngodingmcp runs a sandboxed text-editor MCP server over HTTP, with an
// embedded web UI and an optional terminal control panel.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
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
  ngodingmcp                    Show this help
  ngodingmcp serve [flags]      Start the HTTP server in the foreground, without the TUI
                                (what the background service runs)
  ngodingmcp tui [flags]        Open the terminal control panel
  ngodingmcp version            Print the version, commit and build time
  ngodingmcp help               Show this help

Background service (systemd user service, no root needed):
  ngodingmcp -d                 Install or refresh the service, start it and print the web UI
  ngodingmcp status             Is it running, and where
  ngodingmcp logs [-n 50] [--no-follow]
                                Show the service log (follows new lines by default)
  ngodingmcp restart            Restart it, e.g. after a rebuild or an env file edit
  ngodingmcp stop               Stop it (it stays enabled for the next login)

Core flags:
  --addr string                 HTTP listen address (default "127.0.0.1:8080")
  --root string                 workspace root directory, created if missing
  --token string                shared auth token; generated when empty
  --public-url string           external base URL (e.g. "https://mcp.example.com")
                                for OAuth issuer/resource identifier

Opt-in feature flags:
  --allow-run                   enable run_command and background process tools
  --allow-sensitive             allow reading/editing sensitive files (.env, keys, .git)
  --allow-download              enable download_file tool (https, public hosts only)

Advanced flags (usually set via config.json or env):
  --max-file-bytes int          max file size read by tools, in bytes (default 2097152)
  --run-allow string            override built-in command prefixes (comma-separated)
  --run-allow-exact string      override built-in exact commands (no extra args)
  --run-timeout duration        per-command timeout for run_command (default 1m0s)
  --download-allow-host string  limit download_file hosts (comma-separated;
                                "*.example.com" for subdomains); empty = any public host
  --download-max-bytes int      max size per download_file call (default 20971520)
  --upload-max-bytes int        max size per web UI file upload (default 20971520)
  --trusted-proxy string        peers whose X-Forwarded-Proto is honored (default "loopback");
                                keywords: loopback, private, none; or CIDR/IP list
  --oauth                       enable embedded OAuth server for /mcp (default true);
                                disable with --oauth=false
  --disable-tools string        comma-separated core tool modules to omit from tools/list

Control panel flags (ngodingmcp tui):
  --root string                 preset workspace root
  --addr string                 preset listen address
  --token string                preset auth token

Environment: NGODINGMCP_ADDR, NGODINGMCP_ROOT, NGODINGMCP_TOKEN,
             NGODINGMCP_PUBLIC_URL, NGODINGMCP_ALLOW_RUN, NGODINGMCP_RUN_ALLOWLIST,
             NGODINGMCP_RUN_ALLOWLIST_EXACT, NGODINGMCP_RUN_TIMEOUT,
             NGODINGMCP_ALLOW_SENSITIVE, NGODINGMCP_ALLOW_DOWNLOAD,
             NGODINGMCP_DOWNLOAD_ALLOW_HOSTS, NGODINGMCP_DOWNLOAD_MAX_BYTES,
             NGODINGMCP_UPLOAD_MAX_BYTES, NGODINGMCP_TRUSTED_PROXIES,
             NGODINGMCP_OAUTH, NGODINGMCP_DISABLE_TOOLS

Settings are also loaded from ~/.config/ngodingmcp/config.json (see "ngodingmcp tui");
flags and environment variables override it.

Examples:
  ngodingmcp serve --root ~/project --addr 127.0.0.1:8080
  ngodingmcp serve --allow-run
  ngodingmcp serve --allow-run --run-allow "go build,go test"
  ngodingmcp serve --allow-download --download-max-bytes 52428800
  ngodingmcp tui --root ~/project
  NGODINGMCP_TOKEN=secret ngodingmcp serve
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
	case "key":
		os.Exit(runKeyCommand(args[1:], os.Stdout, os.Stderr))
	case "-d", "--daemon", "stop", "restart", "status", "logs":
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
	keysFile     string
	uiReadOnly   bool
	auditFile    string
}

func parseServerFlags(args []string) (*serverOptions, error) {
	opts := &serverOptions{}
	fs := flag.NewFlagSet("ngodingmcp serve", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)

	// Defaults come from the environment, then config.json, then built-ins
	// (config.Resolve, shared with the TUI); flags override them. A
	// malformed variable aborts startup with its name instead of silently
	// falling back (e.g. NGODINGMCP_OAUTH=yes used to silently disable
	// OAuth).
	s, err := config.Resolve(config.Load())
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

	fs.BoolVar(&opts.allowDownload, "allow-download", s.AllowDownload, "enable the opt-in download_file tool (https, public hosts only)")
	fs.StringVar(&opts.downloadHosts, "download-allow-host", s.DownloadHosts, "limit download_file to these hosts (comma-separated); empty means any public host")
	fs.Int64Var(&opts.downloadMaxBytes, "download-max-bytes", s.DownloadMaxBytes, "maximum size per download_file call, in bytes")
	fs.Int64Var(&opts.uploadMaxBytes, "upload-max-bytes", s.UploadMaxBytes, "maximum size per file uploaded through the web UI, in bytes")
	fs.StringVar(&opts.publicURL, "public-url", s.PublicURL, "external base URL of this server (e.g. \"https://mcp.example.com\"); used as the OAuth issuer/resource identifier")
	fs.BoolVar(&opts.oauth, "oauth", s.OAuth, "enable the embedded OAuth authorization server for /mcp (static token still works)")
	fs.StringVar(&opts.trustedProxies, "trusted-proxy", s.TrustedProxies, "comma-separated peers whose X-Forwarded-Proto header is honored when deriving the OAuth issuer behind a TLS-terminating proxy (default \"loopback\"); keywords: loopback, private, none; otherwise CIDR blocks or IPs")

	fs.StringVar(&opts.disableTools, "disable-tools", s.DisableTools, "comma-separated core tool modules to leave out of tools/list: "+strings.Join(mcpserver.ModuleNames(), ", "))
	fs.StringVar(&opts.authMode, "auth-mode", os.Getenv("NGODINGMCP_AUTH_MODE"), "accepted auth methods: mixed (default), token, apikey, oauth")
	fs.StringVar(&opts.keysFile, "keys-file", os.Getenv("NGODINGMCP_KEYS_FILE"), "path to API keys JSON file")
	fs.BoolVar(&opts.uiReadOnly, "ui-read-only", false, "restrict Web UI sessions to workspace:read")
	fs.StringVar(&opts.auditFile, "audit-file", os.Getenv("NGODINGMCP_AUDIT_FILE"), "path to audit JSONL file (\"off\" to disable)")

	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "run-tier" {
			opts.runTierLocked = true
		}
	})
	if strings.TrimSpace(os.Getenv("NGODINGMCP_RUN_TIER")) != "" {
		opts.runTierLocked = true
	}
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

	if err := fs.Parse(args); err != nil {
		return "", "", "", err
	}
	if fs.NArg() > 0 {
		return "", "", "", fmt.Errorf("unexpected argument %q", fs.Arg(0))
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
		MaxFileBytes:       opts.maxFileBytes,
		AllowRun:           opts.allowRun,
		RunTier:            opts.runTier,
		RunTierLocked:      opts.runTierLocked,
		RunCustomAllow:     opts.runCustomAllow,
		RunCustomDeny:      opts.runCustomDeny,
		AllowSensitive:     opts.allowSensitive,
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
		KeysFile:           opts.keysFile,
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

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	select {
	case <-ctx.Done():
		logger.Info("shutting down")
	case err := <-srv.Err():
		// The HTTP listener died; there is nothing left to serve, so exit
		// (runServerOrDie maps this to status 1 and the service manager
		// restarts us).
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
	} else {
		fmt.Fprintf(os.Stderr, "  token:     (from flag/env)\n")
	}
	fmt.Fprintf(os.Stderr, "\n  Tip: run `ngodingmcp tui` for an interactive control panel.\n\n")
}
