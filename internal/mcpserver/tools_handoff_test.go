package mcpserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ngodingmcp/internal/audit"
	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/handoff"
	"ngodingmcp/internal/workspace"
)

func TestHandoffToolScope(t *testing.T) {
	cases := []struct {
		args string
		want auth.Scope
	}{
		{`{"action":"get"}`, auth.ScopeRead},
		{`{"action":"GET"}`, auth.ScopeRead},
		{`{"action":"save","summary":"ok"}`, auth.ScopeWrite},
		{`{"action":"clear"}`, auth.ScopeWrite},
		{`{"action":"unknown"}`, auth.ScopeAdmin},
		{`{}`, auth.ScopeAdmin},
	}
	for _, tc := range cases {
		got := toolScopeForCall("handoff", json.RawMessage(tc.args))
		if got != tc.want {
			t.Errorf("toolScopeForCall(handoff, %s) = %s, want %s", tc.args, got, tc.want)
		}
	}

	mw := ScopeMiddleware()
	handler := mw(func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		return &mcp.CallToolResult{}, nil
	})
	call := func(p auth.Principal, args string) (*mcp.CallToolResult, error) {
		ctx := auth.WithPrincipal(context.Background(), p)
		req := &mcp.CallToolRequest{
			Params: &mcp.CallToolParamsRaw{
				Name:      "handoff",
				Arguments: json.RawMessage(args),
			},
		}
		res, err := handler(ctx, "tools/call", req)
		if res == nil {
			return nil, err
		}
		return res.(*mcp.CallToolResult), err
	}
	wantDenied := func(label string, res *mcp.CallToolResult, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: expected IsError tool result, got protocol err: %v", label, err)
		}
		if res == nil || !res.IsError || len(res.Content) == 0 {
			t.Fatalf("%s: expected IsError tool result, got: %+v", label, res)
		}
		tc, ok := res.Content[0].(*mcp.TextContent)
		if !ok || !strings.Contains(tc.Text, auth.ErrInsufficientScope.Error()) {
			t.Fatalf("%s: expected insufficient_scope message, got: %+v", label, res.Content[0])
		}
	}

	readP := auth.Principal{ID: "reader", Scopes: map[auth.Scope]bool{auth.ScopeRead: true}}
	writeP := auth.Principal{ID: "writer", Scopes: map[auth.Scope]bool{auth.ScopeRead: true, auth.ScopeWrite: true}}
	adminP := auth.Principal{ID: "admin", Scopes: map[auth.Scope]bool{auth.ScopeAdmin: true}}

	if res, err := call(readP, `{"action":"get"}`); err != nil || (res != nil && res.IsError) {
		t.Fatalf("read principal should allow get: err=%v res=%+v", err, res)
	}
	res, err := call(readP, `{"action":"save","summary":"x"}`)
	wantDenied("read principal should deny save", res, err)
	res, err = call(readP, `{"action":"clear"}`)
	wantDenied("read principal should deny clear", res, err)
	if res, err := call(writeP, `{"action":"save","summary":"x"}`); err != nil || (res != nil && res.IsError) {
		t.Fatalf("write principal should allow save: err=%v res=%+v", err, res)
	}
	if res, err := call(writeP, `{"action":"clear"}`); err != nil || (res != nil && res.IsError) {
		t.Fatalf("write principal should allow clear: err=%v res=%+v", err, res)
	}
	res, err = call(writeP, `{"action":"bogus"}`)
	wantDenied("write principal should deny unknown action", res, err)
	if res, err := call(adminP, `{"action":"bogus"}`); err != nil || (res != nil && res.IsError) {
		t.Fatalf("admin principal should pass unknown action to handler: err=%v res=%+v", err, res)
	}
}

func TestResolveDefaultsHandoffInstructions(t *testing.T) {
	_, _, _, _, without := ResolveDefaults(Options{})
	if strings.Contains(without, "handoff(action=") {
		t.Fatalf("instructions should omit handoff when disabled: %q", without)
	}
	_, _, _, _, with := ResolveDefaults(Options{Handoff: handoff.NewStore(t.TempDir())})
	if !strings.Contains(with, `handoff(action="get")`) || !strings.Contains(with, `handoff(action="save")`) {
		t.Fatalf("instructions missing handoff guidance: %q", with)
	}
}

