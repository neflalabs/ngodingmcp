package webui

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"html"
	"io"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"ngodingmcp/internal/buildinfo"
)

//go:embed web/*
var webFS embed.FS

type cachedAsset struct {
	body        []byte
	gzipBody    []byte
	etag        string
	contentType string
}

type staticAssetMeta struct {
	sub     fs.FS
	version string
	etags   map[string]string
	assets  map[string]cachedAsset
}

var (
	staticMetaOnce sync.Once
	staticMeta     staticAssetMeta
)

func gzipBytes(src []byte) []byte {
	if len(src) < 256 {
		return nil
	}
	var buf bytes.Buffer
	gw, err := gzip.NewWriterLevel(&buf, gzip.DefaultCompression)
	if err != nil {
		return nil
	}
	if _, err := gw.Write(src); err != nil {
		return nil
	}
	if err := gw.Close(); err != nil {
		return nil
	}
	if buf.Len() >= len(src) {
		return nil
	}
	return buf.Bytes()
}

func getStaticMeta() staticAssetMeta {
	staticMetaOnce.Do(func() {
		sub, err := fs.Sub(webFS, "web")
		if err != nil {
			panic(err)
		}
		var names []string
		_ = fs.WalkDir(sub, ".", func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				names = append(names, p)
			}
			return nil
		})
		sort.Strings(names)

		etags := make(map[string]string, len(names))
		rawAssets := make(map[string][]byte)
		var cssBundle bytes.Buffer
		var hljsCore []byte
		var hljsLangs [][]byte
		overall := sha256.New()
		for _, name := range names {
			data, err := fs.ReadFile(sub, name)
			if err != nil {
				continue
			}
			sum := sha256.Sum256(data)
			etags[name] = `"` + hex.EncodeToString(sum[:8]) + `"`
			switch {
			case strings.HasPrefix(name, "css/") && strings.HasSuffix(name, ".css"):
				if cssBundle.Len() > 0 {
					cssBundle.WriteByte('\n')
				}
				cssBundle.Write(data)
			case name == "vendor/hljs/highlight.min.js":
				hljsCore = data
				rawAssets[name] = data
			case strings.HasPrefix(name, "vendor/hljs/languages/") && strings.HasSuffix(name, ".js"):
				hljsLangs = append(hljsLangs, data)
				rawAssets[name] = data
			case strings.HasSuffix(name, ".js") || strings.HasSuffix(name, ".css"):
				rawAssets[name] = data
			}
			_, _ = overall.Write([]byte(name))
			_, _ = overall.Write([]byte{0})
			_, _ = overall.Write(sum[:])
		}
		if cssBundle.Len() > 0 {
			bundled := cssBundle.Bytes()
			sum := sha256.Sum256(bundled)
			etags["style.css"] = `"` + hex.EncodeToString(sum[:8]) + `"`
			rawAssets["style.css"] = bundled
		}
		if len(hljsCore) > 0 {
			var hljsBundle bytes.Buffer
			hljsBundle.Write(hljsCore)
			for _, lang := range hljsLangs {
				hljsBundle.WriteString(";\n")
				hljsBundle.Write(lang)
			}
			bundled := hljsBundle.Bytes()
			sum := sha256.Sum256(bundled)
			etags["hljs.bundle.js"] = `"` + hex.EncodeToString(sum[:8]) + `"`
			rawAssets["hljs.bundle.js"] = bundled
		}
		version := hex.EncodeToString(overall.Sum(nil)[:4])
		assets := make(map[string]cachedAsset, len(rawAssets))
		for name, data := range rawAssets {
			body := data
			ct := "text/css; charset=utf-8"
			if strings.HasSuffix(name, ".js") {
				if name != "hljs.bundle.js" && !strings.HasPrefix(name, "vendor/") {
					body = versionImports(data, version)
				}
				ct = "text/javascript; charset=utf-8"
			}
			sum := sha256.Sum256(body)
			assets[name] = cachedAsset{
				body:        body,
				gzipBody:    gzipBytes(body),
				etag:        `"` + hex.EncodeToString(sum[:8]) + `"`,
				contentType: ct,
			}
		}
		if swRaw, ok := rawAssets["sw.js"]; ok {
			swBody := bytes.Replace(swRaw, []byte("ngodingmcp-static-__VERSION__"), []byte("ngodingmcp-static-"+version), 1)
			precache := []string{"/"}
			names := make([]string, 0, len(assets))
			for name := range assets {
				if name == "sw.js" || strings.Contains(name, "/") {
					continue
				}
				if name == "style.css" || strings.HasSuffix(name, ".js") {
					names = append(names, name)
				}
			}
			sort.Strings(names)
			for _, name := range names {
				precache = append(precache, "/static/"+name+"?v="+version)
			}
			precache = append(precache,
				"/manifest.webmanifest",
				"/icon-192.png",
				"/icon-512.png",
				"/apple-touch-icon.png",
				"/static/favicon.svg",
			)
			if encoded, err := json.Marshal(precache); err == nil {
				swBody = bytes.Replace(swBody, []byte("/*__PRECACHE_URLS__*/[]"), encoded, 1)
			}
			sum := sha256.Sum256(swBody)
			assets["sw.js"] = cachedAsset{
				body:        swBody,
				etag:        `"` + hex.EncodeToString(sum[:8]) + `"`,
				contentType: "text/javascript; charset=utf-8",
			}
		}
		staticMeta = staticAssetMeta{
			sub:     sub,
			version: version,
			etags:   etags,
			assets:  assets,
		}
	})
	return staticMeta
}

