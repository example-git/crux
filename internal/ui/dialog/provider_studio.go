package dialog

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/catalog"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/termstyle"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/foundation/tuiwidgets/help"
	"github.com/example-git/crux/foundation/tuiwidgets/key"
	"github.com/example-git/crux/foundation/tuiwidgets/textinput"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/providerplugin"
	"github.com/example-git/crux/internal/providerregistry"
	"github.com/example-git/crux/internal/providertemplates"
	"github.com/example-git/crux/internal/ui/common"
)

// ProviderStudioID is the dialog identifier for the full-screen Provider Studio.
const ProviderStudioID = "provider_studio"

type studioTab int

const (
	studioTabInstalled studioTab = iota
	studioTabQuickSetup
	studioTabCustomBuilder
	studioTabImportBundle
)

var studioTabLabels = []string{
	"1 Installed",
	"2 Quick Setup",
	"3 Custom Builder",
	"4 Import Bundle",
}

type (
	providerStudioSnapshotMsg struct {
		snapshot providerplugin.Snapshot
		err      error
	}
	providerStudioProbeMsg struct {
		models []string
		err    error
	}
	providerStudioDiagnoseMsg struct {
		source string
		report providerplugin.DiagnosticReport
		err    error
	}
)

type studioInstalledEntry struct {
	providerID    string
	pluginID      string
	name          string
	ownerKind     string // Core, Plugin, Preset, Custom
	disabled      bool
	configured    bool
	modelCount    int
	endpoint      string
	digest        string
	state         string
	isLocalServer bool
	removable     bool
	owner         providerregistry.RegistrationOwner
	ownerSet      bool
}

// ProviderStudio is the unified full-screen onboarding and provider management
// dialog (Installed, Quick Setup, Custom Builder, Import Bundle).
type ProviderStudio struct {
	com          *common.Common
	service      providertemplates.Service
	isOnboarding bool

	tab    studioTab
	busy   bool
	status string
	errMsg string

	// Plugin snapshot from host manager.
	snapshot providerplugin.Snapshot

	// Tab 1: Installed
	installedFilter textinput.Model
	installedAll    []studioInstalledEntry
	installedView   []studioInstalledEntry
	installedCursor int
	installedScroll int

	// Inline 2-choice removal confirmation on Tab 1
	confirmRemoveActive bool
	confirmRemoveTarget studioInstalledEntry
	confirmRemoveChoice int // 0 = Remove bundle, 1 = Purge bundle + config + credentials, 2 = Cancel

	// Tab 2: Quick Setup
	setupFilter textinput.Model
	setupAll    []providertemplates.TemplateEntry
	setupView   []providertemplates.TemplateEntry
	setupCursor int
	setupScroll int

	// Tab 3: Custom Builder
	customField    int // 0..8
	customProtoIdx int
	customAuthKey  bool
	customOAuth    bool
	oauthFields    []textinput.Model
	advanced       *studioEditor
	customName     textinput.Model
	customID       textinput.Model
	customBaseURL  textinput.Model
	customEnvVar   textinput.Model
	customModels   textinput.Model
	customBrand    textinput.Model // "SHORT #RRGGBB" or just "SHORT"

	// Tab 4: Import Bundle
	importField  int // 0=source, 1=ref, 2=inspect, 3=install
	importSource textinput.Model
	importRef    textinput.Model
	importReport *providerplugin.DiagnosticReport

	tabSpans   []termbuf.Rectangle
	hoveredTab int

	help help.Model
	km   struct {
		Tab    key.Binding
		Nav    key.Binding
		Select key.Binding
		Models key.Binding
		Remove key.Binding
		Close  key.Binding
	}
}

var (
	_ Dialog              = (*ProviderStudio)(nil)
	_ FullScreenDialog    = (*ProviderStudio)(nil)
	_ PointerTargetDialog = (*ProviderStudio)(nil)
)

// FullScreen implements [FullScreenDialog].
func (*ProviderStudio) FullScreen() bool { return true }

// PointerAt implements [PointerTargetDialog].
func (s *ProviderStudio) PointerAt(x, y int) bool {
	return hitFullScreenTab(s.tabSpans, x, y) >= 0
}

// NewProviderStudio constructs the unified full-screen Provider Studio dialog.
func NewProviderStudio(com *common.Common, isOnboarding bool) *ProviderStudio {
	return NewProviderStudioWithService(com, isOnboarding, providertemplates.DefaultService())
}

// NewProviderStudioWithService constructs ProviderStudio with an explicit
// bundle service (useful for isolated tests).
func NewProviderStudioWithService(com *common.Common, isOnboarding bool, svc providertemplates.Service) *ProviderStudio {
	t := com.Styles
	makeInput := func(placeholder string) textinput.Model {
		ti := textinput.New()
		ti.SetVirtualCursor(false)
		ti.Placeholder = placeholder
		ti.SetStyles(t.TextInput)
		return ti
	}

	s := &ProviderStudio{
		com:             com,
		service:         svc,
		isOnboarding:    isOnboarding,
		hoveredTab:      -1,
		installedFilter: makeInput("Filter installed providers..."),
		setupFilter:     makeInput("Filter official APIs, local servers, & 26 presets..."),
		setupAll:        providertemplates.All(),
		customAuthKey:   true,
		oauthFields:     []textinput.Model{makeInput("Public client ID"), makeInput("https://…/authorize"), makeInput("https://…/token"), makeInput("Space-separated scopes")},
		customName:      makeInput("e.g. My vLLM Cluster"),
		customID:        makeInput("optional (auto from name)"),
		customBaseURL:   makeInput("https://api.example.com/v1"),
		customEnvVar:    makeInput("optional $MY_API_KEY (openai-compat)"),
		customModels:    makeInput("model-1, model-2"),
		customBrand:     makeInput("SHORT #7FC4FF (optional)"),
		importSource:    makeInput("~/path/to/my.plugin or https://github.com/org/repo.git"),
		importRef:       makeInput("optional git branch, tag, or commit"),
		help:            help.New(),
	}
	s.help.Styles = t.DialogHelpStyles()

	s.km.Tab = key.NewBinding(key.WithKeys("ctrl+left", "ctrl+right", "f6", "shift+f6"), key.WithHelp("F6/⇧F6", "studio tab"))
	s.km.Nav = key.NewBinding(key.WithKeys("up", "down", "ctrl+n", "ctrl+shift+n"), key.WithHelp("↑/↓ ^n/^N", "navigate"))
	s.km.Select = key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "install / auth"))
	s.km.Models = key.NewBinding(key.WithKeys("ctrl+o", "alt+m"), key.WithHelp("ctrl+o", "models"))
	s.km.Remove = key.NewBinding(key.WithKeys("ctrl+x", "delete"), key.WithHelp("ctrl+x", "remove"))
	s.km.Close = CloseKey

	s.refreshInstalled()
	s.applySetupFilter()

	// During first-run onboarding with no non-core providers configured yet,
	// land straight on Quick Setup so new users immediately see templates.
	hasNonCore := false
	for _, item := range s.installedAll {
		if item.ownerKind != "Core" {
			hasNonCore = true
			break
		}
	}
	if isOnboarding && !hasNonCore {
		s.setTab(studioTabQuickSetup)
	} else {
		s.setTab(studioTabInstalled)
	}
	return s
}

