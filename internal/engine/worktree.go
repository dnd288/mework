package engine

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

type WorktreeManager struct {
	baseDir string
	mu      sync.Mutex
	active  map[string]worktreeEntry
}

type worktreeEntry struct {
	repoPath string
	path     string
}

func NewWorktreeManager(baseDir string) *WorktreeManager {
	return &WorktreeManager{
		baseDir: baseDir,
		active:  make(map[string]worktreeEntry),
	}
}

func (m *WorktreeManager) Create(ctx context.Context, jobID, repoPath, branchOrCommit string) (string, error) {
	if err := os.MkdirAll(m.baseDir, 0755); err != nil {
		return "", fmt.Errorf("create worktree base dir failed: %w", err)
	}

	targetDir := filepath.Join(m.baseDir, jobID)

	cmd := exec.CommandContext(ctx, "git", "-C", repoPath, "worktree", "add", "--detach", targetDir, branchOrCommit)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git worktree add failed (%s): %w", string(out), err)
	}

	m.mu.Lock()
	m.active[jobID] = worktreeEntry{
		repoPath: repoPath,
		path:     targetDir,
	}
	m.mu.Unlock()

	return targetDir, nil
}

func (m *WorktreeManager) Remove(jobID string) error {
	m.mu.Lock()
	entry, exists := m.active[jobID]
	if !exists {
		m.mu.Unlock()
		return nil
	}
	delete(m.active, jobID)
	m.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "git", "-C", entry.repoPath, "worktree", "remove", "--force", entry.path)
	out, err := cmd.CombinedOutput()
	_ = os.RemoveAll(entry.path)

	if err != nil {
		return fmt.Errorf("git worktree remove failed (%s): %w", string(out), err)
	}
	return nil
}

func (m *WorktreeManager) CleanupAll() {
	m.mu.Lock()
	toClean := make([]worktreeEntry, 0, len(m.active))
	for _, entry := range m.active {
		toClean = append(toClean, entry)
	}
	m.active = make(map[string]worktreeEntry)
	m.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	for _, entry := range toClean {
		cmd := exec.CommandContext(ctx, "git", "-C", entry.repoPath, "worktree", "remove", "--force", entry.path)
		_, _ = cmd.CombinedOutput()
		_ = os.RemoveAll(entry.path)
	}
}