func TestHandoffToolRoundTripAndSchemaBudget(t *testing.T) {
	root := t.TempDir()
	ws, err := workspace.New(root, 1<<20)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}
	store := handoff.NewStore(t.TempDir())
	s := NewWithOptions(ws, "test", Options{Handoff: store})

	ctx := context.Background()
	serverT, clientT := mcp.NewInMemoryTransports()
	if _, err := s.Connect(ctx, serverT, nil); err != nil {
		t.Fatalf("server.Connect: %v", err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, clientT, nil)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })

	listRes, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	var handoffTool *mcp.Tool
	for _, tool := range listRes.Tools {
		if tool.Name == "handoff" {
			handoffTool = tool
			break
		}
	}
	if handoffTool == nil {
		t.Fatal("handoff tool not registered")
	}
	if handoffTool.OutputSchema != nil {
		t.Fatal("handoff tool must use addTextTool (no OutputSchema)")
	}
	if handoffTool.Annotations == nil || handoffTool.Annotations.DestructiveHint == nil || !*handoffTool.Annotations.DestructiveHint {
		t.Fatal("handoff tool must set DestructiveHint=true")
	}
	rawTool, err := json.Marshal(handoffTool)
	if err != nil {
		t.Fatalf("marshal handoff tool: %v", err)
	}
	t.Logf("handoff tool schema bytes: %d", len(rawTool))
	if len(rawTool) > 850 {
		t.Fatalf("handoff tool definition %d bytes exceeds 850 byte budget", len(rawTool))
	}

	// save -> get -> clear
	saveRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "handoff",
		Arguments: map[string]any{
			"action":     "save",
			"summary":    "Slice 2 done in " + root,
			"status":     "in_progress",
			"task_ref":   `.\\TaskDev\\38.md`,
			"decisions":  []string{"use addTextTool"},
			"next_steps": []string{"start Slice 3"},
		},
	})
	if err != nil || saveRes.IsError {
		t.Fatalf("save failed: err=%v res=%+v", err, saveRes)
	}

	getRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "handoff",
		Arguments: map[string]any{"action": "get"},
	})
	if err != nil || getRes.IsError {
		t.Fatalf("get failed: err=%v res=%+v", err, getRes)
	}
	if getRes.StructuredContent != nil {
		t.Fatal("handoff tool must not return structuredContent")
	}
	var snap handoff.PickupSnapshot
	text := getRes.Content[0].(*mcp.TextContent).Text
	if err := json.Unmarshal([]byte(text), &snap); err != nil {
		t.Fatalf("unmarshal snapshot: %v\n%s", err, text)
	}
	if snap.Note == nil {
		t.Fatalf("expected note in snapshot, got: %s", text)
	}
	if snap.Note.Slot != "TaskDev/38.md" {
		t.Fatalf("expected normalized slot TaskDev/38.md, got %q", snap.Note.Slot)
	}
	if strings.Contains(snap.Note.Summary, root) {
		t.Fatalf("workspace root leaked in summary: %q", snap.Note.Summary)
	}

	// Sensitive task_ref rejected
	badRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "handoff",
		Arguments: map[string]any{
			"action":   "save",
			"summary":  "should fail",
			"task_ref": ".env",
		},
	})
	if err == nil && !badRes.IsError {
		t.Fatalf("expected sensitive task_ref to fail, got: %+v", badRes)
	}

	// Expired note detection (>14 days)
	canonical := canonicalizeRoot(root)
	oldTime := time.Now().UTC().Add(-(handoff.ExpiryAge + time.Hour))
	if _, err := store.Save(canonical, handoff.HandoffNote{
		Slot:       "old-slot",
		Status:     handoff.StatusBlocked,
		Summary:    "stale note",
		FromClient: "cli",
		UpdatedAt:  oldTime,
	}, ws.ScrubPaths, workspace.IsSensitive); err != nil {
		t.Fatalf("store.Save old note: %v", err)
	}
	expiredRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "handoff",
		Arguments: map[string]any{"action": "get"},
	})
	if err != nil || expiredRes.IsError {
		t.Fatalf("get expired failed: err=%v res=%+v", err, expiredRes)
	}
	var expiredSnap handoff.PickupSnapshot
	if err := json.Unmarshal([]byte(expiredRes.Content[0].(*mcp.TextContent).Text), &expiredSnap); err != nil {
		t.Fatalf("unmarshal expired snapshot: %v", err)
	}
	if expiredSnap.Note != nil && expiredSnap.Note.Slot == "old-slot" {
		if !expiredSnap.NoteStale {
			t.Fatal("expected expired note to set NoteStale=true")
		}
	}

	// Clear with slot/task_ref only removes matching slot; all=true removes all.
	clearSlotRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "handoff",
		Arguments: map[string]any{"action": "clear", "task_ref": "TaskDev/38.md"},
	})
	if err != nil || clearSlotRes.IsError {
		t.Fatalf("clear slot failed: err=%v res=%+v", err, clearSlotRes)
	}
	sfAfterSlot, exists, err := store.Load(canonical)
	if err != nil || !exists || len(sfAfterSlot.Notes) != 1 || sfAfterSlot.Notes[0].Slot != "old-slot" {
		t.Fatalf("expected old-slot to survive task_ref clear, got exists=%v err=%v notes=%+v", exists, err, sfAfterSlot.Notes)
	}

	clearAllRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "handoff",
		Arguments: map[string]any{"action": "clear", "all": true},
	})
	if err != nil || clearAllRes.IsError {
		t.Fatalf("clear all failed: err=%v res=%+v", err, clearAllRes)
	}

	// Corrupt store returns unavailable: ["note"]
	corruptPath := store.PathForKey(handoff.KeyForRoot(canonical))
	if err := os.MkdirAll(filepath.Dir(corruptPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(corruptPath, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	corruptRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "handoff",
		Arguments: map[string]any{"action": "get"},
	})
	if err != nil || corruptRes.IsError {
		t.Fatalf("get corrupt failed: err=%v res=%+v", err, corruptRes)
	}
	var corruptSnap handoff.PickupSnapshot
	if err := json.Unmarshal([]byte(corruptRes.Content[0].(*mcp.TextContent).Text), &corruptSnap); err != nil {
		t.Fatalf("unmarshal corrupt snapshot: %v", err)
	}
	if len(corruptSnap.Unavailable) != 1 || corruptSnap.Unavailable[0] != "note" {
		t.Fatalf("expected unavailable=[note], got %v", corruptSnap.Unavailable)
	}
}

