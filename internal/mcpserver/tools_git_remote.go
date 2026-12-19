package mcpserver

// Git remote tools, always registered with the other git tools:
// git_remote, git_fetch, git_pull, git_push, git_merge and
// git_github_create_repo (internal/gitwrite remote.go and github.go).
//
// push never forces and never pushes tags or deletes remote branches, pull
// only fast-forwards, merge aborts itself on conflict, and network commands
// never prompt for a password: they use the user's own ssh-agent, ssh keys,
// global git credential helper or gh login, and fail fast with a hint
// otherwise.

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ngodingmcp/internal/gitwrite"
)

type gitRemoteArgs struct {
	Action string `json:"action,omitempty" jsonschema:"list (default), add, set_url or remove"`
	Name   string `json:"name,omitempty" jsonschema:"remote name, e.g. origin"`
	URL    string `json:"url,omitempty" jsonschema:"https or ssh repository URL"`
}

type gitRemoteOut struct {
	Message string            `json:"message"`
	Remotes []gitwrite.Remote `json:"remotes,omitempty"`
}

type gitFetchArgs struct {
	Remote string `json:"remote,omitempty" jsonschema:"remote to fetch (default: the current branch's upstream remote, else origin)"`
	Prune  bool   `json:"prune,omitempty" jsonschema:"prune deleted remote branches"`
}

type gitPullArgs struct {
	Remote string `json:"remote,omitempty" jsonschema:"remote (default upstream, else origin)"`
	Branch string `json:"branch,omitempty" jsonschema:"remote branch (default upstream, else current)"`
}

type gitPushArgs struct {
	Remote       string `json:"remote,omitempty" jsonschema:"remote (default upstream, else origin)"`
	Branch       string `json:"branch,omitempty" jsonschema:"local branch (default current)"`
	RemoteBranch string `json:"remote_branch,omitempty" jsonschema:"remote branch (default upstream, else same)"`
	SetUpstream  bool   `json:"set_upstream,omitempty" jsonschema:"set upstream (first push)"`
}

type gitMergeArgs struct {
	Ref     string `json:"ref" jsonschema:"branch, origin/<branch> or commit"`
	FFOnly  bool   `json:"ff_only,omitempty" jsonschema:"fast-forward only"`
	Message string `json:"message,omitempty" jsonschema:"merge commit message"`
}

type gitHubCreateRepoArgs struct {
	Name        string `json:"name" jsonschema:"repository name"`
	Owner       string `json:"owner,omitempty" jsonschema:"org; defaults to the gh account"`
	Visibility  string `json:"visibility,omitempty" jsonschema:"private (default), public or internal"`
	Description string `json:"description,omitempty" jsonschema:"one-line description"`
	Remote      string `json:"remote,omitempty" jsonschema:"remote (default origin)"`
	SkipRemote  bool   `json:"skip_remote,omitempty" jsonschema:"create only; no remote"`
}

type gitHubRunsArgs struct {
	Workflow string `json:"workflow,omitempty" jsonschema:"workflow name, e.g. ci.yml"`
	Branch   string `json:"branch,omitempty" jsonschema:"branch filter"`
	Status   string `json:"status,omitempty" jsonschema:"status or conclusion"`
	Limit    int    `json:"limit,omitempty" jsonschema:"max runs (default 10, max 50)"`
}

type gitHubRunViewArgs struct {
	RunID      int64  `json:"run_id,omitempty" jsonschema:"run ID; 0 = latest"`
	Workflow   string `json:"workflow,omitempty" jsonschema:"workflow name when run_id is 0"`
	Branch     string `json:"branch,omitempty" jsonschema:"branch filter when run_id is 0"`
	FailedLogs bool   `json:"failed_logs,omitempty" jsonschema:"include failed step logs (last 32 KiB)"`
}

type gitHubRunRerunArgs struct {
	RunID      int64 `json:"run_id" jsonschema:"run ID from git_github_runs"`
	FailedOnly bool  `json:"failed_only,omitempty" jsonschema:"only failed jobs"`
}

type gitHubRunRerunOut struct {
	Message string `json:"message"`
}

// network marks a tool that talks to a remote server.
func network(a *mcp.ToolAnnotations) *mcp.ToolAnnotations {
	a.OpenWorldHint = boolPtr(true)
	return a
}

