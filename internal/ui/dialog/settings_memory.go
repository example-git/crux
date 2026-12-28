package dialog

import (
	"context"
	"fmt"
	"image"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/termstyle"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/foundation/tuiwidgets/key"
	"github.com/example-git/crux/internal/automemory"
	"github.com/example-git/crux/internal/workspace"
)

type memorySubView int

const (
	memoryViewTopics memorySubView = iota
	memoryViewConflicts
	memoryViewHistory
)

type memoryInputMode int

const (
	memoryInputNone memoryInputMode = iota
	memoryInputFilter
	memoryInputAppliesTo
	memoryInputNewTopic
)

type memoryConfirmKind int

const (
	memoryConfirmNone memoryConfirmKind = iota
	memoryConfirmDelete
	memoryConfirmRevert
)

// ActionSettingsEditMemory instructs the root UI to launch $EDITOR on TempPath
// and send a [MemoryEditorFinishedMsg] back when the editor exits.
type ActionSettingsEditMemory struct {
	TempPath        string
	Scope           automemory.Scope
	File            string
	Original        string
	ConflictID      string
	ConflictScope   automemory.Scope
	ConflictKeepRef string
}

// MemoryEditorFinishedMsg reports the completion of an $EDITOR session started
// by [ActionSettingsEditMemory].
type MemoryEditorFinishedMsg struct {
	Req ActionSettingsEditMemory
	Err error
}

type settingsMemoryLoadedMsg struct {
	userOverview    automemory.Overview
	projectOverview automemory.Overview
	err             error
}

type settingsMemoryTopicLoadedMsg struct {
	scope automemory.Scope
	file  string
	entry automemory.Entry
	err   error
}

type settingsMemoryOpDoneMsg struct {
	status string
	err    error
}

type memoryHistoryRow struct {
	entryID  string
	when     time.Time
	source   string
	session  string
	revertOf string
	change   automemory.JournalChange
}

type memoryTabState struct {
	scope   automemory.Scope
	view    memorySubView
	loading bool
	loaded  bool

	userOverview    automemory.Overview
	projectOverview automemory.Overview
	topicsCache     map[string]automemory.Entry
	topicLoading    map[string]bool

	filter        string
	inputMode     memoryInputMode
	inputScope    automemory.Scope
	inputTarget   string
	confirmKind   memoryConfirmKind
	confirmScope  automemory.Scope
	confirmFile   string
	confirmEntry  string
	confirmPrompt string

	topicCursor    int
	topicScroll    int
	conflictCursor int
	conflictScroll int
	historyCursor  int
	historyScroll  int
	detailScroll   int

	hoveredRow   int
	rowSpans     []toolRowSpan
	scopeSpans   []termbuf.Rectangle
	subViewSpans []termbuf.Rectangle
}

func (s *Settings) initMemoryState() {
	s.mem = memoryTabState{
		scope:        automemory.ScopeUser,
		view:         memoryViewTopics,
		topicsCache:  make(map[string]automemory.Entry),
		topicLoading: make(map[string]bool),
		hoveredRow:   -1,
	}
}

func (s *Settings) memoryManager() workspace.MemoryManager {
	if s.com != nil && s.com.Workspace != nil {
		if mgr, ok := s.com.Workspace.(workspace.MemoryManager); ok && mgr != nil {
			return mgr
		}
		return localMemoryAdapter{svc: automemory.NewService(s.com.Workspace.WorkingDir())}
	}
	return localMemoryAdapter{svc: automemory.NewService("")}
}

type localMemoryAdapter struct {
	svc *automemory.Service
}

func (a localMemoryAdapter) MemoryOverview(ctx context.Context, scope automemory.Scope) (automemory.Overview, error) {
	return a.svc.Overview(ctx, scope)
}

func (a localMemoryAdapter) MemoryTopic(ctx context.Context, scope automemory.Scope, file string) (automemory.Entry, error) {
	return a.svc.Get(ctx, scope, file)
}

func (a localMemoryAdapter) MemoryOperation(ctx context.Context, op automemory.Operation) (*automemory.Entry, error) {
	return a.svc.Apply(ctx, op)
}

func (s *Settings) loadMemoryCmd() tuiloop.Cmd {
	mgr := s.memoryManager()
	return func() tuiloop.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		userOv, userErr := mgr.MemoryOverview(ctx, automemory.ScopeUser)
		projOv, projErr := mgr.MemoryOverview(ctx, automemory.ScopeProject)
		err := userErr
		if err == nil {
			err = projErr
		}
		return settingsMemoryLoadedMsg{
			userOverview:    userOv,
			projectOverview: projOv,
			err:             err,
		}
	}
}

func (s *Settings) loadMemoryTopicCmd(scope automemory.Scope, file string) tuiloop.Cmd {
	if file == "" {
		return nil
	}
	key := memoryTopicCacheKey(scope, file)
	if _, ok := s.mem.topicsCache[key]; ok {
		return nil
	}
	if s.mem.topicLoading[key] {
		return nil
	}
	s.mem.topicLoading[key] = true
	mgr := s.memoryManager()
	return func() tuiloop.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		entry, err := mgr.MemoryTopic(ctx, scope, file)
		return settingsMemoryTopicLoadedMsg{
			scope: scope,
			file:  file,
			entry: entry,
			err:   err,
		}
	}
}

func (s *Settings) runMemoryOpCmd(op automemory.Operation, okStatus string) tuiloop.Cmd {
	mgr := s.memoryManager()
	return func() tuiloop.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := mgr.MemoryOperation(ctx, op)
		return settingsMemoryOpDoneMsg{status: okStatus, err: err}
	}
}

func memoryTopicCacheKey(scope automemory.Scope, file string) string {
	return string(scope) + ":" + file
}

func (s *Settings) activeMemoryOverview() automemory.Overview {
	if s.mem.scope == automemory.ScopeProject {
		return s.mem.projectOverview
	}
	return s.mem.userOverview
}

func (s *Settings) totalMemoryConflicts() int {
	return len(s.mem.userOverview.Conflicts) + len(s.mem.projectOverview.Conflicts)
}

func (s *Settings) filteredMemoryEntries() []automemory.Entry {
	entries := s.activeMemoryOverview().Entries
	q := strings.ToLower(strings.TrimSpace(s.mem.filter))
	if q == "" {
		return entries
	}
	out := make([]automemory.Entry, 0, len(entries))
	for _, e := range entries {
		hay := strings.ToLower(e.File + " " + e.Name + " " + e.Description + " " + e.Type + " " + e.Source + " " + strings.Join(e.AppliesTo, " "))
		if strings.Contains(hay, q) {
			out = append(out, e)
		}
	}
	return out
}

