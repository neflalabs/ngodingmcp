package webui

import (
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"strings"

	"ngodingmcp/internal/audit"
	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/config"
	"ngodingmcp/internal/mcpserver"
	"ngodingmcp/internal/oauth"
	"ngodingmcp/internal/runner"
)

// Settings exposed in the Web UI ("⚙ Settings"). Changes are persisted to
// the TUI config file and take effect at the next server start, except
// allowSensitive, lockScripts, trustedProxies, and clientTokens which are also
// applied live. The response always reports restartRequired=true because flags
// and environment variables override the file at start.

type settingsRequest struct {
	PublicURL      *string               `json:"publicUrl"`
	OAuth          *bool                 `json:"oauth"`
	TrustedProxies *[]string             `json:"trustedProxies"`
	Addr           *string               `json:"addr"`
	Token          *string               `json:"token"`
	ClientTokens   *[]config.ClientToken `json:"clientTokens"`
	RunEnabled     *bool                 `json:"runEnabled"`
	RunTier        *string               `json:"runTier"`
	RunCustomAllow *[]string             `json:"runCustomAllow"`
	RunCustomDeny  *[]string             `json:"runCustomDeny"`
	AllowSensitive *bool                 `json:"allowSensitive"`
	LockScripts    *bool                 `json:"lockScripts"`
	AllowDownload  *bool                 `json:"allowDownload"`
	DisableTools   *[]string             `json:"disableTools"`
	RTK            *config.RTKConfig     `json:"rtk"`
}

type settingsResponse struct {
	PublicURL         string               `json:"publicUrl"`
	OAuth             bool                 `json:"oauth"`
	TrustedProxies    []string             `json:"trustedProxies"`
	Addr              string               `json:"addr"`
	Token             string               `json:"token"`
	HasAdminPassword  bool                 `json:"hasAdminPassword"`
	LegacyTokenActive bool                 `json:"legacyTokenActive"`
	ClientTokens      []config.ClientToken `json:"clientTokens"`
	RunEnabled        bool                 `json:"runEnabled"`
	RunTier           string               `json:"runTier"`
	RunCustomAllow    []string             `json:"runCustomAllow"`
	RunCustomDeny     []string             `json:"runCustomDeny"`
	RunTierLocked     bool                 `json:"runTierLocked"`
	RunOverridden     bool                 `json:"runOverriddenByAllowlist"`
	AllowSensitive    bool                 `json:"allowSensitive"`
	LockScripts       bool                 `json:"lockScripts"`
	AllowDownload     bool                 `json:"allowDownload"`
	DisableTools      []string             `json:"disableTools"`
	RTK               rtkSettingsResponse  `json:"rtk"`
	RTKStats          mcpserver.RTKStats   `json:"rtkStats"`
	RestartRequired   bool                 `json:"restartRequired"`
}

type rtkSettingsResponse struct {
	Enabled        bool   `json:"enabled"`
	Mode           string `json:"mode"`
	HeadLines      int    `json:"headLines"`
	TailLines      int    `json:"tailLines"`
	ApplyToProcess bool   `json:"applyToProcess"`
}

// maskedTokenPlaceholder is returned by GET /api/settings instead of plaintext
// tokens. When sent back unchanged via PUT /api/settings, the existing secret
// on disk is preserved.
const maskedTokenPlaceholder = "••••••••"

func maskToken(tok string) string {
	if tok == "" {
		return ""
	}
	return maskedTokenPlaceholder
}

