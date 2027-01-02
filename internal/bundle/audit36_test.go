package bundle

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ngodingmcp/internal/store"
)

func makeTestBundleArchive(t *testing.T, files map[string]string) string {
	t.Helper()
	src := t.TempDir()
	for name, body := range files {
		full := filepath.Join(src, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out := filepath.Join(t.TempDir(), "bundle.tar.gz")
	if _, err := Export(ExportOptions{ConfigDir: src, OutPath: out}); err != nil {
		t.Fatalf("Export test bundle: %v", err)
	}
	return out
}

func TestAudit36_R05_ImportFailureDoesNotDivergeSQLite(t *testing.T) {
	cfgDir := t.TempDir()
	dbPath := filepath.Join(cfgDir, store.DefaultDBFile)
	t.Setenv("NGODINGMCP_DB_PATH", "")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveConfigAtomic(context.Background(), "app_config", `{"publicUrl":"https://local.example"}`, nil, nil); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	if err := os.WriteFile(filepath.Join(cfgDir, "config.json"), []byte(`{"publicUrl":"https://local.example"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// Block creating skills/ directory so apply fails during MkdirAll.
	if err := os.WriteFile(filepath.Join(cfgDir, "skills"), []byte("not-a-dir"), 0o600); err != nil {
		t.Fatal(err)
	}

	arc := makeTestBundleArchive(t, map[string]string{
		"config.json":    `{"publicUrl":"https://imported.example"}`,
		"skills/a/ok.md": "hello",
	})
	if _, err := Import(ImportOptions{ConfigDir: cfgDir, ArchivePath: arc}); err == nil {
		t.Fatalf("expected Import to fail when skills is a regular file")
	}

	st2, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	rec, ok, err := st2.GetSetting(context.Background(), "app_config")
	if err != nil || !ok {
		t.Fatalf("GetSetting: ok=%v err=%v", ok, err)
	}
	if !strings.Contains(rec.ValueJSON, "https://local.example") {
		t.Fatalf("R-05: SQLite diverged on failed import: %s", rec.ValueJSON)
	}
}

func TestAudit36_R06_HonorsDBPathEnv(t *testing.T) {
	cfgDir := t.TempDir()
	customDir := t.TempDir()
	customDB := filepath.Join(customDir, "custom.db")
	t.Setenv("NGODINGMCP_DB_PATH", customDB)

	st, err := store.Open(customDB)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveConfigAtomic(context.Background(), "app_config", `{"publicUrl":"https://from-override.example"}`, nil, nil); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	out := filepath.Join(t.TempDir(), "export.tar.gz")
	if _, err := Export(ExportOptions{ConfigDir: cfgDir, OutPath: out}); err != nil {
		t.Fatalf("Export: %v", err)
	}
	data := readTarFile(t, out, PortableConfigFile)
	if !strings.Contains(string(data), "https://from-override.example") {
		t.Fatalf("R-06: Export ignored NGODINGMCP_DB_PATH; got %s", string(data))
	}
}

func TestAudit36_R17_ExportIncludesSQLiteOnlyOAuthTokens(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("NGODINGMCP_DB_PATH", "")
	dbPath := filepath.Join(cfgDir, store.DefaultDBFile)
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceOAuthTokensAtomic(context.Background(),
		[]store.OAuthRefreshTokenRecord{{
			TokenHash: "hash-live-1",
			ClientID:  "cli-1",
			Scope:     "mcp",
			FamilyID:  "fam-1",
			ExpiresAt: time.Now().UTC().Add(time.Hour),
		}},
		nil,
		time.Now().UTC(),
	); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	out := filepath.Join(t.TempDir(), "oauth-only.tar.gz")
	rep, err := Export(ExportOptions{ConfigDir: cfgDir, OutPath: out})
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	found := false
	for _, f := range rep.Files {
		if f == "oauth.json" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("R-17: expected oauth.json in exported bundle when tokens exist only in SQLite, files=%v", rep.Files)
	}
	var doc map[string]any
	if err := json.Unmarshal(readTarFile(t, out, "oauth.json"), &doc); err != nil {
		t.Fatal(err)
	}
	if _, ok := doc["refreshTokens"]; !ok {
		t.Fatalf("R-17: exported oauth.json missing refreshTokens: %v", doc)
	}
}

func TestAudit36_R18_BackupsDoNotCollideInSameSecond(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("NGODINGMCP_DB_PATH", "off")
	if err := os.WriteFile(filepath.Join(cfgDir, "config.json"), []byte(`{"publicUrl":"https://orig.example"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	arc1 := makeTestBundleArchive(t, map[string]string{"config.json": `{"publicUrl":"https://first.example"}`})
	arc2 := makeTestBundleArchive(t, map[string]string{"config.json": `{"publicUrl":"https://second.example"}`})

	rep1, err := Import(ImportOptions{ConfigDir: cfgDir, ArchivePath: arc1})
	if err != nil {
		t.Fatalf("Import 1: %v", err)
	}
	rep2, err := Import(ImportOptions{ConfigDir: cfgDir, ArchivePath: arc2})
	if err != nil {
		t.Fatalf("Import 2: %v", err)
	}
	if rep1.BackupDir == rep2.BackupDir {
		t.Fatalf("R-18: backup directories collided: %s", rep1.BackupDir)
	}
}

func readTarFile(t *testing.T, archivePath, name string) []byte {
	t.Helper()
	f, err := os.Open(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer gr.Close()
	tr := tar.NewReader(gr)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if hdr.Name == name {
			b, err := io.ReadAll(tr)
			if err != nil {
				t.Fatal(err)
			}
			return b
		}
	}
	t.Fatalf("file %q not found in archive %s", name, archivePath)
	return nil
}
