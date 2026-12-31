package auth

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// DefaultPBKDF2Iter matches the OWASP PBKDF2-HMAC-SHA256 floor (600,000).
	DefaultPBKDF2Iter = 600_000
	minPBKDF2Iter     = 100_000
	maxPBKDF2Iter     = 2_000_000

	passwordSaltLen = 16
	passwordKeyLen  = 32

	// MinPasswordRunes and MaxPasswordRunes bound human admin passwords in UTF-8
	// runes. Leading, trailing, and internal spaces are preserved verbatim.
	MinPasswordRunes = 12
	MaxPasswordRunes = 128

	passwordHashAlgo = "pbkdf2-sha256"
)

var (
	errInvalidUTF8 = errors.New("password must be valid UTF-8")
	errPasswordLen = fmt.Errorf("password must be between %d and %d characters", MinPasswordRunes, MaxPasswordRunes)

	// Bound concurrent PBKDF2 derivations so parallel login bursts cannot
	// saturate CPU/memory on small hosts.
	passwordVerifySem = make(chan struct{}, max(1, min(4, runtime.GOMAXPROCS(0))))
)

// ValidatePassword checks that plain is valid UTF-8 between MinPasswordRunes
// and MaxPasswordRunes without trimming whitespace.
func ValidatePassword(plain string) error {
	if !utf8.ValidString(plain) {
		return errInvalidUTF8
	}
	n := utf8.RuneCountInString(plain)
	if n < MinPasswordRunes || n > MaxPasswordRunes {
		return errPasswordLen
	}
	return nil
}

// HashPassword validates plain and returns a versioned PBKDF2-HMAC-SHA256 hash
// encoded as $pbkdf2-sha256$i=<iter>$<salt>$<key>.
func HashPassword(plain string) (string, error) {
	if err := ValidatePassword(plain); err != nil {
		return "", err
	}
	return hashPasswordWithIter(plain, DefaultPBKDF2Iter)
}

func hashPasswordWithIter(plain string, iter int) (string, error) {
	if iter < minPBKDF2Iter || iter > maxPBKDF2Iter {
		return "", fmt.Errorf("pbkdf2 iterations %d out of range [%d, %d]", iter, minPBKDF2Iter, maxPBKDF2Iter)
	}
	salt := make([]byte, passwordSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate password salt: %w", err)
	}
	passwordVerifySem <- struct{}{}
	key, err := pbkdf2.Key(sha256.New, plain, salt, iter, passwordKeyLen)
	<-passwordVerifySem
	if err != nil {
		return "", fmt.Errorf("derive password key: %w", err)
	}
	return fmt.Sprintf("$%s$i=%d$%s$%s",
		passwordHashAlgo,
		iter,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key),
	), nil
}

func parsePasswordHash(encoded string) (iter int, salt, key []byte, ok bool) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 5 || parts[0] != "" || parts[1] != passwordHashAlgo {
		return 0, nil, nil, false
	}
	if !strings.HasPrefix(parts[2], "i=") {
		return 0, nil, nil, false
	}
	n, err := strconv.Atoi(strings.TrimPrefix(parts[2], "i="))
	if err != nil || n < minPBKDF2Iter || n > maxPBKDF2Iter {
		return 0, nil, nil, false
	}
	salt, err = base64.RawStdEncoding.DecodeString(parts[3])
	if err != nil || len(salt) != passwordSaltLen {
		return 0, nil, nil, false
	}
	key, err = base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(key) != passwordKeyLen {
		return 0, nil, nil, false
	}
	return n, salt, key, true
}

// VerifyPassword compares plain against a versioned PBKDF2-HMAC-SHA256 hash
// using constant-time comparison and bounded concurrency.
func VerifyPassword(hash, plain string) bool {
	if plain == "" {
		return false
	}
	iter, salt, expected, ok := parsePasswordHash(hash)
	if !ok {
		return false
	}
	passwordVerifySem <- struct{}{}
	derived, err := pbkdf2.Key(sha256.New, plain, salt, iter, len(expected))
	<-passwordVerifySem
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(derived, expected) == 1
}

// NeedsRehash reports whether hash is malformed or uses fewer iterations than
// DefaultPBKDF2Iter.
func NeedsRehash(hash string) bool {
	iter, _, _, ok := parsePasswordHash(hash)
	if !ok {
		return true
	}
	return iter < DefaultPBKDF2Iter
}
