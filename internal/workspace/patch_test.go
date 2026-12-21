package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseAndApplyUnifiedDiffSingleFile(t *testing.T) {
	before := "line1\nline2\nline3\nline4\n"
	after := "line1\nline2-mod\nline3\nline4\nline5\n"
	diff := UnifiedDiff("a.txt", before, after)

	files, err := ParseUnifiedDiff(diff)
	if err != nil {
		t.Fatalf("ParseUnifiedDiff: %v", err)
	}
	if len(files) != 1 {
		t.Fatalf("got %d files, want 1", len(files))
	}
	got, err := ApplyFilePatch(before, files[0])
	if err != nil {
		t.Fatalf("ApplyFilePatch: %v", err)
	}
	if got != after {
		t.Fatalf("got:\n%q\nwant:\n%q", got, after)
	}
}

func TestParseAndApplyMultiFile(t *testing.T) {
	patch := strings.Join([]string{
		"diff --git a/alpha.txt b/alpha.txt",
		"index 1111111..2222222 100644",
		"--- a/alpha.txt",
		"+++ b/alpha.txt",
		"@@ -1,2 +1,2 @@",
		" hello",
		"-world",
		"+go",
		"diff --git a/beta.txt b/beta.txt",
		"--- a/beta.txt",
		"+++ b/beta.txt",
		"@@ -1 +1,2 @@",
		" first",
		"+second",
		"",
	}, "\n")

	files, err := ParseUnifiedDiff(patch)
	if err != nil {
		t.Fatalf("ParseUnifiedDiff: %v", err)
	}
	if len(files) != 2 {
		t.Fatalf("got %d files, want 2", len(files))
	}
	if files[0].Path() != "alpha.txt" || files[1].Path() != "beta.txt" {
		t.Fatalf("unexpected paths: %q, %q", files[0].Path(), files[1].Path())
	}

	gotA, err := ApplyFilePatch("hello\nworld\n", files[0])
	if err != nil {
		t.Fatalf("apply alpha: %v", err)
	}
	if gotA != "hello\ngo\n" {
		t.Fatalf("alpha got %q", gotA)
	}

	gotB, err := ApplyFilePatch("first\n", files[1])
	if err != nil {
		t.Fatalf("apply beta: %v", err)
	}
	if gotB != "first\nsecond\n" {
		t.Fatalf("beta got %q", gotB)
	}
}

func TestApplyFilePatchRejectsMismatchAndOutOfRange(t *testing.T) {
	patch := "--- a/a.txt\n+++ b/a.txt\n@@ -1,2 +1,2 @@\n keep\n-old\n+new\n"
	files, err := ParseUnifiedDiff(patch)
	if err != nil {
		t.Fatalf("ParseUnifiedDiff: %v", err)
	}
	if _, err := ApplyFilePatch("WRONG\nold\n", files[0]); err == nil || !strings.Contains(err.Error(), "context mismatch") {
		t.Fatalf("expected context mismatch error, got %v", err)
	}
	if _, err := ApplyFilePatch("keep\nWRONG\n", files[0]); err == nil || !strings.Contains(err.Error(), "delete mismatch") {
		t.Fatalf("expected delete mismatch error, got %v", err)
	}

	oobPatch := "--- a/a.txt\n+++ b/a.txt\n@@ -5,1 +5,1 @@\n-x\n+y\n"
	oobFiles, err := ParseUnifiedDiff(oobPatch)
	if err != nil {
		t.Fatalf("ParseUnifiedDiff oob: %v", err)
	}
	if _, err := ApplyFilePatch("only-one\n", oobFiles[0]); err == nil || !strings.Contains(err.Error(), "out of range") {
		t.Fatalf("expected out of range error, got %v", err)
	}
}

