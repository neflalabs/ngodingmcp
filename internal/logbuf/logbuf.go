// Package logbuf provides a thread-safe, in-memory ring buffer and
// non-blocking pub/sub fan-out wrapped as a slog.Handler. It preserves the
// downstream handler while recording structured, secret-redacted log entries
// for the Web UI Connection & Activity Logs view.
package logbuf

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultCapacity is the default number of recent log entries retained.
	DefaultCapacity = 300
	// DefaultSubBuffer is the default per-subscriber channel buffer size.
	DefaultSubBuffer = 64
	// redactedValue replaces sensitive attribute values before storage.
	redactedValue = "[REDACTED]"
)

// Entry is a single structured log record stored in the ring buffer.
type Entry struct {
	Seq      uint64         `json:"seq"`
	Time     time.Time      `json:"time"`
	Level    string         `json:"level"`
	Category string         `json:"category"`
	Msg      string         `json:"msg"`
	Attrs    map[string]any `json:"attrs,omitempty"`
}

// Buffer stores recent log Entries in FIFO order and fans out new entries to
// active subscribers without blocking writers.
type Buffer struct {
	mu       sync.RWMutex
	entries  []Entry
	head     int // next write position when full
	count    int
	capacity int
	nextSeq  uint64
	subs     map[chan Entry]struct{}
	persist  *persistWorker
}

// New creates a Buffer with the given capacity. Values <= 0 use DefaultCapacity.
func New(capacity int) *Buffer {
	if capacity <= 0 {
		capacity = DefaultCapacity
	}
	return &Buffer{
		entries:  make([]Entry, capacity),
		capacity: capacity,
		subs:     make(map[chan Entry]struct{}),
	}
}

// Append records an entry with a monotonically increasing Seq and broadcasts it
// to subscribers without blocking.
func (b *Buffer) Append(e Entry) Entry {
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	if e.Level == "" {
		e.Level = "info"
	}
	if e.Category == "" {
		e.Category = "system"
	}
	// Deep-copy attrs before locking so callers cannot mutate buffered records
	// and lock hold time stays minimal.
	e = cloneEntry(e)

	b.mu.Lock()
	b.nextSeq++
	e.Seq = b.nextSeq

	b.entries[b.head] = e
	b.head = (b.head + 1) % b.capacity
	if b.count < b.capacity {
		b.count++
	}

	// Keep the lock during non-blocking sends so Unsubscribe cannot close a
	// subscriber channel concurrently with a send.
	for ch := range b.subs {
		subEntry := cloneEntry(e)
		select {
		case ch <- subEntry:
		default:
			// Slow subscriber: drop instead of blocking the logger.
		}
	}
	pw := b.persist
	b.mu.Unlock()
	if pw != nil {
		pw.enqueue(cloneEntry(e))
	}
	return e
}

// Snapshot returns up to limit recent entries in chronological (ascending Seq)
// order. If limit <= 0 or exceeds the buffered count, all entries are returned.
func (b *Buffer) Snapshot(limit int) []Entry {
	b.mu.RLock()
	defer b.mu.RUnlock()

	if b.count == 0 {
		return []Entry{}
	}
	n := b.count
	if limit > 0 && limit < n {
		n = limit
	}
	out := make([]Entry, n)
	// Oldest entry in the buffer is at (head - count + capacity) % capacity.
	start := (b.head - n + b.capacity) % b.capacity
	for i := 0; i < n; i++ {
		out[i] = cloneEntry(b.entries[(start+i)%b.capacity])
	}
	return out
}

func cloneEntry(e Entry) Entry {
	if len(e.Attrs) == 0 {
		return e
	}
	cp := make(map[string]any, len(e.Attrs))
	for k, v := range e.Attrs {
		cp[k] = cloneValue(v)
	}
	e.Attrs = cp
	return e
}

func cloneValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		if x == nil {
			return nil
		}
		cp := make(map[string]any, len(x))
		for k, val := range x {
			cp[k] = cloneValue(val)
		}
		return cp
	case []any:
		if x == nil {
			return nil
		}
		cp := make([]any, len(x))
		for i, val := range x {
			cp[i] = cloneValue(val)
		}
		return cp
	default:
		return v
	}
}

