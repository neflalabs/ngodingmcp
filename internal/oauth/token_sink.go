package oauth

import "time"

// PersistedRefreshToken is the exported view of a hashed live refresh token.
type PersistedRefreshToken = persistedRefreshToken

// PersistedConsumedToken is the exported view of a hashed rotated refresh token.
type PersistedConsumedToken = persistedConsumedToken

// TokenSink persists both active refresh tokens and replay-consumed tokens
// atomically in a database backend (e.g. SQLite). Signing keys and DCR clients
// remain in oauth.json.
type TokenSink interface {
	Load(now time.Time) ([]PersistedRefreshToken, []PersistedConsumedToken, error)
	Save(live []PersistedRefreshToken, consumed []PersistedConsumedToken, now time.Time) error
}

// DefaultStatePath returns the default oauth.json location.
func DefaultStatePath() (string, error) {
	return defaultStatePath()
}

// LoadLegacyTokens reads live and consumed refresh token hashes from oauth.json
// for one-shot migration into SQLite without modifying the file.
func LoadLegacyTokens(path string) ([]PersistedRefreshToken, []PersistedConsumedToken, error) {
	st, err := loadState(path)
	if err != nil || st == nil {
		return nil, nil, err
	}
	return st.RefreshTokens, st.ConsumedRefreshTokens, nil
}
