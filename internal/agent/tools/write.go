package tools

import (
	"context"
	_ "embed"
	"fmt"
	"log/slog"
	"strings"
	"time"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/example-git/crux/internal/diff"
	"github.com/example-git/crux/internal/filetracker"
	"github.com/example-git/crux/internal/fsext"
	"github.com/example-git/crux/internal/history"

	"github.com/example-git/crux/internal/lsp"
	"github.com/example-git/crux/internal/permission"
	"github.com/example-git/crux/internal/redact"
)

//go:embed write.md
var writeDescription string

type WriteParams struct {
	FilePath string `json:"file_path" description:"The path to the file to write"`
	Content  string `json:"content" description:"The content to write to the file"`
}

type WritePermissionsParams struct {
	FilePath   string `json:"file_path"`
	OldContent string `json:"old_content,omitempty"`
	NewContent string `json:"new_content,omitempty"`
}

type WriteResponseMetadata struct {
	Diff      string `json:"diff"`
	Additions int    `json:"additions"`
	Removals  int    `json:"removals"`
}

const WriteToolName = "write"

func NewWriteTool(
	lspManager *lsp.Manager,
	permissions permission.Service,
	files history.Service,
	filetracker filetracker.Service,
	workingDir string,
) fantasy.AgentTool {
	return fantasy.NewAgentTool(
		WriteToolName,
		writeDescription,
		func(ctx context.Context, params WriteParams, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			if params.FilePath == "" {
				return fantasy.NewTextErrorResponse("file_path is required"), nil
			}

			sessionID := GetSessionFromContext(ctx)
			if sessionID == "" {
				return fantasy.ToolResponse{}, fmt.Errorf("session_id is required")
			}

			filePath, err := canonicalToolPath(workingDir, params.FilePath)
			if err != nil {
				return fantasy.ToolResponse{}, err
			}
			granted, err := authorizeExternalPath(ctx, permissions, workingDir, filePath, call.ID, WriteToolName, "read", fmt.Sprintf("Inspect file outside working directory before writing: %s", filePath), params)
			if err != nil {
				return fantasy.ToolResponse{}, err
			}
			if !granted {
				return NewPermissionDeniedResponse(), nil
			}

			target, err := captureWriteTarget(filePath)
			if err != nil {
				return fantasy.ToolResponse{}, err
			}
			defer target.close()

			fileInfo := target.info()
			oldContent := ""
			if fileInfo != nil {
				if fileInfo.IsDir() {
					return fantasy.NewTextErrorResponse(fmt.Sprintf("Path is a directory, not a file: %s", filePath)), nil
				}

				modTime := fileInfo.ModTime()
				lastRead := filetracker.LastReadTime(ctx, sessionID, filePath)
				if lastRead.Nanosecond() == 0 {
					modTime = modTime.Truncate(time.Second)
				}
				if modTime.After(lastRead) {
					return fantasy.NewTextErrorResponse(fmt.Sprintf("File %s has been modified since it was last read.\nLast modification: %s\nLast read: %s\n\nPlease read the file again before modifying it.",
						filePath, modTime.Format(time.RFC3339), lastRead.Format(time.RFC3339))), nil
				}

				oldBytes, readErr := target.read()
				if readErr != nil {
					return fantasy.ToolResponse{}, fmt.Errorf("error reading file: %w", readErr)
				}
				oldContent = string(oldBytes)
			}
			restored, restoreErr := redact.Restore(ctx, oldContent, params.Content)
			if restoreErr != nil {
				return fantasy.NewTextErrorResponse(restoreErr.Error()), nil
			}
			params.Content = restored
			if fileInfo != nil && oldContent == params.Content {
				return fantasy.NewTextErrorResponse(fmt.Sprintf("File %s already contains the exact content. No changes made.", filePath)), nil
			}
			if err := redact.Exposes(ctx, oldContent, params.Content); err != nil {
				return fantasy.NewTextErrorResponse(err.Error()), nil
			}

			diff, additions, removals := diff.GenerateDiff(
				oldContent,
				params.Content,
				strings.TrimPrefix(filePath, workingDir),
			)

			p, err := permissions.Request(
				ctx,
				permission.CreatePermissionRequest{
					SessionID:   sessionID,
					Path:        fsext.PathOrPrefix(filePath, workingDir),
					ToolCallID:  call.ID,
					ToolName:    WriteToolName,
					Action:      "write",
					Description: fmt.Sprintf("Create file %s", filePath),
					Params: WritePermissionsParams{
						FilePath:   filePath,
						OldContent: oldContent,
						NewContent: params.Content,
					},
				},
			)
			if err != nil {
				return fantasy.ToolResponse{}, err
			}
			if !p {
				resp := NewPermissionDeniedResponse()
				resp = fantasy.WithResponseMetadata(resp, WriteResponseMetadata{
					Diff:      diff,
					Additions: additions,
					Removals:  removals,
				})
				return resp, nil
			}

			if target.exists() {
				file, checkpointContent, info, err := target.openForUpdate()
				if err != nil {
					return fantasy.ToolResponse{}, fmt.Errorf("inspect file before checkpoint: %w", err)
				}
				defer file.Close()
				if err := checkpointFile(ctx, files, permissions, sessionID, call.ID, filePath, string(checkpointContent), true, info.Mode()); err != nil {
					return fantasy.ToolResponse{}, fmt.Errorf("create file checkpoint: %w", err)
				}
				if err := writeOpenedFile(file, []byte(params.Content)); err != nil {
					return fantasy.ToolResponse{}, fmt.Errorf("error writing file: %w", err)
				}
			} else {
				if err := checkpointFile(ctx, files, permissions, sessionID, call.ID, filePath, "", false, 0); err != nil {
					return fantasy.ToolResponse{}, fmt.Errorf("create file checkpoint: %w", err)
				}
				if err := target.create([]byte(params.Content)); err != nil {
					return fantasy.ToolResponse{}, fmt.Errorf("error writing file: %w", err)
				}
			}

			// Check if file exists in history
			file, err := files.GetByPathAndSession(ctx, filePath, sessionID)
			if err != nil {
				_, err = files.Create(ctx, sessionID, filePath, oldContent)
				if err != nil {
					// Log error but don't fail the operation
					return fantasy.ToolResponse{}, fmt.Errorf("error creating file history: %w", err)
				}
			}
			if file.Content != oldContent {
				// User manually changed the content; store an intermediate version
				_, err = files.CreateVersion(ctx, sessionID, filePath, oldContent)
				if err != nil {
					slog.Error("Error creating file history version", "error", err)
				}
			}
			// Store the new version
			_, err = files.CreateVersion(ctx, sessionID, filePath, params.Content)
			if err != nil {
				slog.Error("Error creating file history version", "error", err)
			}

			filetracker.RecordRead(ctx, sessionID, filePath)

			diagText := notifyAndCollectFastFileErrors(ctx, lspManager, filePath)

			result := fmt.Sprintf("File successfully written: %s", filePath)
			result = fmt.Sprintf("<result>\n%s\n</result>", result)
			if diagText != "" {
				result += "\n" + strings.TrimLeft(diagText, "\n")
			}
			return fantasy.WithResponseMetadata(
				fantasy.NewTextResponse(result),
				WriteResponseMetadata{
					Diff:      diff,
					Additions: additions,
					Removals:  removals,
				},
			), nil
		},
	)
}
