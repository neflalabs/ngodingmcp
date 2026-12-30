package webui

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"ngodingmcp/internal/bundle"
)

func (u *UI) addConfigBundleRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /config/export", u.handleConfigExport)
	mux.HandleFunc("POST /config/import", u.handleConfigImport)
}

func (u *UI) handleConfigExport(w http.ResponseWriter, r *http.Request) {
	tmpDir, err := os.MkdirTemp("", "ngodingmcp-export-*")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	defer os.RemoveAll(tmpDir)

	filename := fmt.Sprintf("ngodingmcp-portable-%s.tar.gz", time.Now().UTC().Format("20060102"))
	outPath := filepath.Join(tmpDir, filename)
	if _, err := bundle.Export(bundle.ExportOptions{OutPath: outPath}); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (u *UI) handleConfigImport(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusConflict, map[string]string{
		"error": bundle.ErrServerRunning.Error() + " (use `ngodingmcp import --dry-run <file>` to preview)",
	})
}
