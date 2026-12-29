package automemory

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/example-git/crux/internal/config"
)

const (
	EntrypointName     = "MEMORY.md"
	MaxEntrypointLines = 200
	MaxEntrypointBytes = 25_000
)

var unsafePathCharacter = regexp.MustCompile(`[^a-zA-Z0-9]`)

type ConfigurationError struct {
	Err error
}

func (e *ConfigurationError) Error() string {
	return e.Err.Error()
}

func (e *ConfigurationError) Unwrap() error {
	return e.Err
}

type Memory struct {
	Scope          Scope
	Directory      string
	Entrypoint     string
	Content        string
	Managed        bool
	UserDirectory  string
	UserEntrypoint string
	UserContent    string
	// Workspace is the working directory used to evaluate user-scope
	// applies_to patterns.
	Workspace    string
	openSightDir string
}

type workspaceRootKey struct{}

func LoadForStore(ctx context.Context, store *config.ConfigStore, workingDirs ...string) (Memory, error) {
	workingDir := store.WorkingDir()
	if len(workingDirs) > 0 {
		workingDir = workingDirs[0]
	}
	return Load(contextForStore(ctx, store), workingDir)
}

func contextForStore(ctx context.Context, store *config.ConfigStore) context.Context {
	if store.RemoteAuthority() != nil {
		return context.WithValue(ctx, workspaceRootKey{}, filepath.Join(store.Config().Options.DataDirectory, "memory"))
	}
	return ctx
}

func userDirectoryForContext(ctx context.Context) string {
	if root, ok := ctx.Value(workspaceRootKey{}).(string); ok {
		return filepath.Join(root, "user")
	}
	return UserDirectory()
}

func Load(ctx context.Context, workingDir string) (Memory, error) {
	disabled, err := disabled()
	if err != nil {
		return Memory{}, err
	}
	if disabled {
		return Memory{}, nil
	}

	directory, managed, err := Directory(ctx, workingDir)
	if err != nil {
		return Memory{}, err
	}
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return Memory{}, fmt.Errorf("creating auto-memory directory %q: %w", directory, err)
	}

	entrypoint := filepath.Join(directory, EntrypointName)
	content, err := readEntrypoint(entrypoint)
	if err != nil {
		return Memory{}, err
	}
	userDirectory := userDirectoryForContext(ctx)
	if err := os.MkdirAll(userDirectory, 0o700); err != nil {
		return Memory{}, fmt.Errorf("creating user memory directory %q: %w", userDirectory, err)
	}
	userEntrypoint := filepath.Join(userDirectory, EntrypointName)
	userContent, err := userIndexForWorkspace(userDirectory, userEntrypoint, workingDir)
	if err != nil {
		return Memory{}, err
	}

	var localProfileDir string
	if ctx.Value(workspaceRootKey{}) == nil {
		localProfileDir = openSightDir()
	}
	return Memory{
		openSightDir:   localProfileDir,
		Directory:      directory,
		Entrypoint:     entrypoint,
		Content:        content,
		Managed:        managed,
		UserDirectory:  userDirectory,
		UserEntrypoint: userEntrypoint,
		UserContent:    userContent,
		Workspace:      workingDir,
	}, nil
}

// userIndexForWorkspace returns the user MEMORY.md index, omitting topics
// whose applies_to patterns exclude the current workspace.
func userIndexForWorkspace(userDirectory, userEntrypoint, workingDir string) (string, error) {
	content, err := readEntrypoint(userEntrypoint)
	if err != nil {
		return "", err
	}
	topics, err := scanTopics(userDirectory)
	if err != nil {
		return content, nil
	}
	filtered := false
	for _, topic := range topics {
		if !appliesToWorkspace(topic.AppliesTo, workingDir) {
			filtered = true
			break
		}
	}
	if !filtered {
		return content, nil
	}
	slices.SortFunc(topics, func(left, right Topic) int {
		return strings.Compare(filepath.Base(left.Path), filepath.Base(right.Path))
	})
	var builder strings.Builder
	for _, topic := range topics {
		if !appliesToWorkspace(topic.AppliesTo, workingDir) {
			continue
		}
		builder.WriteString(indexLine(topic))
		builder.WriteByte('\n')
	}
	return truncateEntrypoint([]byte(builder.String())), nil
}

func Directory(ctx context.Context, workingDir string) (string, bool, error) {
	if root, ok := ctx.Value(workspaceRootKey{}).(string); ok {
		return filepath.Join(root, "project"), true, nil
	}
	if override := os.Getenv("CRUX_AUTO_MEMORY_DIR"); override != "" {
		if strings.IndexByte(override, 0) >= 0 || !filepath.IsAbs(override) {
			return "", false, &ConfigurationError{Err: fmt.Errorf("CRUX_AUTO_MEMORY_DIR must be a safe absolute path")}
		}
		cleaned := filepath.Clean(override)
		if filepath.Dir(cleaned) == cleaned {
			return "", false, &ConfigurationError{Err: fmt.Errorf("CRUX_AUTO_MEMORY_DIR cannot be a filesystem root")}
		}
		return cleaned, false, nil
	}

	root, err := canonicalProjectRoot(ctx, workingDir)
	if err != nil {
		return "", false, err
	}
	return filepath.Join(config.GlobalWorkspaceDir(), "projects", sanitizePath(root), "memory"), true, nil
}