// jsImportRE menangkap specifier relatif pada `from "./x.js"` / `import "./x.js"`.
var jsImportRE = regexp.MustCompile(`((?:from|import)\s+["'])\./([^"']+\.js)(["'])`)

// versionImports menambahkan ?v= ke semua import modul lokal. Tanpa ini browser
// bisa memakai modul lama dari cache meski index.html sudah baru.
func versionImports(src []byte, v string) []byte {
	return jsImportRE.ReplaceAll(src, []byte("${1}./${2}?v="+v+"${3}"))
}

// Static serves embedded CSS/JS under /static/ with content-hash ETags and
// revalidation so rebuilt binaries never mix stale styles with fresh HTML.
func acceptsGzip(header string) bool {
	for _, part := range strings.Split(header, ",") {
		enc, params, _ := strings.Cut(strings.ToLower(strings.TrimSpace(part)), ";")
		if strings.TrimSpace(enc) != "gzip" {
			continue
		}
		if params != "" {
			for _, p := range strings.Split(params, ";") {
				k, v, ok := strings.Cut(strings.TrimSpace(p), "=")
				if ok && strings.TrimSpace(k) == "q" {
					v = strings.TrimSpace(v)
					if v == "0" || v == "0.0" || v == "0.00" || v == "0.000" {
						return false
					}
				}
			}
		}
		return true
	}
	return false
}

func (u *UI) Static() http.Handler {
	meta := getStaticMeta()
	fileServer := http.FileServer(http.FS(meta.sub))
	return http.StripPrefix("/static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if asset, ok := meta.assets[name]; ok {
			w.Header().Set("Content-Type", asset.contentType)
			w.Header().Set("Cache-Control", "no-cache")
			if len(asset.gzipBody) > 0 {
				w.Header().Add("Vary", "Accept-Encoding")
				if acceptsGzip(r.Header.Get("Accept-Encoding")) && r.Header.Get("Range") == "" {
					w.Header().Set("ETag", "W/"+strings.TrimSuffix(asset.etag, `"`)+`-gz"`)
					w.Header().Set("Content-Encoding", "gzip")
					http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(asset.gzipBody))
					return
				}
			}
			w.Header().Set("ETag", asset.etag)
			http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(asset.body))
			return
		}
		if name == "" || strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		if info, err := fs.Stat(meta.sub, name); err == nil && info.IsDir() {
			http.NotFound(w, r)
			return
		}
		if tag, ok := meta.etags[name]; ok {
			w.Header().Set("ETag", tag)
		}
		w.Header().Set("Cache-Control", "no-cache")
		fileServer.ServeHTTP(w, r)
	}))
}

var pwaAssets = map[string]struct {
	file        string
	contentType string
	swAllowed   bool
}{
	"/manifest.webmanifest": {file: "manifest.webmanifest", contentType: "application/manifest+json; charset=utf-8"},
	"/sw.js":                {file: "sw.js", contentType: "text/javascript; charset=utf-8", swAllowed: true},
	"/icon-192.png":         {file: "icon-192.png", contentType: "image/png"},
	"/icon-512.png":         {file: "icon-512.png", contentType: "image/png"},
	"/apple-touch-icon.png": {file: "apple-touch-icon.png", contentType: "image/png"},
}

// PWAAsset serves root-level PWA files (manifest, service worker, and PNG icons)
// directly from the embedded web filesystem without requiring login.
func (u *UI) PWAAsset(w http.ResponseWriter, r *http.Request) {
	spec, ok := pwaAssets[r.URL.Path]
	if !ok {
		http.NotFound(w, r)
		return
	}
	meta := getStaticMeta()
	var data []byte
	var etag string
	if spec.file == "sw.js" {
		if a, ok := meta.assets["sw.js"]; ok {
			data = a.body
			etag = a.etag
		}
	}
	if data == nil {
		var err error
		data, err = fs.ReadFile(meta.sub, spec.file)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		etag = meta.etags[spec.file]
	}
	if etag != "" {
		w.Header().Set("ETag", etag)
	}
	w.Header().Set("Content-Type", spec.contentType)
	w.Header().Set("Cache-Control", "no-cache")
	if spec.swAllowed {
		w.Header().Set("Service-Worker-Allowed", "/")
	}
	http.ServeContent(w, r, spec.file, time.Time{}, bytes.NewReader(data))
}

// RegisterPWARoutes mounts the root-level PWA endpoints on mux.
func (u *UI) RegisterPWARoutes(mux *http.ServeMux) {
	for route := range pwaAssets {
		mux.HandleFunc("GET "+route, u.PWAAsset)
	}
}

func (u *UI) serveFile(w http.ResponseWriter, name string) {
	data, err := webFS.ReadFile("web/" + name)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	v := getStaticMeta().version
	page := string(data)
	for _, asset := range []string{"/static/style.css", "/static/onboarding.css", "/static/favicon.svg", "/static/ngodingmcp-mascot.svg", "/static/icons.js", "/static/theme.js", "/static/hljs.bundle.js", "/static/app.js", "/static/login.js", "/static/onboarding.js"} {
		page = strings.ReplaceAll(page, `"`+asset+`"`, `"`+asset+`?v=`+v+`"`)
	}
	if name == "login.html" {
		info := buildinfo.Get()
		built := ""
		if t := info.BuildTime; !t.IsZero() {
			built = t.Format(time.RFC3339)
		}
		// Halaman login tidak bisa memanggil /api/info (butuh auth), jadi versi
		// disisipkan langsung dari binary yang sama dengan halaman utama.
		page = strings.ReplaceAll(page, "{{VERSION}}", html.EscapeString(info.Version()))
		page = strings.ReplaceAll(page, "{{BUILT}}", html.EscapeString(built))
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, page)
}