// InitialCmd loads the host plugin snapshot off-thread.
func (s *ProviderStudio) InitialCmd() tuiloop.Cmd {
	svc := s.service
	return func() tuiloop.Msg {
		snap, err := svc.Snapshot(context.Background())
		return providerStudioSnapshotMsg{snapshot: snap, err: err}
	}
}

// ID implements [Dialog].
func (*ProviderStudio) ID() string { return ProviderStudioID }

// RefreshFromReload updates studio state after a provider install/removal/reload.
func (s *ProviderStudio) RefreshFromReload(msg ActionProviderStudioReloaded) tuiloop.Cmd {
	s.busy = false
	s.confirmRemoveActive = false
	if msg.Err != nil {
		s.errMsg = msg.Err.Error()
		s.status = ""
	} else {
		s.errMsg = ""
		s.status = msg.Message
		s.advanced = nil
		s.refreshInstalled()
		if msg.ProviderID != "" {
			s.setTab(studioTabInstalled)
			s.installedFilter.SetValue("")
			s.applyInstalledFilter()
			for i, item := range s.installedView {
				if item.providerID == msg.ProviderID {
					s.installedCursor = i
					break
				}
			}
		}
	}
	return s.InitialCmd()
}

func (s *ProviderStudio) setTab(tab studioTab) {
	s.tab = tab
	s.confirmRemoveActive = false
	s.blurAllInputs()
	switch tab {
	case studioTabInstalled:
		s.installedFilter.Focus()
	case studioTabQuickSetup:
		s.setupFilter.Focus()
	case studioTabCustomBuilder:
		s.focusCustomField()
	case studioTabImportBundle:
		s.focusImportField()
	}
}

func (s *ProviderStudio) blurAllInputs() {
	s.installedFilter.Blur()
	s.setupFilter.Blur()
	s.customName.Blur()
	s.customID.Blur()
	s.customBaseURL.Blur()
	s.customEnvVar.Blur()
	s.customModels.Blur()
	s.customBrand.Blur()
	s.importSource.Blur()
	s.importRef.Blur()
}

func (s *ProviderStudio) focusCustomField() {
	s.blurAllInputs()
	switch s.customField {
	case 1:
		s.customName.Focus()
	case 2:
		s.customID.Focus()
	case 3:
		s.customBaseURL.Focus()
	case 5:
		s.customEnvVar.Focus()
	case 6:
		s.customModels.Focus()
	case 7:
		s.customBrand.Focus()
	}
}

func (s *ProviderStudio) focusImportField() {
	s.blurAllInputs()
	switch s.importField {
	case 0:
		s.importSource.Focus()
	case 1:
		s.importRef.Focus()
	}
}

func (s *ProviderStudio) currentConfig() *config.Config {
	if s.com == nil || s.com.Workspace == nil {
		return nil
	}
	return s.com.Config()
}

func (s *ProviderStudio) refreshInstalled() {
	cfg := s.currentConfig()
	var known []catalog.Provider
	if cfg != nil {
		known, _ = config.Providers(cfg)
	}
	knownByID := make(map[string]catalog.Provider, len(known))
	for _, p := range known {
		knownByID[string(p.ID)] = p
	}
	pluginByProvider := make(map[string]providerplugin.Status, len(s.snapshot.Plugins))
	for _, st := range s.snapshot.Plugins {
		if st.ProviderID != "" {
			pluginByProvider[st.ProviderID] = st
		}
	}

	seen := make(map[string]bool)
	var items []studioInstalledEntry

	addEntry := func(id string, pc *config.ProviderConfig, cat *catalog.Provider, st *providerplugin.Status) {
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		name := id
		if pc != nil && pc.Name != "" {
			name = pc.Name
		} else if cat != nil && cat.Name != "" {
			name = cat.Name
		} else if st != nil && st.Name != "" {
			name = st.Name
		}

		var owner providerregistry.RegistrationOwner
		var ownerSet bool
		if cfg != nil {
			owner, ownerSet = cfg.ProviderOwner(id)
		}

		ownerKind := "Custom"
		removable := true
		if id == string(catalog.ProviderCopilot) {
			ownerKind = "Core"
			removable = false
		} else if st != nil {
			if st.PluginType == "provider-preset" {
				ownerKind = "Preset"
			} else {
				ownerKind = "Plugin"
			}
		} else if pc != nil && pc.Owner != nil {
			switch pc.Owner.Type {
			case config.ProviderOwnerCore:
				ownerKind = "Core"
				removable = false
			case config.ProviderOwnerPlugin:
				ownerKind = "Plugin"
			case config.ProviderOwnerPreset:
				ownerKind = "Preset"
			}
		}

		disabled := pc != nil && pc.Disable
		configured := pc != nil && (pc.APIKey != "" || pc.OAuthToken != nil || pc.BaseURL != "" || len(pc.Models) > 0)
		modelCount := 0
		endpoint := ""
		if cat != nil {
			modelCount = len(cat.Models)
			endpoint = cat.APIEndpoint
		}
		if pc != nil {
			if len(pc.Models) > modelCount {
				modelCount = len(pc.Models)
			}
			if pc.BaseURL != "" {
				endpoint = pc.BaseURL
			}
		}

		pluginID := ""
		digest := ""
		state := "active"
		if st != nil {
			pluginID = st.ID
			digest = st.Digest
			state = string(st.State)
		}
		if disabled {
			state = "disabled"
		}

		isLocal := false
		if tmpl, ok := providertemplates.Lookup(id); ok && tmpl.IsLocalServer {
			isLocal = true
		}

		items = append(items, studioInstalledEntry{
			providerID:    id,
			pluginID:      pluginID,
			name:          name,
			ownerKind:     ownerKind,
			disabled:      disabled,
			configured:    configured,
			modelCount:    modelCount,
			endpoint:      endpoint,
			digest:        digest,
			state:         state,
			isLocalServer: isLocal,
			removable:     removable,
			owner:         owner,
			ownerSet:      ownerSet,
		})
	}

	if cfg != nil && cfg.Providers != nil {
		for id, pc := range cfg.Providers.Seq2() {
			if !cfg.IsProviderIntegrationAvailable(id) {
				if st, ok := pluginByProvider[id]; ok {
					pCopy := pc
					stCopy := st
					addEntry(id, &pCopy, nil, &stCopy)
				}
				continue
			}
			pCopy := pc
			var catPtr *catalog.Provider
			if cat, ok := knownByID[id]; ok {
				cCopy := cat
				catPtr = &cCopy
			}
			var stPtr *providerplugin.Status
			if st, ok := pluginByProvider[id]; ok {
				stCopy := st
				stPtr = &stCopy
			}
			addEntry(id, &pCopy, catPtr, stPtr)
		}
	}
	for _, cat := range known {
		id := string(cat.ID)
		cCopy := cat
		var stPtr *providerplugin.Status
		if st, ok := pluginByProvider[id]; ok {
			stCopy := st
			stPtr = &stCopy
		}
		addEntry(id, nil, &cCopy, stPtr)
	}
	for _, st := range s.snapshot.Plugins {
		if st.ProviderID != "" {
			stCopy := st
			addEntry(st.ProviderID, nil, nil, &stCopy)
		}
	}

	slices.SortFunc(items, func(a, b studioInstalledEntry) int {
		return strings.Compare(strings.ToLower(a.name), strings.ToLower(b.name))
	})
	s.installedAll = items
	s.applyInstalledFilter()
}

