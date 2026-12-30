package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/handoff"
	"ngodingmcp/internal/workspace"
)

func TestHandoffEndpoints(t *testing.T) {
	dir := t.TempDir()
	ws, err := workspace.New(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	store := handoff.NewStore(t.TempDir())

	u := New(ws, nil, "test")
	u.SetHandoff(store)
	api := u.API()

	// Empty GET
	req := httptest.NewRequest(http.MethodGet, "/handoff", nil)
	rec := httptest.NewRecorder()
	api.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET empty status=%d body=%s", rec.Code, rec.Body.String())
	}
	var emptyResp struct {
		Enabled bool                  `json:"enabled"`
		Exists  bool                  `json:"exists"`
		Notes   []handoff.HandoffNote `json:"notes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &emptyResp); err != nil {
		t.Fatal(err)
	}
	if !emptyResp.Enabled || emptyResp.Exists || len(emptyResp.Notes) != 0 {
		t.Fatalf("unexpected empty resp: %+v", emptyResp)
	}

	// Save a note directly into the store
	canon := handoffCanonicalRoot(ws.Root())
	_, err = store.Save(canon, handoff.HandoffNote{
		Slot:       "tok-abc123",
		FromClient: "gemini",
		Status:     handoff.StatusInProgress,
		Summary:    "Wired Web UI handoff API",
		NextSteps:  []string{"Add compact panel"},
	}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Populated GET must return note and never leak host dir path
	req = httptest.NewRequest(http.MethodGet, "/handoff", nil)
	rec = httptest.NewRecorder()
	api.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET populated status=%d body=%s", rec.Code, rec.Body.String())
	}
	var getResp struct {
		Exists    bool                  `json:"exists"`
		Workspace string                `json:"workspace"`
		Active    *handoff.HandoffNote  `json:"active"`
		Notes     []handoff.HandoffNote `json:"notes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &getResp); err != nil {
		t.Fatal(err)
	}
	if !getResp.Exists || getResp.Active == nil || getResp.Active.Summary != "Wired Web UI handoff API" {
		t.Fatalf("unexpected populated resp: %+v", getResp)
	}
	if getResp.Workspace != filepath.Base(canon) {
		t.Fatalf("workspace=%q want base %q (must not leak full path)", getResp.Workspace, filepath.Base(canon))
	}

	// Save a second slot and test per-slot DELETE (?slot=...) preserves the other slot.
	if _, err = store.Save(canon, handoff.HandoffNote{
		Slot:       "slot-b",
		FromClient: "maya",
		Status:     handoff.StatusInProgress,
		Summary:    "Second slot",
	}, nil, nil); err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodDelete, "/handoff?slot=tok-abc123", nil)
	rec = httptest.NewRecorder()
	api.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE slot status=%d body=%s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/handoff", nil)
	rec = httptest.NewRecorder()
	api.ServeHTTP(rec, req)
	if err := json.Unmarshal(rec.Body.Bytes(), &getResp); err != nil {
		t.Fatal(err)
	}
	if len(getResp.Notes) != 1 || getResp.Notes[0].Slot != "slot-b" {
		t.Fatalf("expected slot-b to survive per-slot DELETE, got %+v", getResp.Notes)
	}

	// PATCH /handoff?slot=... marks slot-b as done
	req = httptest.NewRequest(http.MethodPatch, "/handoff?slot=slot-b", nil)
	rec = httptest.NewRecorder()
	api.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH slot status=%d body=%s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/handoff", nil)
	rec = httptest.NewRecorder()
	api.ServeHTTP(rec, req)
	if err := json.Unmarshal(rec.Body.Bytes(), &getResp); err != nil {
		t.Fatal(err)
	}
	if len(getResp.Notes) != 1 || getResp.Notes[0].Status != handoff.StatusDone {
		t.Fatalf("expected slot-b marked done, got %+v", getResp.Notes)
	}

	// DELETE without slot clears all notes
	req = httptest.NewRequest(http.MethodDelete, "/handoff", nil)
	rec = httptest.NewRecorder()
	api.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE status=%d body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/handoff", nil)
	rec = httptest.NewRecorder()
	api.ServeHTTP(rec, req)
	if err := json.Unmarshal(rec.Body.Bytes(), &emptyResp); err != nil {
		t.Fatal(err)
	}
	if emptyResp.Exists || len(emptyResp.Notes) != 0 {
		t.Fatalf("expected cleared handoff store, got %+v", emptyResp)
	}
}

func TestHandoffResolvesClientTokenAliasFromShortSession(t *testing.T) {
	dir := t.TempDir()
	ws, err := workspace.New(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	authn := auth.New("main-secret", "")
	authn.SetClientTokens([]auth.ClientToken{
		{Label: "mayaAi", Token: "secret-maya-token"},
	})
	tokID, _, ok := authn.MatchToken("secret-maya-token")
	if !ok {
		t.Fatal("expected MatchToken ok=true")
	}
	shortID := tokID[:8] // matches mcpserver.ShortSessionID format ("tok-xxxx")

	store := handoff.NewStore(t.TempDir())
	canon := handoffCanonicalRoot(ws.Root())
	if _, err := store.Save(canon, handoff.HandoffNote{
		Slot:       "task-1",
		FromClient: "ngodingmcp-user (" + shortID + ")",
		Status:     handoff.StatusInProgress,
		Summary:    "Old note with generic oauth subject",
	}, nil, nil); err != nil {
		t.Fatal(err)
	}

	u := New(ws, authn, "test")
	u.SetHandoff(store)
	rec := httptest.NewRecorder()
	u.API().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/handoff", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /handoff status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Notes []handoff.HandoffNote `json:"notes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	want := "mayaAi (" + shortID + ")"
	if len(resp.Notes) != 1 || resp.Notes[0].FromClient != want {
		t.Fatalf("from_client = %q, want %q", resp.Notes[0].FromClient, want)
	}
}
