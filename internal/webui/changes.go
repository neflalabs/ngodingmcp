package webui

import (
	"net/http"
	"ngodingmcp/internal/changehistory"
	"strings"
)

const (
	defaultChangesLimit = 50
	maxChangesLimit     = 200
)

func (u *UI) addChangesRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /changes", u.handleChangesList)
	mux.HandleFunc("GET /changes/{id}", u.handleChangesGet)
	mux.HandleFunc("DELETE /changes", u.handleChangesClear)
}

func (u *UI) handleChangesList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, err := queryInt(q.Get("limit"), defaultChangesLimit)
	if err != nil || limit < 1 {
		writeErr(w, errStr("invalid limit"))
		return
	}
	if limit > maxChangesLimit {
		limit = maxChangesLimit
	}
	op := strings.TrimSpace(q.Get("op"))
	path := strings.TrimSpace(q.Get("path"))

	items := []changehistory.Change{}
	if h := u.requestWS(r).ChangeHistory(); h != nil {
		items = h.List(limit, op, path)
	}
	writeJSON(w, http.StatusOK, map[string]any{"changes": items})
}

func (u *UI) handleChangesGet(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeErr(w, errStr("missing change id"))
		return
	}
	h := u.requestWS(r).ChangeHistory()
	if h == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "change not found"})
		return
	}
	chg, ok := h.Get(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "change not found"})
		return
	}
	writeJSON(w, http.StatusOK, chg)
}

func (u *UI) handleChangesClear(w http.ResponseWriter, r *http.Request) {
	if h := u.requestWS(r).ChangeHistory(); h != nil {
		if err := h.Clear(); err != nil {
			writeErr(w, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