func (s *ProviderStudio) applyInstalledFilter() {
	q := strings.ToLower(strings.TrimSpace(s.installedFilter.Value()))
	if q == "" {
		s.installedView = slices.Clone(s.installedAll)
	} else {
		var out []studioInstalledEntry
		for _, item := range s.installedAll {
			if strings.Contains(strings.ToLower(item.name), q) ||
				strings.Contains(strings.ToLower(item.providerID), q) ||
				strings.Contains(strings.ToLower(item.ownerKind), q) {
				out = append(out, item)
			}
		}
		s.installedView = out
	}
	if s.installedCursor >= len(s.installedView) {
		s.installedCursor = max(0, len(s.installedView)-1)
	}
}

func (s *ProviderStudio) applySetupFilter() {
	q := strings.ToLower(strings.TrimSpace(s.setupFilter.Value()))
	if q == "" {
		s.setupView = slices.Clone(s.setupAll)
	} else {
		var out []providertemplates.TemplateEntry
		for _, entry := range s.setupAll {
			hay := strings.ToLower(entry.Name + " " + entry.ProviderID + " " + string(entry.Category) + " " + entry.Summary + " " + entry.ProtocolLabel)
			if strings.Contains(hay, q) {
				out = append(out, entry)
			}
		}
		s.setupView = out
	}
	if s.setupCursor >= len(s.setupView) {
		s.setupCursor = max(0, len(s.setupView)-1)
	}
}

func (s *ProviderStudio) isTemplateInstalled(entry providertemplates.TemplateEntry) bool {
	for _, st := range s.snapshot.Plugins {
		if st.ID == entry.PluginID || st.ProviderID == entry.ProviderID {
			return true
		}
	}
	for _, item := range s.installedAll {
		if item.providerID == entry.ProviderID {
			return true
		}
	}
	return false
}

// HandleMsg implements [Dialog].
func (s *ProviderStudio) HandleMsg(msg tuiloop.Msg) Action {
	if result, ok := msg.(studioDraftMsg); ok {
		if result.owner != s {
			return nil
		}
		s.busy = false
		s.status = ""
		if result.err != nil {
			s.errMsg = result.err.Error()
			return nil
		}
		s.advanced = &studioEditor{draft: result.draft}
		s.advanced.rebuild()
		return nil
	}
	if s.advanced != nil {
		return s.handleAdvanced(msg)
	}
	if delta, ok := wheelDeltaLines(msg); ok {
		if !s.confirmRemoveActive {
			step := 1
			if delta < 0 {
				step = -1
			}
			switch s.tab {
			case studioTabInstalled:
				if len(s.installedView) > 0 {
					s.installedCursor = max(0, min(len(s.installedView)-1, s.installedCursor+step))
				}
			case studioTabQuickSetup:
				if len(s.setupView) > 0 {
					s.setupCursor = max(0, min(len(s.setupView)-1, s.setupCursor+step))
				}
			}
		}
		return nil
	}
	switch msg := msg.(type) {
	case providerStudioSnapshotMsg:
		if msg.err != nil {
			s.errMsg = msg.err.Error()
		} else {
			s.snapshot = msg.snapshot
			s.refreshInstalled()
		}
		return nil
	case providerStudioProbeMsg:
		s.busy = false
		if msg.err != nil {
			s.errMsg = "Model probe failed: " + msg.err.Error()
			s.status = ""
		} else {
			s.errMsg = ""
			s.customModels.SetValue(strings.Join(msg.models, ", "))
			s.customModels.CursorEnd()
			s.status = fmt.Sprintf("Discovered %d model(s) from /models", len(msg.models))
		}
		return nil
	case providerStudioDiagnoseMsg:
		s.busy = false
		if msg.err != nil {
			s.errMsg = msg.err.Error()
			s.importReport = nil
		} else {
			r := msg.report
			s.importReport = &r
			if r.Valid {
				s.errMsg = ""
				s.status = fmt.Sprintf("Validated %s (%s) — press Enter on Install to trust digest", r.ID, r.ProviderID)
				s.importField = 3
				s.focusImportField()
			} else {
				s.errMsg = fmt.Sprintf("Validation failed (%d diagnostic(s))", len(r.Diagnostics))
				s.status = ""
			}
		}
		return nil
	case tuiloop.MouseMotionMsg:
		s.hoveredTab = hitFullScreenTab(s.tabSpans, msg.X, msg.Y)
		return nil
	case tuiloop.MouseClickMsg:
		if msg.Button == termbuf.MouseLeft {
			if idx := hitFullScreenTab(s.tabSpans, msg.X, msg.Y); idx >= 0 && idx < len(studioTabLabels) {
				if !s.confirmRemoveActive {
					s.setTab(studioTab(idx))
				}
			}
		}
		return nil
	case tuiloop.KeyPressMsg:
		return s.handleKey(msg)
	}
	return nil
}

