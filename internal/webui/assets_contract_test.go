package webui

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/workspace"
)

func newTestUI(t *testing.T) *UI {
	t.Helper()
	ws, err := workspace.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	return New(ws, auth.New("tok", "session"), "test")
}

func TestBundledAssetsGzipAndETag(t *testing.T) {
	ui := newTestUI(t)
	h := ui.Static()

	cases := []struct {
		path        string
		contentType string
	}{
		{"/static/style.css", "text/css"},
		{"/static/hljs.bundle.js", "text/javascript"},
	}

	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			// Gzipped request
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.Header.Set("Accept-Encoding", "gzip")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s = %d, want 200", tc.path, rec.Code)
			}
			etag := rec.Header().Get("ETag")
			if etag == "" {
				t.Fatalf("GET %s missing ETag", tc.path)
			}
			if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, tc.contentType) {
				t.Fatalf("Content-Type = %q, want substring %q", ct, tc.contentType)
			}
			if ce := rec.Header().Get("Content-Encoding"); ce != "gzip" {
				t.Fatalf("Content-Encoding = %q, want gzip", ce)
			}
			gr, err := gzip.NewReader(rec.Body)
			if err != nil {
				t.Fatalf("gzip.NewReader(%s): %v", tc.path, err)
			}
			plain, err := io.ReadAll(gr)
			_ = gr.Close()
			if err != nil || len(plain) == 0 {
				t.Fatalf("decompressed %s len=%d err=%v", tc.path, len(plain), err)
			}

			if tc.path == "/static/hljs.bundle.js" {
				src := string(plain)
				if !strings.Contains(src, "hljs") {
					t.Fatalf("hljs.bundle.js missing hljs core")
				}
				if strings.Contains(src, "?v=") {
					t.Fatalf("hljs.bundle.js must not have versionImports rewritten")
				}
				for _, lang := range []string{"go", "javascript", "typescript", "json", "xml", "css", "yaml", "bash", "markdown"} {
					if !strings.Contains(src, lang) {
						t.Fatalf("hljs.bundle.js missing language grammar %q", lang)
					}
				}
			}

			// Revalidation with If-None-Match -> 304 Not Modified
			req304 := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req304.Header.Set("Accept-Encoding", "gzip")
			req304.Header.Set("If-None-Match", etag)
			rec304 := httptest.NewRecorder()
			h.ServeHTTP(rec304, req304)
			if rec304.Code != http.StatusNotModified {
				t.Fatalf("If-None-Match %s = %d, want 304", tc.path, rec304.Code)
			}
		})
	}
}

func TestHTMLStaticReferencesAndCacheBusting(t *testing.T) {
	ui := newTestUI(t)
	h := ui.Static()
	staticRe := regexp.MustCompile(`(?:src|href)="(/static/[^"?#]+)(?:\?v=[^"]*)?"`)

	for _, page := range []string{"index.html", "login.html", "onboarding.html"} {
		rec := httptest.NewRecorder()
		ui.serveFile(rec, page)
		if rec.Code != http.StatusOK {
			t.Fatalf("serveFile(%s) = %d, want 200", page, rec.Code)
		}
		body := rec.Body.String()
		matches := staticRe.FindAllStringSubmatch(body, -1)
		if len(matches) == 0 {
			t.Fatalf("%s has no /static/ references", page)
		}
		for _, m := range matches {
			assetPath := m[1]
			arec := httptest.NewRecorder()
			h.ServeHTTP(arec, httptest.NewRequest(http.MethodGet, assetPath, nil))
			if arec.Code != http.StatusOK {
				t.Fatalf("%s references %s -> status %d, want 200", page, assetPath, arec.Code)
			}
		}
		if page == "index.html" {
			v := getStaticMeta().version
			for _, bust := range []string{"/static/style.css", "/static/hljs.bundle.js", "/static/app.js", "/static/icons.js", "/static/theme.js"} {
				want := `"` + bust + `?v=` + v + `"`
				if !strings.Contains(body, want) {
					t.Fatalf("index.html missing cache-busted ref %s", want)
				}
			}
		}
	}
}

func TestHTMLIconsExistInSprite(t *testing.T) {
	iconsRaw, err := webFS.ReadFile("web/icons.js")
	if err != nil {
		t.Fatal(err)
	}
	defRe := regexp.MustCompile(`(?m)^\s*([a-zA-Z0-9_]+)\s*:\s*'<`)
	defined := make(map[string]bool)
	for _, m := range defRe.FindAllStringSubmatch(string(iconsRaw), -1) {
		defined[m[1]] = true
	}
	if len(defined) == 0 {
		t.Fatal("parsed zero icon definitions from web/icons.js")
	}

	useRe := regexp.MustCompile(`href="#i-([a-zA-Z0-9_]+)"`)
	for _, page := range []string{"index.html", "login.html", "onboarding.html"} {
		raw, err := webFS.ReadFile("web/" + page)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range useRe.FindAllStringSubmatch(string(raw), -1) {
			name := m[1]
			if !defined[name] {
				t.Fatalf("%s uses icon #i-%s not defined in web/icons.js", page, name)
			}
		}
	}
}

func TestAcceptsGzipQualityZero(t *testing.T) {
	cases := []struct {
		header string
		want   bool
	}{
		{"gzip", true},
		{"br, gzip;q=0.8", true},
		{"gzip;q=0", false},
		{"gzip;q=0.0", false},
		{"gzip;q=0.000", false},
		{"gzip; q=0, br", false},
		{"deflate, br", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := acceptsGzip(tc.header); got != tc.want {
			t.Errorf("acceptsGzip(%q) = %v, want %v", tc.header, got, tc.want)
		}
	}

	ui := newTestUI(t)
	req := httptest.NewRequest(http.MethodGet, "/static/style.css", nil)
	req.Header.Set("Accept-Encoding", "gzip;q=0")
	rec := httptest.NewRecorder()
	ui.Static().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /static/style.css with gzip;q=0 = %d, want 200", rec.Code)
	}
	if ce := rec.Header().Get("Content-Encoding"); ce == "gzip" {
		t.Fatalf("Content-Encoding = %q, must not be gzip when gzip;q=0", ce)
	}
}
