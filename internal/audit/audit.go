// Package audit records an append-only JSONL trail of MCP tool calls with
// principal identity and outcome. Secrets and file contents are never logged.
package audit

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Entry represents a single line in audit.jsonl.
type Entry struct {
	TS          time.Time `json:"ts"`
	PrincipalID string    `json:"principal_id,omitempty"`
	AuthMethod  string    `json:"auth_method,omitempty"`
	Session     string    `json:"session,omitempty"`
	Workspace   string    `json:"workspace,omitempty"`
	RootKey     string    `json:"root_key,omitempty"`
	Tool        string    `json:"tool"`
	Path        string    `json:"path,omitempty"`
	DryRun      bool      `json:"dry_run,omitempty"`
	Yolo        bool      `json:"yolo,omitempty"`
	Result      string    `json:"result"` // "ok" or "error"
	Error       string    `json:"error,omitempty"`
}

// Logger writes JSONL audit entries safely from concurrent goroutines.
type Logger struct {
	mu   sync.Mutex
	path string
	sink Sink
}

// DefaultAuditPath returns ~/.config/ngodingmcp/audit.jsonl.
func DefaultAuditPath() (string, error) {
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cfgDir, "ngodingmcp", "audit.jsonl"), nil
}

// New returns an audit Logger writing to path.
func New(path string) *Logger {
	return &Logger{path: path}
}

// Path returns the active audit log file path, or empty when l is nil.
func (l *Logger) Path() string {
	if l == nil {
		return ""
	}
	return l.path
}

// maxAuditBytes rotates audit.jsonl to audit.jsonl.1 once it reaches 10 MiB.
const maxAuditBytes int64 = 10 << 20

// Record appends e as a single JSON line.
func (l *Logger) Record(e Entry) error {
	if l == nil {
		return nil
	}
	if e.TS.IsZero() {
		e.TS = time.Now().UTC()
	}
	if l.sink != nil {
		return l.sink.RecordAuditEvent(e)
	}
	if l.path == "" {
		return nil
	}
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	line = append(line, '\n')

	l.mu.Lock()
	defer l.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
		return err
	}
	var rotErr error
	if info, err := os.Stat(l.path); err == nil && info.Size() >= maxAuditBytes {
		for i := 2; i >= 1; i-- {
			if err := os.Rename(fmt.Sprintf("%s.%d", l.path, i), fmt.Sprintf("%s.%d", l.path, i+1)); err != nil && !os.IsNotExist(err) {
				rotErr = err
				break
			}
		}
		if rotErr == nil {
			if err := os.Rename(l.path, l.path+".1"); err != nil && !os.IsNotExist(err) {
				rotErr = err
			}
		}
	}
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return errors.Join(rotErr, err)
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return errors.Join(rotErr, err)
	}
	_, werr := f.Write(line)
	cerr := f.Close()
	if werr != nil {
		return errors.Join(rotErr, werr)
	}
	return errors.Join(rotErr, cerr)
}
