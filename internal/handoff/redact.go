package handoff

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"ngodingmcp/internal/gitwrite"
)

var (
	bearerRE = regexp.MustCompile(`(?i)\b(bearer)\s+[A-Za-z0-9._~+/=-]{8,}`)
	ngmTokRE = regexp.MustCompile(`\bngm_[A-Za-z0-9_-]{8,}\b`)
	skTokRE  = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{12,}\b`)
	ghpTokRE = regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9_]{16,}\b`)
	akiaRE   = regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)
	aizaRE   = regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{20,}\b`)
	pemRE    = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	kvSecRE  = regexp.MustCompile(`(?i)\b([A-Z0-9_]*(?:TOKEN|SECRET|PASSWORD|PASSWD|API_KEY|APIKEY|PRIVATE_KEY|CREDENTIAL)[A-Z0-9_]*)\s*([=:])\s*([^\s'"]{6,}|'[^']{6,}'|"[^"]{6,}")`)
)

// RedactSecrets applies gitwrite.ScrubCredentials plus best-effort scrubbing
// for Bearer tokens, common API/PAT tokens (ngm_, sk-, ghp_, AKIA, AIza), PEM
// private key blocks, and secret-like KEY=value or KEY: value pairs.
func RedactSecrets(s string) string {
	if s == "" {
		return ""
	}
	s = gitwrite.ScrubCredentials(s)
	s = pemRE.ReplaceAllString(s, "[REDACTED PRIVATE KEY]")
	s = bearerRE.ReplaceAllString(s, "$1 ***")
	s = ngmTokRE.ReplaceAllString(s, "***")
	s = skTokRE.ReplaceAllString(s, "***")
	s = ghpTokRE.ReplaceAllString(s, "***")
	s = akiaRE.ReplaceAllString(s, "***")
	s = aizaRE.ReplaceAllString(s, "***")
	s = kvSecRE.ReplaceAllString(s, "$1$2***")
	return s
}

// TruncateRunes caps s to max runes without splitting UTF-8 characters.
func TruncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	if max == 1 {
		return string(runes[:1])
	}
	return strings.TrimSpace(string(runes[:max-1])) + "…"
}
