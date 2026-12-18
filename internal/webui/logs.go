package webui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"ngodingmcp/internal/logbuf"
	"strings"
	"time"
)

const (
	defaultLogsLimit = 100
	maxLogsLimit     = 500
)

func (u *UI) addLogsRoutes(mux *http.ServeMux) {
	// Logs only read from the in-memory ring buffer; keep them outside
	// holdWorkspace so they remain available during workspace switches.
	mux.HandleFunc("GET /logs", u.handleLogs)
	mux.HandleFunc("GET /logs/stream", u.handleLogsStream)
}

func (u *UI) handleLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, err := queryInt(q.Get("limit"), defaultLogsLimit)
	if err != nil || limit < 1 {
		writeErr(w, errStr("invalid limit"))
		return
	}
	if limit > maxLogsLimit {
		limit = maxLogsLimit
	}
	category := strings.ToLower(strings.TrimSpace(q.Get("category")))
	level := strings.ToLower(strings.TrimSpace(q.Get("level")))

	entries := []logbuf.Entry{}
	if u.logBuf != nil {
		// Read full snapshot before filtering so limit applies after filters.
		raw := u.logBuf.Snapshot(0)
		filtered := make([]logbuf.Entry, 0, len(raw))
		for _, e := range raw {
			if !matchLogEntry(e, category, level) {
				continue
			}
			filtered = append(filtered, e)
		}
		if len(filtered) > limit {
			filtered = filtered[len(filtered)-limit:]
		}
		entries = filtered
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

func matchLogEntry(e logbuf.Entry, category, level string) bool {
	if category != "" && category != "all" && strings.ToLower(e.Category) != category {
		return false
	}
	if level != "" && level != "all" {
		el := strings.ToLower(e.Level)
		if level == "errors" || level == "warn+" {
			if el != "warn" && el != "error" {
				return false
			}
		} else if el != level {
			return false
		}
	}
	return true
}

func (u *UI) handleLogsStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	var lastSeq uint64
	if u.logBuf != nil {
		if snap := u.logBuf.Snapshot(1); len(snap) > 0 {
			lastSeq = snap[0].Seq
		}
	}
	initPayload, _ := json.Marshal(map[string]any{
		"seq": lastSeq,
		"op":  "hello",
	})
	_, _ = fmt.Fprintf(w, "data: %s\n\n", initPayload)
	flusher.Flush()

	if u.logBuf == nil {
		return
	}
	ch, unsubscribe := u.logBuf.Subscribe()
	defer unsubscribe()

	heartbeat := time.NewTicker(25 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case entry, ok := <-ch:
			if !ok {
				return
			}
			payload, err := json.Marshal(entry)
			if err != nil {
				continue
			}
			_, _ = fmt.Fprintf(w, "data: %s\n\n", payload)
			flusher.Flush()
		case <-heartbeat.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}
