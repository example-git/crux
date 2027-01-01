package model

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/termstyle"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/fsext"
	oauthusage "github.com/example-git/crux/internal/oauth/usage"
	"github.com/example-git/crux/internal/session"
	"github.com/example-git/crux/internal/ui/common"
	"github.com/example-git/crux/internal/ui/styles"
)

const (
	headerDiag           = "╱"
	minHeaderDiags       = 3
	leftPadding          = 1
	rightPadding         = 1
	diagToDetailsSpacing = 1 // space between diagonal pattern and details section
)

type header struct {
	// cached logo and compact logo
	logo        string
	compactLogo string

	com              *common.Common
	width            int
	compact          bool
	brand            *providerBrand
	parentBreadcrumb string
}

func (h *header) setParentBreadcrumb(parentTitle string) {
	h.parentBreadcrumb = strings.TrimSpace(parentTitle)
}

// newHeader creates a new header model.
func newHeader(com *common.Common) *header {
	h := &header{
		com: com,
	}
	h.refresh()
	return h
}

// setBrand updates the provider branding used for the wordmark and
// rebuilds the cached logos when it changed.
func (h *header) setBrand(brand *providerBrand) {
	if brandEqual(h.brand, brand) {
		return
	}
	h.brand = brand
	h.refresh()
}

// brandEqual reports whether two brands render identically.
func brandEqual(a, b *providerBrand) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Title == b.Title
}

// refresh rebuilds cached logo strings using the current styles. Call
// after the theme changes.
func (h *header) refresh() {
	t := h.com.Styles
	name := "CRUX"
	gradA, gradB := t.Header.LogoGradFromColor, t.Header.LogoGradToColor
	if h.brand != nil {
		name = h.brand.Title
		gradA, gradB = h.brand.GradA, h.brand.GradB
	}
	gradA = styles.ReadableText(gradA, t.Background)
	gradB = styles.ReadableText(gradB, t.Background)
	h.compactLogo = styles.ApplyBoldForegroundGrad(t.Header.LogoGradCanvas, name, gradA, gradB) + " "
	// Force drawHeader to re-render the wide logo on the next frame.
	h.width = 0
	h.logo = ""
}

// drawHeader draws the header for the given session. lspErrorCount comes
// from the UI's memoized LSP state: drawing runs on every frame and must not
// probe the workspace (a synchronous HTTP round-trip in client/server mode).
func (h *header) drawHeader(
	scr termbuf.Screen,
	area termbuf.Rectangle,
	session *session.Session,
	compact bool,
	detailsOpen bool,
	width int,
	lspErrorCount int,
	providerUsage *oauthusage.Usage,
	connectionDegraded bool,
) {
	t := h.com.Styles
	if width != h.width || compact != h.compact {
		h.logo = renderLogo(h.com.Styles, compact, false, width, h.brand)
	}

	h.width = width
	h.compact = compact

	if !compact || session == nil {
		termbuf.NewStyledString(h.logo).Draw(scr, area)
		return
	}

	if session.ID == "" {
		return
	}

	var b strings.Builder
	b.WriteString(h.compactLogo)
	if h.parentBreadcrumb != "" {
		subTitle := cmp.Or(strings.TrimSpace(session.Title), "SUBAGENT")
		crumb := fmt.Sprintf("%s %s %s ",
			ansi.Truncate(strings.ToUpper(h.parentBreadcrumb), 18, "…"),
			headerDiag,
			ansi.Truncate(strings.ToUpper(subTitle), 18, "…"),
		)
		b.WriteString(t.Header.Percentage.Bold(true).Render(crumb))
	}

	availDetailWidth := width - leftPadding - rightPadding - termstyle.Width(b.String()) - minHeaderDiags - diagToDetailsSpacing
	details := renderHeaderDetails(
		h.com,
		session,
		lspErrorCount,
		detailsOpen,
		availDetailWidth,
		providerUsage,
		connectionDegraded,
	)

	remainingWidth := width -
		termstyle.Width(b.String()) -
		termstyle.Width(details) -
		leftPadding -
		rightPadding -
		diagToDetailsSpacing

	if remainingWidth > 0 {
		diagonals := t.Header.Diagonals
		if h.brand != nil {
			diagonals = diagonals.Foreground(h.brand.Accent)
		}
		b.WriteString(diagonals.Render(
			strings.Repeat(headerDiag, max(minHeaderDiags, remainingWidth)),
		))
		b.WriteString(" ")
	}

	b.WriteString(details)

	view := termbuf.NewStyledString(
		t.Header.Wrapper.Padding(0, rightPadding, 0, leftPadding).Render(b.String()),
	)
	view.Draw(scr, area)
}

