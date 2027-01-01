package oauth

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"ngodingmcp/internal/auth"
)

type sessionIDKey struct{}

// SessionIDFromContext returns the per-client workspace session bound to a
// verified OAuth access token, or "" when the token used the main credential.
func SessionIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(sessionIDKey{}).(string)
	return id
}

func withSessionID(ctx context.Context, id string) context.Context {
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, sessionIDKey{}, id)
}

// MCP protects the MCP endpoint. Static machine credentials (Bearer /
// X-API-Key) are accepted exactly as before; otherwise a verifiable ES256
// access JWT issued by this server is required. The UI session cookie is not
// accepted. Requests without either receive a 401 with an RFC 9728
// resource_metadata challenge so MCP clients can discover and use OAuth.
func (s *Server) MCP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hasCred := auth.ExtractBearerToken(r) != "" || r.Header.Get("X-API-Key") != ""
		if hasCred && s.auth != nil && s.auth.HeaderThrottled(r) {
			s.tooManyRequests(w)
			return
		}
		outcome, sessionID, principal, reason, verifyErr := s.acceptMCP(r)
		if hasCred && s.auth != nil {
			if outcome == mcpAccepted {
				s.auth.ClearHeaderFailures(r)
			} else if s.auth.RecordHeaderFailure(r) {
				s.logger.Warn("mcp auth throttled", "reason", reason, "path", r.URL.Path, "issuer", s.Issuer(r))
				s.tooManyRequests(w)
				return
			}
		}
		switch outcome {
		case mcpAccepted:
			ctx := r.Context()
			if sessionID != "" {
				ctx = withSessionID(ctx, sessionID)
			}
			if principal != nil {
				ctx = auth.WithPrincipal(ctx, *principal)
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		case mcpRejectedInvalid:
			attrs := []any{
				"reason", reason,
				"path", r.URL.Path,
				"has_x_api_key", r.Header.Get("X-API-Key") != "",
				"issuer", s.Issuer(r),
			}
			if verifyErr != nil {
				attrs = append(attrs, "err", verifyErr.Error())
			}
			s.logger.Warn("mcp auth rejected", attrs...)
			s.unauthorized(w, r, "invalid_token", "access token is invalid or expired")
		default:
			s.logger.Warn("mcp auth rejected",
				"reason", reason,
				"path", r.URL.Path,
				"has_x_api_key", r.Header.Get("X-API-Key") != "",
				"issuer", s.Issuer(r),
			)
			s.unauthorized(w, r, "", "")
		}
	})
}

func (s *Server) tooManyRequests(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusTooManyRequests)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": "too many failed authentication attempts; try again in a minute"})
}

type mcpOutcome int

const (
	mcpUnauthenticated mcpOutcome = iota
	mcpAccepted
	mcpRejectedInvalid
)

func (s *Server) acceptMCP(r *http.Request) (mcpOutcome, string, *auth.Principal, string, error) {
	// Machine credentials only: the UI session cookie is not accepted,
	// so a leaked browser cookie cannot be replayed against /mcp.
	if s.auth != nil {
		if p, ok := s.auth.AuthenticateHeader(r); ok {
			return mcpAccepted, "", &p, "", nil
		}
	}
	h := r.Header.Get("Authorization")
	if h == "" {
		return mcpUnauthenticated, "", nil, "missing_header", nil
	}
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		if s.auth != nil && !s.auth.AllowsOAuth() {
			return mcpRejectedInvalid, "", nil, "oauth_disabled", nil
		}
		token := auth.ExtractBearerToken(r)
		if token == "" {
			return mcpRejectedInvalid, "", nil, "empty_token", nil
		}
		claims, err := verifyAccessToken(token, s.key.Public(), s.Issuer(r))
		if err != nil {
			return mcpRejectedInvalid, "", nil, "jwt_verify_failed", err
		}
		// A token approved with a per-client credential stops working when
		// that credential is removed from config.
		if claims.SessionID != "" && (s.auth == nil || !s.auth.HasClientSession(claims.SessionID)) {
			return mcpRejectedInvalid, "", nil, "client_session_missing", nil
		}
		p := auth.Principal{
			ID:     "oauth:" + claims.Subject,
			Name:   claims.Subject,
			Method: "oauth",
			Scopes: auth.MapOAuthScope(claims.Scope),
		}
		return mcpAccepted, claims.SessionID, &p, "", nil
	}
	return mcpUnauthenticated, "", nil, "non_bearer", nil
}

// unauthorized writes the 401 JSON body with the RFC 9728 / RFC 6750 challenge
// headers. When errCode is non-empty it is included as error=.
func (s *Server) unauthorized(w http.ResponseWriter, r *http.Request, errCode, errDesc string) {
	challenge := `Bearer realm="ngodingmcp", resource_metadata="` + s.resourceMetadataURL(r) + `", scope="mcp"`
	if errCode != "" {
		challenge += `, error="` + errCode + `"`
		if errDesc != "" {
			challenge += `, error_description="` + errDesc + `"`
		}
	}
	w.Header().Set("WWW-Authenticate", challenge)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
}
