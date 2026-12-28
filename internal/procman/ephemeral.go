package procman

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"ngodingmcp/internal/runner"
	"os/exec"
	"strings"
	"time"
)

const (
	// DefaultAutoPromoteTimeout is the soft timeout after which run_command
	// promotes a still-running command into a supervised background process.
	// Kept at 20s to stay safely under typical ~30s MCP client timeouts.
	DefaultAutoPromoteTimeout = 20 * time.Second
	// DefaultWaitTimeout is the default blocking window for process action=wait.
	DefaultWaitTimeout = 25 * time.Second
	// MaxWaitTimeout caps a single process action=wait call.
	MaxWaitTimeout = 45 * time.Second
	// EphemeralMaxLogBytes matches runner.DefaultMaxOutputBytes so fast
	// commands keep the same output capacity as synchronous run_command.
	EphemeralMaxLogBytes = runner.DefaultMaxOutputBytes
	// promoteTailLines bounds the initial log snippet returned on promotion.
	promoteTailLines = 40
)

// EphemeralResult reports the outcome of RunOrPromote.
type EphemeralResult struct {
	Info      Info
	Output    string
	Truncated bool
	Promoted  bool
}

// autoProcessName generates a unique name matching nameRE (max 32 chars):
// auto-<slug>-<id4>.
func autoProcessName(argv []string) string {
	slug := "cmd"
	if len(argv) > 0 {
		base := argv[0]
		if i := strings.LastIndexAny(base, "/\\"); i >= 0 {
			base = base[i+1:]
		}
		var b strings.Builder
		for _, r := range strings.ToLower(base) {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
				b.WriteRune(r)
			} else if r == '-' || r == '_' {
				b.WriteByte('-')
			}
			if b.Len() >= 20 {
				break
			}
		}
		if b.Len() > 0 {
			slug = strings.Trim(b.String(), "-")
			if slug == "" {
				slug = "cmd"
			}
		}
	}
	var rnd [2]byte
	_, _ = rand.Read(rnd[:])
	return fmt.Sprintf("auto-%s-%s", slug, hex.EncodeToString(rnd[:]))
}

// RunOrPromote launches an allowlisted command in ephemeral mode without
// persisting it to processes.json. If it exits before softTimeout, its entry
// is removed and the complete captured output is returned. If it is still
// running when softTimeout fires, it is promoted to a normal supervised
// process, persisted, and returned with a short initial tail snippet.
func (m *Manager) RunOrPromote(ctx context.Context, opts StartOptions, softTimeout time.Duration) (EphemeralResult, error) {
	m.switchMu.RLock()
	if err := m.runner().Check(opts.Argv); err != nil {
		m.switchMu.RUnlock()
		return EphemeralResult{}, err
	}
	if runner.IsRestart(opts.Argv) {
		m.switchMu.RUnlock()
		return EphemeralResult{}, fmt.Errorf("%s restarts this server; call it with run_command, not start_process", runner.RestartCommand)
	}
	dir, err := m.resolveDir(opts.Dir)
	if err != nil {
		m.switchMu.RUnlock()
		return EphemeralResult{}, err
	}
	env, err := normalizeEnv(opts.Env)
	if err != nil {
		m.switchMu.RUnlock()
		return EphemeralResult{}, err
	}
	if softTimeout <= 0 {
		softTimeout = DefaultAutoPromoteTimeout
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		m.switchMu.RUnlock()
		return EphemeralResult{}, ErrClosed
	}
	if m.runningLocked() >= m.maxProcesses {
		m.mu.Unlock()
		m.switchMu.RUnlock()
		return EphemeralResult{}, ErrTooMany
	}
	if len(m.procs) >= maxEntries && !m.evictLocked() {
		m.mu.Unlock()
		m.switchMu.RUnlock()
		return EphemeralResult{}, ErrTooMany
	}

	name := strings.TrimSpace(opts.Name)
	if name == "" || !nameRE.MatchString(name) {
		for i := 0; i < 8; i++ {
			cand := autoProcessName(opts.Argv)
			if _, exists := m.procs[cand]; !exists {
				name = cand
				break
			}
		}
	}
	if _, exists := m.procs[name]; exists {
		m.mu.Unlock()
		m.switchMu.RUnlock()
		return EphemeralResult{}, fmt.Errorf("%w: %s", ErrExists, name)
	}

	p := &Process{
		name:      name,
		argv:      append([]string(nil), opts.Argv...),
		dir:       dir,
		env:       env,
		logs:      newLogBuffer(EphemeralMaxLogBytes),
		startedAt: time.Now(),
		ready:     true,
		done:      make(chan struct{}),
		ephemeral: true,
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
		return EphemeralResult{}, fmt.Errorf("start %s: %w", runner.FormatArgv(opts.Argv), err)
	}

	tree, err := attachTree(cmd.Process.Pid)
	if err != nil {
		_ = cmd.Process.Kill()
		go func() { _ = cmd.Wait() }()
		m.mu.Unlock()
		m.switchMu.RUnlock()
		return EphemeralResult{}, fmt.Errorf("attach %s: %w", runner.FormatArgv(opts.Argv), err)
	}
	p.cmd = cmd
	p.tree = tree
	p.pid = cmd.Process.Pid
	p.running = true
	m.procs[name] = p
	m.order = append(m.order, name)

	go p.wait()
	m.mu.Unlock()
	// Release the switch lock before waiting for the soft timeout so a
	// workspace switch is not blocked while a long command runs.
	m.switchMu.RUnlock()

	timer := time.NewTimer(softTimeout)
	defer timer.Stop()

	select {
	case <-p.done:
		info := p.info()
		out := p.logs.Text()
		dropped := p.logs.Dropped()
		m.remove(name)
		return EphemeralResult{
			Info:      info,
			Output:    out,
			Truncated: dropped,
			Promoted:  false,
		}, nil
	case <-timer.C:
		p.promote(m.saveState)
		m.saveState()
		info := p.info()
		logs := p.logs.Read(promoteTailLines, 0)
		var lines []string
		for _, l := range logs.Lines {
			lines = append(lines, l.Text)
		}
		return EphemeralResult{
			Info:      info,
			Output:    strings.Join(lines, "\n"),
			Truncated: logs.Dropped,
			Promoted:  true,
		}, nil
	case <-ctx.Done():
		_ = p.terminate()
		go p.escalate(stopGrace)
		<-p.done
		m.remove(name)
		return EphemeralResult{}, runner.ErrCallerDeadline
	}
}

// Wait blocks until the named process exits, timeout elapses, or ctx is
// canceled. It returns done=true when the process has exited.
func (m *Manager) Wait(ctx context.Context, name string, timeout time.Duration) (Info, bool, error) {
	p := m.get(name)
	if p == nil {
		return Info{}, false, fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	if !p.isRunning() {
		return p.info(), true, nil
	}
	if timeout <= 0 {
		timeout = DefaultWaitTimeout
	}
	if timeout > MaxWaitTimeout {
		timeout = MaxWaitTimeout
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-p.done:
		return p.info(), true, nil
	case <-timer.C:
		return p.info(), false, nil
	case <-ctx.Done():
		return p.info(), false, ctx.Err()
	}
}