func TestHandoffLastActivityEndToEnd(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	ws, err := workspace.New(root, 0)
	if err != nil {
		t.Fatal(err)
	}
	store := handoff.NewStore(t.TempDir())
	auditLogger := audit.NewWithSink(&handoffTestAuditSink{})

	srv := NewWithOptions(ws, "test", Options{
		Handoff: store,
		Audit:   auditLogger,
	})
	st, ct := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Close() }()

	// 1. Mutating call that must be recorded as last_activity
	wRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "write_file",
		Arguments: map[string]any{"path": "note.txt", "content": "hello world\n"},
	})
	if err != nil || wRes.IsError {
		t.Fatalf("write_file failed: err=%v res=%+v", err, wRes)
	}
	// 2. Dry-run edit must be ignored by last_activity
	if _, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "edit_file",
		Arguments: map[string]any{
			"path":    "note.txt",
			"dry_run": true,
			"edits":   []map[string]any{{"old": "hello", "new": "hi"}},
		},
	}); err != nil {
		t.Fatalf("edit_file dry_run failed: %v", err)
	}
	// 3. Read-only call must be ignored by last_activity
	if _, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "read_file",
		Arguments: map[string]any{"path": "note.txt"},
	}); err != nil {
		t.Fatalf("read_file failed: %v", err)
	}

	getRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "handoff",
		Arguments: map[string]any{"action": "get"},
	})
	if err != nil || getRes.IsError {
		t.Fatalf("handoff get failed: err=%v res=%+v", err, getRes)
	}
	var snap handoff.PickupSnapshot
	if err := json.Unmarshal([]byte(getRes.Content[0].(*mcp.TextContent).Text), &snap); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	if snap.LastActivity == nil {
		t.Fatal("expected LastActivity from audit.jsonl, got nil")
	}
	if snap.LastActivity.Tool != "write_file" || snap.LastActivity.Target != "note.txt" || snap.LastActivity.Result != "ok" {
		t.Fatalf("unexpected LastActivity: %+v", snap.LastActivity)
	}
}

type handoffTestAuditSink struct {
	mu      sync.Mutex
	entries []audit.Entry
}

func (s *handoffTestAuditSink) RecordAuditEvent(e audit.Entry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = append(s.entries, e)
	return nil
}

func (s *handoffTestAuditSink) LatestMutatingEvent(_ context.Context, rootKey string, tools []string) (*audit.Entry, error) {
	allowed := make(map[string]bool, len(tools))
	for _, t := range tools {
		allowed[t] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.entries) - 1; i >= 0; i-- {
		e := s.entries[i]
		if !e.DryRun && e.RootKey == rootKey && allowed[e.Tool] {
			cp := e
			return &cp, nil
		}
	}
	return nil, nil
}