func (s *ProviderStudio) handleKey(msg tuiloop.KeyPressMsg) Action {
	if s.confirmRemoveActive {
		return s.handleRemoveConfirmKey(msg)
	}

	k := msg.String()
	if k == "left" || k == "right" {
		switch {
		case s.tab == studioTabInstalled && s.installedFilter.Value() == "",
			s.tab == studioTabQuickSetup && s.setupFilter.Value() == "",
			s.tab == studioTabCustomBuilder && (s.customField == 0 || s.customField == 4 || s.customField == 8),
			s.tab == studioTabImportBundle && s.importSource.Value() == "" && s.importRef.Value() == "":
			k = "ctrl+" + k
		}
	}
	switch k {
	case "esc", "alt+esc":
		return ActionClose{}
	case "ctrl+c":
		return ActionClose{Dismiss: true}
	case "alt+1":
		s.setTab(studioTabInstalled)
		return nil
	case "alt+2":
		s.setTab(studioTabQuickSetup)
		return nil
	case "alt+3":
		s.setTab(studioTabCustomBuilder)
		return nil
	case "alt+4":
		s.setTab(studioTabImportBundle)
		return nil
	case "tab", "ctrl+right", "f6":
		s.setTab(studioTab((int(s.tab) + 1) % len(studioTabLabels)))
		return nil
	case "shift+tab", "ctrl+left", "shift+f6":
		s.setTab(studioTab((int(s.tab) + len(studioTabLabels) - 1) % len(studioTabLabels)))
		return nil
	case "ctrl+o", "alt+m":
		providerID := ""
		if s.tab == studioTabInstalled && s.installedCursor < len(s.installedView) {
			providerID = s.installedView[s.installedCursor].providerID
		}
		return ActionProviderStudioOpenModels{ProviderID: providerID}
	}

	if s.busy {
		return nil
	}

	switch s.tab {
	case studioTabInstalled:
		return s.handleInstalledKey(msg)
	case studioTabQuickSetup:
		return s.handleQuickSetupKey(msg)
	case studioTabCustomBuilder:
		return s.handleCustomBuilderKey(msg)
	case studioTabImportBundle:
		return s.handleImportBundleKey(msg)
	}
	return nil
}

func (s *ProviderStudio) handleRemoveConfirmKey(msg tuiloop.KeyPressMsg) Action {
	switch {
	case msg.String() == "esc" || msg.String() == "alt+esc":
		s.confirmRemoveActive = false
		return nil
	case IsNextItemKey(msg) || msg.String() == "j" || msg.String() == "right":
		s.confirmRemoveChoice = (s.confirmRemoveChoice + 1) % 3
		return nil
	case IsPrevItemKey(msg) || msg.String() == "k" || msg.String() == "left":
		s.confirmRemoveChoice = (s.confirmRemoveChoice + 2) % 3
		return nil
	case msg.String() == "enter":
		if s.confirmRemoveChoice == 2 {
			s.confirmRemoveActive = false
			return nil
		}
		mode := providertemplates.RemoveBundleOnly
		label := "Removed bundle"
		if s.confirmRemoveChoice == 1 {
			mode = providertemplates.RemovePurgeAll
			label = "Purged provider, config, and credentials"
		}
		target := s.confirmRemoveTarget
		s.confirmRemoveActive = false
		s.busy = true
		s.errMsg = ""
		s.status = fmt.Sprintf("Removing %s...", target.name)
		svc := s.service
		ws := s.com.Workspace
		return ActionCmd{Cmd: func() tuiloop.Msg {
			err := svc.RemoveProvider(context.Background(), target.pluginID, target.providerID, target.owner, target.ownerSet, mode, ws)
			return ActionProviderStudioReloaded{
				Message: fmt.Sprintf("%s: %s", label, target.name),
				Err:     err,
			}
		}}
	}
	return nil
}

func (s *ProviderStudio) handleInstalledKey(msg tuiloop.KeyPressMsg) Action {
	switch {
	case IsNextItemKey(msg):
		if len(s.installedView) > 0 {
			s.installedCursor = (s.installedCursor + 1) % len(s.installedView)
		}
		return nil
	case IsPrevItemKey(msg):
		if len(s.installedView) > 0 {
			s.installedCursor = (s.installedCursor + len(s.installedView) - 1) % len(s.installedView)
		}
		return nil
	case msg.String() == "alt+e" && s.installedCursor < len(s.installedView):
		item := s.installedView[s.installedCursor]
		if item.pluginID == "" || item.digest == "" {
			s.errMsg = "This provider has no installed plugin bundle"
			return nil
		}
		return s.loadDraft(item, nil)
	case msg.String() == "enter" || msg.String() == "ctrl+a":
		if s.installedCursor >= len(s.installedView) {
			return nil
		}
		item := s.installedView[s.installedCursor]
		return ActionProviderStudioAuth{
			ProviderID: item.providerID,
			Owner:      item.owner,
			OwnerSet:   item.ownerSet,
		}
	case (msg.String() == " " && s.installedFilter.Value() == "") || msg.String() == "ctrl+e":
		if s.installedCursor >= len(s.installedView) {
			return nil
		}
		item := s.installedView[s.installedCursor]
		if !item.ownerSet || s.com == nil || s.com.Workspace == nil {
			s.errMsg = fmt.Sprintf("Provider owner unavailable for %s", item.name)
			return nil
		}
		if err := s.com.Workspace.SetProviderDisabled(config.ScopeGlobal, item.owner, !item.disabled); err != nil {
			s.errMsg = err.Error()
			return nil
		}
		s.errMsg = ""
		if !item.disabled {
			s.status = "Disabled " + item.name
		} else {
			s.status = "Enabled " + item.name
		}
		s.refreshInstalled()
		return ActionProviderToggled{ProviderID: item.providerID, Disabled: !item.disabled}
	case msg.String() == "ctrl+r":
		if s.installedCursor >= len(s.installedView) {
			return nil
		}
		item := s.installedView[s.installedCursor]
		entry, ok := providertemplates.Lookup(item.providerID)
		if !ok || !entry.IsLocalServer {
			return nil
		}
		return s.installTemplateCmd(entry)
	case msg.String() == "ctrl+x" || msg.String() == "delete":
		if s.installedCursor >= len(s.installedView) {
			return nil
		}
		item := s.installedView[s.installedCursor]
		if !item.removable {
			s.errMsg = fmt.Sprintf("%s is a core provider and cannot be removed (use ctrl+e to disable)", item.name)
			return nil
		}
		s.confirmRemoveActive = true
		s.confirmRemoveTarget = item
		s.confirmRemoveChoice = 0
		s.errMsg = ""
		return nil
	default:
		var cmd tuiloop.Cmd
		s.installedFilter, cmd = s.installedFilter.Update(msg)
		s.applyInstalledFilter()
		return ActionCmd{Cmd: cmd}
	}
}

