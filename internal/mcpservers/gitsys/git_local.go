package gitsys

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/mcpproto"
	"github.com/tranducanh3103/harness-agent/internal/pkg/textutil"
)

// DefaultGitLocalDirs lists the allowlisted local repository roots on homeserver310306.
var DefaultGitLocalDirs = []string{
	"/home/stephen/wavelink-audio-app",
	"/home/stephen/memostack",
	"/home/stephen/nodepilot",
	"/opt/harness-agent",
}

// ParseGitLocalDirs parses comma-separated allowlisted local Git directories, falling back to DefaultGitLocalDirs.
func ParseGitLocalDirs(envVal string) []string {
	trimmed := strings.TrimSpace(envVal)
	if trimmed == "" {
		out := make([]string, len(DefaultGitLocalDirs))
		copy(out, DefaultGitLocalDirs)
		return out
	}
	parts := strings.Split(trimmed, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if clean := strings.TrimSpace(p); clean != "" {
			out = append(out, clean)
		}
	}
	if len(out) == 0 {
		out = append(out, DefaultGitLocalDirs...)
	}
	return out
}

// LocalGitClient executes strict read-only git inspection commands inside allowlisted repositories.
type LocalGitClient struct {
	allowDirs []string
	aliases   map[string]string
}

// NewLocalGitClient constructs a LocalGitClient resolving and normalizing allowDirs.
func NewLocalGitClient(allowDirs []string) *LocalGitClient {
	if len(allowDirs) == 0 {
		allowDirs = DefaultGitLocalDirs
	}
	cleaned := make([]string, 0, len(allowDirs))
	aliases := make(map[string]string, len(allowDirs))
	seen := make(map[string]struct{}, len(allowDirs))
	for _, dir := range allowDirs {
		abs, err := filepath.Abs(strings.TrimSpace(dir))
		if err != nil {
			continue
		}
		if resolved, err := filepath.EvalSymlinks(abs); err == nil {
			abs = resolved
		}
		abs = filepath.Clean(abs)
		if _, dup := seen[abs]; dup {
			continue
		}
		seen[abs] = struct{}{}
		cleaned = append(cleaned, abs)
		base := strings.ToLower(filepath.Base(abs))
		if _, exists := aliases[base]; !exists {
			aliases[base] = abs
		}
	}
	return &LocalGitClient{
		allowDirs: cleaned,
		aliases:   aliases,
	}
}

func (c *LocalGitClient) allowedAliasHint() string {
	if len(c.allowDirs) == 0 {
		return "(none)"
	}
	names := make([]string, 0, len(c.allowDirs))
	for _, d := range c.allowDirs {
		names = append(names, filepath.Base(d))
	}
	return strings.Join(names, ", ")
}

