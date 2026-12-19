package changehistory

import (
	"bytes"
	"fmt"
	"strings"
)

const (
	// MaxSnapshotBytes caps how many bytes per side are diffed.
	MaxSnapshotBytes = 128 << 10 // 128 KiB
	// MaxDiffBytes caps the stored unified diff text length.
	MaxDiffBytes = 64 << 10 // 64 KiB
	diffContext  = 3
)

// IsBinary reports whether data looks like a binary file (contains a NUL byte).
func IsBinary(data []byte) bool {
	return bytes.IndexByte(data, 0) >= 0
}

// DiffResult holds the unified diff output and metadata for a file change.
type DiffResult struct {
	Diff      string
	Added     int
	Removed   int
	Truncated bool
	Binary    bool
}

// ComputeDiffWithMeta generates a compact unified diff (3 lines of context) along
// with line counts, truncation state, and binary file detection.
func ComputeDiffWithMeta(oldPath, newPath string, oldData, newData []byte) DiffResult {
	if IsBinary(oldData) || IsBinary(newData) {
		return DiffResult{Binary: true}
	}
	var truncated bool
	if len(oldData) > MaxSnapshotBytes {
		oldData = oldData[:MaxSnapshotBytes]
		truncated = true
	}
	if len(newData) > MaxSnapshotBytes {
		newData = newData[:MaxSnapshotBytes]
		truncated = true
	}

	oldLines := splitLines(string(oldData))
	newLines := splitLines(string(newData))

	// Fast path: identical content.
	if len(oldLines) == len(newLines) {
		same := true
		for i := range oldLines {
			if oldLines[i] != newLines[i] {
				same = false
				break
			}
		}
		if same {
			return DiffResult{Truncated: truncated}
		}
	}

	// Trim common prefix and suffix to keep LCS table small and fast.
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	oldEnd := len(oldLines)
	newEnd := len(newLines)
	for oldEnd > prefix && newEnd > prefix && oldLines[oldEnd-1] == newLines[newEnd-1] {
		oldEnd--
		newEnd--
	}

	type editOp struct {
		kind byte // ' ', '-', '+'
		text string
		oldN int // 1-based line number in old file
		newN int // 1-based line number in new file
	}

	var ops []editOp
	var added, removed int
	// Leading context before changed block.
	ctxStart := prefix - diffContext
	if ctxStart < 0 {
		ctxStart = 0
	}
	for i := ctxStart; i < prefix; i++ {
		ops = append(ops, editOp{kind: ' ', text: oldLines[i], oldN: i + 1, newN: i + 1})
	}

	midOld := oldLines[prefix:oldEnd]
	midNew := newLines[prefix:newEnd]

	// Guard against huge quadratic DP on very large changed blocks.
	if len(midOld)*len(midNew) > 400_000 {
		truncated = true
		for i, line := range midOld {
			ops = append(ops, editOp{kind: '-', text: line, oldN: prefix + i + 1})
			removed++
		}
		for j, line := range midNew {
			ops = append(ops, editOp{kind: '+', text: line, newN: prefix + j + 1})
			added++
		}
	} else {
		m, n := len(midOld), len(midNew)
		// Compute LCS length table bottom-up using a single flat int32 slice
		// to halve memory footprint and avoid m+1 slice allocations.
		stride := n + 1
		dp := make([]int32, (m+1)*stride)
		for i := m - 1; i >= 0; i-- {
			row := i * stride
			next := row + stride
			for j := n - 1; j >= 0; j-- {
				if midOld[i] == midNew[j] {
					dp[row+j] = dp[next+j+1] + 1
				} else if dp[next+j] >= dp[row+j+1] {
					dp[row+j] = dp[next+j]
				} else {
					dp[row+j] = dp[row+j+1]
				}
			}
		}
		i, j := 0, 0
		for i < m && j < n {
			if midOld[i] == midNew[j] {
				ops = append(ops, editOp{kind: ' ', text: midOld[i], oldN: prefix + i + 1, newN: prefix + j + 1})
				i++
				j++
			} else if dp[(i+1)*stride+j] >= dp[i*stride+j+1] {
				ops = append(ops, editOp{kind: '-', text: midOld[i], oldN: prefix + i + 1})
				removed++
				i++
			} else {
				ops = append(ops, editOp{kind: '+', text: midNew[j], newN: prefix + j + 1})
				added++
				j++
			}
		}
		for ; i < m; i++ {
			ops = append(ops, editOp{kind: '-', text: midOld[i], oldN: prefix + i + 1})
			removed++
		}
		for ; j < n; j++ {
			ops = append(ops, editOp{kind: '+', text: midNew[j], newN: prefix + j + 1})
			added++
		}
	}

	// Trailing context after changed block.
	ctxEnd := oldEnd + diffContext
	if ctxEnd > len(oldLines) {
		ctxEnd = len(oldLines)
	}
	for k := 0; k < ctxEnd-oldEnd; k++ {
		ops = append(ops, editOp{kind: ' ', text: oldLines[oldEnd+k], oldN: oldEnd + k + 1, newN: newEnd + k + 1})
	}

	if oldPath == "" {
		oldPath = "/dev/null"
	} else {
		oldPath = "a/" + oldPath
	}
	if newPath == "" {
		newPath = "/dev/null"
	} else {
		newPath = "b/" + newPath
	}

	var b strings.Builder
	fmt.Fprintf(&b, "--- %s\n+++ %s\n", oldPath, newPath)

	// Group operations into hunks separated by more than 2*diffContext unchanged lines.
	type hunkRange struct{ start, end int }
	var hunks []hunkRange
	inHunk := false
	hStart := 0
	lastChange := -1
	for idx, op := range ops {
		if op.kind != ' ' {
			if !inHunk {
				inHunk = true
				hStart = idx - diffContext
				if hStart < 0 {
					hStart = 0
				}
			}
			lastChange = idx
		} else if inHunk && idx-lastChange > diffContext*2 {
			hEnd := lastChange + diffContext + 1
			if hEnd > len(ops) {
				hEnd = len(ops)
			}
			hunks = append(hunks, hunkRange{hStart, hEnd})
			inHunk = false
		}
	}
	if inHunk {
		hEnd := lastChange + diffContext + 1
		if hEnd > len(ops) {
			hEnd = len(ops)
		}
		hunks = append(hunks, hunkRange{hStart, hEnd})
	}

	for _, h := range hunks {
		var oldStart, oldCount, newStart, newCount int
		for _, op := range ops[h.start:h.end] {
			if op.kind != '+' {
				if oldStart == 0 {
					oldStart = op.oldN
				}
				oldCount++
			}
			if op.kind != '-' {
				if newStart == 0 {
					newStart = op.newN
				}
				newCount++
			}
		}
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", oldStart, oldCount, newStart, newCount)
		for _, op := range ops[h.start:h.end] {
			b.WriteByte(op.kind)
			b.WriteString(op.text)
			b.WriteByte('\n')
			if b.Len() >= MaxDiffBytes {
				truncated = true
				b.WriteString("... (diff truncated)\n")
				return DiffResult{
					Diff:      b.String(),
					Added:     added,
					Removed:   removed,
					Truncated: truncated,
				}
			}
		}
	}

	return DiffResult{
		Diff:      b.String(),
		Added:     added,
		Removed:   removed,
		Truncated: truncated,
	}
}

// ComputeDiff generates a compact unified diff (3 lines of context) along with
// added/removed line counts and whether the diff was truncated.
func ComputeDiff(oldPath, newPath string, oldData, newData []byte) (diffText string, added, removed int, truncated bool) {
	res := ComputeDiffWithMeta(oldPath, newPath, oldData, newData)
	return res.Diff, res.Added, res.Removed, res.Truncated
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	lines := strings.Split(s, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}
