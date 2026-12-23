//go:build unix

package gitwrite

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitHubRepoViewAndEdit(t *testing.T) {
	g, _ := newGit(t)
	ctx := context.Background()
	if _, err := g.Init(ctx, "main"); err != nil {
		t.Fatal(err)
	}

	argsLog := filepath.Join(t.TempDir(), "gh-args.log")
	_ = fakeGH(t, `
printf '%s\n' "$*" >> "`+argsLog+`"
case "$1 $2" in
  "repo view")
    cat <<'JSON'
{"nameWithOwner":"neflalabs/ngodingmcp","description":"Updated MCP server","homepageUrl":"https://neflalabs.dev","isPrivate":false,"url":"https://github.com/neflalabs/ngodingmcp","repositoryTopics":[{"name":"mcp"},{"name":"go"}]}
JSON
    ;;
  "repo edit")
    ;;
  *)
    echo "unexpected args: $@" >&2
    exit 1
    ;;
esac
`)

	info, err := g.ViewGitHubRepo(ctx)
	if err != nil {
		t.Fatalf("ViewGitHubRepo: %v", err)
	}
	if info.NameWithOwner != "neflalabs/ngodingmcp" || info.Description != "Updated MCP server" || len(info.Topics) != 2 {
		t.Fatalf("unexpected info: %+v", info)
	}

	desc := "Updated MCP server"
	hp := "https://neflalabs.dev"
	edited, err := g.EditGitHubRepo(ctx, GitHubRepoEditOptions{
		Description:  &desc,
		Homepage:     &hp,
		AddTopics:    []string{"mcp"},
		RemoveTopics: []string{"old-topic"},
	})
	if err != nil {
		t.Fatalf("EditGitHubRepo: %v", err)
	}
	if edited.HomepageURL != "https://neflalabs.dev" {
		t.Fatalf("unexpected edited info: %+v", edited)
	}

	calls, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatal(err)
	}
	got := string(calls)
	for _, want := range []string{"repo edit", "--description", "Updated MCP server", "--homepage", "https://neflalabs.dev", "--add-topic", "mcp", "--remove-topic", "old-topic"} {
		if !strings.Contains(got, want) {
			t.Errorf("gh log missing %q:\n%s", want, got)
		}
	}

	// Validation errors
	if _, err := g.EditGitHubRepo(ctx, GitHubRepoEditOptions{}); err == nil {
		t.Error("expected error when no edit option is provided")
	}
	badDesc := "line1\nline2"
	if _, err := g.EditGitHubRepo(ctx, GitHubRepoEditOptions{Description: &badDesc}); err == nil {
		t.Error("expected error on multiline description")
	}
	badHP := "javascript:alert(1)"
	if _, err := g.EditGitHubRepo(ctx, GitHubRepoEditOptions{Homepage: &badHP}); err == nil {
		t.Error("expected error on non-http homepage URL")
	}
	if _, err := g.EditGitHubRepo(ctx, GitHubRepoEditOptions{AddTopics: []string{"BAD TOPIC!"}}); err == nil {
		t.Error("expected error on invalid topic")
	}
}
