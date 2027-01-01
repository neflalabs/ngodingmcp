package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"ngodingmcp/internal/config"
	"ngodingmcp/internal/handoff"
	"ngodingmcp/internal/mcpserver"
	"ngodingmcp/internal/procman"
	"ngodingmcp/internal/runner"
	"ngodingmcp/internal/webui"
	"ngodingmcp/internal/workspace"
)

// Limits for the workspace selector.
const (
	maxWorkspaceName  = 48
	maxSavedWorkspace = 50
	// switchWait is how long a switch waits for running tool calls and
	// requests; processGrace is how long each process gets to stop.
	switchWait   = 15 * time.Second
	processGrace = 5 * time.Second
)

// configStore is the slice of config the workspace manager needs. Keeping it
// behind a field avoids direct calls to the config singleton in this file.
type configStore interface {
	Load() config.Config
	Update(fn func(*config.Config)) error
}

// packageConfigStore delegates to the config package used by the CLI and TUI.
type packageConfigStore struct{}

func (packageConfigStore) Load() config.Config {
	if c, err := config.LoadReadOnly(); err == nil {
		return c
	}
	return config.LoadForRead()
}
func (packageConfigStore) Update(fn func(*config.Config)) error {
	return config.Update(fn)
}

// workspaceManager implements webui.Workspaces. Saved workspaces live in the
// config file (config.Config.Workspaces); settings left empty inherit the
// global defaults the server was started with.
type workspaceManager struct {
	mu           sync.Mutex // serializes config writes and switches
	store        configStore
	ws           *workspace.Workspace
	runner       *runner.Runner   // nil when run_command is off
	procs        *procman.Manager // nil when run_command is off
	defaults     webui.WorkspaceDefaults
	logger       *slog.Logger
	sessions     *sessionRegistry
	pool         *workspacePool
	historyCache *changeHistoryCache
	buildRunner  func(root string) (*runner.Runner, error)
	// labelForSession maps a per-client session ID ("tok-<hex>") to its
	// configured token label for the UI and session_info tool. Nil is safe.
	labelForSession func(string) string

	discoverMu    sync.Mutex
	discoverKey   string
	discoverUntil time.Time
	discoverItems []config.SavedWorkspace
}

var _ webui.Workspaces = (*workspaceManager)(nil)
var _ webui.WorkspaceResolver = (*workspaceManager)(nil)
var _ webui.SessionEventSource = (*workspaceManager)(nil)
var _ mcpserver.WorkspaceSwitcher = (*workspaceManager)(nil)
var _ mcpserver.WorkspaceRegistrar = (*workspaceManager)(nil)
var _ mcpserver.CrossWorkspaceCopier = (*workspaceManager)(nil)
var _ mcpserver.SessionResolver = (*workspaceManager)(nil)
var _ mcpserver.NamedWorkspaceResolver = (*workspaceManager)(nil)

// SubscribeSessions exposes session-registry changes to the Web UI event
// stream so the Active Sessions panel updates when MCP clients connect,
// switch workspace, or disappear.
func (m *workspaceManager) SubscribeSessions() (<-chan struct{}, func()) {
	if m.sessions == nil {
		return nil, func() {}
	}
	return m.sessions.subscribe()
}

func (m *workspaceManager) ResolveSession(id string) (mcpserver.SessionContext, bool) {
	root := m.ws.Root()
	name := ""
	label := ""
	explicit := false
	registered := false
	storedRoot, storedName, storedLabel := "", "", ""
	if id != "" && m.sessions != nil {
		if st, ok := m.sessions.get(id); ok {
			registered = true
			storedRoot, storedName, storedLabel = st.Root, st.Name, st.Label
			label = st.Label
			explicit = st.Explicit
			// Explicitly switched sessions keep their own workspace. Sessions
			// that never called switch_workspace follow the Web UI active
			// workspace dynamically.
			if explicit && st.Root != "" {
				root = st.Root
				name = st.Name
			}
		}
	}
	if id != "" && m.labelForSession != nil {
		if l := m.labelForSession(id); l != "" {
			label = l
		}
	}
	if name == "" {
		for _, s := range m.store.Load().Workspaces {
			if s.Path == root {
				name = s.Name
				break
			}
		}
	}
	if id != "" && m.sessions != nil {
		changed := !registered || label != storedLabel || (!explicit && (root != storedRoot || name != storedName))
		if changed {
			m.sessions.set(id, root, name, label, explicit)
		}
	}
	if m.pool != nil {
		e, ok := m.pool.get(root)
		if !ok {
			settings := m.settingsForRoot(root)
			if created, err := m.pool.getOrCreate(settings); err == nil {
				e, ok = created, true
			} else if m.logger != nil {
				m.logger.Warn("create session workspace entry", "root", root, "err", err)
			}
		}
		if ok && e.ws != nil {
			return mcpserver.SessionContext{
				ID:        id,
				Name:      name,
				Label:     label,
				Workspace: e.ws,
				Runner:    e.getRunner(),
				Processes: e.procs,
				WriteMu:   &e.writeMu,
			}, true
		}
	}
	return mcpserver.SessionContext{
		ID:        id,
		Name:      name,
		Label:     label,
		Workspace: m.ws,
		Runner:    m.runner,
		Processes: m.procs,
	}, true
}

// settingsForRoot resolves the runtime settings for a workspace root, using
// the saved workspace overrides when present and the global defaults otherwise.
func (m *workspaceManager) settingsForRoot(root string) workspace.Settings {
	for _, s := range m.store.Load().Workspaces {
		if s.Path == root {
			out := m.settingsFor(s)
			out.Root = root
			return out
		}
	}
	return workspace.Settings{
		Root:           root,
		MaxRead:        m.defaults.MaxFileBytes,
		AllowSensitive: m.defaults.AllowSensitive,
	}
}

