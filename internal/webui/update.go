package webui

import (
	"net/http"

	"ngodingmcp/internal/config"
	"ngodingmcp/internal/updater"
)

// SetUpdater attaches the release updater used by /api/update/*.
func (u *UI) SetUpdater(m *updater.Manager) { u.updater = m }

func (u *UI) addUpdateRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /update/status", u.handleUpdateStatus)
	mux.HandleFunc("POST /update/check", u.handleUpdateCheck)
	mux.HandleFunc("POST /update/apply", u.handleUpdateApply)
	mux.HandleFunc("PUT /update/config", u.handleUpdateConfig)
	mux.HandleFunc("GET /update/backups", u.handleUpdateBackupsList)
	mux.HandleFunc("POST /update/rollback", u.handleUpdateRollback)
	mux.HandleFunc("DELETE /update/backups/{name}", u.handleUpdateBackupDelete)
	mux.HandleFunc("POST /update/backups/prune", u.handleUpdateBackupsPrune)
}

func (u *UI) handleUpdateStatus(w http.ResponseWriter, r *http.Request) {
	if u.updater == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "updater is not configured"})
		return
	}
	writeJSON(w, http.StatusOK, u.updater.Status())
}

func (u *UI) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	if u.updater == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "updater is not configured"})
		return
	}
	st, err := u.updater.Check(r.Context())
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error":  err.Error(),
			"status": st,
		})
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (u *UI) handleUpdateApply(w http.ResponseWriter, r *http.Request) {
	if u.updater == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "updater is not configured"})
		return
	}
	res, err := u.updater.Apply(r.Context())
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusAccepted, res)
}

func (u *UI) handleUpdateConfig(w http.ResponseWriter, r *http.Request) {
	if u.updater == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "updater is not configured"})
		return
	}
	var req struct {
		AutoCheck *bool `json:"autoCheck"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.AutoCheck != nil {
		val := *req.AutoCheck
		if err := config.Update(func(c *config.Config) {
			c.AutoUpdateCheck = &val
		}); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	}
	writeJSON(w, http.StatusOK, u.updater.Status())
}

func (u *UI) handleUpdateBackupsList(w http.ResponseWriter, r *http.Request) {
	if u.updater == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "updater is not configured"})
		return
	}
	items, err := u.updater.ListBackups()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"backups":  items,
		"keepLast": updater.DefaultBackupKeepLast,
	})
}

func (u *UI) handleUpdateRollback(w http.ResponseWriter, r *http.Request) {
	if u.updater == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "updater is not configured"})
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	res, err := u.updater.Rollback(r.Context(), req.Name)
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusAccepted, res)
}

func (u *UI) handleUpdateBackupDelete(w http.ResponseWriter, r *http.Request) {
	if u.updater == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "updater is not configured"})
		return
	}
	name := r.PathValue("name")
	if err := u.updater.DeleteBackup(name); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": name})
}

func (u *UI) handleUpdateBackupsPrune(w http.ResponseWriter, r *http.Request) {
	if u.updater == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "updater is not configured"})
		return
	}
	var req struct {
		KeepLast *int `json:"keepLast"`
	}
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	keepLast := updater.DefaultBackupKeepLast
	if req.KeepLast != nil {
		keepLast = *req.KeepLast
	}
	res, err := u.updater.PruneBackups(keepLast)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}
