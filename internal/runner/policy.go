package runner

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// Tier represents a cumulative command execution tier.
type Tier string

const (
	// TierRead allows inspection and audit commands only (no mutations).
	TierRead Tier = "read"
	// TierBuild includes read plus local formatting, building, testing, and package installation.
	TierBuild Tier = "build"
	// TierOps includes build plus runtime, compose, dev server, and process control commands.
	TierOps Tier = "ops"
)

var (
	readPrefixes = []string{
		"git status",
		"git diff",
		"git log",
		"git show",
		"go vet",
		"go list",
		"gofmt -l",
		"staticcheck",
		"docker ps",
		"docker logs",
		"docker images",
		"docker info",
		"docker version",
		"docker compose ps",
		"docker compose logs",
		"docker compose config",
		"npm outdated",
		"npm audit",
		"pnpm outdated",
		"pnpm audit",
		"pnpm list",
	}
	readExact = []string{
		"go version",
		"go env",
		"node -v",
		"npm --version",
		"pnpm --version",
		"git branch",
		"git branch --show-current",
		"git branch --list",
		"git branch -a",
		"git branch -r",
		"git branch -v",
		"git branch -vv",
	}

	buildPrefixes = []string{
		"gofmt",
		"git branch",
		"git clone",
		"go build",
		"go test",
		"node",
		"pnpm --filter",
		"pnpm add",
		"pnpm remove",
		"pnpm update",
		"pnpm up",
		"pnpm run test:*",
		"pnpm run build:*",
		"pnpm run lint:*",
		"pnpm run typecheck:*",
		"npm uninstall",
		"npm update",
		"npm run test:*",
		"bun add",
		"bun remove",
		"bun update",
		"bun run test:*",
		"make build",
		"make test",
		"make check",
	}
	buildExact = []string{
		"go generate",
		"go mod tidy",
		"go mod download",
		"go mod verify",
		"make taskdev-validate",
		"make taskdev-sync",
		"make taskdev-next",
		"bun init -y",
		"bun install",
		"bun install --frozen-lockfile",
		"bun test",
		"bun run build",
		"bun run lint",
		"bun run typecheck",
		"bun run check",
		"bun run format",
		"bun run format:check",
		"bun run generate",
		"npm init -y",
		"npm install",
		"npm ci",
		"npm test",
		"npm run build",
		"npm run lint",
		"npm run typecheck",
		"npm run check",
		"npm run format",
		"npm run format:check",
		"npm run generate",
		"pnpm init",
		"pnpm install",
		"pnpm install --frozen-lockfile",
		"pnpm test",
		"pnpm run build",
		"pnpm run lint",
		"pnpm run typecheck",
		"pnpm run check",
		"pnpm run format",
		"pnpm run format:check",
		"pnpm run generate",
	}

	opsPrefixes = []string{
		"pnpm exec",
		"pnpm dlx",
		"npm exec",
		"npx",
		"bunx",
		"docker compose up",
		"docker compose down",
		"docker compose start",
		"docker compose stop",
		"docker compose restart",
		"docker compose build",
	}
	opsExact = []string{
		"bun run dev",
		"npm run dev",
		"pnpm run dev",
		"pnpm run dev:hybrid",
		RestartCommand,
	}
)

