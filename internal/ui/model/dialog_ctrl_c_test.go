package model

import (
	"context"
	"image"
	"strings"
	"testing"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/csync"
	"github.com/example-git/crux/internal/providerregistry"
	"github.com/example-git/crux/internal/providerregistry/registrytest"
	"github.com/example-git/crux/internal/ui/attachments"
	"github.com/example-git/crux/internal/ui/completions"
	"github.com/example-git/crux/internal/ui/dialog"
	"github.com/stretchr/testify/require"
)

func TestCodebaseIndexShortcutOpensDialog(t *testing.T) {
	for _, landing := range []bool{false, true} {
		ui := newTestUI()
		ui.com.Workspace = &testWorkspace{cfg: &config.Config{}}
		ui.keyMap = DefaultKeyMap()
		ui.dialog = dialog.NewOverlay()
		ui.attachments = attachments.New(nil, attachments.Keymap{})
		if landing {
			ui.state = uiLanding
		}
		ui.textarea.SetValue("keep this draft")
		cmd := ui.handleKeyPressMsg(tuiloop.KeyPressMsg{Code: 'i', Mod: tuiloop.ModCtrl})
		require.NotNil(t, cmd)
		require.True(t, ui.dialog.ContainsDialog(dialog.WorkspaceSettingsID))
		require.Equal(t, "keep this draft", ui.textarea.Value())
		require.Nil(t, ui.openCodebaseIndexDialog())
	}
}

type modelsDialogStub struct{}

type instructionsDialogStub struct{}

type resizePreviewDialogStub struct {
	resizeCount int
}

type clickActionDialogStub struct{}

type instructionRefreshWorkspace struct {
	testWorkspace
	updates int
	state   config.AgentModelState
}

func (w *instructionRefreshWorkspace) UpdateAgentModel(_ context.Context, state config.AgentModelState) error {
	w.updates++
	w.state = state
	return nil
}

func (modelsDialogStub) ID() string {
	return dialog.ModelsID
}

func (modelsDialogStub) HandleMsg(tuiloop.Msg) dialog.Action {
	return nil
}

func (modelsDialogStub) Draw(termbuf.Screen, termbuf.Rectangle) *tuiloop.Cursor {
	return nil
}

func (instructionsDialogStub) ID() string {
	return dialog.InstructionsID
}

func (instructionsDialogStub) HandleMsg(tuiloop.Msg) dialog.Action {
	return nil
}

func (instructionsDialogStub) Draw(termbuf.Screen, termbuf.Rectangle) *tuiloop.Cursor {
	return nil
}

func (*resizePreviewDialogStub) ID() string {
	return dialog.InstructionsPreviewID
}

func (d *resizePreviewDialogStub) HandleMsg(msg tuiloop.Msg) dialog.Action {
	if _, ok := msg.(tuiloop.WindowSizeMsg); ok {
		d.resizeCount++
	}
	return nil
}

func (*resizePreviewDialogStub) Draw(termbuf.Screen, termbuf.Rectangle) *tuiloop.Cursor {
	return nil
}

func (clickActionDialogStub) ID() string {
	return "click-action"
}

func (clickActionDialogStub) HandleMsg(msg tuiloop.Msg) dialog.Action {
	if msg, ok := msg.(tuiloop.MouseClickMsg); ok && msg.Button == termbuf.MouseLeft {
		return dialog.ActionClose{}
	}
	return nil
}

func (clickActionDialogStub) Draw(termbuf.Screen, termbuf.Rectangle) *tuiloop.Cursor {
	return nil
}

func TestDialogMouseClickAppliesReturnedAction(t *testing.T) {
	t.Parallel()

	ui := newTestUI()
	ui.dialog = dialog.NewOverlay(clickActionDialogStub{})

	_, _ = ui.Update(tuiloop.MouseClickMsg(tuiloop.Mouse{Button: termbuf.MouseRight}))
	require.True(t, ui.dialog.HasDialogs())

	_, _ = ui.Update(tuiloop.MouseClickMsg(tuiloop.Mouse{Button: termbuf.MouseLeft}))
	require.False(t, ui.dialog.HasDialogs())
}

func TestInstructionPreviewReceivesWindowResize(t *testing.T) {
	t.Parallel()

	ui := newTestUI()
	preview := &resizePreviewDialogStub{}
	ui.dialog = dialog.NewOverlay(preview)

	_, _ = ui.Update(tuiloop.WindowSizeMsg{Width: 80, Height: 24})

	require.Equal(t, 1, preview.resizeCount)
}

