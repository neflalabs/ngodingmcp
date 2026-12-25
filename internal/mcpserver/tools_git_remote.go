package mcpserver

// Consolidated git remote & GitHub tools (gated by ModuleGitRemote):
// - git_remote (actions: list, add, set_url, remove, fetch, pull, push, merge)
// - github (actions: create_repo, repo_view, repo_edit, runs, run_view, run_rerun)
//
// push never forces and never pushes tags or deletes remote branches, pull
// only fast-forwards, merge aborts itself on conflict, and network commands
// never prompt for a password.

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ngodingmcp/internal/gitwrite"
)

type gitRemoteArgs struct {
	Action       string `json:"action,omitempty" jsonschema:"list (default), add, set_url, remove, fetch, pull, push or merge"`
	Name         string `json:"name,omitempty" jsonschema:"remote name, e.g. origin (add/set_url/remove)"`
	URL          string `json:"url,omitempty" jsonschema:"https or ssh repository URL (add/set_url)"`
	Remote       string `json:"remote,omitempty" jsonschema:"remote name (fetch/pull/push; default upstream/origin)"`
	Prune        bool   `json:"prune,omitempty" jsonschema:"prune deleted remote branches (fetch)"`
	Branch       string `json:"branch,omitempty" jsonschema:"branch name (pull/push)"`
	RemoteBranch string `json:"remote_branch,omitempty" jsonschema:"remote branch name (push)"`
	SetUpstream  bool   `json:"set_upstream,omitempty" jsonschema:"set upstream on first push (push)"`
	Ref          string `json:"ref,omitempty" jsonschema:"branch, origin/<branch> or commit (merge)"`
	FFOnly       bool   `json:"ff_only,omitempty" jsonschema:"fast-forward only (merge)"`
	Message      string `json:"message,omitempty" jsonschema:"merge commit message (merge)"`
}

type gitRemoteOut struct {
	Message string            `json:"message"`
	Remotes []gitwrite.Remote `json:"remotes,omitempty"`
}

type gitHubArgs struct {
	Action       string   `json:"action" jsonschema:"create_repo, repo_view, repo_edit, runs, run_view or run_rerun"`
	Name         string   `json:"name,omitempty" jsonschema:"repository name (create_repo)"`
	Owner        string   `json:"owner,omitempty" jsonschema:"org; defaults to gh account (create_repo)"`
	Visibility   string   `json:"visibility,omitempty" jsonschema:"private (default), public or internal (create_repo)"`
	Description  string   `json:"description,omitempty" jsonschema:"one-line description (create_repo/repo_edit)"`
	Homepage     string   `json:"homepage,omitempty" jsonschema:"homepage URL (repo_edit)"`
	AddTopics    []string `json:"add_topics,omitempty" jsonschema:"topics to add (repo_edit)"`
	RemoveTopics []string `json:"remove_topics,omitempty" jsonschema:"topics to remove (repo_edit)"`
	Remote       string   `json:"remote,omitempty" jsonschema:"remote name (create_repo, default origin)"`
	SkipRemote   bool     `json:"skip_remote,omitempty" jsonschema:"create only; no remote (create_repo)"`
	Workflow     string   `json:"workflow,omitempty" jsonschema:"workflow name, e.g. ci.yml (runs/run_view)"`
	Branch       string   `json:"branch,omitempty" jsonschema:"branch filter (runs/run_view)"`
	Status       string   `json:"status,omitempty" jsonschema:"status or conclusion (runs)"`
	Limit        int      `json:"limit,omitempty" jsonschema:"max runs, default 10, max 50 (runs)"`
	RunID        int64    `json:"run_id,omitempty" jsonschema:"run ID; 0=latest (run_view/run_rerun)"`
	FailedLogs   bool     `json:"failed_logs,omitempty" jsonschema:"include failed step logs (run_view)"`
	FailedOnly   bool     `json:"failed_only,omitempty" jsonschema:"only failed jobs (run_rerun)"`
}