func (s *ProviderStudio) handleQuickSetupKey(msg tuiloop.KeyPressMsg) Action {
	switch {
	case IsNextItemKey(msg):
		if len(s.setupView) > 0 {
			s.setupCursor = (s.setupCursor + 1) % len(s.setupView)
		}
		return nil
	case IsPrevItemKey(msg):
		if len(s.setupView) > 0 {
			s.setupCursor = (s.setupCursor + len(s.setupView) - 1) % len(s.setupView)
		}
		return nil
	case msg.String() == "enter":
		if s.setupCursor >= len(s.setupView) {
			return nil
		}
		return s.installTemplateCmd(s.setupView[s.setupCursor])
	default:
		var cmd tuiloop.Cmd
		s.setupFilter, cmd = s.setupFilter.Update(msg)
		s.applySetupFilter()
		return ActionCmd{Cmd: cmd}
	}
}

func (s *ProviderStudio) installTemplateCmd(entry providertemplates.TemplateEntry) Action {
	s.busy = true
	s.errMsg = ""
	s.status = fmt.Sprintf("Installing %s...", entry.Name)
	svc := s.service
	ws := s.com.Workspace
	return ActionCmd{Cmd: func() tuiloop.Msg {
		discovered, err := svc.InstallTemplate(context.Background(), entry, ws)
		msg := fmt.Sprintf("Installed %s — press Enter to configure key/login or ctrl+o to choose model", entry.Name)
		if entry.IsLocalServer {
			if discovered > 0 {
				msg = fmt.Sprintf("Installed %s with %d live /v1/models — press ctrl+o to choose model", entry.Name, discovered)
			} else {
				msg = fmt.Sprintf("Installed %s (server offline; used fallback models — press ctrl+r later to probe)", entry.Name)
			}
		}
		return ActionProviderStudioReloaded{
			ProviderID: entry.ProviderID,
			Message:    msg,
			Err:        err,
		}
	}}
}

func (s *ProviderStudio) handleCustomBuilderKey(msg tuiloop.KeyPressMsg) Action {
	const numFields = 9
	protos := providertemplates.CustomProtocols()

	switch {
	case IsNextItemKey(msg):
		s.customField = (s.customField + 1) % numFields
		s.focusCustomField()
		return nil
	case IsPrevItemKey(msg):
		s.customField = (s.customField + numFields - 1) % numFields
		s.focusCustomField()
		return nil
	case msg.String() == "ctrl+r":
		baseURL := strings.TrimSpace(s.customBaseURL.Value())
		s.busy = true
		s.errMsg = ""
		s.status = "Probing /models..."
		return ActionCmd{Cmd: func() tuiloop.Msg {
			models, err := providertemplates.ProbeOpenAICompatModels(context.Background(), baseURL, "")
			if err != nil {
				return providerStudioProbeMsg{err: err}
			}
			ids := make([]string, 0, len(models))
			for _, m := range models {
				ids = append(ids, m.ID)
			}
			return providerStudioProbeMsg{models: ids}
		}}
	case s.customField == 0 && (msg.String() == " " || msg.String() == "space"):
		s.customProtoIdx = (s.customProtoIdx + 1) % len(protos)
		return nil
	case s.customField == 4 && (msg.String() == " " || msg.String() == "space"):
		s.customAuthKey, s.customOAuth = !s.customAuthKey && !s.customOAuth, s.customAuthKey
		return nil
	case msg.String() == "enter" || msg.String() == "alt+a" || msg.String() == "alt+o":
		if msg.String() == "alt+o" {
			s.customAuthKey, s.customOAuth = false, true
		}
		if msg.String() == "enter" && s.customField < numFields-1 {
			s.customField++
			s.focusCustomField()
			return nil
		}
		short, colorHex := parseBrandInput(s.customBrand.Value())
		spec := providertemplates.CustomProviderSpec{
			Protocol:      protos[s.customProtoIdx],
			Name:          s.customName.Value(),
			ProviderID:    s.customID.Value(),
			BaseURL:       s.customBaseURL.Value(),
			RequireAPIKey: s.customAuthKey,
			EnvVar:        s.customEnvVar.Value(),
			ModelIDs:      []string{s.customModels.Value()},
			BrandShort:    short,
			BrandColor:    colorHex,
		}
		if s.customOAuth {
			if spec.Protocol == providertemplates.ProtocolOpenAICompat {
				s.errMsg = "For OAuth choose a full protocol with Space"
				return nil
			}
			s.advanced = &studioEditor{spec: &spec}
			s.oauthFields[0].Focus()
			s.errMsg = ""
			return nil
		}
		if msg.String() == "alt+a" {
			return s.loadDraft(studioInstalledEntry{}, &spec)
		}
		s.busy = true
		s.errMsg = ""
		s.status = "Building and installing custom provider..."
		svc := s.service
		ws := s.com.Workspace
		return ActionCmd{Cmd: func() tuiloop.Msg {
			providerID, err := svc.InstallCustom(context.Background(), spec, ws)
			return ActionProviderStudioReloaded{
				ProviderID: providerID,
				Message:    fmt.Sprintf("Created & installed custom provider %q — press Enter to auth or ctrl+o to pick model", providerID),
				Err:        err,
			}
		}}
	}

	var cmd tuiloop.Cmd
	switch s.customField {
	case 1:
		s.customName, cmd = s.customName.Update(msg)
	case 2:
		s.customID, cmd = s.customID.Update(msg)
	case 3:
		s.customBaseURL, cmd = s.customBaseURL.Update(msg)
	case 5:
		s.customEnvVar, cmd = s.customEnvVar.Update(msg)
	case 6:
		s.customModels, cmd = s.customModels.Update(msg)
	case 7:
		s.customBrand, cmd = s.customBrand.Update(msg)
	}
	return ActionCmd{Cmd: cmd}
}

func parseBrandInput(raw string) (short, colorHex string) {
	for _, part := range strings.Fields(strings.TrimSpace(raw)) {
		if strings.HasPrefix(part, "#") && len(part) == 7 {
			colorHex = part
		} else if short == "" {
			short = part
		}
	}
	return short, colorHex
}