// DefaultPrefixes and DefaultExact form the built-in run_command policy used
// when the feature is enabled without an explicit allowlist. They are kept in
// code (not in the workspace) so an agent cannot widen its own permissions.
//
// Prefix entries accept additional arguments; exact entries must match argv
// character for character. "ngodingmcp restart" (RestartCommand) is not run
// as a program; see Runner.Run and internal/selfrestart.
var (
	DefaultPrefixes = []string{
		"go build",
		"go test",
		"go vet",
		"gofmt",
		"staticcheck",
		"node",
		"pnpm --filter",
		"pnpm add",
		"pnpm remove",
		"pnpm update",
		"pnpm up",
		"pnpm exec",
		"pnpm dlx",
		"pnpm run test:*",
		"pnpm run build:*",
		"pnpm run lint:*",
		"pnpm run typecheck:*",
		"npm uninstall",
		"npm update",
		"npm exec",
		"npx",
		"npm run test:*",
		"bun add",
		"bun remove",
		"bun update",
		"bunx",
		"bun run test:*",
		"npm outdated",
		"npm audit",
		"pnpm outdated",
		"pnpm audit",
		"pnpm list",
		"git status",
		"git diff",
		"git log",
		"git clone",
		"make build",
		"make test",
		"make check",
		"docker ps",
		"docker logs",
		"docker images",
		"docker info",
		"docker version",
		"docker compose ps",
		"docker compose logs",
		"docker compose up",
		"docker compose down",
		"docker compose start",
		"docker compose stop",
		"docker compose restart",
		"docker compose build",
		"docker compose config",
	}
	DefaultExact = []string{
		"bun init -y",
		"bun install",
		"bun install --frozen-lockfile",
		"bun test",
		"bun run build",
		"bun run dev",
		"npm init -y",
		"npm install",
		"npm ci",
		"npm test",
		"npm run build",
		"npm run dev",
		"pnpm init",
		"pnpm install",
		"pnpm install --frozen-lockfile",
		"pnpm test",
		"pnpm run build",
		"pnpm run dev",
		"pnpm run dev:hybrid",
		"make taskdev-validate",
		"make taskdev-sync",
		"make taskdev-next",
		RestartCommand,
	}
)

// DefaultPolicy returns copies of the built-in allowlists.
func DefaultPolicy() (prefix, exact []string) {
	prefix = append([]string(nil), DefaultPrefixes...)
	exact = append([]string(nil), DefaultExact...)
	return prefix, exact
}

// ParseTier parses a tier string (case-insensitive) into a Tier.
func ParseTier(s string) (Tier, error) {
	switch Tier(strings.ToLower(strings.TrimSpace(s))) {
	case TierRead:
		return TierRead, nil
	case TierBuild:
		return TierBuild, nil
	case TierOps:
		return TierOps, nil
	default:
		return "", fmt.Errorf("invalid run tier %q (expected read, build, or ops)", s)
	}
}

// PolicyForTier returns fresh copies of the cumulative prefix and exact
// allowlists for the given tier.
func PolicyForTier(t Tier) (prefix, exact []string) {
	switch t {
	case TierRead:
		prefix = append(prefix, readPrefixes...)
		exact = append(exact, readExact...)
	case TierBuild:
		prefix = append(prefix, readPrefixes...)
		prefix = append(prefix, buildPrefixes...)
		exact = append(exact, readExact...)
		exact = append(exact, buildExact...)
	case TierOps:
		prefix = append(prefix, readPrefixes...)
		prefix = append(prefix, buildPrefixes...)
		prefix = append(prefix, opsPrefixes...)
		exact = append(exact, readExact...)
		exact = append(exact, buildExact...)
		exact = append(exact, opsExact...)
	}
	return prefix, exact
}

// TierSummary returns a constant 1-line summary suitable for tools/list.
func TierSummary(t Tier) string {
	switch t {
	case TierRead:
		return "tier: read + custom rules (allow: read/audit; deny: write, build, test, runtime) — docs: run-and-processes.md"
	case TierBuild:
		return "tier: build + custom rules (allow: read/audit, build, test, install; deny: runtime/compose/restart) — docs: run-and-processes.md"
	case TierOps:
		return "tier: ops + custom rules (allow: read/audit, build, test, runtime/compose/restart) — docs: run-and-processes.md"
	default:
		return "tier: custom — docs: run-and-processes.md"
	}
}

// AllowProcessControl reports whether stop_process, restart_process, and
// stop_all_processes are permitted in the given tier.
func AllowProcessControl(t Tier) bool {
	return t == TierOps
}

var forbiddenShellOperators = []string{";", "&&", "||", "|", "`", "$("}

