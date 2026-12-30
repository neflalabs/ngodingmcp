// Package procman manages long-running background processes started through
// MCP. Commands are validated against the same allowlist used by run_command
// and are always executed without a shell.
package procman

import (
	"context"
	"errors"
	"fmt"
	"ngodingmcp/internal/runner"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// DefaultMaxProcesses is the number of processes allowed to run at once.
	DefaultMaxProcesses = 8
	// MaxLogBytes bounds the per-process output ring buffer.
	MaxLogBytes = 128 << 10
	// DefaultReadyTimeout is used when readiness is requested without a timeout.
	DefaultReadyTimeout = 10 * time.Second
	// MaxReadyTimeout caps the readiness wait.
	MaxReadyTimeout = 60 * time.Second
	// maxEntries bounds total tracked entries (running + exited).
	maxEntries = 64
	// stopGrace is the default SIGTERM-to-SIGKILL grace period.
	stopGrace = 5 * time.Second
	// pipeWaitDelay bounds how long Wait keeps log pipes open after the
	// direct child exits. A daemonized descendant can inherit them.
	pipeWaitDelay = 500 * time.Millisecond
	// maxTailLines caps process_logs tail requests.
	maxTailLines = 1000
)

// Sentinel errors returned by the manager.
var (
	ErrClosed         = errors.New("process manager is shut down")
	ErrNotFound       = errors.New("process not found")
	ErrExists         = errors.New("process name already exists")
	ErrTooMany        = errors.New("too many processes")
	ErrNotReady       = errors.New("process did not become ready")
	ErrInvalidDir     = errors.New("invalid working directory")
	ErrInvalidEnv     = errors.New("environment variable is not allowed")
	ErrInvalidPort    = errors.New("invalid port")
	ErrPortBusy       = errors.New("ready port already in use")
	ErrProcessRunning = errors.New("process is still running")
)

var nameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$`)

// allowedEnvKeys limits which environment variables a caller may inject. Keys
// that can influence dynamic linking, shells, or runtimes are deliberately
// excluded (PATH, LD_PRELOAD, NODE_OPTIONS, ...).
var allowedEnvKeys = map[string]bool{
	"PORT":     true,
	"HOST":     true,
	"HOSTNAME": true,
	"NODE_ENV": true,
	"BUN_ENV":  true,
	"CI":       true,
}

// Options configures a Manager.
type Options struct {
	Root         string
	Runner       *runner.Runner
	MaxProcesses int
	// StatePath optionally persists process metadata (e.g. processes.json) so
	// running PIDs can be re-attached across server restarts.
	StatePath string
}

// StartOptions describes one background process launch.
type StartOptions struct {
	// Name is optional. Empty names are generated as proc-1, proc-2, ...
	Name string
	Argv []string
	// Dir is a workspace-relative working directory. Empty means the root.
	Dir string
	// Env holds extra environment variables. Only allowedEnvKeys are accepted.
	Env map[string]string
	// ReadyLog is a regular expression that must match the process output
	// before Start returns. Empty disables the log check.
	ReadyLog string
	// ReadyPort waits until a TCP listener accepts connections on this port.
	ReadyPort int
	// ReadyTimeout bounds the readiness wait. Zero means DefaultReadyTimeout.
	ReadyTimeout time.Duration
}

// Info is a snapshot of one process.
type Info struct {
	Name       string    `json:"name"`
	Argv       []string  `json:"argv"`
	Dir        string    `json:"dir,omitempty"`
	PID        int       `json:"pid"`
	Running    bool      `json:"running"`
	Stopping   bool      `json:"stopping"`
	Ready      bool      `json:"ready"`
	ExitCode   int       `json:"exitCode"`
	Error      string    `json:"error,omitempty"`
	StartedAt  time.Time `json:"startedAt"`
	EndedAt    time.Time `json:"endedAt,omitempty"`
	DurationMS int64     `json:"durationMs"`
	LogBytes   int       `json:"logBytes"`
	LogDropped bool      `json:"logDropped"`
}

// LogLine is one timestamped line of process output.
type LogLine struct {
	Seq  int64     `json:"seq"`
	Time time.Time `json:"time"`
	Text string    `json:"text"`
}

// LogsResult is an incremental read from a process log.
type LogsResult struct {
	Lines []LogLine `json:"lines"`
	// NextSeq is the cursor to pass as after_seq on the next read.
	NextSeq int64 `json:"nextSeq"`
	// Truncated reports that lines between the requested cursor and the
	// retained window were dropped.
	Truncated bool `json:"truncated"`
	// Dropped reports that the ring buffer has discarded older output.
	Dropped bool `json:"dropped"`
}

// Manager supervises background processes for one workspace.
type Manager struct {
	root         atomic.Value // string; swapped by SwitchRoot
	run          *runner.Runner
	maxProcesses int
	statePath    string

	mu       sync.Mutex
	switchMu sync.RWMutex
	stateMu  sync.Mutex
	procs    map[string]*Process
	order    []string
	seq      int
	closed   bool
}

// New builds a Manager. Runner defines the command allowlist and must not be
// nil.
func New(opts Options) (*Manager, error) {
	if opts.Runner == nil {
		return nil, errors.New("procman: runner is required")
	}
	maxProcs := opts.MaxProcesses
	if maxProcs <= 0 {
		maxProcs = DefaultMaxProcesses
	}
	m := &Manager{
		run:          opts.Runner,
		maxProcesses: maxProcs,
		statePath:    opts.StatePath,
		procs:        make(map[string]*Process),
	}
	m.root.Store(opts.Root)
	m.loadState()
	return m, nil
}

// Root returns the workspace root new processes start in.
func (m *Manager) Root() string {
	s, _ := m.root.Load().(string)
	return s
}

// SwitchRoot is used when the active workspace changes. It stops every
// running process (they belong to the old workspace), forgets all processes
// with their logs, and makes later starts use root. It returns the names of
// the processes that were still running. A process that does not stop within
// ctx is left in the list so it stays visible.
func (m *Manager) SwitchRoot(ctx context.Context, root string, grace time.Duration) []string {
	m.switchMu.Lock()
	defer m.switchMu.Unlock()
	var stopped []string
	for _, info := range m.List() {
		if info.Running {
			stopped = append(stopped, info.Name)
		}
	}
	m.StopAll(ctx, grace)
	for _, info := range m.List() {
		m.remove(info.Name) // remove keeps processes that still run
	}
	m.root.Store(root)
	m.saveState()
	return stopped
}

// Start launches a process with only a name and argv.
func (m *Manager) Start(name string, argv []string) (Info, error) {
	return m.StartWithOptions(StartOptions{Name: name, Argv: argv})
}

// StartWithOptions validates argv against the allowlist and launches it in the
// background. When readiness checks are requested, StartWithOptions blocks
// until they pass, the process exits, or the timeout fires.
func (m *Manager) StartWithOptions(opts StartOptions) (Info, error) {
	m.switchMu.RLock()
	if err := m.runner().Check(opts.Argv); err != nil {
		m.switchMu.RUnlock()
		return Info{}, err
	}
	if runner.IsRestart(opts.Argv) {
		m.switchMu.RUnlock()
		return Info{}, fmt.Errorf("%s restarts this server; call it with run_command, not start_process", runner.RestartCommand)
	}
	name := strings.TrimSpace(opts.Name)
	if name != "" && !nameRE.MatchString(name) {
		m.switchMu.RUnlock()
		return Info{}, fmt.Errorf("invalid process name %q (use letters, digits, _ or -)", opts.Name)
	}
	dir, err := m.resolveDir(opts.Dir)
	if err != nil {
		m.switchMu.RUnlock()
		return Info{}, err
	}
	env, err := normalizeEnv(opts.Env)
	if err != nil {
		m.switchMu.RUnlock()
		return Info{}, err
	}
	readyRE, err := compileReady(opts.ReadyLog)
	if err != nil {
		m.switchMu.RUnlock()
		return Info{}, err
	}
	if opts.ReadyPort < 0 || opts.ReadyPort > 65535 {
		m.switchMu.RUnlock()
		return Info{}, fmt.Errorf("%w: %d", ErrInvalidPort, opts.ReadyPort)
	}
	// A listener that already owns the port means the new child can never
	// bind it, and waitReady would wrongly credit that foreign listener.
	// Refuse before launching anything.
	if opts.ReadyPort > 0 && portOpen(opts.ReadyPort) {
		m.switchMu.RUnlock()
		return Info{}, fmt.Errorf("%w: %d", ErrPortBusy, opts.ReadyPort)
	}
	timeout := opts.ReadyTimeout
	if timeout <= 0 {
		timeout = DefaultReadyTimeout
	}
	if timeout > MaxReadyTimeout {
		timeout = MaxReadyTimeout
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		m.switchMu.RUnlock()
		return Info{}, ErrClosed
	}
	if name == "" {
		name = m.nextNameLocked()
	}
	if _, exists := m.procs[name]; exists {
		m.mu.Unlock()
		m.switchMu.RUnlock()
		return Info{}, fmt.Errorf("%w: %s", ErrExists, name)
	}
	if m.runningLocked() >= m.maxProcesses {
		m.mu.Unlock()
		m.switchMu.RUnlock()
		return Info{}, ErrTooMany
	}
	if len(m.procs) >= maxEntries && !m.evictLocked() {
		m.mu.Unlock()
		m.switchMu.RUnlock()
		return Info{}, ErrTooMany
	}

	p := &Process{
		name:         name,
		argv:         append([]string(nil), opts.Argv...),
		dir:          dir,
		env:          env,
		readyLog:     opts.ReadyLog,
		readyPort:    opts.ReadyPort,
		readyTimeout: opts.ReadyTimeout,
		logs:         newLogBuffer(MaxLogBytes),
		startedAt:    time.Now(),
		ready:        readyRE == nil && opts.ReadyPort == 0,
		done:         make(chan struct{}),
		onChange:     m.saveState,
	}
	execArgv := runner.WrapMemoryLimitArgv(runner.HardenGitArgv(opts.Argv))
	cmd := exec.Command(execArgv[0], execArgv[1:]...)
	cmd.Dir = dir
	cmd.Env = commandEnv(env)
	prepareCmd(cmd)
	cmd.Stdout = p.logs
	cmd.Stderr = p.logs
	cmd.WaitDelay = pipeWaitDelay
	if err := cmd.Start(); err != nil {
		m.mu.Unlock()
		m.switchMu.RUnlock()
		return Info{}, fmt.Errorf("start %s: %w", runner.FormatArgv(opts.Argv), err)
	}

	tree, err := attachTree(cmd.Process.Pid)
	if err != nil {
		_ = cmd.Process.Kill()
		// Reap the child we just killed, otherwise it lingers as a zombie
		// for the lifetime of the server. Wait also drains the output
		// pipes via p.logs.
		go func() { _ = cmd.Wait() }()
		m.mu.Unlock()
		m.switchMu.RUnlock()
		return Info{}, fmt.Errorf("attach %s: %w", runner.FormatArgv(opts.Argv), err)
	}
	p.cmd = cmd
	p.tree = tree
	p.pid = cmd.Process.Pid
	p.running = true
	m.procs[name] = p
	m.order = append(m.order, name)

	go p.wait()
	m.mu.Unlock()
	// The process is launched and registered; release the switch lock before
	// waiting for readiness so a workspace switch is not blocked for up to
	// MaxReadyTimeout.
	m.switchMu.RUnlock()
	m.saveState()

	if readyRE != nil || opts.ReadyPort > 0 {
		if err := m.waitReady(context.Background(), p, readyRE, opts.ReadyPort, timeout); err != nil {
			return p.info(), err
		}
		p.setReady()
		m.saveState()
	}
	return p.info(), nil
}

// List returns snapshots in start order.
func (m *Manager) List() []Info {
	m.mu.Lock()
	names := append([]string(nil), m.order...)
	procs := make([]*Process, 0, len(names))
	for _, name := range names {
		if p := m.procs[name]; p != nil {
			procs = append(procs, p)
		}
	}
	m.mu.Unlock()

	out := make([]Info, 0, len(procs))
	for _, p := range procs {
		out = append(out, p.info())
	}
	return out
}

// Get returns a snapshot for one process.
func (m *Manager) Get(name string) (Info, error) {
	p := m.get(name)
	if p == nil {
		return Info{}, fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	return p.info(), nil
}

// Logs returns an incremental read of process output. A non-positive afterSeq
// selects the last tailLines lines (default 100). A positive afterSeq returns
// only lines newer than that cursor.
func (m *Manager) Logs(name string, tailLines int, afterSeq int64) (Info, LogsResult, error) {
	p := m.get(name)
	if p == nil {
		return Info{}, LogsResult{}, fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	if tailLines <= 0 {
		tailLines = 100
	}
	if tailLines > maxTailLines {
		tailLines = maxTailLines
	}
	return p.info(), p.logs.Read(tailLines, afterSeq), nil
}

// SetRunner atomically replaces the runner policy used for new processes.
func (m *Manager) SetRunner(r *runner.Runner) {
	if r == nil {
		return
	}
	m.mu.Lock()
	m.run = r
	m.mu.Unlock()
}

func (m *Manager) runner() *runner.Runner {
	m.mu.Lock()
	r := m.run
	m.mu.Unlock()
	return r
}

// Allowlist exposes the command policy applied to background processes.
func (m *Manager) Allowlist() (prefix, exact []string) {
	r := m.runner()
	return r.Allowlist(), r.ExactAllowlist()
}

// Tier exposes the configured command tier, or empty string in legacy mode.
func (m *Manager) Tier() runner.Tier {
	return m.runner().Tier()
}