func TestInstructionPreviewTabChangesVisibleFormatThroughUI(t *testing.T) {
	t.Parallel()

	ui := newTestUI()
	ui.attachments = attachments.New(nil, attachments.Keymap{})
	preview := dialog.NewInstructionsPreview(ui.com, []dialog.InstructionPreviewSection{{Content: "# Heading"}}, ui.width)
	ui.dialog = dialog.NewOverlay(preview)
	var runCommand func(tuiloop.Cmd)
	runCommand = func(command tuiloop.Cmd) {
		if command == nil {
			return
		}
		switch message := command().(type) {
		case nil:
		case tuiloop.BatchMsg:
			for _, child := range message {
				runCommand(child)
			}
		default:
			_, next := ui.Update(message)
			runCommand(next)
		}
	}
	runCommand(preview.StartLoading())
	_, command := ui.Update(tuiloop.KeyPressMsg{Code: tuiloop.KeyTab})
	runCommand(command)
	screen := termbuf.NewScreenBuffer(ui.width, ui.height)
	ui.dialog.Draw(screen, image.Rect(0, 0, ui.width, ui.height))
	if output := ansi.Strip(screen.String()); !strings.Contains(output, "Effective Instructions   Text") {
		t.Fatalf("preview did not switch to text mode: %q", output)
	}
}

func TestAsyncInstructionPreviewActionOpensPreview(t *testing.T) {
	t.Parallel()

	ui := newTestUI()
	ui.dialog = dialog.NewOverlay(instructionsDialogStub{})

	_, cmd := ui.Update(dialog.ActionPreviewInstructions{})

	require.NotNil(t, cmd)
	require.True(t, ui.dialog.ContainsDialog(dialog.InstructionsID))
	require.True(t, ui.dialog.ContainsDialog(dialog.InstructionsPreviewID))
	require.Equal(t, dialog.InstructionsPreviewID, ui.dialog.DialogLast().ID())
}

func TestCtrlCCloseDismissesOnboardingDialog(t *testing.T) {
	t.Parallel()

	ui := newTestUI()
	ui.state = uiOnboarding
	ui.dialog = dialog.NewOverlay(modelsDialogStub{})

	ui.handleDialogAction(dialog.ActionClose{Dismiss: true})

	require.False(t, ui.dialog.HasDialogs())
}

func TestCtrlCClosesCompletionsBeforeClearingPrompt(t *testing.T) {
	t.Parallel()

	ui := newTestUI()
	ui.dialog = dialog.NewOverlay()
	ui.keyMap = DefaultKeyMap()
	ui.completions = completions.New(
		ui.com.Styles.Completions.Normal,
		ui.com.Styles.Completions.Focused,
		ui.com.Styles.Completions.Match,
	)
	ui.completionsOpen = true
	ui.completionsQuery = "query"
	ui.textarea.SetValue("@query")

	ui.handleKeyPressMsg(tuiloop.KeyPressMsg{Code: 'c', Mod: tuiloop.ModCtrl})

	require.False(t, ui.completionsOpen)
	require.Empty(t, ui.completionsQuery)
	require.Equal(t, "@query", ui.textarea.Value())
	require.False(t, ui.dialog.HasDialogs())
}

func TestInstructionChangesRebuildActiveAgent(t *testing.T) {
	t.Parallel()

	providerID := "copilot"
	cfg := &config.Config{
		Models: map[config.SelectedModelType]config.SelectedModel{
			config.SelectedModelTypeLarge: {Provider: providerID, Model: "model"},
		},
		Providers: csync.NewMapFrom(map[string]config.ProviderConfig{
			providerID: {
				ID: providerID,
				Owner: &config.ProviderOwnerReference{
					Type:         config.ProviderOwnerCore,
					Construction: providerregistry.ConstructionCopilot,
				},
			},
		}),
	}
	bound := config.NewTestStoreWithRegistrations(cfg, registrytest.Registrations()...).RuntimeSnapshot().Config()
	ui := newTestUI()
	workspace := &instructionRefreshWorkspace{testWorkspace: testWorkspace{cfg: bound}}
	ui.com.Workspace = workspace

	runCmds(ui, ui.handleDialogAction(dialog.ActionInstructionsChanged{}))

	require.Equal(t, 1, workspace.updates)
	require.Equal(t, bound.AgentModelState(), workspace.state)
	require.NoError(t, workspace.state.Validate())
}

func TestRegularCloseKeepsRequiredOnboardingDialog(t *testing.T) {
	t.Parallel()

	ui := newTestUI()
	ui.state = uiOnboarding
	ui.dialog = dialog.NewOverlay(modelsDialogStub{})

	ui.handleDialogAction(dialog.ActionClose{})

	require.True(t, ui.dialog.HasDialogs())
}
