package gitsys

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/pkg/httputil"
	"github.com/tranducanh3103/harness-agent/internal/pkg/textutil"
)

// PRMetadata summarizes a GitHub PR or GitLab MR concisely.
type PRMetadata struct {
	Provider     string `json:"provider"`
	Repo         string `json:"repo"`
	Number       int    `json:"number"`
	Title        string `json:"title"`
	Author       string `json:"author"`
	State        string `json:"state"`
	BaseBranch   string `json:"base_branch"`
	HeadBranch   string `json:"head_branch"`
	ChangedFiles int    `json:"changed_files,omitempty"`
	Additions    int    `json:"additions,omitempty"`
	Deletions    int    `json:"deletions,omitempty"`
	URL          string `json:"url"`
	Description  string `json:"description,omitempty"`
}

// GitClient fetches PR/MR metadata and unified diffs from GitHub or GitLab.
type GitClient struct {
	githubBaseURL string
	gitlabBaseURL string
	githubToken   string
	gitlabToken   string
	httpClient    *http.Client
}

// NewGitClient initializes a GitClient for GitHub and GitLab REST APIs.
func NewGitClient(githubToken, gitlabToken string, httpClient *http.Client) *GitClient {
	if httpClient == nil {
		httpClient = httputil.NewLowMemClient(20 * time.Second)
	}
	return &GitClient{
		githubBaseURL: "https://api.github.com",
		gitlabBaseURL: "https://gitlab.com/api/v4",
		githubToken:   githubToken,
		gitlabToken:   gitlabToken,
		httpClient:    httpClient,
	}
}

// GetPRMetadata fetches concise PR/MR metadata.
func (g *GitClient) GetPRMetadata(ctx context.Context, provider, repo string, number int) (PRMetadata, error) {
	switch strings.ToLower(provider) {
	case "github":
		endpoint := fmt.Sprintf("%s/repos/%s/pulls/%d", g.githubBaseURL, repo, number)
		body, err := g.doRequest(ctx, endpoint, "application/vnd.github+json", g.githubToken, "")
		if err != nil {
			return PRMetadata{}, err
		}
		var raw struct {
			Title        string `json:"title"`
			State        string `json:"state"`
			HTMLURL      string `json:"html_url"`
			Body         string `json:"body"`
			ChangedFiles int    `json:"changed_files"`
			Additions    int    `json:"additions"`
			Deletions    int    `json:"deletions"`
			User         struct {
				Login string `json:"login"`
			} `json:"user"`
			Base struct {
				Ref string `json:"ref"`
			} `json:"base"`
			Head struct {
				Ref string `json:"ref"`
			} `json:"head"`
		}
		if err := json.Unmarshal(body, &raw); err != nil {
			return PRMetadata{}, fmt.Errorf("decode github pr metadata: %w", err)
		}
		return PRMetadata{
			Provider:     "github",
			Repo:         repo,
			Number:       number,
			Title:        raw.Title,
			Author:       raw.User.Login,
			State:        raw.State,
			BaseBranch:   raw.Base.Ref,
			HeadBranch:   raw.Head.Ref,
			ChangedFiles: raw.ChangedFiles,
			Additions:    raw.Additions,
			Deletions:    raw.Deletions,
			URL:          raw.HTMLURL,
			Description:  textutil.TruncateUTF8(raw.Body, 800),
		}, nil

	case "gitlab":
		escaped := url.PathEscape(repo)
		endpoint := fmt.Sprintf("%s/projects/%s/merge_requests/%d", g.gitlabBaseURL, escaped, number)
		body, err := g.doRequest(ctx, endpoint, "application/json", "", g.gitlabToken)
		if err != nil {
			return PRMetadata{}, err
		}
		var raw struct {
			Title        string `json:"title"`
			State        string `json:"state"`
			WebURL       string `json:"web_url"`
			Description  string `json:"description"`
			SourceBranch string `json:"source_branch"`
			TargetBranch string `json:"target_branch"`
			Author       struct {
				Username string `json:"username"`
			} `json:"author"`
		}
		if err := json.Unmarshal(body, &raw); err != nil {
			return PRMetadata{}, fmt.Errorf("decode gitlab mr metadata: %w", err)
		}
		return PRMetadata{
			Provider:    "gitlab",
			Repo:        repo,
			Number:      number,
			Title:       raw.Title,
			Author:      raw.Author.Username,
			State:       raw.State,
			BaseBranch:  raw.TargetBranch,
			HeadBranch:  raw.SourceBranch,
			URL:         raw.WebURL,
			Description: textutil.TruncateUTF8(raw.Description, 800),
		}, nil

	default:
		return PRMetadata{}, fmt.Errorf("unsupported git provider: %s", provider)
	}
}

// GetPRDiff fetches and filters the unified diff for a PR/MR.
func (g *GitClient) GetPRDiff(ctx context.Context, provider, repo string, number, maxBytes int) (FilteredDiff, error) {
	switch strings.ToLower(provider) {
	case "github":
		endpoint := fmt.Sprintf("%s/repos/%s/pulls/%d", g.githubBaseURL, repo, number)
		body, err := g.doRequest(ctx, endpoint, "application/vnd.github.diff", g.githubToken, "")
		if err != nil {
			return FilteredDiff{}, err
		}
		return FilterUnifiedDiff(string(body), maxBytes), nil

	case "gitlab":
		escaped := url.PathEscape(repo)
		endpoint := fmt.Sprintf("%s/projects/%s/merge_requests/%d/changes", g.gitlabBaseURL, escaped, number)
		body, err := g.doRequest(ctx, endpoint, "application/json", "", g.gitlabToken)
		if err != nil {
			return FilteredDiff{}, err
		}
		var raw struct {
			Changes []struct {
				OldPath string `json:"old_path"`
				NewPath string `json:"new_path"`
				Diff    string `json:"diff"`
			} `json:"changes"`
		}
		if err := json.Unmarshal(body, &raw); err != nil {
			return FilteredDiff{}, fmt.Errorf("decode gitlab mr changes: %w", err)
		}
		var combined strings.Builder
		for _, ch := range raw.Changes {
			fmt.Fprintf(&combined, "diff --git a/%s b/%s\n%s\n", ch.OldPath, ch.NewPath, ch.Diff)
		}
		return FilterUnifiedDiff(combined.String(), maxBytes), nil

	default:
		return FilteredDiff{}, fmt.Errorf("unsupported git provider: %s", provider)
	}
}

func (g *GitClient) doRequest(ctx context.Context, endpoint, accept, bearer, gitlabToken string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("create git api request: %w", err)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "harness-agent-mcp-git-sys")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if gitlabToken != "" {
		req.Header.Set("PRIVATE-TOKEN", gitlabToken)
	}

	resp, err := g.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("execute git api request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := httputil.ReadBounded(resp.Body, httputil.DefaultMaxBodyBytes)
	if err != nil {
		return nil, fmt.Errorf("read git api response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("git api error (status %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return body, nil
}