func TestApplyFilePatchEmptyFileAndNoNewline(t *testing.T) {
	addPatch := "--- /dev/null\n+++ b/new.txt\n@@ -0,0 +1,2 @@\n+one\n+two\n"
	files, err := ParseUnifiedDiff(addPatch)
	if err != nil {
		t.Fatalf("ParseUnifiedDiff add: %v", err)
	}
	got, err := ApplyFilePatch("", files[0])
	if err != nil {
		t.Fatalf("ApplyFilePatch add: %v", err)
	}
	if got != "one\ntwo\n" {
		t.Fatalf("got %q, want %q", got, "one\ntwo\n")
	}

	noNLPatch := "--- a/a.txt\n+++ b/a.txt\n@@ -1,1 +1,1 @@\n-foo\n+bar\n\\ No newline at end of file\n"
	files, err = ParseUnifiedDiff(noNLPatch)
	if err != nil {
		t.Fatalf("ParseUnifiedDiff noNL: %v", err)
	}
	got, err = ApplyFilePatch("foo\n", files[0])
	if err != nil {
		t.Fatalf("ApplyFilePatch noNL: %v", err)
	}
	if got != "bar" {
		t.Fatalf("got %q, want %q", got, "bar")
	}
}

func TestParseUnifiedDiffErrors(t *testing.T) {
	cases := []string{
		"",
		"not a patch",
		"--- a/a.txt\n",
		"--- a/a.txt\n+++ b/a.txt\n",
		"--- a/a.txt\n+++ b/a.txt\n@@ bad @@\n",
		"--- a/a.txt\n+++ b/a.txt\n@@ -1,2 +1,2 @@\n only-one\n",
	}
	for i, c := range cases {
		if _, err := ParseUnifiedDiff(c); err == nil {
			t.Errorf("case %d: expected error for %q, got nil", i, c)
		}
	}
}

