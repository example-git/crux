package model

import (
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/ui/dialog"
)

type previewModalEntry struct {
	PreviewMenu
	Create func(*Preview) (dialog.Dialog, error)
}

var previewModalRegistry = append(settingsPreviewEntries(), []previewModalEntry{
	{PreviewMenu{"instructions-preview", "Instructions Preview"}, func(p *Preview) (dialog.Dialog, error) {
		return dialog.NewPreviewInstructionsContent(p.ui.com, p.data.Instructions, p.ui.width), nil
	}},
	{PreviewMenu{"commands", "Commands"}, func(p *Preview) (dialog.Dialog, error) {
		return dialog.NewCommands(p.ui.com, p.data.Session.ID, true, true, true, nil, nil)
	}},
	{PreviewMenu{"models", "Models"}, func(p *Preview) (dialog.Dialog, error) { return dialog.NewModels(p.ui.com, false) }},
	{PreviewMenu{"sessions", "Sessions"}, func(p *Preview) (dialog.Dialog, error) { return dialog.NewSessions(p.ui.com, "fixture-session-0") }},
	{PreviewMenu{"tasks", "Background tasks"}, func(p *Preview) (dialog.Dialog, error) {
		return dialog.NewPreviewTasks(p.ui.com, p.data.Tasks, false), nil
	}},
	{PreviewMenu{"task-detail", "Task output detail"}, func(p *Preview) (dialog.Dialog, error) {
		return dialog.NewPreviewTasks(p.ui.com, p.data.Tasks, true), nil
	}},
	{PreviewMenu{"permissions", "Tool permission"}, func(p *Preview) (dialog.Dialog, error) {
		return dialog.NewPermissions(p.ui.com, p.data.Permission), nil
	}},
	{PreviewMenu{"reasoning", "Reasoning effort"}, func(p *Preview) (dialog.Dialog, error) { return dialog.NewReasoning(p.ui.com) }},
	{PreviewMenu{"server-menu", "Remote Server Workspaces"}, func(p *Preview) (dialog.Dialog, error) {
		return dialog.NewPreviewServerMenu(p.ui.com.Styles, false), nil
	}},
	{PreviewMenu{"server-menu-browse", "Remote Server · Browse & Create"}, func(p *Preview) (dialog.Dialog, error) {
		return dialog.NewPreviewServerMenu(p.ui.com.Styles, true), nil
	}},
	{PreviewMenu{"quit", "Quit confirmation"}, func(p *Preview) (dialog.Dialog, error) { return dialog.NewQuit(p.ui.com), nil }},
}...)

var (
	settingsTabGroups  = map[string][]string{}
	settingsCategories = map[string]string{}
)

func settingsPreviewEntries() []previewModalEntry {
	var entries []previewModalEntry
	var global, workspace []string
	for _, page := range dialog.GlobalSettingsPages() {
		id := page.PreviewID
		settingsCategories[id] = page.Category
		global = append(global, id)
		entries = append(entries, previewModalEntry{PreviewMenu{id, "Global Settings · " + page.Category + " · " + page.Title}, func(p *Preview) (dialog.Dialog, error) {
			return dialog.NewPreviewSettingsPage(p.ui.com, page), nil
		}})
	}
	for i, section := range config.PreviewSettingsMenu(nil).Sections {
		id := "workspace-settings-" + section.ID
		settingsCategories[id] = section.Category
		if section.Category == "" {
			settingsCategories[id] = section.Title
		}
		workspace = append(workspace, id)
		entries = append(entries, previewModalEntry{PreviewMenu{id, "Workspace Settings · " + section.Title}, func(p *Preview) (dialog.Dialog, error) {
			return dialog.NewPreviewWorkspaceSettings(p.ui.com, i, p.data.CodebaseIndex), nil
		}})
	}
	for _, group := range [][]string{global, workspace} {
		for _, id := range group {
			settingsTabGroups[id] = group
		}
	}
	return entries
}

func previewModalMenus() []PreviewMenu {
	menus := []PreviewMenu{{"none", "None"}}
	for _, entry := range previewModalRegistry {
		menus = append(menus, entry.PreviewMenu)
	}
	return menus
}

// PreviewRegistry is the single discovery entry point for the embedded demo.
// Fixtures use native components; changing their production rendering is visible
// here on the next binary build. New tools must have a registered fixture (the
// factory coverage test enforces this). Menus use the same registry for controls.
func PreviewRegistry() map[string]any {
	return map[string]any{"provider": "Dummy Provider (local fixture)", "models": PreviewModels, "examples": PreviewExamples(), "modals": PreviewModals, "popovers": PreviewPopovers, "dataEndpoint": "/api/fixture", "renderer": "crux/internal/ui/model.UI.View"}
}
