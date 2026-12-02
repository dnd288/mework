package pipelines

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mework/internal/config"
	"mework/internal/engine"
	"mework/internal/githubpr"
)

func TestPRReviewPipelineStateGuards(t *testing.T) {
	t.Run("pre-flight skips merged PR without spawning agent", func(t *testing.T) {
		tmpDir := t.TempDir()
		marker := filepath.Join(tmpDir, "spawned.txt")
		fakeAgent := filepath.Join(tmpDir, "fake_agent.sh")
		if err := os.WriteFile(fakeAgent, []byte("#!/usr/bin/env bash\ntouch "+marker+"\n"), 0755); err != nil {
			t.Fatal(err)
		}

		cfg := &config.Config{
			AgentBinary:  fakeAgent,
			BlazoEnabled: false,
		}
		pipe := NewPRReviewPipeline(cfg, engine.NewWorktreeManager(filepath.Join(tmpDir, "wt"))).
			WithPRFetcher(func(context.Context, string) (*githubpr.PRMetadata, error) {
				return &githubpr.PRMetadata{Number: 101, State: "MERGED"}, nil
			})

		_, err := pipe.Execute(context.Background(), map[string]any{
			"job_id":    "job-preflight-merged",
			"project":   "demo-app",
			"repo_path": tmpDir,
			"pr_number": 101,
			"pr_url":    "https://github.com/acme/demo-app/pull/101",
		})
		if !errors.Is(err, githubpr.ErrPRNotOpen) {
			t.Fatalf("expected ErrPRNotOpen, got %v", err)
		}
		if _, statErr := os.Stat(marker); statErr == nil {
			t.Fatalf("agent must not be spawned for non-OPEN PR")
		}
	})

	t.Run("mid-run check aborts when PR is merged while agent is running", func(t *testing.T) {
		tmpDir := t.TempDir()
		fakeAgent := filepath.Join(tmpDir, "slow_agent.sh")
		if err := os.WriteFile(fakeAgent, []byte("#!/usr/bin/env bash\nexec sleep 5\n"), 0755); err != nil {
			t.Fatal(err)
		}

		cfg := &config.Config{
			AgentBinary:     fakeAgent,
			AgentStreamJSON: false,
			AgentTimeout:    10 * time.Second,
			PRCheckInterval: 50 * time.Millisecond,
			BlazoEnabled:    false,
		}
		var calls atomic.Int32
		pipe := NewPRReviewPipeline(cfg, engine.NewWorktreeManager(filepath.Join(tmpDir, "wt"))).
			WithPRFetcher(func(context.Context, string) (*githubpr.PRMetadata, error) {
				if calls.Add(1) == 1 {
					return &githubpr.PRMetadata{Number: 102, State: "OPEN"}, nil
				}
				return &githubpr.PRMetadata{Number: 102, State: "MERGED"}, nil
			})

		start := time.Now()
		_, err := pipe.Execute(context.Background(), map[string]any{
			"job_id":    "job-midrun-merged",
			"project":   "demo-app",
			"repo_path": tmpDir,
			"pr_number": 102,
			"pr_url":    "https://github.com/acme/demo-app/pull/102",
		})
		elapsed := time.Since(start)
		if !errors.Is(err, githubpr.ErrPRNotOpen) {
			t.Fatalf("expected ErrPRNotOpen on mid-run merge, got %v", err)
		}
		if elapsed >= 3*time.Second {
			t.Fatalf("expected fast abort (<3s), took %v", elapsed)
		}
	})

	t.Run("open PR spawns agent with pre-submit state check prompt", func(t *testing.T) {
		tmpDir := t.TempDir()
		promptCapture := filepath.Join(tmpDir, "prompt.txt")
		fakeAgent := filepath.Join(tmpDir, "ok_agent.sh")
		script := "#!/usr/bin/env bash\nprintf '%s\\n' \"$@\" > " + promptCapture + "\necho '===VERDICT==='\necho 'APPROVED'\n"
		if err := os.WriteFile(fakeAgent, []byte(script), 0755); err != nil {
			t.Fatal(err)
		}

		cfg := &config.Config{
			AgentBinary:     fakeAgent,
			AgentStreamJSON: false,
			AgentTimeout:    10 * time.Second,
			PRCheckInterval: 200 * time.Millisecond,
			BlazoEnabled:    false,
		}
		pipe := NewPRReviewPipeline(cfg, engine.NewWorktreeManager(filepath.Join(tmpDir, "wt"))).
			WithPRFetcher(func(context.Context, string) (*githubpr.PRMetadata, error) {
				return &githubpr.PRMetadata{Number: 103, State: "OPEN"}, nil
			})

		out, err := pipe.Execute(context.Background(), map[string]any{
			"job_id":    "job-open-ok",
			"project":   "demo-app",
			"repo_path": tmpDir,
			"pr_number": 103,
			"pr_url":    "https://github.com/acme/demo-app/pull/103",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !strings.Contains(out, "APPROVED") {
			t.Fatalf("unexpected agent output: %q", out)
		}
		promptBytes, err := os.ReadFile(promptCapture)
		if err != nil {
			t.Fatalf("read captured prompt failed: %v", err)
		}
		if !strings.Contains(string(promptBytes), "MERGED hoặc CLOSED") {
			t.Fatalf("expected prompt to include pre-submit PR state guard, got:\n%s", string(promptBytes))
		}
	})
}
