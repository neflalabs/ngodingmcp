package app

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/config"
)

func TestSyncClientTokensSerializesOutOfOrderLoads(t *testing.T) {
	authn := auth.New("", "")

	var callNum atomic.Int32
	g1Entered := make(chan struct{})
	releaseG1 := make(chan struct{})
	g2Done := make(chan struct{})

	load := func() (config.Config, error) {
		n := callNum.Add(1)
		if n == 1 {
			close(g1Entered)
			<-releaseG1
			return config.Config{
				ClientTokens: []config.ClientToken{{Label: "old", Token: "tok-old-1"}},
			}, nil
		}
		return config.Config{
			ClientTokens: []config.ClientToken{{Label: "new", Token: "tok-new-2"}},
		}, nil
	}

	syncFn := newClientTokenSyncer(authn, "", load)

	var wg sync.WaitGroup
	wg.Add(2)

	// G1 starts first and reads stale v1, pausing before finishing.
	go func() {
		defer wg.Done()
		syncFn()
	}()
	<-g1Entered

	// G2 starts while G1 is paused; with proper serialization G2 waits for G1
	// and applies v2 after G1 completes. Without serialization G2 applies v2
	// first and then G1 overwrites authn back to stale v1.
	go func() {
		defer wg.Done()
		defer close(g2Done)
		syncFn()
	}()

	// Give G2 time to either execute concurrently (buggy) or block on mutex (fixed).
	time.Sleep(30 * time.Millisecond)
	close(releaseG1)
	wg.Wait()

	if _, _, ok := authn.MatchToken("tok-new-2"); !ok {
		t.Fatalf("expected tok-new-2 to be active after concurrent sync, but it was dropped/overwritten")
	}
	if _, _, ok := authn.MatchToken("tok-old-1"); ok {
		t.Fatalf("expected stale tok-old-1 to be replaced, but it is still active")
	}
	if !authn.HasClientTokens() {
		t.Fatalf("expected client tokens to be present")
	}
}
