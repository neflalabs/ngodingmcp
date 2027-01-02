package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestIntegrityCheckAndSnapshotCounts(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), DefaultDBFile)
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()

	now := time.Now().UTC()
	if err := st.InsertAuditEvent(ctx, AuditEventRecord{
		TS:        now,
		Workspace: "ws-a",
		Tool:      "read_file",
		Result:    "ok",
	}); err != nil {
		t.Fatalf("insert audit: %v", err)
	}
	if err := st.SaveConfigAtomic(ctx, "config", `{"addr":"127.0.0.1:8080"}`, []WorkspaceRecord{{Name: "ws-a", Path: "/tmp/ws-a"}}, nil); err != nil {
		t.Fatalf("save config: %v", err)
	}
	if err := st.InsertAPIKey(ctx, APIKeyRecord{ID: "k1", Name: "demo", Prefix: "ng_k1", KeyHash: "abc", Scopes: []string{"read"}, CreatedAt: now}); err != nil {
		t.Fatalf("insert api key: %v", err)
	}

	snapPath := filepath.Join(t.TempDir(), "snap.db")
	if err := st.BackupTo(ctx, snapPath); err != nil {
		t.Fatalf("backup: %v", err)
	}
	if err := IntegrityCheck(ctx, snapPath); err != nil {
		t.Fatalf("IntegrityCheck valid db failed: %v", err)
	}
	counts, err := ReadSnapshotCounts(ctx, snapPath)
	if err != nil {
		t.Fatalf("ReadSnapshotCounts: %v", err)
	}
	if counts.Workspaces != 1 || counts.APIKeys != 1 || counts.AuditEvents != 1 {
		t.Fatalf("unexpected counts: %+v", counts)
	}

	corruptPath := filepath.Join(t.TempDir(), "corrupt.db")
	if err := os.WriteFile(corruptPath, []byte("not a sqlite database"), 0o600); err != nil {
		t.Fatalf("write corrupt: %v", err)
	}
	if err := IntegrityCheck(ctx, corruptPath); err == nil {
		t.Fatalf("expected IntegrityCheck to fail on corrupt file")
	}
}

func TestExportPortableCopyStripsRuntimeAndPreservesConfig(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), DefaultDBFile)
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()

	now := time.Now().UTC()
	if err := st.SaveConfigAtomic(ctx, "config", `{"addr":"127.0.0.1:8080"}`, []WorkspaceRecord{{Name: "ws-local", Path: "/tmp/ws-local"}}, nil); err != nil {
		t.Fatalf("save config: %v", err)
	}
	if err := st.InsertAPIKey(ctx, APIKeyRecord{ID: "k1", Name: "demo", Prefix: "ng_k1", KeyHash: "abc", Scopes: []string{"read"}, CreatedAt: now}); err != nil {
		t.Fatalf("insert api key: %v", err)
	}
	if err := st.InsertAuditEvent(ctx, AuditEventRecord{TS: now, Workspace: "ws-local", Tool: "write_file", Result: "ok"}); err != nil {
		t.Fatalf("insert audit: %v", err)
	}

	portablePath := filepath.Join(t.TempDir(), "portable.db")
	if err := st.ExportPortableCopy(ctx, portablePath); err != nil {
		t.Fatalf("ExportPortableCopy: %v", err)
	}
	if err := IntegrityCheck(ctx, portablePath); err != nil {
		t.Fatalf("IntegrityCheck portable db: %v", err)
	}
	counts, err := ReadSnapshotCounts(ctx, portablePath)
	if err != nil {
		t.Fatalf("ReadSnapshotCounts portable: %v", err)
	}
	if counts.Workspaces != 0 || counts.AuditEvents != 0 {
		t.Fatalf("expected workspaces & audit stripped, got %+v", counts)
	}
	if counts.APIKeys != 1 {
		t.Fatalf("expected api_keys preserved, got %+v", counts)
	}

	// Live DB must remain untouched.
	liveAudit, err := st.ListAuditEvents(ctx, AuditFilter{})
	if err != nil {
		t.Fatalf("list live audit: %v", err)
	}
	if len(liveAudit) != 1 {
		t.Fatalf("live DB audit events modified: got %d, want 1", len(liveAudit))
	}
}
