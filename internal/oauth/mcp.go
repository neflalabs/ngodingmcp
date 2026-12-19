package oauth

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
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
		outcome, sessionID := s.acceptMCP(r)
		switch outcome {
		case mcpAccepted:
			if sessionID != "" {
				r = r.WithContext(withSessionID(r.Context(), sessionID))
			}
			next.ServeHTTP(w, r)
		case mcpRejectedInvalid:
			s.unauthorized(w, r, "invalid_token", "access token is invalid or expired")
		default:
			s.unauthorized(w, r, "", "")
		}
	})
}

type mcpOutcome int

const (
	mcpUnauthenticated mcpOutcome = iota
	mcpAccepted
	mcpRejectedInvalid
)

func (s *Server) acceptMCP(r *http.Request) (mcpOutcome, string) {
	// Machine credentials only: the UI session cookie is not accepted,
	// so a leaked browser cookie cannot be replayed against /mcp.
	if s.auth != nil && s.auth.CheckHeader(r) {
		return mcpAccepted, ""
	}
	h := r.Header.Get("Authorization")
	if h == "" {
		return mcpUnauthenticated, ""
	}
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		token := strings.TrimSpace(h[7:])
		if token == "" {
			return mcpRejectedInvalid, ""
		}
		claims, err := verifyAccessToken(token, &s.key.PublicKey, s.Issuer(r))
		if err != nil {
			return mcpRejectedInvalid, ""
		}
		// A token approved with a per-client credential stops working when
		// that credential is removed from config.
		if claims.SessionID != "" && (s.auth == nil || !s.auth.HasClientSession(claims.SessionID)) {
			return mcpRejectedInvalid, ""
		}
		return mcpAccepted, claims.SessionID
	}
	return mcpUnauthenticated, ""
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
