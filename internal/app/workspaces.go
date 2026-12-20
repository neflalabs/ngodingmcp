package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"ngodingmcp/internal/config"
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

func (packageConfigStore) Load() config.Config { return config.Load() }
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
	// labelForSession maps a per-client session ID ("tok-<hex>") to its
	// configured token label for the UI and session_info tool. Nil is safe.
	labelForSession func(string) string
}

var _ webui.Workspaces = (*workspaceManager)(nil)
var _ webui.WorkspaceResolver = (*workspaceManager)(nil)
var _ webui.SessionEventSource = (*workspaceManager)(nil)
var _ mcpserver.WorkspaceSwitcher = (*workspaceManager)(nil)
var _ mcpserver.SessionResolver = (*workspaceManager)(nil)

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
				Workspace: e.ws,
				Runner:    e.runner,
				Processes: e.procs,
				WriteMu:   &e.writeMu,
			}, true
		}
	}
	return mcpserver.SessionContext{
		ID:        id,
		Name:      name,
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

func (m *workspaceManager) ListWorkspaces(ctx context.Context) (mcpserver.WorkspaceListResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	saved := m.store.Load().Workspaces
	activeRoot := m.activeRootForSession(ctx)
	items := make([]mcpserver.WorkspaceSummary, 0, len(saved))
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
	saved := m.store.Load().Workspaces
	idx := findWorkspace(saved, name)
	if idx < 0 {
		m.mu.Unlock()
		return mcpserver.WorkspaceSwitchResult{}, fmt.Errorf("workspace %q not found; call list_workspaces", name)
	}
	entry := saved[idx]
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
// token), and the name of its active saved workspace.
func (m *workspaceManager) SessionInfo(ctx context.Context) (mcpserver.SessionInfoResult, error) {
	m.mu.Lock()
	saved := m.store.Load().Workspaces
	m.mu.Unlock()
	return m.sessionInfoLocked(ctx, saved), nil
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

func (m *workspaceManager) List() (webui.WorkspaceList, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.listLocked(m.store.Load().Workspaces), nil
}

func (m *workspaceManager) listLocked(saved []config.SavedWorkspace) webui.WorkspaceList {
	cur := m.ws.Current()
	out := webui.WorkspaceList{
		ActiveRoot:       cur.Root,
		Effective:        webui.WorkspaceDefaults{AllowSensitive: cur.AllowSensitive, MaxFileBytes: cur.MaxRead},
		Defaults:         m.defaults,
		Workspaces:       []webui.WorkspaceItem{},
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
	return out
}

// ResolveWorkspace returns the pooled workspace entry for a saved workspace
// name, creating it on demand so Web UI tabs stay isolated per workspace.
func (m *workspaceManager) ResolveWorkspace(name string) (webui.ResolvedWorkspace, error) {
	m.mu.Lock()
	saved := m.store.Load().Workspaces
	idx := findWorkspace(saved, name)
	if idx < 0 {
		m.mu.Unlock()
		return webui.ResolvedWorkspace{}, webui.ErrWorkspaceNotFound
	}
	entry := saved[idx]
	m.mu.Unlock()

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
	root, err := workspace.ResolveRoot(in.Path)
	if err != nil {
		return config.SavedWorkspace{}, fmt.Errorf("%w: %v", webui.ErrWorkspaceInvalid, err)
	}
	return config.SavedWorkspace{
		Name:           name,
		Path:           root,
		AllowSensitive: in.AllowSensitive,
		MaxFileBytes:   in.MaxFileBytes,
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

	var saved []config.SavedWorkspace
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
		saved = list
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
		}
	}
	return m.listLocked(saved), nil
}

func (m *workspaceManager) Delete(name string) (webui.WorkspaceList, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var saved []config.SavedWorkspace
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
		saved = c.Workspaces
	})
	if err == nil {
		err = uerr
	}
	if err != nil {
		return webui.WorkspaceList{}, err
	}
	return m.listLocked(saved), nil
}

func (m *workspaceManager) Switch(ctx context.Context, name string, stopProcesses bool) (webui.SwitchResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	saved := m.store.Load().Workspaces
	idx := findWorkspace(saved, name)
	if idx < 0 {
		return webui.SwitchResult{}, webui.ErrWorkspaceNotFound
	}
	entry := saved[idx]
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
