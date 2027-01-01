package dialog

import (
	"strings"
	"time"

	providerplugins "github.com/example-git/crux/docs/provider-plugins"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/message"
	"github.com/example-git/crux/internal/proto"
	"github.com/example-git/crux/internal/providertemplates"
	managedtask "github.com/example-git/crux/internal/task"
	"github.com/example-git/crux/internal/ui/common"
)

// PreviewSettingsView selects read-only fixtures without issuing editor commands.
func PreviewSettingsView(d Dialog, view string) {
	switch e := d.(type) {
	case *AgentDefinitions:
		switch view {
		case "new":
			e.browsing = false
		case "edit":
			if len(e.files) > 0 {
				e.editor = newSettingsText(e.com, e.files[0].Content)
			}
		}
	case *ProviderStudio:
		switch view {
		case "oauth":
			e.advanced = &studioEditor{spec: &providertemplates.CustomProviderSpec{}}
			e.oauthFields[0].Focus()
		case "advanced":
			data, err := providerplugins.ReadFile("examples/responses-oauth.plugin/manifest.json")
			if err != nil {
				return
			}
			e.advanced = &studioEditor{draft: &providertemplates.StudioDraft{Files: map[string][]byte{"manifest.json": data}}}
			e.advanced.rebuild()
		}
	}
}

// NewPreviewTasks uses the real task dialog with already-loaded fixture data.
func NewPreviewTasks(com *common.Common, tasks []managedtask.View, detail bool) *Tasks {
	d := NewTasksPanel(com)
	// Freeze elapsed time so repeated previews render the same production frame.
	d.now = func() time.Time { return time.Unix(1788690045, 0) }
	d.tasks = tasks
	d.loading = false
	if detail && len(tasks) > 0 {
		d.mode = taskDialogDetail
		d.output = managedtask.OutputResult{Task: tasks[0], Output: tasks[0].FinalOutput, RetrievalStatus: "success"}
		if tasks[0].Type == managedtask.TypeAgent && tasks[0].FinalOutput != "" {
			d.messages = []message.Message{{ID: tasks[0].ID + "-result", Role: message.Assistant, Parts: []message.ContentPart{message.TextContent{Text: tasks[0].FinalOutput}, message.Finish{Reason: message.FinishReasonEndTurn}}}}
		}
		d.panelLines, d.panelMaxWidth = prepareTaskPanelOutput(d.output, d.messages)
		d.terminalFocused = true
	}
	return d
}

// NewPreviewCodebaseIndex loads a status snapshot without dispatching IO commands.
func NewPreviewCodebaseIndex(com *common.Common, status proto.CodebaseIndexStatus) *CodebaseIndex {
	d, _ := NewCodebaseIndex(com)
	d.status = status
	d.enabled = status.Enabled
	d.lastError = status.Error
	d.database.SetValue(status.DatabasePath)
	d.store.SetValue(status.StoreDirectory)
	d.include.SetValue(strings.Join(status.IncludePaths, ", "))
	d.exclude.SetValue(strings.Join(status.ExcludePaths, ", "))
	return d
}

func NewPreviewSettingsPage(com *common.Common, page SettingsPage) Dialog {
	switch page.DialogID {
	case SettingsID:
		return NewSettings(com, page.Tab)
	case ServerConnectionsID:
		return NewPreviewServerConnections(com, page.ServerTab)
	case ProviderStudioID:
		return NewProviderStudio(com, false)
	case InstructionsID:
		return NewInstructions(com)
	case AccountSwitcherID:
		d := NewAccountSwitcher(com)
		d.CompleteRead(d.Generation(), nil, nil)
		return d
	case AgentDefinitionsID:
		d := NewAgentDefinitions(com)
		d.browsing, d.filesLoaded = true, true
		for _, scope := range []string{"project", "user"} {
			d.files = append(d.files, proto.AgentFile{AgentFileEdit: proto.AgentFileEdit{Scope: scope, File: "reviewer.md", Content: "---\nname: reviewer\ndescription: Reviews changes\nmodel: example/code\ntools: [view]\n---\nReview changes for correctness."}, Name: "reviewer", Model: "example/code", Description: "Reviews changes", Overridden: scope == "user"})
		}
		return d
	case ErrorsID:
		return NewErrors(com, nil)
	}
	return nil
}

func NewPreviewWorkspaceSettings(com *common.Common, tab int, status proto.CodebaseIndexStatus) *Settings {
	s := NewWorkspaceSettings(com)
	s.menu.index = NewPreviewCodebaseIndex(com, status)
	s.menu.mcp, _ = NewMCPServers(com)
	s.menu.privacy, _ = NewPathTranslation(com, "fixture-session-0")
	s.menu.privacy.busy = false
	s.menu.privacy.initialized = true
	s.installMenu(menuLoaded{target: s, doc: config.PreviewSettingsMenu(com.Config())})
	s.selectSection(tab)
	return s
}

// NewPreviewInstructionsContent primes the normal renderer with fixture sections.
func NewPreviewInstructionsContent(com *common.Common, sections []InstructionPreviewSection, width int) *InstructionsPreview {
	d := NewInstructionsPreview(com, sections, width)
	d.HandleMsg(d.renderCmd(d.contentWidth(width), true)())
	return d
}
