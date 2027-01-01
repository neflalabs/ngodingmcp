package app

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/config"
)

type bearerTransport struct {
	token string
	base  http.RoundTripper
}

func (t bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+t.token)
	return t.base.RoundTrip(r)
}

func connectTestClient(t *testing.T, base, token string) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1"}, nil)
	httpClient := &http.Client{
		Timeout: 5 * time.Second,
		Transport: bearerTransport{
			token: token,
			base:  http.DefaultTransport,
		},
	}
	cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:             base + "/mcp",
		HTTPClient:           httpClient,
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

type activeSessionJSON struct {
	ShortID  string `json:"shortId"`
	Name     string `json:"name"`
	Root     string `json:"root"`
	Label    string `json:"label"`
	LastSeen string `json:"lastSeen"`
}

func activeSessionsHTTP(t *testing.T, base string) map[string]activeSessionJSON {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, base+"/api/workspaces", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+testToken)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("list workspaces: status %d", res.StatusCode)
	}
	var out struct {
		ActiveSessions []activeSessionJSON `json:"activeSessions"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	byName := make(map[string]activeSessionJSON, len(out.ActiveSessions))
	for _, s := range out.ActiveSessions {
		byName[s.Name] = s
	}
	return byName
}

func activateWorkspaceHTTP(t *testing.T, base, name string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, base+"/api/workspaces/"+name+"/activate", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+testToken)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("activate workspace %s: status %d", name, res.StatusCode)
	}
}

func callToolText(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) string {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("call %s: %v", name, err)
	}
	if res.IsError {
		t.Fatalf("call %s returned error: %+v", name, res.Content)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func TestMultiClientDifferentTokensWorkspaceIsolation(t *testing.T) {
	for _, oauthDisabled := range []bool{true, false} {
		name := "oauth-enabled"
		if oauthDisabled {
			name = "oauth-disabled"
		}
		t.Run(name, func(t *testing.T) {
			testMultiClientIsolation(t, oauthDisabled)
		})
	}
}

func testMultiClientIsolation(t *testing.T, oauthDisabled bool) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	dirA, dirB := t.TempDir(), t.TempDir()
	for dir, marker := range map[string]string{dirA: "alpha", dirB: "beta"} {
		if err := os.WriteFile(filepath.Join(dir, marker+".txt"), []byte("marker-"+marker), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rootA, _ := filepath.Abs(dirA)
	rootB, _ := filepath.Abs(dirB)

	tokA := "client-token-alpha-0123456789"
	tokB := "client-token-beta-0123456789"
	if err := config.Update(func(c *config.Config) {
		c.Workspaces = []config.SavedWorkspace{
			{Name: "alpha", Path: rootA},
			{Name: "beta", Path: rootB},
		}
		c.ClientTokens = []config.ClientToken{
			{Label: "client-alpha", Token: tokA},
			{Label: "client-beta", Token: tokB},
		}
	}); err != nil {
		t.Fatal(err)
	}

	srv, err := New(Config{
		Root:          rootA,
		Addr:          "127.0.0.1:0",
		Version:       "test",
		Token:         testToken,
		OAuthDisabled: oauthDisabled,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})
	base := srv.BaseURL()

	// Two independent MCP clients with different tokens.
	clientA := connectTestClient(t, base, tokA)
	clientB := connectTestClient(t, base, tokB)

	// Client B switches to workspace beta; client A stays on the default alpha.
	callToolText(t, clientB, "switch_workspace", map[string]any{"name": "beta"})

	// Both can use their own workspace at the same time.
	var wg sync.WaitGroup
	errs := make(chan string, 20)
	for i := 0; i < 10; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			got := callToolText(t, clientA, "read_file", map[string]any{"path": "alpha.txt"})
			if !strings.Contains(got, "marker-alpha") {
				errs <- "client A read wrong content: " + got
			}
		}()
		go func() {
			defer wg.Done()
			got := callToolText(t, clientB, "read_file", map[string]any{"path": "beta.txt"})
			if !strings.Contains(got, "marker-beta") {
				errs <- "client B read wrong content: " + got
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Error(e)
	}

	// They must be isolated: A cannot see B's file and vice versa.
	resA, err := clientA.CallTool(context.Background(), &mcp.CallToolParams{Name: "read_file", Arguments: map[string]any{"path": "beta.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	if !resA.IsError {
		t.Errorf("client A could read client B's workspace file")
	}
	resB, err := clientB.CallTool(context.Background(), &mcp.CallToolParams{Name: "read_file", Arguments: map[string]any{"path": "alpha.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	if !resB.IsError {
		t.Errorf("client B could read client A's workspace file")
	}

	// Both token-bound sessions are visible to the Web UI with their own
	// workspace bindings.
	sessions := activeSessionsHTTP(t, base)
	if len(sessions) != 2 || sessions["alpha"].Root == "" || sessions["beta"].Root == "" {
		t.Fatalf("expected active sessions alpha+beta, got %+v", sessions)
	}
	if sessions["alpha"].Label != "client-alpha" || sessions["beta"].Label != "client-beta" {
		t.Errorf("active session token labels wrong: %+v", sessions)
	}
	for _, s := range sessions {
		if s.ShortID == "" || s.LastSeen == "" {
			t.Errorf("active session missing metadata: %+v", s)
		}
	}
	infoA := callToolText(t, clientA, "session_info", map[string]any{})
	if !strings.Contains(infoA, "(client-alpha)") || !strings.Contains(infoA, "workspace: alpha") {
		t.Errorf("client A session_info = %q", infoA)
	}
	infoB := callToolText(t, clientB, "session_info", map[string]any{})
	if !strings.Contains(infoB, "(client-beta)") || !strings.Contains(infoB, "workspace: beta") ||
		!strings.Contains(infoB, "session: tok-") {
		t.Errorf("client B session_info = %q", infoB)
	}

	// Switching the Web UI workspace must not move an MCP client that is
	// explicitly bound to another workspace.
	callToolText(t, clientA, "switch_workspace", map[string]any{"name": "alpha"})
	activateWorkspaceHTTP(t, base, "beta")
	gotAlpha := callToolText(t, clientA, "read_file", map[string]any{"path": "alpha.txt"})
	if !strings.Contains(gotAlpha, "marker-alpha") {
		t.Errorf("Web UI switch moved client A away from alpha: %q", gotAlpha)
	}
	resAfter, err := clientA.CallTool(context.Background(), &mcp.CallToolParams{Name: "read_file", Arguments: map[string]any{"path": "beta.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	if !resAfter.IsError {
		t.Errorf("client A could read beta after Web UI switched to beta")
	}

	// A new connection using the same token keeps that client's workspace binding.
	clientBAgain := connectTestClient(t, base, tokB)
	got := callToolText(t, clientBAgain, "read_file", map[string]any{"path": "beta.txt"})
	if !strings.Contains(got, "marker-beta") {
		t.Errorf("reconnected client B lost its workspace: %s", got)
	}

	// Two different tokens can also share the same workspace and see each
	// other's edits.
	callToolText(t, clientA, "switch_workspace", map[string]any{"name": "beta"})
	gotA := callToolText(t, clientA, "read_file", map[string]any{"path": "beta.txt"})
	gotB := callToolText(t, clientB, "read_file", map[string]any{"path": "beta.txt"})
	if !strings.Contains(gotA, "marker-beta") || !strings.Contains(gotB, "marker-beta") {
		t.Errorf("shared workspace reads: A=%q B=%q", gotA, gotB)
	}
	callToolText(t, clientA, "write_file", map[string]any{"path": "shared.txt", "content": "from-a"})
	shared := callToolText(t, clientB, "read_file", map[string]any{"path": "shared.txt"})
	if !strings.Contains(shared, "from-a") {
		t.Errorf("client B did not see client A's write in shared workspace: %q", shared)
	}
}

type oauthTokens struct {
	clientID     string
	accessToken  string
	refreshToken string
}

// oauthAuthorize runs the same authorization-code + PKCE flow an MCP client
// like Gemini uses, approving the consent form with serverToken.
func oauthAuthorize(t *testing.T, base, serverToken, redirectURI string) oauthTokens {
	t.Helper()
	regBody := fmt.Sprintf(`{"client_name":"Gemini connector","redirect_uris":[%q]}`, redirectURI)
	res, err := http.Post(base+"/oauth/register", "application/json", strings.NewReader(regBody))
	if err != nil {
		t.Fatal(err)
	}
	regBytes, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("register: status %d: %s", res.StatusCode, regBytes)
	}
	var reg map[string]any
	if err := json.Unmarshal(regBytes, &reg); err != nil {
		t.Fatal(err)
	}
	oidcClientID, _ := reg["client_id"].(string)

	verifier := base64.RawURLEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef0123456789abcdef"))
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	form := url.Values{}
	form.Set("client_id", oidcClientID)
	form.Set("redirect_uri", redirectURI)
	form.Set("response_type", "code")
	form.Set("code_challenge", challenge)
	form.Set("code_challenge_method", "S256")
	form.Set("scope", "mcp")
	form.Set("resource", base+"/mcp")
	form.Set("state", "state-1")
	form.Set("token", serverToken)
	form.Set("decision", "approve")
	res, err = http.PostForm(base+"/oauth/authorize", form)
	if err != nil {
		t.Fatal(err)
	}
	bodyBytes, _ := io.ReadAll(res.Body)
	res.Body.Close()
	body := string(bodyBytes)
	if res.StatusCode != http.StatusOK || strings.Contains(body, "Invalid token") {
		t.Fatalf("consent with token: status %d: %s", res.StatusCode, body)
	}
	const marker = `<meta http-equiv="refresh" content="0;url=`
	i := strings.Index(body, marker)
	if i < 0 {
		t.Fatalf("consent redirect missing: %s", body)
	}
	rest := body[i+len(marker):]
	j := strings.Index(rest, `">`)
	if j < 0 {
		t.Fatalf("consent redirect malformed: %s", body)
	}
	loc, err := url.Parse(html.UnescapeString(rest[:j]))
	if err != nil {
		t.Fatal(err)
	}
	code := loc.Query().Get("code")
	if code == "" {
		t.Fatalf("no authorization code in %s", loc)
	}

	tokenForm := url.Values{}
	tokenForm.Set("grant_type", "authorization_code")
	tokenForm.Set("client_id", oidcClientID)
	tokenForm.Set("code", code)
	tokenForm.Set("redirect_uri", redirectURI)
	tokenForm.Set("code_verifier", verifier)
	tokenForm.Set("resource", base+"/mcp")
	res, err = http.PostForm(base+"/oauth/token", tokenForm)
	if err != nil {
		t.Fatal(err)
	}
	tokenBytes, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("token exchange: status %d: %s", res.StatusCode, tokenBytes)
	}
	var tok map[string]any
	if err := json.Unmarshal(tokenBytes, &tok); err != nil {
		t.Fatal(err)
	}
	access, _ := tok["access_token"].(string)
	refresh, _ := tok["refresh_token"].(string)
	if access == "" || refresh == "" {
		t.Fatalf("token response missing fields: %s", tokenBytes)
	}
	return oauthTokens{clientID: oidcClientID, accessToken: access, refreshToken: refresh}
}

