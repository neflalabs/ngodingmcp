package webui

import (
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/store"
)

func (u *UI) addStoreRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /db/audit", u.handleDBAuditList)
	mux.HandleFunc("GET /db/backup", u.handleDBBackup)
}

func csvSafeCell(s string) string {
	if s == "" {
		return ""
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	}
	return s
}

func (u *UI) handleDBAuditList(w http.ResponseWriter, r *http.Request) {
	if u.store == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "SQLite store is not enabled"})
		return
	}
	q := r.URL.Query()
	limit, err := queryInt(q.Get("limit"), 100)
	if err != nil || limit < 1 {
		writeErr(w, errStr("invalid limit"))
		return
	}
	if limit > 500 {
		limit = 500
	}
	filter := store.AuditFilter{
		Workspace: q.Get("workspace"),
		RootKey:   q.Get("root_key"),
		Tool:      q.Get("tool"),
		Result:    q.Get("result"),
		Limit:     limit,
	}
	if sinceStr := strings.TrimSpace(q.Get("since")); sinceStr != "" {
		t, perr := time.Parse(time.RFC3339, sinceStr)
		if perr != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid since timestamp (expected RFC3339)"})
			return
		}
		filter.Since = t
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	events, err := u.store.ListAuditEvents(ctx, filter)
	if err != nil {
		writeErr(w, err)
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if strings.EqualFold(strings.TrimSpace(q.Get("format")), "csv") {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="audit-events.csv"`)
		cw := csv.NewWriter(w)
		_ = cw.Write([]string{"ts", "principal_id", "auth_method", "session", "workspace", "root_key", "tool", "path", "dry_run", "yolo", "result", "error"})
		for _, e := range events {
			_ = cw.Write([]string{
				e.TS.UTC().Format(time.RFC3339Nano),
				csvSafeCell(e.PrincipalID),
				csvSafeCell(e.AuthMethod),
				csvSafeCell(e.Session),
				csvSafeCell(e.Workspace),
				csvSafeCell(e.RootKey),
				csvSafeCell(e.Tool),
				csvSafeCell(e.Path),
				strconv.FormatBool(e.DryRun),
				strconv.FormatBool(e.Yolo),
				csvSafeCell(e.Result),
				csvSafeCell(e.Error),
			})
		}
		cw.Flush()
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"events": events})
}

func (u *UI) handleDBBackup(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok || p.Method != "ui_session" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "downloading SQLite backup requires an active Web UI session"})
		return
	}
	if !sameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden: cross-origin request"})
		return
	}
	if u.store == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "SQLite store is not enabled"})
		return
	}
	tmpDir, err := os.MkdirTemp("", "ngodingmcp-backup-*")
	if err != nil {
		writeErr(w, err)
		return
	}
	defer os.RemoveAll(tmpDir)
	_ = os.Chmod(tmpDir, 0o700)

	dest := filepath.Join(tmpDir, store.DefaultDBFile)
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := u.store.BackupTo(ctx, dest); err != nil {
		writeErr(w, err)
		return
	}
	f, err := os.Open(dest)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer f.Close()

	filename := fmt.Sprintf("ngodingmcp-backup-%s.db", time.Now().UTC().Format("20060102T150405Z"))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if info, serr := f.Stat(); serr == nil {
		w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	}
	_, _ = io.Copy(w, f)
}
