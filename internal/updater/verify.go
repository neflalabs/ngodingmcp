package updater

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

// MaxDownloadBytes caps the downloaded binary size (64 MiB).
// The current linux/amd64 binary is ~16 MiB, so 64 MiB leaves headroom
// without risking unbounded disk usage.
const MaxDownloadBytes int64 = 64 << 20

const (
	// MaxChecksumsBytes caps checksums.txt and signature downloads.
	MaxChecksumsBytes int64 = 1 << 20
	// MaxManifestBytes caps latest.json and latest.json.sig downloads.
	MaxManifestBytes int64 = 256 << 10
	// MaxAtomBytes caps the releases Atom feed download.
	MaxAtomBytes int64 = 2 << 20
	// ChecksumsAsset is the checksum manifest uploaded by release.yml.
	ChecksumsAsset = "checksums.txt"
	// SignatureAsset is the detached Ed25519 signature over checksums.txt.
	SignatureAsset = "checksums.txt.sig"
	// ManifestAsset is the signed release metadata uploaded by release.yml.
	ManifestAsset = "latest.json"
	// ManifestSignatureAsset is the detached Ed25519 signature over latest.json.
	ManifestSignatureAsset = "latest.json.sig"
	// ManifestSchema is the only supported latest.json schema version.
	ManifestSchema = 1
)

var (
	ErrChecksum         = errors.New("sha256 checksum mismatch; binary was not replaced")
	ErrSignature        = errors.New("ed25519 signature verification failed; binary was not replaced")
	ErrMissingChecksum  = errors.New("asset checksum not found in checksums.txt")
	ErrMissingSignature = errors.New("release is missing checksums.txt.sig")
	ErrNoPublicKey      = errors.New("release signing public key is not configured in this build")
	ErrTooLarge         = errors.New("downloaded file exceeds size limit")
	ErrManifestInvalid  = errors.New("release manifest is invalid")
)

var sha256HexRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ParseChecksums parses standard `sha256sum` output ("<hash>  <filename>").
// Binary-mode markers ("*") before filenames are stripped.
func ParseChecksums(data []byte) map[string]string {
	out := make(map[string]string)
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		hash := strings.ToLower(fields[0])
		if !sha256HexRE.MatchString(hash) {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		out[name] = hash
	}
	return out
}

// DecodePublicKey parses a base64-encoded Ed25519 public key.
func DecodePublicKey(b64 string) (ed25519.PublicKey, error) {
	s := strings.TrimSpace(b64)
	if s == "" {
		return nil, ErrNoPublicKey
	}
	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("decode public key: %w", err)
	}
	if len(raw) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("invalid ed25519 public key length: %d", len(raw))
	}
	return ed25519.PublicKey(raw), nil
}

// VerifySignature verifies an Ed25519 signature over data.
// sig may be either raw 64 bytes or standard base64 text.
func VerifySignature(data, sig []byte, pubKey ed25519.PublicKey) error {
	if len(pubKey) != ed25519.PublicKeySize {
		return ErrNoPublicKey
	}
	rawSig := sig
	if len(rawSig) != ed25519.SignatureSize {
		trimmed := strings.TrimSpace(string(sig))
		decoded, err := base64.StdEncoding.DecodeString(trimmed)
		if err != nil || len(decoded) != ed25519.SignatureSize {
			return ErrSignature
		}
		rawSig = decoded
	}
	if !ed25519.Verify(pubKey, data, rawSig) {
		return ErrSignature
	}
	return nil
}

// VerifyFileSHA256 computes the SHA-256 digest of path and compares it with expectedHex.
func VerifyFileSHA256(path, expectedHex string) error {
	expected := strings.ToLower(strings.TrimSpace(expectedHex))
	if !sha256HexRE.MatchString(expected) {
		return ErrChecksum
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if got != expected {
		return fmt.Errorf("%w (got %s, want %s)", ErrChecksum, got[:12], expected[:12])
	}
	return nil
}
