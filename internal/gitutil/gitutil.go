// Package gitutil holds the safety helpers shared by the gitread and
// gitwrite packages: the repository-local config guard, the environment
// denylist and the revision-name validator.
package gitutil

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

// MaxOutputBytes caps what one git command may contribute to a tool reply.
const MaxOutputBytes = 256 << 10

// CappedBuffer is an io.Writer that keeps at most limit bytes. Output past the
// limit is discarded, but Write still reports the full length so exec does not
// fail on a short write.
type CappedBuffer struct {
	mu        sync.Mutex
	buf       strings.Builder
	limit     int
	truncated bool
}

// NewCappedBuffer returns a CappedBuffer with the given byte limit.
func NewCappedBuffer(limit int) *CappedBuffer { return &CappedBuffer{limit: limit} }

func (b *CappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	remaining := b.limit - b.buf.Len()
	if remaining > 0 {
		if len(p) <= remaining {
			b.buf.Write(p)
		} else {
			b.buf.Write(p[:remaining])
			b.truncated = true
		}
	} else if len(p) > 0 {
		b.truncated = true
	}
	return len(p), nil
}

// String returns the bytes kept so far.
func (b *CappedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// Truncated reports whether output was discarded.
func (b *CappedBuffer) Truncated() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.truncated
}

// UntrustedLocalKeys matches .git/config keys that could run a program,
// redirect a remote or pull in another config file. The user's global and
// system config are trusted; .git/config can be written by anything in the
// workspace. Git lowercases section and variable names in --list output.
var UntrustedLocalKeys = []*regexp.Regexp{
	regexp.MustCompile(`^core\.(sshcommand|askpass|gitproxy|fsmonitor|editor|pager|attributesfile|excludesfile|alternaterefscommand|worktree)$`),
	regexp.MustCompile(`^credential\.(.+\.)?helper$`),
	regexp.MustCompile(`^url\..+\.(insteadof|pushinsteadof)$`),
	regexp.MustCompile(`^remote\..+\.(uploadpack|receivepack)$`),
	regexp.MustCompile(`^filter\..+\.(clean|smudge|process)$`),
	regexp.MustCompile(`^diff\.(external|.+\.(textconv|command))$`),
	regexp.MustCompile(`^merge\..+\.driver$`),
	regexp.MustCompile(`^gpg\.(.+\.)?program$`),
	regexp.MustCompile(`^tar\..+\.command$`),
	regexp.MustCompile(`^include\.`),
	regexp.MustCompile(`^includeif\.`),
	// Network steering: a repo can point fetch/push at a proxy that reads
	// credentials, disable TLS verification, or inject headers. URL-scoped
	// variants (`http.<url>.*`) are covered by the optional subsection.
	regexp.MustCompile(`^http\.(.+\.)?(proxy|extraheader|sslverify|sslcainfo|sslcapath)$`),
	regexp.MustCompile(`^remote\..+\.proxy$`),
	// --local reads .git/config only; this extension adds config.worktree,
	// which applies to every command but is never scanned by the guard.
	regexp.MustCompile(`^extensions\.worktreeconfig$`),
}

// CheckLocalConfig refuses to run when the repository's own config sets a
// key from UntrustedLocalKeys. Without this guard, filter drivers listed in
// .gitattributes would execute programs during ordinary index/worktree
// operations. Keys belonging to a plain git-lfs install are refused by the
// same rule on purpose: the key names cannot be told apart from a hostile
// `filter.lfs.*` written by anything in the workspace. Operators who need
// git-lfs in a workspace should move the filter config to the global git
// config, which is trusted, as the message below explains.
var (
	gitBinOnce sync.Once
	gitBinPath string
	gitBinErr  error
)

// LookPathGit caches and returns the path to the git executable.
func LookPathGit() (string, error) {
	gitBinOnce.Do(func() {
		gitBinPath, gitBinErr = exec.LookPath("git")
	})
	return gitBinPath, gitBinErr
}