// ValidateCustomRule validates a customAllow or customDeny pattern.
// Only exact, prefix, or a single trailing wildcard (*) is permitted.
func ValidateCustomRule(pattern string) error {
	p := strings.TrimSpace(pattern)
	if p == "" {
		return errors.New("custom rule cannot be empty")
	}
	if strings.ContainsRune(p, 0) || strings.ContainsAny(p, "\r\n") {
		return errors.New("custom rule contains control characters")
	}
	for _, op := range forbiddenShellOperators {
		if strings.Contains(p, op) {
			return fmt.Errorf("custom rule %q contains forbidden shell operator %q", p, op)
		}
	}
	starCount := strings.Count(p, "*")
	if starCount > 1 {
		return fmt.Errorf("custom rule %q may contain at most one trailing wildcard '*'", p)
	}
	if starCount == 1 {
		if !strings.HasSuffix(p, "*") {
			return fmt.Errorf("custom rule %q wildcard '*' is only allowed at the end", p)
		}
		base := strings.TrimSpace(strings.TrimSuffix(p, "*"))
		if base == "" {
			return fmt.Errorf("custom rule %q wildcard '*' requires a non-empty command prefix", p)
		}
		fields := strings.Fields(base)
		if len(fields) == 0 {
			return fmt.Errorf("custom rule %q wildcard '*' requires a command prefix", p)
		}
	}
	return nil
}

// MatchCustomRule reports whether argv matches a validated custom rule pattern.
// Exact and prefix matching work on token boundaries. A trailing '*' matches:
//   - any extra arguments when preceded by a space (e.g. "make *"),
//   - any suffix on the current token when preceded by a separator like ':',
//     '-', '_', '/', or '=' (e.g. "pnpm run db:*"),
//   - the exact token (plus any extra arguments) when glued directly to a
//     plain word (e.g. "make*" does not match "makefile-tool").
func MatchCustomRule(argv []string, pattern string) bool {
	p := strings.TrimSpace(pattern)
	if p == "" || len(argv) == 0 {
		return false
	}
	if strings.HasSuffix(p, "*") {
		base := strings.TrimSuffix(p, "*")
		baseTokens := strings.Fields(base)
		if len(baseTokens) == 0 {
			return false
		}
		if strings.HasSuffix(base, " ") || strings.HasSuffix(base, "\t") {
			return hasPrefix(argv, baseTokens)
		}
		last := len(baseTokens) - 1
		if len(argv) < len(baseTokens) || !argvEqual(argv[:last], baseTokens[:last]) {
			return false
		}
		lastBase := baseTokens[last]
		if strings.HasSuffix(lastBase, ":") || strings.HasSuffix(lastBase, "-") ||
			strings.HasSuffix(lastBase, "_") || strings.HasSuffix(lastBase, "/") ||
			strings.HasSuffix(lastBase, "=") {
			return strings.HasPrefix(argv[last], lastBase)
		}
		return argv[last] == lastBase
	}
	tokens := strings.Fields(p)
	if len(tokens) == 0 {
		return false
	}
	return hasPrefix(argv, tokens)
}

var nodeBlockedBuildFlags = []string{
	"-e", "--eval",
	"-p", "--print",
	"-r", "--require",
	"--import",
	"--loader",
	"--experimental-loader",
	"--env-file",
}

