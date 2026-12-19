package app

import (
	"context"
	"sort"
	"sync"
	"time"

	"ngodingmcp/internal/mcpserver"
	"ngodingmcp/internal/procman"
	"ngodingmcp/internal/runner"
	"ngodingmcp/internal/workspace"
)

const (
	defaultSessionTTL = 2 * time.Hour
	defaultPoolTTL    = 30 * time.Minute
	defaultSweepEvery = 5 * time.Minute
)

// ActiveSession is a read-only snapshot of an active MCP client session.
type ActiveSession struct {
	ID       string
	ShortID  string
	Root     string
	Name     string
	Label    string
	LastSeen time.Time
}

type sessionRecord struct {
	Root     string
	Name     string
	Label    string
	Explicit bool
}

type sessionState struct {
	root     string
	name     string
	label    string
	explicit bool
	lastSeen time.Time
}

// sessionRegistry maps Mcp-Session-Id values to each client's active workspace.
type sessionRegistry struct {
	mu       sync.RWMutex
	sessions map[string]*sessionState
	subs     map[chan struct{}]struct{}
	now      func() time.Time
}

func newSessionRegistry() *sessionRegistry {
	return &sessionRegistry{
		sessions: make(map[string]*sessionState),
		subs:     make(map[chan struct{}]struct{}),
		now:      time.Now,
	}
}

// notifyLocked wakes session subscribers without blocking. Caller must hold
// r.mu for writing.
func (r *sessionRegistry) notifyLocked() {
	for ch := range r.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// subscribe returns a coalescing notification channel that fires when a
// session is added, switched, removed, or swept. Call the release function
// when done.
func (r *sessionRegistry) subscribe() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	r.mu.Lock()
	if r.subs == nil {
		r.subs = make(map[chan struct{}]struct{})
	}
	r.subs[ch] = struct{}{}
	r.mu.Unlock()
	return ch, func() {
		r.mu.Lock()
		delete(r.subs, ch)
		r.mu.Unlock()
	}
}

func (r *sessionRegistry) get(id string) (sessionRecord, bool) {
	if id == "" {
		return sessionRecord{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	st, exists := r.sessions[id]
	if !exists {
		return sessionRecord{}, false
	}
	st.lastSeen = r.now()
	return sessionRecord{
		Root:     st.root,
		Name:     st.name,
		Label:    st.label,
		Explicit: st.explicit,
	}, true
}

func (r *sessionRegistry) set(id, root, name, label string, explicit bool) {
	if id == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	prev, exists := r.sessions[id]
	changed := !exists || prev.root != root || prev.name != name || prev.label != label || prev.explicit != explicit
	r.sessions[id] = &sessionState{
		root:     root,
		name:     name,
		label:    label,
		explicit: explicit,
		lastSeen: r.now(),
	}
	if changed {
		r.notifyLocked()
	}
}

// rebindUnbound moves every session that has never explicitly switched
// workspace to the current Web UI active workspace. Explicitly bound sessions
// keep their own workspace.
func (r *sessionRegistry) rebindUnbound(root, name string) {
	if root == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	changed := false
	for _, st := range r.sessions {
		if st.explicit {
			continue
		}
		if st.root != root || st.name != name {
			st.root = root
			st.name = name
			changed = true
		}
	}
	if changed {
		r.notifyLocked()
	}
}

func (r *sessionRegistry) touch(id string) {
	if id == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if st, exists := r.sessions[id]; exists {
		st.lastSeen = r.now()
	}
}

func (r *sessionRegistry) delete(id string) {
	if id == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.sessions[id]; !exists {
		return
	}
	delete(r.sessions, id)
	r.notifyLocked()
}

func (r *sessionRegistry) hasRoot(root string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, st := range r.sessions {
		if st.root == root {
			return true
		}
	}
	return false
}

func (r *sessionRegistry) count() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.sessions)
}

func (r *sessionRegistry) list() []ActiveSession {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]ActiveSession, 0, len(r.sessions))
	for id, st := range r.sessions {
		out = append(out, ActiveSession{
			ID:       id,
			ShortID:  mcpserver.ShortSessionID(id),
			Root:     st.root,
			Name:     st.name,
			Label:    st.label,
			LastSeen: st.lastSeen,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].LastSeen.After(out[j].LastSeen)
	})
	return out
}

func (r *sessionRegistry) sweepIdle(ttl time.Duration) int {
	cutoff := r.now().Add(-ttl)
	removed := 0
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, st := range r.sessions {
		if st.lastSeen.Before(cutoff) {
			delete(r.sessions, id)
			removed++
		}
	}
	if removed > 0 {
		r.notifyLocked()
	}
	return removed
}

// poolEntry holds the isolated runtime state for one canonical workspace root.
type poolEntry struct {
	root     string
	ws       *workspace.Workspace
	runner   *runner.Runner
	procs    *procman.Manager
	writeMu     sync.Mutex // serializes file mutations, download_file, and git writes
	stopForward func()
	lastUsed    time.Time
}

func (e *poolEntry) runningProcesses() []string {
	var names []string
	if e == nil || e.procs == nil {
		return names
	}
	for _, p := range e.procs.List() {
		if p.Running {
			names = append(names, p.Name)
		}
	}
	return names
}

// workspacePool caches poolEntry instances keyed by canonical workspace root.
type workspacePool struct {
	mu      sync.Mutex
	entries map[string]*poolEntry
	now     func() time.Time
	factory func(settings workspace.Settings) (*poolEntry, error)
}

func newWorkspacePool(factory func(settings workspace.Settings) (*poolEntry, error)) *workspacePool {
	return &workspacePool{
		entries: make(map[string]*poolEntry),
		now:     time.Now,
		factory: factory,
	}
}

func (p *workspacePool) seed(entry *poolEntry) {
	if entry == nil || entry.root == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	entry.lastUsed = p.now()
	p.entries[entry.root] = entry
}

func (p *workspacePool) get(root string) (*poolEntry, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	e, ok := p.entries[root]
	if ok {
		e.lastUsed = p.now()
	}
	return e, ok
}

func (p *workspacePool) getOrCreate(settings workspace.Settings) (*poolEntry, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if e, ok := p.entries[settings.Root]; ok {
		e.lastUsed = p.now()
		return e, nil
	}
	if p.factory == nil {
		return nil, workspace.ErrBusy
	}
	e, err := p.factory(settings)
	if err != nil {
		return nil, err
	}
	e.lastUsed = p.now()
	p.entries[settings.Root] = e
	return e, nil
}

func (p *workspacePool) sweepIdle(ttl time.Duration, hasSession func(root string) bool, defaultRoot string) int {
	cutoff := p.now().Add(-ttl)
	evicted := 0
	p.mu.Lock()
	defer p.mu.Unlock()
	for root, e := range p.entries {
		if root == defaultRoot {
			continue
		}
		if hasSession != nil && hasSession(root) {
			continue
		}
		if len(e.runningProcesses()) > 0 {
			continue
		}
		if e.lastUsed.After(cutoff) {
			continue
		}
		if e.stopForward != nil {
			e.stopForward()
			e.stopForward = nil
		}
		delete(p.entries, root)
		evicted++
	}
	return evicted
}

func (p *workspacePool) shutdown(ctx context.Context) {
	p.mu.Lock()
	entries := make([]*poolEntry, 0, len(p.entries))
	for _, e := range p.entries {
		entries = append(entries, e)
	}
	p.mu.Unlock()
	for _, e := range entries {
		if e.stopForward != nil {
			e.stopForward()
			e.stopForward = nil
		}
		if e.procs != nil {
			_ = e.procs.Shutdown(ctx)
		}
	}
}
