package automemory

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// Memory management operations exposed to the Settings panel and the remote
// workspace API. All operations act on the user's behalf (source=user).
const (
	OperationSave       = "save"
	OperationRemove     = "remove"
	OperationPin        = "pin"
	OperationAppliesTo  = "applies_to"
	OperationMove       = "move"
	OperationRevert     = "revert"
	OperationResolve    = "resolve"
	maxOverviewHistory  = 50
	maxHistoryDiffBytes = 4000
)

// Overview is a scope's memory state for management UIs. Entry content and
// full journal snapshots are omitted; fetch a topic for its body.
type Overview struct {
	Scope     Scope          `json:"scope"`
	Directory string         `json:"directory,omitempty"`
	Slots     int            `json:"slots,omitempty"`
	Entries   []Entry        `json:"entries"`
	Conflicts []Conflict     `json:"conflicts"`
	History   []JournalEntry `json:"history"`
}

// Operation is one user-initiated memory management action.
type Operation struct {
	Action     string   `json:"action"`
	Scope      Scope    `json:"scope"`
	File       string   `json:"file,omitempty"`
	Entry      *Entry   `json:"entry,omitempty"`
	Pinned     bool     `json:"pinned,omitempty"`
	AppliesTo  []string `json:"applies_to,omitempty"`
	ToScope    Scope    `json:"to_scope,omitempty"`
	JournalID  string   `json:"journal_id,omitempty"`
	ConflictID string   `json:"conflict_id,omitempty"`
	Keep       string   `json:"keep,omitempty"`
}

// Overview lists a scope's topics, pending conflicts, and recent history.
func (s *Service) Overview(ctx context.Context, scope Scope) (Overview, error) {
	memory, err := s.resolve(ctx, scope, false)
	if err != nil {
		return Overview{}, err
	}
	entries, err := s.List(ctx, scope)
	if err != nil {
		return Overview{}, err
	}
	conflicts, err := loadConflicts(memory.Directory)
	if err != nil {
		return Overview{}, err
	}
	history, err := readJournal(memory.Directory, maxOverviewHistory)
	if err != nil {
		return Overview{}, err
	}
	for i := range history {
		for j := range history[i].Changes {
			history[i].Changes[j].Before = truncateUTF8Prefix(history[i].Changes[j].Before, maxHistoryDiffBytes)
			history[i].Changes[j].After = truncateUTF8Prefix(history[i].Changes[j].After, maxHistoryDiffBytes)
		}
	}
	overview := Overview{Scope: scope, Directory: memory.Directory, Entries: entries, Conflicts: conflicts, History: history}
	if overview.Entries == nil {
		overview.Entries = []Entry{}
	}
	if overview.Conflicts == nil {
		overview.Conflicts = []Conflict{}
	}
	if overview.History == nil {
		overview.History = []JournalEntry{}
	}
	if scope == ScopeProject {
		overview.Slots = ProjectMemorySlots
	}
	return overview, nil
}

// Apply runs one management operation and returns the affected topic when the
// operation leaves one in place.
func (s *Service) Apply(ctx context.Context, op Operation) (*Entry, error) {
	if op.Scope != ScopeProject && op.Scope != ScopeUser {
		return nil, fmt.Errorf("invalid memory scope %q: expected project or user", op.Scope)
	}
	switch op.Action {
	case OperationSave:
		if op.Entry == nil {
			return nil, fmt.Errorf("memory save requires an entry")
		}
		entry := *op.Entry
		entry.Source = SourceUser
		saved, err := s.Upsert(ctx, op.Scope, entry)
		if err != nil {
			return nil, err
		}
		return &saved, nil
	case OperationRemove:
		return nil, s.RemoveAsUser(ctx, op.Scope, op.File)
	case OperationPin:
		entry, err := s.SetPinned(ctx, op.Scope, op.File, op.Pinned)
		if err != nil {
			return nil, err
		}
		return &entry, nil
	case OperationAppliesTo:
		entry, err := s.SetAppliesTo(ctx, op.Scope, op.File, op.AppliesTo)
		if err != nil {
			return nil, err
		}
		return &entry, nil
	case OperationMove:
		entry, err := s.Move(ctx, op.Scope, op.File, op.ToScope)
		if err != nil {
			return nil, err
		}
		return &entry, nil
	case OperationRevert:
		file := strings.TrimSpace(op.File)
		if err := s.Revert(ctx, op.Scope, op.JournalID, file); err != nil {
			return nil, err
		}
		entry, err := s.Get(ctx, op.Scope, file)
		if err != nil {
			return nil, nil //nolint:nilerr // a reverted creation leaves no topic.
		}
		return &entry, nil
	case OperationResolve:
		return nil, s.ResolveConflict(ctx, op.Scope, op.ConflictID, op.Keep)
	default:
		return nil, fmt.Errorf("unsupported memory operation %q", op.Action)
	}
}

// ValidOperation reports whether action names a supported operation.
func ValidOperation(action string) bool {
	return slices.Contains([]string{OperationSave, OperationRemove, OperationPin, OperationAppliesTo, OperationMove, OperationRevert, OperationResolve}, action)
}

// ConflictCount returns the total pending memory conflicts across project and
// user scopes. It never fails so callers can embed it in status snapshots.
func (s *Service) ConflictCount(ctx context.Context) int {
	total := 0
	for _, scope := range []Scope{ScopeProject, ScopeUser} {
		conflicts, err := s.Conflicts(ctx, scope)
		if err == nil {
			total += len(conflicts)
		}
	}
	return total
}

// FormatEditableEntry formats an Entry as markdown with frontmatter suitable
// for editing in $EDITOR.
func FormatEditableEntry(entry Entry, scope Scope) string {
	meta := metadata{
		Name:        entry.Name,
		Description: entry.Description,
		Type:        entry.Type,
		Pinned:      entry.Pinned,
	}
	if scope == ScopeUser && len(entry.AppliesTo) > 0 {
		meta.AppliesTo = normalizeAppliesTo(entry.AppliesTo)
	}
	if meta.Type == "" {
		meta.Type = "feedback"
	}
	return renderMemoryFile(meta, entry.Content)
}

// ParseEditableEntry parses an edited memory markdown buffer back into an
// Entry, validating required frontmatter fields and non-empty content.
func ParseEditableEntry(file string, raw []byte, scope Scope) (Entry, error) {
	meta := parseMetadata(raw)
	body := memoryBody(string(raw))
	if strings.TrimSpace(meta.Name) == "" {
		return Entry{}, fmt.Errorf("frontmatter requires non-empty name")
	}
	if strings.TrimSpace(meta.Description) == "" {
		return Entry{}, fmt.Errorf("frontmatter requires non-empty description")
	}
	if !slices.Contains([]string{"user", "feedback", "project", "reference"}, meta.Type) {
		return Entry{}, fmt.Errorf("frontmatter type must be user, feedback, project, or reference")
	}
	if strings.TrimSpace(body) == "" {
		return Entry{}, fmt.Errorf("memory content cannot be empty")
	}
	entry := Entry{
		File:        file,
		Name:        meta.Name,
		Description: meta.Description,
		Type:        meta.Type,
		Content:     body,
		Source:      SourceUser,
		Pinned:      meta.Pinned,
	}
	if scope == ScopeUser {
		// Always set non-nil slice so clearing applies_to in $EDITOR takes effect.
		if meta.AppliesTo == nil {
			entry.AppliesTo = []string{}
		} else {
			entry.AppliesTo = meta.AppliesTo
		}
	}
	return entry, nil
}
