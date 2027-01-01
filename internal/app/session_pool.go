package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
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
	lastSeen atomic.Int64 // UnixNano
}

type persistedSession struct {
	Root     string    `json:"root"`
	Name     string    `json:"name,omitempty"`
	Label    string    `json:"label,omitempty"`
	Explicit bool      `json:"explicit,omitempty"`
	LastSeen time.Time `json:"lastSeen"`
}

type sessionSnapshot struct {
	seq      uint64
	path     string
	store    sessionStore
	sessions map[string]persistedSession
}

// sessionRegistry maps Mcp-Session-Id values to each client's active workspace.
type sessionRegistry struct {
	mu           sync.RWMutex
	saveSeq      uint64     // guarded by mu
	saveMu       sync.Mutex // serializes atomic file writes without holding mu
	lastSavedSeq uint64     // guarded by saveMu
	sessions     map[string]*sessionState
	subs         map[chan struct{}]struct{}
	now          func() time.Time
	filePath     string
	store        sessionStore
}

func newSessionRegistry() *sessionRegistry {
	return &sessionRegistry{
		sessions: make(map[string]*sessionState),
		subs:     make(map[chan struct{}]struct{}),
		now:      time.Now,
	}
}

func (r *sessionRegistry) setStorePath(path string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.filePath = path
}

func (r *sessionRegistry) setStore(s sessionStore) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.store = s
}

func (r *sessionRegistry) load() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	var saved map[string]persistedSession
	if r.store != nil {
		var err error
		saved, err = r.store.Load()
		if err != nil {
			return err
		}
	} else {
		if r.filePath == "" {
			return nil
		}
		data, err := os.ReadFile(r.filePath)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if err := json.Unmarshal(data, &saved); err != nil {
			return err
		}
	}
	for id, s := range saved {
		if id == "" || s.Root == "" {
			continue
		}
		st := &sessionState{
			root:     s.Root,
			name:     s.Name,
			label:    s.Label,
			explicit: s.Explicit,
		}
		st.lastSeen.Store(s.LastSeen.UnixNano())
		r.sessions[id] = st
	}
	return nil
}

// snapshotLocked copies the current session map for off-lock persistence.
// Caller must hold r.mu.
func (r *sessionRegistry) snapshotLocked() sessionSnapshot {
	if r.store == nil && r.filePath == "" {
		return sessionSnapshot{}
	}
	out := make(map[string]persistedSession, len(r.sessions))
	for id, st := range r.sessions {
		out[id] = persistedSession{
			Root:     st.root,
			Name:     st.name,
			Label:    st.label,
			Explicit: st.explicit,
			LastSeen: time.Unix(0, st.lastSeen.Load()),
		}
	}
	r.saveSeq++
	return sessionSnapshot{seq: r.saveSeq, path: r.filePath, store: r.store, sessions: out}
}

