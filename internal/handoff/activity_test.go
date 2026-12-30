package handoff

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ngodingmcp/internal/audit"
)

func TestLastActivityFromAuditFilteringAndRotation(t *testing.T) {
	dir := t.TempDir()
	auditPath := filepath.Join(dir, "audit.jsonl")
	rootA := "/tmp/ws-a"
	rootB := "/tmp/ws-b"
	keyA := KeyForRoot(rootA)
	keyB := KeyForRoot(rootB)

	t1 := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Minute)
	t3 := t2.Add(time.Minute)

	writeLines := func(path string, lines ...any) {
		t.Helper()
		var b strings.Builder
		for _, item := range lines {
			if s, ok := item.(string); ok {
				b.WriteString(s + "\n")
				continue
			}
			raw, err := json.Marshal(item)
			if err != nil {
				t.Fatal(err)
			}
			b.Write(raw)
			b.WriteByte('\n')
		}
		if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Older matching entry in rotated audit.jsonl.1
	writeLines(auditPath+".1",
		audit.Entry{TS: t1, RootKey: keyA, Tool: "edit_file", Path: "old.go", PrincipalID: "tok-1", Session: "s1", Result: "ok"},
	)
	// Current audit.jsonl has only non-matching entries (wrong root, dry_run, read-only, corrupt line)
	writeLines(auditPath,
		"{corrupt json line",
		audit.Entry{TS: t2, RootKey: keyB, Tool: "write_file", Path: "other.go", PrincipalID: "tok-2", Result: "ok"},
		audit.Entry{TS: t2.Add(time.Second), RootKey: keyA, Tool: "edit_file", Path: "dry.go", DryRun: true, PrincipalID: "tok-1", Result: "ok"},
		audit.Entry{TS: t3, RootKey: keyA, Tool: "read_file", Path: "old.go", PrincipalID: "tok-1", Result: "ok"},
		audit.Entry{TS: t3, RootKey: keyA, Tool: "handoff", Path: "get", PrincipalID: "tok-1", Result: "ok"},
	)

	act := LastActivityFromAudit(context.Background(), auditPath, rootA)
	if act == nil {
		t.Fatal("expected fallback match in audit.jsonl.1")
	}
	if act.Tool != "edit_file" || act.Target != "old.go" || act.FromClient != "tok-1 (s1)" || act.Result != "ok" {
		t.Fatalf("unexpected activity: %+v", act)
	}

	// Cancelled context returns nil immediately
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := LastActivityFromAudit(ctx, auditPath, rootA); got != nil {
		t.Fatalf("expected nil on canceled context, got %+v", got)
	}
}

func TestLastActivityFromAuditTailSeekTruncatedFirstLine(t *testing.T) {
	dir := t.TempDir()
	auditPath := filepath.Join(dir, "audit.jsonl")
	root := "/tmp/ws-big"
	key := KeyForRoot(root)

	// Write >512 KiB of padding entries so seek lands mid-line
	var b strings.Builder
	pad, _ := json.Marshal(audit.Entry{
		TS:      time.Now().UTC(),
		RootKey: key,
		Tool:    "read_file",
		Path:    strings.Repeat("x", 120),
		Result:  "ok",
	})
	for b.Len() < int(maxAuditTailBytes)+8192 {
		b.Write(pad)
		b.WriteByte('\n')
	}
	wantTime := time.Date(2026, 12, 30, 12, 30, 0, 0, time.UTC)
	last, _ := json.Marshal(audit.Entry{
		TS:          wantTime,
		RootKey:     key,
		Tool:        "run_command",
		Path:        "go (+2 args)",
		PrincipalID: "key:abc",
		Result:      "error",
	})
	b.Write(last)
	b.WriteByte('\n')
	if err := os.WriteFile(auditPath, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	act := LastActivityFromAudit(context.Background(), auditPath, root)
	if act == nil {
		t.Fatal("expected newest entry after tail seek")
	}
	if act.Tool != "run_command" || act.Target != "go (+2 args)" || act.Result != "error" || !act.At.Equal(wantTime) {
		t.Fatalf("unexpected activity after seek: %+v", act)
	}
}

func TestLastActivityFromAuditSkipsRotatedFallbackWhenActiveTruncated(t *testing.T) {
	dir := t.TempDir()
	auditPath := filepath.Join(dir, "audit.jsonl")
	root := "/tmp/ws-trunc-fallback"
	key := KeyForRoot(root)

	tOld := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	tNew := tOld.Add(time.Hour)

	oldEntry, _ := json.Marshal(audit.Entry{
		TS:          tOld,
		RootKey:     key,
		Tool:        "edit_file",
		Path:        "stale.go",
		PrincipalID: "tok-old",
		Result:      "ok",
	})
	if err := os.WriteFile(auditPath+".1", append(oldEntry, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}

	// Put a newer mutation at the start of audit.jsonl, followed by >512 KiB of read_file calls.
	var b strings.Builder
	newEntry, _ := json.Marshal(audit.Entry{
		TS:          tNew,
		RootKey:     key,
		Tool:        "write_file",
		Path:        "newer.go",
		PrincipalID: "tok-new",
		Result:      "ok",
	})
	b.Write(newEntry)
	b.WriteByte('\n')

	pad, _ := json.Marshal(audit.Entry{
		TS:      tNew.Add(time.Minute),
		RootKey: key,
		Tool:    "read_file",
		Path:    strings.Repeat("y", 120),
		Result:  "ok",
	})
	for b.Len() < int(maxAuditTailBytes)+8192 {
		b.Write(pad)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(auditPath, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	if act := LastActivityFromAudit(context.Background(), auditPath, root); act != nil {
		t.Fatalf("expected nil instead of stale rotated entry from audit.jsonl.1, got %+v", act)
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
