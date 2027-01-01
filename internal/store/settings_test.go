package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestSettingsOptimisticLockingWorkspacesAndClientTokens(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "ngodingmcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	// Insert initial setting with expectedVersion=0.
	v, err := s.UpsertSettingOptimistic(ctx, "config", `{"addr":":8080"}`, 0)
	if err != nil || v != 1 {
		t.Fatalf("UpsertSettingOptimistic v0 = (%d, %v), want (1, nil)", v, err)
	}
	// Duplicate insert with expectedVersion=0 must fail with ErrVersionConflict.
	if _, err := s.UpsertSettingOptimistic(ctx, "config", `{"addr":":9999"}`, 0); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("expected ErrVersionConflict on duplicate insert, got %v", err)
	}
	// Valid update increments version to 2.
	v, err = s.UpsertSettingOptimistic(ctx, "config", `{"addr":":8081"}`, 1)
	if err != nil || v != 2 {
		t.Fatalf("UpsertSettingOptimistic v1 = (%d, %v), want (2, nil)", v, err)
	}
	// Stale update with expectedVersion=1 must fail with ErrVersionConflict.
	if _, err := s.UpsertSettingOptimistic(ctx, "config", `{"addr":":7070"}`, 1); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("expected ErrVersionConflict on stale update, got %v", err)
	}
	got, ok, err := s.GetSetting(ctx, "config")
	if err != nil || !ok || got.Version != 2 || got.ValueJSON != `{"addr":":8081"}` {
		t.Fatalf("GetSetting = (%+v, %v, %v)", got, ok, err)
	}

	// Workspaces CRUD.
	if err := s.UpsertWorkspace(ctx, WorkspaceRecord{Name: "ws1", Path: "/tmp/ws1", RootKey: "k1"}); err != nil {
		t.Fatal(err)
	}
	wsList, err := s.ListWorkspaces(ctx)
	if err != nil || len(wsList) != 1 || wsList[0].Name != "ws1" {
		t.Fatalf("ListWorkspaces = (%+v, %v)", wsList, err)
	}
	if err := s.DeleteWorkspace(ctx, "ws1"); err != nil {
		t.Fatal(err)
	}
	wsList, err = s.ListWorkspaces(ctx)
	if err != nil || len(wsList) != 0 {
		t.Fatalf("expected empty workspaces after delete, got (%+v, %v)", wsList, err)
	}

	// Client tokens atomic replace.
	if err := s.ReplaceClientTokensAtomic(ctx, []ClientTokenRecord{
		{Label: "tokA", TokenValue: "valA"},
		{Label: "tokB", TokenValue: "valB"},
	}); err != nil {
		t.Fatal(err)
	}
	toks, err := s.ListClientTokens(ctx)
	if err != nil || len(toks) != 2 {
		t.Fatalf("ListClientTokens = (%+v, %v)", toks, err)
	}
	if err := s.ReplaceClientTokensAtomic(ctx, []ClientTokenRecord{{Label: "tokC", TokenValue: "valC"}}); err != nil {
		t.Fatal(err)
	}
	toks, err = s.ListClientTokens(ctx)
	if err != nil || len(toks) != 1 || toks[0].Label != "tokC" {
		t.Fatalf("expected only tokC after replace, got (%+v, %v)", toks, err)
	}
}
