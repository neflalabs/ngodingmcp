package tunnel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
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
