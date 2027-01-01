package logbuf

import (
	"bytes"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRedactMessage(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{
			in:   "GET /oauth/callback?code=secret-code-123&state=ok",
			want: "GET /oauth/callback?code=[REDACTED]&state=ok",
		},
		{
			in:   "auth header Bearer eyJhbGciOiJIUzI1NiJ9.abc failed",
			want: "auth header Bearer [REDACTED] failed",
		},
		{
			in:   "using api key ngm_1234567890abcdef in request",
			want: "using api key [REDACTED] in request",
		},
		{
			in:   "→ read_file internal/auth/auth.go",
			want: "→ read_file internal/auth/auth.go",
		},
	}
	for _, tc := range tests {
		got := redactMessage(tc.in)
		if got != tc.want {
			t.Errorf("redactMessage(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	var downstream bytes.Buffer
	buf := New(10)
	logger := slog.New(NewHandler(slog.NewTextHandler(&downstream, nil), buf))
	logger.Warn("request failed Bearer supersecret999 token=keep-attr-redaction")
	entries := buf.Snapshot(0)
	if len(entries) != 1 {
		t.Fatalf("len = %d, want 1", len(entries))
	}
	if strings.Contains(entries[0].Msg, "supersecret999") {
		t.Fatalf("secret leaked in Msg: %q", entries[0].Msg)
	}
}

func TestSeedAndAsyncPersistence(t *testing.T) {
	buf := New(5)
	base := time.Now().Add(-time.Minute)
	buf.Seed([]Entry{
		{Seq: 10, Time: base, Level: "info", Category: "mcp", Msg: "old-1"},
		{Seq: 11, Time: base.Add(time.Second), Level: "warn", Category: "oauth", Msg: "old-2"},
	}, 11)

	var mu sync.Mutex
	var flushed []Entry
	buf.EnablePersistence(func(batch []Entry) error {
		mu.Lock()
		flushed = append(flushed, batch...)
		mu.Unlock()
		return nil
	})

	buf.Append(Entry{Level: "info", Category: "mcp", Msg: "new-1"})
	buf.Append(Entry{Level: "error", Category: "system", Msg: "new-2"})
	buf.Close()

	mu.Lock()
	defer mu.Unlock()
	if len(flushed) != 2 {
		t.Fatalf("flushed len = %d, want 2", len(flushed))
	}
	if flushed[0].Seq != 12 || flushed[0].Msg != "new-1" {
		t.Fatalf("flushed[0] = %+v, want seq=12 msg=new-1", flushed[0])
	}
	if flushed[1].Seq != 13 || flushed[1].Msg != "new-2" {
		t.Fatalf("flushed[1] = %+v, want seq=13 msg=new-2", flushed[1])
	}
	if got := buf.DroppedCount(); got != 0 {
		t.Fatalf("dropped = %d, want 0", got)
	}
}

func TestRedactAttrsNestedAndAPIKey(t *testing.T) {
	var downstream bytes.Buffer
	buf := New(10)
	logger := slog.New(NewHandler(slog.NewTextHandler(&downstream, nil), buf))
	logger.Info("attr check",
		"note", "key=ngm_1234567890abcdef",
		"payload", map[string]any{
			"authorization": "Bearer secret-in-map",
			"detail":        "embedded ngm_abcdef1234567890 token",
			"nested": []any{
				"Bearer nested-bearer-token",
				map[string]string{"url": "https://example.com/?api_key=xyz987"},
			},
		},
		"items", []string{"ok", "token ngm_slice1234567890"},
	)

	entries := buf.Snapshot(0)
	if len(entries) != 1 {
		t.Fatalf("len = %d, want 1", len(entries))
	}
	attrs := entries[0].Attrs
	if attrs["note"] != "key=[REDACTED]" {
		t.Fatalf("note = %#v", attrs["note"])
	}
	payload, ok := attrs["payload"].(map[string]any)
	if !ok {
		t.Fatalf("payload type = %T", attrs["payload"])
	}
	if payload["authorization"] != redactedValue {
		t.Fatalf("payload.authorization = %#v", payload["authorization"])
	}
	if payload["detail"] != "embedded [REDACTED] token" {
		t.Fatalf("payload.detail = %#v", payload["detail"])
	}
	nested, ok := payload["nested"].([]any)
	if !ok || len(nested) != 2 {
		t.Fatalf("payload.nested = %#v", payload["nested"])
	}
	if nested[0] != redactedValue {
		t.Fatalf("nested[0] = %#v", nested[0])
	}
	inner, ok := nested[1].(map[string]string)
	if !ok || inner["url"] != "https://example.com/?api_key=[REDACTED]" {
		t.Fatalf("nested[1] = %#v", nested[1])
	}
	items, ok := attrs["items"].([]string)
	if !ok || len(items) != 2 || items[1] != "token [REDACTED]" {
		t.Fatalf("items = %#v", attrs["items"])
	}
}
