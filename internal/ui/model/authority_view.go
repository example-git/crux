package model

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/ui/common"
	"github.com/example-git/crux/internal/workspace"
)

func cachedWorkspaceAuthority(com *common.Common) *config.RemoteAuthority {
	if com == nil || com.Workspace == nil {
		return nil
	}
	view, ok := com.Workspace.(workspace.AuthorityViewProvider)
	if !ok {
		return nil
	}
	return view.AcceptedAuthority()
}

func workspaceAuthorityLabel(authority *config.RemoteAuthority) string {
	if authority == nil {
		return ""
	}
	switch authority.Mode {
	case "client":
		return fmt.Sprintf("Client providers · r%d", authority.Revision)
	case "server":
		return "Server providers"
	default:
		return "Provider authority unavailable"
	}
}

func workspaceEndpointLabel(com *common.Common, degraded bool) string {
	if com == nil || com.Workspace == nil {
		return ""
	}
	info := workspace.EndpointOf(com.Workspace)
	switch info.Mode {
	case workspace.EndpointLocalDaemon:
		if degraded {
			return "local-daemon (reconnecting)"
		}
		return "local-daemon"
	case workspace.EndpointRemote:
		label := "remote"
		if info.ConnectionName != "" {
			label = "remote:" + info.ConnectionName
		}
		if degraded {
			return label + " (reconnecting)"
		}
		return label
	default:
		return ""
	}
}

func sanitizeSidebarField(s string) string {
	clean := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, ansi.Strip(s))
	return strings.TrimSpace(clean)
}

func compactEndpointAddress(address string) string {
	clean := sanitizeSidebarField(address)
	if strings.HasPrefix(clean, "unix://") {
		path := strings.TrimPrefix(clean, "unix://")
		if base := filepath.Base(path); base != "" && base != "." && base != "/" {
			return base
		}
		return path
	}
	for _, prefix := range []string{"tcp://", "https://", "http://", "npipe://"} {
		clean = strings.TrimPrefix(clean, prefix)
	}
	return clean
}

func (m *UI) workspaceConnectionInfo(width int) string {
	if width <= 0 || m.com == nil || m.com.Workspace == nil {
		return ""
	}
	info := workspace.EndpointOf(m.com.Workspace)
	if info.Mode == workspace.EndpointInProcess {
		return ""
	}
	name := sanitizeSidebarField(info.ConnectionName)
	addr := compactEndpointAddress(info.Address)
	if name == "" {
		switch {
		case info.Mode == workspace.EndpointLocalDaemon:
			name = "local-daemon"
		case addr != "":
			name = addr
		default:
			name = string(info.Mode)
		}
	}
	t := m.com.Styles
	icon := t.Resource.OnlineIcon.String()
	if m.connectionDegraded {
		icon = t.Resource.BusyIcon.String()
	}
	titleStyle := t.Sidebar.SessionTitle.Bold(true)
	detailStyle := t.Sidebar.SessionTitle.Bold(false)
	textWidth := max(1, width-2)
	lines := []string{
		icon + " " + titleStyle.Render(ansi.Truncate(name, textWidth, "…")),
	}
	if addr != "" && addr != name {
		lines = append(lines, "  "+detailStyle.Render(ansi.Truncate(addr, textWidth, "…")))
	}
	if m.connectionDegraded {
		lines = append(lines, "  "+t.Resource.StatusText.Render(ansi.Truncate("Reconnecting…", textWidth, "…")))
	} else {
		lines = append(lines, "  "+detailStyle.Render(ansi.Truncate(fmt.Sprintf("Users: %d", max(1, info.ConnectedClients)), textWidth, "…")))
	}
	return strings.Join(lines, "\n")
}

func (m *UI) workspaceAuthorityInfo(width int) string {
	authority := cachedWorkspaceAuthority(m.com)
	if authority == nil || width <= 0 {
		return ""
	}
	type field struct{ key, value string }
	fields := []field{{value: workspaceAuthorityLabel(authority)}}
	if authority.Principal != "" {
		fields = append(fields, field{key: "Client fingerprint:"}, field{value: authority.Principal})
	}
	if authority.Mode == "client" {
		fields = append(fields, field{key: "Credentials:", value: "owning client"})
		if cfg := m.com.Config(); cfg != nil {
			provider := cfg.Models[config.SelectedModelTypeLarge].Provider
			for _, account := range authority.Accounts {
				if account.ProviderID == provider && account.AccountID != "" {
					fields = append(fields, field{key: "Selected account:", value: account.AccountID})
					break
				}
			}
		}
	} else if authority.Mode == "server" {
		fields = append(fields, field{key: "Credentials:", value: "execution server"})
	}
	// Account labels are presentation data, never terminal control sequences.
	valueStyle := m.com.Styles.Sidebar.SessionTitle.Bold(false)
	keyStyle := valueStyle.Bold(true)
	lines := make([]string, len(fields))
	for i, field := range fields {
		value := strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, ansi.Strip(field.value))
		line := keyStyle.Render(field.key)
		if field.key != "" && value != "" {
			line += " "
		}
		line += valueStyle.Render(value)
		lines[i] = valueStyle.Width(width).Render(ansi.Hardwrap(line, width, true))
	}
	return strings.Join(lines, "\n")
}
