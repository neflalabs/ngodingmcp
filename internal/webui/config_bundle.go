package webui

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/bundle"
)

func (u *UI) addConfigBundleRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /config/export", u.handleConfigExport)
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

	filename := fmt.Sprintf("ngodingmcp-portable-%s.tar.gz", time.Now().UTC().Format("20060102"))
	outPath := filepath.Join(tmpDir, filename)
	if _, err := bundle.Export(bundle.ExportOptions{OutPath: outPath}); err != nil {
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

func (u *UI) handleConfigImport(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusConflict, map[string]string{
		"error": bundle.ErrServerRunning.Error() + " (use `ngodingmcp import --dry-run <file>` to preview)",
	})
}