type gitHubRunRerunOut struct {
	Message string `json:"message"`
}

// network marks a tool that talks to a remote server.
func network(a *mcp.ToolAnnotations) *mcp.ToolAnnotations {
	a.OpenWorldHint = boolPtr(true)
	return a
}

func addGitRemoteTools(s *mcp.Server, ws Workspace, g *gitwrite.Git) {
	addGitRemoteTool(s, ws, g)
	addGitHubTool(s, g)
}

func addGitRemoteTool(s *mcp.Server, ws Workspace, g *gitwrite.Git) {
	addUntypedTool(s, &mcp.Tool{
		Name:        "git_remote",
		Description: "Manage remotes and sync with upstream. action: list (default), add, set_url, remove, fetch, pull (ff-only), push (no force/tags/delete) or merge (aborts on conflict).",
		Annotations: network(destructive()),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in gitRemoteArgs) (*mcp.CallToolResult, any, error) {
		active := sessionGitWrite(ctx, g)
		switch strings.ToLower(strings.TrimSpace(in.Action)) {
		case "", "list":
			list, err := active.Remotes(ctx)
			if err != nil {
				return nil, nil, err
			}
			if len(list) == 0 {
				msg := "no remotes configured; add one with action=add, or create a GitHub repository with github action=create_repo"
				return textResult(msg), gitRemoteOut{Message: msg}, nil
			}
			var b strings.Builder
			for _, r := range list {
				fmt.Fprintf(&b, "%s\t%s\n", r.Name, r.FetchURL)
				if r.PushURL != "" {
					fmt.Fprintf(&b, "%s\t%s (push)\n", r.Name, r.PushURL)
				}
			}
			msg := fmt.Sprintf("%d remote(s)", len(list))
			return textResult(b.String()), gitRemoteOut{Message: msg, Remotes: list}, nil
		case "add":
			unlock := lockWrite(ctx)
			defer unlock()
			msg, err := active.AddRemote(ctx, in.Name, in.URL)
			return remoteMessage(msg, err)
		case "set_url", "set-url":
			unlock := lockWrite(ctx)
			defer unlock()
			msg, err := active.SetRemoteURL(ctx, in.Name, in.URL)
			return remoteMessage(msg, err)
		case "remove", "rm":
			unlock := lockWrite(ctx)
			defer unlock()
			msg, err := active.RemoveRemote(ctx, in.Name)
			return remoteMessage(msg, err)
		case "fetch":
			unlock := lockWrite(ctx)
			defer unlock()
			res, err := active.Fetch(ctx, gitwrite.FetchOptions{Remote: in.Remote, Prune: in.Prune})
			if err != nil {
				return nil, nil, err
			}
			notifyGitChange(ctx, ws, "fetch")
			if res.UpToDate {
				return textResult("fetched " + res.Remote + ": already up to date"), res, nil
			}
			return textResult(fmt.Sprintf("fetched %s:\n  %s", res.Remote, strings.Join(res.Updates, "\n  "))), res, nil
		case "pull":
			unlock := lockWrite(ctx)
			defer unlock()
			res, err := active.Pull(ctx, gitwrite.PullOptions{Remote: in.Remote, Branch: in.Branch})
			if err != nil {
				return nil, nil, err
			}
			notifyGitChange(ctx, ws, "pull")
			src := res.Remote + "/" + res.RemoteBranch
			if res.UpToDate {
				text := fmt.Sprintf("%s is up to date with %s", res.Branch, src)
				if res.Ahead > 0 {
					text += fmt.Sprintf(" (%d local commit(s) not pushed yet)", res.Ahead)
				}
				return textResult(text), res, nil
			}
			from := res.From
			if from == "" {
				from = "(empty)"
			}
			text := fmt.Sprintf("fast-forwarded %s %s..%s from %s (%d commit(s))", res.Branch, from, res.To, src, res.Commits)
			if res.Summary != "" {
				text += "\n" + res.Summary
			}
			return textResult(text), res, nil
		case "push":
			unlock := lockWrite(ctx)
			defer unlock()
			res, err := active.Push(ctx, gitwrite.PushOptions{Remote: in.Remote, Branch: in.Branch, RemoteBranch: in.RemoteBranch, SetUpstream: in.SetUpstream})
			if err != nil {
				return nil, nil, err
			}
			notifyGitChange(ctx, ws, "push")
			text := fmt.Sprintf("%s: %s -> %s/%s", res.Status, res.Branch, res.Remote, res.RemoteBranch)
			if res.Summary != "" && res.Summary != "[up to date]" {
				text += " (" + res.Summary + ")"
			}
			if res.UpstreamSet {
				text += fmt.Sprintf("\nupstream of %s is now %s/%s", res.Branch, res.Remote, res.RemoteBranch)
			}
			return textResult(text), res, nil
		case "merge":
			unlock := lockWrite(ctx)
			defer unlock()
			res, err := active.Merge(ctx, gitwrite.MergeOptions{Ref: in.Ref, FFOnly: in.FFOnly, Message: in.Message})
			if err != nil {
				var conflict *gitwrite.MergeConflictError
				if errors.As(err, &conflict) {
					return nil, nil, conflict
				}
				return nil, nil, err
			}
			notifyGitChange(ctx, ws, "merge")
			if res.UpToDate {
				return textResult(fmt.Sprintf("%s already contains %s", res.Branch, res.Ref)), res, nil
			}
			kind := "merged"
			if res.FastForward {
				kind = "fast-forwarded"
			}
			text := fmt.Sprintf("%s %s into %s (%s..%s)", kind, res.Ref, res.Branch, res.From, res.To)
			if res.Summary != "" {
				text += "\n" + res.Summary
			}
			return textResult(text), res, nil
		default:
			return nil, nil, fmt.Errorf("unknown action %q; use list, add, set_url, remove, fetch, pull, push or merge", in.Action)
		}
	})
}