func oauthRefresh(t *testing.T, base, clientID, refresh string) string {
	t.Helper()
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("client_id", clientID)
	form.Set("refresh_token", refresh)
	form.Set("resource", base+"/mcp")
	res, err := http.PostForm(base+"/oauth/token", form)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("refresh: status %d: %s", res.StatusCode, body)
	}
	var tok map[string]any
	if err := json.Unmarshal(body, &tok); err != nil {
		t.Fatal(err)
	}
	access, _ := tok["access_token"].(string)
	if access == "" {
		t.Fatalf("refresh missing access_token: %s", body)
	}
	return access
}

func TestOAuthClientTokensWorkspaceIsolation(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	dirA, dirB := t.TempDir(), t.TempDir()
	for dir, marker := range map[string]string{dirA: "alpha", dirB: "beta"} {
		if err := os.WriteFile(filepath.Join(dir, marker+".txt"), []byte("marker-"+marker), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rootA, _ := filepath.Abs(dirA)
	rootB, _ := filepath.Abs(dirB)

	tokA := "client-token-gemini-a-0123456789"
	tokB := "client-token-gemini-b-0123456789"
	if err := config.Update(func(c *config.Config) {
		c.Workspaces = []config.SavedWorkspace{
			{Name: "alpha", Path: rootA},
			{Name: "beta", Path: rootB},
		}
		c.ClientTokens = []config.ClientToken{
			{Label: "Gemini A", Token: tokA},
			{Label: "Gemini B", Token: tokB},
		}
	}); err != nil {
		t.Fatal(err)
	}

	srv, err := New(Config{
		Root:    rootA,
		Addr:    "127.0.0.1:0",
		Version: "test",
		Token:   testToken,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})
	base := srv.BaseURL()

	// Both connectors go through OAuth consent with their own client token.
	oauthA := oauthAuthorize(t, base, tokA, "http://127.0.0.1:9991/callback")
	oauthB := oauthAuthorize(t, base, tokB, "http://127.0.0.1:9992/callback")
	clientA := connectTestClient(t, base, oauthA.accessToken)
	clientB := connectTestClient(t, base, oauthB.accessToken)

	callToolText(t, clientB, "switch_workspace", map[string]any{"name": "beta"})
	gotA := callToolText(t, clientA, "read_file", map[string]any{"path": "alpha.txt"})
	gotB := callToolText(t, clientB, "read_file", map[string]any{"path": "beta.txt"})
	if !strings.Contains(gotA, "marker-alpha") || !strings.Contains(gotB, "marker-beta") {
		t.Fatalf("separate workspaces after OAuth consent: A=%q B=%q", gotA, gotB)
	}

	resA, err := clientA.CallTool(context.Background(), &mcp.CallToolParams{Name: "read_file", Arguments: map[string]any{"path": "beta.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	if !resA.IsError {
		t.Errorf("OAuth client A could read client B's workspace file")
	}
	resB, err := clientB.CallTool(context.Background(), &mcp.CallToolParams{Name: "read_file", Arguments: map[string]any{"path": "alpha.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	if !resB.IsError {
		t.Errorf("OAuth client B could read client A's workspace file")
	}

	// OAuth grants approved with different client tokens must surface as two
	// distinct active sessions in the Web UI.
	sessions := activeSessionsHTTP(t, base)
	if len(sessions) != 2 || sessions["alpha"].Root == "" || sessions["beta"].Root == "" {
		t.Fatalf("expected two OAuth active sessions, got %+v", sessions)
	}
	if sessions["alpha"].Label != "Gemini A" || sessions["beta"].Label != "Gemini B" {
		t.Errorf("OAuth active session labels wrong: %+v", sessions)
	}
	infoA := callToolText(t, clientA, "session_info", map[string]any{})
	if !strings.Contains(infoA, "(Gemini A)") || !strings.Contains(infoA, "workspace: alpha") {
		t.Errorf("OAuth client A session_info = %q", infoA)
	}
	infoB := callToolText(t, clientB, "session_info", map[string]any{})
	if !strings.Contains(infoB, "(Gemini B)") || !strings.Contains(infoB, "workspace: beta") {
		t.Errorf("OAuth client B session_info = %q", infoB)
	}

	// Refreshing the OAuth access token must keep the workspace binding.
	refreshedB := oauthRefresh(t, base, oauthB.clientID, oauthB.refreshToken)
	clientBRefreshed := connectTestClient(t, base, refreshedB)
	gotB2 := callToolText(t, clientBRefreshed, "read_file", map[string]any{"path": "beta.txt"})
	if !strings.Contains(gotB2, "marker-beta") {
		t.Errorf("refreshed OAuth client B lost its workspace: %q", gotB2)
	}
}

func TestOAuthConsentSeesClientTokensAddedAtRuntime(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	config.SetBackend(nil)
	t.Cleanup(func() { config.SetBackend(nil) })

	const adminPassword = "admin-password-test"
	adminHash, err := auth.HashPassword(adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	if err := config.Update(func(c *config.Config) {
		c.AdminPasswordHash = adminHash
	}); err != nil {
		t.Fatal(err)
	}

	srv, err := New(Config{
		Root:              t.TempDir(),
		Addr:              "127.0.0.1:0",
		Version:           "test",
		Token:             testToken,
		AdminPasswordHash: adminHash,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})
	base := srv.BaseURL()

	// Add a client token after the server started (as Web UI Settings does).
	// The next /oauth/authorize request must see it and require token entry.
	if err := config.Update(func(c *config.Config) {
		c.ClientTokens = []config.ClientToken{{Label: "Runtime", Token: "runtime-client-token-0123456789"}}
	}); err != nil {
		t.Fatal(err)
	}

	redirectURI := "http://127.0.0.1:9993/callback"
	regBody := fmt.Sprintf(`{"client_name":"Runtime test","redirect_uris":[%q]}`, redirectURI)
	res, err := http.Post(base+"/oauth/register", "application/json", strings.NewReader(regBody))
	if err != nil {
		t.Fatal(err)
	}
	regBytes, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("register: %d: %s", res.StatusCode, regBytes)
	}
	var reg map[string]any
	if err := json.Unmarshal(regBytes, &reg); err != nil {
		t.Fatal(err)
	}
	oidcClientID, _ := reg["client_id"].(string)

	// Sign in to the Web UI to get a session cookie.
	noRedirect := &http.Client{
		Timeout: 15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	loginForm := url.Values{"token": {adminPassword}}
	res, err = noRedirect.PostForm(base+"/login", loginForm)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	var cookie *http.Cookie
	for _, c := range res.Cookies() {
		if c.Name == "ngodingmcp_session" {
			cookie = c
		}
	}
	if cookie == nil {
		t.Fatal("login did not set a session cookie")
	}

	verifier := base64.RawURLEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef0123456789abcdef"))
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{}
	q.Set("client_id", oidcClientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("response_type", "code")
	q.Set("code_challenge", base64.RawURLEncoding.EncodeToString(sum[:]))
	q.Set("code_challenge_method", "S256")
	q.Set("scope", "mcp")
	q.Set("resource", base+"/mcp")
	req, err := http.NewRequest(http.MethodGet, base+"/oauth/authorize?"+q.Encode(), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(cookie)
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	bodyBytes, _ := io.ReadAll(res.Body)
	res.Body.Close()
	body := string(bodyBytes)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("authorize GET: %d: %s", res.StatusCode, body)
	}
	if !strings.Contains(body, "Enter a server or client token") || strings.Contains(body, "Leave the token blank") {
		t.Fatalf("consent page did not force token entry after runtime client token addition:\n%s", body)
	}
}
