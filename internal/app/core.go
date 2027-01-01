package app

// Core is the reusable MCP runtime: a workspace, the MCP server and the
// optional process/download helpers. It deliberately knows nothing about
// HTTP routing, authentication, the Web UI, the TUI or the systemd service,
// so the same construction can be reused by another front end or template.

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	mayamcpapi "github.com/neflalabs/mayamcp/api"

	"ngodingmcp/internal/audit"
	"ngodingmcp/internal/buildinfo"
	"ngodingmcp/internal/changehistory"
	"ngodingmcp/internal/config"
	"ngodingmcp/internal/fetch"
	"ngodingmcp/internal/handoff"
	"ngodingmcp/internal/logbuf"
	"ngodingmcp/internal/mcpserver"
	"ngodingmcp/internal/procman"
	"ngodingmcp/internal/runner"
	"ngodingmcp/internal/selfrestart"
	"ngodingmcp/internal/skills"
	"ngodingmcp/internal/store"
	"ngodingmcp/internal/updater"
	"ngodingmcp/internal/webui"
	"ngodingmcp/internal/workspace"
)

type Core struct {
	Workspace  *workspace.Workspace
	MCPServer  *mcp.Server
	Runner     *runner.Runner
	Audit      *audit.Logger
	Processes  *procman.Manager
	Downloader *fetch.Client
	Workspaces *workspaceManager
	Handoff    *handoff.Store
	Restarter  *selfrestart.Restarter
	Updater    *updater.Manager
	ToolCount  int
	Logger     *slog.Logger
	LogBuffer  *logbuf.Buffer
	Store      *store.Store
	Disabled   []mcpserver.Module
}

type changeHistoryCache struct {
	mu      sync.Mutex
	db      *store.Store
	buffers map[string]*changehistory.Buffer
}

func newChangeHistoryCache(db *store.Store) *changeHistoryCache {
	return &changeHistoryCache{
		db:      db,
		buffers: make(map[string]*changehistory.Buffer),
	}
}

func (c *changeHistoryCache) evict(root string) {
	if c == nil || root == "" {
		return
	}
	key := canonicalRoot(root)
	c.mu.Lock()
	delete(c.buffers, key)
	c.mu.Unlock()
}

func canonicalRoot(root string) string {
	abs, err := filepath.Abs(root)
	if err != nil {
		abs = root
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(real)
	}
	return filepath.Clean(abs)
}

func attachChangeHistory(cache *changeHistoryCache, ws *workspace.Workspace, logger *slog.Logger) {
	key := canonicalRoot(ws.Root())
	if cache != nil {
		cache.mu.Lock()
		if existing, ok := cache.buffers[key]; ok {
			cache.mu.Unlock()
			ws.SetChangeHistory(existing)
			return
		}
		cache.mu.Unlock()
	}
	histPath, err := changehistory.DefaultHistoryPath(key)
	if err != nil {
		return
	}
	snapDir, _ := changehistory.DefaultSnapshotDir(key)
	var chBuf *changehistory.Buffer
	if cache != nil && cache.db != nil {
		wsKey := changehistory.WorkspaceKey(key)
		importLegacyChangeHistory(cache.db, wsKey, histPath, logger)
		chBuf = changehistory.NewWithSink(
			newStoreChangeHistorySink(cache.db, wsKey),
			wsKey,
			snapDir,
			changehistory.DefaultCapacity,
		)
	} else {
		chBuf, err = changehistory.New(changehistory.Options{Path: histPath, SnapshotDir: snapDir})
		if err != nil {
			if logger != nil {
				logger.Warn("change history disabled: load failed", "err", err)
			}
			return
		}
	}
	if cache != nil {
		cache.mu.Lock()
		if existing, ok := cache.buffers[key]; ok {
			chBuf = existing
		} else {
			cache.buffers[key] = chBuf
		}
		cache.mu.Unlock()
	}
	ws.SetChangeHistory(chBuf)
}

// withDefaults resolves the empty fields shared by New and NewCore.
func (cfg Config) withDefaults() Config {
	if cfg.Addr == "" {
		cfg.Addr = config.DefaultAddr
	}
	if cfg.MaxFileBytes <= 0 {
		cfg.MaxFileBytes = 2 << 20
	}
	if cfg.Version == "" {
		cfg.Version = "dev"
	}
	return cfg
}