func (s *ProviderStudio) handleImportBundleKey(msg tuiloop.KeyPressMsg) Action {
	const numFields = 4
	switch {
	case IsNextItemKey(msg):
		s.importField = (s.importField + 1) % numFields
		s.focusImportField()
		return nil
	case IsPrevItemKey(msg):
		s.importField = (s.importField + numFields - 1) % numFields
		s.focusImportField()
		return nil
	case msg.String() == "enter":
		source := strings.TrimSpace(s.importSource.Value())
		ref := strings.TrimSpace(s.importRef.Value())
		if s.importField == 0 || s.importField == 1 || s.importField == 2 {
			if strings.HasPrefix(source, "https://") {
				// Remote HTTPS Git sources are installed directly (Manager.Diagnose is local-only).
				s.importField = 3
				s.focusImportField()
				s.status = "HTTPS Git source ready — press Enter on Install to clone, validate, and trust"
				s.errMsg = ""
				return nil
			}
			s.busy = true
			s.errMsg = ""
			s.status = "Inspecting bundle manifest & digest..."
			svc := s.service
			return ActionCmd{Cmd: func() tuiloop.Msg {
				report, err := svc.DiagnoseSource(context.Background(), source)
				return providerStudioDiagnoseMsg{source: source, report: report, err: err}
			}}
		}
		// Field 3: Trust & Install
		expectedDigest := ""
		if s.importReport != nil && s.importReport.Valid {
			expectedDigest = s.importReport.Digest
		}
		s.busy = true
		s.errMsg = ""
		s.status = "Installing and trusting bundle..."
		svc := s.service
		ws := s.com.Workspace
		return ActionCmd{Cmd: func() tuiloop.Msg {
			snap, err := svc.InstallSource(context.Background(), source, ref, expectedDigest, ws)
			providerID := ""
			if err == nil && s.importReport != nil {
				providerID = s.importReport.ProviderID
			} else if err == nil && len(snap.Plugins) > 0 {
				providerID = snap.Plugins[len(snap.Plugins)-1].ProviderID
			}
			return ActionProviderStudioReloaded{
				ProviderID: providerID,
				Message:    "Bundle installed, trusted, and reloaded",
				Err:        err,
			}
		}}
	}

	var cmd tuiloop.Cmd
	switch s.importField {
	case 0:
		prev := s.importSource.Value()
		s.importSource, cmd = s.importSource.Update(msg)
		if s.importSource.Value() != prev {
			s.importReport = nil
		}
	case 1:
		s.importRef, cmd = s.importRef.Update(msg)
	}
	return ActionCmd{Cmd: cmd}
}

// Draw implements [Dialog].
func (s *ProviderStudio) Draw(scr termbuf.Screen, area termbuf.Rectangle) *tuiloop.Cursor {
	t := s.com.Styles
	g := fullScreenGeometry(area)

	titleText := "Provider Studio"
	if s.isOnboarding {
		titleText = "Welcome to Crux · Provider Studio"
	}
	title := common.DialogTitle(t, titleText, g.innerWidth, t.Dialog.TitleGradFromColor, t.Dialog.TitleGradToColor)

	tabY := g.originY + termstyle.Height(title)
	labels := studioTabLabels
	if g.innerWidth < 72 {
		labels = []string{"Installed", "Setup", "Builder", "Import"}
	}
	tabBar, spans := renderFullScreenTabs(t, labels, int(s.tab), s.hoveredTab, g.innerWidth, g.originX, tabY)
	s.tabSpans = spans
	divider := fullScreenDivider(t, g.innerWidth)

	// Optional status / error banner.
	var banner string
	switch {
	case s.errMsg != "":
		banner = t.Tool.HookDenied.Render("Error: ") + t.Dialog.NormalItem.Render(ansi.Truncate(s.errMsg, max(10, g.innerWidth-8), "…"))
	case s.status != "":
		banner = t.Tool.HookOK.Render("● ") + t.Dialog.NormalItem.Render(ansi.Truncate(s.status, max(10, g.innerWidth-3), "…"))
	case s.isOnboarding:
		banner = t.Dialog.SecondaryText.Render(ansi.Truncate("Add an official API, local Ollama/vLLM server, preset, or import your own bundle — then press ctrl+o to choose a model.", g.innerWidth, "…"))
	}

	helpLine := renderDialogHelp(t, &s.help, s, g.innerWidth)
	chromeLines := termstyle.Height(title) + termstyle.Height(tabBar) + termstyle.Height(divider) + termstyle.Height(helpLine) + 1
	if banner != "" {
		chromeLines += termstyle.Height(banner)
	}
	bodyHeight := max(6, g.innerH-chromeLines)

	var body string
	switch s.tab {
	case studioTabInstalled:
		body = s.drawInstalledTab(g.innerWidth, bodyHeight)
	case studioTabQuickSetup:
		body = s.drawQuickSetupTab(g.innerWidth, bodyHeight)
	case studioTabCustomBuilder:
		body = s.drawCustomBuilderTab(g.innerWidth, bodyHeight)
	case studioTabImportBundle:
		body = s.drawImportBundleTab(g.innerWidth, bodyHeight)
	}
	if s.advanced != nil {
		body = s.drawAdvanced(g.innerWidth, bodyHeight)
	}
	bodyBox := termstyle.NewStyle().Width(g.innerWidth).Height(bodyHeight).MaxHeight(bodyHeight).Render(body)

	parts := []string{title, tabBar, divider}
	if banner != "" {
		parts = append(parts, banner)
	}
	parts = append(parts, bodyBox, helpLine)
	content := termstyle.JoinVertical(termstyle.Left, parts...)
	drawFullScreenView(scr, area, t.Background, g.padX, g.padY, content)
	return nil
}

func (s *ProviderStudio) drawTwoPane(innerWidth, bodyHeight int, left, right string) string {
	return renderSettingsPanes(innerWidth, bodyHeight, left, right, s.com.Styles.Dialog.SecondaryText, 1)
}