func (u *UI) settingsResponse(c config.Config) settingsResponse {
	oauthEnabled := true
	if c.OAuth != nil {
		oauthEnabled = *c.OAuth
	}
	proxies := c.TrustedProxies
	if len(proxies) == 0 {
		proxies = []string{"loopback"}
	}
	disabled := c.DisableTools
	if disabled == nil {
		disabled = []string{}
	}
	clientTokens := make([]config.ClientToken, len(c.ClientTokens))
	for i, ct := range c.ClientTokens {
		clientTokens[i] = config.ClientToken{Label: ct.Label, Token: maskToken(ct.Token)}
	}
	runTier := strings.TrimSpace(c.Run.Tier)
	if runTier == "" {
		runTier = string(runner.TierOps)
	}
	customAllow := c.Run.CustomAllow
	if customAllow == nil {
		customAllow = []string{}
	}
	customDeny := c.Run.CustomDeny
	if customDeny == nil {
		customDeny = []string{}
	}
	rtkEnabled := true
	if c.RTK.Enabled != nil {
		rtkEnabled = *c.RTK.Enabled
	}
	rtkMode := strings.TrimSpace(c.RTK.Mode)
	if rtkMode == "" {
		rtkMode = "balanced"
	}
	rtkHead := c.RTK.HeadLines
	if rtkHead <= 0 {
		rtkHead = 40
	}
	rtkTail := c.RTK.TailLines
	if rtkTail <= 0 {
		rtkTail = 40
	}
	return settingsResponse{
		PublicURL:         c.PublicURL,
		OAuth:             oauthEnabled,
		TrustedProxies:    proxies,
		Addr:              c.Addr,
		Token:             maskToken(c.Token),
		HasAdminPassword:  strings.TrimSpace(c.AdminPasswordHash) != "",
		LegacyTokenActive: strings.TrimSpace(c.Token) != "",
		ClientTokens:      clientTokens,
		RunEnabled:        c.Run.Enabled,
		RunTier:           runTier,
		RunCustomAllow:    customAllow,
		RunCustomDeny:     customDeny,
		RunTierLocked:     u.runTierLocked,
		RunOverridden:     u.runOverriddenAllowlist,
		AllowSensitive:    c.AllowSensitive,
		LockScripts:       c.LockScripts,
		AllowDownload:     c.AllowDownload,
		DisableTools:      disabled,
		RTK: rtkSettingsResponse{
			Enabled:        rtkEnabled,
			Mode:           rtkMode,
			HeadLines:      rtkHead,
			TailLines:      rtkTail,
			ApplyToProcess: c.RTK.ApplyToProcess,
		},
		RTKStats:        mcpserver.GetRTKStats(),
		RestartRequired: true,
	}
}

func (u *UI) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, u.settingsResponse(config.LoadForRead()))
}

func (u *UI) recordSettingsAudit(r *http.Request, tool, result string) {
	if u.audit == nil {
		return
	}
	entry := audit.Entry{
		PrincipalID: u.clientIP(r),
		AuthMethod:  "webui_session",
		Tool:        tool,
		Result:      result,
	}
	if p, ok := auth.PrincipalFrom(r.Context()); ok {
		if p.ID != "" {
			entry.PrincipalID = p.ID
		}
		if p.Method != "" {
			entry.AuthMethod = p.Method
		}
	}
	_ = u.audit.Record(entry)
}

type revealClientTokenRequest struct {
	Label string `json:"label"`
}

// handleRevealClientToken returns the plaintext value of a single named client
// token on explicit user request (copy button) so GET /api/settings can keep
// returning masked placeholders by default.
func (u *UI) handleRevealClientToken(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok || p.Method != "ui_session" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "revealing a client token requires an active Web UI session"})
		return
	}
	if !sameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden: cross-origin request"})
		return
	}
	var in revealClientTokenRequest
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	label := strings.TrimSpace(in.Label)
	if label == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "client token label must not be empty"})
		return
	}
	for _, ct := range config.LoadForRead().ClientTokens {
		if strings.EqualFold(strings.TrimSpace(ct.Label), label) {
			u.recordSettingsAudit(r, "settings_reveal_client_token", "ok")
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusOK, map[string]string{"token": ct.Token})
			return
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]string{"error": "client token not found"})
}

