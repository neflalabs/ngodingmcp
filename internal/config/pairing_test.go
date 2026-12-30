package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOnboardingPINLifecycle(t *testing.T) {
	dir := t.TempDir()

	if HasValidOnboardingPIN(dir) {
		t.Fatal("expected no PIN before generation")
	}

	pin, err := GenerateOnboardingPIN(dir)
	if err != nil {
		t.Fatalf("GenerateOnboardingPIN: %v", err)
	}
	if !IsValidOnboardingPIN(pin) {
		t.Fatalf("generated PIN %q is not 6 digits", pin)
	}

	info, err := os.Stat(filepath.Join(dir, OnboardingPINFileName))
	if err != nil {
		t.Fatalf("stat PIN file: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("PIN file mode = %o, want 0600", info.Mode().Perm())
	}

	got, exp, ok := LoadOnboardingPIN(dir)
	if !ok || got != pin || time.Until(exp) <= 0 {
		t.Fatalf("LoadOnboardingPIN = (%q, %v, %v), want (%q, future, true)", got, exp, ok, pin)
	}
	if !HasValidOnboardingPIN(dir) {
		t.Fatal("expected HasValidOnboardingPIN == true")
	}

	// Expired record must be rejected.
	expired, _ := json.Marshal(onboardingPINRecord{
		PIN:       "123456",
		ExpiresAt: time.Now().Add(-time.Minute).Unix(),
	})
	if err := os.WriteFile(filepath.Join(dir, OnboardingPINFileName), expired, 0o600); err != nil {
		t.Fatal(err)
	}
	if HasValidOnboardingPIN(dir) {
		t.Fatal("expected expired PIN to be invalid")
	}

	// Clear removes the file.
	ClearOnboardingPIN(dir)
	if _, err := os.Stat(filepath.Join(dir, OnboardingPINFileName)); !os.IsNotExist(err) {
		t.Fatalf("expected PIN file removed, err=%v", err)
	}
}
