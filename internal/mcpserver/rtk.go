package mcpserver

import (
	"sync"

	"ngodingmcp/internal/config"
)

// RTKStats captures in-memory byte savings for command-aware output compaction.
type RTKStats struct {
	Calls          int64 `json:"calls"`
	CompactedCalls int64 `json:"compactedCalls"`
	RawBytes       int64 `json:"rawBytes"`
	CompactedBytes int64 `json:"compactedBytes"`
	SavedBytes     int64 `json:"savedBytes"`
}

var (
	rtkMu     sync.RWMutex
	rtkConfig config.RTKConfig
	rtkStats  RTKStats
)

func cloneRTKConfig(cfg config.RTKConfig) config.RTKConfig {
	if cfg.Enabled != nil {
		v := *cfg.Enabled
		cfg.Enabled = &v
	}
	return cfg
}

// SetRTKConfig updates the active RTK compaction policy used by run_command and process.
func SetRTKConfig(cfg config.RTKConfig) {
	rtkMu.Lock()
	defer rtkMu.Unlock()
	rtkConfig = cloneRTKConfig(cfg)
}

// GetRTKConfig returns the active RTK compaction policy.
func GetRTKConfig() config.RTKConfig {
	rtkMu.RLock()
	defer rtkMu.RUnlock()
	return cloneRTKConfig(rtkConfig)
}

// GetRTKStats returns a snapshot of in-memory RTK byte savings.
func GetRTKStats() RTKStats {
	rtkMu.RLock()
	defer rtkMu.RUnlock()
	return rtkStats
}

// ResetRTKStats clears the in-memory RTK savings counters.
func ResetRTKStats() {
	rtkMu.Lock()
	defer rtkMu.Unlock()
	rtkStats = RTKStats{}
}

func rtkEnabled(cfg config.RTKConfig) bool {
	return cfg.Enabled == nil || *cfg.Enabled
}

// applyRTKCompaction applies command-aware compaction per the active RTKConfig
// and records in-memory savings. When bypassed or disabled, returns raw unchanged.
func applyRTKCompaction(argv []string, raw string, forProcess bool) (text string, compacted bool) {
	rtkMu.RLock()
	cfg := rtkConfig
	rtkMu.RUnlock()

	if !rtkEnabled(cfg) {
		return raw, false
	}
	if forProcess && !cfg.ApplyToProcess {
		return raw, false
	}
	out, did := compactRunOutputWithLimits(argv, raw, cfg.HeadLines, cfg.TailLines)
	rawLen := int64(len(raw))
	outLen := int64(len(out))
	saved := rawLen - outLen
	if saved < 0 {
		saved = 0
	}

	rtkMu.Lock()
	rtkStats.Calls++
	if did {
		rtkStats.CompactedCalls++
	}
	rtkStats.RawBytes += rawLen
	rtkStats.CompactedBytes += outLen
	rtkStats.SavedBytes += saved
	rtkMu.Unlock()

	return out, did
}
