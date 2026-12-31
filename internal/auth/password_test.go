package auth

import (
	"strings"
	"sync"
	"testing"
)

func TestValidatePassword(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		wantErr bool
	}{
		{"too short", "short123456", true},
		{"exact min 12 ascii", "123456789012", false},
		{"passphrase with spaces", "kopi hitam 1", false},
		{"leading and trailing spaces count", "  abcdefgh  ", false},
		{"unicode 12 runes", "áéíóúáéíóúáé", false},
		{"exact max 128", strings.Repeat("a", 128), false},
		{"over max 129", strings.Repeat("a", 129), true},
		{"invalid utf8", string([]byte{0xff, 0xfe, 0xfd}) + "123456789012", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidatePassword(tc.input)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ValidatePassword(%q) err=%v wantErr=%v", tc.input, err, tc.wantErr)
			}
		})
	}
}

func TestHashAndVerifyPassword(t *testing.T) {
	plain := " kopi hitam pagi! "
	hash, err := HashPassword(plain)
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if !strings.HasPrefix(hash, "$pbkdf2-sha256$i=600000$") {
		t.Fatalf("unexpected hash format: %q", hash)
	}
	if !VerifyPassword(hash, plain) {
		t.Fatal("expected exact password match")
	}
	// Whitespace must NOT be trimmed.
	if VerifyPassword(hash, strings.TrimSpace(plain)) {
		t.Fatal("trimmed password must not match")
	}
	if VerifyPassword(hash, "wrong password here") {
		t.Fatal("wrong password must not match")
	}
	if VerifyPassword(hash, "") {
		t.Fatal("empty password must not match")
	}
	if NeedsRehash(hash) {
		t.Fatal("fresh default hash should not need rehash")
	}
}

func TestPasswordBoundsAndNeedsRehash(t *testing.T) {
	low, err := hashPasswordWithIter("passphrase 123", minPBKDF2Iter)
	if err != nil {
		t.Fatalf("hashPasswordWithIter: %v", err)
	}
	if !NeedsRehash(low) {
		t.Fatal("low-iteration hash should report NeedsRehash=true")
	}
	if !VerifyPassword(low, "passphrase 123") {
		t.Fatal("valid low-iteration hash should still verify")
	}

	if _, err := hashPasswordWithIter("passphrase 123", minPBKDF2Iter-1); err == nil {
		t.Fatal("expected error below minPBKDF2Iter")
	}
	if _, err := hashPasswordWithIter("passphrase 123", maxPBKDF2Iter+1); err == nil {
		t.Fatal("expected error above maxPBKDF2Iter")
	}

	badHashes := []string{
		"",
		"plaintext",
		"$argon2id$i=600000$AAAA$BBBB",
		"$pbkdf2-sha256$i=1$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		"$pbkdf2-sha256$i=99999999$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		"$pbkdf2-sha256$i=600000$short$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		"$pbkdf2-sha256$i=600000$AAAAAAAAAAAAAAAAAAAAAA$short",
	}
	for _, h := range badHashes {
		if VerifyPassword(h, "passphrase 123") {
			t.Fatalf("bad hash %q must not verify", h)
		}
		if !NeedsRehash(h) {
			t.Fatalf("bad hash %q should report NeedsRehash=true", h)
		}
	}
}

func TestVerifyPasswordConcurrent(t *testing.T) {
	h, err := hashPasswordWithIter("concurrent-pass-12", minPBKDF2Iter)
	if err != nil {
		t.Fatalf("hashPasswordWithIter: %v", err)
	}
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !VerifyPassword(h, "concurrent-pass-12") {
				t.Error("concurrent verify failed")
			}
		}()
	}
	wg.Wait()
}