func (s *ProviderStudio) drawInstalledTab(innerWidth, bodyHeight int) string {
	t := s.com.Styles
	leftW := innerWidth
	if innerWidth >= 68 {
		leftW = (innerWidth - 3) / 2
	}
	s.installedFilter.SetWidth(max(10, dialogInputTextWidth(t, s.installedFilter, leftW)))
	inputLine := t.Dialog.InputPrompt.Render(s.installedFilter.View())

	listRows := max(3, bodyHeight-3)
	s.installedScroll = clampScroll(s.installedCursor, s.installedScroll, listRows, len(s.installedView))
	rows := []string{inputLine}
	if len(s.installedView) == 0 {
		rows = append(rows, t.Dialog.SecondaryText.Render("No installed providers match filter."))
	} else {
		end := min(len(s.installedView), s.installedScroll+listRows)
		for i := s.installedScroll; i < end; i++ {
			item := s.installedView[i]
			mark := "✓"
			if item.disabled {
				mark = "○"
			}
			line := fmt.Sprintf(" %s %-18s [%s]", mark, ansi.Truncate(item.name, 18, "…"), item.ownerKind)
			line = ansi.Truncate(line, max(4, leftW), "…")
			if i == s.installedCursor {
				rows = append(rows, t.Dialog.SelectedItem.Width(leftW).Render(line))
			} else {
				rows = append(rows, t.Dialog.NormalItem.Width(leftW).Render(line))
			}
		}
	}
	left := strings.Join(rows, "\n")

	if s.confirmRemoveActive {
		right := s.drawRemoveConfirmPane(max(24, innerWidth-leftW-3))
		return s.drawTwoPane(innerWidth, bodyHeight, left, right)
	}

	var rightLines []string
	if s.installedCursor < len(s.installedView) {
		item := s.installedView[s.installedCursor]
		rightLines = append(rightLines,
			t.Dialog.TitleText.Render(item.name),
			t.Dialog.SecondaryText.Render("ID: ")+t.Dialog.NormalItem.Render(item.providerID),
			t.Dialog.SecondaryText.Render("Type: ")+t.Dialog.NormalItem.Render(item.ownerKind+" · "+item.state),
			t.Dialog.SecondaryText.Render("Models: ")+t.Dialog.NormalItem.Render(fmt.Sprintf("%d", item.modelCount)),
		)
		if item.endpoint != "" {
			rightLines = append(rightLines, t.Dialog.SecondaryText.Render("Endpoint: ")+t.Dialog.NormalItem.Render(item.endpoint))
		}
		if item.pluginID != "" {
			rightLines = append(rightLines, t.Dialog.SecondaryText.Render("Plugin: ")+t.Dialog.NormalItem.Render(item.pluginID))
		}
		if len(item.digest) >= 12 {
			rightLines = append(rightLines, t.Dialog.SecondaryText.Render("Digest: ")+t.Dialog.NormalItem.Render(item.digest[:12]+"…"))
		}
		rightLines = append(rightLines, "",
			t.Dialog.TitleText.Render("Actions"),
			t.Dialog.SecondaryText.Render("  enter / ctrl+a  Authenticate / Manage Key or OAuth"),
			t.Dialog.SecondaryText.Render("  ctrl+o          Select Model"),
			t.Dialog.SecondaryText.Render("  ctrl+e          Enable / Disable"),
		)
		if item.isLocalServer {
			rightLines = append(rightLines, t.Dialog.SecondaryText.Render("  ctrl+r          Refresh /v1/models"))
		}
		if item.removable {
			rightLines = append(rightLines, t.Dialog.SecondaryText.Render("  ctrl+x          Remove or Purge provider"))
		}
	} else {
		rightLines = append(rightLines, t.Dialog.SecondaryText.Render("Switch to Quick Setup (Tab) to add a provider."))
	}
	return s.drawTwoPane(innerWidth, bodyHeight, left, strings.Join(rightLines, "\n"))
}

func (s *ProviderStudio) drawRemoveConfirmPane(width int) string {
	t := s.com.Styles
	options := []struct {
		title string
		desc  string
	}{
		{"Remove bundle only", "Uninstalls plugin bundle; keeps saved config & credentials recoverable."},
		{"Purge bundle + config + credentials", "Uninstalls bundle AND deletes providers.<id> config & saved keys/accounts."},
		{"Cancel", "Keep provider unchanged."},
	}
	lines := []string{
		t.Tool.HookDenied.Render("Remove " + s.confirmRemoveTarget.name + "?"),
		t.Dialog.SecondaryText.Render("Provider ID: " + s.confirmRemoveTarget.providerID),
		"",
	}
	for i, opt := range options {
		prefix := "  "
		style := t.Dialog.NormalItem
		if i == s.confirmRemoveChoice {
			prefix = "▸ "
			style = t.Dialog.SelectedItem
		}
		lines = append(lines,
			style.Render(ansi.Truncate(prefix+opt.title, max(10, width-2), "…")),
			t.Dialog.SecondaryText.Render("  "+ansi.Truncate(opt.desc, max(10, width-4), "…")),
		)
	}
	lines = append(lines, "", t.Dialog.SecondaryText.Render("↑/↓ choose · enter confirm · esc cancel"))
	return strings.Join(lines, "\n")
}

func (s *ProviderStudio) drawQuickSetupTab(innerWidth, bodyHeight int) string {
	t := s.com.Styles
	leftW := innerWidth
	if innerWidth >= 68 {
		leftW = (innerWidth - 3) / 2
	}
	s.setupFilter.SetWidth(max(10, dialogInputTextWidth(t, s.setupFilter, leftW)))
	inputLine := t.Dialog.InputPrompt.Render(s.setupFilter.View())

	listRows := max(3, bodyHeight-3)
	s.setupScroll = clampScroll(s.setupCursor, s.setupScroll, listRows, len(s.setupView))
	rows := []string{inputLine}
	if len(s.setupView) == 0 {
		rows = append(rows, t.Dialog.SecondaryText.Render("No templates match filter."))
	} else {
		end := min(len(s.setupView), s.setupScroll+listRows)
		for i := s.setupScroll; i < end; i++ {
			entry := s.setupView[i]
			badge := ""
			if s.isTemplateInstalled(entry) {
				badge = " [✓]"
			}
			tag := "API"
			switch entry.Category {
			case providertemplates.CategoryLocalServer:
				tag = "LOC"
			case providertemplates.CategoryCloudPreset:
				tag = "PRE"
			}
			line := fmt.Sprintf(" [%s] %s%s", tag, entry.Name, badge)
			line = ansi.Truncate(line, max(4, leftW), "…")
			if i == s.setupCursor {
				rows = append(rows, t.Dialog.SelectedItem.Width(leftW).Render(line))
			} else {
				rows = append(rows, t.Dialog.NormalItem.Width(leftW).Render(line))
			}
		}
	}
	left := strings.Join(rows, "\n")

	var rightLines []string
	if s.setupCursor < len(s.setupView) {
		entry := s.setupView[s.setupCursor]
		rightLines = append(rightLines,
			t.Dialog.TitleText.Render(entry.Name),
			t.Dialog.SecondaryText.Render(string(entry.Category)),
			"",
			t.Dialog.NormalItem.Render(entry.Summary),
			"",
			t.Dialog.SecondaryText.Render("Protocol: ")+t.Dialog.NormalItem.Render(entry.ProtocolLabel),
			t.Dialog.SecondaryText.Render("Endpoint: ")+t.Dialog.NormalItem.Render(entry.Endpoint),
			t.Dialog.SecondaryText.Render("Auth:     ")+t.Dialog.NormalItem.Render(entry.AuthHint),
			t.Dialog.SecondaryText.Render("Models:   ")+t.Dialog.NormalItem.Render(fmt.Sprintf("%d (%s)", entry.ModelCount, strings.Join(entry.DefaultModels, ", "))),
			"",
		)
		if s.isTemplateInstalled(entry) {
			rightLines = append(rightLines, t.Tool.HookOK.Render("✓ Installed — Enter to reinstall/refresh"))
		} else {
			rightLines = append(rightLines, t.Tool.SummaryHint.Render("Press Enter to install, trust, and activate live"))
		}
	}
	return s.drawTwoPane(innerWidth, bodyHeight, left, strings.Join(rightLines, "\n"))
}