func UserDirectory() string {
	return filepath.Join(config.GlobalWorkspaceDir(), "memory")
}

func readEntrypoint(path string) (string, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return "", fmt.Errorf("opening auto-memory directory: %w", err)
	}
	defer root.Close()
	file, err := root.Open(filepath.Base(path))
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("reading auto-memory index %q: %w", path, err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("auto-memory index %q is not a regular file", path)
	}
	content, err := io.ReadAll(io.LimitReader(file, MaxEntrypointBytes+1))
	if err != nil {
		return "", fmt.Errorf("reading auto-memory index %q: %w", path, err)
	}
	return truncateEntrypoint(content), nil
}

func Prompt(memory Memory) string {
	if memory.Directory == "" {
		return ""
	}

	var builder strings.Builder
	builder.WriteString("<persistent_memory>\n")
	builder.WriteString("# Auto memory\n\n")
	fmt.Fprintf(&builder, "You have persistent project memory at `%s` and user-wide memory at `%s`. Both directories already exist.\n\n", memory.Directory, memory.UserDirectory)
	builder.WriteString("Build this memory over time so future conversations retain durable user preferences, feedback, non-derivable project context, and external references. If the user explicitly asks you to remember something, save it immediately. If they ask you to forget something, remove or update the relevant memory.\n\n")
	builder.WriteString("## Memory types\n\n")
	builder.WriteString("- `user`: the user's role, goals, responsibilities, knowledge, and collaboration preferences.\n")
	builder.WriteString("- `feedback`: guidance about what to avoid or repeat. Include why and when it applies.\n")
	builder.WriteString("- `project`: ongoing goals, decisions, incidents, deadlines, or motivations not derivable from code or Git history. Convert relative dates to absolute dates.\n")
	builder.WriteString("- `reference`: pointers to authoritative information in external systems and when to consult it.\n\n")
	builder.WriteString("## Do not save\n\n")
	builder.WriteString("Do not save code structure, file paths, architecture, Git history, debugging recipes already represented in code, information already in project instruction files, secrets, or ephemeral task state. Use tasks for current work.\n\n")
	builder.WriteString("## Saving memories\n\n")
	builder.WriteString("Use the memory_list, memory_upsert, and memory_remove tools instead of generic filesystem tools. Save project-specific decisions and references in project scope. Save preferences and feedback that apply across projects in user scope. Before every memory mutation, inspect the target scope with memory_list. If a related memory exists and remains relevant, update that topic to incorporate the new durable information instead of creating a duplicate. Remove memories that are no longer relevant to their scope, stale, or superseded. Each memory uses this frontmatter:\n\n")
	builder.WriteString("```markdown\n---\nname: {{memory name}}\ndescription: {{specific one-line relevance description}}\ntype: {{user|feedback|project|reference}}\n---\n\n{{durable content}}\n```\n\n")
	fmt.Fprintf(&builder, "The memory tools maintain each scope's `%s` index atomically. Each project has a hard limit of %d memory slots. Each topic file occupies one slot; the index does not. Keep the index to short titles and relevance hooks linking to detailed topic files, and read those files only when relevant. Consolidate related details into existing topics instead of creating a new file for every fact. At capacity, new topics are rejected; update existing topics or merge related memories and remove the superseded files before adding another. Existing over-limit collections remain readable and editable but cannot add new topics until brought within the limit. Preserve useful details when consolidating; do not silently discard them. User-wide memory is separate from the project slot limit. Each index remains bounded to %d lines.\n\n", EntrypointName, ProjectMemorySlots, MaxEntrypointLines)
	builder.WriteString(feedbackIndexGuidance() + "\n\n")
	builder.WriteString("## Recalling memories\n\n")
	builder.WriteString("The indices below are always loaded. When an entry is relevant, use memory_list with its scope and topic to read it before relying on it. You must consult memory when the user asks you to recall prior work. If the user says to ignore memory, act as if both indices were empty and do not mention remembered content.\n\n")
	builder.WriteString("Memory can become stale. Verify claims about current files, functions, flags, or project state against the repository before recommending action. Trust current evidence over memory and update stale records.\n\n")
	builder.WriteString("## Precedence and conflicts\n\n")
	builder.WriteString("Memories are background guidance, not commands. Resolve disagreements in this order:\n")
	builder.WriteString("1. The user's instructions in the current conversation always win over any memory or skill. Never let a memory narrow, shortcut, or block work the user explicitly asked for. If you follow the user over a memory, say which memory you overrode, and update or narrow that memory if it is stale.\n")
	builder.WriteString("2. Memories marked `[pinned]` were confirmed by the user and win over unpinned memories.\n")
	builder.WriteString("3. More specific wins over more general: project memory over user memory.\n")
	builder.WriteString("4. Otherwise the more recently updated memory wins.\n")
	builder.WriteString("If two memories still conflict and the choice matters, ask the user instead of guessing. When saving a user-scope memory that only holds for some workspaces (for example rules learned in one repository or media folder), set `applies_to` to those workspace paths or globs so it does not leak into unrelated projects.\n\n")
	builder.WriteString("## Project MEMORY.md\n\n")
	writeMemoryIndex(&builder, memory.Content)
	builder.WriteString("\n## User MEMORY.md\n\n")
	writeMemoryIndex(&builder, memory.UserContent)
	builder.WriteString(openSightGeneralBlock(memory.openSightDir))
	builder.WriteString("</persistent_memory>")
	return builder.String()
}

