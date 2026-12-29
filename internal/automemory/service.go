package automemory

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/example-git/crux/internal/config"

	"github.com/example-git/crux/internal/lock"
)

type Scope string

const (
	ScopeProject Scope = "project"
	ScopeUser    Scope = "user"
)

type Entry struct {
	File        string    `json:"file"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Type        string    `json:"type"`
	Content     string    `json:"content,omitempty"`
	Source      string    `json:"source,omitempty"`
	Created     time.Time `json:"created,omitzero"`
	Updated     time.Time `json:"updated,omitzero"`
	Session     string    `json:"session,omitempty"`
	Pinned      bool      `json:"pinned,omitempty"`
	AppliesTo   []string  `json:"applies_to,omitempty"`
	// Excluded reports a user-scope memory whose applies_to patterns do not
	// match the current workspace, so it is not loaded into prompts here.
	Excluded bool `json:"excluded,omitempty"`
}

type Service struct {
	workingDirectory string
	store            *config.ConfigStore
}

const maxMemoryFileBytes = maxMemoryContentBytes + 4096

const ProjectMemorySlots = 50

func NewService(workingDirectory string) *Service {
	return &Service{workingDirectory: workingDirectory}
}

func NewServiceForStore(store *config.ConfigStore) *Service {
	return &Service{workingDirectory: store.WorkingDir(), store: store}
}

func entryFromTopic(topic Topic, workspace string) Entry {
	entry := Entry{
		File:        filepath.Base(topic.Path),
		Name:        topic.Name,
		Description: topic.Description,
		Type:        topic.Type,
		Source:      topic.Source,
		Created:     topic.Created,
		Updated:     topic.Updated,
		Session:     topic.Session,
		Pinned:      topic.Pinned,
		AppliesTo:   slices.Clone(topic.AppliesTo),
	}
	if entry.Updated.IsZero() {
		entry.Updated = topic.ModifiedAt
	}
	if len(topic.AppliesTo) > 0 && !appliesToWorkspace(topic.AppliesTo, workspace) {
		entry.Excluded = true
	}
	return entry
}

func (s *Service) List(ctx context.Context, scope Scope) ([]Entry, error) {
	memory, err := s.resolve(ctx, scope, false)
	if err != nil {
		return nil, err
	}
	topics, err := scanTopics(memory.Directory)
	if err != nil {
		return nil, fmt.Errorf("listing %s memories: %w", scope, err)
	}
	entries := make([]Entry, 0, len(topics))
	for _, topic := range topics {
		entries = append(entries, entryFromTopic(topic, s.workingDirectory))
	}
	slices.SortFunc(entries, func(left, right Entry) int {
		return strings.Compare(left.File, right.File)
	})
	return entries, nil
}

func (s *Service) Get(ctx context.Context, scope Scope, topic string) (Entry, error) {
	memory, err := s.resolve(ctx, scope, false)
	if err != nil {
		return Entry{}, err
	}
	file, err := normalizeTopicFile(topic)
	if err != nil {
		return Entry{}, err
	}
	content, err := readMemoryServiceFile(memory.Directory, file)
	if err != nil {
		if os.IsNotExist(err) {
			return Entry{}, fmt.Errorf("%s memory %q does not exist", scope, file)
		}
		return Entry{}, fmt.Errorf("reading %s memory %q: %w", scope, file, err)
	}
	meta := parseMetadata(content)
	if meta.Name == "" || meta.Description == "" || meta.Type == "" {
		return Entry{}, fmt.Errorf("%s memory %q has invalid frontmatter", scope, file)
	}
	entry := Entry{
		File:        file,
		Name:        meta.Name,
		Description: meta.Description,
		Type:        meta.Type,
		Content:     memoryBody(string(content)),
		Source:      meta.Source,
		Created:     meta.Created,
		Updated:     meta.Updated,
		Session:     meta.Session,
		Pinned:      meta.Pinned,
		AppliesTo:   meta.AppliesTo,
	}
	if len(meta.AppliesTo) > 0 && !appliesToWorkspace(meta.AppliesTo, s.workingDirectory) {
		entry.Excluded = true
	}
	return entry, nil
}

// Upsert creates or replaces one topic. Entry.Source defaults to agent; the
// Settings panel passes SourceUser. A nil AppliesTo preserves the current
// applicability; pin state is always preserved (use SetPinned).
func (s *Service) Upsert(ctx context.Context, scope Scope, entry Entry) (Entry, error) {
	memory, err := s.resolve(ctx, scope, true)
	if err != nil {
		return Entry{}, err
	}
	file, err := normalizeTopicFile(entry.File)
	if err != nil {
		return Entry{}, err
	}
	mutation := memoryMutation{
		File:        file,
		Action:      "upsert",
		Name:        entry.Name,
		Description: entry.Description,
		Type:        entry.Type,
		Content:     entry.Content,
		source:      cmpSource(entry.Source),
		session:     entry.Session,
	}
	if entry.AppliesTo != nil {
		patterns := normalizeAppliesTo(entry.AppliesTo)
		mutation.AppliesTo = &patterns
	}
	if scope == ScopeProject {
		mutation.AppliesTo = nil
	}
	if _, err := applyMemoryMutationsWithOptions(memory, []memoryMutation{mutation}, applyOptions{source: mutation.source, session: entry.Session}); err != nil {
		return Entry{}, fmt.Errorf("saving %s memory %q: %w", scope, file, err)
	}
	return s.Get(ctx, scope, file)
}

func cmpSource(source string) string {
	switch source {
	case SourceUser, SourceAgent, SourceExtraction, SourceDream:
		return source
	default:
		return SourceAgent
	}
}

func (s *Service) Remove(ctx context.Context, scope Scope, topic string) error {
	return s.remove(ctx, scope, topic, SourceAgent)
}

// RemoveAsUser deletes a topic on the user's behalf (Settings panel).
func (s *Service) RemoveAsUser(ctx context.Context, scope Scope, topic string) error {
	return s.remove(ctx, scope, topic, SourceUser)
}

func (s *Service) remove(ctx context.Context, scope Scope, topic, source string) error {
	memory, err := s.resolve(ctx, scope, true)
	if err != nil {
		return err
	}
	file, err := normalizeTopicFile(topic)
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(memory.Directory, file)); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("%s memory %q does not exist", scope, file)
		}
		return fmt.Errorf("checking %s memory %q: %w", scope, file, err)
	}
	if _, err := applyMemoryMutationsWithOptions(memory, []memoryMutation{{File: file, Action: "delete", source: source}}, applyOptions{source: source}); err != nil {
		return fmt.Errorf("removing %s memory %q: %w", scope, file, err)
	}
	return nil
}

// SetPinned changes only the pin flag. Pinned topics are never modified by
// background extraction or dreaming.
func (s *Service) SetPinned(ctx context.Context, scope Scope, topic string, pinned bool) (Entry, error) {
	return s.updateControl(ctx, scope, topic, func(m *memoryMutation) { m.pinned = &pinned })
}

// SetAppliesTo limits a user-scope topic to matching workspaces. An empty list
// makes it apply everywhere.
func (s *Service) SetAppliesTo(ctx context.Context, scope Scope, topic string, patterns []string) (Entry, error) {
	if scope != ScopeUser {
		return Entry{}, fmt.Errorf("applies_to is only supported for user-scope memories")
	}
	normalized := normalizeAppliesTo(patterns)
	if normalized == nil {
		normalized = []string{}
	}
	return s.updateControl(ctx, scope, topic, func(m *memoryMutation) { m.AppliesTo = &normalized })
}

func (s *Service) updateControl(ctx context.Context, scope Scope, topic string, change func(*memoryMutation)) (Entry, error) {
	current, err := s.Get(ctx, scope, topic)
	if err != nil {
		return Entry{}, err
	}
	memory, err := s.resolve(ctx, scope, true)
	if err != nil {
		return Entry{}, err
	}
	mutation := memoryMutation{
		File:           current.File,
		Action:         "upsert",
		Name:           current.Name,
		Description:    current.Description,
		Type:           current.Type,
		Content:        current.Content,
		source:         SourceUser,
		preserveSource: true,
	}
	change(&mutation)
	if _, err := applyMemoryMutationsWithOptions(memory, []memoryMutation{mutation}, applyOptions{source: SourceUser}); err != nil {
		return Entry{}, err
	}
	return s.Get(ctx, scope, current.File)
}

// Move relocates a topic between project and user scope on the user's behalf.
func (s *Service) Move(ctx context.Context, from Scope, topic string, to Scope) (Entry, error) {
	if from == to {
		return Entry{}, fmt.Errorf("memory is already in %s scope", to)
	}
	current, err := s.Get(ctx, from, topic)
	if err != nil {
		return Entry{}, err
	}
	if _, err := s.Get(ctx, to, current.File); err == nil {
		return Entry{}, fmt.Errorf("%s memory %q already exists; rename or merge it first", to, current.File)
	}
	destination, err := s.resolve(ctx, to, true)
	if err != nil {
		return Entry{}, err
	}
	mutation := memoryMutation{
		File:        current.File,
		Action:      "upsert",
		Name:        current.Name,
		Description: current.Description,
		Type:        current.Type,
		Content:     current.Content,
		source:      SourceUser,
		pinned:      &current.Pinned,
	}
	if to == ScopeUser && len(current.AppliesTo) > 0 {
		mutation.AppliesTo = &current.AppliesTo
	}
	if _, err := applyMemoryMutationsWithOptions(destination, []memoryMutation{mutation}, applyOptions{source: SourceUser}); err != nil {
		return Entry{}, fmt.Errorf("moving memory to %s scope: %w", to, err)
	}
	if err := s.RemoveAsUser(ctx, from, current.File); err != nil {
		return Entry{}, fmt.Errorf("moved memory to %s scope but could not remove the %s copy: %w", to, from, err)
	}
	return s.Get(ctx, to, current.File)
}

// History returns the most recent mutation batches for a scope, newest first.
func (s *Service) History(ctx context.Context, scope Scope, limit int) ([]JournalEntry, error) {
	memory, err := s.resolve(ctx, scope, false)
	if err != nil {
		return nil, err
	}
	return readJournal(memory.Directory, limit)
}

// Revert restores one file from a journal entry to its pre-change content.
func (s *Service) Revert(ctx context.Context, scope Scope, entryID, file string) error {
	memory, err := s.resolve(ctx, scope, true)
	if err != nil {
		return err
	}
	entries, err := readJournal(memory.Directory, 0)
	if err != nil {
		return err
	}
	var change *JournalChange
	for _, entry := range entries {
		if entry.ID != entryID {
			continue
		}
		for i := range entry.Changes {
			if entry.Changes[i].File == file {
				change = &entry.Changes[i]
				break
			}
		}
		break
	}
	if change == nil {
		return fmt.Errorf("journal entry %q has no change for %q", entryID, file)
	}
	if !safeTopicName(file) {
		return fmt.Errorf("invalid memory topic name %q", file)
	}
	return withMemoryLock(memory, func() error {
		path := filepath.Join(memory.Directory, file)
		currentBytes, readErr := os.ReadFile(path)
		if readErr != nil && !os.IsNotExist(readErr) {
			return readErr
		}
		revert := JournalChange{File: file, Before: string(currentBytes)}
		if change.Before == "" {
			revert.Action = "delete"
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return err
			}
		} else {
			revert.Action = "upsert"
			revert.After = change.Before
			if err := atomicWrite(path, []byte(change.Before), 0o600); err != nil {
				return err
			}
		}
		if err := appendJournal(memory.Directory, JournalEntry{ID: newRecordID(), Time: time.Now(), Source: SourceUser, RevertOf: entryID, Changes: []JournalChange{revert}}); err != nil {
			return err
		}
		return rebuildMemoryIndex(memory)
	})
}

// Conflicts returns pending conflict records stored in a scope.
func (s *Service) Conflicts(ctx context.Context, scope Scope) ([]Conflict, error) {
	memory, err := s.resolve(ctx, scope, false)
	if err != nil {
		return nil, err
	}
	return loadConflicts(memory.Directory)
}

// ResolveConflict closes a conflict. With keep empty the record is dismissed
// and no memory changes. Otherwise keep names the file reference to retain and
// every other file referenced by the record is deleted on the user's behalf.
func (s *Service) ResolveConflict(ctx context.Context, scope Scope, conflictID, keep string) error {
	memory, err := s.resolve(ctx, scope, true)
	if err != nil {
		return err
	}
	var target *Conflict
	var remaining []Conflict
	err = withMemoryLock(memory, func() error {
		conflicts, err := loadConflicts(memory.Directory)
		if err != nil {
			return err
		}
		for i := range conflicts {
			if conflicts[i].ID == conflictID {
				found := conflicts[i]
				target = &found
				continue
			}
			remaining = append(remaining, conflicts[i])
		}
		return nil
	})
	if err != nil {
		return err
	}
	if target == nil {
		return fmt.Errorf("memory conflict %q does not exist", conflictID)
	}
	if keep != "" {
		if !slices.Contains(target.Files, keep) {
			return fmt.Errorf("memory conflict %q does not reference %q", conflictID, keep)
		}
		for _, reference := range target.Files {
			if reference == keep {
				continue
			}
			fileScope, file := splitConflictFile(reference, scope)
			if err := s.RemoveAsUser(ctx, fileScope, file); err != nil && !strings.Contains(err.Error(), "does not exist") {
				return err
			}
		}
	}
	return withMemoryLock(memory, func() error {
		current, err := loadConflicts(memory.Directory)
		if err != nil {
			return err
		}
		current = slices.DeleteFunc(current, func(c Conflict) bool { return c.ID == conflictID })
		return saveConflicts(memory.Directory, current)
	})
}

func (s *Service) resolve(ctx context.Context, scope Scope, requireManaged bool) (Memory, error) {
	if s.store != nil {
		ctx = contextForStore(ctx, s.store)
	}
	disabled, err := disabled()
	if err != nil {
		return Memory{}, err
	}
	if disabled {
		return Memory{}, fmt.Errorf("persistent memory is disabled")
	}
	var memory Memory
	switch scope {
	case ScopeProject:
		directory, managed, err := Directory(ctx, s.workingDirectory)
		if err != nil {
			return Memory{}, err
		}
		memory = Memory{Directory: directory, Entrypoint: filepath.Join(directory, EntrypointName), Managed: managed, Scope: ScopeProject}
	case ScopeUser:
		directory := userDirectoryForContext(ctx)
		memory = Memory{Directory: directory, Entrypoint: filepath.Join(directory, EntrypointName), Managed: true, Scope: ScopeUser}
	default:
		return Memory{}, fmt.Errorf("invalid memory scope %q: expected project or user", scope)
	}
	if requireManaged && !memory.Managed {
		return Memory{}, fmt.Errorf("typed memory mutations are unavailable for custom memory directories")
	}
	if err := os.MkdirAll(memory.Directory, 0o700); err != nil {
		return Memory{}, fmt.Errorf("creating %s memory directory: %w", scope, err)
	}
	return memory, nil
}

func readMemoryServiceFile(directory, name string) ([]byte, error) {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("memory %q is not a regular file", name)
	}
	if info.Size() > maxMemoryFileBytes {
		return nil, fmt.Errorf("memory %q exceeds the %d-byte service limit", name, maxMemoryFileBytes)
	}
	content, err := io.ReadAll(io.LimitReader(file, maxMemoryFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(content) > maxMemoryFileBytes {
		return nil, fmt.Errorf("memory %q exceeds the %d-byte service limit", name, maxMemoryFileBytes)
	}
	return content, nil
}

func normalizeTopicFile(value string) (string, error) {
	value = strings.TrimSpace(value)
	if filepath.Ext(value) == "" {
		value += ".md"
	}
	if !safeTopicName(value) {
		return "", fmt.Errorf("invalid memory topic %q: use letters, numbers, hyphens, or underscores", value)
	}
	return value, nil
}

func memoryBody(content string) string {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return strings.TrimSpace(content)
	}
	for index := 1; index < len(lines); index++ {
		if strings.TrimSpace(lines[index]) == "---" {
			return strings.TrimSpace(strings.Join(lines[index+1:], "\n"))
		}
	}
	return ""
}

func withMemoryLock(memory Memory, fn func() error) error {
	if err := os.MkdirAll(memory.Directory, 0o700); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	release, err := lock.File(ctx, filepath.Join(memory.Directory, ".mutations.lock"))
	if err != nil {
		return fmt.Errorf("locking memory mutations: %w", err)
	}
	defer release()
	return fn()
}

type applyOptions struct {
	// snapshot, when non-nil, requires every touched topic to match the
	// reviewed content (dream maintenance batches).
	snapshot map[string]string
	// source is the default author for mutations that do not carry one.
	source string
	// session is the originating session recorded in provenance.
	session string
	// background marks extraction/dream batches: mutations touching pinned or
	// user-authored topics are converted into conflict records instead.
	background bool
	now        func() time.Time
}

type applyResult struct {
	conflicts []Conflict
}

// applyMemoryMutations keeps the historical signature used by the worker and
// tests. A snapshot argument enables reviewed-content checks.
func applyMemoryMutations(memory Memory, mutations []memoryMutation, snapshots ...map[string]string) error {
	opts := applyOptions{source: SourceAgent}
	if len(snapshots) > 0 {
		opts.snapshot = snapshots[0]
		if opts.snapshot == nil {
			opts.snapshot = map[string]string{}
		}
	}
	_, err := applyMemoryMutationsWithOptions(memory, mutations, opts)
	return err
}

func applyMemoryMutationsWithOptions(memory Memory, mutations []memoryMutation, opts applyOptions) (applyResult, error) {
	var result applyResult
	if memory.Scope == "" {
		memory.Scope = ScopeProject
	}
	if opts.now == nil {
		opts.now = time.Now
	}
	if opts.source == "" {
		opts.source = SourceAgent
	}
	err := withMemoryLock(memory, func() error {
		if len(mutations) > maxMutationCount {
			return fmt.Errorf("memory response contains too many mutations")
		}
		now := opts.now().Truncate(time.Second)
		normalized := make([]memoryMutation, 0, len(mutations))
		for _, mutation := range mutations {
			if mutation.source == "" {
				mutation.source = opts.source
			}
			if mutation.session == "" {
				mutation.session = opts.session
			}
			if mutation.Action == "conflict" {
				files := normalizeConflictFiles(mutation.Files, memory.Scope)
				if len(files) < 1 || strings.TrimSpace(mutation.Summary) == "" {
					return fmt.Errorf("invalid memory conflict: files and summary are required")
				}
				result.conflicts = append(result.conflicts, Conflict{Created: now, Source: mutation.source, Session: mutation.session, Files: files, Summary: mutation.Summary, Suggestion: mutation.Suggestion})
				continue
			}
			if !safeTopicName(mutation.File) {
				return fmt.Errorf("invalid memory topic name %q", mutation.File)
			}
			switch mutation.Action {
			case "delete":
			case "upsert":
				if !slices.Contains([]string{"user", "feedback", "project", "reference"}, mutation.Type) {
					return fmt.Errorf("invalid memory type %q", mutation.Type)
				}
				mutation.Name = oneLine(mutation.Name, 120)
				mutation.Description = oneLine(mutation.Description, 200)
				mutation.Content = strings.TrimSpace(mutation.Content)
				if mutation.Name == "" || mutation.Description == "" || mutation.Content == "" || len(mutation.Content) > maxMemoryContentBytes {
					return fmt.Errorf("invalid memory content for %q", mutation.File)
				}
			default:
				return fmt.Errorf("invalid memory action %q", mutation.Action)
			}
			current, readErr := readMemoryServiceFile(memory.Directory, mutation.File)
			if readErr != nil && !os.IsNotExist(readErr) {
				return readErr
			}
			if opts.snapshot != nil {
				expected, reviewed := opts.snapshot[mutation.File]
				if (readErr == nil && !reviewed) || (reviewed && (readErr != nil || string(current) != expected)) {
					return fmt.Errorf("memory %q was not fully reviewed or changed during maintenance; retry with fresh content", mutation.File)
				}
			}
			if opts.background && readErr == nil {
				meta := parseMetadata(current)
				if meta.protected() {
					reason := "user-authored"
					if meta.Pinned {
						reason = "pinned"
					}
					summary := fmt.Sprintf("Background %s proposed to %s the %s memory %q", mutation.source, mutation.Action, reason, meta.Name)
					if mutation.Action == "upsert" && mutation.Description != "" {
						summary += ": " + mutation.Description
					}
					result.conflicts = append(result.conflicts, Conflict{Created: now, Source: mutation.source, Session: mutation.session, Files: []string{scopedReference(memory.Scope, mutation.File)}, Summary: summary, Suggestion: mutation.Action})
					continue
				}
			}
			mutation.existing = current
			mutation.existed = readErr == nil
			normalized = append(normalized, mutation)
		}
		if memory.Scope != ScopeUser {
			entries, err := os.ReadDir(memory.Directory)
			if err != nil {
				return fmt.Errorf("counting project memory slots: %w", err)
			}
			existing := make(map[string]bool)
			for _, entry := range entries {
				if safeTopicName(entry.Name()) {
					existing[entry.Name()] = true
				}
			}
			final := make(map[string]bool, len(existing))
			for file := range existing {
				final[file] = true
			}
			for _, mutation := range normalized {
				if mutation.Action == "delete" {
					delete(final, mutation.File)
				} else {
					final[mutation.File] = true
				}
			}
			if len(final) > ProjectMemorySlots {
				for file := range final {
					if !existing[file] {
						return fmt.Errorf("project memory has %d/%d slots occupied; consolidate related details into existing topic files and remove merged or obsolete topics before creating a new memory", len(existing), ProjectMemorySlots)
					}
				}
			}
		}
		var changes []JournalChange
		for _, mutation := range normalized {
			path := filepath.Join(memory.Directory, mutation.File)
			switch mutation.Action {
			case "delete":
				if !mutation.existed {
					continue
				}
				if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
					return err
				}
				changes = append(changes, JournalChange{File: mutation.File, Action: "delete", Before: string(mutation.existing)})
			case "upsert":
				meta := metadata{Name: mutation.Name, Description: mutation.Description, Type: mutation.Type, Source: mutation.source, Session: mutation.session, Created: now, Updated: now}
				if mutation.existed {
					previous := parseMetadata(mutation.existing)
					if !previous.Created.IsZero() {
						meta.Created = previous.Created
					}
					meta.Pinned = previous.Pinned
					meta.AppliesTo = previous.AppliesTo
					if mutation.preserveSource {
						meta.Source = previous.Source
						meta.Session = previous.Session
						meta.Updated = previous.Updated
					}
					if meta.Session == "" {
						meta.Session = previous.Session
					}
				}
				if mutation.pinned != nil {
					meta.Pinned = *mutation.pinned
				}
				if mutation.AppliesTo != nil && memory.Scope == ScopeUser {
					meta.AppliesTo = normalizeAppliesTo(*mutation.AppliesTo)
				}
				content := renderMemoryFile(meta, mutation.Content)
				if mutation.existed && content == string(mutation.existing) {
					continue
				}
				if err := atomicWrite(path, []byte(content), 0o600); err != nil {
					return err
				}
				changes = append(changes, JournalChange{File: mutation.File, Action: "upsert", Before: string(mutation.existing), After: content})
			}
		}
		if len(changes) > 0 {
			source := opts.source
			if len(normalized) > 0 && normalized[0].source != "" {
				source = normalized[0].source
			}
			if err := appendJournal(memory.Directory, JournalEntry{ID: newRecordID(), Time: now, Source: source, Session: opts.session, Changes: changes}); err != nil {
				return fmt.Errorf("recording memory journal: %w", err)
			}
		}
		if err := recordConflicts(memory.Directory, result.conflicts); err != nil {
			return fmt.Errorf("recording memory conflicts: %w", err)
		}
		return rebuildMemoryIndex(memory)
	})
	return result, err
}

func scopedReference(scope Scope, file string) string {
	if scope == ScopeUser {
		return userFilePrefix + file
	}
	return file
}

// normalizeConflictFiles validates conflict file references. References to
// the storing scope are unprefixed; user-scope references keep "user:".
func normalizeConflictFiles(files []string, storedIn Scope) []string {
	var out []string
	for _, reference := range files {
		reference = strings.TrimSpace(reference)
		fileScope, file := splitConflictFile(reference, storedIn)
		if filepath.Ext(file) == "" {
			file += ".md"
		}
		if !safeTopicName(file) {
			continue
		}
		normalized := file
		if fileScope != storedIn {
			normalized = string(fileScope) + ":" + file
		}
		if !slices.Contains(out, normalized) {
			out = append(out, normalized)
		}
	}
	return out
}

const (
	indexNameBytes        = 80
	indexDescriptionBytes = 100
)

func feedbackIndexGuidance() string {
	return fmt.Sprintf("When creating, updating or merging feedback, state the required or prohibited action directly in the name (at most %d UTF-8 bytes). Use the description (at most %d UTF-8 bytes) for scope, qualifications and exceptions. The index entry alone must make the rule clear. Put reasons, details and examples in the body.", indexNameBytes, indexDescriptionBytes)
}

func indexLine(topic Topic) string {
	line := fmt.Sprintf("- [%s](%s) - %s", oneLine(topic.Name, indexNameBytes), filepath.Base(topic.Path), oneLine(topic.Description, indexDescriptionBytes))
	if topic.Pinned {
		line += " [pinned]"
	}
	return line
}

func rebuildMemoryIndex(memory Memory) error {
	topics, err := scanTopics(memory.Directory)
	if err != nil {
		return err
	}
	slices.SortFunc(topics, func(left, right Topic) int {
		return strings.Compare(filepath.Base(left.Path), filepath.Base(right.Path))
	})
	var builder strings.Builder
	for _, topic := range topics {
		builder.WriteString(indexLine(topic))
		builder.WriteByte('\n')
	}
	return atomicWrite(memory.Entrypoint, []byte(builder.String()), 0o600)
}