// writeSnapshot atomically persists snap without holding r.mu, skipping
// snapshots older than lastSavedSeq.
func (r *sessionRegistry) writeSnapshot(snap sessionSnapshot) error {
	if (snap.store == nil && snap.path == "") || snap.sessions == nil {
		return nil
	}
	r.saveMu.Lock()
	defer r.saveMu.Unlock()
	if snap.seq <= r.lastSavedSeq {
		return nil
	}
	if snap.store != nil {
		if err := snap.store.Save(snap.sessions); err != nil {
			return err
		}
		r.lastSavedSeq = snap.seq
		return nil
	}
	data, err := json.MarshalIndent(snap.sessions, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(snap.path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(snap.path), ".sessions-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, snap.path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	r.lastSavedSeq = snap.seq
	return nil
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
	r.mu.RLock()
	st, exists := r.sessions[id]
	if !exists {
		r.mu.RUnlock()
		return sessionRecord{}, false
	}
	rec := sessionRecord{
		Root:     st.root,
		Name:     st.name,
		Label:    st.label,
		Explicit: st.explicit,
	}
	st.lastSeen.Store(r.now().UnixNano())
	r.mu.RUnlock()
	return rec, true
}

func (r *sessionRegistry) set(id, root, name, label string, explicit bool) {
	if id == "" {
		return
	}
	var snap sessionSnapshot
	r.mu.Lock()
	prev, exists := r.sessions[id]
	changed := !exists || prev.root != root || prev.name != name || prev.label != label || prev.explicit != explicit
	st := &sessionState{
		root:     root,
		name:     name,
		label:    label,
		explicit: explicit,
	}
	st.lastSeen.Store(r.now().UnixNano())
	r.sessions[id] = st
	if changed {
		snap = r.snapshotLocked()
		r.notifyLocked()
	}
	r.mu.Unlock()
	if changed {
		_ = r.writeSnapshot(snap)
	}
}

// rebindUnbound moves every session that has never explicitly switched
// workspace to the current Web UI active workspace. Explicitly bound sessions
// keep their own workspace.
func (r *sessionRegistry) rebindUnbound(root, name string) {
	if root == "" {
		return
	}
	var snap sessionSnapshot
	r.mu.Lock()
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
		snap = r.snapshotLocked()
		r.notifyLocked()
	}
	r.mu.Unlock()
	if changed {
		_ = r.writeSnapshot(snap)
	}
}

func (r *sessionRegistry) touch(id string) {
	if id == "" {
		return
	}
	r.mu.RLock()
	if st, exists := r.sessions[id]; exists {
		st.lastSeen.Store(r.now().UnixNano())
	}
	r.mu.RUnlock()
}

func (r *sessionRegistry) delete(id string) {
	if id == "" {
		return
	}
	r.mu.Lock()
	if _, exists := r.sessions[id]; !exists {
		r.mu.Unlock()
		return
	}
	delete(r.sessions, id)
	snap := r.snapshotLocked()
	r.notifyLocked()
	r.mu.Unlock()
	_ = r.writeSnapshot(snap)
}

func (r *sessionRegistry) hasRoot(root string) bool {
	target := canonicalRoot(root)
	r.mu.RLock()
	roots := make([]string, 0, len(r.sessions))
	for _, st := range r.sessions {
		if st.root == root {
			r.mu.RUnlock()
			return true
		}
		roots = append(roots, st.root)
	}
	r.mu.RUnlock()
	for _, sr := range roots {
		if canonicalRoot(sr) == target {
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
			LastSeen: time.Unix(0, st.lastSeen.Load()),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		li := strings.ToLower(out[i].Label)
		lj := strings.ToLower(out[j].Label)
		if li != lj {
			if li == "" {
				return false
			}
			if lj == "" {
				return true
			}
			return li < lj
		}
		if out[i].ShortID != out[j].ShortID {
			return out[i].ShortID < out[j].ShortID
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (r *sessionRegistry) sweepIdle(ttl time.Duration) int {
	cutoff := r.now().Add(-ttl)
	removed := 0
	var snap sessionSnapshot
	r.mu.Lock()
	for id, st := range r.sessions {
		if time.Unix(0, st.lastSeen.Load()).Before(cutoff) {
			delete(r.sessions, id)
			removed++
		}
	}
	if removed > 0 {
		snap = r.snapshotLocked()
		r.notifyLocked()
	}
	r.mu.Unlock()
	if removed > 0 {
		_ = r.writeSnapshot(snap)
	}
	return removed
}

// poolEntry holds the isolated runtime state for one canonical workspace root.
type poolEntry struct {
	root        string
	ws          *workspace.Workspace
	runner      atomic.Pointer[runner.Runner]
	procs       *procman.Manager
	writeMu     sync.Mutex // serializes file mutations, download_file, and git writes
	stopForward func()
	lastUsed    time.Time
}

func (e *poolEntry) getRunner() *runner.Runner {
	if e == nil {
		return nil
	}
	return e.runner.Load()
}

func (e *poolEntry) setRunner(r *runner.Runner) {
	if e != nil {
		e.runner.Store(r)
	}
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
	onEvict func(root string)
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

func (p *workspacePool) setAllowSensitive(allow bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, e := range p.entries {
		if e != nil && e.ws != nil {
			e.ws.SetAllowSensitive(allow)
		}
	}
}

func (p *workspacePool) setLockScripts(lock bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, e := range p.entries {
		if e != nil && e.ws != nil {
			e.ws.SetLockScripts(lock)
		}
	}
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
	if e, ok := p.entries[settings.Root]; ok {
		e.lastUsed = p.now()
		p.mu.Unlock()
		return e, nil
	}
	factory := p.factory
	p.mu.Unlock()

	if factory == nil {
		return nil, workspace.ErrBusy
	}
	created, err := factory(settings)
	if err != nil {
		return nil, err
	}

	p.mu.Lock()
	if existing, ok := p.entries[settings.Root]; ok {
		existing.lastUsed = p.now()
		p.mu.Unlock()
		if created.stopForward != nil {
			created.stopForward()
		}
		if created.procs != nil {
			_ = created.procs.Shutdown(context.Background())
		}
		return existing, nil
	}
	created.lastUsed = p.now()
	p.entries[settings.Root] = created
	p.mu.Unlock()
	return created, nil
}

func (p *workspacePool) sweepIdle(ttl time.Duration, hasSession func(root string) bool, defaultRoot string) int {
	cutoff := p.now().Add(-ttl)
	defaultCanon := ""
	if defaultRoot != "" {
		defaultCanon = canonicalRoot(defaultRoot)
	}
	evicted := 0
	p.mu.Lock()
	defer p.mu.Unlock()
	for root, e := range p.entries {
		if root == defaultRoot || (defaultCanon != "" && canonicalRoot(root) == defaultCanon) {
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
		if p.onEvict != nil {
			p.onEvict(root)
		}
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
