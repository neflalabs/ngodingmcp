package audit

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoggerRotatesAtMaxBytes(t *testing.T) {
	p := filepath.Join(t.TempDir(), "audit.jsonl")
	// Pre-fill audit.jsonl to the rotation threshold.
	seed := make([]byte, maxAuditBytes)
	if err := os.WriteFile(p, seed, 0o600); err != nil {
		t.Fatal(err)
	}

	l := New(p)
	if err := l.Record(Entry{Tool: "read_file", Result: "ok"}); err != nil {
		t.Fatalf("Record: %v", err)
	}

	rotInfo, err := os.Stat(p + ".1")
	if err != nil {
		t.Fatalf("expected rotated file %s.1: %v", p, err)
	}
	if rotInfo.Size() != maxAuditBytes {
		t.Fatalf("rotated size = %d, want %d", rotInfo.Size(), maxAuditBytes)
	}
	curInfo, err := os.Stat(p)
	if err != nil {
		t.Fatalf("expected fresh audit file %s: %v", p, err)
	}
	if curInfo.Size() <= 0 || curInfo.Size() >= maxAuditBytes {
		t.Fatalf("new audit file size = %d, want small positive entry", curInfo.Size())
	}
}
