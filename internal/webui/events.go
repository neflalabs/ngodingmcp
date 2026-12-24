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
// prepareSSE sets standard Server-Sent Events headers and returns the Flusher.
func prepareSSE(w http.ResponseWriter) (http.Flusher, bool) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return nil, false
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	return flusher, true
}

func (u *UI) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := prepareSSE(w)
	if !ok {
		return
	}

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
	if _, err := fmt.Fprintf(w, "data: %s\n\n", initPayload); err != nil {
		return
	}
	flusher.Flush()

	heartbeat := time.NewTicker(25 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case ev, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			payload, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "data: %s\n\n", payload); err != nil {
				return
			}
			flusher.Flush()
		case _, ok := <-sessionEvents:
			if !ok {
				sessionEvents = nil
				continue
			}
			if _, err := fmt.Fprint(w, "data: {\"op\":\"sessions\"}\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case <-heartbeat.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
		if events == nil && sessionEvents == nil {
			return
		}
	}
}
