package gitsys

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/pkg/httputil"
	"github.com/tranducanh3103/harness-agent/internal/pkg/textutil"
)

// OpenPR represents a lightweight open GitHub Pull Request summary for polling & listing.
type OpenPR struct {
	Number     int    `json:"number"`
	Title      string `json:"title"`
	Author     string `json:"author"`
	BaseBranch string `json:"base_branch,omitempty"`
	HeadBranch string `json:"head_branch,omitempty"`
	HeadSHA    string `json:"head_sha"`
	Draft      bool   `json:"draft"`
	URL        string `json:"url"`
	UpdatedAt  string `json:"updated_at"`
}

var githubRepoPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`)

func validateRepo(provider, repo string) error {
	trimmed := strings.TrimSpace(repo)
	if trimmed == "" || strings.Contains(trimmed, "..") || strings.ContainsAny(trimmed, "?# \t\r\n") {
		return fmt.Errorf("invalid repo path: %q", repo)
	}
	switch strings.ToLower(provider) {
	case "github":
		if !githubRepoPattern.MatchString(trimmed) {
			return fmt.Errorf("invalid github repo (expected owner/repo): %q", repo)
		}
	case "gitlab":
		if strings.HasPrefix(trimmed, "/") || strings.HasSuffix(trimmed, "/") || !strings.Contains(trimmed, "/") {
			return fmt.Errorf("invalid gitlab project path: %q", repo)
		}
	}
	return nil
}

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

	ghMu          sync.Mutex
	cachedGHTok   string
	cachedGHUntil time.Time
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
	if err := validateRepo(provider, repo); err != nil {
		return PRMetadata{}, err
	}
	switch strings.ToLower(provider) {
	case "github":
		endpoint := fmt.Sprintf("%s/repos/%s/pulls/%d", g.githubBaseURL, repo, number)
		body, err := g.doRequest(ctx, endpoint, "application/vnd.github+json", g.resolveGitHubToken(ctx), "")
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
	if err := validateRepo(provider, repo); err != nil {
		return FilteredDiff{}, err
	}
	switch strings.ToLower(provider) {
	case "github":
		endpoint := fmt.Sprintf("%s/repos/%s/pulls/%d", g.githubBaseURL, repo, number)
		body, err := g.doRequest(ctx, endpoint, "application/vnd.github.diff", g.resolveGitHubToken(ctx), "")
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

// ListOpenPRs lists up to 10 most recently updated open Pull Requests for a GitHub repository.
func (g *GitClient) ListOpenPRs(ctx context.Context, repo string) ([]OpenPR, error) {
	if err := validateRepo("github", repo); err != nil {
		return nil, err
	}
	endpoint := fmt.Sprintf("%s/repos/%s/pulls?state=open&sort=updated&direction=desc&per_page=10", g.githubBaseURL, repo)
	body, err := g.doRequest(ctx, endpoint, "application/vnd.github+json", g.resolveGitHubToken(ctx), "")
	if err != nil {
		return nil, err
	}
	var raw []struct {
		Number    int    `json:"number"`
		Title     string `json:"title"`
		Draft     bool   `json:"draft"`
		HTMLURL   string `json:"html_url"`
		UpdatedAt string `json:"updated_at"`
		User      struct {
			Login string `json:"login"`
		} `json:"user"`
		Base struct {
			Ref string `json:"ref"`
		} `json:"base"`
		Head struct {
			SHA string `json:"sha"`
			Ref string `json:"ref"`
		} `json:"head"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("decode github open prs: %w", err)
	}
	out := make([]OpenPR, 0, len(raw))
	for _, it := range raw {
		out = append(out, OpenPR{
			Number:     it.Number,
			Title:      it.Title,
			Author:     it.User.Login,
			BaseBranch: it.Base.Ref,
			HeadBranch: it.Head.Ref,
			HeadSHA:    it.Head.SHA,
			Draft:      it.Draft,
			URL:        it.HTMLURL,
			UpdatedAt:  it.UpdatedAt,
		})
	}
	return out, nil
}

// GetGitHubPRHead fetches the current state and head SHA of a specific GitHub PR.
func (g *GitClient) GetGitHubPRHead(ctx context.Context, repo string, number int) (OpenPR, string, error) {
	if err := validateRepo("github", repo); err != nil {
		return OpenPR{}, "", err
	}
	endpoint := fmt.Sprintf("%s/repos/%s/pulls/%d", g.githubBaseURL, repo, number)
	body, err := g.doRequest(ctx, endpoint, "application/vnd.github+json", g.resolveGitHubToken(ctx), "")
	if err != nil {
		return OpenPR{}, "", err
	}
	var raw struct {
		Number    int    `json:"number"`
		State     string `json:"state"`
		Title     string `json:"title"`
		Draft     bool   `json:"draft"`
		HTMLURL   string `json:"html_url"`
		UpdatedAt string `json:"updated_at"`
		User      struct {
			Login string `json:"login"`
		} `json:"user"`
		Base struct {
			Ref string `json:"ref"`
		} `json:"base"`
		Head struct {
			SHA string `json:"sha"`
			Ref string `json:"ref"`
		} `json:"head"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return OpenPR{}, "", fmt.Errorf("decode github pr head: %w", err)
	}
	return OpenPR{
		Number:     raw.Number,
		Title:      raw.Title,
		Author:     raw.User.Login,
		BaseBranch: raw.Base.Ref,
		HeadBranch: raw.Head.Ref,
		HeadSHA:    raw.Head.SHA,
		Draft:      raw.Draft,
		URL:        raw.HTMLURL,
		UpdatedAt:  raw.UpdatedAt,
	}, raw.State, nil
}

func (g *GitClient) resolveGitHubToken(ctx context.Context) string {
	if g.githubToken != "" {
		return g.githubToken
	}
	g.ghMu.Lock()
	defer g.ghMu.Unlock()
	if g.cachedGHTok != "" && time.Now().Before(g.cachedGHUntil) {
		return g.cachedGHTok
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, "gh", "auth", "token").Output()
	if err != nil {
		return ""
	}
	tok := strings.TrimSpace(string(out))
	if tok != "" {
		g.cachedGHTok = tok
		g.cachedGHUntil = time.Now().Add(5 * time.Minute)
	}
	return tok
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