// checkTierFlags enforces tier-specific flag guards that cannot be expressed
// by prefix/exact matching alone.
func checkTierFlags(t Tier, argv []string) error {
	if len(argv) == 0 {
		return nil
	}
	cmd := filepath.Base(argv[0])
	if t == TierRead {
		if cmd == "gofmt" {
			for _, tok := range argv[1:] {
				if strings.HasPrefix(tok, "-") {
					name, _, _ := strings.Cut(strings.TrimLeft(tok, "-"), "=")
					if name == "w" || name == "write" {
						return fmt.Errorf("%w: blocked: %q requires tier %q (active: %q)", ErrNotAllowed, FormatArgv(argv), TierBuild, t)
					}
					if !strings.HasPrefix(tok, "--") && strings.ContainsRune(tok[1:], 'w') {
						return fmt.Errorf("%w: blocked: %q requires tier %q (active: %q)", ErrNotAllowed, FormatArgv(argv), TierBuild, t)
					}
				}
			}
		}
		if cmd == "go" && len(argv) > 1 && argv[1] == "vet" {
			for _, tok := range argv[2:] {
				if tok == "-fix" || tok == "--fix" || strings.HasPrefix(tok, "-fix=") || strings.HasPrefix(tok, "--fix=") {
					return fmt.Errorf("%w: blocked: %q requires tier %q (active: %q)", ErrNotAllowed, FormatArgv(argv), TierBuild, t)
				}
			}
		}
		if cmd == "docker" && len(argv) > 2 && argv[1] == "compose" && argv[2] == "config" {
			for _, tok := range argv[3:] {
				if tok == "-o" || tok == "--output" || strings.HasPrefix(tok, "-o=") || strings.HasPrefix(tok, "--output=") ||
					(strings.HasPrefix(tok, "-o") && len(tok) > 2) {
					return fmt.Errorf("%w: blocked: %q writes output to disk and requires tier %q (active: %q)", ErrNotAllowed, FormatArgv(argv), TierBuild, t)
				}
			}
		}
		if cmd == "npm" && len(argv) > 2 && argv[1] == "audit" {
			for _, tok := range argv[2:] {
				if tok == "fix" {
					return fmt.Errorf("%w: blocked: %q mutates dependencies and requires tier %q (active: %q)", ErrNotAllowed, FormatArgv(argv), TierBuild, t)
				}
			}
		}
		if cmd == "pnpm" && len(argv) > 2 && argv[1] == "audit" {
			for _, tok := range argv[2:] {
				if tok == "--fix" || tok == "fix" {
					return fmt.Errorf("%w: blocked: %q mutates dependencies and requires tier %q (active: %q)", ErrNotAllowed, FormatArgv(argv), TierBuild, t)
				}
			}
		}
	}
	if (t == TierRead || t == TierBuild) && cmd == "git" && len(argv) > 1 && argv[1] == "branch" {
		for _, tok := range argv[2:] {
			if tok == "-D" || tok == "--delete" || tok == "-d" ||
				tok == "-M" || tok == "-C" || tok == "-f" || tok == "--force" ||
				tok == "-m" || tok == "--move" || tok == "-c" || tok == "--copy" ||
				tok == "-u" || tok == "--set-upstream-to" || strings.HasPrefix(tok, "--set-upstream-to=") ||
				tok == "--unset-upstream" ||
				(strings.HasPrefix(tok, "-") && !strings.HasPrefix(tok, "--") && strings.ContainsAny(tok[1:], "DdMCfmcu")) {
				return fmt.Errorf("%w: blocked: %q requires tier %q (active: %q)", ErrNotAllowed, FormatArgv(argv), TierOps, t)
			}
		}
	}
	if (t == TierRead || t == TierBuild) && cmd == "node" {
		for _, tok := range argv[1:] {
			for _, flag := range nodeBlockedBuildFlags {
				if tok == flag || strings.HasPrefix(tok, flag+"=") {
					return fmt.Errorf("%w: blocked: %q requires tier %q (active: %q)", ErrNotAllowed, FormatArgv(argv), TierOps, t)
				}
			}
			if strings.HasPrefix(tok, "-") && !strings.HasPrefix(tok, "--") && len(tok) > 2 {
				flagPart, _, _ := strings.Cut(tok[1:], "=")
				if strings.ContainsAny(flagPart, "epr") {
					return fmt.Errorf("%w: blocked: %q requires tier %q (active: %q)", ErrNotAllowed, FormatArgv(argv), TierOps, t)
				}
			}
		}
	}
	return nil
}

// requiredTierFor returns the lowest tier whose built-in policy permits argv.
func requiredTierFor(argv []string) (Tier, bool) {
	for _, tier := range []Tier{TierRead, TierBuild, TierOps} {
		prefix, exact := PolicyForTier(tier)
		if matchesPolicy(argv, prefix, exact) {
			return tier, true
		}
	}
	return "", false
}

func matchesPolicy(argv []string, prefix, exact []string) bool {
	for _, entry := range exact {
		if argvEqual(argv, strings.Fields(entry)) {
			return true
		}
	}
	for _, entry := range prefix {
		if strings.HasSuffix(entry, "*") {
			if MatchCustomRule(argv, entry) {
				return true
			}
			continue
		}
		if hasPrefix(argv, strings.Fields(entry)) {
			return true
		}
	}
	return false
}
