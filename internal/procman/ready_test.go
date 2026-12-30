package procman

import (
	"context"
	"errors"
	"regexp"
	"testing"
	"time"
)

func TestWaitReadyHonorsContextCancel(t *testing.T) {
	m := &Manager{}
	p := &Process{
		name:    "ctx-test",
		running: true,
		logs:    newLogBuffer(1024),
	}
	re := regexp.MustCompile("NEVER_MATCHES")

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(40*time.Millisecond, cancel)

	start := time.Now()
	err := m.waitReady(ctx, p, re, 0, 10*time.Second)
	elapsed := time.Since(start)

	if !errors.Is(err, ErrNotReady) {
		t.Fatalf("expected ErrNotReady, got %v", err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("waitReady took %s; expected early cancel", elapsed)
	}
	t.Logf("[PROOF] waitReady canceled early in %s (timeout was 10s)", elapsed.Round(time.Millisecond))
}