func (s *Settings) memoryHistoryRows() []memoryHistoryRow {
	history := s.activeMemoryOverview().History
	var rows []memoryHistoryRow
	for _, entry := range history {
		for _, ch := range entry.Changes {
			rows = append(rows, memoryHistoryRow{
				entryID:  entry.ID,
				when:     entry.Time,
				source:   entry.Source,
				session:  entry.Session,
				revertOf: entry.RevertOf,
				change:   ch,
			})
		}
	}
	return rows
}

func (s *Settings) conflictForTopic(scope automemory.Scope, file string) *automemory.Conflict {
	refSame := file
	refCross := string(scope) + ":" + file
	check := func(stored automemory.Scope, list []automemory.Conflict) *automemory.Conflict {
		for i := range list {
			c := &list[i]
			for _, f := range c.Files {
				if (stored == scope && f == refSame) || f == refCross {
					return c
				}
			}
		}
		return nil
	}
	if c := check(automemory.ScopeProject, s.mem.projectOverview.Conflicts); c != nil {
		return c
	}
	return check(automemory.ScopeUser, s.mem.userOverview.Conflicts)
}

func (s *Settings) prefetchSelectedMemoryCmd() tuiloop.Cmd {
	switch s.mem.view {
	case memoryViewTopics:
		entries := s.filteredMemoryEntries()
		if len(entries) == 0 || s.mem.topicCursor < 0 || s.mem.topicCursor >= len(entries) {
			return nil
		}
		return s.loadMemoryTopicCmd(s.mem.scope, entries[s.mem.topicCursor].File)
	case memoryViewConflicts:
		conflicts := s.activeMemoryOverview().Conflicts
		if len(conflicts) == 0 || s.mem.conflictCursor < 0 || s.mem.conflictCursor >= len(conflicts) {
			return nil
		}
		c := conflicts[s.mem.conflictCursor]
		var cmds []tuiloop.Cmd
		for _, ref := range c.Files {
			sc, file := splitConflictRef(ref, s.mem.scope)
			if cmd := s.loadMemoryTopicCmd(sc, file); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
		return tuiloop.Batch(cmds...)
	}
	return nil
}

func splitConflictRef(ref string, storedIn automemory.Scope) (automemory.Scope, string) {
	if after, ok := strings.CutPrefix(ref, "user:"); ok {
		return automemory.ScopeUser, after
	}
	if after, ok := strings.CutPrefix(ref, "project:"); ok {
		return automemory.ScopeProject, after
	}
	return storedIn, ref
}

func (s *Settings) clampMemoryCursors() {
	entries := s.filteredMemoryEntries()
	if len(entries) == 0 {
		s.mem.topicCursor = 0
	} else if s.mem.topicCursor >= len(entries) {
		s.mem.topicCursor = len(entries) - 1
	}
	conflicts := s.activeMemoryOverview().Conflicts
	if len(conflicts) == 0 {
		s.mem.conflictCursor = 0
	} else if s.mem.conflictCursor >= len(conflicts) {
		s.mem.conflictCursor = len(conflicts) - 1
	}
	history := s.memoryHistoryRows()
	if len(history) == 0 {
		s.mem.historyCursor = 0
	} else if s.mem.historyCursor >= len(history) {
		s.mem.historyCursor = len(history) - 1
	}
}

func (s *Settings) handleMemoryMsg(msg tuiloop.Msg) (Action, bool) {
	switch m := msg.(type) {
	case settingsMemoryLoadedMsg:
		s.mem.loading = false
		s.mem.loaded = true
		if m.err != nil {
			s.errMsg = m.err.Error()
			return nil, true
		}
		s.mem.userOverview = m.userOverview
		s.mem.projectOverview = m.projectOverview
		clear(s.mem.topicsCache)
		clear(s.mem.topicLoading)
		s.clampMemoryCursors()
		if cmd := s.prefetchSelectedMemoryCmd(); cmd != nil {
			return ActionCmd{Cmd: cmd}, true
		}
		return nil, true
	case settingsMemoryTopicLoadedMsg:
		key := memoryTopicCacheKey(m.scope, m.file)
		delete(s.mem.topicLoading, key)
		if m.err == nil {
			s.mem.topicsCache[key] = m.entry
		}
		return nil, true
	case settingsMemoryOpDoneMsg:
		if m.err != nil {
			s.errMsg = m.err.Error()
			return nil, true
		}
		s.errMsg = ""
		if m.status != "" {
			s.status = m.status
		}
		s.mem.loading = true
		return ActionCmd{Cmd: s.loadMemoryCmd()}, true
	case MemoryEditorFinishedMsg:
		return s.finishMemoryEditor(m), true
	}
	return nil, false
}

func (s *Settings) finishMemoryEditor(msg MemoryEditorFinishedMsg) Action {
	defer os.Remove(msg.Req.TempPath)
	if msg.Err != nil {
		s.errMsg = fmt.Sprintf("Editor exited with error: %v", msg.Err)
		return nil
	}
	raw, err := os.ReadFile(msg.Req.TempPath)
	if err != nil {
		s.errMsg = fmt.Sprintf("Could not read edited memory: %v", err)
		return nil
	}
	if string(raw) == msg.Req.Original && msg.Req.ConflictID == "" {
		s.status = "No changes made to " + msg.Req.File + "."
		return nil
	}
	parsed, err := automemory.ParseEditableEntry(msg.Req.File, raw, msg.Req.Scope)
	if err != nil {
		s.errMsg = fmt.Sprintf("Invalid memory frontmatter/body (not saved): %v", err)
		return nil
	}
	mgr := s.memoryManager()
	req := msg.Req
	return ActionCmd{Cmd: func() tuiloop.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		saved, saveErr := mgr.MemoryOperation(ctx, automemory.Operation{
			Action: automemory.OperationSave,
			Scope:  req.Scope,
			Entry:  &parsed,
		})
		if saveErr != nil {
			return settingsMemoryOpDoneMsg{err: saveErr}
		}
		if req.ConflictID != "" {
			if _, resErr := mgr.MemoryOperation(ctx, automemory.Operation{
				Action:     automemory.OperationResolve,
				Scope:      req.ConflictScope,
				ConflictID: req.ConflictID,
				Keep:       req.ConflictKeepRef,
			}); resErr != nil {
				return settingsMemoryOpDoneMsg{err: resErr}
			}
			return settingsMemoryOpDoneMsg{status: fmt.Sprintf("Merged and resolved conflict into %s.", saved.File)}
		}
		return settingsMemoryOpDoneMsg{status: fmt.Sprintf("Saved %s memory %s.", req.Scope, saved.File)}
	}}
}