// NewCore prepares an MCP runtime without starting a listener or wiring any
// UI/auth layer. The caller can serve the returned MCPServer over any transport.
func NewCore(cfg Config) (*Core, error) {
	cfg = cfg.withDefaults()

	// The logger is now built by mayamcp's level-B helper; behaviour is the
	// same as before (text handler, info level, stderr by default).
	logger := mayamcpapi.NewLogger(mayamcpapi.LogOptions{
		Writer: cfg.LogWriter,
		Logger: cfg.Logger,
	})
	logBuf := logbuf.New(logbuf.DefaultCapacity)
	logger = slog.New(logbuf.NewHandler(logger.Handler(), logBuf))

	var dbStore *store.Store
	if !strings.EqualFold(strings.TrimSpace(cfg.DBFile), "off") {
		dbPath := strings.TrimSpace(cfg.DBFile)
		if dbPath == "" {
			dbPath = strings.TrimSpace(os.Getenv("NGODINGMCP_DB_PATH"))
		}
		if dbPath == "" {
			if p, perr := store.DefaultDBPath(); perr == nil {
				dbPath = p
			}
		}
		if dbPath != "" {
			st, serr := store.Open(dbPath)
			if serr != nil {
				// Fail closed: never fall back to legacy JSON/JSONL files when
				// the SQLite store is enabled but cannot be opened (prevents
				// resurrecting revoked tokens/keys/sessions).
				return nil, fmt.Errorf("open SQLite store %s: %w (set NGODINGMCP_DB_PATH=off to bypass)", dbPath, serr)
			}
			dbStore = st
			seedCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			recent, rerr := dbStore.LoadRecentSystemLogs(seedCtx, logbuf.DefaultCapacity)
			maxSeq, _ := dbStore.MaxSystemLogSeq(seedCtx)
			cancel()
			if rerr == nil && len(recent) > 0 {
				seeded := make([]logbuf.Entry, len(recent))
				for i, rec := range recent {
					seeded[i] = logbuf.Entry{
						Seq:      rec.Seq,
						Time:     rec.Time,
						Level:    rec.Level,
						Category: rec.Category,
						Msg:      rec.Msg,
						Attrs:    rec.Attrs,
					}
				}
				logBuf.Seed(seeded, maxSeq)
			}
			if cfgPath, cerr := config.Path(); cerr == nil {
				if ierr := importLegacyConfig(dbStore, cfgPath, logger); ierr != nil {
					_ = dbStore.Close()
					return nil, fmt.Errorf("import legacy config.json into SQLite: %w", ierr)
				}
			}
			logBuf.EnablePersistence(func(batch []logbuf.Entry) error {
				recs := make([]store.SystemLogRecord, len(batch))
				for i, e := range batch {
					recs[i] = store.SystemLogRecord{
						Seq:      e.Seq,
						Time:     e.Time,
						Level:    e.Level,
						Category: e.Category,
						Msg:      e.Msg,
						Attrs:    e.Attrs,
					}
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				return dbStore.InsertSystemLogs(ctx, recs)
			})
			config.SetBackend(newStoreConfigBackend(dbStore))
		}
	}

	disabled, err := mcpserver.ParseModules(cfg.DisableTools)
	if err != nil {
		return nil, err
	}
	ws, err := workspace.New(cfg.Root, cfg.MaxFileBytes)
	if err != nil {
		return nil, err
	}
	historyCache := newChangeHistoryCache(dbStore)
	ws.SetAllowSensitive(cfg.AllowSensitive)
	ws.SetLockScripts(cfg.LockScripts)
	attachChangeHistory(historyCache, ws, logger)
	if cfg.AllowSensitive {
		logger.Warn("sensitive-file protection is disabled (--allow-sensitive)")
	}

	restarter := selfrestart.New(logger)
	var sharedYoloUntil atomic.Int64

	buildRunner := func(root string) (*runner.Runner, error) {
		skillsDir, _ := skills.DefaultDir()
		customAllow := append([]string(nil), cfg.RunCustomAllow...)
		customDeny := append([]string(nil), cfg.RunCustomDeny...)
		effectiveTier := cfg.RunTier
		if roCfg, err := config.LoadReadOnly(); err == nil {
			if saved := findSavedByRoot(roCfg.Workspaces, root); saved != nil {
				if strings.TrimSpace(saved.RunTier) != "" {
					effectiveTier = strings.TrimSpace(saved.RunTier)
				}
				customAllow = append(customAllow, saved.CustomAllow...)
				customDeny = append(customDeny, saved.CustomDeny...)
			}
		}
		if len(cfg.RunAllowlist) > 0 || len(cfg.RunExactAllowlist) > 0 {
			return runner.New(runner.Options{
				Root:           root,
				Allowlist:      cfg.RunAllowlist,
				ExactAllowlist: cfg.RunExactAllowlist,
				CustomAllow:    customAllow,
				CustomDeny:     customDeny,
				Timeout:        cfg.RunTimeout,
				Restart:        restarter.Schedule,
				YoloUntil:      &sharedYoloUntil,
			})
		}
		tier := runner.TierOps
		if effectiveTier != "" {
			t, err := runner.ParseTier(effectiveTier)
			if err != nil {
				return nil, err
			}
			tier = t
		}
		return runner.New(runner.Options{
			Root:        root,
			Tier:        tier,
			CustomAllow: customAllow,
			CustomDeny:  customDeny,
			SkillsDir:   skillsDir,
			Timeout:     cfg.RunTimeout,
			Restart:     restarter.Schedule,
			YoloUntil:   &sharedYoloUntil,
		})
	}

	var cmdRunner *runner.Runner
	var procMgr *procman.Manager
	if cfg.AllowRun {
		if (len(cfg.RunAllowlist) > 0 || len(cfg.RunExactAllowlist) > 0) && cfg.RunTier != "" && logger != nil {
			logger.Warn("run-tier ignored because explicit --run-allow/--run-allow-exact override is active", "tier", cfg.RunTier)
		}
		cmdRunner, err = buildRunner(ws.Root())
		if err != nil {
			return nil, err
		}
		// StatePath is intentionally left unset so managed background processes
		// remain scoped to this server instance rather than restored across restarts.
		procMgr, err = procman.New(procman.Options{Root: ws.Root(), Runner: cmdRunner})
		if err != nil {
			return nil, err
		}
	} else if cfg.RunTier != "" && logger != nil {
		logger.Warn("run-tier ignored because --allow-run is false", "tier", cfg.RunTier)
	}

	var downloader *fetch.Client
	if cfg.AllowDownload {
		downloader = fetch.New(fetch.Options{
			MaxBytes:   cfg.DownloadMaxBytes,
			AllowHosts: cfg.DownloadAllowHosts,
		})
	}

	sessions := newSessionRegistry()
	if cfgPath, err := config.Path(); err == nil {
		legacySessionsPath := filepath.Join(filepath.Dir(cfgPath), "mcp-sessions.json")
		if dbStore != nil {
			importLegacyMCPSessions(dbStore, legacySessionsPath, logger)
			sessions.setStore(&mcpSessionSink{db: dbStore})
		} else {
			sessions.setStorePath(legacySessionsPath)
		}
		if err := sessions.load(); err != nil && logger != nil {
			logger.Warn("load sessions store", "err", err)
		}
	}
	pool := newWorkspacePool(func(settings workspace.Settings) (*poolEntry, error) {
		pws, err := workspace.New(settings.Root, settings.MaxRead)
		if err != nil {
			return nil, err
		}
		pws.SetAllowSensitive(settings.AllowSensitive)
		pws.SetLockScripts(cfg.LockScripts)
		attachChangeHistory(historyCache, pws, logger)
		var prun *runner.Runner
		var pprocs *procman.Manager
		if cfg.AllowRun {
			prun, err = buildRunner(pws.Root())
			if err != nil {
				return nil, err
			}
			pprocs, err = procman.New(procman.Options{Root: pws.Root(), Runner: prun})
			if err != nil {
				return nil, err
			}
		}
		pwsRoot := canonicalRoot(pws.Root())
		events, unsubscribe := pws.Subscribe()
		stopCh := make(chan struct{})
		var stopOnce sync.Once
		stopForward := func() {
			stopOnce.Do(func() {
				close(stopCh)
				unsubscribe()
			})
		}
		go func() {
			for {
				select {
				case <-stopCh:
					return
				case ev, ok := <-events:
					if !ok {
						return
					}
					if canonicalRoot(ws.Root()) == pwsRoot {
						ws.Notify(ev.Op, ev.Path, ev.From)
					}
				}
			}
		}()
		entry := &poolEntry{
			root:        pws.Root(),
			ws:          pws,
			procs:       pprocs,
			stopForward: stopForward,
		}
		entry.setRunner(prun)
		return entry, nil
	})
	pool.onEvict = historyCache.evict
	// Do not seed the pool with ws/runner/procs: those pointers belong to
	// the Web UI's active workspace and are mutated when the user switches
	// workspace there. Each MCP session gets its own pool entry instead, so a
	// Web UI switch cannot move an active MCP client to another root.

	wsManager := &workspaceManager{
		store:        packageConfigStore{},
		ws:           ws,
		runner:       cmdRunner,
		procs:        procMgr,
		defaults:     webui.WorkspaceDefaults{AllowSensitive: cfg.AllowSensitive, MaxFileBytes: ws.MaxRead()},
		logger:       logger,
		sessions:     sessions,
		pool:         pool,
		historyCache: historyCache,
		buildRunner:  buildRunner,
	}

	var auditLogger *audit.Logger
	if cfg.AuditFile != "off" && cfg.AuditFile != "none" {
		if dbStore != nil && cfg.AuditFile == "" {
			if p, aerr := audit.DefaultAuditPath(); aerr == nil {
				importLegacyAudit(dbStore, p, logger)
			}
			auditLogger = audit.NewWithSink(newStoreAuditSink(dbStore))
		} else {
			auditPath := cfg.AuditFile
			if auditPath == "" {
				if p, aerr := audit.DefaultAuditPath(); aerr == nil {
					auditPath = p
				}
			}
			if auditPath != "" {
				auditLogger = audit.New(auditPath)
			}
		}
	}
	var handoffStore *handoff.Store
	if hdir, herr := handoff.DefaultDir(); herr == nil && hdir != "" {
		handoffStore = handoff.NewStore(hdir)
	} else if herr != nil {
		logger.Warn("handoff store disabled", "err", herr)
	}
	toolOpts := mcpserver.Options{
		Runner:     cmdRunner,
		Processes:  procMgr,
		Downloader: downloader,
		Workspaces: wsManager,
		Handoff:    handoffStore,
		Disabled:   disabled,
		Logger:     logger,
		Audit:      auditLogger,
	}
	name, title, _, _, instructions := mcpserver.ResolveDefaults(toolOpts)
	_, _, _, namespace, _ := mcpserver.ResolveDefaults(toolOpts)

	// C-lite adoption: mayamcp owns identity, logging and the hook lifecycle;
	// ngodingmcp supplies domain tools, resources and middleware.
	mayamcpCore := mayamcpapi.NewCore(mayamcpapi.Config{
		Name:         name,
		Title:        title,
		Version:      cfg.Version,
		Instructions: instructions,
		Logger:       logger,
		// ngodingmcp's activity middleware understands its _meta exit codes.
		DisableActivityMiddleware: true,
		Register: func(s *mcp.Server) {
			mcpserver.RegisterTools(s, ws, toolOpts)
		},
		RegisterResources: func(s *mcp.Server) {
			mcpserver.RegisterResources(s, ws, toolOpts)
		},
		// AddReceivingMiddleware runs the first entry first (outermost), so
		// Hold must precede SafeError: path scrubbing then happens while the
		// workspace is still held and cannot race with a switch.
		Middleware: []mcp.Middleware{
			mcpserver.ScopeMiddleware(),
			mcpserver.SessionMiddleware(wsManager),
			mcpserver.HoldWorkspaceMiddleware(ws),
			mcpserver.SafeErrorMiddleware(ws),
			mcpserver.ActivityMiddleware(logger, namespace),
			mcpserver.AuditMiddleware(auditLogger, namespace),
		},
	})
	mcpServer := mayamcpCore.Server
	if len(disabled) > 0 {
		logger.Info("tool modules disabled", "modules", cfg.DisableTools)
	}
	toolCount, err := mayamcpapi.CountTools(context.Background(), mcpServer)
	if err != nil {
		// Only the TUI summary uses the count; never fail startup over it.
		logger.Warn("count tools", "err", err)
		toolCount = 0
	}

	var statePath string
	var stateStore updater.StateStore
	if dbStore != nil {
		if sp, serr := updater.DefaultStatePath(); serr == nil {
			importLegacyUpdaterState(dbStore, sp, logger)
		}
		stateStore = &updaterStateSink{db: dbStore}
	} else {
		var stateErr error
		statePath, stateErr = updater.DefaultStatePath()
		if stateErr != nil {
			logger.Warn("updater state disabled", "err", stateErr)
		}
	}
	upd := updater.New(updater.Options{
		Logger:     logger,
		StatePath:  statePath,
		StateStore: stateStore,
		InUnit:     func() bool { return selfrestart.InUnit("/proc/self/cgroup", selfrestart.Unit) },
		Restart:    restarter.Schedule,
		AutoCheck: func() bool {
			c := config.LoadForRead()
			if c.AutoUpdateCheck != nil {
				return *c.AutoUpdateCheck
			}
			_, isDev := updater.Classify(buildinfo.Get())
			return !isDev
		},
	})

	return &Core{
		Workspace:  ws,
		MCPServer:  mcpServer,
		Runner:     cmdRunner,
		Audit:      auditLogger,
		Processes:  procMgr,
		Downloader: downloader,
		Workspaces: wsManager,
		Handoff:    handoffStore,
		Restarter:  restarter,
		Updater:    upd,
		ToolCount:  toolCount,
		Logger:     logger,
		LogBuffer:  logBuf,
		Store:      dbStore,
		Disabled:   disabled,
	}, nil
}
