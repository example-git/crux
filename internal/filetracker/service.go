// Package filetracker provides functionality to track file reads in sessions.
package filetracker

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/example-git/crux/internal/db"
)

// Service defines the interface for tracking file reads in sessions.
type Service interface {
	// RecordRead records when a file was read.
	RecordRead(ctx context.Context, sessionID, path string)

	// LastReadTime returns when a file was last read.
	// Returns zero time if never read.
	LastReadTime(ctx context.Context, sessionID, path string) time.Time

	// ListReadFiles returns the paths of all files read in a session.
	ListReadFiles(ctx context.Context, sessionID string) ([]string, error)
}

type service struct {
	q          *db.Queries
	workingDir string
}

// NewService creates a new file tracker service scoped to workingDir.
// If workingDir is omitted or empty, the current process working directory
// is captured once at construction time.
func NewService(q *db.Queries, workingDir ...string) Service {
	var base string
	if len(workingDir) > 0 && workingDir[0] != "" {
		base = filepath.Clean(workingDir[0])
	} else if cwd, err := os.Getwd(); err == nil {
		base = filepath.Clean(cwd)
	} else {
		slog.Warn("Error getting working directory for file tracker", "error", err)
	}
	return &service{q: q, workingDir: base}
}

// RecordRead records when a file was read.
func (s *service) RecordRead(ctx context.Context, sessionID, path string) {
	readAt := time.Now().UnixNano()
	if info, err := os.Stat(path); err == nil && info.ModTime().UnixNano() > readAt {
		readAt = info.ModTime().UnixNano()
	}
	if err := s.q.RecordFileRead(ctx, db.RecordFileReadParams{
		SessionID: sessionID,
		Path:      s.relpath(path),
		ReadAt:    readAt,
	}); err != nil {
		slog.Error("Error recording file read", "error", err, "file", path)
	}
}

// LastReadTime returns when a file was last read.
// Returns zero time if never read.
func (s *service) LastReadTime(ctx context.Context, sessionID, path string) time.Time {
	readFile, err := s.q.GetFileRead(ctx, db.GetFileReadParams{
		SessionID: sessionID,
		Path:      s.relpath(path),
	})
	if err != nil {
		return time.Time{}
	}

	if readFile.ReadAt >= 1_000_000_000_000 {
		return time.Unix(0, readFile.ReadAt)
	}
	return time.Unix(readFile.ReadAt, 0)
}

func (s *service) relpath(path string) string {
	path = filepath.Clean(path)
	if s.workingDir == "" {
		return path
	}
	rel, err := filepath.Rel(s.workingDir, path)
	if err != nil {
		slog.Warn("Error getting relpath", "error", err)
		return path
	}
	return rel
}

// ListReadFiles returns the paths of all files read in a session.
func (s *service) ListReadFiles(ctx context.Context, sessionID string) ([]string, error) {
	readFiles, err := s.q.ListSessionReadFiles(ctx, sessionID)
	if err != nil {
		return nil, fmt.Errorf("listing read files: %w", err)
	}

	paths := make([]string, 0, len(readFiles))
	for _, rf := range readFiles {
		if filepath.IsAbs(rf.Path) || s.workingDir == "" {
			paths = append(paths, filepath.Clean(rf.Path))
			continue
		}
		paths = append(paths, filepath.Join(s.workingDir, rf.Path))
	}
	return paths, nil
}
