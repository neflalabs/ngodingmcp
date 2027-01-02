package app

import (
	"context"
	"log/slog"
	"time"

	"ngodingmcp/internal/oauth"
	"ngodingmcp/internal/store"
)

type storeOAuthTokenSink struct {
	db *store.Store
}

func newStoreOAuthTokenSink(db *store.Store) oauth.TokenSink {
	return &storeOAuthTokenSink{db: db}
}

func (s *storeOAuthTokenSink) Load(now time.Time) ([]oauth.PersistedRefreshToken, []oauth.PersistedConsumedToken, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	liveRecs, consRecs, err := s.db.LoadOAuthTokens(ctx, now)
	if err != nil {
		return nil, nil, err
	}
	live := make([]oauth.PersistedRefreshToken, len(liveRecs))
	for i, r := range liveRecs {
		live[i] = oauth.PersistedRefreshToken{
			Hash:      r.TokenHash,
			ClientID:  r.ClientID,
			Scope:     r.Scope,
			Family:    r.FamilyID,
			Resource:  r.Resource,
			SessionID: r.SessionID,
			ExpiresAt: r.ExpiresAt.Unix(),
		}
	}
	consumed := make([]oauth.PersistedConsumedToken, len(consRecs))
	for i, r := range consRecs {
		consumed[i] = oauth.PersistedConsumedToken{
			Hash:      r.TokenHash,
			Family:    r.FamilyID,
			ExpiresAt: r.ExpiresAt.Unix(),
		}
	}
	return live, consumed, nil
}

func (s *storeOAuthTokenSink) Save(live []oauth.PersistedRefreshToken, consumed []oauth.PersistedConsumedToken, now time.Time) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	liveRecs := make([]store.OAuthRefreshTokenRecord, len(live))
	for i, r := range live {
		liveRecs[i] = store.OAuthRefreshTokenRecord{
			TokenHash: r.Hash,
			ClientID:  r.ClientID,
			Scope:     r.Scope,
			FamilyID:  r.Family,
			Resource:  r.Resource,
			SessionID: r.SessionID,
			ExpiresAt: time.Unix(r.ExpiresAt, 0).UTC(),
		}
	}
	consRecs := make([]store.OAuthConsumedTokenRecord, len(consumed))
	for i, r := range consumed {
		consRecs[i] = store.OAuthConsumedTokenRecord{
			TokenHash: r.Hash,
			FamilyID:  r.Family,
			ExpiresAt: time.Unix(r.ExpiresAt, 0).UTC(),
		}
	}
	return s.db.ReplaceOAuthTokensAtomic(ctx, liveRecs, consRecs, now)
}

const legacyOAuthTokensMarker = "legacy_oauth_tokens"

// importLegacyOAuthTokens performs a one-shot, atomic import of both active
// and consumed refresh tokens from oauth.json into SQLite. Signing keys and
// registered clients remain in oauth.json; the source file is never deleted.
func importLegacyOAuthTokens(db *store.Store, oauthPath string, logger *slog.Logger) {
	if db == nil || oauthPath == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	done, err := db.HasImportMarker(ctx, legacyOAuthTokensMarker)
	if err != nil {
		if logger != nil {
			logger.Warn("legacy oauth tokens marker check failed", "err", err)
		}
		return
	}
	if done {
		return
	}
	live, consumed, err := oauth.LoadLegacyTokens(oauthPath)
	if err != nil {
		if logger != nil {
			logger.Warn("legacy oauth tokens load failed", "err", err)
		}
		return
	}
	now := time.Now().UTC()
	liveRecs := make([]store.OAuthRefreshTokenRecord, len(live))
	for i, r := range live {
		liveRecs[i] = store.OAuthRefreshTokenRecord{
			TokenHash: r.Hash,
			ClientID:  r.ClientID,
			Scope:     r.Scope,
			FamilyID:  r.Family,
			Resource:  r.Resource,
			SessionID: r.SessionID,
			ExpiresAt: time.Unix(r.ExpiresAt, 0).UTC(),
		}
	}
	consRecs := make([]store.OAuthConsumedTokenRecord, len(consumed))
	for i, r := range consumed {
		consRecs[i] = store.OAuthConsumedTokenRecord{
			TokenHash: r.Hash,
			FamilyID:  r.Family,
			ExpiresAt: time.Unix(r.ExpiresAt, 0).UTC(),
		}
	}
	if err := db.ImportOAuthTokensAtomic(ctx, legacyOAuthTokensMarker, liveRecs, consRecs, now); err != nil {
		if logger != nil {
			logger.Warn("legacy oauth tokens import failed", "live", len(liveRecs), "consumed", len(consRecs), "err", err)
		}
		return
	}
	if (len(liveRecs) > 0 || len(consRecs) > 0) && logger != nil {
		logger.Info("imported legacy oauth.json refresh tokens into SQLite", "live", len(liveRecs), "consumed", len(consRecs))
	}
}
