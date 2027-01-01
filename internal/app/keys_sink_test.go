package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/store"
)

func TestLegacyAPIKeysImportAndImmediateCrossInstanceRevoke(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "ngodingmcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Create a legacy keys.json fixture using an in-memory KeyStore so hashes match.
	legacyPath := filepath.Join(dir, "keys.json")
	legacyKS := auth.NewKeyStoreWithSink(nil)
	legSecret, legRec, err := legacyKS.Create("legacy", []auth.Scope{auth.ScopeRead}, 0)
	if err != nil {
		t.Fatal(err)
	}
	rawFixture, err := json.Marshal(struct {
		Keys []auth.APIKey `json:"keys"`
	}{Keys: []auth.APIKey{legRec}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacyPath, rawFixture, 0o600); err != nil {
		t.Fatal(err)
	}

	importLegacyAPIKeys(db, legacyPath, nil)
	// Second run must be a no-op.
	importLegacyAPIKeys(db, legacyPath, nil)

	// Source file must remain intact.
	if _, err := os.Stat(legacyPath); err != nil {
		t.Fatalf("expected legacy keys.json preserved: %v", err)
	}

	daemonKS := auth.NewKeyStoreWithSink(newStoreKeySink(db))
	cliKS := auth.NewKeyStoreWithSink(newStoreKeySink(db))

	// Legacy key authenticates against SQLite.
	if _, ok := daemonKS.Authenticate(legSecret); !ok {
		t.Fatal("expected imported legacy key to authenticate")
	}

	// List must omit hashes.
	listed := daemonKS.List()
	if len(listed) != 1 || listed[0].Hash != "" {
		t.Fatalf("unexpected List output: %+v", listed)
	}

	// Raw secret must never be persisted in DB.
	rawRows, err := db.ListAPIKeys(ctx)
	if err != nil || len(rawRows) != 1 {
		t.Fatalf("ListAPIKeys = (%+v, %v)", rawRows, err)
	}
	if strings.Contains(rawRows[0].KeyHash, legSecret) {
		t.Fatal("raw ngm_* secret leaked into api_keys.key_hash")
	}

	// Revoke via CLI instance must immediately invalidate on daemon instance.
	if err := cliKS.Revoke(legRec.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := daemonKS.Authenticate(legSecret); ok {
		t.Fatal("revoked key must be rejected immediately without stale cache")
	}

	// Verify marker recorded.
	done, err := db.HasImportMarker(ctx, legacyAPIKeysMarker)
	if err != nil || !done {
		t.Fatalf("HasImportMarker = (%v, %v), want (true, nil)", done, err)
	}

	// Ensure created JSON stays compatible with bundle format.
	_, err = json.Marshal(listed)
	if err != nil {
		t.Fatal(err)
	}
	_ = time.Second
}