func TestWorkspaceApplyPatchAllOrNothingAndDryRun(t *testing.T) {
	ws, err := New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.WriteFile("a.txt", "alpha\nold-a\n"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.WriteFile("b.txt", "beta\nold-b\n"); err != nil {
		t.Fatal(err)
	}

	patch := strings.Join([]string{
		"--- a/a.txt",
		"+++ b/a.txt",
		"@@ -1,2 +1,2 @@",
		" alpha",
		"-old-a",
		"+new-a",
		"--- a/b.txt",
		"+++ b/b.txt",
		"@@ -1,2 +1,2 @@",
		" beta",
		"-old-b",
		"+new-b",
		"",
	}, "\n")

	// Dry run must leave files untouched.
	res, err := ws.ApplyPatch(patch, true, nil)
	if err != nil {
		t.Fatalf("dry run failed: %v", err)
	}
	if len(res) != 2 || res[0].Status != "applied" || res[1].Status != "applied" {
		t.Fatalf("unexpected dry run results: %+v", res)
	}
	if got, _ := ws.ReadFile("a.txt", 0, 0); got.Content != "alpha\nold-a\n" {
		t.Fatalf("dry run modified a.txt: %q", got.Content)
	}

	// Second file mismatch must leave first file untouched.
	badPatch := strings.Replace(patch, "-old-b", "-wrong-b", 1)
	if _, err := ws.ApplyPatch(badPatch, false, nil); err == nil {
		t.Fatal("expected error for mismatched second file")
	}
	if got, _ := ws.ReadFile("a.txt", 0, 0); got.Content != "alpha\nold-a\n" {
		t.Fatalf("partial write occurred on a.txt: %q", got.Content)
	}

	// Hash mismatch must write zero files.
	if _, err := ws.ApplyPatch(patch, false, map[string]string{"b.txt": "0000000000000000"}); !errors.Is(err, ErrHashMismatch) {
		t.Fatalf("expected ErrHashMismatch, got %v", err)
	}
	if got, _ := ws.ReadFile("a.txt", 0, 0); got.Content != "alpha\nold-a\n" {
		t.Fatalf("write occurred on a.txt after hash mismatch: %q", got.Content)
	}

	// Path escape must be rejected.
	escapePatch := "--- a/../escape.txt\n+++ b/../escape.txt\n@@ -1 +1 @@\n-x\n+y\n"
	if _, err := ws.ApplyPatch(escapePatch, false, nil); err == nil {
		t.Fatal("expected error for path escape")
	}

	// Real apply with matching hashes succeeds.
	hashA, _ := ws.FileHash("a.txt")
	hashB, _ := ws.FileHash("b.txt")
	res, err = ws.ApplyPatch(patch, false, map[string]string{"a.txt": hashA, "b.txt": hashB})
	if err != nil {
		t.Fatalf("apply failed: %v", err)
	}
	if len(res) != 2 || res[0].HashBefore != hashA || res[1].HashBefore != hashB {
		t.Fatalf("unexpected hashes in result: %+v", res)
	}
	if got, _ := ws.ReadFile("a.txt", 0, 0); got.Content != "alpha\nnew-a\n" {
		t.Fatalf("a.txt got %q", got.Content)
	}
	if got, _ := ws.ReadFile("b.txt", 0, 0); got.Content != "beta\nnew-b\n" {
		t.Fatalf("b.txt got %q", got.Content)
	}
}

func TestWorkspaceApplyPatchRejectsDuplicatePath(t *testing.T) {
	ws, err := New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.WriteFile("a.txt", "alpha\nold-a\n"); err != nil {
		t.Fatal(err)
	}

	dupPatch := strings.Join([]string{
		"--- a/a.txt",
		"+++ b/a.txt",
		"@@ -1,2 +1,2 @@",
		" alpha",
		"-old-a",
		"+new-a1",
		"--- a/./a.txt",
		"+++ b/./a.txt",
		"@@ -1,2 +1,2 @@",
		" alpha",
		"-old-a",
		"+new-a2",
		"",
	}, "\n")

	if _, err := ws.ApplyPatch(dupPatch, false, nil); err == nil || !strings.Contains(err.Error(), "duplicate patch target") {
		t.Fatalf("expected duplicate patch target error, got %v", err)
	}
	if got, _ := ws.ReadFile("a.txt", 0, 0); got.Content != "alpha\nold-a\n" {
		t.Fatalf("duplicate patch modified a.txt: %q", got.Content)
	}
}

func TestWorkspaceApplyPatchRollbackOnWriteError(t *testing.T) {
	root := t.TempDir()
	ws, err := New(root, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.WriteFile("a.txt", "alpha\nold-a\n"); err != nil {
		t.Fatal(err)
	}
	roDir := filepath.Join(root, "ro")
	if err := os.MkdirAll(roDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.WriteFile("ro/b.txt", "beta\nold-b\n"); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(roDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(roDir, 0o755) })

	// Probe whether chmod blocks writes (skipped when running as root).
	probe := filepath.Join(roDir, ".probe")
	if err := os.WriteFile(probe, []byte("x"), 0o600); err == nil {
		_ = os.Remove(probe)
		t.Skip("filesystem allows writes into read-only directory (likely running as root)")
	}

	patch := strings.Join([]string{
		"--- a/a.txt",
		"+++ b/a.txt",
		"@@ -1,2 +1,2 @@",
		" alpha",
		"-old-a",
		"+new-a",
		"--- a/ro/b.txt",
		"+++ b/ro/b.txt",
		"@@ -1,2 +1,2 @@",
		" beta",
		"-old-b",
		"+new-b",
		"",
	}, "\n")

	_, err = ws.ApplyPatch(patch, false, nil)
	if err == nil || !strings.Contains(err.Error(), "rolled back 1 file(s)") {
		t.Fatalf("expected rollback error reporting 1 rolled back file, got %v", err)
	}
	if got, _ := ws.ReadFile("a.txt", 0, 0); got.Content != "alpha\nold-a\n" {
		t.Fatalf("a.txt was not rolled back: %q", got.Content)
	}
}

func TestWorkspaceApplyPatchRejectsFileDeletion(t *testing.T) {
	ws, err := New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.WriteFile("a.txt", "alpha\nold-a\n"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.WriteFile("del.txt", "bye\n"); err != nil {
		t.Fatal(err)
	}

	delPatch := strings.Join([]string{
		"--- a/a.txt",
		"+++ b/a.txt",
		"@@ -1,2 +1,2 @@",
		" alpha",
		"-old-a",
		"+new-a",
		"--- a/del.txt",
		"+++ /dev/null",
		"@@ -1,1 +0,0 @@",
		"-bye",
		"",
	}, "\n")

	for _, dryRun := range []bool{true, false} {
		if _, err := ws.ApplyPatch(delPatch, dryRun, nil); err == nil || !strings.Contains(err.Error(), "file deletion") {
			t.Fatalf("dryRun=%v: expected file deletion error, got %v", dryRun, err)
		}
	}
	if got, _ := ws.ReadFile("a.txt", 0, 0); got.Content != "alpha\nold-a\n" {
		t.Fatalf("a.txt was modified despite rejected deletion: %q", got.Content)
	}
	if got, _ := ws.ReadFile("del.txt", 0, 0); got.Content != "bye\n" {
		t.Fatalf("del.txt was modified despite rejected deletion: %q", got.Content)
	}
}
