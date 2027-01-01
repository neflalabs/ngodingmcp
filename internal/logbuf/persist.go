package logbuf

import (
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

const (
	persistQueueCap  = 512
	persistBatchSize = 50
	persistFlushTick = 250 * time.Millisecond
)

type persistWorker struct {
	ch      chan Entry
	done    chan struct{}
	flushFn func([]Entry) error
	dropped atomic.Uint64
	once    sync.Once
}

// Seed restores historical entries (oldest first) into an empty or starting
// Buffer and advances nextSeq to at least maxSeq so new entries continue cleanly.
func (b *Buffer) Seed(entries []Entry, maxSeq uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if maxSeq > b.nextSeq {
		b.nextSeq = maxSeq
	}
	for _, e := range entries {
		if e.Seq > b.nextSeq {
			b.nextSeq = e.Seq
		}
		if e.Level == "" {
			e.Level = "info"
		}
		if e.Category == "" {
			e.Category = "system"
		}
		b.entries[b.head] = cloneEntry(e)
		b.head = (b.head + 1) % b.capacity
		if b.count < b.capacity {
			b.count++
		}
	}
}

// EnablePersistence starts a background batching worker that calls flushFn
// with appended entries every 250ms or 50 records. It never blocks Append;
// overflow entries increment DroppedCount. Errors from flushFn are written to
// stderr (never logged through logbuf, avoiding recursion).
func (b *Buffer) EnablePersistence(flushFn func([]Entry) error) {
	if flushFn == nil {
		return
	}
	b.mu.Lock()
	if b.persist != nil {
		b.mu.Unlock()
		return
	}
	w := &persistWorker{
		ch:      make(chan Entry, persistQueueCap),
		done:    make(chan struct{}),
		flushFn: flushFn,
	}
	b.persist = w
	b.mu.Unlock()

	go w.run()
}

// DroppedCount returns the number of log entries dropped from the async
// persistence queue due to backpressure.
func (b *Buffer) DroppedCount() uint64 {
	b.mu.RLock()
	w := b.persist
	b.mu.RUnlock()
	if w == nil {
		return 0
	}
	return w.dropped.Load()
}

// Close flushes pending persisted entries and stops the background worker.
// Safe to call when persistence is disabled or called multiple times.
func (b *Buffer) Close() {
	b.mu.Lock()
	w := b.persist
	b.persist = nil
	b.mu.Unlock()
	if w == nil {
		return
	}
	w.once.Do(func() {
		close(w.ch)
	})
	<-w.done
}

func (w *persistWorker) enqueue(e Entry) {
	select {
	case w.ch <- e:
	default:
		w.dropped.Add(1)
	}
}

func (w *persistWorker) run() {
	defer close(w.done)
	ticker := time.NewTicker(persistFlushTick)
	defer ticker.Stop()

	batch := make([]Entry, 0, persistBatchSize)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		if err := w.flushFn(batch); err != nil {
			fmt.Fprintf(os.Stderr, "logbuf: persist flush failed (%d entries): %v\n", len(batch), err)
		}
		batch = batch[:0]
	}

	for {
		select {
		case e, ok := <-w.ch:
			if !ok {
				flush()
				return
			}
			batch = append(batch, e)
			if len(batch) >= persistBatchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		}
	}
}
