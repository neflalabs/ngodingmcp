package oauth

import (
	"crypto/ecdsa"
	"time"

	applianceoauth "github.com/neflalabs/mayamcp/appliance/oauth"
)

// Access-token lifetime and ID construction.
const (
	accessTokenTTL     = 10 * time.Minute
	refreshTokenTTL    = 30 * 24 * time.Hour
	authCodeTTL        = 10 * time.Minute
	accessTokenSubject = "ngodingmcp-user"
)

// accessTokenClaims aliases the JWT payload owned by mayamcp/appliance/oauth.
type accessTokenClaims = applianceoauth.TokenClaims

// parseSigningKey loads or creates the ES256 SigningKey from persisted PEM.
// A missing signing key is generated and returned for the caller to save.
func parseSigningKey(pemBytes string) (*applianceoauth.SigningKey, error) {
	if pemBytes == "" {
		return applianceoauth.GenerateSigningKey()
	}
	return applianceoauth.ParseSigningKey(pemBytes)
}

// marshalSigningKey renders a PKCS#8 PEM of the SigningKey.
func marshalSigningKey(key *applianceoauth.SigningKey) (string, error) {
	return key.PEM()
}

// signingKeyID returns the stable key id derived from the public key.
func signingKeyID(key *applianceoauth.SigningKey) string {
	return key.KeyID()
}

// jwkWithUse returns the full public JWK including use, alg, and kid.
func jwkWithUse(key *applianceoauth.SigningKey) map[string]string {
	return key.JWK()
}

// issueAccessToken signs an ES256 access JWT via mayamcp/appliance/oauth.
// sessionID, when non-empty, binds the token to a per-client workspace session.
func issueAccessToken(key *applianceoauth.SigningKey, issuer, scope, resource, sessionID string) (string, error) {
	return key.IssueToken(applianceoauth.TokenClaims{
		Issuer:    issuer,
		Subject:   accessTokenSubject,
		Audience:  resource,
		Scope:     scope,
		SessionID: sessionID,
		Now:       time.Now,
	})
}

// verifyAccessToken validates signature, expiry, issuer, and audience (RFC 8707).
func verifyAccessToken(token string, pub *ecdsa.PublicKey, issuer string) (*accessTokenClaims, error) {
	return applianceoauth.VerifyToken(token, pub, issuer, time.Now)
}
