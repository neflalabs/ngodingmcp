package procman

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type persistedProcess struct {
	Name      string            `json:"name"`
	Argv      []string          `json:"argv"`
	Dir       string            `json:"dir,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	PID       int               `json:"pid"`
	StartedAt time.Time         `json:"startedAt"`
	EndedAt   time.Time         `json:"endedAt,omitempty"`
	ExitCode  int               `json:"exitCode"`
	Error     string            `json:"error,omitempty"`
	Running   bool              `json:"running"`
	Ready     bool              `json:"ready"`
}

func (m *Manager) saveState() {
	if m.statePath == "" {
		return
	}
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
		items = append(items, persistedProcess{
			Name:      info.Name,
			Argv:      info.Argv,
			Dir:       info.Dir,
			Env:       cloneEnv(p.env),
			PID:       info.PID,
			StartedAt: info.StartedAt,
			EndedAt:   info.EndedAt,
			ExitCode:  info.ExitCode,
			Error:     info.Error,
			Running:   info.Running,
			Ready:     info.Ready,
		})
	}

	data, err := json.MarshalIndent(items, "", "  ")
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(m.statePath), 0o755); err != nil {
		return
	}
	tmp := m.statePath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, m.statePath)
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

func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	if err := syscall.Kill(pid, 0); err != nil {
		return false
	}
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return true
	}
	// Zombie processes still respond to kill(0) with nil; treat 'Z' as exited.
	if i := strings.LastIndexByte(string(data), ')'); i >= 0 && i+2 < len(data) && data[i+2] == 'Z' {
		return false
	}
	return true
}
