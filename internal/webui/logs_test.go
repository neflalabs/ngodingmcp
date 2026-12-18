package webui

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"ngodingmcp/internal/logbuf"
	"strings"
	"testing"
	"time"
)

func TestHandleLogsFilterAndLimit(t *testing.T) {
	buf := logbuf.New(20)
	buf.Append(logbuf.Entry{Level: "info", Category: "mcp", Msg: "list_workspaces"})
	buf.Append(logbuf.Entry{Level: "warn", Category: "oauth", Msg: "token rejected"})
	buf.Append(logbuf.Entry{Level: "error", Category: "http", Msg: "boom"})
	buf.Append(logbuf.Entry{Level: "info", Category: "mcp", Msg: "read_file"})

	ui := New(nil, nil, "test")
	ui.SetLogBuffer(buf)
	h := ui.API()

	// Filter by category=mcp
	req := httptest.NewRequest(http.MethodGet, "/logs?category=mcp&limit=10", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var resp struct {
		Entries []logbuf.Entry `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Entries) != 2 || resp.Entries[0].Msg != "list_workspaces" || resp.Entries[1].Msg != "read_file" {
		t.Fatalf("unexpected mcp entries: %+v", resp.Entries)
	}

	// Filter by level=errors (warn + error)
	req = httptest.NewRequest(http.MethodGet, "/logs?level=errors", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	resp.Entries = nil
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Entries) != 2 || resp.Entries[0].Level != "warn" || resp.Entries[1].Level != "error" {
		t.Fatalf("unexpected error entries: %+v", resp.Entries)
	}
}

func TestHandleLogsNilBuffer(t *testing.T) {
	ui := New(nil, nil, "test")
	h := ui.API()

	req := httptest.NewRequest(http.MethodGet, "/logs", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var resp struct {
		Entries []logbuf.Entry `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Entries) != 0 {
		t.Fatalf("expected empty entries, got %d", len(resp.Entries))
	}
}

func TestHandleLogsStreamHelloAndLiveEntry(t *testing.T) {
	buf := logbuf.New(10)
	buf.Append(logbuf.Entry{Level: "info", Category: "system", Msg: "startup"})

	ui := New(nil, nil, "test")
	ui.SetLogBuffer(buf)
	srv := httptest.NewServer(ui.API())
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/logs/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()

	if ct := res.Header.Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("content-type = %q, want text/event-stream", ct)
	}

	sc := bufio.NewScanner(res.Body)
	if !sc.Scan() {
		t.Fatal("expected hello event")
	}
	helloLine := sc.Text()
	if !strings.Contains(helloLine, `"op":"hello"`) || !strings.Contains(helloLine, `"seq":1`) {
		t.Fatalf("unexpected hello line: %q", helloLine)
	}

	// Consume blank line separator, then publish a live entry.
	sc.Scan()
	buf.Append(logbuf.Entry{Level: "info", Category: "mcp", Msg: "live_tool"})

	if !sc.Scan() {
		t.Fatal("expected live entry event")
	}
	entryLine := sc.Text()
	if !strings.Contains(entryLine, `"msg":"live_tool"`) || !strings.Contains(entryLine, `"seq":2`) {
		t.Fatalf("unexpected live entry line: %q", entryLine)
	}
}
