// Package audit records an append-only trail of MCP tool calls with
// principal identity and outcome via a database-backed Sink (SQLite).
// Secrets and file contents are never logged.
package audit

import (
	"os"
	"path/filepath"
	"time"
)

// Entry represents a single audit event.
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

// Logger writes audit entries synchronously to a database-backed Sink.
type Logger struct {
	sink Sink
}

// DefaultAuditPath returns ~/.config/ngodingmcp/audit.jsonl for one-time legacy import.
func DefaultAuditPath() (string, error) {
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cfgDir, "ngodingmcp", "audit.jsonl"), nil
}

// Record writes e synchronously to the backing Sink.
func (l *Logger) Record(e Entry) error {
	if l == nil || l.sink == nil {
		return nil
	}
	if e.TS.IsZero() {
		e.TS = time.Now().UTC()
	}
	return l.sink.RecordAuditEvent(e)
}
