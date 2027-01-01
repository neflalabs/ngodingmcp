package logbuf

import (
	"bytes"
	"log/slog"
	"sync"
	"testing"
	"time"
)

func TestBufferFIFOAndSeqOrder(t *testing.T) {
	buf := New(3)
	for i := 1; i <= 5; i++ {
		buf.Append(Entry{Msg: "m", Attrs: map[string]any{"i": i}})
	}
	if buf.Len() != 3 {
		t.Fatalf("len = %d, want 3", buf.Len())
	}
	got := buf.Snapshot(0)
	if len(got) != 3 {
		t.Fatalf("snapshot len = %d, want 3", len(got))
	}
	wantSeqs := []uint64{3, 4, 5}
	for idx, want := range wantSeqs {
		if got[idx].Seq != want {
			t.Fatalf("got[%d].Seq = %d, want %d", idx, got[idx].Seq, want)
		}
	}
	lastTwo := buf.Snapshot(2)
	if len(lastTwo) != 2 || lastTwo[0].Seq != 4 || lastTwo[1].Seq != 5 {
		t.Fatalf("Snapshot(2) = %+v, want seqs [4 5]", lastTwo)
	}
}

func TestHandlerRedactsSecretsAndForwards(t *testing.T) {
	var downstream bytes.Buffer
	base := slog.NewTextHandler(&downstream, nil)
	buf := New(10)
	logger := slog.New(NewHandler(base, buf))

	logger.Info("oauth exchange",
		"token", "super-secret",
		"authorization", "Bearer abc123",
		"cookie", "session=xyz",
		"secret", "s3cr3t",
		"code", "oauth-code-99",
		"refresh_token", "rt-123",
		"raw_header", "Bearer leaked-in-value",
		"content_tokens", 142,
		"structured_tokens", 35,
		"status", 200,
	)

	if downstream.Len() == 0 {
		t.Fatal("expected downstream handler to receive log output")
	}

	got := buf.Snapshot(0)
	if len(got) != 1 {
		t.Fatalf("len = %d, want 1", len(got))
	}
	e := got[0]
	if e.Category != "oauth" {
		t.Fatalf("category = %q, want oauth", e.Category)
	}
	if e.Level != "info" {
		t.Fatalf("level = %q, want info", e.Level)
	}
	for _, k := range []string{"token", "authorization", "cookie", "secret", "code", "refresh_token", "raw_header"} {
		if e.Attrs[k] != redactedValue {
			t.Fatalf("attrs[%q] = %v, want %s", k, e.Attrs[k], redactedValue)
		}
	}
	if e.Attrs["content_tokens"] != int64(142) {
		t.Fatalf("attrs[content_tokens] = %v (%T), want int64(142)", e.Attrs["content_tokens"], e.Attrs["content_tokens"])
	}
	if e.Attrs["structured_tokens"] != int64(35) {
		t.Fatalf("attrs[structured_tokens] = %v (%T), want int64(35)", e.Attrs["structured_tokens"], e.Attrs["structured_tokens"])
	}
	if e.Attrs["status"] != int64(200) {
		t.Fatalf("attrs[status] = %v (%T), want int64(200)", e.Attrs["status"], e.Attrs["status"])
	}
}

func TestSubscribeNonBlocking(t *testing.T) {
	buf := New(10)
	ch, cancel := buf.Subscribe()
	defer cancel()

	// Fill past DefaultSubBuffer without reading; Append must not block.
	done := make(chan struct{})
	go func() {
		for i := 0; i < DefaultSubBuffer+20; i++ {
			buf.Append(Entry{Msg: "burst"})
		}
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Append blocked on slow subscriber")
	}

	if len(ch) != DefaultSubBuffer {
		t.Fatalf("subscriber buffer len = %d, want %d", len(ch), DefaultSubBuffer)
	}
}

func TestConcurrentAppendAndSnapshot(t *testing.T) {
	buf := New(50)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				buf.Append(Entry{Msg: "http request", Attrs: map[string]any{"method": "GET", "path": "/api/ping"}})
				_ = buf.Snapshot(10)
			}
		}()
	}
	wg.Wait()
	if buf.Len() != 50 {
		t.Fatalf("len = %d, want 50", buf.Len())
	}
	entries := buf.Snapshot(0)
	for i := 1; i < len(entries); i++ {
		if entries[i].Seq <= entries[i-1].Seq {
			t.Fatalf("seqs not strictly increasing at %d: %d <= %d", i, entries[i].Seq, entries[i-1].Seq)
		}
	}
}

func TestClassifyCategory(t *testing.T) {
	tests := []struct {
		name  string
		msg   string
		attrs map[string]any
		want  string
	}{
		{name: "explicit category wins", msg: "→ oauth", attrs: map[string]any{"category": "custom"}, want: "custom"},
		{name: "arrow edit on auth file", msg: "→ replace_text internal/auth/auth.go", want: "mcp"},
		{name: "arrow run_command with token", msg: "→ run_command go test -run TestSyncClientTokens", want: "mcp"},
		{name: "tools/call count_tokens", msg: "tools/call count_tokens", want: "mcp"},
		{name: "activity mentioning login", msg: "activity login handler", want: "mcp"},
		{name: "mcp auth rejected stays oauth", msg: "mcp auth rejected", want: "oauth"},
		{name: "oauth exchange stays oauth", msg: "oauth exchange", want: "oauth"},
		{name: "generic mcp message", msg: "mcp session started", want: "mcp"},
		{name: "http attrs", msg: "request", attrs: map[string]any{"method": "GET", "path": "/api/logs"}, want: "http"},
		{name: "default system", msg: "server started", want: "system"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyCategory(tc.msg, tc.attrs); got != tc.want {
				t.Fatalf("classifyCategory(%q, %v) = %q, want %q", tc.msg, tc.attrs, got, tc.want)
			}
		})
	}
}
