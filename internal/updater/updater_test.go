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
	"sync/atomic"
	"testing"

	"ngodingmcp/internal/buildinfo"
)

func TestCompareReleaseVersion(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v2026.12.2", "v2026.12.10", -1},
		{"v2026.12.10", "v2026.12.2", 1},
		{"v2026.11.9", "v2026.12.0", -1},
		{"v2026.12.5+abc1234", "v2026.12.5", 0},
	}
	for _, tc := range cases {
		va, ok := ParseReleaseTag(tc.a)
		if !ok {
			t.Fatalf("ParseReleaseTag(%q) failed", tc.a)
		}
		vb, ok := ParseReleaseTag(tc.b)
		if !ok {
			t.Fatalf("ParseReleaseTag(%q) failed", tc.b)
		}
		if got := Compare(va, vb); got != tc.want {
			t.Errorf("Compare(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}

	for _, dev := range []buildinfo.Info{
		{Base: "v2026.12.25-dev", Commit: "abc1234"},
		{Base: "v2026.12.25-dev", Commit: "abc1234", Dirty: true},
		{Base: "v2026.12.5", Commit: "abc1234", Dirty: true},
		{Base: "v0.0.0"},
	} {
		if _, isDev := Classify(dev); !isDev {
			t.Errorf("Classify(%+v) reported isDev=false, want true", dev)
		}
	}

	if v, isDev := Classify(buildinfo.Info{Base: "v2026.12.4", Commit: "e2ebcb1"}); isDev || v.String() != "v2026.12.4" {
		t.Errorf("Classify(release) = (%v, %v), want (v2026.12.4, false)", v, isDev)
	}
}

func TestAssetName(t *testing.T) {
	if got, ok := AssetName("darwin", "arm64"); !ok || got != "ngodingmcp-apple-arm64" {
		t.Errorf("AssetName(darwin, arm64) = (%q, %v), want ngodingmcp-apple-arm64", got, ok)
	}
	if got, ok := AssetName("linux", "amd64"); !ok || got != "ngodingmcp-linux-amd64" {
		t.Errorf("AssetName(linux, amd64) = (%q, %v), want ngodingmcp-linux-amd64", got, ok)
	}
}

func TestVerifyDownload(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	payload := []byte("fake-static-binary-content")
	binPath := filepath.Join(dir, "ngodingmcp-linux-amd64")
	if err := os.WriteFile(binPath, payload, 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])
	checksums := []byte(fmt.Sprintf("%s  ngodingmcp-linux-amd64\n", hexSum))
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, checksums))

	if err := VerifySignature(checksums, []byte(sig), pub); err != nil {
		t.Fatalf("VerifySignature valid failed: %v", err)
	}
	if err := VerifyFileSHA256(binPath, hexSum); err != nil {
		t.Fatalf("VerifyFileSHA256 valid failed: %v", err)
	}

	tampered := append([]byte(nil), checksums...)
	tampered[0] ^= 1
	if err := VerifySignature(tampered, []byte(sig), pub); !errors.Is(err, ErrSignature) {
		t.Fatalf("tampered checksums err = %v, want ErrSignature", err)
	}

	badPath := filepath.Join(dir, "bad")
	badPayload := append([]byte(nil), payload...)
	badPayload[0] ^= 1
	_ = os.WriteFile(badPath, badPayload, 0o755)
	if err := VerifyFileSHA256(badPath, hexSum); !errors.Is(err, ErrChecksum) {
		t.Fatalf("tampered binary err = %v, want ErrChecksum", err)
	}
}

func TestAtomicReplaceAndBackup(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "ngodingmcp")
	staged := filepath.Join(dir, ".ngodingmcp-update-1.tmp")
	if err := os.WriteFile(target, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, []byte("new-binary"), 0o600); err != nil {
		t.Fatal(err)
	}

	backup, err := AtomicReplace(target, staged)
	if err != nil {
		t.Fatalf("AtomicReplace: %v", err)
	}
	got, _ := os.ReadFile(target)
	if string(got) != "new-binary" {
		t.Fatalf("target content = %q, want new-binary", got)
	}
	prev, _ := os.ReadFile(backup)
	if string(prev) != "old-binary" {
		t.Fatalf("backup content = %q, want old-binary", prev)
	}
	fi, _ := os.Stat(target)
	if fi.Mode().Perm() != 0o755 {
		t.Fatalf("target perm = %o, want 755", fi.Mode().Perm())
	}
}

