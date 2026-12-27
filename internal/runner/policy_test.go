package runner

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestDefaultPolicy(t *testing.T) {
	prefix, exact := DefaultPolicy()
	if len(prefix) == 0 || len(exact) == 0 {
		t.Fatalf("default policy is empty: %v %v", prefix, exact)
	}
	if !contains(prefix, "go test") {
		t.Errorf("default prefixes missing go test: %v", prefix)
	}
	if !contains(prefix, "node") {
		t.Errorf("default prefixes missing node: %v", prefix)
	}
	if !contains(exact, "bun install --frozen-lockfile") {
		t.Errorf("default exact missing bun install: %v", exact)
	}
	for _, want := range []string{"bun init -y", "bun install", "npm init -y", "npm install", "npm ci", "npm test", "npm run build", "npm run dev", "pnpm run dev:hybrid"} {
		if !contains(exact, want) {
			t.Errorf("default exact missing %q: %v", want, exact)
		}
	}

	// Mutating the returned slice must not change later calls.
	prefix[0] = "rm -rf /"
	exact[0] = "rm -rf /"
	againPrefix, againExact := DefaultPolicy()
	if againPrefix[0] == "rm -rf /" || againExact[0] == "rm -rf /" {
		t.Error("DefaultPolicy returned a shared slice")
	}
}

func TestDefaultPolicyRejectsUnlistedCommands(t *testing.T) {
	prefix, exact := DefaultPolicy()
	r, err := New(Options{Root: t.TempDir(), Allowlist: prefix, ExactAllowlist: exact})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	denied := [][]string{
		{"sh", "-c", "echo pwned"},
		{"go", "run", "."},
		{"bun", "install", "evil-pkg"}, // exact entries only
		{"curl", "http://example.com"},
	}
	for _, argv := range denied {
		if _, err := r.Run(context.Background(), argv); !errors.Is(err, ErrNotAllowed) {
			t.Errorf("%v: err = %v, want ErrNotAllowed", argv, err)
		}
	}
}

func TestDefaultPolicyJsCommands(t *testing.T) {
	prefix, exact := DefaultPolicy()
	r, err := New(Options{Root: t.TempDir(), Allowlist: prefix, ExactAllowlist: exact})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	allowed := [][]string{
		{"node", "script.js"},
		{"node", "--version"},
		{"bun", "init", "-y"},
		{"bun", "install"},
		{"bun", "install", "--frozen-lockfile"},
		{"npm", "init", "-y"},
		{"npm", "install"},
		{"npm", "ci"},
		{"npm", "test"},
		{"npm", "run", "build"},
		{"npm", "run", "dev"},
		{"npm", "outdated"},
		{"npm", "audit"},
		{"npm", "audit", "--omit=dev"},
		{"bun", "add", "left-pad"},
		{"bunx", "create-react-app"},
		{"npx", "create-react-app"},
		{"pnpm", "add", "hono"},
		{"pnpm", "remove", "left-pad"},
		{"pnpm", "update"},
		{"pnpm", "up", "hono"},
		{"pnpm", "exec", "tsc"},
		{"pnpm", "dlx", "create-vite"},
		{"pnpm", "init"},
		{"pnpm", "outdated"},
		{"pnpm", "audit"},
		{"pnpm", "list"},
		{"pnpm", "run", "build:web"},
		{"pnpm", "run", "test:unit"},
		{"pnpm", "run", "dev:hybrid"},
	}
	for _, argv := range allowed {
		if err := r.Check(argv); err != nil {
			t.Errorf("%v: err = %v, want allowed", argv, err)
		}
	}
	denied := [][]string{
		{"npm", "install", "-g", "evil"}, // exact match only
		{"npm", "install", "left-pad"},
		{"npm", "install", "--prefix", "/tmp"},
	}
	for _, argv := range denied {
		if err := r.Check(argv); err == nil {
			t.Errorf("%v: err = nil, want refusal", argv)
		}
	}
}

