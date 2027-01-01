package dialog

import (
	"context"
	"fmt"
	"strings"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/foundation/tuiwidgets/textarea"
	"github.com/example-git/crux/internal/proto"
	"github.com/example-git/crux/internal/workspace"
)

var agentFieldHelp = [...]string{
	agentDefinitionFieldName:            "Unique ID: start with a–z, then a–z, 0–9, _ or -.",
	agentDefinitionFieldScope:           "Project overrides a user definition with the same name in this workspace.",
	agentDefinitionFieldDescription:     "Explain what work to delegate to this agent and when to use it.",
	agentDefinitionFieldModel:           "Exact configured provider/model used for each invocation.",
	agentDefinitionFieldTools:           "Comma-separated tool names, none for no tools, or * for all permitted tools.",
	agentDefinitionFieldScript:          "Allow a fixed Python script with declared inputs instead of shell access.",
	agentDefinitionFieldScriptPath:      "Python file. Relative paths start in the definition directory.",
	agentDefinitionFieldScriptTimeout:   "Maximum duration per invocation, e.g. 30s or 2m.",
	agentDefinitionFieldScriptVariables: "JSON object mapping input names to flags, defaults and allowed values.",
	agentDefinitionFieldSave:            "Create a Markdown file in the chosen scope without replacing an existing file.",
}

type agentBrowser struct {
	files                 []proto.AgentFile
	selected              int
	browsing, filesLoaded bool
	editor                *textarea.Model
	instructions, notice  string
}
type agentFilesMsg struct {
	owner           *AgentDefinitions
	files           []proto.AgentFile
	err, refreshErr error
	saved           bool
}

func (d *AgentDefinitions) InitialCmd() tuiloop.Cmd { d.browsing = true; return d.fileCmd(nil) }
func (d *AgentDefinitions) fileCmd(edit *proto.AgentFileEdit) tuiloop.Cmd {
	ws := d.com.Workspace
	manager, ok := ws.(workspace.AgentFileManager)
	if !ok {
		d.lastError = "Agent listing is unavailable in this workspace"
		return nil
	}
	d.busy = true
	d.notice = ""
	d.lastError = ""
	return func() tuiloop.Msg {
		ctx := context.Background()
		files, err := manager.AgentFiles(ctx, proto.AgentFilesRequest{Edit: edit})
		r := agentFilesMsg{owner: d, files: files, err: err, saved: edit != nil && err == nil}
		if r.saved {
			if cfg := ws.Config(); cfg != nil {
				r.refreshErr = ws.UpdateAgentModel(ctx, cfg.AgentModelState())
			}
		}
		return r
	}
}

func (d *AgentDefinitions) finishFiles(r agentFilesMsg) Action {
	if r.owner != d {
		return nil
	}
	d.busy = false
	d.filesLoaded = true
	if r.err != nil {
		d.lastError = r.err.Error()
		return nil
	}
	d.editor = nil
	d.files = r.files
	d.selected = min(d.selected, max(0, len(d.files)-1))
	if r.saved {
		d.notice = "Definition saved"
		if r.refreshErr != nil {
			d.lastError = "Saved; refresh failed: " + r.refreshErr.Error()
		}
	}
	return nil
}