// Len returns the current number of buffered entries.
func (b *Buffer) Len() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.count
}

// Subscribe registers a non-blocking subscriber channel and returns an
// unsubscribe function that removes and closes the channel.
func (b *Buffer) Subscribe() (<-chan Entry, func()) {
	ch := make(chan Entry, DefaultSubBuffer)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()

	var once sync.Once
	cancel := func() {
		once.Do(func() {
			b.mu.Lock()
			if _, ok := b.subs[ch]; ok {
				delete(b.subs, ch)
				close(ch)
			}
			b.mu.Unlock()
		})
	}
	return ch, cancel
}

// Handler wraps a downstream slog.Handler, forwarding every record while also
// capturing a redacted Entry in Buffer.
type Handler struct {
	next   slog.Handler
	buf    *Buffer
	attrs  []slog.Attr
	groups []string
}

// NewHandler creates a Handler that forwards logs to next (if non-nil) and
// stores structured copies in buf.
func NewHandler(next slog.Handler, buf *Buffer) *Handler {
	return &Handler{next: next, buf: buf}
}

// Enabled implements slog.Handler.
func (h *Handler) Enabled(ctx context.Context, level slog.Level) bool {
	if h.next != nil {
		return h.next.Enabled(ctx, level)
	}
	return true
}

// Handle implements slog.Handler.
func (h *Handler) Handle(ctx context.Context, r slog.Record) error {
	if h.buf != nil {
		attrs := make(map[string]any)
		prefix := strings.Join(h.groups, ".")
		for _, a := range h.attrs {
			addAttr(attrs, prefix, a)
		}
		r.Attrs(func(a slog.Attr) bool {
			addAttr(attrs, prefix, a)
			return true
		})
		if len(attrs) == 0 {
			attrs = nil
		}
		bEntry := Entry{
			Time:     r.Time,
			Level:    levelString(r.Level),
			Category: classifyCategory(r.Message, attrs),
			Msg:      redactMessage(r.Message),
			Attrs:    attrs,
		}
		h.buf.Append(bEntry)
	}
	if h.next != nil {
		return h.next.Handle(ctx, r)
	}
	return nil
}

// WithAttrs implements slog.Handler.
func (h *Handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	var next slog.Handler
	if h.next != nil {
		next = h.next.WithAttrs(attrs)
	}
	cp := make([]slog.Attr, len(h.attrs)+len(attrs))
	copy(cp, h.attrs)
	copy(cp[len(h.attrs):], attrs)
	return &Handler{
		next:   next,
		buf:    h.buf,
		attrs:  cp,
		groups: h.groups,
	}
}

// WithGroup implements slog.Handler.
func (h *Handler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	var next slog.Handler
	if h.next != nil {
		next = h.next.WithGroup(name)
	}
	cp := make([]string, len(h.groups)+1)
	copy(cp, h.groups)
	cp[len(h.groups)] = name
	return &Handler{
		next:   next,
		buf:    h.buf,
		attrs:  h.attrs,
		groups: cp,
	}
}

func levelString(l slog.Level) string {
	switch {
	case l >= slog.LevelError:
		return "error"
	case l >= slog.LevelWarn:
		return "warn"
	case l >= slog.LevelInfo:
		return "info"
	default:
		return "debug"
	}
}

func addAttr(dst map[string]any, prefix string, a slog.Attr) {
	a.Value = a.Value.Resolve()
	if a.Equal(slog.Attr{}) {
		return
	}
	key := a.Key
	if prefix != "" {
		key = prefix + "." + key
	}
	if a.Value.Kind() == slog.KindGroup {
		for _, ga := range a.Value.Group() {
			addAttr(dst, key, ga)
		}
		return
	}
	if isSensitiveKey(key) {
		dst[key] = redactedValue
		return
	}
	dst[key] = redactAny(a.Value.Any())
}

