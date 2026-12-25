package gitwrite

import (
	"context"
	"net"
	"strings"
	"testing"
)

func fakeLookup(ips map[string][]string) ipLookup {
	return func(_ context.Context, host string) ([]net.IPAddr, error) {
		var out []net.IPAddr
		for _, s := range ips[host] {
			out = append(out, net.IPAddr{IP: net.ParseIP(s)})
		}
		if len(out) == 0 {
			return nil, &net.DNSError{Name: host, Err: "no such host", IsNotFound: true}
		}
		return out, nil
	}
}

func TestNetworkPlanPinsHTTPSAndSSH(t *testing.T) {
	g, root := newGit(t)
	g.lookupIP = fakeLookup(map[string][]string{
		"https.example.test": {"93.184.216.34"},
		"ssh.example.test":   {"93.184.216.35", "2606:2800:220:1:248:1893:25c8:1946"},
		"ssh2.example.test":  {"93.184.216.36"},
	})
	ctx := context.Background()
	if _, err := g.Init(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.AddRemote(ctx, "origin", "https://https.example.test/owner/repo.git"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.AddRemote(ctx, "upstream", "git@ssh.example.test:owner/repo.git"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.AddRemote(ctx, "samehost", "ssh://git@ssh.example.test:2222/owner/repo.git"); err != nil {
		t.Fatal(err)
	}

	pin, err := g.prepareNetworkPlan(ctx, "origin", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(pin.curlResolve) != 1 || pin.curlResolve[0] != "https.example.test:443:93.184.216.34" {
		t.Fatalf("curl pin = %v", pin.curlResolve)
	}
	cfg, _ := g.networkSetupFor(ctx, pin)
	joined := strings.Join(cfg, " ")
	if !strings.Contains(joined, "http.curloptResolve=https.example.test:443:93.184.216.34") {
		t.Fatalf("networkSetupFor config = %v", cfg)
	}

	sp, err := g.prepareNetworkPlan(ctx, "upstream", false)
	if err != nil {
		t.Fatal(err)
	}
	if sp.sshHost != "ssh.example.test" || sp.sshIP == "" {
		t.Fatalf("ssh pin = %+v", sp)
	}
	_, env := g.networkSetupFor(ctx, sp)
	found := false
	for _, kv := range env {
		if strings.HasPrefix(kv, "GIT_SSH_COMMAND=") && strings.Contains(kv, "HostName="+sp.sshIP) && strings.Contains(kv, "HostKeyAlias=ssh.example.test") {
			found = true
		}
	}
	if !found {
		t.Fatalf("networkSetupFor env missing ssh pin: %v", env)
	}

	// Same ssh host at a different port still pins one HostName/HostKeyAlias.
	if _, err := g.prepareNetworkPlan(ctx, "samehost", false); err != nil {
		t.Fatalf("same-host ssh plan: %v", err)
	}

	// A remote with two distinct ssh hosts fails closed.
	if _, err := g.AddRemote(ctx, "multi", "ssh://git@ssh.example.test/a/b.git"); err != nil {
		t.Fatal(err)
	}
	gitOut(t, root, "config", "--add", "remote.multi.url", "ssh://git@ssh2.example.test/a/b.git")
	if _, err := g.prepareNetworkPlan(ctx, "multi", false); err == nil || !strings.Contains(err.Error(), "multiple ssh hosts") {
		t.Fatalf("multiple ssh hosts err = %v", err)
	}
}

func TestNetworkPlanRejectsPrivateResolution(t *testing.T) {
	g, _ := newGit(t)
	g.lookupIP = fakeLookup(map[string][]string{
		"mixed.example.test": {"93.184.216.34", "127.0.0.1"},
	})
	ctx := context.Background()
	if _, err := g.Init(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.AddRemote(ctx, "origin", "https://mixed.example.test/owner/repo.git"); err == nil {
		t.Fatal("remote resolving to loopback was accepted")
	}
}
