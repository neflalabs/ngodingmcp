package auth

import (
	"path/filepath"
	"testing"
	"time"
)

func TestKeyStoreHotReloadsExternalChanges(t *testing.T) {
	p := filepath.Join(t.TempDir(), "keys.json")
	ks1, err := NewKeyStore(p)
	if err != nil {
		t.Fatal(err)
	}
	ks2, err := NewKeyStore(p)
	if err != nil {
		t.Fatal(err)
	}

	// Ensure mtime differs on coarse filesystems.
	time.Sleep(15 * time.Millisecond)
	secret, rec, err := ks2.Create("external", []Scope{ScopeRead}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := ks1.Authenticate(secret); !ok {
		t.Fatal("ks1 should hot-reload externally created key")
	}

	time.Sleep(15 * time.Millisecond)
	if err := ks2.Revoke(rec.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := ks1.Authenticate(secret); ok {
		t.Fatal("ks1 should hot-reload externally revoked key")
	}
}
