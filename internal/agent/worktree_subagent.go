package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const subagentWorktreeGitTimeout = 15 * time.Second

func runGitInDir(ctx context.Context, dir string, args ...string) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, subagentWorktreeGitTimeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "git", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg != "" {
			return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, msg)
		}
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(stdout.String()), nil
}

func createSubagentWorktree(ctx context.Context, repoDir, dataDir, shortID string) (string, string, error) {
	if strings.TrimSpace(repoDir) == "" {
		return "", "", errors.New("working directory is required for worktree isolation")
	}
	repoRoot, err := runGitInDir(ctx, repoDir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", "", fmt.Errorf("worktree isolation requires a git repository: %w", err)
	}
	if _, err := runGitInDir(ctx, repoRoot, "rev-parse", "--verify", "HEAD"); err != nil {
		return "", "", fmt.Errorf("worktree isolation requires a repository with at least one commit: %w", err)
	}
	if strings.TrimSpace(dataDir) == "" {
		dataDir = filepath.Join(repoRoot, ".crux")
	} else if !filepath.IsAbs(dataDir) {
		dataDir = filepath.Join(repoDir, dataDir)
	}
	worktreesRoot := filepath.Join(dataDir, "worktrees")
	if err := os.MkdirAll(worktreesRoot, 0o755); err != nil {
		return "", "", fmt.Errorf("creating worktrees directory: %w", err)
	}
	worktreePath := filepath.Join(worktreesRoot, "subagent-"+shortID)
	branchName := "crux/subagent/" + shortID
	if _, err := runGitInDir(ctx, repoRoot, "worktree", "add", "-b", branchName, worktreePath, "HEAD"); err != nil {
		return "", "", err
	}
	return worktreePath, branchName, nil
}

func finalizeSubagentWorktree(ctx context.Context, repoDir, worktreePath, branchName string) (string, bool) {
	if worktreePath == "" {
		return "", false
	}
	if _, err := os.Stat(worktreePath); err != nil {
		return "", true
	}
	statusOut, statusErr := runGitInDir(ctx, worktreePath, "status", "--porcelain")
	commitsAhead := 0
	if branchName != "" {
		if countOut, err := runGitInDir(ctx, repoDir, "rev-list", "--count", "HEAD.."+branchName); err == nil {
			if parsed, convErr := strconv.Atoi(strings.TrimSpace(countOut)); convErr == nil {
				commitsAhead = parsed
			}
		}
	}
	if statusErr == nil && strings.TrimSpace(statusOut) == "" && commitsAhead == 0 {
		if err := removeSubagentWorktree(ctx, repoDir, worktreePath, branchName); err == nil {
			return "", true
		}
		return "", false
	}

	var parts []string
	if commitsAhead > 0 {
		noun := "commits"
		if commitsAhead == 1 {
			noun = "commit"
		}
		parts = append(parts, fmt.Sprintf("%d %s ahead of HEAD", commitsAhead, noun))
	}
	if diffStat, err := runGitInDir(ctx, worktreePath, "diff", "--shortstat"); err == nil && diffStat != "" {
		parts = append(parts, diffStat)
	}
	if untracked := countPorcelainUntracked(statusOut); untracked > 0 {
		noun := "untracked files"
		if untracked == 1 {
			noun = "untracked file"
		}
		parts = append(parts, fmt.Sprintf("%d %s", untracked, noun))
	}
	if len(parts) == 0 {
		parts = append(parts, "modified")
	}
	return strings.Join(parts, "; "), false
}

func countPorcelainUntracked(porcelain string) int {
	count := 0
	for _, line := range strings.Split(porcelain, "\n") {
		if strings.HasPrefix(line, "?? ") {
			count++
		}
	}
	return count
}

func removeSubagentWorktree(ctx context.Context, repoDir, worktreePath, branchName string) error {
	var firstErr error
	if worktreePath != "" {
		if _, err := os.Stat(worktreePath); err == nil {
			if _, err := runGitInDir(ctx, repoDir, "worktree", "remove", "--force", worktreePath); err != nil {
				firstErr = err
				// Fallback removal if git metadata was already pruned.
				if rmErr := os.RemoveAll(worktreePath); rmErr == nil {
					_, _ = runGitInDir(ctx, repoDir, "worktree", "prune")
					firstErr = nil
				}
			}
		} else {
			_, _ = runGitInDir(ctx, repoDir, "worktree", "prune")
		}
	}
	if branchName != "" {
		if _, err := runGitInDir(ctx, repoDir, "branch", "-D", branchName); err != nil {
			// Ignore already-deleted branch errors.
			if !strings.Contains(err.Error(), "not found") && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}
