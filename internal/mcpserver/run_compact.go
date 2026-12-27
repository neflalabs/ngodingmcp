package mcpserver

// Compact rendering for run_command output. run_command is the only tool that
// can return an arbitrarily large transcript (test logs, build output), and
// every byte stays in the model context for the rest of the session. The
// default result therefore keeps failing test output plus one summary line per
// package, and for other commands the first and last few lines. full=true
// returns the untouched output.

import (
	"fmt"
	"path/filepath"
	"strings"
)

const (
	// compactHeadLines and compactTailLines bound a non-go-test transcript.
	compactHeadLines = 40
	compactTailLines = 40
	// compactMinLines leaves short output untouched; below this the saving
	// does not justify the extra note.
	compactMinLines = compactHeadLines + compactTailLines
)

// compactRunOutput shortens a command transcript. compacted is false when the
// output was returned unchanged.
func compactRunOutput(argv []string, output string) (text string, compacted bool) {
	return compactRunOutputWithLimits(argv, output, compactHeadLines, compactTailLines)
}

// compactRunOutputWithLimits shortens a command transcript using command-aware
// RTK filters first, falling back to head+tail truncation with the given limits.
func compactRunOutputWithLimits(argv []string, output string, headLines, tailLines int) (text string, compacted bool) {
	trimmed := strings.TrimSuffix(output, "\n")
	if strings.TrimSpace(trimmed) == "" {
		return output, false
	}
	if headLines <= 0 {
		headLines = compactHeadLines
	}
	if tailLines <= 0 {
		tailLines = compactTailLines
	}
	lines := strings.Split(trimmed, "\n")
	if len(lines) <= headLines+tailLines {
		return output, false
	}
	if isGoTestCommand(argv) {
		if kept, ok := compactGoTest(lines); ok {
			return strings.Join(kept, "\n") + "\n", true
		}
		// go test output is already one summary line per package; cutting
		// it in half would hide which packages ran.
		if goTestSummariesOnly(lines) {
			return output, false
		}
	}
	if isBunTestCommand(argv) {
		if kept, ok := compactBunTest(lines); ok {
			return strings.Join(kept, "\n") + "\n", true
		}
	}
	omitted := len(lines) - headLines - tailLines
	var b strings.Builder
	for _, line := range lines[:headLines] {
		b.WriteString(line)
		b.WriteByte('\n')
	}
	fmt.Fprintf(&b, "... %d lines omitted ...\n", omitted)
	for _, line := range lines[len(lines)-tailLines:] {
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String(), true
}

func isGoTestCommand(argv []string) bool {
	return len(argv) >= 2 && filepath.Base(argv[0]) == "go" && argv[1] == "test"
}

func isBunTestCommand(argv []string) bool {
	return len(argv) >= 2 && filepath.Base(argv[0]) == "bun" && argv[1] == "test"
}

// compactBunTest keeps the header, failing test blocks with their file header,
// and final summary lines while dropping passing test lines. ok=false means no
// bun test failure/summary markers were found, so the caller should fall back.
func compactBunTest(lines []string) (kept []string, ok bool) {
	keep := make([]bool, len(lines))
	changed := false
	inFail := false
	lastFileHeader := -1
	for i, line := range lines {
		t := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(t, "bun test "):
			keep[i] = true
		case strings.HasSuffix(t, ":") && (strings.Contains(t, ".test.") || strings.Contains(t, ".spec.")):
			lastFileHeader = i
			inFail = false
		case strings.HasPrefix(t, "(pass) "):
			changed = true
			inFail = false
		case strings.HasPrefix(t, "(fail) "):
			changed = true
			inFail = true
			if lastFileHeader >= 0 {
				keep[lastFileHeader] = true
			}
			keep[i] = true
		case strings.HasPrefix(t, "Ran ") && strings.Contains(t, "tests across"):
			keep[i] = true
			inFail = false
		case strings.Contains(t, " pass") && len(strings.Fields(t)) == 2 && strings.HasSuffix(t, " pass"):
			keep[i] = true
			inFail = false
		case strings.Contains(t, " fail") && len(strings.Fields(t)) == 2 && strings.HasSuffix(t, " fail"):
			keep[i] = true
			inFail = false
		case inFail:
			if t == "" {
				inFail = false
			} else {
				keep[i] = true
			}
		}
	}
	if !changed {
		return nil, false
	}
	kept = make([]string, 0, len(lines))
	for i, line := range lines {
		if keep[i] {
			kept = append(kept, line)
		}
	}
	if len(kept) == 0 {
		return nil, false
	}
	return kept, true
}