func addGitHubTool(s *mcp.Server, g *gitwrite.Git) {
	addUntypedTool(s, &mcp.Tool{
		Name:        "github",
		Description: "GitHub operations via gh. action: create_repo, repo_view, repo_edit, runs, run_view or run_rerun.",
		Annotations: network(additive()),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in gitHubArgs) (*mcp.CallToolResult, any, error) {
		active := sessionGitWrite(ctx, g)
		switch strings.ToLower(strings.TrimSpace(in.Action)) {
		case "create_repo":
			unlock := lockWrite(ctx)
			defer unlock()
			res, err := active.CreateGitHubRepo(ctx, gitwrite.GitHubRepoOptions{
				Name: in.Name, Owner: in.Owner, Visibility: in.Visibility, Description: in.Description,
				Remote: in.Remote, SkipRemote: in.SkipRemote,
			})
			if err != nil {
				return nil, nil, err
			}
			text := fmt.Sprintf("created %s repository %s\n%s", res.Visibility, res.URL, res.Note)
			return textResult(text), res, nil
		case "repo_view":
			res, err := active.ViewGitHubRepo(ctx)
			if err != nil {
				return nil, nil, err
			}
			return textResult(formatGitHubRepoInfo(res)), res, nil
		case "repo_edit":
			opts := gitwrite.GitHubRepoEditOptions{
				AddTopics:    in.AddTopics,
				RemoveTopics: in.RemoveTopics,
			}
			if in.Description != "" {
				desc := in.Description
				opts.Description = &desc
			}
			if in.Homepage != "" {
				hp := in.Homepage
				opts.Homepage = &hp
			}
			res, err := active.EditGitHubRepo(ctx, opts)
			if err != nil {
				return nil, nil, err
			}
			return textResult("updated:\n" + formatGitHubRepoInfo(res)), res, nil
		case "runs":
			res, err := active.ListGitHubRuns(ctx, gitwrite.GitHubRunsOptions{
				Workflow: in.Workflow, Branch: in.Branch, Status: in.Status, Limit: in.Limit,
			})
			if err != nil {
				return nil, nil, err
			}
			if len(res.Runs) == 0 {
				return textResult("no GitHub Actions workflow runs found"), res, nil
			}
			var b strings.Builder
			for _, r := range res.Runs {
				state := r.Status
				if r.Conclusion != "" {
					state = r.Conclusion
				}
				fmt.Fprintf(&b, "#%d (id: %d) [%s] %s — %s (%s @ %s) %s\n",
					r.Number, r.DatabaseID, state, r.WorkflowName, r.DisplayTitle, r.HeadBranch, r.HeadSha, r.CreatedAt)
			}
			return textResult(b.String()), res, nil
		case "run_view":
			res, err := active.ViewGitHubRun(ctx, gitwrite.GitHubRunViewOptions{
				RunID: in.RunID, Workflow: in.Workflow, Branch: in.Branch, FailedLogs: in.FailedLogs,
			})
			if err != nil {
				return nil, nil, err
			}
			state := res.Status
			if res.Conclusion != "" {
				state = res.Conclusion
			}
			var b strings.Builder
			fmt.Fprintf(&b, "%s #%d (id: %d) — %s\n", res.WorkflowName, res.Number, res.DatabaseID, state)
			fmt.Fprintf(&b, "Title: %s (%s @ %s, event: %s)\n", res.DisplayTitle, res.HeadBranch, res.HeadSha, res.Event)
			fmt.Fprintf(&b, "URL: %s\n", res.URL)
			for _, j := range res.Jobs {
				jState := j.Status
				if j.Conclusion != "" {
					jState = j.Conclusion
				}
				fmt.Fprintf(&b, "\nJob: %s [%s]\n", j.Name, jState)
				for _, st := range j.Steps {
					sState := st.Status
					if st.Conclusion != "" {
						sState = st.Conclusion
					}
					fmt.Fprintf(&b, "  %d. %s [%s]\n", st.Number, st.Name, sState)
				}
			}
			if res.FailedLogs != "" {
				b.WriteString("\n--- Failed Logs ---\n")
				b.WriteString(res.FailedLogs)
				if res.LogsTruncated {
					b.WriteString("\n[logs truncated to last 32 KiB]")
				}
			}
			return textResult(b.String()), res, nil
		case "run_rerun":
			msg, err := active.RerunGitHubRun(ctx, in.RunID, in.FailedOnly)
			if err != nil {
				return nil, nil, err
			}
			return textResult(msg), gitHubRunRerunOut{Message: msg}, nil
		default:
			return nil, nil, fmt.Errorf("unknown action %q; use create_repo, repo_view, repo_edit, runs, run_view or run_rerun", in.Action)
		}
	})
}

func formatGitHubRepoInfo(r gitwrite.GitHubRepoInfo) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s (%s)\n", r.NameWithOwner, r.Visibility)
	fmt.Fprintf(&b, "URL: %s\n", r.URL)
	if r.Description != "" {
		fmt.Fprintf(&b, "Description: %s\n", r.Description)
	} else {
		b.WriteString("Description: (none)\n")
	}
	if r.HomepageURL != "" {
		fmt.Fprintf(&b, "Homepage: %s\n", r.HomepageURL)
	}
	if len(r.Topics) > 0 {
		fmt.Fprintf(&b, "Topics: %s\n", strings.Join(r.Topics, ", "))
	}
	return strings.TrimRight(b.String(), "\n")
}

func remoteMessage(msg string, err error) (*mcp.CallToolResult, gitRemoteOut, error) {
	return messageOut(msg, err, func(m string) gitRemoteOut { return gitRemoteOut{Message: m} })
}
