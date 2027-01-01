package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAPIKeysCRUDRevokeAndImportMarker(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "ngodingmcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	now := time.Now().UTC().Truncate(time.Millisecond)
	if err := s.InsertAPIKey(ctx, APIKeyRecord{
		ID:        "id1",
		Name:      "k1",
		Prefix:    "ngm_same",
		KeyHash:   "hash-1",
		Scopes:    []string{"workspace:read"},
		CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.InsertAPIKey(ctx, APIKeyRecord{
		ID:        "id2",
		Name:      "k2",
		Prefix:    "ngm_same",
		KeyHash:   "hash-2",
		Scopes:    []string{"workspace:write"},
		CreatedAt: now.Add(time.Second),
	}); err != nil {
		t.Fatal(err)
	}

	// Ambiguous prefix must fail.
	if err := s.RevokeAPIKey(ctx, "ngm_same"); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("expected ambiguous prefix error, got %v", err)
	}
	// Exact ID succeeds.
	if err := s.RevokeAPIKey(ctx, "id1"); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListAPIKeys(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("ListAPIKeys = (%+v, %v)", list, err)
	}
	if list[0].RevokedAt == nil || list[1].RevokedAt != nil {
		t.Fatalf("unexpected revoke states: %+v", list)
	}

	// ReplaceAPIKeysAtomic swaps rows atomically.
	if err := s.ReplaceAPIKeysAtomic(ctx, []APIKeyRecord{
		{ID: "id3", Name: "bundle", Prefix: "ngm_b", KeyHash: "hash-3", Scopes: []string{"workspace:read"}, CreatedAt: now},
	}); err != nil {
		t.Fatal(err)
	}
	list, err = s.ListAPIKeys(ctx)
	if err != nil || len(list) != 1 || list[0].ID != "id3" {
		t.Fatalf("expected only id3 after replace, got (%+v, %v)", list, err)
	}

	// ImportAPIKeysAtomic respects completion marker even after table emptied.
	if err := s.ImportAPIKeysAtomic(ctx, "legacy_keys_json", []APIKeyRecord{
		{ID: "leg1", Name: "legacy", Prefix: "ngm_l", KeyHash: "hash-l", Scopes: []string{"workspace:read"}, CreatedAt: now},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceAPIKeysAtomic(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.ImportAPIKeysAtomic(ctx, "legacy_keys_json", []APIKeyRecord{
		{ID: "leg1", Name: "legacy", Prefix: "ngm_l", KeyHash: "hash-l", Scopes: []string{"workspace:read"}, CreatedAt: now},
	}); err != nil {
		t.Fatal(err)
	}
	list, err = s.ListAPIKeys(ctx)
	if err != nil || len(list) != 0 {
		t.Fatalf("expected empty after marker-guarded re-import, got (%+v, %v)", list, err)
	}
}
