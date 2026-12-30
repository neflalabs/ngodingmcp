package config

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// OnboardingPINFileName stores the temporary 6-digit pairing PIN next to
	// config.json and env so CLI (`-d --lan`) and the running server stay in sync.
	OnboardingPINFileName = "onboarding_pin"

	// OnboardingPINTTL bounds how long a generated pairing PIN remains valid.
	OnboardingPINTTL = 30 * time.Minute
)

type onboardingPINRecord struct {
	PIN       string `json:"pin"`
	ExpiresAt int64  `json:"expiresAt"`
}

// OnboardingPINPath returns the default onboarding pairing PIN file path next
// to config.json.
func OnboardingPINPath() (string, error) {
	p, err := Path()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(p), OnboardingPINFileName), nil
}

// IsValidOnboardingPIN reports whether s is exactly 6 ASCII digits.
func IsValidOnboardingPIN(s string) bool {
	if len(s) != 6 {
		return false
	}
	for i := 0; i < 6; i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// GenerateOnboardingPIN creates a fresh cryptographically random 6-digit PIN
// and writes it atomically (mode 0600) into dir/onboarding_pin.
func GenerateOnboardingPIN(dir string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		return "", errors.New("config directory is empty")
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	pin := fmt.Sprintf("%06d", n.Int64())
	rec := onboardingPINRecord{
		PIN:       pin,
		ExpiresAt: time.Now().Add(OnboardingPINTTL).Unix(),
	}
	data, err := json.Marshal(rec)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	target := filepath.Join(dir, OnboardingPINFileName)
	tmp, err := os.CreateTemp(dir, ".ngodingmcp-pin-*.tmp")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return "", err
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		cleanup()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return "", err
	}
	if err := os.Rename(tmpName, target); err != nil {
		_ = os.Remove(tmpName)
		return "", err
	}
	return pin, nil
}

// LoadOnboardingPIN reads dir/onboarding_pin if it exists, is well-formed, and
// has not expired.
func LoadOnboardingPIN(dir string) (string, time.Time, bool) {
	if strings.TrimSpace(dir) == "" {
		return "", time.Time{}, false
	}
	data, err := os.ReadFile(filepath.Join(dir, OnboardingPINFileName))
	if err != nil {
		return "", time.Time{}, false
	}
	var rec onboardingPINRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return "", time.Time{}, false
	}
	if !IsValidOnboardingPIN(rec.PIN) {
		return "", time.Time{}, false
	}
	exp := time.Unix(rec.ExpiresAt, 0)
	if time.Now().After(exp) {
		return "", time.Time{}, false
	}
	return rec.PIN, exp, true
}

// HasValidOnboardingPIN reports whether a non-expired 6-digit pairing PIN is
// currently stored in dir.
func HasValidOnboardingPIN(dir string) bool {
	_, _, ok := LoadOnboardingPIN(dir)
	return ok
}

// ClearOnboardingPIN removes dir/onboarding_pin if present.
func ClearOnboardingPIN(dir string) {
	if strings.TrimSpace(dir) == "" {
		return
	}
	_ = os.Remove(filepath.Join(dir, OnboardingPINFileName))
}
