package webui

import (
	"errors"
	"net/http"
	"path/filepath"
	"strings"

	"ngodingmcp/internal/handoff"
)

func (u *UI) addHandoffRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /handoff", u.handleHandoffGet)
	mux.HandleFunc("PATCH /handoff", u.handleHandoffDone)
	mux.HandleFunc("DELETE /handoff", u.handleHandoffClear)
}

func handoffCanonicalRoot(root string) string {
	if root == "" {
		return ""
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		return resolved
	}
	return root
}

func (u *UI) handleHandoffGet(w http.ResponseWriter, r *http.Request) {
	if u.handoff == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"enabled": false,
			"exists":  false,
			"notes":   []handoff.HandoffNote{},
		})
		return
	}
	ws := u.requestWS(r)
	canon := handoffCanonicalRoot(ws.Root())
	sf, exists, err := u.handoff.Load(canon)
	if err != nil {
		if errors.Is(err, handoff.ErrCorruptStore) {
			writeJSON(w, http.StatusOK, map[string]any{
				"enabled": true,
				"exists":  false,
				"corrupt": true,
				"notes":   []handoff.HandoffNote{},
			})
			return
		}
		writeErr(w, err)
		return
	}
	notes := make([]handoff.HandoffNote, len(sf.Notes))
	copy(notes, sf.Notes)
	for i := range notes {
		notes[i].FromClient = u.resolveHandoffClient(notes[i].FromClient)
	}
	active, older := handoff.SelectActiveNote(notes)
	var lastAct *handoff.LastActivity
	if u.audit != nil {
		if act := handoff.LastActivityFromAudit(r.Context(), u.audit.Path(), canon); act != nil {
			act.Target = ws.ScrubPaths(act.Target)
			act.FromClient = u.resolveHandoffClient(act.FromClient)
			lastAct = act
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":       true,
		"exists":        exists,
		"workspace":     filepath.Base(canon),
		"active":        active,
		"older_notes":   older,
		"last_activity": lastAct,
		"notes":         notes,
	})
}

func (u *UI) resolveHandoffClient(raw string) string {
	s := strings.TrimSpace(raw)
	if u.auth == nil || s == "" {
		return s
	}
	idx := strings.LastIndex(s, " (")
	if idx < 0 || !strings.HasSuffix(s, ")") {
		return s
	}
	prefix := strings.TrimSpace(s[:idx])
	shortID := strings.TrimSpace(s[idx+2 : len(s)-1])
	if !strings.HasPrefix(shortID, "tok-") {
		return s
	}
	if prefix != "" && prefix != "ngodingmcp-user" && prefix != "oauth:ngodingmcp-user" {
		return s
	}
	if label := u.auth.ClientLabelForShortSession(shortID); label != "" {
		return handoff.FormatClientLabel(label, "", shortID)
	}
	return s
}

func (u *UI) handleHandoffDone(w http.ResponseWriter, r *http.Request) {
	if u.handoff == nil {
		writeJSON(w, http.StatusOK, map[string]bool{"ok": false})
		return
	}
	slot := strings.TrimSpace(r.URL.Query().Get("slot"))
	if slot == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "slot is required"})
		return
	}
	ws := u.requestWS(r)
	canon := handoffCanonicalRoot(ws.Root())
	updated, err := u.handoff.MarkSlotDone(canon, slot)
	if err != nil {
		writeErr(w, err)
		return
	}
	if updated {
		ws.Notify("handoff", "done", slot)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "updated": updated, "slot": slot})
}

func (u *UI) handleHandoffClear(w http.ResponseWriter, r *http.Request) {
	if u.handoff == nil {
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	ws := u.requestWS(r)
	canon := handoffCanonicalRoot(ws.Root())
	if slot := strings.TrimSpace(r.URL.Query().Get("slot")); slot != "" {
		removed, err := u.handoff.ClearSlot(canon, slot)
		if err != nil {
			writeErr(w, err)
			return
		}
		if removed {
			ws.Notify("handoff", "clear", slot)
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "removed": removed, "slot": slot})
		return
	}
	if err := u.handoff.Clear(canon); err != nil {
		writeErr(w, err)
		return
	}
	ws.Notify("handoff", "clear", "")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
