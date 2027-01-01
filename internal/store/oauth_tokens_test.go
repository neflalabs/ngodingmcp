package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestOAuthTokensAtomicReplaceImportAndCleanup(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "ngodingmcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	now := time.Now().UTC().Truncate(time.Millisecond)
	live := []OAuthRefreshTokenRecord{
		{TokenHash: "live-1", ClientID: "c1", Scope: "workspace:read", FamilyID: "fam1", SessionID: "s1", ExpiresAt: now.Add(time.Hour)},
		{TokenHash: "live-exp", ClientID: "c1", Scope: "workspace:read", FamilyID: "fam1", ExpiresAt: now.Add(-time.Minute)},
	}
	consumed := []OAuthConsumedTokenRecord{
		{TokenHash: "cons-1", FamilyID: "fam1", ExpiresAt: now.Add(time.Hour)},
		{TokenHash: "cons-exp", FamilyID: "fam1", ExpiresAt: now.Add(-time.Minute)},
	}

	if err := s.ImportOAuthTokensAtomic(ctx, "legacy_oauth_tokens", live, consumed, now); err != nil {
		t.Fatal(err)
	}
	gotLive, gotCons, err := s.LoadOAuthTokens(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotLive) != 1 || gotLive[0].TokenHash != "live-1" {
		t.Fatalf("unexpected live tokens: %+v", gotLive)
	}
	if len(gotCons) != 1 || gotCons[0].TokenHash != "cons-1" {
		t.Fatalf("unexpected consumed tokens: %+v", gotCons)
	}

	// Replace atomically swaps both tables together.
	if err := s.ReplaceOAuthTokensAtomic(ctx,
		[]OAuthRefreshTokenRecord{{TokenHash: "live-2", ClientID: "c2", Scope: "workspace:write", FamilyID: "fam2", ExpiresAt: now.Add(2 * time.Hour)}},
		[]OAuthConsumedTokenRecord{{TokenHash: "live-1", FamilyID: "fam1", ExpiresAt: now.Add(2 * time.Hour)}},
		now,
	); err != nil {
		t.Fatal(err)
	}
	gotLive, gotCons, err = s.LoadOAuthTokens(ctx, now)
	if err != nil || len(gotLive) != 1 || gotLive[0].TokenHash != "live-2" || len(gotCons) != 1 || gotCons[0].TokenHash != "live-1" {
		t.Fatalf("unexpected state after replace: live=%+v consumed=%+v err=%v", gotLive, gotCons, err)
	}

	// Expired cleanup deletes rows that expire past their timestamp.
	n, err := s.DeleteExpiredOAuthTokens(ctx, now.Add(3*time.Hour))
	if err != nil || n != 2 {
		t.Fatalf("DeleteExpiredOAuthTokens = (%d, %v), want (2, nil)", n, err)
	}

	// Marker prevents re-import even after tables are empty.
	if err := s.ImportOAuthTokensAtomic(ctx, "legacy_oauth_tokens", live, consumed, now); err != nil {
		t.Fatal(err)
	}
	gotLive, gotCons, err = s.LoadOAuthTokens(ctx, now)
	if err != nil || len(gotLive) != 0 || len(gotCons) != 0 {
		t.Fatalf("expected empty after marker-guarded re-import, got live=%+v cons=%+v err=%v", gotLive, gotCons, err)
	}
}