func TestCheckApplyAndRestartOnce(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	binData := []byte("new-ngodingmcp-release-binary")
	sum := sha256.Sum256(binData)
	hexSum := hex.EncodeToString(sum[:])
	checksums := []byte(fmt.Sprintf("%s  ngodingmcp-linux-amd64\n", hexSum))
	sigB64 := []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(priv, checksums)))

	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/neflalabs/ngodingmcp/releases/latest":
			if r.Header.Get("If-None-Match") == `"etag-1"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", `"etag-1"`)
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName: "v2026.12.5",
				HTMLURL: srv.URL + "/release/v2026.12.5",
				Body:    "Release notes",
				Assets: []githubAsset{
					{Name: "ngodingmcp-linux-amd64", Size: int64(len(binData)), BrowserDownloadURL: srv.URL + "/dl/bin"},
					{Name: "checksums.txt", Size: int64(len(checksums)), BrowserDownloadURL: srv.URL + "/dl/sum"},
					{Name: "checksums.txt.sig", Size: int64(len(sigB64)), BrowserDownloadURL: srv.URL + "/dl/sig"},
				},
			})
		case "/dl/bin":
			_, _ = w.Write(binData)
		case "/dl/sum":
			_, _ = w.Write(checksums)
		case "/dl/sig":
			_, _ = w.Write(sigB64)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	target := filepath.Join(dir, "ngodingmcp")
	if err := os.WriteFile(target, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	var restarts atomic.Int32
	m := New(Options{
		CurrentInfo: func() buildinfo.Info { return buildinfo.Info{Base: "v2026.12.4", Commit: "e2ebcb1"} },
		GOOS:        "linux",
		GOARCH:      "amd64",
		PublicKey:   pub,
		ResolveExe:  func() (string, error) { return target, nil },
		Preflight: func(_ context.Context, binPath, wantTag string) error {
			if wantTag != "v2026.12.5" {
				return fmt.Errorf("unexpected tag %s", wantTag)
			}
			return nil
		},
		InUnit: func() bool { return true },
		Restart: func() (string, error) {
			restarts.Add(1)
			return "restart scheduled", nil
		},
		Testing: TestingOptions{
			AllowLoopback: true,
			RootCAs:       srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs,
			AllowedHosts:  []string{"127.0.0.1"},
			APIBaseURL:    srv.URL,
		},
	})

	st, err := m.Check(context.Background())
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if !st.UpdateAvailable || !st.CanApply || st.LatestVersion != "v2026.12.5" {
		t.Fatalf("unexpected status: %+v", st)
	}

	// Second check should hit 304 Not Modified without error.
	if _, err := m.Check(context.Background()); err != nil {
		t.Fatalf("Check (304): %v", err)
	}

	res, err := m.Apply(context.Background())
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !res.Restarted || restarts.Load() != 1 {
		t.Fatalf("expected exactly 1 restart, got %d (res=%+v)", restarts.Load(), res)
	}
	got, _ := os.ReadFile(target)
	if string(got) != string(binData) {
		t.Fatalf("target binary mismatch after Apply")
	}
}

func TestDevBuildCanCheckAndApply(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	binData := []byte("signed-release-binary")
	sum := sha256.Sum256(binData)
	hexSum := hex.EncodeToString(sum[:])
	checksums := []byte(fmt.Sprintf("%s  ngodingmcp-linux-amd64\n", hexSum))
	sigB64 := []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(priv, checksums)))

	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/neflalabs/ngodingmcp/releases/latest":
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName: "v2026.12.5",
				HTMLURL: srv.URL + "/release/v2026.12.5",
				Assets: []githubAsset{
					{Name: "ngodingmcp-linux-amd64", Size: int64(len(binData)), BrowserDownloadURL: srv.URL + "/dl/bin"},
					{Name: "checksums.txt", Size: int64(len(checksums)), BrowserDownloadURL: srv.URL + "/dl/sum"},
					{Name: "checksums.txt.sig", Size: int64(len(sigB64)), BrowserDownloadURL: srv.URL + "/dl/sig"},
				},
			})
		case "/dl/bin":
			_, _ = w.Write(binData)
		case "/dl/sum":
			_, _ = w.Write(checksums)
		case "/dl/sig":
			_, _ = w.Write(sigB64)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	target := filepath.Join(dir, "ngodingmcp")
	if err := os.WriteFile(target, []byte("dev-binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	m := New(Options{
		CurrentInfo: func() buildinfo.Info { return buildinfo.Info{Base: "v2026.12.25-dev", Commit: "abc1234", Dirty: true} },
		GOOS:        "linux",
		GOARCH:      "amd64",
		PublicKey:   pub,
		ResolveExe:  func() (string, error) { return target, nil },
		Preflight:   func(_ context.Context, _ string, _ string) error { return nil },
		Testing: TestingOptions{
			AllowLoopback: true,
			RootCAs:       srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs,
			AllowedHosts:  []string{"127.0.0.1"},
			APIBaseURL:    srv.URL,
		},
	})

	st, err := m.Check(context.Background())
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if !st.IsDevBuild || !st.UpdateAvailable || !st.CanApply {
		t.Fatalf("expected dev build to be updatable, got %+v", st)
	}
	if _, err := m.Apply(context.Background()); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	got, _ := os.ReadFile(target)
	if string(got) != string(binData) {
		t.Fatalf("target binary mismatch after Apply")
	}
}

func TestRedirectOutsideAllowlistBlocked(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://evil.example.com/payload", http.StatusFound)
	}))
	defer srv.Close()

	c := newHTTPClient(DefaultCheckTimeout, TestingOptions{
		AllowLoopback: true,
		RootCAs:       srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs,
		AllowedHosts:  []string{"127.0.0.1"},
		APIBaseURL:    srv.URL,
	})
	_, err := c.fetchBytes(context.Background(), srv.URL+"/start", 1024)
	if !errors.Is(err, ErrHostNotAllowed) {
		t.Fatalf("redirect err = %v, want ErrHostNotAllowed", err)
	}
}

func TestStatusCachesInUnitAndResolveExe(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "ngodingmcp")
	if err := os.WriteFile(target, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	var inUnitCalls, resolveCalls int
	m := New(Options{
		CurrentInfo: func() buildinfo.Info { return buildinfo.Info{Base: "v2026.12.1"} },
		GOOS:        "linux",
		GOARCH:      "amd64",
		InUnit: func() bool {
			inUnitCalls++
			return true
		},
		Restart: func() (string, error) { return "ok", nil },
		ResolveExe: func() (string, error) {
			resolveCalls++
			return target, nil
		},
	})
	for i := 0; i < 5; i++ {
		st := m.Status()
		if !st.CanRestart || st.ExecutablePath != target {
			t.Fatalf("call %d: unexpected status %+v", i, st)
		}
	}
	if inUnitCalls != 1 {
		t.Fatalf("inUnit called %d times, want 1", inUnitCalls)
	}
	if resolveCalls != 1 {
		t.Fatalf("resolveExe called %d times, want 1", resolveCalls)
	}
}

func TestTrimNotesMatchesManifestBudget(t *testing.T) {
	body := make([]byte, 8192)
	for i := range body {
		body[i] = 'a'
	}
	got := trimNotes(string(body), 32768)
	if len(got) != 8192 {
		t.Fatalf("len(trimNotes(8KB, 32KB)) = %d, want 8192 (must not truncate at 4096)", len(got))
	}
	m := New(Options{
		CurrentInfo: func() buildinfo.Info { return buildinfo.Info{Base: "v2027.01.0"} },
		GOOS:        "linux",
		GOARCH:      "amd64",
		InUnit:      func() bool { return false },
		ResolveExe:  func() (string, error) { return "", nil },
	})
	m.mu.Lock()
	m.latest = &githubRelease{TagName: "v2027.01.1", Body: string(body)}
	m.mu.Unlock()
	if st := m.Status(); len(st.ReleaseNotes) != 8192 {
		t.Fatalf("Status().ReleaseNotes truncated to %d bytes, want 8192", len(st.ReleaseNotes))
	}
}
