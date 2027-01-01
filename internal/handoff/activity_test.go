package handoff

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"ngodingmcp/internal/audit"
)

type fakeAuditSink struct {
	entry *audit.Entry
	err   error
	calls int
}

func (f *fakeAuditSink) RecordAuditEvent(audit.Entry) error { return nil }

func (f *fakeAuditSink) LatestMutatingEvent(ctx context.Context, rootKey string, tools []string) (*audit.Entry, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	if f.entry == nil || f.entry.RootKey != rootKey {
		return nil, nil
	}
	return f.entry, nil
}

func TestLastActivityFromLoggerUsesSink(t *testing.T) {
	root := "/tmp/ws-a"
	key := KeyForRoot(root)
	wantTime := time.Date(2026, 12, 30, 12, 30, 0, 0, time.UTC)

	sink := &fakeAuditSink{
		entry: &audit.Entry{
			TS:          wantTime,
			RootKey:     key,
			Tool:        "edit_file",
			Path:        "main.go",
			PrincipalID: "oauth:tok-1",
			Session:     "s1",
			Result:      "ok",
		},
	}
	logger := audit.NewWithSink(sink)

	act := LastActivityFromLogger(context.Background(), logger, root)
	if act == nil {
		t.Fatal("expected activity from sink")
	}
	if act.Tool != "edit_file" || act.Target != "main.go" || act.FromClient != "tok-1 (s1)" || act.Result != "ok" || !act.At.Equal(wantTime) {
		t.Fatalf("unexpected activity: %+v", act)
	}

	// Wrong root returns nil.
	if got := LastActivityFromLogger(context.Background(), logger, "/tmp/ws-b"); got != nil {
		t.Fatalf("expected nil for unmatched root, got %+v", got)
	}

	// Canceled context skips sink query.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	before := sink.calls
	if got := LastActivityFromLogger(ctx, logger, root); got != nil {
		t.Fatalf("expected nil on canceled context, got %+v", got)
	}
	if sink.calls != before {
		t.Fatalf("expected sink not to be called on canceled context")
	}

	// Logger without SQLite sink returns nil (no JSONL tail fallback).
	noSinkLogger := audit.New(filepath.Join(t.TempDir(), "audit.jsonl"))
	if got := LastActivityFromLogger(context.Background(), noSinkLogger, root); got != nil {
		t.Fatalf("expected nil without sink, got %+v", got)
	}
}

func TestFormatClientLabel(t *testing.T) {
	cases := []struct {
		label, principal, session string
		want                      string
	}{
		{"mayaAi", "oauth:ngodingmcp-user", "tok-5d59", "mayaAi (tok-5d59)"},
		{"", "oauth:ngodingmcp-user", "tok-0ead", "ngodingmcp-user (tok-0ead)"},
		{"", "tok-1", "s1", "tok-1 (s1)"},
		{"", "", "tok-abc", "tok-abc"},
		{"cli", "", "", "cli"},
		{"", "", "", "unknown"},
	}
	for _, tc := range cases {
		if got := FormatClientLabel(tc.label, tc.principal, tc.session); got != tc.want {
			t.Errorf("FormatClientLabel(%q, %q, %q) = %q, want %q", tc.label, tc.principal, tc.session, got, tc.want)
		}
	}
}
