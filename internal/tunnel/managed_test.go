package tunnel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestManagedDownloadVerifyAndDelete(t *testing.T) {
	payload := []byte("#!/bin/sh\necho fake-cloudflared\n")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	dir := t.TempDir()
	m := New(WithManagedDir(dir))
	m.downloadAllowLoopback = true
	m.downloadURLOverride = srv.URL + "/cloudflared"
	m.downloadAssetOverride = &pinnedAsset{
		AssetName: "cloudflared-test",
		SHA256:    sha256Hex(payload),
	}

	st, err := m.DownloadBinary(context.Background())
	if err != nil {
		t.Fatalf("DownloadBinary: %v", err)
	}
	if !st.Available || st.Source != "managed" || st.ManagedVersion != PinnedVersion {
		t.Fatalf("unexpected status after download: %+v", st)
	}
	info, err := os.Stat(filepath.Join(dir, "cloudflared"))
	if err != nil {
		t.Fatalf("stat managed binary: %v", err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("mode = %o, want 0700", info.Mode().Perm())
	}

	// Delete removes managed binary.
	st, err = m.DeleteBinary()
	if err != nil {
		t.Fatalf("DeleteBinary: %v", err)
	}
	if st.Source == "managed" {
		t.Fatalf("expected managed source cleared after delete, got %+v", st)
	}
	// Second delete returns ErrNotManaged.
	if _, err := m.DeleteBinary(); !errors.Is(err, ErrNotManaged) {
		t.Fatalf("second DeleteBinary err = %v, want ErrNotManaged", err)
	}
}

func TestManagedDownloadChecksumMismatchCleansUp(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("corrupted"))
	}))
	defer srv.Close()

	dir := t.TempDir()
	m := New(WithManagedDir(dir))
	m.downloadAllowLoopback = true
	m.downloadURLOverride = srv.URL + "/cloudflared"
	m.downloadAssetOverride = &pinnedAsset{
		AssetName: "cloudflared-test",
		SHA256:    sha256Hex([]byte("expected")),
	}

	if _, err := m.DownloadBinary(context.Background()); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("err = %v, want ErrChecksumMismatch", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected temp file cleaned up, found %d entries", len(entries))
	}
}

func TestManagedDownloadRejectsDisallowedHostAndHTTP(t *testing.T) {
	m := New(WithManagedDir(t.TempDir()))
	if err := m.validateDownloadURL("http://github.com/cloudflare/cloudflared"); !errors.Is(err, ErrDownloadNotHTTPS) {
		t.Fatalf("http err = %v, want ErrDownloadNotHTTPS", err)
	}
	if err := m.validateDownloadURL("https://evil.example/cloudflared"); !errors.Is(err, ErrDownloadHostBlocked) {
		t.Fatalf("evil host err = %v, want ErrDownloadHostBlocked", err)
	}
	if err := m.validateDownloadURL("https://github.com/cloudflare/cloudflared/releases/download/2026.12.2/cloudflared-linux-arm64"); err != nil {
		t.Fatalf("github.com rejected: %v", err)
	}
}

func TestManagedDeleteRefusedWhileRunning(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "cloudflared")
	if err := os.WriteFile(bin, []byte("x"), 0o700); err != nil {
		t.Fatal(err)
	}
	m := New(WithManagedDir(dir))
	m.mu.Lock()
	m.state = StateRunning
	m.mu.Unlock()
	if _, err := m.DeleteBinary(); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("err = %v, want ErrAlreadyRunning", err)
	}
}

func TestParseChecksumFromReleaseBody(t *testing.T) {
	sum := "758796d8fdea3c095a6899865e50a7a80b99d12d63a6e0e881ac14dcb1da51c2"
	body1 := "SHA256 Checksums:\ncloudflared-linux-amd64: " + sum + "\n"
	if got, ok := ParseChecksumFromReleaseBody(body1, "cloudflared-linux-amd64"); !ok || got != sum {
		t.Fatalf("colon format: got=%q ok=%v", got, ok)
	}
	body2 := sum + "  cloudflared-linux-amd64\n"
	if got, ok := ParseChecksumFromReleaseBody(body2, "cloudflared-linux-amd64"); !ok || got != sum {
		t.Fatalf("space format: got=%q ok=%v", got, ok)
	}
}

func TestCheckLatestReleaseRateLimitAndFallback(t *testing.T) {
	sum := sha256Hex([]byte("latest-bin"))
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_ = json.NewEncoder(w).Encode(map[string]string{
			"tag_name": "2027.1.0",
			"body":     "cloudflared-test: " + sum + "\n",
		})
	}))
	defer srv.Close()

	m := New(WithManagedDir(t.TempDir()))
	m.downloadAllowLoopback = true
	m.latestAPIURLOverride = srv.URL
	m.checkCooldown = 500 * time.Millisecond
	m.downloadAssetOverride = &pinnedAsset{AssetName: "cloudflared-test", SHA256: sha256Hex([]byte("old"))}

	st, err := m.CheckLatestRelease(context.Background())
	if err != nil {
		t.Fatalf("first CheckLatestRelease: %v", err)
	}
	if st.LatestCheck == nil || st.LatestCheck.Version != "2027.1.0" || st.LatestCheck.Source != "github" {
		t.Fatalf("unexpected LatestCheck: %+v", st.LatestCheck)
	}
	// Second immediate call must hit local cooldown without calling GitHub again.
	var rl *ErrCheckRateLimited
	if _, err := m.CheckLatestRelease(context.Background()); !errors.As(err, &rl) {
		t.Fatalf("expected ErrCheckRateLimited, got %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected 1 HTTP call, got %d", calls)
	}

	// Simulate API 500 -> falls back to pinned version.
	srvErr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srvErr.Close()
	m2 := New(WithManagedDir(t.TempDir()))
	m2.downloadAllowLoopback = true
	m2.latestAPIURLOverride = srvErr.URL
	m2.downloadAssetOverride = &pinnedAsset{AssetName: "cloudflared-test", SHA256: sha256Hex([]byte("old"))}
	st2, err := m2.CheckLatestRelease(context.Background())
	if err != nil {
		t.Fatalf("fallback CheckLatestRelease: %v", err)
	}
	if st2.LatestCheck == nil || st2.LatestCheck.Source != "pinned_fallback" || st2.LatestCheck.Version != PinnedVersion {
		t.Fatalf("expected pinned fallback, got %+v", st2.LatestCheck)
	}
}