func (u *UI) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var in settingsRequest
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}

	if in.PublicURL != nil {
		v := strings.TrimSpace(*in.PublicURL)
		if err := oauth.ValidatePublicURL(v); err != nil {
			writeErr(w, err)
			return
		}
		var norm string
		if v != "" {
			norm = strings.TrimSuffix(v, "/")
		}
		in.PublicURL = &norm
	}
	if in.TrustedProxies != nil {
		var flat []string
		for _, entry := range *in.TrustedProxies {
			flat = append(flat, splitCSV(entry)...)
		}
		if _, err := oauth.ParseTrustedProxies(flat); err != nil {
			writeErr(w, err)
			return
		}
		norm := make([]string, 0, len(flat))
		for _, entry := range flat {
			if e := strings.TrimSpace(entry); e != "" {
				norm = append(norm, e)
			}
		}
		in.TrustedProxies = &norm
	}
	if in.Addr != nil {
		v := strings.TrimSpace(*in.Addr)
		if err := validateAddr(v); err != nil {
			writeErr(w, err)
			return
		}
		in.Addr = &v
	}
	if in.Token != nil {
		v := strings.TrimSpace(*in.Token)
		if v == maskedTokenPlaceholder {
			// Keep the existing token on disk when the UI sends back the mask.
			in.Token = nil
		} else {
			in.Token = &v
		}
	}
	if in.ClientTokens != nil {
		current := config.LoadForRead().ClientTokens
		existingByLabel := make(map[string]string, len(current))
		for _, ct := range current {
			existingByLabel[strings.ToLower(strings.TrimSpace(ct.Label))] = ct.Token
		}
		norm := make([]config.ClientToken, 0, len(*in.ClientTokens))
		seenLabels := make(map[string]bool, len(*in.ClientTokens))
		seenTokens := make(map[string]bool, len(*in.ClientTokens))
		for _, ct := range *in.ClientTokens {
			label := strings.TrimSpace(ct.Label)
			tok := strings.TrimSpace(ct.Token)
			if label == "" {
				writeErr(w, errStr("client token label must not be empty"))
				return
			}
			if len(label) > 64 {
				writeErr(w, errStr("client token label must be at most 64 characters"))
				return
			}
			if tok == "" {
				writeErr(w, errStr("client token must not be empty"))
				return
			}
			preserved := false
			if tok == maskedTokenPlaceholder {
				existing, ok := existingByLabel[strings.ToLower(label)]
				if !ok || existing == "" {
					writeErr(w, errStr("cannot keep masked token for unknown client label: "+label))
					return
				}
				tok = existing
				preserved = true
			}
			if !preserved {
				if err := validateToken(tok); err != nil {
					writeErr(w, err)
					return
				}
			}
			if seenLabels[strings.ToLower(label)] {
				writeErr(w, errStr("duplicate client token label: "+label))
				return
			}
			if seenTokens[tok] {
				writeErr(w, errStr("duplicate client token value for label: "+label))
				return
			}
			seenLabels[strings.ToLower(label)] = true
			seenTokens[tok] = true
			norm = append(norm, config.ClientToken{Label: label, Token: tok})
		}
		in.ClientTokens = &norm
	}
	if in.RunTier != nil {
		v := strings.TrimSpace(*in.RunTier)
		if v == "" {
			norm := string(runner.TierOps)
			in.RunTier = &norm
		} else {
			t, err := runner.ParseTier(v)
			if err != nil {
				writeErr(w, err)
				return
			}
			norm := string(t)
			in.RunTier = &norm
		}
	}
	if in.RunCustomAllow != nil {
		norm, err := normalizeCustomRules(*in.RunCustomAllow, "customAllow")
		if err != nil {
			writeErr(w, err)
			return
		}
		in.RunCustomAllow = &norm
	}
	if in.RunCustomDeny != nil {
		norm, err := normalizeCustomRules(*in.RunCustomDeny, "customDeny")
		if err != nil {
			writeErr(w, err)
			return
		}
		in.RunCustomDeny = &norm
	}
	if in.DisableTools != nil {
		var flat []string
		for _, entry := range *in.DisableTools {
			flat = append(flat, splitCSV(entry)...)
		}
		mods, err := mcpserver.ParseModules(flat)
		if err != nil {
			writeErr(w, err)
			return
		}
		seen := make(map[mcpserver.Module]bool, len(mods))
		norm := make([]string, 0, len(mods))
		for _, m := range mods {
			if !seen[m] {
				seen[m] = true
				norm = append(norm, string(m))
			}
		}
		in.DisableTools = &norm
	}

	var saved config.Config
	var liveSensitive *bool
	var liveLockScripts *bool
	var liveTrustedProxies []string
	var valErr error
	err := config.UpdateE(func(c *config.Config) error {
		liveTrustedProxies = nil
		liveSensitive = nil
		liveLockScripts = nil
		if in.Token != nil && *in.Token != c.Token {
			if *in.Token == "" && strings.TrimSpace(c.AdminPasswordHash) == "" {
				valErr = errStr("cannot remove legacy token before setting an admin password")
				return valErr
			}
			if verr := validateToken(*in.Token); verr != nil {
				valErr = verr
				return valErr
			}
		}
		if in.PublicURL != nil {
			c.PublicURL = *in.PublicURL
		}
		if in.OAuth != nil {
			b := *in.OAuth
			c.OAuth = &b
		}
		if in.TrustedProxies != nil {
			c.TrustedProxies = *in.TrustedProxies
			liveTrustedProxies = append([]string(nil), *in.TrustedProxies...)
		}
		if in.Addr != nil {
			c.Addr = *in.Addr
		}
		if in.Token != nil {
			c.Token = *in.Token
		}
		if in.ClientTokens != nil {
			c.ClientTokens = *in.ClientTokens
		}
		if in.RunEnabled != nil {
			c.Run.Enabled = *in.RunEnabled
		}
		if in.RunTier != nil {
			c.Run.Tier = *in.RunTier
		}
		if in.RunCustomAllow != nil {
			c.Run.CustomAllow = *in.RunCustomAllow
		}
		if in.RunCustomDeny != nil {
			c.Run.CustomDeny = *in.RunCustomDeny
		}
		if in.AllowSensitive != nil {
			c.AllowSensitive = *in.AllowSensitive
			v := *in.AllowSensitive
			liveSensitive = &v
		}
		if in.LockScripts != nil {
			c.LockScripts = *in.LockScripts
			v := *in.LockScripts
			liveLockScripts = &v
		}
		if in.AllowDownload != nil {
			c.AllowDownload = *in.AllowDownload
		}
		if in.DisableTools != nil {
			c.DisableTools = *in.DisableTools
		}
		if in.RTK != nil {
			rtk := *in.RTK
			mode := strings.ToLower(strings.TrimSpace(rtk.Mode))
			if mode == "" {
				mode = "balanced"
			}
			switch mode {
			case "conservative", "balanced", "aggressive":
				rtk.Mode = mode
			default:
				valErr = errStr("rtk.mode must be conservative, balanced, or aggressive")
				return valErr
			}
			if rtk.HeadLines == 0 {
				rtk.HeadLines = 40
			} else if rtk.HeadLines < 5 || rtk.HeadLines > 500 {
				valErr = errStr("rtk.headLines must be between 5 and 500")
				return valErr
			}
			if rtk.TailLines == 0 {
				rtk.TailLines = 40
			} else if rtk.TailLines < 5 || rtk.TailLines > 500 {
				valErr = errStr("rtk.tailLines must be between 5 and 500")
				return valErr
			}
			c.RTK = rtk
		}
		saved = *c
		return nil
	})
	if valErr != nil {
		writeErr(w, valErr)
		return
	}
	if err != nil {
		if u.logger != nil {
			u.logger.Error("save settings failed", "err", err)
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save settings"})
		return
	}
	// The sensitive-file guard is read on every file operation, so it can be
	// applied live rather than only on restart.
	if in.RTK != nil {
		mcpserver.SetRTKConfig(saved.RTK)
	}
	if liveSensitive != nil {
		if u.ws != nil {
			u.ws.SetAllowSensitive(*liveSensitive)
		}
		if u.onAllowSensitive != nil {
			u.onAllowSensitive(*liveSensitive)
		}
	}
	if liveLockScripts != nil {
		if u.ws != nil {
			u.ws.SetLockScripts(*liveLockScripts)
		}
		if u.onLockScripts != nil {
			u.onLockScripts(*liveLockScripts)
		}
	}
	if liveTrustedProxies != nil {
		if err := u.SetTrustedProxies(liveTrustedProxies); err != nil {
			if u.logger != nil {
				u.logger.Warn("trusted proxies update failed", "err", err)
			}
		} else if u.onTrustedProxies != nil {
			u.onTrustedProxies(liveTrustedProxies)
		}
	}
	if in.PublicURL != nil && u.onPublicURL != nil {
		u.onPublicURL(saved.PublicURL)
	}
	if in.Token != nil && u.auth != nil {
		u.auth.SetToken(saved.Token)
	}
	if in.ClientTokens != nil && u.onClientTokens != nil {
		u.onClientTokens()
	}
	u.recordSettingsAudit(r, "settings_update", "ok")
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, u.settingsResponse(saved))
}

