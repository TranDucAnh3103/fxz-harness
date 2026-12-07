package gitsys

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runTestGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func TestLocalGitClient_ReadAndGuardrails(t *testing.T) {
	root := t.TempDir()
	repoDir := filepath.Join(root, "demo-app")
	outsideDir := filepath.Join(root, "outside-secret")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}

	runTestGit(t, repoDir, "init")
	runTestGit(t, repoDir, "config", "user.email", "test@example.com")
	runTestGit(t, repoDir, "config", "user.name", "Tester")
	runTestGit(t, outsideDir, "init")

	mainFile := filepath.Join(repoDir, "main.go")
	if err := os.WriteFile(mainFile, []byte("package main\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, repoDir, "add", "main.go")
	runTestGit(t, repoDir, "commit", "-m", "initial commit")

	// Modify unstaged and stage another change to test status + diff.
	if err := os.WriteFile(mainFile, []byte("package main\nfunc main() { println(\"v2\") }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stagedFile := filepath.Join(repoDir, "notes.txt")
	if err := os.WriteFile(stagedFile, []byte("hello staged\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, repoDir, "add", "notes.txt")

	ctx := context.Background()
	client := NewLocalGitClient([]string{repoDir})

	// 1. Status by alias
	st, err := client.LocalGitStatus(ctx, "demo-app")
	if err != nil {
		t.Fatalf("LocalGitStatus failed: %v", err)
	}
	if st["clean"] != false || st["count"] != 2 {
		t.Fatalf("unexpected status: %+v", st)
	}

	// 2. Log by alias
	lg, err := client.LocalGitLog(ctx, "demo-app", 5, "", "")
	if err != nil {
		t.Fatalf("LocalGitLog failed: %v", err)
	}
	if lg["count"] != 1 {
		t.Fatalf("expected 1 commit, got %+v", lg)
	}

	// 3. Unstaged diff & cached diff
	diffUnstaged, err := client.LocalGitDiff(ctx, "demo-app", false, "", "", false, 4000)
	if err != nil {
		t.Fatalf("LocalGitDiff unstaged failed: %v", err)
	}
	if !strings.Contains(diffUnstaged["diff"].(string), "println") {
		t.Fatalf("expected unstaged diff content, got %+v", diffUnstaged)
	}
	diffCached, err := client.LocalGitDiff(ctx, "demo-app", true, "", "", false, 4000)
	if err != nil {
		t.Fatalf("LocalGitDiff cached failed: %v", err)
	}
	if !strings.Contains(diffCached["diff"].(string), "hello staged") {
		t.Fatalf("expected cached diff content, got %+v", diffCached)
	}
	diffStat, err := client.LocalGitDiff(ctx, "demo-app", false, "", "", true, 4000)
	if err != nil {
		t.Fatalf("LocalGitDiff stat failed: %v", err)
	}
	if !strings.Contains(diffStat["diff"].(string), "main.go") {
		t.Fatalf("expected stat summary mentioning main.go, got %+v", diffStat)
	}

	// 4. Security: outside allowlist and path traversal must be blocked
	if _, err := client.LocalGitStatus(ctx, outsideDir); err == nil {
		t.Fatalf("expected outside-allowlist repo to be blocked")
	}
	if _, err := client.LocalGitStatus(ctx, filepath.Join(repoDir, "..", "outside-secret")); err == nil {
		t.Fatalf("expected traversal repo path to be blocked")
	}

	// 5. Security: flag injection via leading '-' must be blocked
	if _, err := client.LocalGitLog(ctx, "demo-app", 5, "--exec=id", ""); err == nil {
		t.Fatalf("expected flag injection in ref to be blocked")
	}
	if _, err := client.LocalGitDiff(ctx, "demo-app", false, "", "--ext-diff", false, 4000); err == nil {
		t.Fatalf("expected flag injection in path to be blocked")
	}
}
