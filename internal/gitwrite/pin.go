package gitwrite

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"ngodingmcp/internal/fetch"
)

type ipLookup func(context.Context, string) ([]net.IPAddr, error)

// networkPin holds the addresses resolved before git starts. HTTPS remotes use
// http.curloptResolve; ssh remotes override HostName while keeping the original
// host for known_hosts verification via HostKeyAlias.
type networkPin struct {
	curlResolve []string
	sshHost     string
	sshIP       string
}

type remoteTarget struct {
	scheme string
	host   string
	port   int
	addrs  []netip.Addr
}

var errMultipleSSHHosts = errors.New("remote uses multiple ssh hosts; one ssh host per command is supported for address pinning")

const dnsResolveTimeout = 10 * time.Second

func (g *Git) resolveHost(ctx context.Context, host string) ([]net.IPAddr, error) {
	if g.lookupIP != nil {
		return g.lookupIP(ctx, host)
	}
	rctx, cancel := context.WithTimeout(ctx, dnsResolveTimeout)
	defer cancel()
	return net.DefaultResolver.LookupIPAddr(rctx, host)
}

// resolvePublicHost resolves host and refuses if any returned address is not
// public. IP literals and localhost names are checked without DNS.
func (g *Git) resolvePublicHost(ctx context.Context, raw string) ([]netip.Addr, error) {
	host := raw
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(strings.TrimSuffix(host, "."), "[]")
	lower := strings.ToLower(host)
	if lower == "" || lower == "localhost" || strings.HasSuffix(lower, ".localhost") {
		return nil, errRemoteHost
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if !fetch.IsPublicIP(ip) {
			return nil, errRemoteHost
		}
		return []netip.Addr{ip}, nil
	}
	addrs, err := g.resolveHost(ctx, host)
	if err != nil {
		return nil, errRemoteHost
	}
	seen := map[netip.Addr]bool{}
	var out []netip.Addr
	for _, a := range addrs {
		ip, ok := netip.AddrFromSlice(a.IP)
		if !ok || !fetch.IsPublicIP(ip) {
			return nil, errRemoteHost
		}
		ip = ip.Unmap()
		if !seen[ip] {
			seen[ip] = true
			out = append(out, ip)
		}
	}
	if len(out) == 0 {
		return nil, errRemoteHost
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Compare(out[j]) < 0 })
	return out, nil
}

func (g *Git) resolveRemoteTarget(ctx context.Context, raw string) (*remoteTarget, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || g.allowLocal || transportPrefix.MatchString(raw) {
		return nil, nil
	}
	var scheme, host string
	port := 0
	switch {
	case strings.Contains(raw, "://"):
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" {
			return nil, errRemoteHost
		}
		scheme = strings.ToLower(u.Scheme)
		host = u.Hostname()
		switch scheme {
		case "https":
			port = 443
		case "ssh":
			port = 22
		}
		if p := u.Port(); p != "" {
			n, err := strconv.Atoi(p)
			if err != nil || n < 1 || n > 65535 {
				return nil, errRemoteHost
			}
			port = n
		}
	case scpLike.MatchString(raw):
		scheme = "ssh"
		host = remoteHost(raw)
		port = 22
	default:
		return nil, nil
	}
	if host == "" {
		return nil, errRemoteHost
	}
	addrs, err := g.resolvePublicHost(ctx, host)
	if err != nil {
		return nil, err
	}
	return &remoteTarget{scheme: scheme, host: host, port: port, addrs: addrs}, nil
}

// prepareNetworkPlan validates the remote URLs and resolves the addresses used
// for the selected direction. Fetch/pull pin the fetch URL; push prefers the
// pushurl when configured.
func (g *Git) prepareNetworkPlan(ctx context.Context, remote string, push bool) (*networkPin, error) {
	if err := ValidRemoteName(remote); err != nil {
		return nil, err
	}
	if err := g.requireRemote(ctx, remote); err != nil {
		return nil, err
	}
	if err := g.checkLocalConfig(ctx); err != nil {
		return nil, err
	}
	readKey := func(key string) ([]string, error) {
		raw, _, err := g.run(ctx, runOpts{noGuard: true, exactOutput: true}, "config", "--get-all", key)
		if err != nil {
			var ee *exec.ExitError
			if errors.As(err, &ee) && ee.ExitCode() == 1 {
				return nil, nil
			}
			return nil, fmt.Errorf("inspect %s: %w", key, err)
		}
		var out []string
		for _, line := range strings.Split(raw, "\n") {
			if u := strings.TrimSpace(line); u != "" {
				out = append(out, u)
			}
		}
		return out, nil
	}
	urls, err := readKey("remote." + remote + ".url")
	if err != nil {
		return nil, err
	}
	pushURLs, err := readKey("remote." + remote + ".pushurl")
	if err != nil {
		return nil, err
	}
	targetsOf := func(urls []string) ([]*remoteTarget, error) {
		var out []*remoteTarget
		for _, u := range urls {
			t, err := g.resolveRemoteTarget(ctx, u)
			if err != nil {
				return nil, err
			}
			if t != nil {
				out = append(out, t)
			}
		}
		return out, nil
	}
	fetchTargets, err := targetsOf(urls)
	if err != nil {
		return nil, err
	}
	pushTargets, err := targetsOf(pushURLs)
	if err != nil {
		return nil, err
	}
	targets := fetchTargets
	if push && len(pushTargets) > 0 {
		targets = pushTargets
	}
	pin := &networkPin{}
	seenResolve := map[string]bool{}
	for _, t := range targets {
		if _, err := netip.ParseAddr(t.host); err == nil {
			continue
		}
		switch t.scheme {
		case "https":
			addrs := make([]string, 0, len(t.addrs))
			for _, ip := range t.addrs {
				s := ip.String()
				if ip.Is6() {
					s = "[" + s + "]"
				}
				addrs = append(addrs, s)
			}
			entry := fmt.Sprintf("%s:%d:%s", t.host, t.port, strings.Join(addrs, ","))
			if !seenResolve[entry] {
				seenResolve[entry] = true
				pin.curlResolve = append(pin.curlResolve, entry)
			}
		case "ssh":
			if pin.sshHost == "" {
				pin.sshHost = t.host
				pin.sshIP = t.addrs[0].String()
			} else if !strings.EqualFold(pin.sshHost, t.host) {
				return nil, errMultipleSSHHosts
			}
		}
	}
	return pin, nil
}
