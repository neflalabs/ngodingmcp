package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ngodingmcp/internal/audit"
	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/changehistory"
	"ngodingmcp/internal/gitread"
	"ngodingmcp/internal/handoff"
	"ngodingmcp/internal/procman"
	"ngodingmcp/internal/workspace"
)

type handoffInput struct {
	Action    string   `json:"action" jsonschema:"get|save|clear"`
	Summary   string   `json:"summary,omitempty"`
	Status    string   `json:"status,omitempty" jsonschema:"in_progress|blocked|done"`
	TaskRef   string   `json:"task_ref,omitempty"`
	Decisions []string `json:"decisions,omitempty"`
	DoNot     []string `json:"do_not,omitempty"`
	NextSteps []string `json:"next_steps,omitempty"`
	Blockers  []string `json:"blockers,omitempty"`
	Workspace string   `json:"workspace,omitempty"`
}

func addHandoffTool(s *mcp.Server, defaultWS Workspace, store *handoff.Store, defaultProcs *procman.Manager, switcher WorkspaceSwitcher, auditLogger *audit.Logger) {
	tool := &mcp.Tool{
		Name:        "handoff",
		Description: "Session handoff note. get when resuming work; save at start/milestones/done; clear when finished.",
		Annotations: destructive(),
	}
	addTextTool(s, tool, func(ctx context.Context, req *mcp.CallToolRequest, in handoffInput) (*mcp.CallToolResult, any, error) {
		ws, wsName, canonicalRoot := resolveHandoffWorkspace(ctx, defaultWS)
		action := strings.ToLower(strings.TrimSpace(in.Action))

		switch action {
		case "get":
			return handleHandoffGet(ctx, store, ws, wsName, canonicalRoot, defaultProcs, switcher, auditLogger)
		case "save":
			return handleHandoffSave(ctx, req, store, ws, wsName, canonicalRoot, in)
		case "clear":
			return handleHandoffClear(store, wsName, canonicalRoot)
		default:
			return nil, nil, fmt.Errorf("invalid handoff action %q: expected get, save, or clear", in.Action)
		}
	})
}

func resolveHandoffWorkspace(ctx context.Context, defaultWS Workspace) (Workspace, string, string) {
	ws := defaultWS
	wsName := ""
	if sc := SessionContextFromContext(ctx); sc != nil {
		if sc.Workspace != nil {
			ws = sc.Workspace
		}
		wsName = strings.TrimSpace(sc.Name)
	}
	root := ws.Root()
	canonical := canonicalizeRoot(root)
	if wsName == "" {
		wsName = filepath.Base(canonical)
	}
	return ws, wsName, canonical
}

func canonicalizeRoot(root string) string {
	if root == "" {
		return ""
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		return resolved
	}
	return root
}

func handoffIdentity(ctx context.Context, req *mcp.CallToolRequest) (fromClient, defaultSlot string) {
	var principalName, principalID string
	if p, ok := auth.PrincipalFrom(ctx); ok {
		principalID = strings.TrimSpace(p.ID)
		principalName = strings.TrimSpace(p.Name)
	}
	sid := SessionIDFromContext(ctx)
	if sid == "" {
		sid = SessionIDFromRequest(req)
	}
	shortSID := ""
	if sid != "" {
		shortSID = ShortSessionID(sid)
	}

	label := principalName
	if label == "" {
		label = principalID
	}
	switch {
	case label != "" && shortSID != "":
		fromClient = label + " (" + shortSID + ")"
	case label != "":
		fromClient = label
	case shortSID != "":
		fromClient = shortSID
	default:
		fromClient = "unknown"
	}

	if principalID != "" {
		defaultSlot = principalID
	} else {
		defaultSlot = "default"
	}
	return fromClient, defaultSlot
}