func (m *workspaceManager) activeRootForSession(ctx context.Context) string {
	if sid := mcpserver.SessionIDFromContext(ctx); sid != "" && m.sessions != nil {
		if st, ok := m.sessions.get(sid); ok && st.Explicit && st.Root != "" {
			return st.Root
		}
	}
	return m.ws.Root()
}

// ListWorkspaceRoots returns saved and discovered workspaces with canonical
// roots for internal handoff elsewhere checks.
func (m *workspaceManager) ListWorkspaceRoots() []handoff.NamedWorkspace {
	m.mu.Lock()
	defer m.mu.Unlock()

	cfg := m.store.Load()
	saved := cfg.Workspaces
	discovered := discoverWorkspaces(cfg.WorkspaceRoots, saved)
	out := make([]handoff.NamedWorkspace, 0, len(saved)+len(discovered))
	seen := make(map[string]bool, len(saved)+len(discovered))
	add := func(name, root string) {
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			return
		}
		canonical := canonicalRoot(root)
		if canonical == "" || seen[canonical] {
			return
		}
		seen[canonical] = true
		out = append(out, handoff.NamedWorkspace{Name: name, CanonicalRoot: canonical})
	}
	for _, s := range saved {
		add(s.Name, s.Path)
	}
	for _, d := range discovered {
		add(d.Name, d.Path)
	}
	return out
}

func (m *workspaceManager) ListWorkspaces(ctx context.Context) (mcpserver.WorkspaceListResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	cfg := m.store.Load()
	saved := cfg.Workspaces
	discovered := discoverWorkspaces(cfg.WorkspaceRoots, saved)
	activeRoot := m.activeRootForSession(ctx)
	items := make([]mcpserver.WorkspaceSummary, 0, len(saved)+len(discovered))
	activeName := ""
	for _, s := range saved {
		item := mcpserver.WorkspaceSummary{Name: s.Name}
		if info, err := os.Stat(s.Path); err != nil || !info.IsDir() {
			item.Missing = true
		}
		if s.Path == activeRoot && activeName == "" {
			item.Active = true
			activeName = s.Name
		}
		items = append(items, item)
	}
	for _, d := range discovered {
		item := mcpserver.WorkspaceSummary{Name: d.Name, Discovered: true}
		if d.Path == activeRoot && activeName == "" {
			item.Active = true
			activeName = d.Name
		}
		items = append(items, item)
	}
	running := []string{}
	if m.pool != nil {
		if e, ok := m.pool.get(activeRoot); ok {
			running = e.runningProcesses()
		}
	} else {
		running = m.runningProcesses()
	}
	return mcpserver.WorkspaceListResult{
		ActiveName:       activeName,
		Workspaces:       items,
		RunningProcesses: running,
	}, nil
}

func (m *workspaceManager) SwitchWorkspace(ctx context.Context, name string, stopProcesses bool) (mcpserver.WorkspaceSwitchResult, error) {
	sid := mcpserver.SessionIDFromContext(ctx)
	if sid == "" {
		res, err := m.Switch(ctx, name, stopProcesses)
		if err != nil {
			if errors.Is(err, webui.ErrWorkspaceNotFound) {
				return mcpserver.WorkspaceSwitchResult{}, fmt.Errorf("workspace %q not found; call list_workspaces", name)
			}
			return mcpserver.WorkspaceSwitchResult{}, err
		}
		return mcpserver.WorkspaceSwitchResult{
			Name:             res.Name,
			StoppedProcesses: res.StoppedProcesses,
		}, nil
	}

	m.mu.Lock()
	cfg := m.store.Load()
	all := append([]config.SavedWorkspace(nil), cfg.Workspaces...)
	all = append(all, discoverWorkspaces(cfg.WorkspaceRoots, cfg.Workspaces)...)
	idx, ambig := resolveWorkspaceMatch(all, name)
	if idx < 0 {
		m.mu.Unlock()
		if len(ambig) > 1 {
			return mcpserver.WorkspaceSwitchResult{}, fmt.Errorf("workspace %q is ambiguous (matches: %s); use exact name", name, strings.Join(ambig, ", "))
		}
		return mcpserver.WorkspaceSwitchResult{}, fmt.Errorf("workspace %q not found; call list_workspaces", name)
	}
	entry := all[idx]
	root, err := workspace.ResolveRoot(entry.Path)
	if err != nil {
		m.mu.Unlock()
		return mcpserver.WorkspaceSwitchResult{}, fmt.Errorf("workspace %q is unavailable or invalid", name)
	}
	entry.Path = root
	settings := m.settingsFor(entry)
	m.mu.Unlock()

	// Multi-client mode: keep processes in the previous workspace running;
	// stopProcesses is accepted for compatibility and treated as a no-op.
	_ = stopProcesses

	if m.pool != nil {
		if _, err := m.pool.getOrCreate(settings); err != nil {
			return mcpserver.WorkspaceSwitchResult{}, fmt.Errorf("cannot switch to workspace %q", name)
		}
	}
	if m.sessions != nil {
		label := ""
		if st, ok := m.sessions.get(sid); ok {
			label = st.Label
		}
		if m.labelForSession != nil {
			if l := m.labelForSession(sid); l != "" {
				label = l
			}
		}
		m.sessions.set(sid, root, entry.Name, label, true)
	}
	if m.logger != nil {
		m.logger.Info("session workspace switched", "session", mcpserver.ShortSessionID(sid), "workspace", entry.Name)
	}
	return mcpserver.WorkspaceSwitchResult{
		Name:             entry.Name,
		StoppedProcesses: []string{},
	}, nil
}

// SessionInfo reports the caller's path-free identity: its stable session ID,
// the configured client-token label (when the session came from a client
// token), and the name of its active saved or auto-discovered workspace.
func (m *workspaceManager) SessionInfo(ctx context.Context) (mcpserver.SessionInfoResult, error) {
	m.mu.Lock()
	cfg := m.store.Load()
	m.mu.Unlock()
	res := m.sessionInfoLocked(ctx, cfg.Workspaces)
	if res.Workspace == "" && len(cfg.WorkspaceRoots) > 0 {
		activeRoot := m.activeRootForSession(ctx)
		for _, d := range discoverWorkspaces(cfg.WorkspaceRoots, cfg.Workspaces) {
			if d.Path == activeRoot {
				res.Workspace = d.Name + " (discovered)"
				break
			}
		}
	}
	return res, nil
}

