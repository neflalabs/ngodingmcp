// Package handoff persists compact cross-client session handoff notes outside
// workspace repositories and prepares bounded pickup snapshots.
package handoff

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"
)

const (
	// StoreVersion is the persisted handoff JSON schema version.
	StoreVersion = 1
	// MaxSlots caps how many task/principal slots are kept per workspace.
	MaxSlots = 5
	// ExpiryAge marks notes older than 14 days as expired (still returned).
	ExpiryAge = 14 * 24 * time.Hour

	MaxSummaryRunes      = 280
	MaxOlderSummaryRunes = 100
	MaxDecisions         = 5
	MaxNextSteps         = 5
	MaxDoNot             = 3
	MaxBlockers          = 3
	MaxItemRunes         = 160

	StatusInProgress = "in_progress"
	StatusBlocked    = "blocked"
	StatusDone       = "done"
)

var (
	ErrEmptySummary       = errors.New("handoff summary is required")
	ErrInvalidStatus      = errors.New("handoff status must be in_progress, blocked, or done")
	ErrInvalidTaskRef     = errors.New("task_ref must be a relative path inside the workspace")
	ErrWorkspaceCollision = errors.New("handoff store workspace mismatch")
	ErrCorruptStore       = errors.New("handoff store file is corrupt")
)

// StoreFile is persisted as ~/.config/ngodingmcp/handoffs/<key>.json (mode 0600).
type StoreFile struct {
	Version   int           `json:"version"`
	Workspace string        `json:"workspace"`
	Notes     []HandoffNote `json:"notes"`
}

// HandoffNote stores one slot's intent and repo baseline snapshot.
type HandoffNote struct {
	Slot        string    `json:"slot"`
	Status      string    `json:"status"`
	BaseBranch  string    `json:"base_branch,omitempty"`
	Decisions   []string  `json:"decisions,omitempty"`
	DoNot       []string  `json:"do_not,omitempty"`
	Summary     string    `json:"summary"`
	NextSteps   []string  `json:"next_steps,omitempty"`
	Blockers    []string  `json:"blockers,omitempty"`
	TaskRef     string    `json:"task_ref,omitempty"`
	FromClient  string    `json:"from_client"`
	UpdatedAt   time.Time `json:"updated_at"`
	BaseCommit  string    `json:"base_commit"`
	Fingerprint string    `json:"fingerprint"`
}

// PickupSnapshot is the transient response returned by handoff(action="get").
type PickupSnapshot struct {
	Workspace      string        `json:"workspace"`
	Branch         string        `json:"branch,omitempty"`
	DirtyFiles     []string      `json:"dirty_files,omitempty"`
	DirtyTruncated bool          `json:"dirty_files_truncated,omitempty"`
	RecentLog      []string      `json:"recent_log,omitempty"`
	History        []string      `json:"history,omitempty"`
	Processes      []string      `json:"processes,omitempty"`
	LastActivity   *LastActivity `json:"last_activity,omitempty"`
	Note           *HandoffNote  `json:"note,omitempty"`
	OlderNotes     []string      `json:"older_notes,omitempty"`
	Elsewhere      []string      `json:"elsewhere,omitempty"`
	NoteStale      bool          `json:"note_stale"`
	StaleReasons   []string      `json:"stale_reasons,omitempty"`
	Unavailable    []string      `json:"unavailable,omitempty"`
}

// LastActivity summarizes the most recent mutating tool call from audit logs.
type LastActivity struct {
	Tool       string    `json:"tool"`
	Target     string    `json:"target,omitempty"`
	Result     string    `json:"result"`
	FromClient string    `json:"from_client"`
	At         time.Time `json:"at"`
}

// KeyForRoot returns the 16-hex SHA-256 prefix for a canonical workspace root.
func KeyForRoot(canonicalRoot string) string {
	sum := sha256.Sum256([]byte(canonicalRoot))
	return hex.EncodeToString(sum[:8])
}

// NormalizeTaskRef normalizes slashes across OSes, cleans the path, and rejects
// empty, absolute, escaping, or sensitive paths.
func NormalizeTaskRef(raw string, isSensitive func(string) bool) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if strings.ContainsRune(s, '\x00') {
		return "", fmt.Errorf("%w: contains null byte", ErrInvalidTaskRef)
	}
	s = strings.ReplaceAll(s, "\\", "/")
	if strings.HasPrefix(s, "/") {
		return "", fmt.Errorf("%w: must not be absolute", ErrInvalidTaskRef)
	}
	cleaned := path.Clean(s)
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("%w: escapes workspace root", ErrInvalidTaskRef)
	}
	if isSensitive != nil && isSensitive(cleaned) {
		return "", fmt.Errorf("%w: sensitive path is not allowed", ErrInvalidTaskRef)
	}
	return cleaned, nil
}

// NormalizeNote validates fields, enforces rune/count bounds, scrubs secrets,
// and assigns Slot consistently.
func NormalizeNote(in HandoffNote, scrubber func(string) string, isSensitive func(string) bool) (HandoffNote, error) {
	scrub := func(s string) string {
		s = strings.TrimSpace(RedactSecrets(s))
		if scrubber != nil {
			s = strings.TrimSpace(scrubber(s))
		}
		return s
	}

	out := in
	out.Summary = TruncateRunes(scrub(in.Summary), MaxSummaryRunes)
	if out.Summary == "" {
		return HandoffNote{}, ErrEmptySummary
	}

	status := strings.ToLower(strings.TrimSpace(in.Status))
	if status == "" {
		status = StatusInProgress
	}
	switch status {
	case StatusInProgress, StatusBlocked, StatusDone:
		out.Status = status
	default:
		return HandoffNote{}, ErrInvalidStatus
	}

	if strings.TrimSpace(in.TaskRef) != "" {
		ref, err := NormalizeTaskRef(in.TaskRef, isSensitive)
		if err != nil {
			return HandoffNote{}, err
		}
		out.TaskRef = ref
	} else {
		out.TaskRef = ""
	}

	out.Decisions = cleanList(in.Decisions, MaxDecisions, MaxItemRunes, scrub)
	out.DoNot = cleanList(in.DoNot, MaxDoNot, MaxItemRunes, scrub)
	out.NextSteps = cleanList(in.NextSteps, MaxNextSteps, MaxItemRunes, scrub)
	out.Blockers = cleanList(in.Blockers, MaxBlockers, MaxItemRunes, scrub)

	out.BaseBranch = strings.TrimSpace(in.BaseBranch)
	out.BaseCommit = strings.TrimSpace(in.BaseCommit)
	out.Fingerprint = strings.TrimSpace(in.Fingerprint)
	out.FromClient = strings.TrimSpace(RedactSecrets(in.FromClient))

	slot := strings.TrimSpace(in.Slot)
	if out.TaskRef != "" {
		slot = out.TaskRef
	} else if slot == "" {
		slot = out.FromClient
	}
	if slot == "" {
		slot = "default"
	}
	out.Slot = slot

	if out.UpdatedAt.IsZero() {
		out.UpdatedAt = time.Now().UTC()
	} else {
		out.UpdatedAt = out.UpdatedAt.UTC()
	}
	return out, nil
}

func cleanList(items []string, maxCount, maxRunes int, scrub func(string) string) []string {
	if len(items) == 0 || maxCount <= 0 {
		return nil
	}
	out := make([]string, 0, min(len(items), maxCount))
	for _, raw := range items {
		v := TruncateRunes(scrub(raw), maxRunes)
		if v == "" {
			continue
		}
		out = append(out, v)
		if len(out) >= maxCount {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
