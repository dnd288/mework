package githubpr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ErrPRNotOpen indicates a GitHub pull request is merged or closed and should not be reviewed.
var ErrPRNotOpen = errors.New("github PR is not open")

// PRMetadata holds minimal GitHub pull request state and reviewer metadata from `gh pr view`.
type PRMetadata struct {
	Owner              string
	Repo               string
	Number             int
	State              string
	IsDraft            bool
	AuthorLogin        string
	RequestedReviewers []string
	RequestedTeams     []string
	URL                string
}

// Fetcher retrieves GitHub PR metadata for a PR URL.
type Fetcher func(ctx context.Context, prURL string) (*PRMetadata, error)

// LoginResolver resolves the currently authenticated GitHub username.
type LoginResolver func(ctx context.Context) (string, error)

var reGitHubPRURL = regexp.MustCompile(`https?://github\.com/([^/\s]+)/([^/\s#?]+)/pull/(\d+)`)

// IsOpen reports whether the PR is currently in OPEN state.
func (m *PRMetadata) IsOpen() bool {
	return m != nil && strings.EqualFold(strings.TrimSpace(m.State), "OPEN")
}

// HasRequestedReviewer reports whether login is in RequestedReviewers (case-insensitive).
func (m *PRMetadata) HasRequestedReviewer(login string) bool {
	if m == nil {
		return false
	}
	clean := strings.TrimPrefix(strings.TrimSpace(login), "@")
	if clean == "" {
		return false
	}
	for _, r := range m.RequestedReviewers {
		if strings.EqualFold(strings.TrimSpace(r), clean) {
			return true
		}
	}
	return false
}

// IsAuthoredBy reports whether login matches the PR author (case-insensitive).
func (m *PRMetadata) IsAuthoredBy(login string) bool {
	if m == nil {
		return false
	}
	clean := strings.TrimPrefix(strings.TrimSpace(login), "@")
	if clean == "" {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(m.AuthorLogin), clean)
}

// ParseGitHubPRURL extracts owner, repo, and PR number from a GitHub pull request URL.
func ParseGitHubPRURL(raw string) (owner, repo string, number int, ok bool) {
	m := reGitHubPRURL.FindStringSubmatch(strings.TrimSpace(raw))
	if len(m) != 4 {
		return "", "", 0, false
	}
	num, err := strconv.Atoi(m[3])
	if err != nil || num <= 0 {
		return "", "", 0, false
	}
	return m[1], strings.TrimSuffix(m[2], ".git"), num, true
}

// ParsePRMetadataJSON parses the stdout JSON emitted by `gh pr view --json state,isDraft,author,reviewRequests,url`.
func ParsePRMetadataJSON(owner, repo string, number int, data []byte) (*PRMetadata, error) {
	var raw struct {
		State   string `json:"state"`
		IsDraft bool   `json:"isDraft"`
		URL     string `json:"url"`
		Author  struct {
			Login string `json:"login"`
		} `json:"author"`
		ReviewRequests []struct {
			Login string `json:"login"`
			Slug  string `json:"slug"`
			Name  string `json:"name"`
		} `json:"reviewRequests"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse gh pr view json: %w", err)
	}
	meta := &PRMetadata{
		Owner:       owner,
		Repo:        repo,
		Number:      number,
		State:       strings.TrimSpace(raw.State),
		IsDraft:     raw.IsDraft,
		AuthorLogin: strings.TrimSpace(raw.Author.Login),
		URL:         strings.TrimSpace(raw.URL),
	}
	for _, rr := range raw.ReviewRequests {
		if login := strings.TrimSpace(rr.Login); login != "" {
			meta.RequestedReviewers = append(meta.RequestedReviewers, login)
		}
		if team := strings.TrimSpace(rr.Slug); team != "" {
			meta.RequestedTeams = append(meta.RequestedTeams, team)
		} else if team := strings.TrimSpace(rr.Name); team != "" {
			meta.RequestedTeams = append(meta.RequestedTeams, team)
		}
	}
	return meta, nil
}

// FetchPRMetadata queries GitHub via `gh pr view` for a GitHub PR URL.
// Non-GitHub URLs (e.g. Azure DevOps, GitLab) return (nil, nil).
func FetchPRMetadata(ctx context.Context, prURL string) (*PRMetadata, error) {
	owner, repo, number, ok := ParseGitHubPRURL(prURL)
	if !ok {
		return nil, nil
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
	}

	repoSlug := fmt.Sprintf("%s/%s", owner, repo)
	cmd := exec.CommandContext(ctx, "gh", "pr", "view", strconv.Itoa(number),
		"--repo", repoSlug,
		"--json", "state,isDraft,author,reviewRequests,url",
	)
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("gh pr view %s#%d: %w", repoSlug, number, err)
	}
	return ParsePRMetadataJSON(owner, repo, number, out)
}

// ResolveAuthenticatedLogin returns the currently authenticated GitHub login via `gh api user --jq .login`.
func ResolveAuthenticatedLogin(ctx context.Context) (string, error) {
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, "gh", "api", "user", "--jq", ".login")
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1")
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("gh api user: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}