func CheckLocalConfig(ctx context.Context, root string) error {
	bin, err := LookPathGit()
	if err != nil {
		// The caller surfaces a missing git binary by itself; do not
		// block on the guard failing here.
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cmd := exec.CommandContext(ctx, bin, "config", "--local", "--name-only", "--list")
	cmd.Dir = root
	cmd.Env = append(SanitizeEnv(os.Environ()), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	cmd.WaitDelay = 5 * time.Second
	Detach(cmd)
	stderr := NewCappedBuffer(MaxOutputBytes)
	cmd.Stderr = stderr
	// Cap stdout: .git/config is workspace-writable and a huge config must
	// not buffer unbounded output on every git tool call.
	stdout := NewCappedBuffer(MaxOutputBytes)
	cmd.Stdout = stdout
	err = cmd.Run()
	if err != nil {
		// Exit code 1 means the local config has no entries (or does not exist).
		// Any timeout/cancellation or unexpected execution failure fails closed.
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 1 {
			return nil
		}
		errMsg := strings.TrimSpace(stderr.String())
		lowErr := strings.ToLower(errMsg)
		if errors.As(err, &ee) && ee.ExitCode() == 128 &&
			(strings.Contains(lowErr, "git repository") || strings.Contains(lowErr, "no such file or directory")) {
			return nil
		}
		if ctx.Err() != nil {
			return fmt.Errorf("check local git config: %w", ctx.Err())
		}
		if errMsg != "" {
			return fmt.Errorf("check local git config: %w: %s", err, errMsg)
		}
		return fmt.Errorf("check local git config: %w", err)
	}
	if stdout.Truncated() {
		return fmt.Errorf("check local git config: .git/config output exceeds %d bytes; refusing to run", MaxOutputBytes)
	}
	var bad []string
	for _, key := range strings.Split(stdout.String(), "\n") {
		key = strings.TrimSpace(key)
		low := strings.ToLower(key)
		if low == "" {
			continue
		}
		for _, re := range UntrustedLocalKeys {
			if re.MatchString(low) {
				bad = append(bad, key)
				break
			}
		}
	}
	if len(bad) == 0 {
		return nil
	}
	return fmt.Errorf("refusing to run: the repository's own config (.git/config) sets %s, which could run a program, redirect credentials or pull in more config. Put such settings in your global git config (~/.gitconfig) instead and remove them here with `git config --local --unset <key>`", strings.Join(bad, ", "))
}

// envDenylist names environment variables that can redirect git to a
// different repository or inject configuration (equivalent to passing -c
// flags) without writing .git/config.
var envDenylist = map[string]bool{
	"GIT_DIR":                          true,
	"GIT_WORK_TREE":                    true,
	"GIT_INDEX_FILE":                   true,
	"GIT_COMMON_DIR":                   true,
	"GIT_CEILING_DIRECTORIES":          true,
	"GIT_OBJECT_DIRECTORY":             true,
	"GIT_ALTERNATE_OBJECT_DIRECTORIES": true,
	"GIT_EXTERNAL_DIFF":                true,
	"GIT_EXEC_PATH":                    true,
	"GIT_TEMPLATE_DIR":                 true,
	"GIT_SSH":                          true,
	"GIT_SSH_COMMAND":                  true,
	"GIT_SSH_VARIANT":                  true,
	"GIT_ASKPASS":                      true,
	"GIT_PROXY_COMMAND":                true,
	"SSH_ASKPASS":                      true,
	"LD_PRELOAD":                       true,
	"DYLD_INSERT_LIBRARIES":            true,
	"GIT_CONFIG_PARAMETERS":            true,
	"GIT_CONFIG_GLOBAL":                true,
	"GIT_CONFIG_SYSTEM":                true,
	"GIT_CONFIG_NOSYSTEM":              true,
	"GIT_CONFIG_COUNT":                 true,
}

// SanitizeEnv returns env with git steering variables removed. GIT_CONFIG_
// KEY_n and GIT_CONFIG_VALUE_n use numbered suffixes and are dropped as a
// group.
func SanitizeEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		upper := strings.ToUpper(key)
		if envDenylist[upper] {
			continue
		}
		if strings.HasPrefix(upper, "GIT_CONFIG_KEY_") || strings.HasPrefix(upper, "GIT_CONFIG_VALUE_") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// ValidRef accepts ordinary revision names only: letters, digits and
// . _ / - ~ ^ @ with no leading dash and no ".." anywhere (so a revision
// range such as "main..origin/main" can never be smuggled in).
func ValidRef(ref string) error {
	if ref == "" || strings.HasPrefix(ref, "-") || len(ref) > 100 ||
		strings.Contains(ref, "..") {
		return fmt.Errorf("invalid ref %q", ref)
	}
	for _, c := range ref {
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			strings.ContainsRune("._/-~^@", c)
		if !ok {
			return fmt.Errorf("invalid ref %q", ref)
		}
	}
	return nil
}
