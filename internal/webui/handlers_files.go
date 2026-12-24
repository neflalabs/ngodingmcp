package webui

import (
	"mime"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/buildinfo"
	"ngodingmcp/internal/workspace"
)

func (u *UI) handleStats(w http.ResponseWriter, r *http.Request) {
	st, err := u.requestWS(r).Stats()
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

type searchReplaceReq struct {
	Path        string `json:"path"`
	Pattern     string `json:"pattern"`
	Replacement string `json:"replacement"`
	Glob        string `json:"glob"`
	DryRun      bool   `json:"dryRun"`
	MaxFiles    int    `json:"maxFiles"`
}

func (u *UI) handleSearchReplace(w http.ResponseWriter, r *http.Request) {
	var req searchReplaceReq
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	res, err := u.requestWS(r).SearchReplace(req.Path, req.Pattern, req.Replacement, req.Glob, req.DryRun, req.MaxFiles)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

type infoResponse struct {
	Root       string `json:"root"`
	Version    string `json:"version"`
	Built      string `json:"built,omitempty"` // RFC 3339 build time of the binary
	MaxRead    int64  `json:"maxReadBytes"`
	Processes  bool   `json:"processesEnabled"`
	UploadMax  int64  `json:"uploadMaxBytes"`
	Workspaces bool   `json:"workspacesEnabled"`
}

func (u *UI) handleInfo(w http.ResponseWriter, r *http.Request) {
	var built string
	if t := buildinfo.Get().BuildTime; !t.IsZero() {
		built = t.Format(time.RFC3339)
	}
	ws := u.requestWS(r)
	rootDisplay := ws.Root()
	if p, ok := auth.PrincipalFrom(r.Context()); ok && !p.Has(auth.ScopeAdmin) {
		rootDisplay = filepath.Base(rootDisplay)
	}
	writeJSON(w, http.StatusOK, infoResponse{
		Root:       rootDisplay,
		Version:    u.version,
		Built:      built,
		MaxRead:    ws.MaxRead(),
		Processes:  u.requestProcs(r) != nil,
		UploadMax:  u.uploadLimit(),
		Workspaces: u.workspaces != nil,
	})
}

// --- background processes --------------------------------------------------

func (u *UI) handleTree(w http.ResponseWriter, r *http.Request) {
	dir := r.URL.Query().Get("path")
	recursive := r.URL.Query().Get("recursive") == "1"
	entries, truncated, err := u.requestWS(r).ListFiles(dir, recursive)
	if err != nil {
		writeErr(w, err)
		return
	}
	if entries == nil {
		entries = []workspace.Entry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": dir, "entries": entries, "truncated": truncated})
}

func (u *UI) handleGetFile(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	res, err := u.requestWS(r).ReadFile(p, 0, 0)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (u *UI) handleGetRawFile(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	full, rel, err := u.requestWS(r).ResolveFile(p)
	if err != nil {
		writeErr(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	switch strings.ToLower(filepath.Ext(rel)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".avif", ".ico":
		// Safe raster images may render inline for the Web UI preview.
	case ".svg":
		// Sandboxed SVGs are safe to render inline inside <img> (no scripts/fetches allowed).
		w.Header().Set("Content-Type", "image/svg+xml")
	default:
		disp := mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(rel)})
		if disp == "" {
			disp = `attachment; filename="download"`
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", disp)
	}
	http.ServeFile(w, r, full)
}

type putFileRequest struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

func (u *UI) handlePutFile(w http.ResponseWriter, r *http.Request) {
	var req putFileRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	p, n, err := u.requestWS(r).WriteFileFrom("webui", req.Path, req.Content)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": p, "bytes": n})
}

func (u *UI) handleDelete(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	recursive := r.URL.Query().Get("recursive") == "1"
	if err := u.requestWS(r).DeleteFrom("webui", p, recursive); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"deleted": p})
}

type pathRequest struct {
	Path string `json:"path"`
}

func (u *UI) handleMkdir(w http.ResponseWriter, r *http.Request) {
	var req pathRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	p, err := u.requestWS(r).MkdirFrom("webui", req.Path)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": p})
}

type renameRequest struct {
	From string `json:"from"`
	To   string `json:"to"`
}

func (u *UI) handleRename(w http.ResponseWriter, r *http.Request) {
	var req renameRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	p, err := u.requestWS(r).RenameFrom("webui", req.From, req.To)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": p})
}

func (u *UI) handleCopy(w http.ResponseWriter, r *http.Request) {
	var req renameRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	p, err := u.requestWS(r).CopyFrom("webui", req.From, req.To)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": p})
}

func (u *UI) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	matches, err := u.requestWS(r).SearchText(q.Get("path"), q.Get("q"), q.Get("glob"), 200)
	if err != nil {
		writeErr(w, err)
		return
	}
	if matches == nil {
		matches = []workspace.Match{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"matches": matches})
}