func (s *Settings) startMemoryEditor(scope automemory.Scope, entry automemory.Entry, conflictID string, conflictScope automemory.Scope, keepRef string) Action {
	formatted := automemory.FormatEditableEntry(entry, scope)
	tmp, err := os.CreateTemp("", "crux-memory-*.md")
	if err != nil {
		s.errMsg = fmt.Sprintf("Cannot create temp file for editor: %v", err)
		return nil
	}
	path := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(path)
		s.errMsg = err.Error()
		return nil
	}
	if _, err := tmp.WriteString(formatted); err != nil {
		_ = tmp.Close()
		_ = os.Remove(path)
		s.errMsg = err.Error()
		return nil
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(path)
		s.errMsg = err.Error()
		return nil
	}
	return ActionSettingsEditMemory{
		TempPath:        path,
		Scope:           scope,
		File:            entry.File,
		Original:        formatted,
		ConflictID:      conflictID,
		ConflictScope:   conflictScope,
		ConflictKeepRef: keepRef,
	}
}

func (s *Settings) memoryBannerText() string {
	if s.mem.confirmKind != memoryConfirmNone {
		return s.mem.confirmPrompt + "  [y/enter] Yes  [n/esc] Cancel"
	}
	return ""
}

func (s *Settings) memoryCapturingKeys() bool {
	return s.mem.inputMode != memoryInputNone || s.mem.confirmKind != memoryConfirmNone
}

func (s *Settings) handleMemoryKey(press tuiloop.KeyPressMsg) Action {
	if s.mem.confirmKind != memoryConfirmNone {
		return s.handleMemoryConfirmKey(press)
	}
	if s.mem.inputMode != memoryInputNone {
		return s.handleMemoryInputKey(press)
	}

	switch press.String() {
	case "g":
		if s.mem.scope == automemory.ScopeUser {
			s.mem.scope = automemory.ScopeProject
		} else {
			s.mem.scope = automemory.ScopeUser
		}
		s.mem.detailScroll = 0
		s.clampMemoryCursors()
		return s.wrapMemoryPrefetch()
	case "v":
		s.mem.view = (s.mem.view + 1) % 3
		s.mem.detailScroll = 0
		if s.mem.view == memoryViewConflicts && len(s.activeMemoryOverview().Conflicts) == 0 {
			other := automemory.ScopeProject
			if s.mem.scope == automemory.ScopeProject {
				other = automemory.ScopeUser
			}
			if (other == automemory.ScopeProject && len(s.mem.projectOverview.Conflicts) > 0) ||
				(other == automemory.ScopeUser && len(s.mem.userOverview.Conflicts) > 0) {
				s.mem.scope = other
			}
		}
		s.clampMemoryCursors()
		return s.wrapMemoryPrefetch()
	case "r":
		s.mem.loading = true
		return ActionCmd{Cmd: s.loadMemoryCmd()}
	case "[", "pgup":
		s.mem.detailScroll = max(0, s.mem.detailScroll-5)
		return nil
	case "]", "pgdown":
		s.mem.detailScroll += 5
		return nil
	}

	switch s.mem.view {
	case memoryViewTopics:
		return s.handleMemoryTopicsKey(press)
	case memoryViewConflicts:
		return s.handleMemoryConflictsKey(press)
	case memoryViewHistory:
		return s.handleMemoryHistoryKey(press)
	}
	return nil
}

func (s *Settings) wrapMemoryPrefetch() Action {
	if cmd := s.prefetchSelectedMemoryCmd(); cmd != nil {
		return ActionCmd{Cmd: cmd}
	}
	return nil
}

func (s *Settings) handleMemoryConfirmKey(press tuiloop.KeyPressMsg) Action {
	switch strings.ToLower(press.String()) {
	case "y", "enter":
		kind := s.mem.confirmKind
		scope := s.mem.confirmScope
		file := s.mem.confirmFile
		entryID := s.mem.confirmEntry
		s.mem.confirmKind = memoryConfirmNone
		s.mem.confirmPrompt = ""
		switch kind {
		case memoryConfirmDelete:
			return ActionCmd{Cmd: s.runMemoryOpCmd(automemory.Operation{
				Action: automemory.OperationRemove,
				Scope:  scope,
				File:   file,
			}, fmt.Sprintf("Deleted %s memory %s.", scope, file))}
		case memoryConfirmRevert:
			return ActionCmd{Cmd: s.runMemoryOpCmd(automemory.Operation{
				Action:    automemory.OperationRevert,
				Scope:     scope,
				JournalID: entryID,
				File:      file,
			}, fmt.Sprintf("Reverted %s in %s scope.", file, scope))}
		}
	case "n", "esc":
		s.mem.confirmKind = memoryConfirmNone
		s.mem.confirmPrompt = ""
	}
	return nil
}

func (s *Settings) handleMemoryInputKey(press tuiloop.KeyPressMsg) Action {
	mode := s.mem.inputMode
	if key.Matches(press, CloseKey) {
		s.mem.inputMode = memoryInputNone
		s.input.Blur()
		return nil
	}
	if press.String() == "enter" {
		raw := strings.TrimSpace(s.input.Value())
		s.mem.inputMode = memoryInputNone
		s.input.Blur()
		switch mode {
		case memoryInputFilter:
			s.mem.filter = raw
			s.mem.topicCursor = 0
			s.mem.topicScroll = 0
			return s.wrapMemoryPrefetch()
		case memoryInputAppliesTo:
			patterns := parseCSVList(raw)
			if patterns == nil {
				patterns = []string{}
			}
			label := "all workspaces"
			if len(patterns) > 0 {
				label = strings.Join(patterns, ", ")
			}
			return ActionCmd{Cmd: s.runMemoryOpCmd(automemory.Operation{
				Action:    automemory.OperationAppliesTo,
				Scope:     s.mem.inputScope,
				File:      s.mem.inputTarget,
				AppliesTo: patterns,
			}, fmt.Sprintf("Updated applies_to for %s (%s).", s.mem.inputTarget, label))}
		case memoryInputNewTopic:
			if raw == "" {
				return nil
			}
			if !strings.HasSuffix(strings.ToLower(raw), ".md") {
				raw += ".md"
			}
			defaultType := "project"
			if s.mem.scope == automemory.ScopeUser {
				defaultType = "feedback"
			}
			draft := automemory.Entry{
				File:        raw,
				Name:        strings.TrimSuffix(raw, ".md"),
				Description: "Describe when this memory applies",
				Type:        defaultType,
				Content:     "Write the durable guidance here.",
			}
			return s.startMemoryEditor(s.mem.scope, draft, "", "", "")
		}
		return nil
	}
	var cmd tuiloop.Cmd
	s.input, cmd = s.input.Update(press)
	if mode == memoryInputFilter {
		s.mem.filter = strings.TrimSpace(s.input.Value())
		s.mem.topicCursor = 0
		s.mem.topicScroll = 0
	}
	return ActionCmd{Cmd: cmd}
}