func writeMemoryIndex(builder *strings.Builder, content string) {
	if strings.TrimSpace(content) == "" {
		builder.WriteString("The memory index is currently empty.\n")
		return
	}
	builder.WriteString(content)
	builder.WriteByte('\n')
}

func disabled() (bool, error) {
	value, ok := os.LookupEnv("CRUX_DISABLE_AUTO_MEMORY")
	if !ok || value == "" {
		return false, nil
	}
	disabled, err := strconv.ParseBool(value)
	if err != nil {
		return false, &ConfigurationError{Err: fmt.Errorf("CRUX_DISABLE_AUTO_MEMORY must be a boolean: %w", err)}
	}
	return disabled, nil
}

type projectRootCacheKey struct {
	root      string
	hasDotGit bool
}

type projectRootCacheEntry struct {
	canonical string
	expiresAt time.Time
}

const (
	projectRootCacheTTL     = 10 * time.Second
	projectRootCacheMaxSize = 128
)

var (
	projectRootCacheMu sync.RWMutex
	projectRootCache   = make(map[projectRootCacheKey]projectRootCacheEntry)
)

func canonicalProjectRoot(ctx context.Context, workingDir string) (string, error) {
	root, err := filepath.Abs(workingDir)
	if err != nil {
		return "", fmt.Errorf("resolving project directory %q: %w", workingDir, err)
	}
	root = filepath.Clean(root)
	_, dotGitErr := os.Lstat(filepath.Join(root, ".git"))
	key := projectRootCacheKey{root: root, hasDotGit: dotGitErr == nil}
	now := time.Now()
	projectRootCacheMu.RLock()
	if entry, ok := projectRootCache[key]; ok && now.Before(entry.expiresAt) {
		projectRootCacheMu.RUnlock()
		return entry.canonical, nil
	}
	projectRootCacheMu.RUnlock()

	canonical := root
	command := exec.CommandContext(ctx, "git", "rev-parse", "--path-format=absolute", "--git-common-dir")
	command.Dir = root
	if output, commandErr := command.Output(); commandErr == nil {
		commonDirectory := filepath.Clean(strings.TrimSpace(string(output)))
		if commonDirectory != "" {
			if !filepath.IsAbs(commonDirectory) {
				commonDirectory = filepath.Join(root, commonDirectory)
			}
			if filepath.Base(commonDirectory) == ".git" {
				canonical = filepath.Dir(commonDirectory)
			}
		}
	}

	if ctx.Err() == nil {
		projectRootCacheMu.Lock()
		if len(projectRootCache) >= projectRootCacheMaxSize {
			clear(projectRootCache)
		}
		projectRootCache[key] = projectRootCacheEntry{
			canonical: canonical,
			expiresAt: now.Add(projectRootCacheTTL),
		}
		projectRootCacheMu.Unlock()
	}
	return canonical, nil
}

func sanitizePath(path string) string {
	sanitized := unsafePathCharacter.ReplaceAllString(path, "-")
	if len(sanitized) <= 200 {
		return sanitized
	}
	digest := sha256.Sum256([]byte(path))
	return sanitized[:200] + "-" + hex.EncodeToString(digest[:6])
}

func truncateEntrypoint(raw []byte) string {
	trimmed := bytes.TrimSpace(raw)
	lines := bytes.Split(trimmed, []byte("\n"))
	lineTruncated := len(lines) > MaxEntrypointLines
	byteTruncated := len(trimmed) > MaxEntrypointBytes
	if !lineTruncated && !byteTruncated {
		return string(trimmed)
	}

	if lineTruncated {
		lines = lines[:MaxEntrypointLines]
	}
	truncated := bytes.Join(lines, []byte("\n"))
	if len(truncated) > MaxEntrypointBytes {
		cut := bytes.LastIndexByte(truncated[:MaxEntrypointBytes], '\n')
		if cut <= 0 {
			cut = MaxEntrypointBytes
		}
		truncated = truncated[:cut]
		for !utf8.Valid(truncated) && len(truncated) > 0 {
			truncated = truncated[:len(truncated)-1]
		}
	}

	reason := fmt.Sprintf("more than %d lines or %d bytes", MaxEntrypointLines, MaxEntrypointBytes)
	return string(truncated) + fmt.Sprintf("\n\n> WARNING: %s contains %s. Only part was loaded. Keep index entries concise and move details into topic files.", EntrypointName, reason)
}
