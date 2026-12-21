package procman

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

type persistedProcess struct {
	Name       string            `json:"name"`
	Argv       []string          `json:"argv"`
	Dir        string            `json:"dir,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
	PID        int               `json:"pid"`
	StartTicks uint64            `json:"startTicks,omitempty"`
	StartedAt  time.Time         `json:"startedAt"`
	EndedAt    time.Time         `json:"endedAt,omitempty"`
	ExitCode   int               `json:"exitCode"`
	Error      string            `json:"error,omitempty"`
	Running    bool              `json:"running"`
	Ready      bool              `json:"ready"`
}

func (m *Manager) saveState() {
	if m.statePath == "" {
		return
	}
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	m.mu.Lock()
	procs := make([]*Process, 0, len(m.order))
	for _, name := range m.order {
		if p := m.procs[name]; p != nil {
			procs = append(procs, p)
		}
	}
	m.mu.Unlock()

	items := make([]persistedProcess, 0, len(procs))
	for _, p := range procs {
		info := p.info()
		var startTicks uint64
		if info.Running && info.PID > 0 {
			startTicks, _ = pidStartTicks(info.PID)
		}
		items = append(items, persistedProcess{
			Name:       info.Name,
			Argv:       info.Argv,
			Dir:        info.Dir,
			Env:        cloneEnv(p.env),
			PID:        info.PID,
			StartTicks: startTicks,
			StartedAt:  info.StartedAt,
			EndedAt:    info.EndedAt,
			ExitCode:   info.ExitCode,
			Error:      info.Error,
			Running:    info.Running,
			Ready:      info.Ready,
		})
	}

	data, err := json.MarshalIndent(items, "", "  ")
	if err != nil {
		return
	}
	dir := filepath.Dir(m.statePath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".processes-*.tmp")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return
	}
	_ = os.Chmod(tmpName, 0o600)
	if err := os.Rename(tmpName, m.statePath); err != nil {
		_ = os.Remove(tmpName)
	}
}

func (m *Manager) loadState() {
	if m.statePath == "" {
		return
	}
	data, err := os.ReadFile(m.statePath)
	if err != nil {
		return
	}
	var items []persistedProcess
	if err := json.Unmarshal(data, &items); err != nil {
		return
	}
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, it := range items {
		if it.Name == "" || it.PID <= 0 {
			continue
		}
		if _, exists := m.procs[it.Name]; exists {
			continue
		}
		alive := it.Running && pidAlive(it.PID)
		if alive && it.StartTicks > 0 {
			if cur, ok := pidStartTicks(it.PID); ok && cur != it.StartTicks {
				// PID was recycled by the OS for a different process.
				alive = false
			}
		}
		endedAt := it.EndedAt
		if !alive && endedAt.IsZero() {
			endedAt = now
		}
		p := &Process{
			name:      it.Name,
			argv:      append([]string(nil), it.Argv...),
			dir:       it.Dir,
			env:       cloneEnv(it.Env),
			pid:       it.PID,
			startedAt: it.StartedAt,
			endedAt:   endedAt,
			exitCode:  it.ExitCode,
			errMsg:    it.Error,
			ready:     it.Ready,
			done:      make(chan struct{}),
			logs:      newLogBuffer(MaxLogBytes),
		}
		if alive {
			tree, err := attachTree(it.PID)
			if err == nil {
				p.tree = tree
			}
			p.running = true
			p.adopted = true
			go p.waitAdopted()
		} else {
			close(p.done)
		}
		m.procs[it.Name] = p
		m.order = append(m.order, it.Name)
	}
}

func cloneEnv(src map[string]string) map[string]string {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]string, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}