// resolveRepo validates that repo matches an allowlisted alias or path within an allowlisted root and contains .git.
func (c *LocalGitClient) resolveRepo(repo string) (string, error) {
	req := strings.TrimSpace(repo)
	if req == "" {
		return "", fmt.Errorf("repo is required (allowed: %s)", c.allowedAliasHint())
	}
	if strings.ContainsRune(req, '\x00') || strings.ContainsAny(req, "\r\n") {
		return "", errors.New("invalid characters in repo")
	}

	var candidate string
	if !strings.ContainsAny(req, `/\`) {
		if mapped, ok := c.aliases[strings.ToLower(req)]; ok {
			candidate = mapped
		} else {
			return "", fmt.Errorf("repo %q is outside allowlist (allowed: %s)", req, c.allowedAliasHint())
		}
	} else {
		for _, seg := range strings.Split(filepath.ToSlash(req), "/") {
			if seg == ".." {
				return "", errors.New("path traversal ('..') is not allowed")
			}
		}
		abs, err := filepath.Abs(req)
		if err != nil {
			return "", fmt.Errorf("resolve repo path: %w", err)
		}
		resolved, err := filepath.EvalSymlinks(abs)
		if err != nil {
			return "", fmt.Errorf("repo path not accessible: %w", err)
		}
		candidate = filepath.Clean(resolved)
		if !c.isWithinAllowlist(candidate) {
			return "", fmt.Errorf("repo %q is outside allowlist (allowed: %s)", candidate, c.allowedAliasHint())
		}
	}

	if _, err := os.Stat(filepath.Join(candidate, ".git")); err != nil {
		return "", fmt.Errorf("not a git repository (%s): %w", candidate, err)
	}
	return candidate, nil
}

func (c *LocalGitClient) isWithinAllowlist(candidate string) bool {
	for _, root := range c.allowDirs {
		if candidate == root {
			return true
		}
		rel, err := filepath.Rel(root, candidate)
		if err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// validateGitArg prevents option/flag injection and path traversal in ref/path arguments.
func validateGitArg(arg string, allowEmpty, allowPathSep bool) (string, error) {
	s := strings.TrimSpace(arg)
	if s == "" {
		if allowEmpty {
			return "", nil
		}
		return "", errors.New("argument cannot be empty")
	}
	if strings.HasPrefix(s, "-") {
		return "", fmt.Errorf("argument %q cannot start with '-' (flag injection blocked)", s)
	}
	if strings.ContainsRune(s, '\x00') || strings.ContainsAny(s, "\r\n") {
		return "", errors.New("invalid control characters in git argument")
	}
	for _, seg := range strings.Split(filepath.ToSlash(s), "/") {
		if seg == ".." {
			return "", fmt.Errorf("path traversal ('..') not allowed in %q", s)
		}
	}
	if !allowPathSep && strings.ContainsAny(s, `\:`) && strings.Contains(s, " ") {
		return "", fmt.Errorf("invalid ref %q", s)
	}
	return s, nil
}

func runGitCommand(ctx context.Context, dir string, args ...string) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	// Scoped safe.directory lets the unprivileged harness service user read
	// allowlisted repos owned by stephen without modifying global gitconfig.
	fullArgs := append([]string{"-c", "safe.directory=" + dir}, args...)
	cmd := exec.CommandContext(runCtx, "git", fullArgs...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", args[0], msg)
	}
	return stdout.String(), nil
}

// LocalGitStatus reads the repository branch and porcelain status entries.
func (c *LocalGitClient) LocalGitStatus(ctx context.Context, repo string) (map[string]any, error) {
	dir, err := c.resolveRepo(repo)
	if err != nil {
		return nil, err
	}
	out, err := runGitCommand(ctx, dir, "status", "--porcelain=v1", "-b")
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimRight(out, "\r\n"), "\n")
	branch := ""
	entries := make([]string, 0, len(lines))
	truncated := false
	for _, line := range lines {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "## ") && branch == "" {
			branch = strings.TrimPrefix(line, "## ")
			continue
		}
		if len(entries) >= 100 {
			truncated = true
			continue
		}
		entries = append(entries, line)
	}
	return map[string]any{
		"repo":      filepath.Base(dir),
		"path":      dir,
		"branch":    branch,
		"clean":     len(entries) == 0,
		"count":     len(entries),
		"entries":   entries,
		"truncated": truncated,
	}, nil
}

// LocalCommitSummary describes one commit from git log.
type LocalCommitSummary struct {
	Hash    string `json:"hash"`
	Author  string `json:"author"`
	Date    string `json:"date"`
	Subject string `json:"subject"`
}

// LocalGitLog returns compact recent commits for an allowlisted repository.
func (c *LocalGitClient) LocalGitLog(ctx context.Context, repo string, limit int, ref, pathFilter string) (map[string]any, error) {
	dir, err := c.resolveRepo(repo)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 10
	} else if limit > 30 {
		limit = 30
	}
	cleanRef, err := validateGitArg(ref, true, false)
	if err != nil {
		return nil, err
	}
	cleanPath, err := validateGitArg(pathFilter, true, true)
	if err != nil {
		return nil, err
	}

	args := []string{"log", "-n", strconv.Itoa(limit), "--pretty=format:%h\x1f%an\x1f%ad\x1f%s", "--date=short"}
	if cleanRef != "" {
		args = append(args, cleanRef)
	}
	if cleanPath != "" {
		args = append(args, "--", cleanPath)
	}

	out, err := runGitCommand(ctx, dir, args...)
	if err != nil {
		return nil, err
	}
	commits := make([]LocalCommitSummary, 0, limit)
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\x1f", 4)
		if len(parts) < 4 {
			continue
		}
		commits = append(commits, LocalCommitSummary{
			Hash:    parts[0],
			Author:  parts[1],
			Date:    parts[2],
			Subject: parts[3],
		})
	}
	return map[string]any{
		"repo":    filepath.Base(dir),
		"count":   len(commits),
		"commits": commits,
	}, nil
}

// LocalGitDiff inspects unstaged/staged changes or --stat output, capped cleanly to avoid context bloat.
func (c *LocalGitClient) LocalGitDiff(ctx context.Context, repo string, cached bool, ref, pathFilter string, statOnly bool, maxBytes int) (map[string]any, error) {
	dir, err := c.resolveRepo(repo)
	if err != nil {
		return nil, err
	}
	if maxBytes <= 0 {
		maxBytes = 8000
	} else if maxBytes < 1000 {
		maxBytes = 1000
	} else if maxBytes > 16000 {
		maxBytes = 16000
	}
	cleanRef, err := validateGitArg(ref, true, false)
	if err != nil {
		return nil, err
	}
	cleanPath, err := validateGitArg(pathFilter, true, true)
	if err != nil {
		return nil, err
	}

	args := []string{"diff", "--no-ext-diff"}
	if cached {
		args = append(args, "--cached")
	}
	if statOnly {
		args = append(args, "--stat")
	}
	if cleanRef != "" {
		args = append(args, cleanRef)
	}
	if cleanPath != "" {
		args = append(args, "--", cleanPath)
	} else {
		// Exclude noisy lockfiles by default when inspecting full diff.
		args = append(args, "--", ".", ":(exclude)package-lock.json", ":(exclude)pnpm-lock.yaml", ":(exclude)yarn.lock", ":(exclude)go.sum")
	}

	out, err := runGitCommand(ctx, dir, args...)
	if err != nil {
		return nil, err
	}
	truncated := false
	if len(out) > maxBytes {
		out = textutil.TruncateUTF8(out, maxBytes)
		truncated = true
	}
	return map[string]any{
		"repo":      filepath.Base(dir),
		"cached":    cached,
		"stat_only": statOnly,
		"truncated": truncated,
		"diff":      out,
	}, nil
}

// RegisterLocalGitTools registers read-only local repository inspection tools onto srv.
func RegisterLocalGitTools(srv *mcpproto.Server, allowDirs []string) {
	client := NewLocalGitClient(allowDirs)

	srv.Register(mcpproto.Tool{
		Name:        "git_local_status",
		Description: "Read branch and git status for an allowlisted local repo on homeserver.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"repo"},
			"properties": map[string]any{
				"repo": map[string]any{"type": "string", "description": "Repo alias (e.g. wavelink-audio-app, memostack, nodepilot) or allowlisted path"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Repo string `json:"repo"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			res, err := client.LocalGitStatus(ctx, in.Repo)
			if err != nil {
				return "", err
			}
			return marshalJSON(res)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "git_local_log",
		Description: "Read recent commit history (1-30) of an allowlisted local repo.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"repo"},
			"properties": map[string]any{
				"repo":  map[string]any{"type": "string"},
				"limit": map[string]any{"type": "integer", "description": "Default 10, max 30"},
				"ref":   map[string]any{"type": "string", "description": "Optional branch, tag, or commit range"},
				"path":  map[string]any{"type": "string", "description": "Optional relative file/folder filter"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Repo  string `json:"repo"`
				Limit int    `json:"limit"`
				Ref   string `json:"ref"`
				Path  string `json:"path"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			res, err := client.LocalGitLog(ctx, in.Repo, in.Limit, in.Ref, in.Path)
			if err != nil {
				return "", err
			}
			return marshalJSON(res)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "git_local_diff",
		Description: "Read git diff (or --stat summary) of an allowlisted local repo (capped).",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"repo"},
			"properties": map[string]any{
				"repo":      map[string]any{"type": "string"},
				"cached":    map[string]any{"type": "boolean", "description": "Inspect staged changes"},
				"stat_only": map[string]any{"type": "boolean", "description": "Return compact --stat summary only"},
				"ref":       map[string]any{"type": "string", "description": "Optional commit or range"},
				"path":      map[string]any{"type": "string", "description": "Optional relative path filter"},
				"max_bytes": map[string]any{"type": "integer", "description": "Default 8000, max 16000"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Repo     string `json:"repo"`
				Cached   bool   `json:"cached"`
				StatOnly bool   `json:"stat_only"`
				Ref      string `json:"ref"`
				Path     string `json:"path"`
				MaxBytes int    `json:"max_bytes"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			res, err := client.LocalGitDiff(ctx, in.Repo, in.Cached, in.Ref, in.Path, in.StatOnly, in.MaxBytes)
			if err != nil {
				return "", err
			}
			return marshalJSON(res)
		},
	})
}