func (d *AgentDefinitions) handleBrowser(msg tuiloop.Msg) Action {
	if d.busy {
		return nil
	}
	key := ""
	if press, ok := msg.(tuiloop.KeyPressMsg); ok {
		key = press.String()
	}
	if d.editor != nil {
		switch key {
		case "esc":
			d.editor = nil
			d.lastError = ""
			return nil
		case "ctrl+s":
			if !d.browsing {
				d.instructions = d.editor.Value()
				d.editor = nil
				return nil
			}
			edit := d.files[d.selected].AgentFileEdit
			edit.Content = d.editor.Value()
			return ActionCmd{Cmd: d.fileCmd(&edit)}
		}
		var cmd tuiloop.Cmd
		*d.editor, cmd = d.editor.Update(msg)
		return ActionCmd{Cmd: cmd}
	}
	switch key {
	case "esc", "alt+esc":
		return ActionClose{}
	case "n":
		d.browsing = false
		d.lastError = ""
		d.notice = ""
		d.filesLoaded = true
		d.setFocus(agentDefinitionFieldName)
	case "r":
		return ActionCmd{Cmd: d.fileCmd(nil)}
	case "up", "down":
		if n := len(d.files); n > 0 {
			step := 1
			if key == "up" {
				step = -1
			}
			d.selected = (d.selected + step + n) % n
		}
	case "enter", "e":
		if len(d.files) > 0 {
			d.lastError = ""
			d.editor = newSettingsText(d.com, d.files[d.selected].Content)
		}
	}
	return nil
}

func (d *AgentDefinitions) drawBrowser(scr termbuf.Screen, area termbuf.Rectangle) *tuiloop.Cursor {
	g := fullScreenGeometry(area)
	w, h := g.innerWidth, g.innerH
	t := d.com.Styles.Dialog
	title := "Agent definitions"
	hint := "↑↓ select · Enter view/edit · N new · R reload"
	var body string
	if d.editor != nil {
		title = "Instructions · Markdown"
		hint = "Ctrl+S apply · Esc cancel"
		if d.browsing {
			f := d.files[d.selected]
			title = f.Scope + " / " + f.File
			hint = "Ctrl+S save · Esc cancel"
		}
		d.editor.SetWidth(max(1, w-2))
		d.editor.SetHeight(max(1, h-7))
		body = d.editor.View()
		help := "Literal instructions passed to the agent."
		if d.browsing {
			lines := strings.Split(d.editor.Value(), "\n")
			if i := d.editor.Line(); i < len(lines) {
				name, _, _ := strings.Cut(strings.TrimSpace(lines[i]), ":")
				if field, ok := map[string]int{"name": 0, "description": 2, "model": 3, "tools": 4, "script": 5, "path": 6, "timeout": 7, "variables": 8}[name]; ok {
					help = agentFieldHelp[field]
				}
			}
		}
		body += "\n" + t.SecondaryText.Width(w-2).Render(help)
	} else if len(d.files) == 0 {
		if !d.busy && d.lastError == "" {
			body = "No agent definitions. Press N to create one."
		}
	} else {
		rows := []string{}
		cap := max(1, h-9)
		start := max(0, d.selected-cap+1)
		for i := start; i < min(len(d.files), start+cap); i++ {
			f := d.files[i]
			state := ""
			if f.Overridden {
				state = " · overridden"
			}
			if f.Problem != "" {
				state += " · invalid"
			}
			line := ansi.Truncate(fmt.Sprintf("%-8s %s%s", f.Scope, f.File, state), w-3, "…")
			if i == d.selected {
				rows = append(rows, t.SelectedItem.Width(w).Render("▸ "+line))
			} else {
				rows = append(rows, t.NormalItem.Render("  "+line))
			}
		}
		f := d.files[d.selected]
		rows = append(rows, "", t.TitleText.Render(ansi.Truncate(f.Name+" · "+f.Model, w, "…")), ansi.Truncate(f.Description, w, "…"))
		if f.Problem != "" {
			rows = append(rows, t.TitleError.Render(ansi.Truncate(f.Problem, w, "…")))
		}
		body = strings.Join(rows, "\n")
	}
	status := d.notice
	if d.busy {
		status = "Loading…"
		if d.editor != nil {
			status = "Saving…"
		}
	} else if d.lastError != "" {
		status = t.TitleError.Render(ansi.Truncate(d.lastError, w, "…"))
	}
	content := strings.Join([]string{t.TitleText.Render(ansi.Truncate(title, w, "…")), t.SecondaryText.Render(ansi.Truncate(hint, w, "…")), status, body}, "\n")
	drawFullScreenView(scr, area, d.com.Styles.Background, g.padX, g.padY, content)
	return nil
}
