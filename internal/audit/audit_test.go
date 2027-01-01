package audit

import (
	"context"
	"testing"
)

type memSink struct {
	entries []Entry
}

func (m *memSink) RecordAuditEvent(e Entry) error {
	m.entries = append(m.entries, e)
	return nil
}

func (m *memSink) LatestMutatingEvent(context.Context, string, []string) (*Entry, error) {
	return nil, nil
}

func TestLoggerRecordUsesSink(t *testing.T) {
	sink := &memSink{}
	l := NewWithSink(sink)
	if !l.HasSink() {
		t.Fatal("expected HasSink() = true")
	}
	if err := l.Record(Entry{
		PrincipalID: "key:abc123",
		AuthMethod:  "api_key",
		Tool:        "apply_patch",
		Path:        "a.go",
		Result:      "ok",
	}); err != nil {
		t.Fatalf("Record: %v", err)
	}
	if len(sink.entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(sink.entries))
	}
	got := sink.entries[0]
	if got.PrincipalID != "key:abc123" || got.AuthMethod != "api_key" || got.Tool != "apply_patch" || got.Result != "ok" {
		t.Fatalf("unexpected entry: %+v", got)
	}
	if got.TS.IsZero() {
		t.Fatal("expected Record to populate TS when zero")
	}

	// Nil logger or empty sink is a safe no-op.
	var nilLogger *Logger
	if err := nilLogger.Record(Entry{Tool: "read_file", Result: "ok"}); err != nil {
		t.Fatalf("nil logger Record: %v", err)
	}
}
