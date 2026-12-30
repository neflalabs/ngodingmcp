package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestKeyStoreLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keys.json")
	ks, err := NewKeyStore(path)
	if err != nil {
		t.Fatalf("NewKeyStore: %v", err)
	}

	secret, rec, err := ks.Create("ci-read", []Scope{ScopeRead}, time.Hour)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !strings.HasPrefix(secret, APIKeyPrefix) {
		t.Fatalf("secret %q missing prefix %q", secret, APIKeyPrefix)
	}
	if rec.Hash == "" || rec.Hash == secret {
		t.Fatalf("unexpected hash: %q", rec.Hash)
	}

	// Verify secret is never stored in plaintext on disk.
	rawDisk, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if strings.Contains(string(rawDisk), secret) {
		t.Fatal("plaintext secret found in keys.json")
	}

	// Reload from disk and authenticate.
	ks2, err := NewKeyStore(path)
	if err != nil {
		t.Fatalf("reload NewKeyStore: %v", err)
	}
	p, ok := ks2.Authenticate(secret)
	if !ok {
		t.Fatal("Authenticate failed for valid key")
	}
	if p.ID != "key:"+rec.ID || p.Method != "api_key" {
		t.Fatalf("unexpected principal: %+v", p)
	}
	if !p.Has(ScopeRead) || p.Has(ScopeWrite) {
		t.Fatalf("unexpected scopes: %+v", p.Scopes)
	}

	// Revoke and verify rejection.
	if err := ks2.Revoke(rec.ID); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if _, ok := ks2.Authenticate(secret); ok {
		t.Fatal("revoked key should not authenticate")
	}
}

func TestKeyStoreExpired(t *testing.T) {
	ks, err := NewKeyStore("")
	if err != nil {
		t.Fatalf("NewKeyStore: %v", err)
	}
	secret, _, err := ks.Create("short", []Scope{ScopeRead}, -time.Second)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, ok := ks.Authenticate(secret); ok {
		t.Fatal("expired key should not authenticate")
	}
}

func TestAuthenticatorPrincipalAndUIReadOnly(t *testing.T) {
	ks, err := NewKeyStore("")
	if err != nil {
		t.Fatal(err)
	}
	secret, _, err := ks.Create("reader", []Scope{ScopeRead}, 0)
	if err != nil {
		t.Fatal(err)
	}
	a := New("main-secret", "ngm_sess")
	a.SetKeyStore(ks)
	a.SetUIReadOnly(true)

	// API key via Machine middleware attaches read-only principal.
	var got Principal
	handler := a.Machine(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := PrincipalFrom(r.Context())
		if !ok {
			t.Fatal("missing principal in context")
		}
		got = p
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+secret)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !got.Has(ScopeRead) || got.Has(ScopeWrite) {
		t.Fatalf("unexpected api key scopes: %+v", got.Scopes)
	}

	// UI session with uiReadOnly=true gets read-only principal.
	sid, err := a.StartSession()
	if err != nil {
		t.Fatal(err)
	}
	var uiGot Principal
	apiHandler := a.API(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := PrincipalFrom(r.Context())
		uiGot = p
	}))
	uiReq := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	uiReq.AddCookie(&http.Cookie{Name: "ngm_sess", Value: sid})
	uiRec := httptest.NewRecorder()
	apiHandler.ServeHTTP(uiRec, uiReq)
	if !uiGot.Has(ScopeRead) || uiGot.Has(ScopeWrite) {
		t.Fatalf("uiReadOnly principal should only have read scope: %+v", uiGot.Scopes)
	}
	_ = context.Background()
}

func TestKeyStoreStatTTLCachesReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keys.json")
	ks, err := NewKeyStore(path)
	if err != nil {
		t.Fatalf("NewKeyStore: %v", err)
	}
	ks.statTTL = 150 * time.Millisecond
	secret, _, err := ks.Create("cached", []Scope{ScopeRead}, time.Hour)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	// Remove the file behind KeyStore's back; within TTL it stays cached.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, ok := ks.Authenticate(secret); !ok {
		t.Fatal("expected key to remain valid within statTTL window")
	}

	// After TTL elapses, removal is observed and key is invalidated.
	time.Sleep(180 * time.Millisecond)
	if _, ok := ks.Authenticate(secret); ok {
		t.Fatal("expected key to be invalidated after statTTL elapsed")
	}
}
