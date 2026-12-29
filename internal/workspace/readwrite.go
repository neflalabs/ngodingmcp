package workspace

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ReadResult is the result of ReadFile.
type ReadResult struct {
	Path       string `json:"path"`
	Content    string `json:"content"`
	StartLine  int    `json:"startLine"`
	EndLine    int    `json:"endLine"`
	TotalLines int    `json:"totalLines"`
	Size       int64  `json:"size"`
	// Hash is a short digest of the whole file, independent of the
	// offset/limit slice. read_file returns it so a later call can pass
	// if_changed_since and skip unchanged content.
	Hash string `json:"hash"`
}

// ErrHashMismatch is returned when a mutation's expected_hash does not match
// the file's current digest.
var ErrHashMismatch = errors.New("file hash mismatch")

// contentHash is the first 16 hex characters of the file's SHA-256. That is
// plenty for change detection and much cheaper to repeat in a header than the
// full digest.
func contentHash(content string) string {
	return hashBytes([]byte(content))
}

func hashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8])
}

// FileHash returns the short SHA-256 digest of rel, matching ReadResult.Hash.
func (w *Workspace) FileHash(rel string) (string, error) {
	_, data, err := w.readAllBytes(rel)
	if err != nil {
		return "", err
	}
	return hashBytes(data), nil
}

// CheckHash verifies that rel's current digest matches expected. An empty
// expected string is a no-op so the precondition stays optional.
func (w *Workspace) CheckHash(rel, expected string) error {
	expected = strings.TrimSpace(expected)
	if expected == "" {
		return nil
	}
	actual, err := w.FileHash(rel)
	if err != nil {
		return err
	}
	if !strings.EqualFold(actual, expected) {
		return fmt.Errorf("%w: got %s, expected %s (file changed since read)", ErrHashMismatch, actual, expected)
	}
	return nil
}

// ReadFile reads a file, optionally slicing by 1-based line offset/limit.
func (w *Workspace) ReadFile(rel string, offset, limit int) (ReadResult, error) {
	full, data, err := w.readAllBytes(rel)
	if err != nil {
		return ReadResult{}, err
	}
	hash := hashBytes(data)
	if offset < 1 {
		offset = 1
	}
	total, endLine, start, end := scanLinesSpan(data, offset, limit)
	if offset > total {
		return ReadResult{
			Path:       w.relPath(full),
			Content:    "",
			StartLine:  offset,
			EndLine:    offset - 1,
			TotalLines: total,
			Size:       int64(len(data)),
			Hash:       hash,
		}, nil
	}
	return ReadResult{
		Path:       w.relPath(full),
		Content:    string(data[start:end]),
		StartLine:  offset,
		EndLine:    endLine,
		TotalLines: total,
		Size:       int64(len(data)),
		Hash:       hash,
	}, nil
}

// scanLinesSpan counts total lines and finds the byte span [start, end] for
// 1-based lines [offset, offset+limit-1] in a single SIMD IndexByte pass.
func scanLinesSpan(data []byte, offset, limit int) (total, endLine, start, end int) {
	if len(data) == 0 {
		return 0, offset - 1, 0, 0
	}
	wantEnd := 0
	if limit > 0 {
		wantEnd = offset + limit - 1
	}
	start = -1
	end = -1
	if offset <= 1 {
		start = 0
	}
	newlines := 0
	pos := 0
	for {
		idx := bytes.IndexByte(data[pos:], '\n')
		if idx < 0 {
			break
		}
		abs := pos + idx
		newlines++
		nextLine := newlines + 1
		if start == -1 && nextLine == offset {
			start = abs + 1
		}
		if end == -1 && wantEnd > 0 && nextLine == wantEnd+1 {
			end = abs + 1
		}
		pos = abs + 1
	}
	total = newlines
	if data[len(data)-1] != '\n' {
		total++
	}
	if offset > total {
		return total, offset - 1, 0, 0
	}
	endLine = total
	if wantEnd > 0 && wantEnd < total {
		endLine = wantEnd
	}
	if start == -1 {
		start = 0
	}
	if end == -1 {
		end = len(data)
	}
	return total, endLine, start, end
}

// WriteFile writes content to rel atomically, creating parent directories.
// The whole operation is serialized with other writes and edits.
func (w *Workspace) WriteFile(rel, content string) (string, int, error) {
	return w.WriteFileFrom("mcp", rel, content)
}

// WriteFileFrom is WriteFile tagged with a mutation source ("mcp" or "webui").
func (w *Workspace) WriteFileFrom(source, rel, content string) (string, int, error) {
	w.writeMu.Lock()
	relp, n, diff, err := w.writeFileLockedNoHistory(source, rel, content)
	w.writeMu.Unlock()
	if err != nil {
		return "", 0, err
	}
	w.finishFileWrite(diff)
	return relp, n, nil
}

