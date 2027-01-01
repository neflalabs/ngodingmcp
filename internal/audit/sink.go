package audit

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

// Sink persists audit entries in a database backend (e.g. SQLite store).
type Sink interface {
	RecordAuditEvent(e Entry) error
	LatestMutatingEvent(ctx context.Context, rootKey string, tools []string) (*Entry, error)
}

// NewWithSink returns an audit Logger backed synchronously by sink.
func NewWithSink(sink Sink) *Logger {
	return &Logger{sink: sink}
}

// HasSink reports whether l writes to a database Sink instead of JSONL.
func (l *Logger) HasSink() bool {
	return l != nil && l.sink != nil
}

// LatestMutating queries the backing Sink for the newest non-dry-run mutating
// event matching rootKey and tools. Returns (nil, nil) when no Sink is attached.
func (l *Logger) LatestMutating(ctx context.Context, rootKey string, tools []string) (*Entry, error) {
	if l == nil || l.sink == nil {
		return nil, nil
	}
	return l.sink.LatestMutatingEvent(ctx, rootKey, tools)
}

// ImportJSONLFiles reads basePath and rotated siblings (basePath.<maxRotations>
// down to basePath.1, oldest first) and passes decoded entries to insert.
// Source files are never deleted so rollback/downgrade remains safe.
func ImportJSONLFiles(basePath string, maxRotations int, insert func([]Entry) error) (int, error) {
	if basePath == "" || insert == nil {
		return 0, nil
	}
	if maxRotations < 0 {
		maxRotations = 0
	}
	paths := make([]string, 0, maxRotations+1)
	for i := maxRotations; i >= 1; i-- {
		paths = append(paths, fmt.Sprintf("%s.%d", basePath, i))
	}
	paths = append(paths, basePath)

	const batchCap = 500
	var batch []Entry
	total := 0
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		if err := insert(batch); err != nil {
			return err
		}
		total += len(batch)
		batch = batch[:0]
		return nil
	}

	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return total, err
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			var e Entry
			if err := json.Unmarshal([]byte(line), &e); err != nil || e.Tool == "" {
				continue
			}
			if e.TS.IsZero() {
				e.TS = time.Now().UTC()
			}
			batch = append(batch, e)
			if len(batch) >= batchCap {
				if err := flush(); err != nil {
					_ = f.Close()
					return total, err
				}
			}
		}
		_ = f.Close()
	}
	if err := flush(); err != nil {
		return total, err
	}
	return total, nil
}