// parse modes for compactGoTest.
const (
	goTestBuildErrors = iota + 1 // keep every line after a "# package" header
	goTestFailDetail             // keep indented failure detail lines
	goTestPanic                  // keep the whole panic trace
)

// compactGoTest keeps package summary lines (ok, FAIL, ?) and the blocks of
// failing tests, dropping passing verbose output. ok=false means the output
// had no failure marker, so the caller should use another strategy.
func compactGoTest(lines []string) (kept []string, ok bool) {
	keep := make([]bool, len(lines))
	changed := false
	mode := 0
	runStarts := make(map[string]int)
	for i, line := range lines {
		t := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(t, "=== RUN"), strings.HasPrefix(t, "=== PAUSE"), strings.HasPrefix(t, "=== CONT"):
			if fields := strings.Fields(t); len(fields) >= 3 {
				runStarts[fields[2]] = i
			}
			mode = 0
		case strings.HasPrefix(t, "--- FAIL:"):
			changed = true
			name := ""
			if fields := strings.Fields(t); len(fields) >= 3 {
				name = fields[2]
			}
			if rs, ok := runStarts[name]; ok && rs >= 0 && rs < i {
				for j := rs; j <= i; j++ {
					keep[j] = true
				}
				delete(runStarts, name)
			} else {
				keep[i] = true
			}
			mode = goTestFailDetail
		case strings.HasPrefix(t, "--- PASS:"), strings.HasPrefix(t, "--- SKIP:"):
			if fields := strings.Fields(t); len(fields) >= 3 {
				delete(runStarts, fields[2])
			}
			mode = 0
		case strings.HasPrefix(t, "ok "), strings.HasPrefix(t, "ok\t"), strings.HasPrefix(t, "? "), t == "PASS":
			keep[i] = true
		case strings.HasPrefix(t, "FAIL"):
			changed = true
			keep[i] = true
			if mode != goTestPanic && mode != goTestBuildErrors {
				mode = 0
			}
		case strings.HasPrefix(line, "# "):
			changed = true
			keep[i] = true
			mode = goTestBuildErrors
		case strings.HasPrefix(t, "panic:"), strings.HasPrefix(t, "fatal error:"):
			changed = true
			keep[i] = true
			mode = goTestPanic
		default:
			switch mode {
			case goTestBuildErrors, goTestPanic:
				keep[i] = true
			case goTestFailDetail:
				if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
					keep[i] = true
				} else if t != "" {
					mode = 0
				}
			}
		}
	}
	if !changed {
		return nil, false
	}
	kept = make([]string, 0, len(lines))
	for i, line := range lines {
		if keep[i] {
			kept = append(kept, line)
		}
	}
	if len(kept) == 0 {
		return nil, false
	}
	return kept, true
}

// goTestSummariesOnly reports whether every non-empty line is a package
// summary (ok / FAIL / no test files), i.e. the output is already compact.
func goTestSummariesOnly(lines []string) bool {
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		if !strings.HasPrefix(t, "ok ") && !strings.HasPrefix(t, "ok\t") &&
			!strings.HasPrefix(t, "? ") && !strings.HasPrefix(t, "FAIL") && t != "PASS" {
			return false
		}
	}
	return true
}