func (m *workspaceManager) sessionInfoLocked(ctx context.Context, saved []config.SavedWorkspace) mcpserver.SessionInfoResult {
	sid := mcpserver.SessionIDFromContext(ctx)
	activeRoot := m.activeRootForSession(ctx)
	label := ""
	if sid != "" {
		if m.sessions != nil {
			if st, ok := m.sessions.get(sid); ok {
				label = st.Label
			}
		}
		if m.labelForSession != nil {
			if l := m.labelForSession(sid); l != "" {
				label = l
			}
		}
	}
	name := ""
	for _, s := range saved {
		if s.Path == activeRoot {
			name = s.Name
			break
		}
	}
	return mcpserver.SessionInfoResult{
		SessionID: sid,
		Label:     label,
		Workspace: name,
	}
}

func (m *workspaceManager) ConfiguredRootsAndSaved() ([]string, []string) {
	cfg := m.store.Load()
	roots := append([]string(nil), cfg.WorkspaceRoots...)
	saved := make([]string, 0, len(cfg.Workspaces))
	for _, w := range cfg.Workspaces {
		if w.Path != "" {
			saved = append(saved, w.Path)
		}
	}
	return roots, saved
}

func (m *workspaceManager) List() (webui.WorkspaceList, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.listLocked(m.store.Load()), nil
}

func (m *workspaceManager) listLocked(cfg config.Config) webui.WorkspaceList {
	saved := cfg.Workspaces
	cur := m.ws.Current()
	out := webui.WorkspaceList{
		ActiveRoot:       cur.Root,
		Effective:        webui.WorkspaceDefaults{AllowSensitive: cur.AllowSensitive, MaxFileBytes: cur.MaxRead},
		Defaults:         m.defaults,
		Workspaces:       []webui.WorkspaceItem{},
		WorkspaceRoots:   append([]string(nil), cfg.WorkspaceRoots...),
		RunningProcesses: m.runningProcesses(),
		ActiveSessions:   []webui.ActiveSessionItem{},
	}
	if m.sessions != nil {
		for _, sess := range m.sessions.list() {
			out.ActiveSessions = append(out.ActiveSessions, webui.ActiveSessionItem{
				ShortID:  sess.ShortID,
				Name:     sess.Name,
				Root:     sess.Root,
				Label:    sess.Label,
				LastSeen: sess.LastSeen.Format(time.RFC3339),
			})
		}
	}
	for _, s := range saved {
		item := webui.WorkspaceItem{
			Name:           s.Name,
			Path:           s.Path,
			AllowSensitive: s.AllowSensitive,
			MaxFileBytes:   s.MaxFileBytes,
			RunTier:        s.RunTier,
			CustomAllow:    append([]string(nil), s.CustomAllow...),
			CustomDeny:     append([]string(nil), s.CustomDeny...),
		}
		if info, err := os.Stat(s.Path); err != nil || !info.IsDir() {
			item.Missing = true
		}
		if s.Path == cur.Root && out.ActiveName == "" {
			item.Active = true
			out.ActiveName = s.Name
		}
		out.Workspaces = append(out.Workspaces, item)
	}
	for _, d := range discoverWorkspaces(cfg.WorkspaceRoots, saved) {
		item := webui.WorkspaceItem{
			Name:       d.Name,
			Path:       d.Path,
			Discovered: true,
		}
		if d.Path == cur.Root && out.ActiveName == "" {
			item.Active = true
			out.ActiveName = d.Name
		}
		out.Workspaces = append(out.Workspaces, item)
	}
	return out
}

// ResolveWorkspace returns the pooled workspace entry for a saved or
// auto-discovered workspace name, creating it on demand so Web UI tabs stay
// isolated per workspace.
func (m *workspaceManager) ResolveWorkspace(name string) (webui.ResolvedWorkspace, error) {
	m.mu.Lock()
	cfg := m.store.Load()
	saved := append([]config.SavedWorkspace(nil), cfg.Workspaces...)
	roots := append([]string(nil), cfg.WorkspaceRoots...)
	m.mu.Unlock()

	// Saved workspaces always win over auto-discovered ones (discoverWorkspaces
	// skips names/paths already in saved), so avoid disk discovery on hits.
	idx, ambig := resolveWorkspaceMatch(saved, name)
	var entry config.SavedWorkspace
	if idx >= 0 {
		entry = saved[idx]
	} else if len(ambig) > 1 {
		return webui.ResolvedWorkspace{}, fmt.Errorf("%w: workspace %q is ambiguous (matches: %s); use exact name", webui.ErrWorkspaceInvalid, name, strings.Join(ambig, ", "))
	} else {
		discovered := m.discoverWorkspacesCached(roots, saved)
		idx, ambig = resolveWorkspaceMatch(discovered, name)
		if idx < 0 {
			if len(ambig) > 1 {
				return webui.ResolvedWorkspace{}, fmt.Errorf("%w: workspace %q is ambiguous (matches: %s); use exact name", webui.ErrWorkspaceInvalid, name, strings.Join(ambig, ", "))
			}
			return webui.ResolvedWorkspace{}, webui.ErrWorkspaceNotFound
		}
		entry = discovered[idx]
	}

	root, err := workspace.ResolveRoot(entry.Path)
	if err != nil {
		return webui.ResolvedWorkspace{}, fmt.Errorf("%w: %v", webui.ErrWorkspaceInvalid, err)
	}
	entry.Path = root
	if m.pool != nil {
		e, err := m.pool.getOrCreate(m.settingsFor(entry))
		if err != nil {
			return webui.ResolvedWorkspace{}, err
		}
		return webui.ResolvedWorkspace{
			Name:      entry.Name,
			Workspace: e.ws,
			Processes: e.procs,
		}, nil
	}
	return webui.ResolvedWorkspace{
		Name:      entry.Name,
		Workspace: m.ws,
		Processes: m.procs,
	}, nil
}

