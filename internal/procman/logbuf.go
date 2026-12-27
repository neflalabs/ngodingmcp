package procman

import (
	"bytes"
	"regexp"
	"strings"
	"sync"
	"time"
)

// ansiRE and oscRE strip terminal control sequences from process output.
var (
	ansiRE = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	oscRE  = regexp.MustCompile(`\x1b\][^\x07\x1b]*(\x07|\x1b\\)`)
)

func sanitizeLine(s string) string {
	if strings.IndexByte(s, '\x1b') >= 0 {
		s = oscRE.ReplaceAllString(s, "")
		s = ansiRE.ReplaceAllString(s, "")
	}
	if i := strings.LastIndexByte(s, '\r'); i >= 0 {
		s = s[i+1:]
	}
	return strings.TrimRight(s, "\r")
}

// logBuffer keeps the last maxBytes of output as timestamped lines.
type logBuffer struct {
	mu       sync.Mutex
	maxBytes int
	lines    []LogLine
	start    int
	partial  []byte
	nextSeq  int64
	bytes    int
	dropped  bool
}

func newLogBuffer(maxBytes int) *logBuffer {
	return &logBuffer{maxBytes: maxBytes}
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.partial = append(b.partial, p...)
	start := 0
	for {
		i := bytes.IndexByte(b.partial[start:], '\n')
		if i < 0 {
			break
		}
		line := string(b.partial[start : start+i])
		start += i + 1
		b.addLineLocked(line)
	}
	if start > 0 {
		if start >= len(b.partial) {
			b.partial = b.partial[:0]
		} else {
			n := copy(b.partial, b.partial[start:])
			b.partial = b.partial[:n]
		}
	}
	if len(b.partial) > b.maxBytes {
		b.partial = append([]byte(nil), b.partial[len(b.partial)-b.maxBytes:]...)
		b.dropped = true
	}
	return len(p), nil
}

func (b *logBuffer) addLineLocked(line string) {
	line = sanitizeLine(line)
	if len(line) > b.maxBytes {
		line = line[:b.maxBytes]
		b.dropped = true
	}
	b.nextSeq++
	b.lines = append(b.lines, LogLine{Seq: b.nextSeq, Time: time.Now(), Text: line})
	b.bytes += len(line) + 1
	for b.bytes > b.maxBytes && len(b.lines)-b.start > 1 {
		b.bytes -= len(b.lines[b.start].Text) + 1
		b.lines[b.start] = LogLine{}
		b.start++
		b.dropped = true
	}
	if b.start > 1024 && b.start*2 >= len(b.lines) {
		n := copy(b.lines, b.lines[b.start:])
		for i := n; i < len(b.lines); i++ {
			b.lines[i] = LogLine{}
		}
		b.lines = b.lines[:n]
		b.start = 0
	}
}

func (b *logBuffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.bytes
}

func (b *logBuffer) Dropped() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.dropped
}

// Text returns all retained lines joined with newlines, including any
// unterminated trailing partial line.
func (b *logBuffer) Text() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var sb strings.Builder
	for i, line := range b.lines[b.start:] {
		if i > 0 {
			sb.WriteByte('\n')
		}
		sb.WriteString(line.Text)
	}
	if len(b.partial) > 0 {
		if sb.Len() > 0 {
			sb.WriteByte('\n')
		}
		sb.WriteString(sanitizeLine(string(b.partial)))
	}
	return sb.String()
}

func (b *logBuffer) Match(re *regexp.Regexp) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, line := range b.lines[b.start:] {
		if re.MatchString(line.Text) {
			return true
		}
	}
	return len(b.partial) > 0 && re.Match(b.partial)
}

// Read returns the requested slice and the cursor for the next read.
func (b *logBuffer) Read(tailLines int, afterSeq int64) LogsResult {
	b.mu.Lock()
	defer b.mu.Unlock()

	active := b.lines[b.start:]
	var out []LogLine
	truncated := false
	if afterSeq <= 0 {
		start := 0
		if tailLines > 0 && len(active) > tailLines {
			start = len(active) - tailLines
		}
		out = append(out, active[start:]...)
	} else {
		if len(active) > 0 && active[0].Seq > afterSeq+1 {
			truncated = true
		}
		for _, line := range active {
			if line.Seq > afterSeq {
				out = append(out, line)
			}
		}
	}
	if len(b.partial) > 0 && (afterSeq <= 0 || b.nextSeq > afterSeq) {
		out = append(out, LogLine{Seq: b.nextSeq, Time: time.Now(), Text: sanitizeLine(string(b.partial))})
	}
	return LogsResult{
		Lines:     out,
		NextSeq:   b.nextSeq,
		Truncated: truncated,
		Dropped:   b.dropped,
	}
}
