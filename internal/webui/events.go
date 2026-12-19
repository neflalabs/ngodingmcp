package webui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// SessionEventSource is implemented by a Workspaces backend that can notify
// the UI when active MCP session state changes (connect, switch, delete,
// sweep). The event carries no payload; clients re-read /api/workspaces.
type SessionEventSource interface {
	SubscribeSessions() (<-chan struct{}, func())
}

// handleEvents streams workspace change notifications over Server-Sent Events
// (SSE) so the browser UI reacts immediately when files are created, modified,
// renamed, or deleted by MCP tool calls or other sessions. Session registry
// changes are pushed on the same stream as {"op":"sessions"}.
func (u *UI) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ws := u.requestWS(r)
	events, unsubscribe := ws.Subscribe()
	defer unsubscribe()

	var sessionEvents <-chan struct{}
	if src, ok := u.workspaces.(SessionEventSource); ok {
		ch, unsubscribeSessions := src.SubscribeSessions()
		sessionEvents = ch
		if unsubscribeSessions != nil {
			defer unsubscribeSessions()
		}
	}

	// Send initial hello with current revision so the client can detect missed
	// updates on reconnect.
	initPayload, _ := json.Marshal(map[string]any{
		"seq": ws.Revision(),
		"op":  "hello",
	})
	_, _ = fmt.Fprintf(w, "data: %s\n\n", initPayload)
	flusher.Flush()

	heartbeat := time.NewTicker(25 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case ev := <-events:
			payload, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			_, _ = fmt.Fprintf(w, "data: %s\n\n", payload)
			flusher.Flush()
		case <-sessionEvents:
			_, _ = fmt.Fprint(w, "data: {\"op\":\"sessions\"}\n\n")
			flusher.Flush()
		case <-heartbeat.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}
