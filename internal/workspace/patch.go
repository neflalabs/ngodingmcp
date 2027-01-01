package workspace

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// PatchLine is a single line inside a unified diff hunk.
type PatchLine struct {
	Kind byte   // ' ', '-', '+'
	Text string // line content without trailing '\n'
}

// PatchHunk is one @@ -oldStart,oldCount +newStart,newCount @@ section.
type PatchHunk struct {
	OldStart int
	OldCount int
	NewStart int
	NewCount int
	Lines    []PatchLine
	// NoNewlineOld / NoNewlineNew record "\ No newline at end of file".
	NoNewlineOld bool
	NoNewlineNew bool
}

// PatchFile groups all hunks targeting a single file path.
type PatchFile struct {
	OldPath string
	NewPath string
	Hunks   []PatchHunk
}

// Path returns the target workspace-relative path for this file patch.
func (pf PatchFile) Path() string {
	if pf.NewPath != "" && pf.NewPath != "/dev/null" {
		return pf.NewPath
	}
	return pf.OldPath
}

// PatchFileResult summarizes the outcome of applying a PatchFile.
type PatchFileResult struct {
	Path       string `json:"path"`
	Status     string `json:"status"` // applied | skipped
	Hunks      int    `json:"hunks"`
	Added      int    `json:"added"`
	Removed    int    `json:"removed"`
	HashBefore string `json:"hashBefore,omitempty"`
	HashAfter  string `json:"hashAfter,omitempty"`
	Diff       string `json:"diff,omitempty"`
}