// ActiveProcesses returns the process manager for the Web UI's current workspace,
// preferring the pooled per-root entry (where MCP sessions start background
// processes) when present.
func (m *workspaceManager) ActiveProcesses() *procman.Manager {
	if m.pool != nil {
		root := m.ws.Root()
		if e, ok := m.pool.get(canonicalRoot(root)); ok && e.procs != nil {
			return e.procs
		}
		if e, ok := m.pool.get(root); ok && e.procs != nil {
			return e.procs
		}
	}
	return m.procs
}

func (m *workspaceManager) runningProcesses() []string {
	names := []string{}
	if m.procs == nil {
		return names
	}
	for _, p := range m.procs.List() {
		if p.Running {
			names = append(names, p.Name)
		}
	}
	return names
}

// validate checks and normalizes one entry; the folder must already exist.
func validateWorkspace(in webui.WorkspaceInput) (config.SavedWorkspace, error) {
	name := strings.TrimSpace(in.Name)
	switch {
	case name == "":
		return config.SavedWorkspace{}, fmt.Errorf("%w: name must not be empty", webui.ErrWorkspaceInvalid)
	case utf8.RuneCountInString(name) > maxWorkspaceName:
		return config.SavedWorkspace{}, fmt.Errorf("%w: name is longer than %d characters", webui.ErrWorkspaceInvalid, maxWorkspaceName)
	case strings.ContainsAny(name, "/\\") || strings.IndexFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0:
		return config.SavedWorkspace{}, fmt.Errorf("%w: name must not contain / or \\", webui.ErrWorkspaceInvalid)
	}
	if in.MaxFileBytes < 0 {
		return config.SavedWorkspace{}, fmt.Errorf("%w: max file size must not be negative", webui.ErrWorkspaceInvalid)
	}
	runTier := strings.TrimSpace(strings.ToLower(in.RunTier))
	if runTier != "" {
		if _, err := runner.ParseTier(runTier); err != nil {
			return config.SavedWorkspace{}, fmt.Errorf("%w: %v", webui.ErrWorkspaceInvalid, err)
		}
	}
	var customAllow, customDeny []string
	for _, rule := range in.CustomAllow {
		rule = strings.TrimSpace(rule)
		if rule == "" {
			continue
		}
		if err := runner.ValidateCustomRule(rule); err != nil {
			return config.SavedWorkspace{}, fmt.Errorf("%w: customAllow: %v", webui.ErrWorkspaceInvalid, err)
		}
		customAllow = append(customAllow, rule)
	}
	for _, rule := range in.CustomDeny {
		rule = strings.TrimSpace(rule)
		if rule == "" {
			continue
		}
		if err := runner.ValidateCustomRule(rule); err != nil {
			return config.SavedWorkspace{}, fmt.Errorf("%w: customDeny: %v", webui.ErrWorkspaceInvalid, err)
		}
		customDeny = append(customDeny, rule)
	}
	root, err := workspace.ResolveRoot(in.Path)
	if err != nil {
		return config.SavedWorkspace{}, fmt.Errorf("%w: %v", webui.ErrWorkspaceInvalid, err)
	}
	return config.SavedWorkspace{
		Name:           name,
		Path:           root,
		AllowSensitive: in.AllowSensitive,
		MaxFileBytes:   in.MaxFileBytes,
		RunTier:        runTier,
		CustomAllow:    customAllow,
		CustomDeny:     customDeny,
	}, nil
}

func findWorkspace(list []config.SavedWorkspace, name string) int {
	for i, s := range list {
		if s.Name == name {
			return i
		}
	}
	return -1
}

