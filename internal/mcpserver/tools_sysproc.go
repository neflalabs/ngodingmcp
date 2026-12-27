package mcpserver

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ngodingmcp/internal/procman"
)

// ListeningPort describes one TCP port currently in LISTEN state on the host.
type ListeningPort struct {
	Port    int    `json:"port"`
	Address string `json:"address"`
	Proto   string `json:"proto"`
	PID     int    `json:"pid,omitempty"`
	Process string `json:"process,omitempty"`
	Cmdline string `json:"cmdline,omitempty"`
}

// OSProcess describes one running Linux process inspected from /proc.
type OSProcess struct {
	PID     int    `json:"pid"`
	Name    string `json:"name"`
	Cmdline string `json:"cmdline,omitempty"`
	Cwd     string `json:"cwd,omitempty"`
}

type sysprocArgs struct {
	Action         string `json:"action" jsonschema:"port_check, find or kill_pid"`
	Ports          []int  `json:"ports,omitempty" jsonschema:"optional TCP port filter, e.g. [3000, 5173] (port_check)"`
	Query          string `json:"query,omitempty" jsonschema:"case-insensitive match on name or cmdline (find)"`
	CwdOnly        *bool  `json:"cwd_only,omitempty" jsonschema:"only processes with cwd inside active workspace, default true (find)"`
	MaxResults     int    `json:"max_results,omitempty" jsonschema:"max processes, default 30, max 100 (find)"`
	PID            int    `json:"pid,omitempty" jsonschema:"PID to terminate, cwd must be in workspace (kill_pid)"`
	Force          bool   `json:"force,omitempty" jsonschema:"send SIGKILL immediately (kill_pid)"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty" jsonschema:"grace period before SIGKILL, default 5 (kill_pid)"`
}

type portCheckOut struct {
	Listeners []ListeningPort `json:"listeners"`
}

type processFindOut struct {
	Processes []OSProcess `json:"processes"`
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max <= 3 {
		return string(r[:max])
	}
	return string(r[:max-3]) + "..."
}

func addSysProcTool(s *mcp.Server, mgr *procman.Manager, allowKill bool) {
	desc := "Inspect host TCP ports and OS processes (Linux /proc). action: port_check, find"
	ann := readOnly()
	if allowKill {
		desc += " or kill_pid (cwd must be inside active workspace; tier: ops)"
		ann = destructive()
	}
	desc += "."
	addUntypedTool(s, &mcp.Tool{
		Name:        "sysproc",
		Description: desc,
		Annotations: ann,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in sysprocArgs) (*mcp.CallToolResult, any, error) {
		switch strings.ToLower(strings.TrimSpace(in.Action)) {
		case "port_check":
			listeners := scanListeningPorts(ctx, in.Ports)
			var b strings.Builder
			if len(listeners) == 0 {
				b.WriteString("no matching listening TCP ports\n")
			} else {
				fmt.Fprintf(&b, "%-7s %-7s %-18s %-8s %s\n", "port", "proto", "address", "pid", "process")
				for _, l := range listeners {
					pid := "-"
					if l.PID > 0 {
						pid = strconv.Itoa(l.PID)
					}
					proc := l.Process
					if proc == "" {
						proc = "-"
					}
					fmt.Fprintf(&b, "%-7d %-7s %-18s %-8s %s\n", l.Port, l.Proto, l.Address, pid, proc)
				}
			}
			return textResult(b.String()), portCheckOut{Listeners: listeners}, nil
		case "find":
			root := resolveProcesses(ctx, mgr).Root()
			limit := clampInt(in.MaxResults, 30, 100)
			cwdOnly := in.CwdOnly == nil || *in.CwdOnly
			procs := findOSProcesses(ctx, in.Query, cwdOnly, root, limit)
			var b strings.Builder
			if len(procs) == 0 {
				b.WriteString("no matching processes\n")
			} else {
				fmt.Fprintf(&b, "%-8s %-18s %s\n", "pid", "name", "cmdline")
				for _, p := range procs {
					cmd := p.Cmdline
					if cmd == "" {
						cmd = p.Name
					}
					cmd = truncateRunes(cmd, 120)
					fmt.Fprintf(&b, "%-8d %-18s %s\n", p.PID, p.Name, cmd)
				}
			}
			return textResult(b.String()), processFindOut{Processes: procs}, nil
		case "kill_pid":
			activeMgr := resolveProcesses(ctx, mgr)
			if !processControlAllowed(activeMgr) {
				return nil, nil, fmt.Errorf("sysproc action=kill_pid requires tier ops")
			}
			return runProcessKillPID(ctx, activeMgr, in.PID, in.Force, in.TimeoutSeconds)
		default:
			if processControlAllowed(resolveProcesses(ctx, mgr)) {
				return nil, nil, fmt.Errorf("unknown action %q; use port_check, find or kill_pid", in.Action)
			}
			return nil, nil, fmt.Errorf("unknown action %q; use port_check or find", in.Action)
		}
	})
}