// WriteFileIfHash validates expected against rel and writes content under one
// write lock, closing the check-then-write race with other writers.
func (w *Workspace) WriteFileIfHash(rel, content, expected string) (string, int, error) {
	w.writeMu.Lock()
	if err := w.CheckHash(rel, expected); err != nil {
		w.writeMu.Unlock()
		return "", 0, err
	}
	relp, n, diff, err := w.writeFileLockedNoHistory("mcp", rel, content)
	w.writeMu.Unlock()
	if err != nil {
		return "", 0, err
	}
	w.finishFileWrite(diff)
	return relp, n, nil
}

// pendingFileDiff carries the metadata needed to record history and notify
// listeners after releasing w.writeMu so disk history I/O does not serialize
// concurrent workspace writes.
type pendingFileDiff struct {
	source  string
	op      string
	relPath string
	oldData []byte
	newData []byte
}

func (w *Workspace) finishFileWrite(diff pendingFileDiff) {
	w.recordFileDiff(diff.source, diff.op, diff.relPath, "", diff.oldData, diff.newData)
	w.hub.notify("write", diff.relPath, "")
}

// writeFileLocked is WriteFile without taking writeMu. Callers that already
// hold writeMu must use this to avoid a self-deadlock.
func (w *Workspace) writeFileLocked(rel, content string) (string, int, error) {
	relp, n, diff, err := w.writeFileLockedNoHistory("mcp", rel, content)
	if err != nil {
		return "", 0, err
	}
	w.finishFileWrite(diff)
	return relp, n, nil
}

func (w *Workspace) writeFileLockedNoHistory(source, rel, content string) (string, int, pendingFileDiff, error) {
	full, err := w.resolve(rel)
	if err != nil {
		return "", 0, pendingFileDiff{}, err
	}
	target, err := w.writeTarget(full)
	if err != nil {
		return "", 0, pendingFileDiff{}, err
	}
	if w.scriptWriteBlocked(target) {
		return "", 0, pendingFileDiff{}, ErrScriptLocked
	}
	chmod := os.FileMode(0o644)
	if info, err := os.Stat(target); err == nil {
		if info.IsDir() {
			return "", 0, pendingFileDiff{}, ErrIsDir
		}
		chmod = info.Mode().Perm()
	}
	oldData, existed := w.readSnapshotForHistory(target)
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", 0, pendingFileDiff{}, err
	}
	tmp, err := os.CreateTemp(dir, ".ngodingmcp-*")
	if err != nil {
		return "", 0, pendingFileDiff{}, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return "", 0, pendingFileDiff{}, err
	}
	if err := tmp.Close(); err != nil {
		return "", 0, pendingFileDiff{}, err
	}
	if err := os.Chmod(tmpName, chmod); err != nil {
		return "", 0, pendingFileDiff{}, err
	}
	if err := os.Rename(tmpName, target); err != nil {
		return "", 0, pendingFileDiff{}, err
	}
	relp := w.relPath(full)
	op := "create"
	if existed {
		op = "edit"
	}
	return relp, len(content), pendingFileDiff{
		source:  source,
		op:      op,
		relPath: relp,
		oldData: oldData,
		newData: []byte(content),
	}, nil
}

// readAllChecked reads rel once and verifies expected hash in memory when non-empty.
func (w *Workspace) readAllChecked(rel, expected string) (string, string, error) {
	full, data, err := w.readAllBytes(rel)
	if err != nil {
		return "", "", err
	}
	if expected = strings.TrimSpace(expected); expected != "" {
		actual := hashBytes(data)
		if !strings.EqualFold(actual, expected) {
			return "", "", fmt.Errorf("%w: got %s, expected %s (file changed since read)", ErrHashMismatch, actual, expected)
		}
	}
	return full, string(data), nil
}

// ReplaceText replaces occurrences of old with new inside rel.
func (w *Workspace) ReplaceText(rel, old, new string, all bool) (string, int, error) {
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	return w.replaceTextLocked(rel, old, new, all, "")
}

// ReplaceTextIfHash validates expected and applies ReplaceText atomically under
// the workspace write lock.
func (w *Workspace) ReplaceTextIfHash(rel, old, new string, all bool, expected string) (string, int, error) {
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	return w.replaceTextLocked(rel, old, new, all, expected)
}

func (w *Workspace) replaceTextLocked(rel, old, new string, all bool, expected string) (string, int, error) {
	if old == "" {
		return "", 0, errors.New("old text must not be empty")
	}
	full, content, err := w.readAllChecked(rel, expected)
	if err != nil {
		return "", 0, err
	}
	count := strings.Count(content, old)
	if count == 0 {
		return "", 0, errors.New("old text not found")
	}
	n := 1
	if all {
		n = count
	} else if count > 1 {
		return "", 0, fmt.Errorf("old text occurs %d times; provide more context or set replace_all=true", count)
	}
	updated := strings.Replace(content, old, new, n)
	if _, _, err := w.writeFileLocked(w.relPath(full), updated); err != nil {
		return "", 0, err
	}
	return w.relPath(full), n, nil
}

