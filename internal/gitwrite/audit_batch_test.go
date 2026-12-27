package gitwrite

import (
	"context"
	"testing"
)

func TestPrepareNetworkPlanFailsOnCancelledContext(t *testing.T) {
	g, root := newGit(t)
	ctx := context.Background()
	if _, err := g.Init(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.AddRemote(ctx, "origin", "https://example.com/repo.git"); err != nil {
		t.Fatal(err)
	}
	_ = root
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := g.prepareNetworkPlan(cctx, "origin", true); err == nil {
		t.Fatal("prepareNetworkPlan succeeded on cancelled context")
	}
}
