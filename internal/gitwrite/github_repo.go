package gitwrite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// GitHubRepoInfo describes the repository metadata shown in GitHub's About box.
type GitHubRepoInfo struct {
	NameWithOwner string   `json:"name_with_owner"`
	Description   string   `json:"description"`
	HomepageURL   string   `json:"homepage_url"`
	Visibility    string   `json:"visibility"`
	Topics        []string `json:"topics"`
	URL           string   `json:"url"`
}

// GitHubRepoEditOptions configures `gh repo edit` for repository metadata.
type GitHubRepoEditOptions struct {
	Description  *string
	Homepage     *string
	AddTopics    []string
	RemoveTopics []string
}

var ghTopicName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,49}$`)

type ghRepoViewJSON struct {
	NameWithOwner    string `json:"nameWithOwner"`
	Description      string `json:"description"`
	HomepageURL      string `json:"homepageUrl"`
	IsPrivate        bool   `json:"isPrivate"`
	URL              string `json:"url"`
	RepositoryTopics []struct {
		Name string `json:"name"`
	} `json:"repositoryTopics"`
}

// ViewGitHubRepo reads the repository's GitHub metadata (About description,
// homepage URL, visibility, and topics) using `gh repo view`.
func (g *Git) ViewGitHubRepo(ctx context.Context) (GitHubRepoInfo, error) {
	if err := g.requireRoot(ctx); err != nil {
		return GitHubRepoInfo{}, err
	}
	out, err := g.gh(ctx, "repo", "view", "--json", "nameWithOwner,description,homepageUrl,isPrivate,repositoryTopics,url")
	if err != nil {
		return GitHubRepoInfo{}, err
	}
	var raw ghRepoViewJSON
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		return GitHubRepoInfo{}, fmt.Errorf("failed to parse gh repo view output: %w", err)
	}
	topics := make([]string, 0, len(raw.RepositoryTopics))
	for _, t := range raw.RepositoryTopics {
		if t.Name != "" {
			topics = append(topics, t.Name)
		}
	}
	vis := "PUBLIC"
	if raw.IsPrivate {
		vis = "PRIVATE"
	}
	return GitHubRepoInfo{
		NameWithOwner: raw.NameWithOwner,
		Description:   raw.Description,
		HomepageURL:   raw.HomepageURL,
		Visibility:    vis,
		Topics:        topics,
		URL:           raw.URL,
	}, nil
}

// EditGitHubRepo updates the repository's About description, homepage URL,
// and/or topics using `gh repo edit`, then returns the updated metadata.
func (g *Git) EditGitHubRepo(ctx context.Context, o GitHubRepoEditOptions) (GitHubRepoInfo, error) {
	if err := g.requireRoot(ctx); err != nil {
		return GitHubRepoInfo{}, err
	}
	args := []string{"repo", "edit"}
	changed := false

	if o.Description != nil {
		desc := strings.TrimSpace(*o.Description)
		if len(desc) > 350 || strings.ContainsAny(desc, "\r\n\x00") {
			return GitHubRepoInfo{}, errors.New("description must be one line of at most 350 characters")
		}
		args = append(args, "--description", desc)
		changed = true
	}
	if o.Homepage != nil {
		hp := strings.TrimSpace(*o.Homepage)
		if hp != "" {
			if len(hp) > 500 || strings.ContainsAny(hp, "\r\n\x00") {
				return GitHubRepoInfo{}, errors.New("homepage must be a valid http or https URL")
			}
			u, err := url.Parse(hp)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return GitHubRepoInfo{}, fmt.Errorf("invalid homepage URL %q (must start with http:// or https://)", hp)
			}
		}
		args = append(args, "--homepage", hp)
		changed = true
	}
	for _, t := range o.AddTopics {
		topic := strings.ToLower(strings.TrimSpace(t))
		if !ghTopicName.MatchString(topic) {
			return GitHubRepoInfo{}, fmt.Errorf("invalid topic %q (use lowercase letters, digits, or '-', max 50 chars)", t)
		}
		args = append(args, "--add-topic", topic)
		changed = true
	}
	for _, t := range o.RemoveTopics {
		topic := strings.ToLower(strings.TrimSpace(t))
		if !ghTopicName.MatchString(topic) {
			return GitHubRepoInfo{}, fmt.Errorf("invalid topic %q (use lowercase letters, digits, or '-', max 50 chars)", t)
		}
		args = append(args, "--remove-topic", topic)
		changed = true
	}
	if !changed {
		return GitHubRepoInfo{}, errors.New("specify at least one of description, homepage, add_topics, or remove_topics")
	}

	if _, err := g.gh(ctx, args...); err != nil {
		return GitHubRepoInfo{}, err
	}
	return g.ViewGitHubRepo(ctx)
}
