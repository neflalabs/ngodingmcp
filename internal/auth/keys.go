package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// APIKeyPrefix is the required prefix for generated API keys.
const APIKeyPrefix = "ngm_"

// APIKey stores metadata and the SHA-256 hash of a key. The raw secret is
// never persisted.
type APIKey struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Prefix    string     `json:"prefix"`
	Hash      string     `json:"hash"`
	Scopes    []Scope    `json:"scopes"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
}

// KeyStore manages API keys persisted as 0600 JSON.
type KeyStore struct {
	mu       sync.RWMutex
	path     string
	keys     []APIKey
	modTime  time.Time
	size     int64
	lastStat time.Time
	statTTL  time.Duration
	sink     KeySink
}

type keysFile struct {
	Keys []APIKey `json:"keys"`
}

// DefaultKeysPath returns ~/.config/ngodingmcp/keys.json.
func DefaultKeysPath() (string, error) {
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cfgDir, "ngodingmcp", "keys.json"), nil
}

// NewKeyStore opens or initializes an API key store at path. If path is empty,
// the store operates in-memory only.
func NewKeyStore(path string) (*KeyStore, error) {
	ks := &KeyStore{path: path}
	if path != "" {
		if err := ks.load(); err != nil {
			return nil, err
		}
	}
	return ks, nil
}

func (ks *KeyStore) load() error {
	now := time.Now()
	info, err := os.Stat(ks.path)
	if errors.Is(err, os.ErrNotExist) {
		ks.keys = nil
		ks.modTime = time.Time{}
		ks.size = 0
		ks.lastStat = now
		return nil
	}
	if err != nil {
		return err
	}
	data, err := os.ReadFile(ks.path)
	if errors.Is(err, os.ErrNotExist) {
		ks.lastStat = now
		return nil
	}
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		ks.keys = nil
		ks.modTime = info.ModTime()
		ks.size = info.Size()
		ks.lastStat = now
		return nil
	}
	var kf keysFile
	if err := json.Unmarshal(data, &kf); err != nil {
		return fmt.Errorf("parse keys file: %w", err)
	}
	ks.keys = kf.Keys
	ks.modTime = info.ModTime()
	ks.size = info.Size()
	ks.lastStat = now
	return nil
}

// maybeReload reloads keys.json if its mtime, size, or existence changed on
// disk, and clears in-memory keys when the file was deleted so revoked keys do
// not stay valid.
func (ks *KeyStore) maybeReload() {
	ks.mu.Lock()
	defer ks.mu.Unlock()
	ks.maybeReloadLocked()
}

// maybeReloadLocked reloads keys.json if its mtime, size, or existence changed
// on disk. Caller must hold ks.mu.
func (ks *KeyStore) maybeReloadLocked() {
	if ks.path == "" {
		return
	}
	ttl := ks.statTTL
	now := time.Now()
	if ttl > 0 && !ks.lastStat.IsZero() && now.Sub(ks.lastStat) < ttl {
		return
	}
	ks.lastStat = now
	info, err := os.Stat(ks.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if ks.modTime != (time.Time{}) || ks.size != 0 || len(ks.keys) > 0 {
				ks.keys = nil
				ks.modTime = time.Time{}
				ks.size = 0
			}
		}
		return
	}
	if info.ModTime().Equal(ks.modTime) && info.Size() == ks.size {
		return
	}
	if err := ks.load(); err != nil {
		slog.Default().Warn("reload api keys failed", "path", ks.path, "err", err)
	}
}

func (ks *KeyStore) saveLocked() error {
	if ks.path == "" {
		return nil
	}
	dir := filepath.Dir(ks.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(keysFile{Keys: ks.keys}, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmpFile, err := os.CreateTemp(dir, ".keys-*.tmp")
	if err != nil {
		return err
	}
	tmp := tmpFile.Name()
	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, ks.path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if info, err := os.Stat(ks.path); err == nil {
		ks.modTime = info.ModTime()
		ks.size = info.Size()
		ks.lastStat = time.Now()
	}
	return nil
}

func hashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// Create mints a new API key with the given name, scopes, and optional TTL
// (0 means no expiration). It returns the raw secret once; only its SHA-256
// hash is stored.
func (ks *KeyStore) Create(name string, scopes []Scope, ttl time.Duration) (string, APIKey, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", APIKey{}, errors.New("key name is required")
	}
	if len(scopes) == 0 {
		scopes = []Scope{ScopeRead}
	}
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", APIKey{}, err
	}
	secret := APIKeyPrefix + hex.EncodeToString(raw[:])
	var idBytes [6]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		return "", APIKey{}, err
	}
	now := time.Now().UTC()
	var exp *time.Time
	if ttl != 0 {
		t := now.Add(ttl)
		exp = &t
	}
	rec := APIKey{
		ID:        hex.EncodeToString(idBytes[:]),
		Name:      name,
		Prefix:    secret[:12],
		Hash:      hashSecret(secret),
		Scopes:    append([]Scope(nil), scopes...),
		CreatedAt: now,
		ExpiresAt: exp,
	}

	ks.mu.Lock()
	sink := ks.sink
	ks.mu.Unlock()
	if sink != nil {
		if err := sink.Insert(rec); err != nil {
			return "", APIKey{}, err
		}
		return secret, rec, nil
	}

	ks.mu.Lock()
	defer ks.mu.Unlock()
	ks.maybeReloadLocked()
	ks.keys = append(ks.keys, rec)
	if err := ks.saveLocked(); err != nil {
		ks.keys = ks.keys[:len(ks.keys)-1]
		return "", APIKey{}, err
	}
	return secret, rec, nil
}

// List returns a snapshot of all stored API key records (hashes omitted).
func (ks *KeyStore) List() []APIKey {
	ks.mu.RLock()
	sink := ks.sink
	ks.mu.RUnlock()
	if sink != nil {
		keys, err := sink.List()
		if err != nil {
			slog.Default().Warn("list api keys from store failed", "err", err)
			return nil
		}
		for i := range keys {
			keys[i].Hash = ""
		}
		return keys
	}

	ks.maybeReload()
	ks.mu.RLock()
	defer ks.mu.RUnlock()
	out := make([]APIKey, len(ks.keys))
	for i, k := range ks.keys {
		k.Hash = ""
		out[i] = k
	}
	return out
}

// Revoke marks the key matching id or prefix as revoked.
func (ks *KeyStore) Revoke(idOrPrefix string) error {
	idOrPrefix = strings.TrimSpace(idOrPrefix)
	if idOrPrefix == "" {
		return errors.New("key id is required")
	}
	ks.mu.RLock()
	sink := ks.sink
	ks.mu.RUnlock()
	if sink != nil {
		return sink.Revoke(idOrPrefix)
	}

	ks.mu.Lock()
	defer ks.mu.Unlock()
	ks.maybeReloadLocked()
	now := time.Now().UTC()
	targetIdx := -1
	var prefixMatches []int
	for i := range ks.keys {
		if ks.keys[i].ID == idOrPrefix {
			targetIdx = i
			break
		}
		if ks.keys[i].Prefix == idOrPrefix {
			prefixMatches = append(prefixMatches, i)
		}
	}
	if targetIdx == -1 {
		if len(prefixMatches) > 1 {
			return fmt.Errorf("api key prefix %q is ambiguous (%d matches); use full key ID", idOrPrefix, len(prefixMatches))
		}
		if len(prefixMatches) == 1 {
			targetIdx = prefixMatches[0]
		}
	}
	if targetIdx == -1 {
		return fmt.Errorf("api key %q not found", idOrPrefix)
	}
	if ks.keys[targetIdx].RevokedAt != nil {
		return nil
	}
	prev := ks.keys[targetIdx].RevokedAt
	ks.keys[targetIdx].RevokedAt = &now
	if err := ks.saveLocked(); err != nil {
		ks.keys[targetIdx].RevokedAt = prev
		return err
	}
	return nil
}

// Authenticate validates secret and returns its Principal if active.
func (ks *KeyStore) Authenticate(secret string) (Principal, bool) {
	if !strings.HasPrefix(secret, APIKeyPrefix) {
		return Principal{}, false
	}
	gotHash := hashSecret(secret)
	now := time.Now().UTC()

	ks.mu.RLock()
	sink := ks.sink
	ks.mu.RUnlock()
	var keys []APIKey
	if sink != nil {
		loaded, err := sink.List()
		if err != nil {
			slog.Default().Warn("authenticate api key store read failed", "err", err)
			return Principal{}, false
		}
		keys = loaded
	} else {
		ks.maybeReload()
		ks.mu.RLock()
		defer ks.mu.RUnlock()
		keys = ks.keys
	}
	for _, k := range keys {
		if subtle.ConstantTimeCompare([]byte(gotHash), []byte(k.Hash)) != 1 {
			continue
		}
		if k.RevokedAt != nil {
			return Principal{}, false
		}
		if k.ExpiresAt != nil && !now.Before(*k.ExpiresAt) {
			return Principal{}, false
		}
		return Principal{
			ID:     "key:" + k.ID,
			Name:   k.Name,
			Method: "api_key",
			Scopes: ScopesMap(k.Scopes),
		}, true
	}
	return Principal{}, false
}