func scanListeningPorts(ctx context.Context, filter []int) []ListeningPort {
	want := make(map[int]bool, len(filter))
	for _, p := range filter {
		if p > 0 && p <= 65535 {
			want[p] = true
		}
	}
	inodes := mapSocketInodes(ctx)
	seen := make(map[string]bool)
	var out []ListeningPort

	for _, entry := range []struct {
		path  string
		proto string
		ipv6  bool
	}{
		{"/proc/net/tcp", "tcp", false},
		{"/proc/net/tcp6", "tcp6", true},
	} {
		data, err := os.ReadFile(entry.path)
		if err != nil {
			continue
		}
		lines := strings.Split(string(data), "\n")
		for _, line := range lines[1:] {
			fields := strings.Fields(line)
			if len(fields) < 10 || fields[3] != "0A" { // 0A = TCP_LISTEN
				continue
			}
			addr, port, ok := parseProcNetAddr(fields[1], entry.ipv6)
			if !ok {
				continue
			}
			if len(want) > 0 && !want[port] {
				continue
			}
			key := fmt.Sprintf("%s:%s:%d", entry.proto, addr, port)
			if seen[key] {
				continue
			}
			seen[key] = true
			inode := fields[9]
			lp := ListeningPort{
				Port:    port,
				Address: addr,
				Proto:   entry.proto,
			}
			if pid, ok := inodes[inode]; ok {
				lp.PID = pid
				lp.Process = readProcComm(pid)
				lp.Cmdline = readProcCmdline(pid)
			}
			out = append(out, lp)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Port != out[j].Port {
			return out[i].Port < out[j].Port
		}
		return out[i].Proto < out[j].Proto
	})
	return out
}

func parseProcNetAddr(raw string, ipv6 bool) (string, int, bool) {
	ipHex, portHex, ok := strings.Cut(raw, ":")
	if !ok {
		return "", 0, false
	}
	portVal, err := strconv.ParseUint(portHex, 16, 16)
	if err != nil {
		return "", 0, false
	}
	b, err := hex.DecodeString(ipHex)
	if err != nil {
		return "", 0, false
	}
	if !ipv6 && len(b) == 4 {
		ip := net.IPv4(b[3], b[2], b[1], b[0])
		return ip.String(), int(portVal), true
	}
	if ipv6 && len(b) == 16 {
		ip := make(net.IP, 16)
		for i := 0; i < 16; i += 4 {
			ip[i] = b[i+3]
			ip[i+1] = b[i+2]
			ip[i+2] = b[i+1]
			ip[i+3] = b[i]
		}
		return ip.String(), int(portVal), true
	}
	return "", 0, false
}

func mapSocketInodes(ctx context.Context) map[string]int {
	res := make(map[string]int)
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return res
	}
	for _, e := range entries {
		if ctx != nil && ctx.Err() != nil {
			break
		}
		if !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		fdDir := filepath.Join("/proc", e.Name(), "fd")
		fds, err := os.ReadDir(fdDir)
		if err != nil {
			continue
		}
		for _, fd := range fds {
			link, err := os.Readlink(filepath.Join(fdDir, fd.Name()))
			if err != nil {
				continue
			}
			if strings.HasPrefix(link, "socket:[") && strings.HasSuffix(link, "]") {
				inode := link[len("socket:[") : len(link)-1]
				res[inode] = pid
			}
		}
	}
	return res
}