// ParseUnifiedDiff parses a unified diff into per-file patch structures.
func ParseUnifiedDiff(patch string) ([]PatchFile, error) {
	raw := strings.ReplaceAll(patch, "\r\n", "\n")
	lines := strings.Split(raw, "\n")
	// Drop a single trailing empty element produced by a final newline.
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}

	var files []PatchFile
	i := 0
	for i < len(lines) {
		line := lines[i]
		if strings.TrimSpace(line) == "" ||
			strings.HasPrefix(line, "diff --git ") ||
			strings.HasPrefix(line, "index ") ||
			strings.HasPrefix(line, "new file mode ") ||
			strings.HasPrefix(line, "deleted file mode ") ||
			strings.HasPrefix(line, "old mode ") ||
			strings.HasPrefix(line, "new mode ") ||
			strings.HasPrefix(line, "similarity index ") ||
			strings.HasPrefix(line, "rename from ") ||
			strings.HasPrefix(line, "rename to ") {
			i++
			continue
		}

		if !strings.HasPrefix(line, "--- ") {
			return nil, fmt.Errorf("patch line %d: expected '--- ', got %q", i+1, line)
		}
		oldPath := parseDiffPath(strings.TrimPrefix(line, "--- "))
		i++
		if i >= len(lines) || !strings.HasPrefix(lines[i], "+++ ") {
			return nil, fmt.Errorf("patch line %d: expected '+++ ' after '--- '", i+1)
		}
		newPath := parseDiffPath(strings.TrimPrefix(lines[i], "+++ "))
		i++

		pf := PatchFile{OldPath: oldPath, NewPath: newPath}
		for i < len(lines) {
			if strings.HasPrefix(lines[i], "diff --git ") || strings.HasPrefix(lines[i], "--- ") {
				break
			}
			if !strings.HasPrefix(lines[i], "@@ ") {
				if strings.TrimSpace(lines[i]) == "" {
					i++
					continue
				}
				return nil, fmt.Errorf("patch line %d: expected '@@ ', got %q", i+1, lines[i])
			}
			hunk, err := parseHunkHeader(lines[i])
			if err != nil {
				return nil, fmt.Errorf("patch line %d: %w", i+1, err)
			}
			i++

			oldSeen, newSeen := 0, 0
			var lastKind byte
			for i < len(lines) && (oldSeen < hunk.OldCount || newSeen < hunk.NewCount) {
				l := lines[i]
				if strings.HasPrefix(l, `\`) {
					// "\ No newline at end of file"
					switch lastKind {
					case '-':
						hunk.NoNewlineOld = true
					case '+':
						hunk.NoNewlineNew = true
					case ' ':
						hunk.NoNewlineOld = true
						hunk.NoNewlineNew = true
					}
					i++
					continue
				}
				if l == "" {
					return nil, fmt.Errorf("patch line %d: unexpected empty line in hunk for %s", i+1, pf.Path())
				}
				kind := l[0]
				if kind != ' ' && kind != '-' && kind != '+' {
					return nil, fmt.Errorf("patch line %d: invalid hunk line prefix %q in %s", i+1, kind, pf.Path())
				}
				hunk.Lines = append(hunk.Lines, PatchLine{Kind: kind, Text: l[1:]})
				lastKind = kind
				if kind == ' ' || kind == '-' {
					oldSeen++
				}
				if kind == ' ' || kind == '+' {
					newSeen++
				}
				i++
			}
			if oldSeen != hunk.OldCount || newSeen != hunk.NewCount {
				return nil, fmt.Errorf("patch for %s: hunk line count mismatch (got -%d +%d, header -%d +%d)",
					pf.Path(), oldSeen, newSeen, hunk.OldCount, hunk.NewCount)
			}
			// Optional trailing "\ No newline at end of file" marker.
			if i < len(lines) && strings.HasPrefix(lines[i], `\`) {
				switch lastKind {
				case '-':
					hunk.NoNewlineOld = true
				case '+':
					hunk.NoNewlineNew = true
				case ' ':
					hunk.NoNewlineOld = true
					hunk.NoNewlineNew = true
				}
				i++
			}
			pf.Hunks = append(pf.Hunks, hunk)
		}

		if len(pf.Hunks) == 0 {
			return nil, fmt.Errorf("patch for %s contains no hunks", pf.Path())
		}
		files = append(files, pf)
	}

	if len(files) == 0 {
		return nil, errors.New("patch is empty")
	}
	return files, nil
}

func parseDiffPath(raw string) string {
	p := strings.TrimSpace(raw)
	if idx := strings.IndexByte(p, '\t'); idx >= 0 {
		p = strings.TrimSpace(p[:idx])
	}
	if p == "/dev/null" {
		return p
	}
	if strings.HasPrefix(p, "a/") {
		return strings.TrimPrefix(p, "a/")
	}
	return strings.TrimPrefix(p, "b/")
}

func parseHunkHeader(line string) (PatchHunk, error) {
	rest := strings.TrimPrefix(line, "@@ ")
	end := strings.Index(rest, " @@")
	if end < 0 {
		return PatchHunk{}, fmt.Errorf("malformed hunk header %q", line)
	}
	parts := strings.Fields(rest[:end])
	if len(parts) != 2 || !strings.HasPrefix(parts[0], "-") || !strings.HasPrefix(parts[1], "+") {
		return PatchHunk{}, fmt.Errorf("malformed hunk range %q", line)
	}
	oldStart, oldCount, err := parseRange(parts[0][1:])
	if err != nil {
		return PatchHunk{}, fmt.Errorf("old range: %w", err)
	}
	newStart, newCount, err := parseRange(parts[1][1:])
	if err != nil {
		return PatchHunk{}, fmt.Errorf("new range: %w", err)
	}
	return PatchHunk{
		OldStart: oldStart,
		OldCount: oldCount,
		NewStart: newStart,
		NewCount: newCount,
	}, nil
}

func parseRange(s string) (start, count int, err error) {
	startStr, countStr, hasComma := strings.Cut(s, ",")
	start, err = strconv.Atoi(startStr)
	if err != nil || start < 0 {
		return 0, 0, fmt.Errorf("invalid start %q", startStr)
	}
	if !hasComma {
		return start, 1, nil
	}
	count, err = strconv.Atoi(countStr)
	if err != nil || count < 0 {
		return 0, 0, fmt.Errorf("invalid count %q", countStr)
	}
	return start, count, nil
}

// ApplyFilePatch applies pf to content strictly in memory with exact context
// matching (no fuzz). It returns the updated content or an error naming the
// failing hunk.
func ApplyFilePatch(content string, pf PatchFile) (string, error) {
	crlfCount := strings.Count(content, "\r\n")
	lfOnlyCount := strings.Count(content, "\n") - crlfCount
	hasCRLF := crlfCount > 0 && crlfCount >= lfOnlyCount
	if crlfCount > 0 {
		content = strings.ReplaceAll(content, "\r\n", "\n")
	}
	hasTrailingNL := strings.HasSuffix(content, "\n")
	var src []string
	if content != "" {
		src = strings.Split(strings.TrimSuffix(content, "\n"), "\n")
	}

	var out []string
	cursor := 0
	finalTrailingNL := hasTrailingNL || content == ""

	for hi, h := range pf.Hunks {
		startIdx := h.OldStart - 1
		if h.OldCount == 0 && h.OldStart == 0 {
			startIdx = 0
		}
		if startIdx < cursor || startIdx > len(src) {
			return "", fmt.Errorf("%s hunk %d: start line %d out of range (cursor %d, file has %d lines)",
				pf.Path(), hi+1, h.OldStart, cursor+1, len(src))
		}
		out = append(out, src[cursor:startIdx]...)
		idx := startIdx
		for _, pl := range h.Lines {
			switch pl.Kind {
			case ' ':
				if idx >= len(src) || src[idx] != pl.Text {
					got := "<EOF>"
					if idx < len(src) {
						got = src[idx]
					}
					return "", fmt.Errorf("%s hunk %d line %d: context mismatch (got %q, want %q)",
						pf.Path(), hi+1, idx+1, got, pl.Text)
				}
				out = append(out, pl.Text)
				idx++
			case '-':
				if idx >= len(src) || src[idx] != pl.Text {
					got := "<EOF>"
					if idx < len(src) {
						got = src[idx]
					}
					return "", fmt.Errorf("%s hunk %d line %d: delete mismatch (got %q, want %q)",
						pf.Path(), hi+1, idx+1, got, pl.Text)
				}
				idx++
			case '+':
				out = append(out, pl.Text)
			}
		}
		cursor = idx
		if h.NoNewlineNew && cursor == len(src) {
			finalTrailingNL = false
		} else if h.NoNewlineOld && !h.NoNewlineNew && cursor == len(src) {
			finalTrailingNL = true
		}
	}

	out = append(out, src[cursor:]...)
	if len(out) == 0 {
		return "", nil
	}
	res := strings.Join(out, "\n")
	if finalTrailingNL {
		res += "\n"
	}
	if hasCRLF {
		res = strings.ReplaceAll(res, "\n", "\r\n")
	}
	return res, nil
}

// ApplyPatch parses a unified diff and applies it to the workspace atomically
// (all-or-nothing in memory before writing any file). If dryRun is true, no
// files are modified and simulated results are returned. expectedHashes maps
// workspace-relative paths to expected short SHA-256 digests from read_file.
func (w *Workspace) ApplyPatch(patch string, dryRun bool, expectedHashes map[string]string) ([]PatchFileResult, error) {
	parsed, err := ParseUnifiedDiff(patch)
	if err != nil {
		return nil, err
	}

	w.writeMu.Lock()
	defer w.writeMu.Unlock()

	type stagedFile struct {
		rel     string
		oldData string
		newData string
		existed bool
		result  PatchFileResult
	}

	staged := make([]stagedFile, 0, len(parsed))
	seen := make(map[string]bool, len(parsed))
	for _, pf := range parsed {
		rawPath := pf.Path()
		full, err := w.resolve(rawPath)
		if err != nil {
			return nil, fmt.Errorf("patch path %q: %w", rawPath, err)
		}
		rel := w.relPath(full)
		if seen[rel] {
			return nil, fmt.Errorf("duplicate patch target %q", rel)
		}
		seen[rel] = true

		if pf.NewPath == "/dev/null" {
			return nil, fmt.Errorf("file deletion (%s -> /dev/null) is not supported by apply_patch; use delete_path", rel)
		}
		if w.scriptWriteBlocked(full) {
			return nil, fmt.Errorf("patch target %q: %w", rel, ErrScriptLocked)
		}

		isNew := pf.OldPath == "/dev/null"
		var oldContent string
		existed := false
		if !isNew {
			_, oldContent, err = w.readAll(rel)
			if err != nil {
				return nil, fmt.Errorf("read %s: %w", rel, err)
			}
			existed = true
		} else {
			if _, statErr := os.Lstat(full); statErr == nil {
				return nil, fmt.Errorf("new file %s already exists", rel)
			} else if !errors.Is(statErr, os.ErrNotExist) {
				return nil, fmt.Errorf("stat new file %s: %w", rel, statErr)
			}
		}

		hashBefore := ""
		if existed {
			hashBefore = contentHash(oldContent)
		}
		if expectedHashes != nil {
			exp := strings.TrimSpace(expectedHashes[rel])
			if exp == "" {
				exp = strings.TrimSpace(expectedHashes[rawPath])
			}
			if exp != "" {
				if !existed {
					return nil, fmt.Errorf("%w: %s does not exist (expected %s)", ErrHashMismatch, rel, exp)
				}
				if !strings.EqualFold(hashBefore, exp) {
					return nil, fmt.Errorf("%w: %s got %s, expected %s (file changed since read)", ErrHashMismatch, rel, hashBefore, exp)
				}
			}
		}

		newContent, err := ApplyFilePatch(oldContent, pf)
		if err != nil {
			return nil, err
		}

		added, removed := 0, 0
		for _, h := range pf.Hunks {
			for _, l := range h.Lines {
				switch l.Kind {
				case '+':
					added++
				case '-':
					removed++
				}
			}
		}

		status := "applied"
		if existed && newContent == oldContent {
			status = "skipped"
		}
		hashAfter := contentHash(newContent)
		if !existed && newContent == "" {
			hashAfter = contentHash("")
		}

		staged = append(staged, stagedFile{
			rel:     rel,
			oldData: oldContent,
			newData: newContent,
			existed: existed,
			result: PatchFileResult{
				Path:       rel,
				Status:     status,
				Hunks:      len(pf.Hunks),
				Added:      added,
				Removed:    removed,
				HashBefore: hashBefore,
				HashAfter:  hashAfter,
				Diff:       UnifiedDiff(rel, oldContent, newContent),
			},
		})
	}

	results := make([]PatchFileResult, len(staged))
	for i, s := range staged {
		results[i] = s.result
	}
	if dryRun {
		return results, nil
	}

	var applied []stagedFile
	for _, s := range staged {
		if s.result.Status == "skipped" {
			continue
		}
		if _, _, err := w.writeFileLocked(s.rel, s.newData); err != nil {
			// Best-effort rollback of previously written files.
			rolledBack := 0
			var rollbackErrs []string
			for j := len(applied) - 1; j >= 0; j-- {
				prev := applied[j]
				if prev.existed {
					if _, _, rbErr := w.writeFileLocked(prev.rel, prev.oldData); rbErr != nil {
						rollbackErrs = append(rollbackErrs, fmt.Sprintf("%s: %v", prev.rel, rbErr))
						continue
					}
				} else if target, rErr := w.resolve(prev.rel); rErr != nil {
					rollbackErrs = append(rollbackErrs, fmt.Sprintf("%s: %v", prev.rel, rErr))
					continue
				} else if rmErr := os.Remove(target); rmErr != nil {
					rollbackErrs = append(rollbackErrs, fmt.Sprintf("%s: %v", prev.rel, rmErr))
					continue
				}
				rolledBack++
			}
			if len(rollbackErrs) > 0 {
				return nil, fmt.Errorf("write %s: %w (rolled back %d/%d file(s); rollback failed for: %s)",
					s.rel, err, rolledBack, len(applied), strings.Join(rollbackErrs, "; "))
			}
			return nil, fmt.Errorf("write %s: %w (rolled back %d file(s))", s.rel, err, rolledBack)
		}
		applied = append(applied, s)
	}
	return results, nil
}
