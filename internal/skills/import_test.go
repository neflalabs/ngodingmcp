package skills

import (
	"archive/zip"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func buildTestZip(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func TestParseGitHubURL(t *testing.T) {
	tests := []struct {
		raw     string
		owner   string
		repo    string
		ref     string
		subpath string
		wantErr bool
	}{
		{
			raw:   "https://github.com/veritrans/midtrans-agent-skills",
			owner: "veritrans", repo: "midtrans-agent-skills", ref: "HEAD",
		},
		{
			raw:   "https://github.com/veritrans/midtrans-agent-skills.git",
			owner: "veritrans", repo: "midtrans-agent-skills", ref: "HEAD",
		},
		{
			raw:   "https://github.com/veritrans/midtrans-agent-skills/tree/main/integrate-midtrans-payments",
			owner: "veritrans", repo: "midtrans-agent-skills", ref: "main", subpath: "integrate-midtrans-payments",
		},
		{
			raw:   "https://github.com/veritrans/midtrans-agent-skills/blob/v0.4.0/integrate-midtrans-payments/SKILL.md",
			owner: "veritrans", repo: "midtrans-agent-skills", ref: "v0.4.0", subpath: "integrate-midtrans-payments",
		},
		{raw: "http://github.com/veritrans/midtrans-agent-skills", wantErr: true},
		{raw: "https://evil.example.com/veritrans/midtrans-agent-skills", wantErr: true},
		{raw: "https://github.com/only-owner", wantErr: true},
		{raw: "https://github.com/owner/repo/tree/main/../../escape", wantErr: true},
		{raw: "https://user:pass@github.com/owner/repo", wantErr: true},
	}
	for _, tc := range tests {
		got, err := ParseGitHubURL(tc.raw)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ParseGitHubURL(%q): expected error, got %+v", tc.raw, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseGitHubURL(%q): unexpected error: %v", tc.raw, err)
			continue
		}
		if got.Owner != tc.owner || got.Repo != tc.repo || got.Ref != tc.ref || got.Subpath != tc.subpath {
			t.Errorf("ParseGitHubURL(%q) = %+v", tc.raw, got)
		}
	}
}

func TestExtractSkillsFromZip_AutoDiscoverSubdir(t *testing.T) {
	root := t.TempDir()
	z := buildTestZip(t, map[string]string{
		"midtrans-agent-skills-main/README.md":                                      "readme",
		"midtrans-agent-skills-main/.well-known/skills/SKILL.md":                    "ignored",
		"midtrans-agent-skills-main/integrate-midtrans-payments/SKILL.md":           "---\nname: integrate-midtrans-payments\ndescription: Midtrans integration\n---\nBody.\n",
		"midtrans-agent-skills-main/integrate-midtrans-payments/references/snap.md": "snap guide",
		"midtrans-agent-skills-main/integrate-midtrans-payments/../escape.md":       "bad",
	})
	results, err := ExtractSkillsFromZip(root, z, "midtrans-agent-skills", "", "")
	if err != nil {
		t.Fatalf("ExtractSkillsFromZip: %v", err)
	}
	if len(results) != 1 || results[0].Name != "integrate-midtrans-payments" || results[0].Files != 2 {
		t.Fatalf("unexpected results: %+v", results)
	}
	if _, err := os.Stat(filepath.Join(root, "integrate-midtrans-payments", "SKILL.md")); err != nil {
		t.Fatalf("missing SKILL.md: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "integrate-midtrans-payments", "references", "snap.md")); err != nil {
		t.Fatalf("missing reference file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "escape.md")); err == nil {
		t.Fatalf("zip-slip file should not exist")
	}
}

func TestExtractSkillsFromZip_NoSkillFound(t *testing.T) {
	root := t.TempDir()
	z := buildTestZip(t, map[string]string{
		"repo-main/README.md": "no skill here",
	})
	_, err := ExtractSkillsFromZip(root, z, "repo", "", "")
	if !errors.Is(err, ErrNoSkillFound) {
		t.Fatalf("expected ErrNoSkillFound, got %v", err)
	}
}
