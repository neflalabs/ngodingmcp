package updater

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ngodingmcp/internal/buildinfo"
)

func testTLSClientOptions(srv *httptest.Server) TestingOptions {
	return TestingOptions{
		AllowLoopback: true,
		RootCAs:       srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs,
		AllowedHosts:  []string{"127.0.0.1"},
		APIBaseURL:    srv.URL,
		WebBaseURL:    srv.URL,
	}
}

func TestManifestPrimaryAndApply(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	bin := []byte("new-binary")
	sum := sha256.Sum256(bin)
	checksums := []byte(fmt.Sprintf("%s  ngodingmcp-linux-amd64\n", hex.EncodeToString(sum[:])))
	cs := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, checksums))

	var manifestBytes, manifestSig []byte
	var restHits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/neflalabs/ngodingmcp/releases/latest/download/latest.json":
			_, _ = w.Write(manifestBytes)
		case "/neflalabs/ngodingmcp/releases/latest/download/latest.json.sig":
			_, _ = w.Write(manifestSig)
		case "/dl/bin":
			_, _ = w.Write(bin)
		case "/dl/sum":
			_, _ = w.Write(checksums)
		case "/dl/sig":
			_, _ = w.Write([]byte(cs))
		default:
			if strings.Contains(r.URL.Path, "/repos/") {
				restHits.Add(1)
			}
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	rel := &githubRelease{
		Schema:  ManifestSchema,
		TagName: "v2026.12.50",
		Name:    "v2026.12.50",
		Body:    "Release notes",
		HTMLURL: srv.URL + "/release/v2026.12.50",
		Assets: []githubAsset{
			{Name: "ngodingmcp-linux-amd64", Size: int64(len(bin)), BrowserDownloadURL: srv.URL + "/dl/bin"},
			{Name: ChecksumsAsset, Size: int64(len(checksums)), BrowserDownloadURL: srv.URL + "/dl/sum"},
			{Name: SignatureAsset, Size: int64(len(cs)), BrowserDownloadURL: srv.URL + "/dl/sig"},
		},
	}
	manifestBytes, _ = json.Marshal(rel)
	manifestSig = []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(priv, manifestBytes)))

	dir := t.TempDir()
	target := filepath.Join(dir, "ngodingmcp")
	if err := os.WriteFile(target, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	var restarted atomic.Bool
	m := New(Options{
		CurrentInfo: func() buildinfo.Info { return buildinfo.Info{Base: "v2026.12.49", Commit: "abc"} },
		GOOS:        "linux",
		GOARCH:      "amd64",
		PublicKey:   pub,
		ResolveExe:  func() (string, error) { return target, nil },
		Preflight:   func(context.Context, string, string) error { return nil },
		InUnit:      func() bool { return true },
		Restart:     func() (string, error) { restarted.Store(true); return "scheduled", nil },
		Testing:     testTLSClientOptions(srv),
	})
	st, err := m.Check(context.Background())
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if !st.UpdateAvailable || st.LatestVersion != "v2026.12.50" {
		t.Fatalf("status = %+v", st)
	}
	if restHits.Load() != 0 {
		t.Fatalf("REST API called %d times despite valid manifest", restHits.Load())
	}
	res, err := m.Apply(context.Background())
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !res.Restarted || !restarted.Load() {
		t.Fatalf("apply result = %+v", res)
	}
}