func (s *Settings) handleMemoryTopicsKey(press tuiloop.KeyPressMsg) Action {
	entries := s.filteredMemoryEntries()
	switch press.String() {
	case "/":
		s.mem.inputMode = memoryInputFilter
		s.input.Placeholder = "Filter memories by name, type, source, or scope..."
		s.input.SetValue(s.mem.filter)
		s.input.CursorEnd()
		return ActionCmd{Cmd: s.input.Focus()}
	case "n":
		s.mem.inputMode = memoryInputNewTopic
		s.input.Placeholder = "new-topic-slug (letters, numbers, hyphens, underscores)"
		s.input.SetValue("")
		s.input.CursorEnd()
		return ActionCmd{Cmd: s.input.Focus()}
	case "up", "k":
		if len(entries) > 0 {
			s.mem.topicCursor = max(0, s.mem.topicCursor-1)
			s.mem.detailScroll = 0
			return s.wrapMemoryPrefetch()
		}
		return nil
	case "down", "j":
		if len(entries) > 0 {
			s.mem.topicCursor = min(len(entries)-1, s.mem.topicCursor+1)
			s.mem.detailScroll = 0
			return s.wrapMemoryPrefetch()
		}
		return nil
	}
	if len(entries) == 0 || s.mem.topicCursor < 0 || s.mem.topicCursor >= len(entries) {
		return nil
	}
	cur := entries[s.mem.topicCursor]
	switch press.String() {
	case "e", "enter":
		full, ok := s.mem.topicsCache[memoryTopicCacheKey(s.mem.scope, cur.File)]
		if !ok {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			loaded, err := s.memoryManager().MemoryTopic(ctx, s.mem.scope, cur.File)
			cancel()
			if err != nil {
				s.errMsg = err.Error()
				return nil
			}
			full = loaded
		}
		return s.startMemoryEditor(s.mem.scope, full, "", "", "")
	case "p":
		next := !cur.Pinned
		verb := "Pinned"
		if !next {
			verb = "Unpinned"
		}
		return ActionCmd{Cmd: s.runMemoryOpCmd(automemory.Operation{
			Action: automemory.OperationPin,
			Scope:  s.mem.scope,
			File:   cur.File,
			Pinned: next,
		}, fmt.Sprintf("%s %s.", verb, cur.File))}
	case "m":
		dest := automemory.ScopeProject
		if s.mem.scope == automemory.ScopeProject {
			dest = automemory.ScopeUser
		}
		return ActionCmd{Cmd: s.runMemoryOpCmd(automemory.Operation{
			Action:  automemory.OperationMove,
			Scope:   s.mem.scope,
			File:    cur.File,
			ToScope: dest,
		}, fmt.Sprintf("Moved %s from %s to %s scope.", cur.File, s.mem.scope, dest))}
	case "w":
		if s.mem.scope != automemory.ScopeUser {
			s.errMsg = "applies_to is only for user-scope memories (press m to move first)."
			return nil
		}
		s.mem.inputMode = memoryInputAppliesTo
		s.mem.inputScope = automemory.ScopeUser
		s.mem.inputTarget = cur.File
		s.input.Placeholder = "Comma-separated workspace paths or globs (empty = all workspaces)"
		s.input.SetValue(strings.Join(cur.AppliesTo, ", "))
		s.input.CursorEnd()
		return ActionCmd{Cmd: s.input.Focus()}
	case "d":
		s.mem.confirmKind = memoryConfirmDelete
		s.mem.confirmScope = s.mem.scope
		s.mem.confirmFile = cur.File
		s.mem.confirmPrompt = fmt.Sprintf("Delete %s memory %q (%s)?", s.mem.scope, cur.Name, cur.File)
		return nil
	}
	return nil
}

