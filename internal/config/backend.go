package config

import "sync"

// Backend abstracts persistent storage for Config so the runtime can switch
// transparently from config.json to SQLite with zero dual-write.
type Backend interface {
	Load() (Config, error)
	Save(c Config) error
	Update(fn func(*Config)) error
}

var (
	backendMu sync.RWMutex
	backend   Backend
)

// SetBackend installs b as the active config storage backend. Passing nil
// restores the default config.json file backend.
func SetBackend(b Backend) {
	backendMu.Lock()
	backend = b
	backendMu.Unlock()
	readOnlyCache.mu.Lock()
	readOnlyCache.valid = false
	readOnlyCache.mu.Unlock()
}

func activeBackend() Backend {
	backendMu.RLock()
	b := backend
	backendMu.RUnlock()
	return b
}