func TestManifestBadSignatureFailsClosed(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var manifestBytes []byte
	var atomHits, restHits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/neflalabs/ngodingmcp/releases/latest/download/latest.json":
			_, _ = w.Write(manifestBytes)
		case "/neflalabs/ngodingmcp/releases/latest/download/latest.json.sig":
			_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize))))
		case "/neflalabs/ngodingmcp/releases.atom":
			atomHits.Add(1)
			_, _ = w.Write([]byte(`<feed><entry><title>v2026.12.50</title></entry></feed>`))
		default:
			if strings.Contains(r.URL.Path, "/repos/") {
				restHits.Add(1)
			}
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	rel := &githubRelease{
		Schema:  ManifestSchema,
		TagName: "v2026.12.50",
		Assets: []githubAsset{
			{Name: ChecksumsAsset, Size: 10, BrowserDownloadURL: srv.URL + "/dl/sum"},
			{Name: SignatureAsset, Size: 10, BrowserDownloadURL: srv.URL + "/dl/sig"},
		},
	}
	manifestBytes, _ = json.Marshal(rel)
	_ = priv
	m := New(Options{
		CurrentInfo: func() buildinfo.Info { return buildinfo.Info{Base: "v2026.12.49"} },
		GOOS:        "linux",
		GOARCH:      "amd64",
		PublicKey:   pub,
		Testing:     testTLSClientOptions(srv),
	})
	_, err = m.Check(context.Background())
	if !errors.Is(err, ErrSignature) {
		t.Fatalf("Check err = %v, want ErrSignature", err)
	}
	if atomHits.Load() != 0 || restHits.Load() != 0 {
		t.Fatalf("fallback called after invalid manifest signature: atom=%d rest=%d", atomHits.Load(), restHits.Load())
	}
	if st := m.Status(); st.LastError == "" {
		t.Fatal("signature error not reflected in status")
	}
}