func (s *Settings) handleMemoryConflictsKey(press tuiloop.KeyPressMsg) Action {
	conflicts := s.activeMemoryOverview().Conflicts
	switch press.String() {
	case "up", "k":
		if len(conflicts) > 0 {
			s.mem.conflictCursor = max(0, s.mem.conflictCursor-1)
			s.mem.detailScroll = 0
			return s.wrapMemoryPrefetch()
		}
		return nil
	case "down", "j":
		if len(conflicts) > 0 {
			s.mem.conflictCursor = min(len(conflicts)-1, s.mem.conflictCursor+1)
			s.mem.detailScroll = 0
			return s.wrapMemoryPrefetch()
		}
		return nil
	}
	if len(conflicts) == 0 || s.mem.conflictCursor < 0 || s.mem.conflictCursor >= len(conflicts) {
		return nil
	}
	c := conflicts[s.mem.conflictCursor]
	switch press.String() {
	case "a":
		if len(c.Files) == 0 {
			return nil
		}
		return ActionCmd{Cmd: s.runMemoryOpCmd(automemory.Operation{
			Action:     automemory.OperationResolve,
			Scope:      s.mem.scope,
			ConflictID: c.ID,
			Keep:       c.Files[0],
		}, fmt.Sprintf("Kept %s and resolved conflict.", c.Files[0]))}
	case "b":
		if len(c.Files) < 2 {
			return nil
		}
		return ActionCmd{Cmd: s.runMemoryOpCmd(automemory.Operation{
			Action:     automemory.OperationResolve,
			Scope:      s.mem.scope,
			ConflictID: c.ID,
			Keep:       c.Files[1],
		}, fmt.Sprintf("Kept %s and resolved conflict.", c.Files[1]))}
	case "m":
		if len(c.Files) == 0 {
			return nil
		}
		scopeA, fileA := splitConflictRef(c.Files[0], s.mem.scope)
		entryA := s.fetchMemoryTopicSync(scopeA, fileA)
		var combined strings.Builder
		combined.WriteString(strings.TrimSpace(entryA.Content))
		for _, ref := range c.Files[1:] {
			sc, fl := splitConflictRef(ref, s.mem.scope)
			other := s.fetchMemoryTopicSync(sc, fl)
			fmt.Fprintf(&combined, "\n\n--- Merged from %s (%s) ---\n\n%s", ref, other.Name, strings.TrimSpace(other.Content))
		}
		entryA.Content = combined.String()
		return s.startMemoryEditor(scopeA, entryA, c.ID, s.mem.scope, c.Files[0])
	case "w":
		for _, ref := range c.Files {
			sc, fl := splitConflictRef(ref, s.mem.scope)
			if sc != automemory.ScopeUser {
				continue
			}
			entry := s.fetchMemoryTopicSync(automemory.ScopeUser, fl)
			s.mem.inputMode = memoryInputAppliesTo
			s.mem.inputScope = automemory.ScopeUser
			s.mem.inputTarget = fl
			s.input.Placeholder = "Comma-separated workspace paths or globs (empty = all workspaces)"
			s.input.SetValue(strings.Join(entry.AppliesTo, ", "))
			s.input.CursorEnd()
			return ActionCmd{Cmd: s.input.Focus()}
		}
		s.errMsg = "No user-scope memory in this conflict to narrow with applies_to."
		return nil
	case "x", "d":
		return ActionCmd{Cmd: s.runMemoryOpCmd(automemory.Operation{
			Action:     automemory.OperationResolve,
			Scope:      s.mem.scope,
			ConflictID: c.ID,
		}, "Dismissed conflict record (no files modified).")}
	}
	return nil
}