// renderHeaderDetails renders the details section of the header.
func renderHeaderDetails(
	com *common.Common,
	session *session.Session,
	lspErrorCount int,
	detailsOpen bool,
	availWidth int,
	providerUsage *oauthusage.Usage,
	connectionDegraded bool,
) string {
	t := com.Styles

	var parts []string

	if lspErrorCount > 0 {
		parts = append(parts, t.LSP.ErrorDiagnostic.Render(fmt.Sprintf("%s%d", styles.LSPErrorIcon, lspErrorCount)))
	}

	agentCfg := com.Config().Agents[config.AgentCoder]
	model := com.Config().GetModelByType(agentCfg.Model)
	if model != nil && model.ContextWindow > 0 {
		percentage := (float64(session.CompletionTokens+session.PromptTokens) / float64(model.ContextWindow)) * 100
		percentageText := fmt.Sprintf("%d%%", int(percentage))
		if session.EstimatedUsage {
			percentageText = "~" + percentageText
		}
		formattedPercentage := t.Header.Percentage.Render(percentageText)
		parts = append(parts, formattedPercentage)
	}

	if usageText := formatUsageWindows(providerUsage); usageText != "" {
		parts = append(parts, t.Header.Percentage.Render(usageText))
	}

	const keystroke = "ctrl+d"
	if detailsOpen {
		parts = append(parts, t.Header.Keystroke.Render(keystroke)+t.Header.KeystrokeTip.Render(" close"))
	} else {
		parts = append(parts, t.Header.Keystroke.Render(keystroke)+t.Header.KeystrokeTip.Render(" open "))
	}

	dot := t.Header.Separator.Render(" • ")
	metadata := strings.Join(parts, dot)
	metadata = dot + metadata

	const dirTrimLimit = 4
	cwd := fsext.DirTrim(fsext.PrettyPath(com.Workspace.WorkingDir()), dirTrimLimit)
	cwd = t.Header.WorkingDir.Render(cwd)

	result := cwd + metadata
	if label := workspaceAuthorityLabel(cachedWorkspaceAuthority(com)); label != "" {
		result = t.Header.WorkingDir.Render(label) + dot + result
	}
	if epLabel := workspaceEndpointLabel(com, connectionDegraded); epLabel != "" {
		epStyle := t.Header.Percentage.Bold(true)
		if connectionDegraded {
			epStyle = t.LSP.ErrorDiagnostic.Bold(true)
		}
		result = epStyle.Render(epLabel) + dot + result
	}
	return ansi.Truncate(result, max(0, availWidth), "…")
}

// formatUsageWindows renders provider quota windows as a compact string,
// e.g. "5h 32% · wk 12%". Returns "" when no usage data is available.
func formatUsageWindows(u *oauthusage.Usage) string {
	if u == nil || len(u.Windows) == 0 {
		return ""
	}
	parts := make([]string, 0, len(u.Windows))
	for _, w := range u.Windows {
		parts = append(parts, fmt.Sprintf("%s %d%%", w.Name, w.Percent))
	}
	return strings.Join(parts, " · ")
}