func TestManifestMissingFallsBackToAtomAndREST(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var atomHits, restHits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/neflalabs/ngodingmcp/releases/latest/download/latest.json":
			http.NotFound(w, r)
		case "/neflalabs/ngodingmcp/releases.atom":
			atomHits.Add(1)
			_, _ = w.Write([]byte(`<?xml version="1.0"?><feed xmlns="http://www.w3.org/2005/Atom"><entry><title>v2026.12.51</title><updated>2026-12-25T10:00:00Z</updated><link href="https://github.com/neflalabs/ngodingmcp/releases/tag/v2026.12.51"/></entry></feed>`))
		default:
			if strings.Contains(r.URL.Path, "/repos/") {
				restHits.Add(1)
			}
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	m := New(Options{
		CurrentInfo: func() buildinfo.Info { return buildinfo.Info{Base: "v2026.12.50"} },
		GOOS:        "linux",
		GOARCH:      "amd64",
		PublicKey:   pub,
		Testing:     testTLSClientOptions(srv),
	})
	st, err := m.Check(context.Background())
	if err != nil {
		t.Fatalf("Check via atom: %v", err)
	}
	if !st.UpdateAvailable || st.LatestVersion != "v2026.12.51" {
		t.Fatalf("atom status = %+v", st)
	}
	if atomHits.Load() != 1 || restHits.Load() != 0 {
		t.Fatalf("hits atom=%d rest=%d", atomHits.Load(), restHits.Load())
	}

	// Atom failing falls through to REST.
	var srv2 *httptest.Server
	srv2 = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/neflalabs/ngodingmcp/releases/latest/download/latest.json":
			http.NotFound(w, r)
		case "/neflalabs/ngodingmcp/releases.atom":
			http.Error(w, "boom", http.StatusInternalServerError)
		case "/repos/neflalabs/ngodingmcp/releases/latest":
			restHits.Add(1)
			_ = json.NewEncoder(w).Encode(githubRelease{TagName: "v2026.12.52", Assets: []githubAsset{
				{Name: ChecksumsAsset, Size: 10, BrowserDownloadURL: srv2.URL + "/sum"},
				{Name: SignatureAsset, Size: 10, BrowserDownloadURL: srv2.URL + "/sig"},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv2.Close()
	m2 := New(Options{
		CurrentInfo: func() buildinfo.Info { return buildinfo.Info{Base: "v2026.12.50"} },
		GOOS:        "linux",
		GOARCH:      "amd64",
		PublicKey:   pub,
		Testing:     testTLSClientOptions(srv2),
	})
	st, err = m2.Check(context.Background())
	if err != nil {
		t.Fatalf("Check via REST: %v", err)
	}
	if st.LatestVersion != "v2026.12.52" || restHits.Load() == 0 {
		t.Fatalf("REST fallback status=%+v hits=%d", st, restHits.Load())
	}
}

func TestRateLimitPersistsAndBlocksRetry(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	reset := time.Now().Add(time.Hour).Truncate(time.Second)
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/neflalabs/ngodingmcp/releases/latest/download/latest.json",
			"/neflalabs/ngodingmcp/releases.atom":
			http.NotFound(w, r)
		default:
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("X-RateLimit-Reset", fmt.Sprintf("%d", reset.Unix()))
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	defer srv.Close()
	statePath := filepath.Join(t.TempDir(), "updater.json")
	opts := Options{
		CurrentInfo: func() buildinfo.Info { return buildinfo.Info{Base: "v2026.12.50"} },
		GOOS:        "linux",
		GOARCH:      "amd64",
		PublicKey:   pub,
		StatePath:   statePath,
		Testing:     testTLSClientOptions(srv),
	}
	m := New(opts)
	_, err = m.Check(context.Background())
	var rl *rateLimitError
	if !errors.As(err, &rl) {
		t.Fatalf("Check err = %v, want rateLimitError", err)
	}
	firstHits := hits.Load()
	st := m.Status()
	if st.RetryAfter == "" || st.LastError == "" {
		t.Fatalf("status missing retry info: %+v", st)
	}
	if _, err := m.Check(context.Background()); err == nil {
		t.Fatal("immediate retry after rate limit succeeded")
	}
	if hits.Load() != firstHits {
		t.Fatalf("blocked retry still hit network: %d -> %d", firstHits, hits.Load())
	}

	// A new Manager loads the persisted block and still does not hit network.
	m2 := New(opts)
	if _, err := m2.Check(context.Background()); err == nil {
		t.Fatal("new manager retried before persisted reset")
	}
	if hits.Load() != firstHits {
		t.Fatalf("persisted blocked retry hit network: %d -> %d", firstHits, hits.Load())
	}
	if m2.Status().RetryAfter == "" {
		t.Fatal("persisted RetryAfter missing")
	}
}

func TestRetryAfterHeaderParsed(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/neflalabs/ngodingmcp/releases/latest/download/latest.json" {
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	m := New(Options{
		CurrentInfo: func() buildinfo.Info { return buildinfo.Info{Base: "v2026.12.50"} },
		GOOS:        "linux",
		GOARCH:      "amd64",
		PublicKey:   pub,
		Testing:     testTLSClientOptions(srv),
	})
	_, err = m.Check(context.Background())
	var rl *rateLimitError
	if !errors.As(err, &rl) {
		t.Fatalf("Check err = %v, want rateLimitError", err)
	}
	if rl.Reset.Before(time.Now().Add(90 * time.Second)) {
		t.Fatalf("Retry-After reset = %s, want about 2m", rl.Reset)
	}
}

func TestPersistentStateReloadAndConditionalRequest(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var restCalls atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/neflalabs/ngodingmcp/releases/latest/download/latest.json",
			"/neflalabs/ngodingmcp/releases.atom":
			http.NotFound(w, r)
		case "/repos/neflalabs/ngodingmcp/releases/latest":
			restCalls.Add(1)
			if r.Header.Get("If-None-Match") == `"etag-1"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", `"etag-1"`)
			_ = json.NewEncoder(w).Encode(githubRelease{TagName: "v2026.12.53", Assets: []githubAsset{
				{Name: ChecksumsAsset, Size: 10, BrowserDownloadURL: srv.URL + "/sum"},
				{Name: SignatureAsset, Size: 10, BrowserDownloadURL: srv.URL + "/sig"},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	statePath := filepath.Join(t.TempDir(), "updater.json")
	opts := Options{
		CurrentInfo: func() buildinfo.Info { return buildinfo.Info{Base: "v2026.12.50"} },
		GOOS:        "linux",
		GOARCH:      "amd64",
		PublicKey:   pub,
		StatePath:   statePath,
		Testing:     testTLSClientOptions(srv),
	}
	m1 := New(opts)
	if _, err := m1.Check(context.Background()); err != nil {
		t.Fatalf("first Check: %v", err)
	}
	if restCalls.Load() != 1 {
		t.Fatalf("first REST calls = %d", restCalls.Load())
	}

	m2 := New(opts)
	st := m2.Status()
	if !st.UpdateAvailable || st.LatestVersion != "v2026.12.53" || st.CheckedAt == "" {
		t.Fatalf("reloaded status = %+v", st)
	}
	if _, err := m2.Check(context.Background()); err != nil {
		t.Fatalf("second Check 304: %v", err)
	}
	if restCalls.Load() != 2 {
		t.Fatalf("second REST calls = %d, want 2 with If-None-Match", restCalls.Load())
	}
}

func TestCheckSingleFlight(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/neflalabs/ngodingmcp/releases/latest/download/latest.json" {
			close(started)
			<-release
			http.NotFound(w, r)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	m := New(Options{
		CurrentInfo: func() buildinfo.Info { return buildinfo.Info{Base: "v2026.12.50"} },
		GOOS:        "linux",
		GOARCH:      "amd64",
		PublicKey:   pub,
		Testing:     testTLSClientOptions(srv),
	})
	done := make(chan error, 1)
	go func() {
		_, err := m.Check(context.Background())
		done <- err
	}()
	<-started
	if _, err := m.Check(context.Background()); err == nil || !strings.Contains(err.Error(), "already in progress") {
		t.Fatalf("concurrent Check err = %v", err)
	}
	close(release)
	<-done
	if hits.Load() != 3 {
		t.Fatalf("network hits = %d, want one discovery pass over 3 sources", hits.Load())
	}
}

func TestManifestValidation(t *testing.T) {
	c := newHTTPClient(DefaultCheckTimeout, TestingOptions{})
	base := func() *githubRelease {
		return &githubRelease{
			Schema:  ManifestSchema,
			TagName: "v2026.12.50",
			Assets: []githubAsset{
				{Name: ChecksumsAsset, Size: 10, BrowserDownloadURL: "https://github.com/o/r/releases/download/v2026.12.50/checksums.txt"},
				{Name: SignatureAsset, Size: 10, BrowserDownloadURL: "https://github.com/o/r/releases/download/v2026.12.50/checksums.txt.sig"},
			},
		}
	}
	if err := c.validateManifest(base()); err != nil {
		t.Fatalf("valid manifest rejected: %v", err)
	}
	cases := []struct {
		name string
		mut  func(*githubRelease)
	}{
		{"schema", func(r *githubRelease) { r.Schema = 2 }},
		{"tag", func(r *githubRelease) { r.TagName = "latest" }},
		{"draft", func(r *githubRelease) { r.Draft = true }},
		{"empty assets", func(r *githubRelease) { r.Assets = nil }},
		{"duplicate asset", func(r *githubRelease) { r.Assets = append(r.Assets, r.Assets[0]) }},
		{"missing checksums", func(r *githubRelease) { r.Assets = r.Assets[1:] }},
		{"bad host", func(r *githubRelease) { r.Assets[0].BrowserDownloadURL = "https://evil.example.com/sum" }},
		{"http url", func(r *githubRelease) { r.Assets[0].BrowserDownloadURL = "http://github.com/sum" }},
		{"zero size", func(r *githubRelease) { r.Assets[0].Size = 0 }},
		{"oversize", func(r *githubRelease) { r.Assets[0].Size = MaxDownloadBytes + 1 }},
	}
	for _, tc := range cases {
		rel := base()
		tc.mut(rel)
		if err := c.validateManifest(rel); !errors.Is(err, ErrManifestInvalid) {
			t.Errorf("%s: err = %v, want ErrManifestInvalid", tc.name, err)
		}
	}
}