func (s *Settings) fetchMemoryTopicSync(scope automemory.Scope, file string) automemory.Entry {
	if cached, ok := s.mem.topicsCache[memoryTopicCacheKey(scope, file)]; ok {
		return cached
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	entry, err := s.memoryManager().MemoryTopic(ctx, scope, file)
	if err != nil {
		return automemory.Entry{File: file, Name: file, Description: "Memory", Type: "feedback"}
	}
	s.mem.topicsCache[memoryTopicCacheKey(scope, file)] = entry
	return entry
}

func (s *Settings) handleMemoryHistoryKey(press tuiloop.KeyPressMsg) Action {
	rows := s.memoryHistoryRows()
	switch press.String() {
	case "up", "k":
		if len(rows) > 0 {
			s.mem.historyCursor = max(0, s.mem.historyCursor-1)
			s.mem.detailScroll = 0
		}
		return nil
	case "down", "j":
		if len(rows) > 0 {
			s.mem.historyCursor = min(len(rows)-1, s.mem.historyCursor+1)
			s.mem.detailScroll = 0
		}
		return nil
	case "u", "enter":
		if len(rows) == 0 || s.mem.historyCursor < 0 || s.mem.historyCursor >= len(rows) {
			return nil
		}
		row := rows[s.mem.historyCursor]
		s.mem.confirmKind = memoryConfirmRevert
		s.mem.confirmScope = s.mem.scope
		s.mem.confirmFile = row.change.File
		s.mem.confirmEntry = row.entryID
		s.mem.confirmPrompt = fmt.Sprintf("Revert %s to its state before %s (%s)?", row.change.File, row.when.Local().Format("2006-01-02 15:04"), row.source)
		return nil
	}
	return nil
}

func (s *Settings) handleMemoryWheel(delta int) {
	switch s.mem.view {
	case memoryViewTopics:
		n := len(s.filteredMemoryEntries())
		if n > 0 {
			s.mem.topicCursor = max(0, min(n-1, s.mem.topicCursor+delta))
			s.mem.detailScroll = 0
		}
	case memoryViewConflicts:
		n := len(s.activeMemoryOverview().Conflicts)
		if n > 0 {
			s.mem.conflictCursor = max(0, min(n-1, s.mem.conflictCursor+delta))
			s.mem.detailScroll = 0
		}
	case memoryViewHistory:
		n := len(s.memoryHistoryRows())
		if n > 0 {
			s.mem.historyCursor = max(0, min(n-1, s.mem.historyCursor+delta))
			s.mem.detailScroll = 0
		}
	}
}

func (s *Settings) handleMemoryHover(x, y int) {
	s.mem.hoveredRow = -1
	pt := image.Pt(x, y)
	for _, span := range s.mem.rowSpans {
		if !span.rect.Empty() && pt.In(span.rect) {
			s.mem.hoveredRow = span.rowIdx
			return
		}
	}
}

func (s *Settings) handleMemoryClick(x, y int) Action {
	pt := image.Pt(x, y)
	scopes := []automemory.Scope{automemory.ScopeUser, automemory.ScopeProject}
	for i, r := range s.mem.scopeSpans {
		if !r.Empty() && pt.In(r) && i < len(scopes) {
			s.mem.scope = scopes[i]
			s.mem.detailScroll = 0
			s.clampMemoryCursors()
			return s.wrapMemoryPrefetch()
		}
	}
	views := []memorySubView{memoryViewTopics, memoryViewConflicts, memoryViewHistory}
	for i, r := range s.mem.subViewSpans {
		if !r.Empty() && pt.In(r) && i < len(views) {
			s.mem.view = views[i]
			s.mem.detailScroll = 0
			s.clampMemoryCursors()
			return s.wrapMemoryPrefetch()
		}
	}
	for _, span := range s.mem.rowSpans {
		if !span.rect.Empty() && pt.In(span.rect) {
			switch s.mem.view {
			case memoryViewTopics:
				s.mem.topicCursor = span.rowIdx
			case memoryViewConflicts:
				s.mem.conflictCursor = span.rowIdx
			case memoryViewHistory:
				s.mem.historyCursor = span.rowIdx
			}
			s.mem.detailScroll = 0
			return s.wrapMemoryPrefetch()
		}
	}
	return nil
}

func (s *Settings) memoryPointerAt(x, y int) bool {
	pt := image.Pt(x, y)
	for _, r := range s.mem.scopeSpans {
		if !r.Empty() && pt.In(r) {
			return true
		}
	}
	for _, r := range s.mem.subViewSpans {
		if !r.Empty() && pt.In(r) {
			return true
		}
	}
	for _, span := range s.mem.rowSpans {
		if !span.rect.Empty() && pt.In(span.rect) {
			return true
		}
	}
	return false
}

func (s *Settings) drawMemoryTab(innerWidth, bodyHeight, originX, bodyY int) string {
	t := s.com.Styles
	leftW := innerWidth
	if innerWidth >= 68 {
		leftW = (innerWidth - 3) / 2
	}

	userLabel := fmt.Sprintf("User (%d)", len(s.mem.userOverview.Entries))
	projLabel := fmt.Sprintf("Project (%d/%d)", len(s.mem.projectOverview.Entries), automemory.ProjectMemorySlots)
	activeOv := s.activeMemoryOverview()
	topicsLabel := fmt.Sprintf("Topics (%d)", len(activeOv.Entries))
	conflictsCount := len(activeOv.Conflicts)
	conflictsLabel := fmt.Sprintf("Conflicts (%d)", conflictsCount)
	if total := s.totalMemoryConflicts(); total > conflictsCount {
		conflictsLabel = fmt.Sprintf("Conflicts (%d/%d)", conflictsCount, total)
	}
	historyLabel := fmt.Sprintf("History (%d)", len(s.memoryHistoryRows()))

	pillX := originX
	renderPill := func(label string, active, warn bool) (string, termbuf.Rectangle) {
		var r string
		switch {
		case active:
			r = t.Dialog.SelectedItem.Padding(0, 1).Render(label)
		case warn:
			r = t.Tool.HookDenied.Padding(0, 1).Render(label)
		default:
			r = t.Dialog.SecondaryText.Padding(0, 1).Render(label)
		}
		w := ansi.StringWidth(r)
		rect := image.Rect(pillX, bodyY, min(originX+innerWidth, pillX+w), bodyY+1)
		pillX += w + 1
		return r, rect
	}

	uPill, uRect := renderPill(userLabel, s.mem.scope == automemory.ScopeUser, false)
	pPill, pRect := renderPill(projLabel, s.mem.scope == automemory.ScopeProject, false)
	s.mem.scopeSpans = []termbuf.Rectangle{uRect, pRect}

	pillX += 2
	tPill, tRect := renderPill(topicsLabel, s.mem.view == memoryViewTopics, false)
	cPill, cRect := renderPill(conflictsLabel, s.mem.view == memoryViewConflicts, s.totalMemoryConflicts() > 0)
	hPill, hRect := renderPill(historyLabel, s.mem.view == memoryViewHistory, false)
	s.mem.subViewSpans = []termbuf.Rectangle{tRect, cRect, hRect}

	controlsLine := ansi.Truncate(
		uPill+" "+pPill+" "+t.Dialog.SecondaryText.Padding(0, 0).Render("│")+" "+tPill+" "+cPill+" "+hPill,
		innerWidth, "…",
	)

	var headerParts []string
	headerParts = append(headerParts, controlsLine)
	if s.mem.inputMode != memoryInputNone {
		prefix := "Filter: "
		switch s.mem.inputMode {
		case memoryInputAppliesTo:
			prefix = fmt.Sprintf("Applies to (%s): ", s.mem.inputTarget)
		case memoryInputNewTopic:
			prefix = fmt.Sprintf("New %s topic slug: ", s.mem.scope)
		}
		s.input.SetWidth(max(12, innerWidth-ansi.StringWidth(prefix)-4))
		headerParts = append(headerParts, t.Dialog.TitleText.Render(" "+prefix)+s.input.View())
	} else if s.mem.view == memoryViewTopics && s.mem.filter != "" {
		headerParts = append(headerParts, t.Dialog.SecondaryText.Render(" Filter: "+s.mem.filter+" (/ to edit)"))
	}
	headerParts = append(headerParts, fullScreenDivider(t, innerWidth))
	headerBlock := termstyle.JoinVertical(termstyle.Left, headerParts...)
	headerH := termstyle.Height(headerBlock)
	listH := max(3, bodyHeight-headerH)

	rightW := max(24, innerWidth-leftW-3)
	s.mem.rowSpans = s.mem.rowSpans[:0]

	var leftBody, rightBody string
	if s.mem.loading && !s.mem.loaded {
		leftBody = t.Dialog.SecondaryText.Render(" Loading memories…")
		rightBody = wrapPaneStyle(rightW, t.Dialog.SecondaryText, "Inspecting user and project memory stores…")
	} else {
		switch s.mem.view {
		case memoryViewTopics:
			leftBody, rightBody = s.drawMemoryTopicsView(leftW, rightW, listH, originX, bodyY+headerH)
		case memoryViewConflicts:
			leftBody, rightBody = s.drawMemoryConflictsView(leftW, rightW, listH, originX, bodyY+headerH)
		case memoryViewHistory:
			leftBody, rightBody = s.drawMemoryHistoryView(leftW, rightW, listH, originX, bodyY+headerH)
		}
	}

	twoPane := s.drawTwoPane(innerWidth, listH, leftBody, rightBody)
	return termstyle.JoinVertical(termstyle.Left, headerBlock, twoPane)
}

func (s *Settings) drawMemoryTopicsView(leftW, rightW, listH, originX, listY int) (string, string) {
	t := s.com.Styles
	entries := s.filteredMemoryEntries()
	s.mem.topicScroll = clampScrollForCursor(s.mem.topicScroll, s.mem.topicCursor, listH, len(entries))

	var leftLines []string
	if len(entries) == 0 {
		msg := " No memories in this scope. Press n to create one."
		if s.mem.filter != "" {
			msg = " No memories match filter."
		}
		leftLines = append(leftLines, t.Dialog.SecondaryText.Width(leftW).Render(msg))
	} else {
		end := min(len(entries), s.mem.topicScroll+listH)
		for i := s.mem.topicScroll; i < end; i++ {
			e := entries[i]
			pin := " "
			if e.Pinned {
				pin = "★"
			}
			warn := ""
			if s.conflictForTopic(s.mem.scope, e.File) != nil {
				warn = "⚠ "
			}
			src := memorySourceBadge(e.Source)
			suffix := fmt.Sprintf(" [%s·%s]", e.Type, src)
			if e.Excluded {
				suffix += " (off here)"
			}
			name := e.Name
			if name == "" {
				name = e.File
			}
			line := ansi.Truncate(fmt.Sprintf(" %s %s%s%s", pin, warn, name, suffix), max(6, leftW), "…")
			rowY := listY + (i - s.mem.topicScroll)
			s.mem.rowSpans = append(s.mem.rowSpans, toolRowSpan{rowIdx: i, rect: image.Rect(originX, rowY, originX+leftW, rowY+1)})
			switch i {
			case s.mem.topicCursor:
				leftLines = append(leftLines, t.Dialog.SelectedItem.Width(leftW).Render(line))
			case s.mem.hoveredRow:
				leftLines = append(leftLines, t.Dialog.NormalItem.Underline(true).Width(leftW).Render(line))
			default:
				leftLines = append(leftLines, t.Dialog.NormalItem.Width(leftW).Render(line))
			}
		}
	}

	var rightLines []string
	if len(entries) > 0 && s.mem.topicCursor >= 0 && s.mem.topicCursor < len(entries) {
		cur := entries[s.mem.topicCursor]
		full, hasBody := s.mem.topicsCache[memoryTopicCacheKey(s.mem.scope, cur.File)]
		title := cur.Name
		if title == "" {
			title = cur.File
		}
		rightLines = append(rightLines,
			wrapPaneStyle(rightW, t.Dialog.TitleText, title),
			wrapPaneStyle(rightW, t.Dialog.SecondaryText, fmt.Sprintf("%s:%s", s.mem.scope, cur.File)),
			"",
		)
		metaParts := []string{
			"Type: " + cur.Type,
			"Source: " + memorySourceBadge(cur.Source),
			"Pinned: " + onOff(cur.Pinned),
		}
		if !cur.Updated.IsZero() {
			metaParts = append(metaParts, "Updated: "+cur.Updated.Local().Format("2006-01-02 15:04"))
		}
		rightLines = append(rightLines, wrapPaneStyle(rightW, t.Dialog.SecondaryText, strings.Join(metaParts, " · ")))
		if cur.Session != "" {
			rightLines = append(rightLines, wrapPaneStyle(rightW, t.Dialog.SecondaryText, "Session: "+cur.Session))
		}
		if s.mem.scope == automemory.ScopeUser {
			applies := "all workspaces"
			if len(cur.AppliesTo) > 0 {
				applies = strings.Join(cur.AppliesTo, ", ")
				if cur.Excluded {
					applies += " (not loaded in this workspace)"
				} else {
					applies += " (active in this workspace)"
				}
			}
			rightLines = append(rightLines, wrapPaneStyle(rightW, t.Dialog.SecondaryText, "Applies to: "+applies))
		}
		if c := s.conflictForTopic(s.mem.scope, cur.File); c != nil {
			rightLines = append(rightLines, "", wrapPaneStyle(rightW, t.Tool.HookDenied, "⚠ Pending conflict: "+c.Summary))
		}
		rightLines = append(rightLines,
			"",
			wrapPaneStyle(rightW, t.Dialog.NormalItem, cur.Description),
			fullScreenDivider(t, rightW),
		)
		if hasBody {
			rightLines = append(rightLines, wrapPaneStyle(rightW, t.Dialog.NormalItem, full.Content))
		} else {
			rightLines = append(rightLines, wrapPaneStyle(rightW, t.Dialog.SecondaryText, "Loading body…"))
		}
	} else {
		rightLines = append(rightLines,
			wrapPaneStyle(rightW, t.Dialog.TitleText, "Memory Management"),
			"",
			wrapPaneStyle(rightW, t.Dialog.SecondaryText, "Pinned and user-authored memories are protected from background extraction and dream consolidation."),
		)
	}
	rightLines = append(rightLines,
		"",
		wrapPaneStyle(rightW, t.Dialog.SecondaryText, "Keys: e/enter edit in $EDITOR · p pin · w applies_to · m move scope · d delete · n new · / filter · g scope · v view · [/] scroll"),
	)
	return strings.Join(leftLines, "\n"), s.clipDetailScroll(rightLines, listH)
}

func (s *Settings) drawMemoryConflictsView(leftW, rightW, listH, originX, listY int) (string, string) {
	t := s.com.Styles
	conflicts := s.activeMemoryOverview().Conflicts
	s.mem.conflictScroll = clampScrollForCursor(s.mem.conflictScroll, s.mem.conflictCursor, listH, len(conflicts))

	var leftLines []string
	if len(conflicts) == 0 {
		msg := " No pending conflicts in this scope."
		if s.totalMemoryConflicts() > 0 {
			msg += " Press g to check the other scope."
		}
		leftLines = append(leftLines, t.Dialog.SecondaryText.Width(leftW).Render(msg))
	} else {
		end := min(len(conflicts), s.mem.conflictScroll+listH)
		for i := s.mem.conflictScroll; i < end; i++ {
			c := conflicts[i]
			line := ansi.Truncate(fmt.Sprintf(" ⚠ %s (%s)", strings.Join(c.Files, " vs "), c.Source), max(6, leftW), "…")
			rowY := listY + (i - s.mem.conflictScroll)
			s.mem.rowSpans = append(s.mem.rowSpans, toolRowSpan{rowIdx: i, rect: image.Rect(originX, rowY, originX+leftW, rowY+1)})
			switch i {
			case s.mem.conflictCursor:
				leftLines = append(leftLines, t.Dialog.SelectedItem.Width(leftW).Render(line))
			case s.mem.hoveredRow:
				leftLines = append(leftLines, t.Dialog.NormalItem.Underline(true).Width(leftW).Render(line))
			default:
				leftLines = append(leftLines, t.Dialog.NormalItem.Width(leftW).Render(line))
			}
		}
	}

	var rightLines []string
	if len(conflicts) > 0 && s.mem.conflictCursor >= 0 && s.mem.conflictCursor < len(conflicts) {
		c := conflicts[s.mem.conflictCursor]
		rightLines = append(rightLines,
			wrapPaneStyle(rightW, t.Dialog.TitleText, "Memory Conflict"),
			wrapPaneStyle(rightW, t.Dialog.SecondaryText, fmt.Sprintf("Detected by %s · %s · suggestion: %s", c.Source, c.Created.Local().Format("2006-01-02 15:04"), nonEmptyOr(c.Suggestion, "review"))),
			"",
			wrapPaneStyle(rightW, t.Dialog.NormalItem, c.Summary),
		)
		labels := []string{"A", "B", "C", "D"}
		for idx, ref := range c.Files {
			sc, file := splitConflictRef(ref, s.mem.scope)
			tag := fmt.Sprintf("#%d", idx+1)
			if idx < len(labels) {
				tag = labels[idx]
			}
			rightLines = append(rightLines, "", fullScreenDivider(t, rightW), wrapPaneStyle(rightW, t.Dialog.TitleText, fmt.Sprintf("[%s] %s", tag, ref)))
			if entry, ok := s.mem.topicsCache[memoryTopicCacheKey(sc, file)]; ok {
				rightLines = append(rightLines,
					wrapPaneStyle(rightW, t.Dialog.SecondaryText, fmt.Sprintf("%s · %s · pinned=%s", entry.Name, memorySourceBadge(entry.Source), onOff(entry.Pinned))),
					wrapPaneStyle(rightW, t.Dialog.NormalItem, entry.Content),
				)
			} else {
				rightLines = append(rightLines, wrapPaneStyle(rightW, t.Dialog.SecondaryText, "Loading…"))
			}
		}
	} else {
		rightLines = append(rightLines,
			wrapPaneStyle(rightW, t.Dialog.TitleText, "Conflict Queue"),
			"",
			wrapPaneStyle(rightW, t.Dialog.SecondaryText, "Cross-scope contradictions and background proposals touching pinned or user-authored memories land here instead of silently overwriting your rules."),
		)
	}
	rightLines = append(rightLines,
		"",
		wrapPaneStyle(rightW, t.Dialog.SecondaryText, "Keys: a keep A · b keep B · m merge in $EDITOR · w narrow user applies_to · x dismiss · g scope · v view · [/] scroll"),
	)
	return strings.Join(leftLines, "\n"), s.clipDetailScroll(rightLines, listH)
}

func (s *Settings) drawMemoryHistoryView(leftW, rightW, listH, originX, listY int) (string, string) {
	t := s.com.Styles
	rows := s.memoryHistoryRows()
	s.mem.historyScroll = clampScrollForCursor(s.mem.historyScroll, s.mem.historyCursor, listH, len(rows))

	var leftLines []string
	if len(rows) == 0 {
		leftLines = append(leftLines, t.Dialog.SecondaryText.Width(leftW).Render(" No memory changes recorded yet."))
	} else {
		end := min(len(rows), s.mem.historyScroll+listH)
		for i := s.mem.historyScroll; i < end; i++ {
			r := rows[i]
			action := r.change.Action
			if r.revertOf != "" {
				action = "revert"
			}
			line := ansi.Truncate(fmt.Sprintf(" %s  %-6s %-7s %s", r.when.Local().Format("01-02 15:04"), memorySourceBadge(r.source), action, r.change.File), max(6, leftW), "…")
			rowY := listY + (i - s.mem.historyScroll)
			s.mem.rowSpans = append(s.mem.rowSpans, toolRowSpan{rowIdx: i, rect: image.Rect(originX, rowY, originX+leftW, rowY+1)})
			switch i {
			case s.mem.historyCursor:
				leftLines = append(leftLines, t.Dialog.SelectedItem.Width(leftW).Render(line))
			case s.mem.hoveredRow:
				leftLines = append(leftLines, t.Dialog.NormalItem.Underline(true).Width(leftW).Render(line))
			default:
				leftLines = append(leftLines, t.Dialog.NormalItem.Width(leftW).Render(line))
			}
		}
	}

	var rightLines []string
	if len(rows) > 0 && s.mem.historyCursor >= 0 && s.mem.historyCursor < len(rows) {
		r := rows[s.mem.historyCursor]
		rightLines = append(rightLines,
			wrapPaneStyle(rightW, t.Dialog.TitleText, r.change.File),
			wrapPaneStyle(rightW, t.Dialog.SecondaryText, fmt.Sprintf("%s · source=%s · action=%s", r.when.Local().Format("2006-01-02 15:04:05"), memorySourceBadge(r.source), r.change.Action)),
		)
		if r.session != "" {
			rightLines = append(rightLines, wrapPaneStyle(rightW, t.Dialog.SecondaryText, "Session: "+r.session))
		}
		if r.revertOf != "" {
			rightLines = append(rightLines, wrapPaneStyle(rightW, t.Dialog.SecondaryText, "Revert of: "+r.revertOf))
		}
		rightLines = append(rightLines, "", wrapPaneStyle(rightW, t.Dialog.TitleText, "Before"))
		if r.change.Before == "" {
			rightLines = append(rightLines, wrapPaneStyle(rightW, t.Dialog.SecondaryText, "(did not exist)"))
		} else {
			rightLines = append(rightLines, wrapPaneStyle(rightW, t.Dialog.NormalItem, r.change.Before))
		}
		rightLines = append(rightLines, "", wrapPaneStyle(rightW, t.Dialog.TitleText, "After"))
		if r.change.After == "" {
			rightLines = append(rightLines, wrapPaneStyle(rightW, t.Dialog.SecondaryText, "(deleted)"))
		} else {
			rightLines = append(rightLines, wrapPaneStyle(rightW, t.Dialog.NormalItem, r.change.After))
		}
	} else {
		rightLines = append(rightLines,
			wrapPaneStyle(rightW, t.Dialog.TitleText, "Memory Undo Journal"),
			"",
			wrapPaneStyle(rightW, t.Dialog.SecondaryText, "Every mutation batch (extraction, dream consolidation, agent, or user) is recorded for 30 days so any change can be reverted."),
		)
	}
	rightLines = append(rightLines,
		"",
		wrapPaneStyle(rightW, t.Dialog.SecondaryText, "Keys: u/enter revert selected change · g scope · v view · r refresh · [/] scroll"),
	)
	return strings.Join(leftLines, "\n"), s.clipDetailScroll(rightLines, listH)
}

func (s *Settings) clipDetailScroll(blocks []string, height int) string {
	joined := strings.Join(blocks, "\n")
	lines := strings.Split(joined, "\n")
	maxScroll := max(0, len(lines)-height)
	if s.mem.detailScroll > maxScroll {
		s.mem.detailScroll = maxScroll
	}
	end := min(len(lines), s.mem.detailScroll+height)
	return strings.Join(lines[s.mem.detailScroll:end], "\n")
}

func memorySourceBadge(source string) string {
	switch source {
	case automemory.SourceUser:
		return "you"
	case automemory.SourceExtraction:
		return "extract"
	case automemory.SourceDream:
		return "dream"
	default:
		return "agent"
	}
}

func nonEmptyOr(val, fallback string) string {
	if strings.TrimSpace(val) == "" {
		return fallback
	}
	return val
}