// isPathWithinWorkspace reports whether target is equal to or nested inside root.
func isPathWithinWorkspace(root, target string) (string, bool) {
	cleanRoot := filepath.Clean(root)
	cleanTarget := filepath.Clean(target)
	if cleanRoot == "" || (cleanTarget != cleanRoot && !strings.HasPrefix(cleanTarget, cleanRoot+string(filepath.Separator))) {
		return "", false
	}
	rel, err := filepath.Rel(cleanRoot, cleanTarget)
	if err != nil {
		return "", false
	}
	return rel, true
}

func findOSProcesses(ctx context.Context, query string, cwdOnly bool, wsRoot string, limit int) []OSProcess {
	q := strings.ToLower(strings.TrimSpace(query))
	var resolvedRoot string
	if cwdOnly && wsRoot != "" {
		if r, err := filepath.EvalSymlinks(wsRoot); err == nil {
			resolvedRoot = r
		} else {
			resolvedRoot = wsRoot
		}
	}

	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var out []OSProcess
	for _, e := range entries {
		if ctx != nil && ctx.Err() != nil {
			break
		}
		if len(out) >= limit {
			break
		}
		if !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		name := readProcComm(pid)
		cmdline := readProcCmdline(pid)
		if name == "" && cmdline == "" {
			continue
		}
		var cwd string
		if cwdOnly && resolvedRoot != "" {
			link, err := os.Readlink(filepath.Join("/proc", e.Name(), "cwd"))
			if err != nil {
				continue
			}
			rel, ok := isPathWithinWorkspace(resolvedRoot, link)
			if !ok {
				continue
			}
			cwd = rel
		}
		if q != "" && !strings.Contains(strings.ToLower(name), q) && !strings.Contains(strings.ToLower(cmdline), q) {
			continue
		}
		out = append(out, OSProcess{
			PID:     pid,
			Name:    name,
			Cmdline: cmdline,
			Cwd:     cwd,
		})
	}
	return out
}

func readProcComm(pid int) string {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func readProcCmdline(pid int) string {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil || len(data) == 0 {
		return ""
	}
	parts := bytes.Split(bytes.TrimRight(data, "\x00"), []byte{0})
	strs := make([]string, 0, len(parts))
	for _, p := range parts {
		if len(p) > 0 {
			strs = append(strs, string(p))
		}
	}
	return sanitizeProcArgv(strs)
}

func sanitizeProcArgv(argv []string) string {
	if len(argv) == 0 {
		return ""
	}
	out := make([]string, len(argv))
	copy(out, argv)
	redactNext := false
	for i := 1; i < len(out); i++ {
		tok := out[i]
		if redactNext {
			out[i] = "[REDACTED]"
			redactNext = false
			continue
		}
		lower := strings.ToLower(tok)
		if k, _, hasEq := strings.Cut(lower, "="); hasEq {
			if isSensitiveCmdToken(k) {
				origKey, _, _ := strings.Cut(tok, "=")
				out[i] = origKey + "=[REDACTED]"
			}
			continue
		}
		if k, _, hasColon := strings.Cut(lower, ":"); hasColon && isSensitiveCmdToken(strings.TrimSpace(k)) {
			origKey, _, _ := strings.Cut(tok, ":")
			out[i] = origKey + ": [REDACTED]"
			continue
		}
		if strings.HasPrefix(lower, "-") && isSensitiveCmdToken(lower) {
			redactNext = true
		}
	}
	return strings.Join(out, " ")
}

func isSensitiveCmdToken(s string) bool {
	s = strings.TrimLeft(s, "-")
	for _, kw := range []string{"token", "secret", "password", "passwd", "api-key", "apikey", "api_key", "auth", "credential", "bearer", "private-key", "private_key"} {
		if strings.Contains(s, kw) {
			return true
		}
	}
	return false
}
