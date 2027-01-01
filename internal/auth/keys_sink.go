package auth

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

// KeySink persists API keys in a database backend (e.g. SQLite api_keys).
// Raw ngm_* secrets are never passed to KeySink.
type KeySink interface {
	Insert(rec APIKey) error
	List() ([]APIKey, error)
	Revoke(idOrPrefix string) error
}

// NewKeyStoreWithSink returns a KeyStore backed synchronously by sink.
func NewKeyStoreWithSink(sink KeySink) *KeyStore {
	return &KeyStore{sink: sink}
}

// EnableSink switches ks to persist and validate keys directly against sink
// instead of reading or writing keys.json.
func (ks *KeyStore) EnableSink(sink KeySink) {
	ks.mu.Lock()
	ks.sink = sink
	ks.path = ""
	ks.mu.Unlock()
}

// HasSink reports whether ks is backed by a database KeySink.
func (ks *KeyStore) HasSink() bool {
	ks.mu.RLock()
	defer ks.mu.RUnlock()
	return ks.sink != nil
}

// LoadLegacyKeysFile reads API key entries from a legacy keys.json file.
// Source files are never deleted so downgrade/rollback remains safe.
func LoadLegacyKeysFile(path string) ([]APIKey, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil, nil
	}
	var kf keysFile
	if err := json.Unmarshal(data, &kf); err != nil {
		return nil, fmt.Errorf("parse keys file: %w", err)
	}
	return kf.Keys, nil
}
