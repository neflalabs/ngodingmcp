package audit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoggerRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	l := New(path)
	if err := l.Record(Entry{
		PrincipalID: "key:abc123",
		AuthMethod:  "api_key",
		Tool:        "apply_patch",
		Path:        "a.go",
		Result:      "ok",
	}); err != nil {
		t.Fatalf("Record: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected 1 line, got %d", len(lines))
	}
	var got Entry
	if err := json.Unmarshal([]byte(lines[0]), &got); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if got.PrincipalID != "key:abc123" || got.AuthMethod != "api_key" || got.Tool != "apply_patch" || got.Result != "ok" {
		t.Fatalf("unexpected entry: %+v", got)
	}
}
