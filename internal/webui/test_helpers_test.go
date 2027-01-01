package webui

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"testing"
)

// mustHashPasswordForTest encodes a valid PBKDF2-HMAC-SHA256 hash using the
// minimum accepted iteration floor (100,000 instead of 600,000) so Web UI unit
// tests stay fast without modifying production auth defaults.
func mustHashPasswordForTest(t *testing.T, plain string) string {
	t.Helper()
	const testIter = 100_000
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		t.Fatalf("generate salt: %v", err)
	}
	key, err := pbkdf2.Key(sha256.New, plain, salt, testIter, 32)
	if err != nil {
		t.Fatalf("derive test password key: %v", err)
	}
	return fmt.Sprintf("$pbkdf2-sha256$i=%d$%s$%s",
		testIter,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key),
	)
}
