package agent

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"unicode/utf8"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/example-git/crux/internal/redact"
)

const (
	maxToolResultBytes = 256 << 10
	minToolResultBytes = 6000
)

func toolResultLimit(contextWindow int64) int {
	if contextWindow <= 0 {
		return maxToolResultBytes
	}
	return int(min(max(contextWindow*4/10, minToolResultBytes), maxToolResultBytes))
}

type cappedTool struct {
	fantasy.AgentTool
	spillDir string
	limit    int
}

func capToolResults(agentTools []fantasy.AgentTool, spillDir string, limit int) []fantasy.AgentTool {
	if len(agentTools) == 0 {
		return agentTools
	}
	capped := make([]fantasy.AgentTool, len(agentTools))
	for i, tool := range agentTools {
		capped[i] = &cappedTool{AgentTool: tool, spillDir: spillDir, limit: limit}
	}
	return capped
}

func (t *cappedTool) Run(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
	resp, err := t.AgentTool.Run(ctx, call)
	resp.Content = redact.Note(ctx, capToolResult(redact.Window(ctx, resp.Content, t.limit), t.spillDir, t.limit))
	resp.Metadata = redact.JSONMetadata(ctx, resp.Metadata)
	if err != nil {
		if msg := redact.Secrets(ctx, err.Error()); msg != err.Error() {
			err = redactedError{msg: msg, err: err}
		}
	}
	return resp, err
}

func capToolResult(content, spillDir string, limit int) string {
	if len(content) <= limit {
		return content
	}
	head := truncateUTF8(content, limit/2)
	tail := tailUTF8(content, limit/2)
	note := fmt.Sprintf("[%d of %d bytes cut from the middle.]", len(content)-len(head)-len(tail), len(content))
	if path, err := spillToolOutput(content, spillDir); err == nil {
		note = fmt.Sprintf("[%d of %d bytes cut from the middle. Full output: %s; read the part you need with view offset/limit, or search it.]", len(content)-len(head)-len(tail), len(content), path)
	} else if spillDir != "" {
		slog.Debug("Could not spill tool result", "dir", spillDir, "error", err)
	}
	return head + "\n\n" + note + "\n\n" + tail
}

func spillToolOutput(content, spillDir string) (string, error) {
	if spillDir == "" {
		return "", os.ErrInvalid
	}
	if err := os.MkdirAll(spillDir, 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(spillDir, "tool-output-*.txt")
	if err != nil {
		return "", err
	}
	path := f.Name()
	if _, err := f.WriteString(content); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

func tailUTF8(s string, n int) string {
	start := max(len(s)-n, 0)
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

func toolSpillDir(dataDir string) string {
	if dataDir == "" {
		return ""
	}
	return filepath.Join(dataDir, "tmp", "tool-output")
}

type redactedError struct {
	msg string
	err error
}

func (e redactedError) Error() string { return e.msg }
func (e redactedError) Unwrap() error { return e.err }
