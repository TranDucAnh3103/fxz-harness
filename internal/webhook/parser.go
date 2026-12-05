package webhook

import (
	"encoding/json"
	"fmt"
)

// PREvent represents a normalized GitHub PR or GitLab MR webhook event.
type PREvent struct {
	Provider   string
	DeliveryID string
	Action     string
	Repo       string
	PRNumber   int
	HeadSHA    string
	BaseBranch string
	HeadBranch string
	Title      string
	Author     string
	URL        string
}

func (e PREvent) DedupKey() string {
	return fmt.Sprintf("%s:%s:pr:%d:sha:%s", e.Provider, e.Repo, e.PRNumber, e.HeadSHA)
}

func isActionInteresting(action string) bool {
	switch action {
	case "opened", "open", "synchronize", "update", "reopened", "reopen", "ready_for_review", "review_requested":
		return true
	default:
		return false
	}
}

// ParseGitHubPR extracts relevant pull_request webhook events; returns (event, false, nil) if ignored.
func ParseGitHubPR(body []byte, eventName, deliveryID string) (PREvent, bool, error) {
	if eventName != "pull_request" {
		return PREvent{}, false, nil
	}
	var raw struct {
		Action      string `json:"action"`
		Number      int    `json:"number"`
		PullRequest struct {
			Title string `json:"title"`
			HTML  string `json:"html_url"`
			Draft bool   `json:"draft"`
			User  struct {
				Login string `json:"login"`
			} `json:"user"`
			Base struct {
				Ref string `json:"ref"`
			} `json:"base"`
			Head struct {
				SHA string `json:"sha"`
				Ref string `json:"ref"`
			} `json:"head"`
		} `json:"pull_request"`
		Repository struct {
			FullName string `json:"full_name"`
		} `json:"repository"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return PREvent{}, false, fmt.Errorf("decode github pr payload: %w", err)
	}
	if !isActionInteresting(raw.Action) || (raw.PullRequest.Draft && raw.Action != "ready_for_review") {
		return PREvent{}, false, nil
	}
	if raw.Repository.FullName == "" || raw.Number <= 0 {
		return PREvent{}, false, fmt.Errorf("missing repository or pr number in github payload")
	}
	return PREvent{
		Provider:   "github",
		DeliveryID: deliveryID,
		Action:     "pull_request." + raw.Action,
		Repo:       raw.Repository.FullName,
		PRNumber:   raw.Number,
		HeadSHA:    raw.PullRequest.Head.SHA,
		BaseBranch: raw.PullRequest.Base.Ref,
		HeadBranch: raw.PullRequest.Head.Ref,
		Title:      raw.PullRequest.Title,
		Author:     raw.PullRequest.User.Login,
		URL:        raw.PullRequest.HTML,
	}, true, nil
}

// ParseGitLabMR extracts relevant Merge Request Hook webhook events.
func ParseGitLabMR(body []byte, eventName, deliveryID string) (PREvent, bool, error) {
	if eventName != "Merge Request Hook" {
		return PREvent{}, false, nil
	}
	var raw struct {
		User struct {
			Username string `json:"username"`
		} `json:"user"`
		Project struct {
			PathWithNamespace string `json:"path_with_namespace"`
		} `json:"project"`
		ObjectAttributes struct {
			IID          int    `json:"iid"`
			Title        string `json:"title"`
			URL          string `json:"url"`
			Action       string `json:"action"`
			SourceBranch string `json:"source_branch"`
			TargetBranch string `json:"target_branch"`
			WorkInProg   bool   `json:"work_in_progress"`
			LastCommit   struct {
				ID string `json:"id"`
			} `json:"last_commit"`
		} `json:"object_attributes"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return PREvent{}, false, fmt.Errorf("decode gitlab mr payload: %w", err)
	}
	if !isActionInteresting(raw.ObjectAttributes.Action) || raw.ObjectAttributes.WorkInProg {
		return PREvent{}, false, nil
	}
	if raw.Project.PathWithNamespace == "" || raw.ObjectAttributes.IID <= 0 {
		return PREvent{}, false, fmt.Errorf("missing project or mr iid in gitlab payload")
	}
	return PREvent{
		Provider:   "gitlab",
		DeliveryID: deliveryID,
		Action:     "merge_request." + raw.ObjectAttributes.Action,
		Repo:       raw.Project.PathWithNamespace,
		PRNumber:   raw.ObjectAttributes.IID,
		HeadSHA:    raw.ObjectAttributes.LastCommit.ID,
		BaseBranch: raw.ObjectAttributes.TargetBranch,
		HeadBranch: raw.ObjectAttributes.SourceBranch,
		Title:      raw.ObjectAttributes.Title,
		Author:     raw.User.Username,
		URL:        raw.ObjectAttributes.URL,
	}, true, nil
}