func (s *ProviderStudio) drawCustomBuilderTab(innerWidth, bodyHeight int) string {
	t := s.com.Styles
	protos := providertemplates.CustomProtocols()
	inputW := max(16, min(64, innerWidth-24))
	s.customName.SetWidth(inputW)
	s.customID.SetWidth(inputW)
	s.customBaseURL.SetWidth(inputW)
	s.customEnvVar.SetWidth(inputW)
	s.customModels.SetWidth(inputW)
	s.customBrand.SetWidth(inputW)

	authLabel := "API Key / Bearer"
	if s.customOAuth {
		authLabel = "OAuth 2.0 / PKCE"
	} else if !s.customAuthKey {
		authLabel = "None (Localhost)"
	}

	renderRow := func(idx int, label, value string) string {
		prefix := "  "
		lblStyle := t.Dialog.SecondaryText
		if s.customField == idx {
			prefix = "▸ "
			lblStyle = t.Dialog.TitleText
		}
		return lblStyle.Render(fmt.Sprintf("%s%-14s", prefix, label)) + " " + value
	}

	btn := "[ Create & Install Provider ]"
	if s.customOAuth {
		btn = "[ Configure OAuth → ]"
	}
	if s.customField == 8 {
		btn = t.Dialog.SelectedItem.Padding(0, 1).Render(btn)
	} else {
		btn = t.Dialog.NormalItem.Padding(0, 1).Render(btn)
	}

	lines := []string{
		t.Dialog.TitleText.Render("Create a Custom Declarative Provider Bundle"),
		t.Dialog.SecondaryText.Render("Space change · Alt+O OAuth · Alt+A advanced · Ctrl+R probe"),
		"",
		renderRow(0, "Protocol:", t.Dialog.NormalItem.Render(string(protos[s.customProtoIdx]))),
		renderRow(1, "Display Name:", s.customName.View()),
		renderRow(2, "Provider ID:", s.customID.View()),
		renderRow(3, "Base URL:", s.customBaseURL.View()),
		renderRow(4, "Auth Mode:", t.Dialog.NormalItem.Render(authLabel)),
		renderRow(5, "Env Var:", s.customEnvVar.View()),
		renderRow(6, "Models:", s.customModels.View()),
		renderRow(7, "Brand/Color:", s.customBrand.View()),
		"",
		"  " + btn,
	}
	return termstyle.NewStyle().Width(innerWidth).MaxHeight(bodyHeight).Render(strings.Join(lines, "\n"))
}

func (s *ProviderStudio) drawImportBundleTab(innerWidth, bodyHeight int) string {
	t := s.com.Styles
	leftW := innerWidth
	if innerWidth >= 68 {
		leftW = (innerWidth - 3) / 2
	}
	inputW := max(14, leftW-14)
	s.importSource.SetWidth(inputW)
	s.importRef.SetWidth(inputW)

	row := func(idx int, label, value string) string {
		prefix := "  "
		st := t.Dialog.SecondaryText
		if s.importField == idx {
			prefix = "▸ "
			st = t.Dialog.TitleText
		}
		return st.Render(fmt.Sprintf("%s%-9s", prefix, label)) + " " + value
	}
	btn := func(idx int, label string) string {
		if s.importField == idx {
			return "  " + t.Dialog.SelectedItem.Padding(0, 1).Render(label)
		}
		return "  " + t.Dialog.NormalItem.Padding(0, 1).Render(label)
	}

	leftLines := []string{
		t.Dialog.TitleText.Render("Import External Plugin Bundle"),
		t.Dialog.SecondaryText.Render("Supports local folders or HTTPS Git repos (including private OAuth bundles)."),
		"",
		row(0, "Source:", s.importSource.View()),
		row(1, "Git Ref:", s.importRef.View()),
		"",
		btn(2, "[ Inspect & Diagnose ]"),
		btn(3, "[ Trust Exact Digest & Install ]"),
	}

	var rightLines []string
	if s.importReport != nil {
		r := s.importReport
		statusStr := t.Tool.HookOK.Render("VALID")
		if !r.Valid {
			statusStr = t.Tool.HookDenied.Render("INVALID")
		}
		rightLines = append(rightLines,
			t.Dialog.TitleText.Render("Bundle Inspection · ")+statusStr,
			t.Dialog.SecondaryText.Render("Plugin ID: ")+t.Dialog.NormalItem.Render(r.ID),
			t.Dialog.SecondaryText.Render("Provider:  ")+t.Dialog.NormalItem.Render(r.ProviderID),
			t.Dialog.SecondaryText.Render("Version:   ")+t.Dialog.NormalItem.Render(r.Version),
			t.Dialog.SecondaryText.Render("Type:      ")+t.Dialog.NormalItem.Render(r.PluginType),
		)
		if len(r.Digest) >= 16 {
			rightLines = append(rightLines, t.Dialog.SecondaryText.Render("SHA-256:   ")+t.Dialog.NormalItem.Render(r.Digest[:16]+"…"))
		}
		for _, diag := range r.Diagnostics {
			rightLines = append(rightLines, t.Tool.HookDenied.Render("• "+diag.Code+": ")+t.Dialog.NormalItem.Render(diag.Message))
		}
	} else {
		rightLines = append(rightLines,
			t.Dialog.TitleText.Render("How Bundle Import Works"),
			t.Dialog.SecondaryText.Render("1. Enter a local .plugin directory or HTTPS Git URL."),
			t.Dialog.SecondaryText.Render("2. Run Inspect & Diagnose to review manifest & SHA-256."),
			t.Dialog.SecondaryText.Render("3. Press Trust Exact Digest & Install to activate live."),
		)
	}
	return s.drawTwoPane(innerWidth, bodyHeight, strings.Join(leftLines, "\n"), strings.Join(rightLines, "\n"))
}

func clampScroll(cursor, scroll, visible, total int) int {
	if visible <= 0 || total <= visible {
		return 0
	}
	if cursor < scroll {
		scroll = cursor
	}
	if cursor >= scroll+visible {
		scroll = cursor - visible + 1
	}
	if scroll > total-visible {
		scroll = total - visible
	}
	return max(0, scroll)
}

// ShortHelp implements [help.KeyMap].
func (s *ProviderStudio) ShortHelp() []key.Binding {
	if s.advanced != nil {
		return []key.Binding{s.km.Close}
	}
	if s.tab == studioTabInstalled {
		return []key.Binding{s.km.Tab, key.NewBinding(key.WithKeys("alt+e"), key.WithHelp("alt+e", "edit")), s.km.Nav, s.km.Select, s.km.Models, s.km.Remove, s.km.Close}
	}
	return []key.Binding{s.km.Tab, s.km.Nav, s.km.Select, s.km.Models, s.km.Close}
}

// FullHelp implements [help.KeyMap].
func (s *ProviderStudio) FullHelp() [][]key.Binding {
	return [][]key.Binding{s.ShortHelp()}
}