func addGitRemoteTools(s *mcp.Server, g *gitwrite.Git) {
	addGitRemoteTool(s, g)
	addGitFetchTool(s, g)
	addGitPullTool(s, g)
	addGitPushTool(s, g)
	addGitMergeTool(s, g)
	addGitHubRepoTool(s, g)
	addGitHubRunsTool(s, g)
	addGitHubRunViewTool(s, g)
	addGitHubRunRerunTool(s, g)
}

func addGitRemoteTool(s *mcp.Server, g *gitwrite.Git) {
	addUntypedTool(s, &mcp.Tool{
		Name:        "git_remote",
		Description: "List, add, set_url or remove remotes; https/ssh only, no credentials.",
		Annotations: destructive(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in gitRemoteArgs) (*mcp.CallToolResult, gitRemoteOut, error) {
		active := sessionGitWrite(ctx, g)
		switch strings.ToLower(strings.TrimSpace(in.Action)) {
		case "", "list":
			list, err := active.Remotes(ctx)
			if err != nil {
				return nil, gitRemoteOut{}, err
			}
			if len(list) == 0 {
				msg := "no remotes configured; add one with action=add, or create a GitHub repository with git_github_create_repo"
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
		default:
			return nil, gitRemoteOut{}, fmt.Errorf("unknown action %q; use list, add, set_url or remove", in.Action)
		}
	})

}

func addGitFetchTool(s *mcp.Server, g *gitwrite.Git) {
	addUntypedTool(s, &mcp.Tool{
		Name: "git_fetch",
		Description: "Download new commits and branches from a remote into remote-tracking branches (origin/main etc.). " +
			"Local branches and files are unchanged.",
		Annotations: network(additiveIdempotent()),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in gitFetchArgs) (*mcp.CallToolResult, gitwrite.FetchResult, error) {
		unlock := lockWrite(ctx)
		defer unlock()
		res, err := sessionGitWrite(ctx, g).Fetch(ctx, gitwrite.FetchOptions{Remote: in.Remote, Prune: in.Prune})
		if err != nil {
			return nil, gitwrite.FetchResult{}, err
		}
		if res.UpToDate {
			return textResult("fetched " + res.Remote + ": already up to date"), res, nil
		}
		return textResult(fmt.Sprintf("fetched %s:\n  %s", res.Remote, strings.Join(res.Updates, "\n  "))), res, nil
	})

}

func addGitPullTool(s *mcp.Server, g *gitwrite.Git) {
	addUntypedTool(s, &mcp.Tool{
		Name:        "git_pull",
		Description: "Fetch and fast-forward the current branch; diverged is refused (use git_merge).",
		Annotations: network(additive()),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in gitPullArgs) (*mcp.CallToolResult, gitwrite.PullResult, error) {
		unlock := lockWrite(ctx)
		defer unlock()
		res, err := sessionGitWrite(ctx, g).Pull(ctx, gitwrite.PullOptions{Remote: in.Remote, Branch: in.Branch})
		if err != nil {
			return nil, gitwrite.PullResult{}, err
		}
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
	})

}

func addGitPushTool(s *mcp.Server, g *gitwrite.Git) {
	addUntypedTool(s, &mcp.Tool{
		Name:        "git_push",
		Description: "Push one local branch (default current) to a remote; never force, delete or push tags.",
		Annotations: network(additive()),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in gitPushArgs) (*mcp.CallToolResult, gitwrite.PushResult, error) {
		unlock := lockWrite(ctx)
		defer unlock()
		res, err := sessionGitWrite(ctx, g).Push(ctx, gitwrite.PushOptions{Remote: in.Remote, Branch: in.Branch, RemoteBranch: in.RemoteBranch, SetUpstream: in.SetUpstream})
		if err != nil {
			return nil, gitwrite.PushResult{}, err
		}
		text := fmt.Sprintf("%s: %s -> %s/%s", res.Status, res.Branch, res.Remote, res.RemoteBranch)
		if res.Summary != "" && res.Summary != "[up to date]" {
			text += " (" + res.Summary + ")"
		}
		if res.UpstreamSet {
			text += fmt.Sprintf("\nupstream of %s is now %s/%s", res.Branch, res.Remote, res.RemoteBranch)
		}
		return textResult(text), res, nil
	})

}

func addGitMergeTool(s *mcp.Server, g *gitwrite.Git) {
	addUntypedTool(s, &mcp.Tool{
		Name:        "git_merge",
		Description: "Merge a branch, origin/<branch> or commit; needs a clean tree; conflicts abort and list files.",
		Annotations: additive(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in gitMergeArgs) (*mcp.CallToolResult, gitwrite.MergeResult, error) {
		unlock := lockWrite(ctx)
		defer unlock()
		res, err := sessionGitWrite(ctx, g).Merge(ctx, gitwrite.MergeOptions{Ref: in.Ref, FFOnly: in.FFOnly, Message: in.Message})
		if err != nil {
			var conflict *gitwrite.MergeConflictError
			if errors.As(err, &conflict) {
				return nil, gitwrite.MergeResult{}, conflict
			}
			return nil, gitwrite.MergeResult{}, err
		}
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
	})

}

func addGitHubRepoTool(s *mcp.Server, g *gitwrite.Git) {
	addUntypedTool(s, &mcp.Tool{
		Name:        "git_github_create_repo",
		Description: "Create an empty GitHub repo with gh and add it as remote origin; private by default; nothing is pushed.",
		Annotations: network(additive()),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in gitHubCreateRepoArgs) (*mcp.CallToolResult, gitwrite.GitHubRepoResult, error) {
		unlock := lockWrite(ctx)
		defer unlock()
		res, err := sessionGitWrite(ctx, g).CreateGitHubRepo(ctx, gitwrite.GitHubRepoOptions{
			Name: in.Name, Owner: in.Owner, Visibility: in.Visibility, Description: in.Description,
			Remote: in.Remote, SkipRemote: in.SkipRemote,
		})
		if err != nil {
			return nil, gitwrite.GitHubRepoResult{}, err
		}
		text := fmt.Sprintf("created %s repository %s\n%s", res.Visibility, res.URL, res.Note)
		return textResult(text), res, nil
	})

}

func addGitHubRunsTool(s *mcp.Server, g *gitwrite.Git) {
	addTextTool(s, &mcp.Tool{
		Name:        "git_github_runs",
		Description: "List recent GitHub Actions runs via gh.",
		Annotations: network(readOnly()),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in gitHubRunsArgs) (*mcp.CallToolResult, gitwrite.GitHubRunsResult, error) {
		res, err := sessionGitWrite(ctx, g).ListGitHubRuns(ctx, gitwrite.GitHubRunsOptions{
			Workflow: in.Workflow, Branch: in.Branch, Status: in.Status, Limit: in.Limit,
		})
		if err != nil {
			return nil, gitwrite.GitHubRunsResult{}, err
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
	})

}

func addGitHubRunViewTool(s *mcp.Server, g *gitwrite.Git) {
	addTextTool(s, &mcp.Tool{
		Name:        "git_github_run_view",
		Description: "Inspect an Actions run: jobs, steps, status; failed_logs adds failed step logs.",
		Annotations: network(readOnly()),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in gitHubRunViewArgs) (*mcp.CallToolResult, gitwrite.GitHubRunDetail, error) {
		res, err := sessionGitWrite(ctx, g).ViewGitHubRun(ctx, gitwrite.GitHubRunViewOptions{
			RunID: in.RunID, Workflow: in.Workflow, Branch: in.Branch, FailedLogs: in.FailedLogs,
		})
		if err != nil {
			return nil, gitwrite.GitHubRunDetail{}, err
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
	})

}

func addGitHubRunRerunTool(s *mcp.Server, g *gitwrite.Git) {
	addUntypedTool(s, &mcp.Tool{
		Name:        "git_github_run_rerun",
		Description: "Re-run an Actions run; failed_only only failed jobs.",
		Annotations: network(additive()),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in gitHubRunRerunArgs) (*mcp.CallToolResult, gitHubRunRerunOut, error) {
		msg, err := sessionGitWrite(ctx, g).RerunGitHubRun(ctx, in.RunID, in.FailedOnly)
		if err != nil {
			return nil, gitHubRunRerunOut{}, err
		}
		return textResult(msg), gitHubRunRerunOut{Message: msg}, nil
	})
}
func remoteMessage(msg string, err error) (*mcp.CallToolResult, gitRemoteOut, error) {
	if err != nil {
		return nil, gitRemoteOut{}, err
	}
	return textResult(msg), gitRemoteOut{Message: msg}, nil
}