type changePasswordRequest struct {
	CurrentPassword string `json:"currentPassword"`
	NewPassword     string `json:"newPassword"`
}

// handleChangePassword sets or updates the dedicated Web UI Admin Password.
// Only an interactive ui_session (never an API key or client token) may call
// this endpoint.
func (u *UI) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok || p.Method != "ui_session" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "changing the admin password requires an active Web UI session"})
		return
	}
	if !sameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "cross-origin password change blocked"})
		return
	}
	if !jsonContentType(r) {
		writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": errWrongContentType.Error()})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var in changePasswordRequest
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}

	key := throttleKey(u.clientIP(r))
	if u.loginThrottled(key) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many failed attempts; try again in a minute"})
		return
	}
	curCfg := config.LoadForRead()
	needsCurrent := strings.TrimSpace(curCfg.AdminPasswordHash) != ""
	if needsCurrent {
		switch u.verifyTokenWithThrottle(key, in.CurrentPassword) {
		case tokenCheckThrottled:
			writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many failed attempts; try again in a minute"})
			return
		case tokenCheckInvalid:
			u.recordSettingsAudit(r, "settings_change_password", "error")
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "current password is incorrect"})
			return
		}
	}

	if err := auth.ValidatePassword(in.NewPassword); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	hash, err := auth.HashPassword(in.NewPassword)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to hash password"})
		return
	}
	var saved config.Config
	if err := config.Update(func(c *config.Config) {
		c.AdminPasswordHash = hash
		saved = *c
	}); err != nil {
		if u.logger != nil {
			u.logger.Error("save admin password failed", "err", err)
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save admin password"})
		return
	}
	if u.auth != nil {
		u.auth.SetAdminPasswordHash(hash)
		keepID := ""
		if c, err := r.Cookie(u.auth.CookieName()); err == nil {
			keepID = c.Value
		}
		u.auth.Sessions().RevokeAllExcept(keepID)
	}
	u.recordSettingsAudit(r, "settings_change_password", "ok")
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                true,
		"hasAdminPassword":  true,
		"legacyTokenActive": strings.TrimSpace(saved.Token) != "",
	})
}

