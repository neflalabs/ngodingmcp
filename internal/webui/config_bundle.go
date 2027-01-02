package webui

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/bundle"
)

const maxInspectUploadBytes = 256 << 20 // 256 MiB

func (u *UI) addConfigBundleRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /config/export", u.handleConfigExport)
	mux.HandleFunc("POST /config/inspect", u.handleConfigInspect)
	mux.HandleFunc("POST /config/import", u.handleConfigImport)
}

func (u *UI) handleConfigExport(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok || p.Method != "ui_session" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "exporting config bundle requires an active Web UI session"})
		return
	}
	if !sameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden: cross-origin request"})
		return
	}

	rawMode := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mode")))
	var mode bundle.Mode
	switch rawMode {
	case "":
		// Preserve legacy schema 1 when no mode is requested.
		mode = ""
	case string(bundle.ModeFull):
		mode = bundle.ModeFull
	case string(bundle.ModePortable):
		mode = bundle.ModePortable
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid mode (want full or portable)"})
		return
	}

	tmpDir, err := os.MkdirTemp("", "ngodingmcp-export-*")
	if err != nil {
		if u.logger != nil {
			u.logger.Error("config export failed to create temp dir", "err", err)
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to export config bundle"})
		return
	}
	defer os.RemoveAll(tmpDir)
	if err := os.Chmod(tmpDir, 0o700); err != nil {
		if u.logger != nil {
			u.logger.Error("config export failed to chmod temp dir", "err", err)
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to export config bundle"})
		return
	}

	label := "portable"
	if mode == bundle.ModeFull {
		label = "backup-full"
	} else if mode == bundle.ModePortable {
		label = "backup-portable"
	}
	filename := fmt.Sprintf("ngodingmcp-%s-%s.tar.gz", label, time.Now().UTC().Format("20060102"))
	outPath := filepath.Join(tmpDir, filename)
	if _, err := bundle.Export(bundle.ExportOptions{
		OutPath: outPath,
		Mode:    mode,
		Store:   u.store,
	}); err != nil {
		if u.logger != nil {
			u.logger.Error("config export failed", "err", err)
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to export config bundle"})
		return
	}
	f, err := os.Open(outPath)
	if err != nil {
		if u.logger != nil {
			u.logger.Error("config export failed to open archive", "err", err)
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to export config bundle"})
		return
	}
	defer f.Close()

	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if info, serr := f.Stat(); serr == nil {
		w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	}
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
}

func stageArchiveUpload(w http.ResponseWriter, r *http.Request) (tmpDir, archivePath string, size int64, ok bool) {
	var err error
	tmpDir, err = os.MkdirTemp("", "ngodingmcp-upload-*")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to create temp dir"})
		return "", "", 0, false
	}
	_ = os.Chmod(tmpDir, 0o700)

	archivePath = filepath.Join(tmpDir, "upload.tar.gz")
	out, err := os.OpenFile(archivePath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to stage upload"})
		return "", "", 0, false
	}
	n, copyErr := io.Copy(out, io.LimitReader(r.Body, maxInspectUploadBytes+1))
	closeErr := out.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.RemoveAll(tmpDir)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to read archive upload"})
		return "", "", 0, false
	}
	if n > maxInspectUploadBytes {
		_ = os.RemoveAll(tmpDir)
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "archive exceeds 256 MiB upload limit"})
		return "", "", 0, false
	}
	return tmpDir, archivePath, n, true
}

func (u *UI) handleConfigInspect(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok || p.Method != "ui_session" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "inspecting a backup archive requires an active Web UI session"})
		return
	}
	if !sameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden: cross-origin request"})
		return
	}

	tmpDir, archivePath, _, ok := stageArchiveUpload(w, r)
	if !ok {
		return
	}
	defer os.RemoveAll(tmpDir)

	rep, err := bundle.Inspect(archivePath)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (u *UI) handleConfigImport(w http.ResponseWriter, r *http.Request) {
	rawMode := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mode")))
	if rawMode == string(bundle.ModeFull) || r.ContentLength == 0 || r.Body == nil {
		writeJSON(w, http.StatusConflict, map[string]string{
			"error": bundle.ErrServerRunning.Error() + " (use `ngodingmcp import --mode portable|full <file>` for full DB restore)",
		})
		return
	}
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok || p.Method != "ui_session" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "restoring a backup archive requires an active Web UI session"})
		return
	}
	if !sameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden: cross-origin request"})
		return
	}
	if rawMode != "" && rawMode != string(bundle.ModePortable) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid restore mode (want portable or full)"})
		return
	}

	q := r.URL.Query()
	includeEnv := q.Get("include_env") != "0" && q.Get("include_env") != "false"
	keepAuth := q.Get("keep_local_auth") == "1" || q.Get("keep_local_auth") == "true"
	keepNet := q.Get("keep_local_network") == "1" || q.Get("keep_local_network") == "true"
	newIdentity := q.Get("new_identity") == "1" || q.Get("new_identity") == "true"

	tmpDir, archivePath, n, ok := stageArchiveUpload(w, r)
	if !ok {
		return
	}
	defer os.RemoveAll(tmpDir)
	if n == 0 {
		writeJSON(w, http.StatusConflict, map[string]string{
			"error": bundle.ErrServerRunning.Error() + " (use `ngodingmcp import --mode portable|full <file>` to restore)",
		})
		return
	}

	rep, err := bundle.Import(bundle.ImportOptions{
		ArchivePath:      archivePath,
		Mode:             bundle.ModePortable,
		IncludeEnv:       &includeEnv,
		KeepLocalAuth:    keepAuth,
		KeepLocalNetwork: keepNet,
		NewIdentity:      newIdentity,
	})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, rep)
}