func handleHandoffGet(ctx context.Context, store *handoff.Store, ws Workspace, wsName, canonicalRoot string, defaultProcs *procman.Manager, switcher WorkspaceSwitcher, auditLogger *audit.Logger) (*mcp.CallToolResult, any, error) {
	snap := handoff.PickupSnapshot{
		Workspace: wsName,
	}

	var activeNoteTime time.Time
	sf, exists, err := store.Load(canonicalRoot)
	if err != nil {
		snap.Unavailable = append(snap.Unavailable, "note")
	} else if exists {
		note, older := handoff.SelectActiveNote(sf.Notes)
		if note != nil {
			scrubbed := scrubHandoffNote(*note, ws)
			snap.Note = &scrubbed
			activeNoteTime = scrubbed.UpdatedAt
		}
		if len(older) > 0 {
			snap.OlderNotes = make([]string, len(older))
			for i, o := range older {
				snap.OlderNotes[i] = ws.ScrubPaths(handoff.RedactSecrets(o))
			}
		}
	}

	var procs []procman.Info
	if mgr := resolveProcesses(ctx, defaultProcs); mgr != nil {
		procs = mgr.List()
	}

	var others []handoff.NamedWorkspace
	if lister, ok := switcher.(HandoffWorkspaceLister); ok {
		others = lister.ListWorkspaceRoots()
	}

	facts := handoff.GatherFacts(ctx, handoff.FactsRequest{
		CanonicalRoot: canonicalRoot,
		Store:         store,
		Git:           gitread.New(ws),
		ListHistory: func(limit int) ([]changehistory.Change, error) {
			return ws.ListHistory("", limit)
		},
		Processes:       procs,
		OtherWorkspaces: others,
		ActiveNoteTime:  activeNoteTime,
	})

	snap.Branch = facts.Branch
	snap.DirtyFiles = facts.DirtyFiles
	snap.DirtyTruncated = facts.DirtyTruncated
	snap.RecentLog = facts.RecentLog
	snap.History = facts.History
	snap.Processes = facts.Processes
	snap.Elsewhere = facts.Elsewhere
	if auditLogger != nil {
		if act := handoff.LastActivityFromAudit(ctx, auditLogger.Path(), canonicalRoot); act != nil {
			act.Target = ws.ScrubPaths(act.Target)
			snap.LastActivity = act
		}
	}
	if len(facts.Unavailable) > 0 {
		snap.Unavailable = append(snap.Unavailable, facts.Unavailable...)
	}

	if snap.Note != nil {
		stale, reasons := handoff.DetectStale(snap.Note, facts, time.Now().UTC())
		snap.NoteStale = stale
		snap.StaleReasons = reasons
	}

	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	return textResult(string(data)), nil, nil
}

func handleHandoffSave(ctx context.Context, req *mcp.CallToolRequest, store *handoff.Store, ws Workspace, wsName, canonicalRoot string, in handoffInput) (*mcp.CallToolResult, any, error) {
	fromClient, defaultSlot := handoffIdentity(ctx, req)
	// Gather git baseline before acquiring handoff.mu (leaf lock).
	baseBranch, baseCommit, fingerprint, _ := handoff.GitBaseline(ctx, canonicalRoot, gitread.New(ws))

	note := handoff.HandoffNote{
		Slot:        defaultSlot,
		Status:      in.Status,
		BaseBranch:  baseBranch,
		Summary:     in.Summary,
		TaskRef:     in.TaskRef,
		Decisions:   in.Decisions,
		DoNot:       in.DoNot,
		NextSteps:   in.NextSteps,
		Blockers:    in.Blockers,
		FromClient:  fromClient,
		UpdatedAt:   time.Now().UTC(),
		BaseCommit:  baseCommit,
		Fingerprint: fingerprint,
	}
	sf, err := store.Save(canonicalRoot, note, ws.ScrubPaths, workspace.IsSensitive)
	if err != nil {
		return nil, nil, err
	}
	saved := sf.Notes[0]
	msg := fmt.Sprintf("handoff saved: workspace=%s slot=%s status=%s updated_at=%s",
		wsName, saved.Slot, saved.Status, saved.UpdatedAt.UTC().Format(time.RFC3339))
	return textResult(msg), nil, nil
}

func handleHandoffClear(store *handoff.Store, wsName, canonicalRoot string) (*mcp.CallToolResult, any, error) {
	if err := store.Clear(canonicalRoot); err != nil {
		return nil, nil, err
	}
	return textResult(fmt.Sprintf("handoff cleared: workspace=%s", wsName)), nil, nil
}

func scrubHandoffNote(n handoff.HandoffNote, ws Workspace) handoff.HandoffNote {
	scrub := func(s string) string {
		return ws.ScrubPaths(handoff.RedactSecrets(s))
	}
	scrubSlice := func(items []string) []string {
		if len(items) == 0 {
			return nil
		}
		out := make([]string, len(items))
		for i, v := range items {
			out[i] = scrub(v)
		}
		return out
	}
	n.Summary = scrub(n.Summary)
	n.Decisions = scrubSlice(n.Decisions)
	n.DoNot = scrubSlice(n.DoNot)
	n.NextSteps = scrubSlice(n.NextSteps)
	n.Blockers = scrubSlice(n.Blockers)
	n.FromClient = scrub(n.FromClient)
	return n
}