// InsertText inserts text before the given 1-based line. line may be
// totalLines+1 to append at the end.
func (w *Workspace) InsertText(rel string, line int, text string) (string, error) {
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	return w.insertTextLocked(rel, line, text, "")
}

// InsertTextIfHash validates expected and inserts text atomically under the
// workspace write lock.
func (w *Workspace) InsertTextIfHash(rel string, line int, text, expected string) (string, error) {
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	return w.insertTextLocked(rel, line, text, expected)
}

func (w *Workspace) insertTextLocked(rel string, line int, text, expected string) (string, error) {
	full, content, err := w.readAllChecked(rel, expected)
	if err != nil {
		return "", err
	}
	total := countLines(content)
	if line < 1 || line > total+1 {
		return "", fmt.Errorf("line %d out of range (1-%d)", line, total+1)
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	switch {
	case total == 0:
		content = text
	case line == total+1:
		if !strings.HasSuffix(content, "\n") {
			content += "\n"
		}
		content += text
	default:
		off := lineStartOffset(content, line)
		content = content[:off] + text + content[off:]
	}
	if _, _, err := w.writeFileLocked(w.relPath(full), content); err != nil {
		return "", err
	}
	return w.relPath(full), nil
}

// DeleteLines deletes the inclusive 1-based line range [from, to].
func (w *Workspace) DeleteLines(rel string, from, to int) (string, int, error) {
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	return w.deleteLinesLocked(rel, from, to, "")
}

// DeleteLinesIfHash validates expected and deletes the line range atomically
// under the workspace write lock.
func (w *Workspace) DeleteLinesIfHash(rel string, from, to int, expected string) (string, int, error) {
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	return w.deleteLinesLocked(rel, from, to, expected)
}

func (w *Workspace) deleteLinesLocked(rel string, from, to int, expected string) (string, int, error) {
	full, content, err := w.readAllChecked(rel, expected)
	if err != nil {
		return "", 0, err
	}
	total := countLines(content)
	if total == 0 {
		return "", 0, errors.New("file is empty")
	}
	if from < 1 || to < from || to > total {
		return "", 0, fmt.Errorf("invalid line range %d-%d (file has %d lines)", from, to, total)
	}
	start := lineStartOffset(content, from)
	end := lineStartOffset(content, to+1)
	if end == -1 {
		end = len(content)
	}
	updated := content[:start] + content[end:]
	if _, _, err := w.writeFileLocked(w.relPath(full), updated); err != nil {
		return "", 0, err
	}
	return w.relPath(full), countLines(updated), nil
}

// ReplaceLines replaces the inclusive 1-based line range [from, to] with
// newContent, writing the result atomically via WriteFile.
// Returns the relative path and new total line count.
func (w *Workspace) ReplaceLines(rel string, from, to int, newContent string) (string, int, error) {
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	return w.replaceLinesLocked(rel, from, to, newContent, "")
}

// ReplaceLinesIfHash validates expected and replaces the line range atomically
// under the workspace write lock.
func (w *Workspace) ReplaceLinesIfHash(rel string, from, to int, newContent, expected string) (string, int, error) {
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	return w.replaceLinesLocked(rel, from, to, newContent, expected)
}

func (w *Workspace) replaceLinesLocked(rel string, from, to int, newContent, expected string) (string, int, error) {
	full, content, err := w.readAllChecked(rel, expected)
	if err != nil {
		return "", 0, err
	}
	total := countLines(content)
	if total == 0 {
		return "", 0, errors.New("file is empty")
	}
	if from < 1 || to < from || to > total {
		return "", 0, fmt.Errorf("invalid line range %d-%d (file has %d lines)", from, to, total)
	}
	if newContent != "" && !strings.HasSuffix(newContent, "\n") {
		newContent += "\n"
	}
	start := lineStartOffset(content, from)
	end := lineStartOffset(content, to+1)
	if end == -1 {
		end = len(content)
	}
	updated := content[:start] + newContent + content[end:]
	if _, _, err := w.writeFileLocked(w.relPath(full), updated); err != nil {
		return "", 0, err
	}
	return w.relPath(full), countLines(updated), nil
}

// NumberLines formats content with right-aligned line numbers, starting at
// startLine (1-based).
func NumberLines(content string, startLine int) string {
	if content == "" {
		return ""
	}
	trimmed := strings.TrimSuffix(content, "\n")
	var b strings.Builder
	b.Grow(len(content) + (countLines(content))*8)
	var num [20]byte
	lineNo := startLine
	lineStart := 0
	for {
		i := strings.IndexByte(trimmed[lineStart:], '\n')
		end := len(trimmed)
		if i >= 0 {
			end = lineStart + i
		}
		digits := strconv.AppendInt(num[:0], int64(lineNo), 10)
		for pad := 6 - len(digits); pad > 0; pad-- {
			b.WriteByte(' ')
		}
		b.Write(digits)
		b.WriteByte('\t')
		b.WriteString(trimmed[lineStart:end])
		b.WriteByte('\n')
		if i < 0 {
			break
		}
		lineNo++
		lineStart = end + 1
	}
	return b.String()
}
