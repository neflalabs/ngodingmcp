package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/store"
)

func TestLegacyUISessionsImportHashedAndSurvivesRestart(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "ngodingmcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	jsonPath := filepath.Join(dir, "ui-sessions.json")
	rawID := "legacy-raw-session-token-123"
	expiredID := "legacy-expired-token"
	payload := map[string]map[string]any{
		rawID:     {"exp": time.Now().Add(24 * time.Hour), "remember": true},
		expiredID: {"exp": time.Now().Add(-time.Hour), "remember": true},
	}
	b, _ := json.Marshal(payload)
	if err := os.WriteFile(jsonPath, b, 0o600); err != nil {
		t.Fatal(err)
	}

	importLegacyUISessions(db, jsonPath, nil)
	// Second run must be a no-op.
	importLegacyUISessions(db, jsonPath, nil)

	// Source file must remain intact.
	if _, err := os.Stat(jsonPath); err != nil {
		t.Fatalf("expected legacy ui-sessions.json preserved: %v", err)
	}

	// Plaintext raw ID must NOT be stored; SHA-256 hash MUST be stored.
	if _, _, ok, err := db.GetUISession(ctx, rawID); err != nil || ok {
		t.Fatalf("plaintext session ID leaked in DB: ok=%v err=%v", ok, err)
	}
	if _, _, ok, err := db.GetUISession(ctx, auth.HashSessionID(rawID)); err != nil || !ok {
		t.Fatalf("expected hashed legacy session in DB: ok=%v err=%v", ok, err)
	}
	if _, _, ok, err := db.GetUISession(ctx, auth.HashSessionID(expiredID)); err != nil || ok {
		t.Fatalf("expired session should not be imported: ok=%v err=%v", ok, err)
	}

	// New SessionStore backed by SQLite must accept the migrated legacy login.
	s1 := auth.NewSessionStore()
	s1.EnableSink(newStoreSessionSink(db))
	if !s1.Valid(rawID) {
		t.Fatal("expected migrated legacy session to remain valid")
	}

	// Creating a new remembered session must survive a fresh SessionStore (restart).
	newID, err := s1.CreateWithRemember(true)
	if err != nil {
		t.Fatal(err)
	}
	s2 := auth.NewSessionStore()
	s2.EnableSink(newStoreSessionSink(db))
	if !s2.Valid(newID) {
		t.Fatal("expected new remembered session to survive restart via SQLite")
	}

	// Revoke removes from SQLite atomically without touching rawID.
	s2.Revoke(newID)
	s3 := auth.NewSessionStore()
	s3.EnableSink(newStoreSessionSink(db))
	if s3.Valid(newID) {
		t.Fatal("expected revoked session invalid")
	}
	if !s3.Valid(rawID) {
		t.Fatal("expected sibling session rawID to remain valid")
	}

	// RevokeAll wipes all sessions.
	s3.RevokeAll()
	if _, _, ok, err := db.GetUISession(ctx, auth.HashSessionID(rawID)); err != nil || ok {
		t.Fatalf("expected rawID wiped after RevokeAll, got ok=%v err=%v", ok, err)
	}
}
