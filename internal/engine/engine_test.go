package engine_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"mework/internal/engine"
)

func TestIdempotency(t *testing.T) {
	store := engine.NewStore(500 * time.Millisecond)
	key := "pr_review:test:1"

	res, _ := store.TryAcquire(key)
	if res != engine.Acquired {
		t.Fatalf("expected Acquired, got %v", res)
	}

	res, _ = store.TryAcquire(key)
	if res != engine.AlreadyRunning {
		t.Fatalf("expected AlreadyRunning, got %v", res)
	}

	store.MarkSuccess(key, "ok result")
	res, cached := store.TryAcquire(key)
	if res != engine.CachedSuccess || cached != "ok result" {
		t.Fatalf("expected CachedSuccess with 'ok result', got %v, %s", res, cached)
	}

	time.Sleep(600 * time.Millisecond)
	res, _ = store.TryAcquire(key)
	if res != engine.Acquired {
		t.Fatalf("expected Acquired after TTL expiration, got %v", res)
	}
}

func TestWorktreeManager(t *testing.T) {
	tmpDir := t.TempDir()
	repoDir := filepath.Join(tmpDir, "repo")
	worktreeBase := filepath.Join(tmpDir, "worktrees")

	if err := os.MkdirAll(repoDir, 0755); err != nil {
		t.Fatal(err)
	}

	runGit := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", repoDir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %s (%v)", args, string(out), err)
		}
	}

	runGit("init")
	runGit("config", "user.email", "test@test.com")
	runGit("config", "user.name", "Test")
	testFile := filepath.Join(repoDir, "hello.txt")
	if err := os.WriteFile(testFile, []byte("hello"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "init")

	wm := engine.NewWorktreeManager(worktreeBase)
	target, err := wm.Create(context.Background(), "job-1", repoDir, "HEAD")
	if err != nil {
		t.Fatalf("create worktree failed: %v", err)
	}

	if _, err := os.Stat(filepath.Join(target, "hello.txt")); err != nil {
		t.Fatalf("expected file in worktree: %v", err)
	}

	if err := wm.Remove("job-1"); err != nil {
		t.Fatalf("remove worktree failed: %v", err)
	}

	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("expected worktree to be deleted")
	}
}