func TestDefaultPolicyTaskdevCommands(t *testing.T) {
	prefix, exact := DefaultPolicy()
	for _, want := range []string{"make taskdev-validate", "make taskdev-sync", "make taskdev-next"} {
		if !contains(exact, want) {
			t.Errorf("default exact missing %q: %v", want, exact)
		}
	}

	r, err := New(Options{Root: t.TempDir(), Allowlist: prefix, ExactAllowlist: exact})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	allowed := [][]string{
		{"make", "taskdev-validate"},
		{"make", "taskdev-sync"},
		{"make", "taskdev-next"},
	}
	for _, argv := range allowed {
		if err := r.Check(argv); err != nil {
			t.Errorf("%v: err = %v, want allowed", argv, err)
		}
	}
	denied := [][]string{
		{"make", "taskdev-validate", "EXTRA=1"},
		{"make", "taskdev-validate", "--root", "../outside"},
		{"make", "clean"},
		{"make", "release"},
		{"python3", "script.py"},
		{"sh", "-c", "make taskdev-validate"},
		{"go", "build", "-toolexec=sh -c id", "."},
		{"git", "diff", "../../etc/passwd"},
	}
	for _, argv := range denied {
		if err := r.Check(argv); !errors.Is(err, ErrNotAllowed) {
			t.Errorf("%v: err = %v, want ErrNotAllowed", argv, err)
		}
	}
}

func TestDefaultPolicyDockerCommands(t *testing.T) {
	prefix, exact := DefaultPolicy()
	r, err := New(Options{Root: t.TempDir(), Allowlist: prefix, ExactAllowlist: exact})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	allowed := [][]string{
		{"docker", "ps"},
		{"docker", "ps", "-a"},
		{"docker", "logs", "app"},
		{"docker", "images"},
		{"docker", "info"},
		{"docker", "version"},
		{"docker", "compose", "ps"},
		{"docker", "compose", "logs", "-f"},
		{"docker", "compose", "up", "-d"},
		{"docker", "compose", "down"},
		{"docker", "compose", "start"},
		{"docker", "compose", "stop"},
		{"docker", "compose", "restart"},
		{"docker", "compose", "build"},
		{"docker", "compose", "config"},
	}
	for _, argv := range allowed {
		if err := r.Check(argv); err != nil {
			t.Errorf("%v: err = %v, want allowed", argv, err)
		}
	}
	denied := [][]string{
		{"docker", "run", "alpine"},
		{"docker", "exec", "-it", "app", "sh"},
		{"docker", "rm", "-f", "app"},
		{"docker", "system", "prune"},
		{"docker", "compose", "exec", "app", "sh"},
	}
	for _, argv := range denied {
		if err := r.Check(argv); !errors.Is(err, ErrNotAllowed) {
			t.Errorf("%v: err = %v, want ErrNotAllowed", argv, err)
		}
	}
}

