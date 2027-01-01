package dialog

import "github.com/example-git/crux/internal/ui/common"

// Keep native editor identity in the overlay so pending authentication reads,
// provider operations and instruction callbacks still reach the same owner.
func settingsEditor(d Dialog) (*common.Common, int) {
	var com *common.Common
	var tab ServerConnectionsTab
	switch e := d.(type) {
	case *ProviderStudio:
		if !e.isOnboarding {
			com = e.com
		}
	case *ServerConnections:
		com, tab = e.com, e.tab
	case *AccountSwitcher:
		com = e.com
	case *Errors:
		com = e.com
	case *Instructions:
		com = e.com
	case *AgentDefinitions:
		com = e.com
	}
	if com != nil {
		for i, p := range globalPages {
			if p.DialogID == d.ID() && p.ServerTab == tab {
				return com, i
			}
		}
	}
	return nil, -1
}

func editorCapturesNavigation(d Dialog) bool {
	switch e := d.(type) {
	case *ServerConnections:
		return e.formMode != scFormNone || e.confirmAction != ""
	case *Instructions:
		return e.editingMetadata
	case *ProviderStudio:
		return e.confirmRemoveActive || e.advanced != nil
	case *AgentDefinitions:
		return e.editor != nil || !e.browsing
	}
	return false
}

func (d *Overlay) CanNavigateSettings() bool {
	front := d.DialogLast()
	if s, ok := front.(*Settings); ok {
		return !s.editing && !s.confirmResetConfig && !s.toolsFiltering && !s.memoryCapturingKeys() && !s.menu.capturing()
	}
	_, i := settingsEditor(front)
	return i >= 0 && !editorCapturesNavigation(front)
}

func (d *Overlay) FocusSettingsSidebar(sidebar bool) {
	if s, ok := d.DialogLast().(*Settings); ok {
		s.nav.sidebar = sidebar
	} else {
		d.nav.sidebar = sidebar
	}
}

func (d *Overlay) SettingsTarget(x, y int) int {
	if s, ok := d.DialogLast().(*Settings); ok {
		return s.nav.hit(x, y)
	}
	if _, i := settingsEditor(d.DialogLast()); i >= 0 {
		return d.nav.hit(x, y)
	}
	return -1
}