func splitCSV(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func normalizeCustomRules(rules []string, label string) ([]string, error) {
	seen := make(map[string]bool, len(rules))
	norm := make([]string, 0, len(rules))
	for _, r := range rules {
		v := strings.TrimSpace(r)
		if v == "" {
			continue
		}
		if err := runner.ValidateCustomRule(v); err != nil {
			return nil, errStr(label + ": " + err.Error())
		}
		if !seen[v] {
			seen[v] = true
			norm = append(norm, v)
		}
	}
	return norm, nil
}

// validateAddr checks "host:port" (host optional). The port must be numeric
// and in range; the host must not contain spaces or control characters.
func validateAddr(addr string) error {
	if addr == "" {
		return errEmptyAddr
	}
	for _, c := range addr {
		if c <= ' ' || c == 0x7f {
			return errBadAddr
		}
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return errBadAddr
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return errBadAddr
	}
	// host may be empty (wildcard), an IPv6 literal, or a name/IP.
	if host != "" && strings.ContainsAny(host, " \t\n/\\\"'") {
		return errBadAddr
	}
	return nil
}

var (
	errEmptyAddr = errStr("addr must not be empty")
	errBadAddr   = errStr("addr must be host:port with a port between 1 and 65535")
)

type errStr string

func (e errStr) Error() string { return string(e) }

// validateToken allows an empty token (meaning: generate one on start) and
// everything a cookie can carry: printable ASCII except the characters that
// break the Cookie header's own syntax. A non-empty custom token must be at
// least 32 characters so it is not trivially guessable. A saved legacy token
// is exempt while unchanged (see handlePutSettings).
func validateToken(token string) error {
	if len(token) > 512 {
		return errStr("token must be at most 512 characters")
	}
	if len(token) > 0 && len(token) < 32 {
		return errStr("token must be at least 32 characters")
	}
	for _, c := range token {
		if c < 0x21 || c > 0x7e {
			return errStr("token must be printable ASCII without spaces")
		}
		switch c {
		case ';', ',', '"', '\\':
			return errStr(`token must not contain any of ; , " \`)
		}
	}
	return nil
}
