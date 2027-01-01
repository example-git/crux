package dialog

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/foundation/tuiwidgets/textarea"
	"github.com/example-git/crux/internal/providerplugin/manifest"
	"github.com/example-git/crux/internal/providertemplates"
	"github.com/example-git/crux/internal/ui/common"
)

type studioDraftMsg struct {
	owner *ProviderStudio
	draft *providertemplates.StudioDraft
	err   error
}
type studioEditor struct {
	spec    *providertemplates.CustomProviderSpec
	draft   *providertemplates.StudioDraft
	rows    []string
	index   int
	text    *textarea.Model
	confirm bool
	path    []studioLevel
}

func newSettingsText(com *common.Common, value string) *textarea.Model {
	a := textarea.New()
	a.SetStyles(com.Styles.Editor.Textarea)
	a.MaxHeight = 0
	a.MaxWidth = 0
	a.ShowLineNumbers = false
	a.Prompt = ""
	a.SetVirtualCursor(true)
	a.SetValue(value)
	a.MoveToBegin()
	a.Focus()
	return &a
}

func (s *ProviderStudio) loadDraft(item studioInstalledEntry, spec *providertemplates.CustomProviderSpec) Action {
	s.busy = true
	s.errMsg = ""
	s.status = "Opening draft…"
	svc := s.service
	return ActionCmd{Cmd: func() tuiloop.Msg {
		r := studioDraftMsg{owner: s}
		if spec != nil {
			r.draft, r.err = providertemplates.NewStudioDraft(*spec)
		} else {
			r.draft, r.err = svc.EditDraft(context.Background(), item.pluginID, item.providerID, item.digest)
		}
		return r
	}}
}

func (e *studioEditor) rebuild() {
	var root map[string]json.RawMessage
	if json.Unmarshal(e.draft.Files["manifest.json"], &root) != nil {
		return
	}
	e.rows = []string{"version"}
	if root["preset"] != nil {
		e.rows = append(e.rows, "preset")
	} else {
		e.rows = append(e.rows, "provider", "models", "configuration")
		typ := reflect.TypeOf(manifest.Capabilities{})
		for i := range typ.NumField() {
			name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
			e.rows = append(e.rows, "capabilities."+name)
		}
	}
	files := []string{}
	for name := range e.draft.Files {
		files = append(files, name)
	}
	slices.Sort(files)
	for _, name := range files {
		e.rows = append(e.rows, "file: "+name)
	}
	e.index = min(e.index, len(e.rows)-1)
}

func (e *studioEditor) section(edit *string) (string, error) {
	name := e.rows[e.index]
	files := e.draft.Files
	if file, ok := strings.CutPrefix(name, "file: "); ok {
		if edit != nil {
			if file == "manifest.json" {
				var obj map[string]json.RawMessage
				if err := json.Unmarshal([]byte(*edit), &obj); err != nil {
					return "", err
				}
				if obj == nil {
					return "", fmt.Errorf("expected a manifest object")
				}
			}
			files[file] = []byte(*edit)
			e.rebuild()
		}
		return string(files[file]), nil
	}
	var root, fields map[string]json.RawMessage
	if err := json.Unmarshal(files["manifest.json"], &root); err != nil {
		return "", err
	}
	fields = root
	key, nested := strings.CutPrefix(name, "capabilities.")
	if nested {
		fields = nil
		if err := json.Unmarshal(root["capabilities"], &fields); err != nil {
			return "", err
		}
		if fields == nil {
			return "", fmt.Errorf("expected capabilities object")
		}
	}
	if edit == nil {
		if fields[key] == nil {
			return "", nil
		}
		var out bytes.Buffer
		err := json.Indent(&out, fields[key], "", "  ")
		return out.String(), err
	}
	if strings.TrimSpace(*edit) == "" {
		delete(fields, key)
	} else {
		fields[key] = json.RawMessage(*edit)
	}
	if nested {
		raw, err := json.Marshal(fields)
		if err != nil {
			return "", err
		}
		root["capabilities"] = raw
	}
	data, err := json.MarshalIndent(root, "", "  ")
	if err == nil {
		files["manifest.json"] = append(data, '\n')
	}
	return "", err
}

