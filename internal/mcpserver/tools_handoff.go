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
	Slot      string   `json:"slot,omitempty"`
	All       bool     `json:"all,omitempty"`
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
			return handleHandoffClear(ctx, req, store, ws, wsName, canonicalRoot, in)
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

	var sessionLabel string
	if sc := SessionContextFromContext(ctx); sc != nil {
		sessionLabel = strings.TrimSpace(sc.Label)
	}
	label := sessionLabel
	if label == "" {
		label = principalName
	}
	fromClient = handoff.FormatClientLabel(label, principalID, shortSID)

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
			facts.LastActivityTime = act.At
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

	data, err := json.Marshal(snap)
	if err != nil {
		return nil, nil, err
	}
	return textResult(string(data)), nil, nil
}

func handleHandoffSave(ctx context.Context, req *mcp.CallToolRequest, store *handoff.Store, ws Workspace, wsName, canonicalRoot string, in handoffInput) (*mcp.CallToolResult, any, error) {
	fromClient, defaultSlot := handoffIdentity(ctx, req)
	// Gather git baseline before acquiring handoff.mu (leaf lock).
	base := handoff.CaptureGitBaseline(ctx, canonicalRoot, gitread.New(ws))

	note := handoff.HandoffNote{
		Slot:               defaultSlot,
		Status:             in.Status,
		BaseBranch:         base.Branch,
		Summary:            in.Summary,
		TaskRef:            in.TaskRef,
		Decisions:          in.Decisions,
		DoNot:              in.DoNot,
		NextSteps:          in.NextSteps,
		Blockers:           in.Blockers,
		FromClient:         fromClient,
		UpdatedAt:          time.Now().UTC(),
		BaseCommit:         base.Head,
		Fingerprint:        base.Fingerprint,
		BaselineUnverified: base.Unverified,
	}
	sf, warnings, err := store.SaveWithWarnings(canonicalRoot, note, ws.ScrubPaths, workspace.IsSensitive)
	if err != nil {
		return nil, nil, err
	}
	saved := sf.Notes[0]
	notifyHandoff(ws, "save", saved.Slot)
	msg := fmt.Sprintf("handoff saved: workspace=%s slot=%s status=%s updated_at=%s",
		wsName, saved.Slot, saved.Status, saved.UpdatedAt.UTC().Format(time.RFC3339))
	if len(warnings) > 0 {
		msg += " warnings=" + strings.Join(warnings, ",")
	}
	return textResult(msg), nil, nil
}

func notifyHandoff(ws Workspace, action, slot string) {
	if n, ok := ws.(interface {
		Notify(op, relPath, from string)
	}); ok {
		n.Notify("handoff", action, slot)
	}
}

func handleHandoffClear(ctx context.Context, req *mcp.CallToolRequest, store *handoff.Store, ws Workspace, wsName, canonicalRoot string, in handoffInput) (*mcp.CallToolResult, any, error) {
	if in.All {
		if err := store.Clear(canonicalRoot); err != nil {
			return nil, nil, err
		}
		notifyHandoff(ws, "clear", "")
		return textResult(fmt.Sprintf("handoff cleared: workspace=%s all=true", wsName)), nil, nil
	}

	targetSlot := strings.TrimSpace(in.Slot)
	if targetSlot == "" && strings.TrimSpace(in.TaskRef) != "" {
		ref, err := handoff.NormalizeTaskRef(in.TaskRef, workspace.IsSensitive)
		if err != nil {
			return nil, nil, err
		}
		targetSlot = ref
	}
	if targetSlot == "" {
		_, defaultSlot := handoffIdentity(ctx, req)
		targetSlot = defaultSlot
	}
	removed, err := store.ClearSlot(canonicalRoot, targetSlot)
	if err != nil {
		return nil, nil, err
	}
	if !removed {
		return textResult(fmt.Sprintf("handoff clear: no matching slot %q in workspace=%s (use all=true to remove all slots)", targetSlot, wsName)), nil, nil
	}
	notifyHandoff(ws, "clear", targetSlot)
	return textResult(fmt.Sprintf("handoff cleared: workspace=%s slot=%s", wsName, targetSlot)), nil, nil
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
	n.TaskRef = scrub(n.TaskRef)
	n.Decisions = scrubSlice(n.Decisions)
	n.DoNot = scrubSlice(n.DoNot)
	n.NextSteps = scrubSlice(n.NextSteps)
	n.Blockers = scrubSlice(n.Blockers)
	n.FromClient = scrub(n.FromClient)
	return n
}