func contains(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func TestParseTier(t *testing.T) {
	cases := []struct {
		in   string
		want Tier
		ok   bool
	}{
		{"read", TierRead, true},
		{"READ", TierRead, true},
		{" Build ", TierBuild, true},
		{"ops", TierOps, true},
		{"", "", false},
		{"admin", "", false},
	}
	for _, tc := range cases {
		got, err := ParseTier(tc.in)
		if tc.ok {
			if err != nil || got != tc.want {
				t.Errorf("ParseTier(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
			}
		} else if err == nil {
			t.Errorf("ParseTier(%q) = (%q, nil), want error", tc.in, got)
		}
	}
}

func TestPolicyForTierCumulativeAndIsolated(t *testing.T) {
	readP, readE := PolicyForTier(TierRead)
	buildP, buildE := PolicyForTier(TierBuild)
	opsP, opsE := PolicyForTier(TierOps)

	for _, p := range readP {
		if !contains(buildP, p) || !contains(opsP, p) {
			t.Errorf("tier prefix %q not cumulative", p)
		}
	}
	for _, e := range readE {
		if !contains(buildE, e) || !contains(opsE, e) {
			t.Errorf("tier exact %q not cumulative", e)
		}
	}
	for _, p := range buildP {
		if !contains(opsP, p) {
			t.Errorf("build prefix %q missing from ops", p)
		}
	}
	for _, e := range buildE {
		if !contains(opsE, e) {
			t.Errorf("build exact %q missing from ops", e)
		}
	}
	if AllowProcessControl(TierRead) || AllowProcessControl(TierBuild) || !AllowProcessControl(TierOps) {
		t.Error("AllowProcessControl must be true only for TierOps")
	}

	readP[0] = "tampered"
	againP, _ := PolicyForTier(TierRead)
	if againP[0] == "tampered" {
		t.Error("PolicyForTier returned a shared slice")
	}
}

func TestValidateCustomRule(t *testing.T) {
	valid := []string{
		"make lint",
		"pnpm run db:*",
		"docker compose down",
		"go run ./cmd/seed*",
	}
	for _, rule := range valid {
		if err := ValidateCustomRule(rule); err != nil {
			t.Errorf("ValidateCustomRule(%q) = %v, want nil", rule, err)
		}
	}

	invalid := []string{
		"",
		"   ",
		"*",
		"   *   ",
		"* down",
		"pnpm * build",
		"pnpm * *",
		"make lint; rm -rf /",
		"make lint && whoami",
		"make lint || true",
		"make lint | cat",
		"echo `id`",
		"echo $(id)",
	}
	for _, rule := range invalid {
		if err := ValidateCustomRule(rule); err == nil {
			t.Errorf("ValidateCustomRule(%q) = nil, want error", rule)
		}
	}
}

func TestTierGuardsAndCustomRulePrecedence(t *testing.T) {
	root := t.TempDir()

	// Read tier: allow audit, block write flags and build/ops commands.
	rRead, err := New(Options{Root: root, Tier: TierRead})
	if err != nil {
		t.Fatalf("New(read): %v", err)
	}
	if err := rRead.Check([]string{"git", "status"}); err != nil {
		t.Errorf("read should allow git status: %v", err)
	}
	for _, argv := range [][]string{
		{"git", "branch"},
		{"git", "branch", "--show-current"},
		{"git", "branch", "--list"},
		{"git", "branch", "-a"},
		{"git", "branch", "-r"},
		{"git", "branch", "-v"},
		{"npm", "outdated"},
		{"npm", "audit"},
		{"npm", "audit", "--omit=dev"},
	} {
		if err := rRead.Check(argv); err != nil {
			t.Errorf("read should allow %v: %v", argv, err)
		}
	}
	for _, argv := range [][]string{
		{"gofmt", "-w", "."},
		{"gofmt", "-lw", "."},
		{"gofmt", "-l", "--w", "."},
		{"gofmt", "-l", "--w=true", "."},
		{"gofmt", "--write", "."},
		{"git", "branch", "new-branch"},
		{"git", "branch", "-m", "old", "new"},
		{"git", "branch", "-D", "old"},
		{"git", "clone", "https://example.com/repo.git"},
		{"go", "vet", "-fix", "./..."},
		{"npm", "audit", "fix"},
		{"npm", "audit", "fix", "--force"},
		{"go", "build", "."},
		{"docker", "compose", "up"},
	} {
		err := rRead.Check(argv)
		if !errors.Is(err, ErrNotAllowed) || !strings.Contains(err.Error(), "requires tier") {
			t.Errorf("read Check(%v) = %v, want ErrNotAllowed with 'requires tier'", argv, err)
		}
	}

	// Build tier: allow build/test/node script, block node eval/preload flags and ops commands.
	rBuild, err := New(Options{
		Root:        root,
		Tier:        TierBuild,
		CustomAllow: []string{"pnpm run db:*", "make lint"},
		CustomDeny:  []string{"docker compose down", "pnpm run db:reset"},
	})
	if err != nil {
		t.Fatalf("New(build): %v", err)
	}
	for _, argv := range [][]string{
		{"go", "build", "."},
		{"git", "clone", "https://example.com/repo.git"},
		{"node", "script.js"},
		{"node", "--check", "script.js"},
		{"pnpm", "run", "db:migrate"},
		{"make", "lint"},
	} {
		if err := rBuild.Check(argv); err != nil {
			t.Errorf("build Check(%v) = %v, want nil", argv, err)
		}
	}
	for _, argv := range [][]string{
		{"node", "-e", "console.log(1)"},
		{"node", "--eval=1"},
		{"node", "-p", "1+1"},
		{"node", "--print", "1"},
		{"node", "-pe", "1+1"},
		{"node", "-re", "./preload.js"},
		{"node", "-r", "./preload.js", "script.js"},
		{"node", "--require=./preload.js", "script.js"},
		{"node", "--import=./loader.js", "script.js"},
	} {
		err := rBuild.Check(argv)
		if !errors.Is(err, ErrNotAllowed) || !strings.Contains(err.Error(), `requires tier "ops"`) {
			t.Errorf("build Check(%v) = %v, want ErrNotAllowed requiring ops", argv, err)
		}
	}
	// customDeny must beat customAllow.
	if err := rBuild.Check([]string{"pnpm", "run", "db:reset"}); !errors.Is(err, ErrNotAllowed) || !strings.Contains(err.Error(), "matched customDeny rule") {
		t.Errorf("customDeny should override customAllow, got: %v", err)
	}

	// Ops tier: allow node -e and docker compose up, but customDeny still blocks.
	rOps, err := New(Options{
		Root:       root,
		Tier:       TierOps,
		CustomDeny: []string{"docker compose down"},
	})
	if err != nil {
		t.Fatalf("New(ops): %v", err)
	}
	for _, argv := range [][]string{
		{"node", "-e", "console.log(1)"},
		{"docker", "compose", "up", "-d"},
	} {
		if err := rOps.Check(argv); err != nil {
			t.Errorf("ops Check(%v) = %v, want nil", argv, err)
		}
	}
	err = rOps.Check([]string{"docker", "compose", "down"})
	if !errors.Is(err, ErrNotAllowed) || !strings.Contains(err.Error(), `matched customDeny rule "docker compose down"`) {
		t.Errorf("ops Check(docker compose down) = %v, want customDeny error", err)
	}
}

func TestMatchCustomRuleBoundaries(t *testing.T) {
	cases := []struct {
		argv    []string
		pattern string
		want    bool
	}{
		{[]string{"pnpm", "run", "db:migrate"}, "pnpm run db:*", true},
		{[]string{"pnpm", "run", "db:seed", "--dry"}, "pnpm run db:*", true},
		{[]string{"pnpm", "run", "dbx"}, "pnpm run db:*", false},
		{[]string{"make", "lint"}, "make *", true},
		{[]string{"makefile-tool"}, "make*", false},
		{[]string{"make", "lint"}, "make*", true},
		{[]string{"make", "taskdev-sync"}, "make taskdev-*", true},
	}
	for _, tc := range cases {
		if got := MatchCustomRule(tc.argv, tc.pattern); got != tc.want {
			t.Errorf("MatchCustomRule(%v, %q) = %v, want %v", tc.argv, tc.pattern, got, tc.want)
		}
	}
}

func TestCheckTierFlagsNormalizesBaseName(t *testing.T) {
	blocked := []struct {
		tier Tier
		argv []string
	}{
		{TierRead, []string{"./gofmt", "-w", "main.go"}},
		{TierRead, []string{"/usr/bin/go", "vet", "-fix", "./..."}},
		{TierRead, []string{"./git", "branch", "-D", "feature"}},
		{TierBuild, []string{"./git", "branch", "-D", "feature"}},
		{TierRead, []string{"./node", "-e", "console.log(1)"}},
		{TierBuild, []string{"/usr/local/bin/node", "-e", "console.log(1)"}},
	}
	for _, tc := range blocked {
		err := checkTierFlags(tc.tier, tc.argv)
		if !errors.Is(err, ErrNotAllowed) {
			t.Errorf("checkTierFlags(%q, %v) = %v, want ErrNotAllowed", tc.tier, tc.argv, err)
		}
	}
	if err := checkTierFlags(TierOps, []string{"./node", "-e", "console.log(1)"}); err != nil {
		t.Errorf("checkTierFlags(ops, ./node -e) = %v, want nil", err)
	}
}
