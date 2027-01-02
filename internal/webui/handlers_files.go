package webui

import (
	"fmt"
	"html"
	"mime"
	"net/http"
	"os"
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
	withMeta := r.URL.Query().Get("meta") == "1"
	ws := u.requestWS(r)
	entries, truncated, err := ws.ListFiles(dir, recursive)
	if err != nil {
		writeErr(w, err)
		return
	}
	if entries == nil {
		entries = []workspace.Entry{}
	}
	if withMeta && !recursive {
		const maxDirStatFiles = 10000
		for i := range entries {
			if !entries[i].IsDir {
				continue
			}
			sz, cnt, trunc := ws.DirStats(entries[i].Path, maxDirStatFiles)
			entries[i].Size = sz
			entries[i].FileCount = cnt
			entries[i].StatsTruncated = trunc
		}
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
	case ".html", ".htm":
		if r.URL.Query().Get("preview") == "1" {
			// Serve HTML inline in an opaque-origin sandbox (no allow-same-origin) so
			// interactive previews run their CSS/JS without accessing NgodingMCP cookies or APIs.
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Content-Security-Policy", "sandbox allow-scripts allow-forms allow-downloads; default-src 'self' 'unsafe-inline' data: blob: https: http:")
			if disp := mime.FormatMediaType("inline", map[string]string{"filename": filepath.Base(rel)}); disp != "" {
				w.Header().Set("Content-Disposition", disp)
			}
			serveHTMLPreviewWithBackButton(w, r, full)
			return
		}
		fallthrough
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

const maxHTMLPreviewInjectBytes = 10 << 20 // 10 MiB

func serveHTMLPreviewWithBackButton(w http.ResponseWriter, r *http.Request, full string) {
	info, err := os.Stat(full)
	if err != nil || info.Size() > maxHTMLPreviewInjectBytes {
		http.ServeFile(w, r, full)
		return
	}
	data, err := os.ReadFile(full)
	if err != nil {
		http.ServeFile(w, r, full)
		return
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
		scheme = "https"
	}
	backURL := scheme + "://" + r.Host + "/"
	snippet := htmlPreviewBackButton(backURL)

	body := string(data)
	if idx := strings.LastIndex(strings.ToLower(body), "</body>"); idx >= 0 {
		body = body[:idx] + snippet + body[idx:]
	} else {
		body += snippet
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(body))
}

func htmlPreviewBackButton(backURL string) string {
	esc := html.EscapeString(backURL)
	return fmt.Sprintf(`
<!-- ngodingmcp-preview-back -->
<a id="__ngodingmcp_back" href="%s" target="_self" title="Kembali ke NgodingMCP (bisa digeser)" style="position:fixed;right:14px;bottom:76px;z-index:2147483647;display:inline-flex;align-items:center;gap:6px;padding:8px 12px;background:#1e1c1a;color:#fffdf9;border:1.5px solid #ffd55e;border-radius:9999px;font:600 12px/1 ui-sans-serif,system-ui,-apple-system,sans-serif;text-decoration:none;box-shadow:0 6px 18px rgba(0,0,0,.28);cursor:grab;user-select:none;-webkit-user-select:none;touch-action:none;opacity:.94;">
  <span aria-hidden="true" style="color:#ffd55e;font-weight:800;">&larr;</span>
  <span>NgodingMCP</span>
</a>
<script>(function(){var el=document.getElementById("__ngodingmcp_back");if(!el)return;var dragging=false,moved=false,sx=0,sy=0,ox=0,oy=0;el.addEventListener("pointerdown",function(e){if(e.button&&e.button!==0)return;var r=el.getBoundingClientRect();dragging=true;moved=false;sx=e.clientX;sy=e.clientY;ox=r.left;oy=r.top;el.style.cursor="grabbing";try{el.setPointerCapture(e.pointerId);}catch(_){}});el.addEventListener("pointermove",function(e){if(!dragging)return;var dx=e.clientX-sx,dy=e.clientY-sy;if(Math.abs(dx)>5||Math.abs(dy)>5)moved=true;if(!moved)return;var x=Math.max(8,Math.min(window.innerWidth-el.offsetWidth-8,ox+dx));var y=Math.max(8,Math.min(window.innerHeight-el.offsetHeight-8,oy+dy));el.style.left=x+"px";el.style.top=y+"px";el.style.right="auto";el.style.bottom="auto";});function end(){dragging=false;el.style.cursor="grab";}el.addEventListener("pointerup",end);el.addEventListener("pointercancel",end);el.addEventListener("click",function(e){if(moved){e.preventDefault();e.stopPropagation();moved=false;}});window.addEventListener("resize",function(){if(el.style.left){var x=Math.max(8,Math.min(window.innerWidth-el.offsetWidth-8,parseFloat(el.style.left)||8));var y=Math.max(8,Math.min(window.innerHeight-el.offsetHeight-8,parseFloat(el.style.top)||8));el.style.left=x+"px";el.style.top=y+"px";}});})();</script>
`, esc)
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