// resolveWorkspaceMatch finds a workspace by exact name first, then falls back
// to a unique case-insensitive match. When multiple entries differ only by case,
// it returns (-1, matchingNames) so the caller can ask for the exact name.
func resolveWorkspaceMatch(list []config.SavedWorkspace, name string) (int, []string) {
	if idx := findWorkspace(list, name); idx >= 0 {
		return idx, nil
	}
	var matches []int
	var names []string
	for i, s := range list {
		if strings.EqualFold(s.Name, name) {
			matches = append(matches, i)
			names = append(names, s.Name)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	return -1, names
}

func findSavedByRoot(list []config.SavedWorkspace, root string) *config.SavedWorkspace {
	canon := canonicalRoot(root)
	for i := range list {
		if list[i].Path == root || canonicalRoot(list[i].Path) == canon {
			return &list[i]
		}
	}
	return nil
}

// restoreSaved applies the per-workspace settings of the saved entry whose
// folder is the current root. The root itself is remembered in the config on
// every switch, so a restarted server (for example the systemd service) comes
// back in the same workspace; this brings its overrides back as well. It is
// called once from New, before anything uses the workspace, and reports the
// entry's name and whether the settings changed.
func (m *workspaceManager) restoreSaved(saved []config.SavedWorkspace) (string, bool) {
	cur := m.ws.Current()
	for _, s := range saved {
		if s.Path != cur.Root {
			continue
		}
		want := m.settingsFor(s)
		if want == cur {
			return s.Name, false
		}
		if err := m.ws.Switch(context.Background(), want, nil); err != nil {
			m.logger.Warn("restore saved workspace settings", "name", s.Name, "err", err)
			return s.Name, false
		}
		attachChangeHistory(m.historyCache, m.ws, m.logger)
		return s.Name, true
	}
	return "", false
}

// settingsFor merges an entry with the global defaults.
func (m *workspaceManager) settingsFor(s config.SavedWorkspace) workspace.Settings {
	out := workspace.Settings{
		Root:           s.Path,
		MaxRead:        m.defaults.MaxFileBytes,
		AllowSensitive: m.defaults.AllowSensitive,
	}
	if s.MaxFileBytes > 0 {
		out.MaxRead = s.MaxFileBytes
	}
	if s.AllowSensitive != nil {
		out.AllowSensitive = *s.AllowSensitive
	}
	return out
}

func (m *workspaceManager) Save(original string, in webui.WorkspaceInput) (webui.WorkspaceList, error) {
	entry, err := validateWorkspace(in)
	if err != nil {
		return webui.WorkspaceList{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	var savedCfg config.Config
	var applyActive bool
	uerr := m.store.Update(func(c *config.Config) {
		list := c.Workspaces
		idx := -1
		if original != "" {
			if idx = findWorkspace(list, original); idx < 0 {
				err = webui.ErrWorkspaceNotFound
				return
			}
		} else if len(list) >= maxSavedWorkspace {
			err = fmt.Errorf("%w: at most %d saved workspaces", webui.ErrWorkspaceInvalid, maxSavedWorkspace)
			return
		}
		if other := findWorkspace(list, entry.Name); other >= 0 && other != idx {
			err = webui.ErrWorkspaceExists
			return
		}
		if idx >= 0 && list[idx].Path == m.ws.Root() {
			// The active workspace keeps its folder; new settings apply now.
			if entry.Path != list[idx].Path {
				err = fmt.Errorf("%w: switch to another workspace before changing the folder of the active one", webui.ErrWorkspaceInvalid)
				return
			}
			applyActive = true
		}
		if idx >= 0 && m.sessions != nil && m.sessions.hasRoot(list[idx].Path) && entry.Path != list[idx].Path {
			err = fmt.Errorf("%w: cannot change folder while an active MCP session is bound to this workspace", webui.ErrWorkspaceInvalid)
			return
		}
		if idx >= 0 {
			list[idx] = entry
		} else {
			list = append(list, entry)
		}
		c.Workspaces = list
		savedCfg = *c
	})
	if err == nil {
		err = uerr
	}
	if err != nil {
		return webui.WorkspaceList{}, err
	}
	if applyActive {
		ctx, cancel := context.WithTimeout(context.Background(), switchWait)
		defer cancel()
		if err := m.ws.Switch(ctx, m.settingsFor(entry), nil); err != nil {
			return webui.WorkspaceList{}, fmt.Errorf("saved, but the new settings are not active yet: %w", err)
		}
		attachChangeHistory(m.historyCache, m.ws, m.logger)
	}
	if m.pool != nil {
		if e, ok := m.pool.get(entry.Path); ok && e.ws != nil && e.ws != m.ws {
			settings := m.settingsFor(entry)
			ctx, cancel := context.WithTimeout(context.Background(), switchWait)
			defer cancel()
			if err := e.ws.Switch(ctx, settings, nil); err == nil {
				attachChangeHistory(m.historyCache, e.ws, m.logger)
			}
			if m.buildRunner != nil {
				if r, rerr := m.buildRunner(e.ws.Root()); rerr == nil && r != nil {
					e.setRunner(r)
					if e.procs != nil {
						e.procs.SetRunner(r)
					}
				} else if rerr != nil && m.logger != nil {
					m.logger.Warn("rebuild pooled runner after workspace save", "root", e.ws.Root(), "err", rerr)
				}
			}
		}
	}
	return m.listLocked(savedCfg), nil
}

func (m *workspaceManager) SaveRoots(roots []string) (webui.WorkspaceList, error) {
	seen := make(map[string]struct{}, len(roots))
	cleaned := make([]string, 0, len(roots))
	for _, raw := range roots {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		resolved, err := workspace.ResolveRoot(raw)
		if err != nil {
			return webui.WorkspaceList{}, fmt.Errorf("%w: %s: %v", webui.ErrWorkspaceInvalid, raw, err)
		}
		if _, dup := seen[resolved]; dup {
			continue
		}
		seen[resolved] = struct{}{}
		cleaned = append(cleaned, resolved)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	var savedCfg config.Config
	if err := m.store.Update(func(c *config.Config) {
		c.WorkspaceRoots = cleaned
		savedCfg = *c
	}); err != nil {
		return webui.WorkspaceList{}, err
	}
	return m.listLocked(savedCfg), nil
}

func (m *workspaceManager) Delete(name string) (webui.WorkspaceList, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var savedCfg config.Config
	var err error
	uerr := m.store.Update(func(c *config.Config) {
		idx := findWorkspace(c.Workspaces, name)
		if idx < 0 {
			err = webui.ErrWorkspaceNotFound
			return
		}
		if m.sessions != nil && m.sessions.hasRoot(c.Workspaces[idx].Path) {
			err = fmt.Errorf("%w: cannot delete workspace while an active MCP session is bound to it", webui.ErrWorkspaceInvalid)
			return
		}
		c.Workspaces = append(c.Workspaces[:idx:idx], c.Workspaces[idx+1:]...)
		savedCfg = *c
	})
	if err == nil {
		err = uerr
	}
	if err != nil {
		return webui.WorkspaceList{}, err
	}
	return m.listLocked(savedCfg), nil
}

func (m *workspaceManager) Switch(ctx context.Context, name string, stopProcesses bool) (webui.SwitchResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	cfg := m.store.Load()
	all := append([]config.SavedWorkspace(nil), cfg.Workspaces...)
	all = append(all, discoverWorkspaces(cfg.WorkspaceRoots, cfg.Workspaces)...)
	idx, ambig := resolveWorkspaceMatch(all, name)
	if idx < 0 {
		if len(ambig) > 1 {
			return webui.SwitchResult{}, fmt.Errorf("%w: workspace %q is ambiguous (matches: %s); use exact name", webui.ErrWorkspaceInvalid, name, strings.Join(ambig, ", "))
		}
		return webui.SwitchResult{}, webui.ErrWorkspaceNotFound
	}
	entry := all[idx]
	root, err := workspace.ResolveRoot(entry.Path)
	if err != nil {
		return webui.SwitchResult{}, fmt.Errorf("%w: %v", webui.ErrWorkspaceInvalid, err)
	}
	entry.Path = root
	settings := m.settingsFor(entry)

	if running := m.runningProcesses(); len(running) > 0 && !stopProcesses {
		return webui.SwitchResult{}, &webui.ProcessesRunningError{Names: running}
	}

	ctx, cancel := context.WithTimeout(ctx, switchWait)
	defer cancel()
	var stopped []string
	err = m.ws.Switch(ctx, settings, func() error {
		// during() runs once the workspace is quiesced, so re-check for
		// processes that appeared between the check above and now;
		// without this they would be stopped without consent.
		if !stopProcesses {
			if running := m.runningProcesses(); len(running) > 0 {
				return &webui.ProcessesRunningError{Names: running}
			}
		}
		// Nothing can use the workspace now: stop and forget the old
		// workspace's processes and point the runner at the new root.
		if m.procs != nil {
			stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*processGrace)
			stopped = m.procs.SwitchRoot(stopCtx, root, processGrace)
			stopCancel()
		}
		if m.runner != nil {
			m.runner.SetRoot(root)
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, workspace.ErrBusy) {
			return webui.SwitchResult{}, fmt.Errorf("%w; try again when it is finished", err)
		}
		return webui.SwitchResult{}, err
	}
	attachChangeHistory(m.historyCache, m.ws, m.logger)

	if m.sessions != nil {
		m.sessions.rebindUnbound(root, entry.Name)
	}

	// Remember the active workspace for the next start. A failure here does
	// not undo the switch.
	if err := m.store.Update(func(c *config.Config) { c.Root = root }); err != nil {
		if m.logger != nil {
			m.logger.Warn("remember active workspace", "err", err)
		}
	}
	if m.logger != nil {
		m.logger.Info("workspace switched", "name", entry.Name, "stopped_processes", len(stopped))
	}
	if stopped == nil {
		stopped = []string{}
	}
	return webui.SwitchResult{
		Name:             entry.Name,
		Root:             root,
		Effective:        webui.WorkspaceDefaults{AllowSensitive: settings.AllowSensitive, MaxFileBytes: m.ws.MaxRead()},
		StoppedProcesses: stopped,
	}, nil
}

// discoverWorkspaces lists direct non-hidden subdirectories under each configured
// workspace root that are not already registered in saved. Symlinks that escape
// their parent root are ignored.
// discoverWorkspacesCached caches discoverWorkspaces for a short window so
// per-request Web UI resolution does not repeatedly ReadDir/EvalSymlinks roots.
func (m *workspaceManager) discoverWorkspacesCached(roots []string, saved []config.SavedWorkspace) []config.SavedWorkspace {
	if len(roots) == 0 {
		return nil
	}
	key := discoveryCacheKey(roots, saved)
	now := time.Now()
	m.discoverMu.Lock()
	if m.discoverKey == key && now.Before(m.discoverUntil) {
		out := append([]config.SavedWorkspace(nil), m.discoverItems...)
		m.discoverMu.Unlock()
		return out
	}
	m.discoverMu.Unlock()

	found := discoverWorkspaces(roots, saved)

	m.discoverMu.Lock()
	m.discoverKey = key
	m.discoverUntil = time.Now().Add(5 * time.Second)
	m.discoverItems = append([]config.SavedWorkspace(nil), found...)
	m.discoverMu.Unlock()
	return found
}

func discoveryCacheKey(roots []string, saved []config.SavedWorkspace) string {
	var b strings.Builder
	for _, r := range roots {
		b.WriteString(r)
		b.WriteByte(0)
	}
	b.WriteByte(1)
	for _, s := range saved {
		b.WriteString(s.Name)
		b.WriteByte(2)
		b.WriteString(s.Path)
		b.WriteByte(0)
	}
	return b.String()
}

func discoverWorkspaces(roots []string, saved []config.SavedWorkspace) []config.SavedWorkspace {
	if len(roots) == 0 {
		return nil
	}
	seenPaths := make(map[string]bool, len(saved))
	seenNames := make(map[string]bool, len(saved))
	for _, s := range saved {
		if resolved, err := workspace.ResolveRoot(s.Path); err == nil {
			seenPaths[resolved] = true
		} else {
			seenPaths[s.Path] = true
		}
		seenNames[strings.ToLower(s.Name)] = true
	}

	var out []config.SavedWorkspace
	for _, r := range roots {
		parent, err := workspace.ResolveRoot(r)
		if err != nil {
			continue
		}
		entries, err := os.ReadDir(parent)
		if err != nil {
			continue
		}
		for _, de := range entries {
			name := de.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			if !de.IsDir() && de.Type()&os.ModeSymlink == 0 {
				continue
			}
			full := filepath.Join(parent, name)
			resolved, err := workspace.ResolveRoot(full)
			if err != nil {
				continue
			}
			if !workspace.IsStrictlyInside(parent, resolved) {
				continue
			}
			if seenPaths[resolved] || seenNames[strings.ToLower(name)] {
				continue
			}
			seenPaths[resolved] = true
			seenNames[strings.ToLower(name)] = true
			out = append(out, config.SavedWorkspace{Name: name, Path: resolved})
		}
	}
	return out
}

// resolveRelUnderRoots resolves a relative subfolder path against the configured
// workspaceRoots, rejecting absolute paths, traversal segments, and symlink escapes.
func resolveRelUnderRoots(roots []string, relPath string) (string, error) {
	if len(roots) == 0 {
		return "", errors.New("no workspaceRoots configured")
	}
	relPath = strings.TrimSpace(relPath)
	if relPath == "" {
		return "", errors.New("path must not be empty")
	}
	norm := strings.ReplaceAll(relPath, "\\", "/")
	if filepath.IsAbs(relPath) || strings.HasPrefix(norm, "/") || filepath.VolumeName(relPath) != "" {
		return "", errors.New("absolute paths are not allowed; provide a relative subfolder inside workspaceRoots")
	}
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return "", errors.New("path traversal ('..') is not allowed")
		}
	}
	cleanRel := filepath.Clean(filepath.FromSlash(norm))
	if cleanRel == "." || cleanRel == ".." {
		return "", errors.New("path must point to a subfolder inside workspaceRoots")
	}
	for _, r := range roots {
		parent, err := workspace.ResolveRoot(r)
		if err != nil {
			continue
		}
		candidate := filepath.Join(parent, cleanRel)
		resolved, err := workspace.ResolveRoot(candidate)
		if err != nil {
			continue
		}
		if !workspace.IsStrictlyInside(parent, resolved) {
			return "", errors.New("path escapes workspaceRoots via symlink")
		}
		return resolved, nil
	}
	return "", fmt.Errorf("subfolder %q not found under configured workspaceRoots", relPath)
}

// RegisterWorkspace validates a relative subfolder under workspaceRoots and
// saves it into config.Workspaces without exposing host paths.
func (m *workspaceManager) RegisterWorkspace(_ context.Context, name, relPath string) (mcpserver.WorkspaceSwitchResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	cfg := m.store.Load()
	resolved, err := resolveRelUnderRoots(cfg.WorkspaceRoots, relPath)
	if err != nil {
		return mcpserver.WorkspaceSwitchResult{}, err
	}
	if strings.TrimSpace(name) == "" {
		name = filepath.Base(resolved)
	}
	entry, err := validateWorkspace(webui.WorkspaceInput{Name: name, Path: resolved})
	if err != nil {
		return mcpserver.WorkspaceSwitchResult{}, err
	}

	var saveErr error
	uerr := m.store.Update(func(c *config.Config) {
		if len(c.Workspaces) >= maxSavedWorkspace {
			saveErr = fmt.Errorf("at most %d saved workspaces", maxSavedWorkspace)
			return
		}
		if findWorkspace(c.Workspaces, entry.Name) >= 0 {
			saveErr = fmt.Errorf("workspace %q already exists", entry.Name)
			return
		}
		for _, existing := range c.Workspaces {
			if er, rerr := workspace.ResolveRoot(existing.Path); rerr == nil && er == entry.Path {
				saveErr = fmt.Errorf("folder is already registered as workspace %q", existing.Name)
				return
			}
		}
		c.Workspaces = append(c.Workspaces, entry)
	})
	if saveErr != nil {
		return mcpserver.WorkspaceSwitchResult{}, saveErr
	}
	if uerr != nil {
		return mcpserver.WorkspaceSwitchResult{}, uerr
	}
	return mcpserver.WorkspaceSwitchResult{Name: entry.Name}, nil
}

// CopyBetweenWorkspaces streams a single regular file between two saved or
// discovered workspaces, enforcing sensitive-file guards and path confinement on
// both sides. When req.Move is true, the source file is deleted only after the
// destination write completes successfully.
func (m *workspaceManager) CopyBetweenWorkspaces(_ context.Context, req mcpserver.CrossWorkspaceCopyRequest) (mcpserver.CrossWorkspaceCopyResult, error) {
	m.mu.Lock()
	cfg := m.store.Load()
	all := append([]config.SavedWorkspace(nil), cfg.Workspaces...)
	all = append(all, discoverWorkspaces(cfg.WorkspaceRoots, cfg.Workspaces)...)

	srcIdx, srcAmbig := resolveWorkspaceMatch(all, req.FromWorkspace)
	if srcIdx < 0 {
		m.mu.Unlock()
		if len(srcAmbig) > 1 {
			return mcpserver.CrossWorkspaceCopyResult{}, fmt.Errorf("source workspace %q is ambiguous (matches: %s); use exact name", req.FromWorkspace, strings.Join(srcAmbig, ", "))
		}
		return mcpserver.CrossWorkspaceCopyResult{}, fmt.Errorf("source workspace %q not found; call list_workspaces", req.FromWorkspace)
	}
	dstIdx, dstAmbig := resolveWorkspaceMatch(all, req.ToWorkspace)
	if dstIdx < 0 {
		m.mu.Unlock()
		if len(dstAmbig) > 1 {
			return mcpserver.CrossWorkspaceCopyResult{}, fmt.Errorf("destination workspace %q is ambiguous (matches: %s); use exact name", req.ToWorkspace, strings.Join(dstAmbig, ", "))
		}
		return mcpserver.CrossWorkspaceCopyResult{}, fmt.Errorf("destination workspace %q not found; call list_workspaces", req.ToWorkspace)
	}
	srcEntry := all[srcIdx]
	dstEntry := all[dstIdx]
	m.mu.Unlock()

	srcRoot, err := workspace.ResolveRoot(srcEntry.Path)
	if err != nil {
		return mcpserver.CrossWorkspaceCopyResult{}, fmt.Errorf("source workspace %q is unavailable", srcEntry.Name)
	}
	dstRoot, err := workspace.ResolveRoot(dstEntry.Path)
	if err != nil {
		return mcpserver.CrossWorkspaceCopyResult{}, fmt.Errorf("destination workspace %q is unavailable", dstEntry.Name)
	}
	srcEntry.Path = srcRoot
	dstEntry.Path = dstRoot

	srcSettings := m.settingsFor(srcEntry)
	dstSettings := m.settingsFor(dstEntry)

	var srcWS, dstWS *workspace.Workspace
	var srcWriteMu, dstWriteMu *sync.Mutex
	if m.pool != nil {
		se, err := m.pool.getOrCreate(srcSettings)
		if err != nil {
			return mcpserver.CrossWorkspaceCopyResult{}, fmt.Errorf("cannot open source workspace %q", srcEntry.Name)
		}
		de, err := m.pool.getOrCreate(dstSettings)
		if err != nil {
			return mcpserver.CrossWorkspaceCopyResult{}, fmt.Errorf("cannot open destination workspace %q", dstEntry.Name)
		}
		srcWS, srcWriteMu = se.ws, &se.writeMu
		dstWS, dstWriteMu = de.ws, &de.writeMu
	} else {
		var err error
		srcWS, err = workspace.New(srcSettings.Root, srcSettings.MaxRead)
		if err != nil {
			return mcpserver.CrossWorkspaceCopyResult{}, fmt.Errorf("cannot open source workspace %q", srcEntry.Name)
		}
		srcWS.SetAllowSensitive(srcSettings.AllowSensitive)
		if srcSettings.Root == dstSettings.Root {
			dstWS = srcWS
		} else {
			dstWS, err = workspace.New(dstSettings.Root, dstSettings.MaxRead)
			if err != nil {
				return mcpserver.CrossWorkspaceCopyResult{}, fmt.Errorf("cannot open destination workspace %q", dstEntry.Name)
			}
			dstWS.SetAllowSensitive(dstSettings.AllowSensitive)
		}
	}

	// Lock holds and write mutexes in deterministic root order to avoid deadlocks.
	if srcRoot == dstRoot {
		rel := srcWS.Hold()
		defer rel()
		if dstWriteMu != nil {
			dstWriteMu.Lock()
			defer dstWriteMu.Unlock()
		}
	} else if srcRoot < dstRoot {
		rel1 := srcWS.Hold()
		defer rel1()
		rel2 := dstWS.Hold()
		defer rel2()
		if req.Move && srcWriteMu != nil {
			srcWriteMu.Lock()
			defer srcWriteMu.Unlock()
		}
		if dstWriteMu != nil {
			dstWriteMu.Lock()
			defer dstWriteMu.Unlock()
		}
	} else {
		rel1 := dstWS.Hold()
		defer rel1()
		rel2 := srcWS.Hold()
		defer rel2()
		if dstWriteMu != nil {
			dstWriteMu.Lock()
			defer dstWriteMu.Unlock()
		}
		if req.Move && srcWriteMu != nil {
			srcWriteMu.Lock()
			defer srcWriteMu.Unlock()
		}
	}

	f, _, err := srcWS.OpenRead(req.FromPath)
	if err != nil {
		return mcpserver.CrossWorkspaceCopyResult{}, srcWS.SafeError(err)
	}
	defer f.Close()
	srcAbs := f.Name()

	streamRes, err := dstWS.WriteStream(req.ToPath, f, workspace.StreamOptions{
		Overwrite: req.Overwrite,
		MaxBytes:  dstWS.MaxRead(),
	})
	if err != nil {
		return mcpserver.CrossWorkspaceCopyResult{}, dstWS.SafeError(err)
	}
	_ = f.Close()

	moved := false
	if req.Move {
		dstClean, cerr := dstWS.CleanPath(req.ToPath)
		dstAbs := filepath.Join(dstWS.Root(), filepath.FromSlash(dstClean))
		if cerr == nil && srcAbs != dstAbs {
			if derr := srcWS.Delete(req.FromPath, false); derr != nil {
				return mcpserver.CrossWorkspaceCopyResult{}, fmt.Errorf("copied to %s:%s but failed to remove source: %w", dstEntry.Name, streamRes.Path, srcWS.SafeError(derr))
			}
			moved = true
		}
	}

	if m.logger != nil {
		action := "copied"
		if moved {
			action = "moved"
		}
		m.logger.Info("cross-workspace file "+action, "from", srcEntry.Name, "to", dstEntry.Name, "bytes", streamRes.Bytes)
	}
	return mcpserver.CrossWorkspaceCopyResult{
		FromWorkspace: srcEntry.Name,
		FromPath:      req.FromPath,
		ToWorkspace:   dstEntry.Name,
		ToPath:        streamRes.Path,
		Bytes:         streamRes.Bytes,
		Moved:         moved,
	}, nil
}

// ResolveNamedWorkspace resolves a saved or discovered workspace by name (with
// case-insensitive unique fallback) for a single cross-workspace tool call,
// without changing the calling session's active workspace.
func (m *workspaceManager) ResolveNamedWorkspace(_ context.Context, name string) (mcpserver.SessionContext, error) {
	m.mu.Lock()
	cfg := m.store.Load()
	all := append([]config.SavedWorkspace(nil), cfg.Workspaces...)
	all = append(all, discoverWorkspaces(cfg.WorkspaceRoots, cfg.Workspaces)...)
	idx, ambig := resolveWorkspaceMatch(all, name)
	if idx < 0 {
		m.mu.Unlock()
		if len(ambig) > 1 {
			return mcpserver.SessionContext{}, fmt.Errorf("workspace %q is ambiguous (matches: %s); use exact name", name, strings.Join(ambig, ", "))
		}
		return mcpserver.SessionContext{}, fmt.Errorf("workspace %q not found; call list_workspaces", name)
	}
	entry := all[idx]
	m.mu.Unlock()

	root, err := workspace.ResolveRoot(entry.Path)
	if err != nil {
		return mcpserver.SessionContext{}, fmt.Errorf("workspace %q is unavailable", entry.Name)
	}
	entry.Path = root
	settings := m.settingsFor(entry)

	if m.pool != nil {
		e, err := m.pool.getOrCreate(settings)
		if err != nil {
			return mcpserver.SessionContext{}, fmt.Errorf("cannot open workspace %q", entry.Name)
		}
		return mcpserver.SessionContext{
			Name:      entry.Name,
			Workspace: e.ws,
			Runner:    e.getRunner(),
			Processes: e.procs,
			WriteMu:   &e.writeMu,
		}, nil
	}

	ws, err := workspace.New(settings.Root, settings.MaxRead)
	if err != nil {
		return mcpserver.SessionContext{}, fmt.Errorf("cannot open workspace %q", entry.Name)
	}
	ws.SetAllowSensitive(settings.AllowSensitive)
	return mcpserver.SessionContext{
		Name:      entry.Name,
		Workspace: ws,
		Runner:    m.runner,
		Processes: m.procs,
	}, nil
}