func (s *ProviderStudio) handleAdvanced(msg tuiloop.Msg) Action {
	e := s.advanced
	if s.busy {
		return nil
	}
	press, isKey := msg.(tuiloop.KeyPressMsg)
	k := ""
	if isKey {
		k = press.String()
		s.errMsg = ""
	}
	if e.confirm {
		if k == "esc" {
			e.confirm = false
		}
		if k != "enter" {
			return nil
		}
		s.busy = true
		e.confirm = false
		svc, ws, d := s.service, s.com.Workspace, e.draft
		return ActionCmd{Cmd: func() tuiloop.Msg {
			id, err := svc.PublishDraft(context.Background(), d, ws)
			return ActionProviderStudioReloaded{ProviderID: id, Err: err, Message: "Installed provider " + id}
		}}
	}
	if e.text != nil {
		switch k {
		case "esc":
			e.text = nil
		case "ctrl+s":
			value := e.text.Value()
			if err := e.applyValue(value); err != nil {
				s.errMsg = err.Error()
			} else {
				e.text = nil
			}
		default:
			var cmd tuiloop.Cmd
			*e.text, cmd = e.text.Update(msg)
			return ActionCmd{Cmd: cmd}
		}
		return nil
	}
	if (k == "left" || k == "esc") && len(e.path) > 0 {
		e.popLevel()
		return nil
	}
	if k == "esc" {
		s.advanced = nil
		return nil
	}
	if e.spec != nil {
		f := s.oauthFields
		switch k {
		case "up", "down", "enter":
			if k == "enter" && e.index == len(f)-1 {
				spec := *e.spec
				spec.OAuth = &providertemplates.OAuthSpec{ClientID: f[0].Value(), AuthorizeURL: f[1].Value(), TokenURL: f[2].Value(), Scopes: f[3].Value()}
				return s.loadDraft(studioInstalledEntry{}, &spec)
			}
			f[e.index].Blur()
			step := 1
			if k == "up" {
				step = -1
			}
			e.index = (e.index + step + len(f)) % len(f)
			f[e.index].Focus()
		default:
			var cmd tuiloop.Cmd
			f[e.index], cmd = f[e.index].Update(msg)
			return ActionCmd{Cmd: cmd}
		}
		return nil
	}
	switch k {
	case "up":
		e.index = (e.index + len(e.rows) - 1) % len(e.rows)
	case "down":
		e.index = (e.index + 1) % len(e.rows)
	case "enter", "right":
		v, err := e.currentValue()
		if err != nil {
			s.errMsg = err.Error()
			return nil
		}
		if k == "right" && e.openLevel(v) {
			return nil
		}
		e.text = newSettingsText(s.com, v)
	case "ctrl+s":
		e.confirm = true
	}
	return nil
}

func (s *ProviderStudio) drawAdvanced(w, h int) string {
	e := s.advanced
	t := s.com.Styles.Dialog
	if e.confirm {
		return t.TitleText.Render("Install and trust this provider bundle?") + "\nEnter install · Esc review draft"
	}
	if e.text != nil {
		e.text.SetWidth(w - 2)
		e.text.SetHeight(max(1, h-2))
		return t.TitleText.Render(ansi.Truncate(e.rows[e.index], w, "…")) + "\nCtrl+S apply to draft · Esc cancel\n" + e.text.View()
	}
	if e.spec != nil {
		lines := []string{t.TitleText.Render("OAuth 2.0 · Browser + PKCE"), "↑↓ field · Enter next / review · Esc back", ""}
		for i, label := range []string{"Client ID", "Authorize URL", "Token URL", "Scopes"} {
			s.oauthFields[i].SetWidth(w - 20)
			prefix := "  "
			if i == e.index {
				prefix = "▸ "
			}
			lines = append(lines, fmt.Sprintf("%s%-15s%s", prefix, label, s.oauthFields[i].View()))
		}
		return strings.Join(append(lines, "", "Review redirect and token policy under oauth."), "\n")
	}
	title := "Advanced · Provider bundle"
	hint := "Edit JSON sections or files. Bump version on update."
	if len(e.path) > 0 {
		title = e.breadcrumb()
		hint = "← parent · → inspect · Enter edit JSON value"
	}
	lines := []string{t.TitleText.Render(ansi.Truncate(title, w, "…")), "↑↓ select · → fields · Enter edit · Ctrl+S install", hint}
	start := max(0, e.index-h+4)
	for i := start; i < min(len(e.rows), start+h-3); i++ {
		label := e.rows[i]
		if len(e.path) > 0 {
			label += "   " + e.path[len(e.path)-1].summary(i)
		}
		label = ansi.Truncate(label, w-3, "…")
		if i == e.index {
			lines = append(lines, t.SelectedItem.Width(w).Render("▸ "+label))
		} else {
			lines = append(lines, t.NormalItem.Render("  "+label))
		}
	}
	return strings.Join(lines, "\n")
}