func redactAny(val any) any {
	switch v := val.(type) {
	case string:
		return redactValue(v)
	case fmt.Stringer:
		return redactValue(v.String())
	case error:
		return redactValue(v.Error())
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, item := range v {
			if isSensitiveKey(k) {
				out[k] = redactedValue
				continue
			}
			out[k] = redactAny(item)
		}
		return out
	case map[string]string:
		out := make(map[string]string, len(v))
		for k, item := range v {
			if isSensitiveKey(k) {
				out[k] = redactedValue
				continue
			}
			out[k] = redactValue(item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = redactAny(item)
		}
		return out
	case []string:
		out := make([]string, len(v))
		for i, item := range v {
			out[i] = redactValue(item)
		}
		return out
	default:
		return val
	}
}

var sensitiveKeyTokens = []string{
	"token",
	"authorization",
	"cookie",
	"secret",
	"password",
	"passwd",
	"passphrase",
	"api_key",
	"apikey",
	"private_key",
	"signing_key",
	"credential",
	"auth_header",
	"session_id",
	"sessionid",
	"csrf",
	"xsrf",
	"code_verifier",
	"bootstrap",
	"setup_path",
}

var nonSensitiveTokenKeys = map[string]bool{
	"content_tokens":    true,
	"structured_tokens": true,
	"input_tokens":      true,
	"output_tokens":     true,
	"total_tokens":      true,
}

func isSensitiveKey(key string) bool {
	lk := strings.ToLower(key)
	// Exact matches for short keys that could otherwise match benign names.
	base := lk
	if idx := strings.LastIndexByte(lk, '.'); idx >= 0 {
		base = lk[idx+1:]
	}
	if nonSensitiveTokenKeys[base] {
		return false
	}
	if base == "code" || base == "auth" || base == "key" {
		return true
	}
	for _, tok := range sensitiveKeyTokens {
		if strings.Contains(lk, tok) {
			return true
		}
	}
	return false
}

var (
	sensitiveQueryRE = regexp.MustCompile(`(?i)([?&](?:token|access_token|refresh_token|id_token|code|code_verifier|api_key|apikey|secret|key|client_secret|password|passwd|authorization|cookie|bootstrap|setup_path)=)[^&#\s]+`)
	bearerHeaderRE   = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[^\s,;"']+`)
	apiKeyTokenRE    = regexp.MustCompile(`\bngm_[A-Za-z0-9_-]{8,}`)
)

func redactMessage(s string) string {
	if s == "" {
		return s
	}
	s = bearerHeaderRE.ReplaceAllString(s, "$1 "+redactedValue)
	s = apiKeyTokenRE.ReplaceAllString(s, redactedValue)
	if strings.Contains(s, "?") || strings.Contains(s, "&") {
		s = sensitiveQueryRE.ReplaceAllString(s, "${1}"+redactedValue)
	}
	return s
}

func redactValue(s string) string {
	ls := strings.ToLower(s)
	if strings.HasPrefix(ls, "bearer ") || strings.HasPrefix(ls, "basic ") {
		return redactedValue
	}
	return redactMessage(s)
}

func classifyCategory(msg string, attrs map[string]any) string {
	if attrs != nil {
		if cat, ok := attrs["category"].(string); ok && cat != "" {
			return strings.ToLower(cat)
		}
	}
	lm := strings.ToLower(msg)
	switch {
	// Classify MCP tool/activity messages before oauth keyword matching so paths
	// or tool names containing "auth", "oauth", "token", or "login" stay MCP.
	case strings.HasPrefix(lm, "→") || strings.Contains(lm, "tools/call") || strings.Contains(lm, "activity"):
		return "mcp"
	case strings.Contains(lm, "oauth") || strings.Contains(lm, "token") || strings.Contains(lm, "login") || strings.Contains(lm, "auth"):
		return "oauth"
	case strings.Contains(lm, "mcp"):
		return "mcp"
	case strings.Contains(lm, "http") || (attrs != nil && attrs["method"] != nil && attrs["path"] != nil):
		return "http"
	default:
		return "system"
	}
}
