package service

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

var runnerToolNames = []string{
	"go",
	"gofmt",
	"staticcheck",
	"node",
	"npm",
	"pnpm",
	"bun",
	"make",
	"git",
}

// detectRunnerPATH builds a deduplicated PATH string that preserves existing
// PATH entries and appends discovered directories containing runner tools
// across common OS and version-manager layouts.
func detectRunnerPATH(currentPATH, home, goRoot, goPath string) string {
	return detectRunnerPATHForGOOS(currentPATH, home, goRoot, goPath, runtime.GOOS)
}

func detectRunnerPATHForGOOS(currentPATH, home, goRoot, goPath, goos string) string {
	var out []string
	seen := make(map[string]struct{})

	add := func(dir string) bool {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return false
		}
		cleaned := filepath.Clean(dir)
		if !filepath.IsAbs(cleaned) {
			return false
		}
		if _, ok := seen[cleaned]; ok {
			return false
		}
		seen[cleaned] = struct{}{}
		out = append(out, cleaned)
		return true
	}

	for _, entry := range filepath.SplitList(currentPATH) {
		add(entry)
	}

	for _, dir := range candidateToolDirs(home, goRoot, goPath, goos) {
		cleaned := filepath.Clean(strings.TrimSpace(dir))
		if cleaned == "" || !filepath.IsAbs(cleaned) {
			continue
		}
		if _, already := seen[cleaned]; already {
			continue
		}
		if dirHasRunnerToolForGOOS(cleaned, goos) {
			add(cleaned)
		}
	}

	return strings.Join(out, string(filepath.ListSeparator))
}

func candidateToolDirs(home, goRoot, goPath, goos string) []string {
	var dirs []string
	seen := make(map[string]struct{})

	appendUnique := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return
		}
		cleaned := filepath.Clean(dir)
		if !filepath.IsAbs(cleaned) {
			return
		}
		if _, ok := seen[cleaned]; ok {
			return
		}
		seen[cleaned] = struct{}{}
		dirs = append(dirs, cleaned)
	}

	if goRoot != "" {
		appendUnique(filepath.Join(goRoot, "bin"))
	}
	if goPath != "" {
		for _, gp := range filepath.SplitList(goPath) {
			if gp != "" {
				appendUnique(filepath.Join(gp, "bin"))
			}
		}
	}

	if goos == "windows" {
		appendUnique(`C:\Program Files\Go\bin`)
		appendUnique(`C:\Program Files\nodejs`)
		if home != "" {
			appendUnique(filepath.Join(home, "go", "bin"))
			appendUnique(filepath.Join(home, ".bun", "bin"))
		}
		return dirs
	}

	for _, d := range []string{
		"/usr/local/go/bin",
		"/opt/go/bin",
		"/usr/local/bin",
		"/opt/homebrew/bin",
		"/opt/homebrew/opt/go/libexec/bin",
		"/home/linuxbrew/.linuxbrew/bin",
		"/usr/bin",
		"/bin",
	} {
		appendUnique(d)
	}

	if home != "" {
		for _, d := range []string{
			filepath.Join(home, "go", "bin"),
			filepath.Join(home, "sdk", "go", "bin"),
			filepath.Join(home, ".go", "bin"),
			filepath.Join(home, ".bun", "bin"),
			filepath.Join(home, ".nvm", "current", "bin"),
			filepath.Join(home, ".asdf", "shims"),
			filepath.Join(home, ".local", "share", "mise", "shims"),
			filepath.Join(home, ".local", "bin"),
		} {
			appendUnique(d)
		}

		// Versioned Go SDKs (e.g. ~/sdk/go1.26.10/bin)
		if matches, err := filepath.Glob(filepath.Join(home, "sdk", "go*", "bin")); err == nil {
			sort.Slice(matches, func(i, j int) bool { return compareVersionPathsDesc(matches[i], matches[j]) })
			for _, m := range matches {
				appendUnique(m)
			}
		}

		// nvm node versions (newest first)
		if matches, err := filepath.Glob(filepath.Join(home, ".nvm", "versions", "node", "*", "bin")); err == nil {
			sort.Slice(matches, func(i, j int) bool { return compareVersionPathsDesc(matches[i], matches[j]) })
			for _, m := range matches {
				appendUnique(m)
			}
		}
	}

	return dirs
}

func compareVersionPathsDesc(a, b string) bool {
	va := parseVersionNums(filepath.Base(filepath.Dir(a)))
	vb := parseVersionNums(filepath.Base(filepath.Dir(b)))
	for i := 0; i < len(va) && i < len(vb); i++ {
		if va[i] != vb[i] {
			return va[i] > vb[i]
		}
	}
	if len(va) != len(vb) {
		return len(va) > len(vb)
	}
	return a > b
}

func parseVersionNums(s string) []int {
	var nums []int
	start := -1
	for i := 0; i <= len(s); i++ {
		isDigit := i < len(s) && s[i] >= '0' && s[i] <= '9'
		if isDigit && start < 0 {
			start = i
		} else if !isDigit && start >= 0 {
			if n, err := strconv.Atoi(s[start:i]); err == nil {
				nums = append(nums, n)
			}
			start = -1
		}
	}
	return nums
}

func dirHasRunnerToolForGOOS(dir, goos string) bool {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	exts := []string{""}
	if goos == "windows" {
		exts = []string{".exe", ".cmd", ".bat", ""}
	}
	for _, tool := range runnerToolNames {
		for _, ext := range exts {
			p := filepath.Join(dir, tool+ext)
			st, err := os.Stat(p)
			if err != nil || st.IsDir() {
				continue
			}
			if goos == "windows" || st.Mode()&0o111 != 0 {
				return true
			}
		}
	}
	return false
}

func pathHasTool(pathEnv, tool, goos string) bool {
	exts := []string{""}
	if goos == "windows" {
		exts = []string{".exe", ".cmd", ".bat", ""}
	}
	for _, dir := range filepath.SplitList(pathEnv) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		for _, ext := range exts {
			p := filepath.Join(dir, tool+ext)
			st, err := os.Stat(p)
			if err != nil || st.IsDir() {
				continue
			}
			if goos == "windows" || st.Mode()&0o111 != 0 {
				return true
			}
		}
	}
	return false
}

func unquoteExecArg(s string) string {
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		s = s[1 : len(s)-1]
	} else {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			if i+1 < len(s) && (s[i+1] == '\\' || s[i+1] == '"') {
				i++
			}
			b.WriteByte(s[i])
		case '%':
			if i+1 < len(s) && s[i+1] == '%' {
				i++
			}
			b.WriteByte('%')
		case '$':
			if i+1 < len(s) && s[i+1] == '$' {
				i++
			}
			b.WriteByte('$')
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func unitPATHFromContent(content string) string {
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "Environment=") {
			continue
		}
		val := strings.TrimPrefix(line, "Environment=")
		val = unquoteExecArg(val)
		if p, ok := strings.CutPrefix(val, "PATH="); ok {
			return p
		}
	}
	return ""
}
