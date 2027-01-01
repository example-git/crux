package styles

import (
	"image/color"

	"github.com/example-git/crux/foundation/blacksite"
	"github.com/example-git/crux/foundation/mdrender/ansi"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/termstyle"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/foundation/tuiwidgets/filepicker"
	"github.com/example-git/crux/foundation/tuiwidgets/help"
	"github.com/example-git/crux/foundation/tuiwidgets/textarea"
	"github.com/example-git/crux/foundation/tuiwidgets/textinput"
	"github.com/example-git/crux/internal/ui/diffview"
)

// quickStyleOpts is the palette of colors used by quickStyle to simplify the
// process of building a theme.
type quickStyleOpts struct {
	// Brand.
	primary   color.Color
	secondary color.Color
	accent    color.Color
	keyword   color.Color

	// Default foreground and background colors.
	fgBase color.Color
	bgBase color.Color

	// Low-contrast dividers, separators, and rule lines.
	separator color.Color

	fgSubtle     color.Color
	fgMoreSubtle color.Color
	fgMostSubtle color.Color

	// Contrast pairings: foregrounds designed to sit on top of a
	// matching background role.
	onPrimary color.Color // foreground on primary backgrounds.

	bgMostVisible  color.Color
	bgLessVisible  color.Color
	bgLeastVisible color.Color

	// Statuses.
	destructive       color.Color
	error             color.Color
	warning           color.Color
	warningSubtle     color.Color
	attention         color.Color
	busy              color.Color
	info              color.Color
	infoMoreSubtle    color.Color
	infoMostSubtle    color.Color
	success           color.Color
	successMoreSubtle color.Color
	successMostSubtle color.Color

	// ANSI 16-color palette. These remap the basic terminal colors that
	// programs emit (e.g. bang-mode shell output) onto legible, on-brand
	// colors instead of leaving them to the user's terminal defaults.
	// Normal intensity.
	ansiBlack   color.Color
	ansiRed     color.Color
	ansiGreen   color.Color
	ansiYellow  color.Color
	ansiBlue    color.Color
	ansiMagenta color.Color
	ansiCyan    color.Color
	ansiWhite   color.Color
	// Bright intensity.
	ansiBrightBlack   color.Color
	ansiBrightRed     color.Color
	ansiBrightGreen   color.Color
	ansiBrightYellow  color.Color
	ansiBrightBlue    color.Color
	ansiBrightMagenta color.Color
	ansiBrightCyan    color.Color
	ansiBrightWhite   color.Color
}

// quickStyle builds the default Styles (that is, the default theme, Charmtone
// Pantera) from a palette of semi-semanticly-named colors.
//
// The idea here is that you can do most of the work on a theme with quickStyle,
// then add overrides as needed.
func quickStyle(o quickStyleOpts) Styles {
	o.fgSubtle = ReadableText(o.fgSubtle, o.bgLeastVisible)
	o.fgMoreSubtle = ReadableText(o.fgMoreSubtle, o.bgLeastVisible)
	o.fgMostSubtle = ReadableText(o.fgMostSubtle, o.bgLeastVisible)
	var (
		base            = termstyle.NewStyle().Foreground(o.fgBase)
		panelBackground = o.bgLeastVisible
		editorBase      = base.Background(o.bgBase).Foreground(termstyle.Color("#B8B8B8"))
		muted           = termstyle.NewStyle().Foreground(o.fgMoreSubtle)
		subtle          = termstyle.NewStyle().Foreground(o.fgMostSubtle)
		s               Styles
	)

	s.Background = o.bgBase
	s.PanelBackground = panelBackground
	s.TaskPanel.OutputBackground = termstyle.Color("#000000")
	s.TaskPanel.OutputForeground = termstyle.Color("#C4CAD2")
	s.TaskPanel.ControlsBackground = termstyle.Color("#211F28")
	s.TaskPanel.Title = base.Foreground(termstyle.Color("#E0E3E8")).Background(panelBackground).Bold(true)
	s.TaskPanel.Metadata = muted.Background(panelBackground)

	// Populate color fields
	s.WorkingGradFromColor = o.primary
	s.WorkingGradToColor = o.secondary
	s.WorkingLabelColor = o.fgMostSubtle
	s.WorkingTimerColor = o.fgMostSubtle
	s.RetryLabelColor = o.error

	s.TextInput = textinput.Styles{
		Focused: textinput.StyleState{
			Text:        base,
			Placeholder: base.Foreground(o.fgMostSubtle),
			Prompt:      base.Foreground(o.accent),
			Suggestion:  base.Foreground(o.fgMostSubtle),
		},
		Blurred: textinput.StyleState{
			Text:        base.Foreground(o.fgMoreSubtle),
			Placeholder: base.Foreground(o.fgMostSubtle),
			Prompt:      base.Foreground(o.fgMoreSubtle),
			Suggestion:  base.Foreground(o.fgMostSubtle),
		},
		Cursor: textinput.CursorStyle{
			Color: o.secondary,
			Shape: tuiloop.CursorBlock,
			Blink: true,
		},
	}

	s.Editor.Background = o.bgBase
	s.Editor.Textarea = textarea.Styles{
		Focused: textarea.StyleState{
			Base:             editorBase,
			Text:             editorBase,
			LineNumber:       editorBase.Foreground(o.fgMostSubtle),
			CursorLine:       editorBase,
			CursorLineNumber: editorBase.Foreground(o.fgMostSubtle),
			Placeholder:      editorBase.Foreground(o.fgMostSubtle),
			Prompt:           editorBase.Foreground(o.accent),
		},
		Blurred: textarea.StyleState{
			Base:             editorBase,
			Text:             editorBase,
			LineNumber:       editorBase.Foreground(o.fgMoreSubtle),
			CursorLine:       editorBase,
			CursorLineNumber: editorBase.Foreground(o.fgMoreSubtle),
			Placeholder:      editorBase.Foreground(o.fgMostSubtle),
			Prompt:           editorBase.Foreground(o.fgMoreSubtle),
		},
		Cursor: textarea.CursorStyle{
			Color: o.secondary,
			Shape: tuiloop.CursorBlock,
			Blink: true,
		},
	}

	s.Markdown = ansi.StyleConfig{
		Document: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				// BlockPrefix: "\n",
				// BlockSuffix: "\n",
				Color: hex(o.fgSubtle),
			},
			// Margin: new(uint(defaultMargin)),
		},
		BlockQuote: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{},
			// Margin (not Indent): glamour reserves 2 cells per margin
			// unit, matching the display width of the "│ " token, so
			// word-wrapped and hard-wrapped quote lines keep the token
			// instead of overflowing and losing it on the re-wrap.
			Margin:      new(uint(1)),
			IndentToken: new("│ "),
		},
		List: ansi.StyleList{
			LevelIndent: defaultListIndent,
		},
		Heading: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				BlockSuffix: "\n",
				Color:       hex(o.info),
				Bold:        new(true),
			},
		},
		H1: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix:          " ",
				Suffix:          " ",
				Color:           hex(o.warningSubtle),
				BackgroundColor: hex(o.primary),
				Bold:            new(true),
			},
		},
		H2: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix: "## ",
			},
		},
		H3: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix: "### ",
			},
		},
		H4: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix: "#### ",
			},
		},
		H5: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix: "##### ",
			},
		},
		H6: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix: "###### ",
				Color:  hex(o.successMostSubtle),
				Bold:   new(false),
			},
		},
		Strikethrough: ansi.StylePrimitive{
			CrossedOut: new(true),
		},
		Emph: ansi.StylePrimitive{
			Italic: new(true),
		},
		Strong: ansi.StylePrimitive{
			Bold: new(true),
		},
		HorizontalRule: ansi.StylePrimitive{
			Color:  hex(o.separator),
			Format: "\n--------\n",
		},
		Item: ansi.StylePrimitive{
			BlockPrefix: "• ",
		},
		Enumeration: ansi.StylePrimitive{
			BlockPrefix: ". ",
		},
		Task: ansi.StyleTask{
			StylePrimitive: ansi.StylePrimitive{},
			Ticked:         "[✓] ",
			Unticked:       "[ ] ",
		},
		Link: ansi.StylePrimitive{
			Color:     hex(blacksite.Zinc),
			Underline: new(true),
		},
		LinkText: ansi.StylePrimitive{
			Color: hex(o.successMostSubtle),
			Bold:  new(true),
		},
		Image: ansi.StylePrimitive{
			Color:     hex(blacksite.Cheeky),
			Underline: new(true),
		},
		ImageText: ansi.StylePrimitive{
			Color:  hex(o.fgMoreSubtle),
			Format: "Image: {{.text}} →",
		},
		Code: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix:          " ",
				Suffix:          " ",
				Color:           hex(o.destructive),
				BackgroundColor: hex(panelBackground),
			},
		},
		CodeBlock: ansi.StyleCodeBlock{
			StyleBlock: ansi.StyleBlock{
				StylePrimitive: ansi.StylePrimitive{
					Color:           hex(o.fgSubtle),
					BackgroundColor: hex(panelBackground),
				},
				Margin: new(uint(defaultMargin)),
			},
			Chroma: &ansi.Chroma{
				Text: ansi.StylePrimitive{
					Color: hex(o.fgSubtle),
				},
				Error: ansi.StylePrimitive{
					Color:           hex(o.onPrimary),
					BackgroundColor: hex(o.error),
				},
				Comment: ansi.StylePrimitive{
					Color: hex(o.fgMostSubtle),
				},
				CommentPreproc: ansi.StylePrimitive{
					Color: hex(blacksite.Bengal),
				},
				Keyword: ansi.StylePrimitive{
					Color: hex(o.info),
				},
				KeywordReserved: ansi.StylePrimitive{
					Color: hex(blacksite.Pony),
				},
				KeywordNamespace: ansi.StylePrimitive{
					Color: hex(blacksite.Pony),
				},
				KeywordType: ansi.StylePrimitive{
					Color: hex(blacksite.Guppy),
				},
				Operator: ansi.StylePrimitive{
					Color: hex(blacksite.Salmon),
				},
				Punctuation: ansi.StylePrimitive{
					Color: hex(o.warningSubtle),
				},
				Name: ansi.StylePrimitive{
					Color: hex(o.fgSubtle),
				},
				NameBuiltin: ansi.StylePrimitive{
					Color: hex(blacksite.Cheeky),
				},
				NameTag: ansi.StylePrimitive{
					Color: hex(blacksite.Mauve),
				},
				NameAttribute: ansi.StylePrimitive{
					Color: hex(blacksite.Hazy),
				},
				NameClass: ansi.StylePrimitive{
					Color:     hex(blacksite.Salt),
					Underline: new(true),
					Bold:      new(true),
				},
				NameDecorator: ansi.StylePrimitive{
					Color: hex(blacksite.Citron),
				},
				NameFunction: ansi.StylePrimitive{
					Color: hex(o.successMostSubtle),
				},
				LiteralNumber: ansi.StylePrimitive{
					Color: hex(o.success),
				},
				LiteralString: ansi.StylePrimitive{
					Color: hex(blacksite.Cumin),
				},
				LiteralStringEscape: ansi.StylePrimitive{
					Color: hex(o.successMoreSubtle),
				},
				GenericDeleted: ansi.StylePrimitive{
					Color: hex(o.destructive),
				},
				GenericEmph: ansi.StylePrimitive{
					Italic: new(true),
				},
				GenericInserted: ansi.StylePrimitive{
					Color: hex(o.successMostSubtle),
				},
				GenericStrong: ansi.StylePrimitive{
					Bold: new(true),
				},
				GenericSubheading: ansi.StylePrimitive{
					Color: hex(o.fgMoreSubtle),
				},
				Background: ansi.StylePrimitive{
					BackgroundColor: hex(panelBackground),
				},
			},
		},
		Table: ansi.StyleTable{
			StyleBlock: ansi.StyleBlock{
				StylePrimitive: ansi.StylePrimitive{},
			},
		},
		DefinitionDescription: ansi.StylePrimitive{
			BlockPrefix: "\n ",
		},
	}

	quietMarkdown := func(background color.Color) ansi.StyleConfig {
		var plainBg *string
		if background != nil {
			plainBg = hex(background)
		}
		plainFg := hex(o.fgMoreSubtle)
		return ansi.StyleConfig{
			Document: ansi.StyleBlock{
				StylePrimitive: ansi.StylePrimitive{
					Color:           plainFg,
					BackgroundColor: plainBg,
				},
			},
			BlockQuote: ansi.StyleBlock{
				StylePrimitive: ansi.StylePrimitive{
					Color:           plainFg,
					BackgroundColor: plainBg,
				},
				// Margin (not Indent): see the Markdown BlockQuote comment.
				Margin:      new(uint(1)),
				IndentToken: new("│ "),
			},
			List: ansi.StyleList{
				LevelIndent: defaultListIndent,
			},
			Heading: ansi.StyleBlock{
				StylePrimitive: ansi.StylePrimitive{
					BlockSuffix:     "\n",
					Bold:            new(true),
					Color:           plainFg,
					BackgroundColor: plainBg,
				},
			},
			H1: ansi.StyleBlock{
				StylePrimitive: ansi.StylePrimitive{
					Prefix:          " ",
					Suffix:          " ",
					Bold:            new(true),
					Color:           plainFg,
					BackgroundColor: plainBg,
				},
			},
			H2: ansi.StyleBlock{
				StylePrimitive: ansi.StylePrimitive{
					Prefix:          "## ",
					Color:           plainFg,
					BackgroundColor: plainBg,
				},
			},
			H3: ansi.StyleBlock{
				StylePrimitive: ansi.StylePrimitive{
					Prefix:          "### ",
					Color:           plainFg,
					BackgroundColor: plainBg,
				},
			},
			H4: ansi.StyleBlock{
				StylePrimitive: ansi.StylePrimitive{
					Prefix:          "#### ",
					Color:           plainFg,
					BackgroundColor: plainBg,
				},
			},
			H5: ansi.StyleBlock{
				StylePrimitive: ansi.StylePrimitive{
					Prefix:          "##### ",
					Color:           plainFg,
					BackgroundColor: plainBg,
				},
			},
			H6: ansi.StyleBlock{
				StylePrimitive: ansi.StylePrimitive{
					Prefix:          "###### ",
					Color:           plainFg,
					BackgroundColor: plainBg,
				},
			},
			Strikethrough: ansi.StylePrimitive{
				CrossedOut:      new(true),
				Color:           plainFg,
				BackgroundColor: plainBg,
			},
			Emph: ansi.StylePrimitive{
				Italic:          new(true),
				Color:           plainFg,
				BackgroundColor: plainBg,
			},
			Strong: ansi.StylePrimitive{
				Bold:            new(true),
				Color:           plainFg,
				BackgroundColor: plainBg,
			},
			HorizontalRule: ansi.StylePrimitive{
				Format:          "\n--------\n",
				Color:           plainFg,
				BackgroundColor: plainBg,
			},
			Item: ansi.StylePrimitive{
				BlockPrefix:     "• ",
				Color:           plainFg,
				BackgroundColor: plainBg,
			},
			Enumeration: ansi.StylePrimitive{
				BlockPrefix:     ". ",
				Color:           plainFg,
				BackgroundColor: plainBg,
			},
			Task: ansi.StyleTask{
				StylePrimitive: ansi.StylePrimitive{
					Color:           plainFg,
					BackgroundColor: plainBg,
				},
				Ticked:   "[✓] ",
				Unticked: "[ ] ",
			},
			Link: ansi.StylePrimitive{
				Underline:       new(true),
				Color:           plainFg,
				BackgroundColor: plainBg,
			},
			LinkText: ansi.StylePrimitive{
				Bold:            new(true),
				Color:           plainFg,
				BackgroundColor: plainBg,
			},
			Image: ansi.StylePrimitive{
				Underline:       new(true),
				Color:           plainFg,
				BackgroundColor: plainBg,
			},
			ImageText: ansi.StylePrimitive{
				Format:          "Image: {{.text}} →",
				Color:           plainFg,
				BackgroundColor: plainBg,
			},
			Code: ansi.StyleBlock{
				StylePrimitive: ansi.StylePrimitive{
					Prefix:          " ",
					Suffix:          " ",
					Color:           plainFg,
					BackgroundColor: plainBg,
				},
			},
			CodeBlock: ansi.StyleCodeBlock{
				StyleBlock: ansi.StyleBlock{
					StylePrimitive: ansi.StylePrimitive{
						Color:           plainFg,
						BackgroundColor: plainBg,
					},
					Margin: new(uint(defaultMargin)),
				},
			},
			Table: ansi.StyleTable{
				StyleBlock: ansi.StyleBlock{
					StylePrimitive: ansi.StylePrimitive{
						Color:           plainFg,
						BackgroundColor: plainBg,
					},
				},
			},
			DefinitionDescription: ansi.StylePrimitive{
				BlockPrefix:     "\n ",
				Color:           plainFg,
				BackgroundColor: plainBg,
			},
		}
	}
	s.QuietMarkdown = quietMarkdown(panelBackground)
	s.ThinkingMarkdown = quietMarkdown(nil)

	s.Help = help.Styles{
		ShortKey:       base.Foreground(o.fgMoreSubtle),
		ShortDesc:      base.Foreground(o.fgMostSubtle),
		ShortSeparator: base.Foreground(o.separator),
		Ellipsis:       base.Foreground(o.separator),
		FullKey:        base.Foreground(o.fgMoreSubtle),
		FullDesc:       base.Foreground(o.fgMostSubtle),
		FullSeparator:  base.Foreground(o.separator),
	}

	s.Diff = diffview.Style{
		DividerLine: diffview.LineStyle{
			LineNumber: termstyle.NewStyle().
				Foreground(o.fgSubtle).
				Background(panelBackground),
			Code: termstyle.NewStyle().
				Foreground(o.fgSubtle).
				Background(panelBackground),
		},
		MissingLine: diffview.LineStyle{
			LineNumber: termstyle.NewStyle().
				Background(panelBackground),
			Code: termstyle.NewStyle().
				Background(panelBackground),
		},
		EqualLine: diffview.LineStyle{
			LineNumber: termstyle.NewStyle().
				Foreground(o.fgMoreSubtle).
				Background(panelBackground),
			Code: termstyle.NewStyle().
				Foreground(o.fgMoreSubtle).
				Background(panelBackground),
		},
		InsertLine: diffview.LineStyle{
			LineNumber: termstyle.NewStyle().
				Foreground(termstyle.Color("#629657")).
				Background(termstyle.Color("#2b322a")),
			Symbol: termstyle.NewStyle().
				Foreground(termstyle.Color("#629657")).
				Background(termstyle.Color("#323931")),
			Code: termstyle.NewStyle().
				Background(termstyle.Color("#323931")),
		},
		DeleteLine: diffview.LineStyle{
			LineNumber: termstyle.NewStyle().
				Foreground(termstyle.Color("#a45c59")).
				Background(termstyle.Color("#312929")),
			Symbol: termstyle.NewStyle().
				Foreground(termstyle.Color("#a45c59")).
				Background(termstyle.Color("#383030")),
			Code: termstyle.NewStyle().
				Background(termstyle.Color("#383030")),
		},
		Filename: diffview.LineStyle{
			LineNumber: termstyle.NewStyle().
				Foreground(o.fgSubtle).
				Background(panelBackground),
			Code: termstyle.NewStyle().
				Foreground(o.fgSubtle).
				Background(panelBackground),
		},
	}

	s.FilePicker = filepicker.Styles{
		DisabledCursor:   base.Foreground(o.fgMoreSubtle),
		Cursor:           base.Foreground(o.fgBase),
		Symlink:          base.Foreground(o.fgMostSubtle),
		Directory:        base.Foreground(o.primary),
		File:             base.Foreground(o.fgBase),
		DisabledFile:     base.Foreground(o.fgMoreSubtle),
		DisabledSelected: base.Background(o.bgMostVisible).Foreground(o.fgMoreSubtle),
		Permission:       base.Foreground(o.fgMoreSubtle),
		Selected:         base.Background(o.primary).Foreground(o.fgBase),
		FileSize:         base.Foreground(o.fgMoreSubtle),
		EmptyDirectory:   base.Foreground(o.fgMoreSubtle).PaddingLeft(2).SetString("Empty directory"),
	}

	// borders
	s.ToolCallSuccess = termstyle.NewStyle().Foreground(o.success).SetString(ToolSuccess)

	s.Header.Diagonals = base.Foreground(o.primary)
	s.Header.Percentage = muted
	s.Header.Keystroke = muted
	s.Header.KeystrokeTip = subtle
	s.Header.WorkingDir = muted
	s.Header.Separator = subtle
	s.Header.Wrapper = termstyle.NewStyle().Foreground(o.fgBase)
	s.Header.LogoGradCanvas = termstyle.NewStyle()
	s.Header.LogoGradFromColor = o.secondary
	s.Header.LogoGradToColor = o.primary

	s.CompactDetails.Title = base
	s.CompactDetails.View = base.Padding(0, 1, 1, 1).Border(termstyle.RoundedBorder()).BorderForeground(o.primary)
	s.CompactDetails.Version = termstyle.NewStyle().Foreground(o.separator)

	// Tool rendering styles
	s.Tool.IconPending = base.Foreground(o.successMostSubtle).SetString(ToolPending)
	s.Tool.IconSuccess = base.Foreground(o.success).SetString(ToolSuccess)
	s.Tool.IconError = base.Foreground(o.error).SetString(ToolError)
	s.Tool.IconCancelled = muted.SetString(ToolPending)

	s.Tool.NameNormal = base.Foreground(o.info)
	s.Tool.NameNested = base.Foreground(o.info)

	s.Tool.ParamMain = subtle
	s.Tool.ParamKey = subtle

	// Content rendering - prepared styles that accept width parameter
	s.Tool.ContentLine = muted.Background(panelBackground)
	s.Tool.ContentTruncation = muted.Background(panelBackground)
	s.Tool.ContentCodeLine = base.Background(panelBackground).PaddingLeft(2)
	s.Tool.ContentCodeTruncation = muted.Background(panelBackground).PaddingLeft(2)
	s.Tool.ContentCodeBg = panelBackground
	s.Tool.Body = base.PaddingLeft(2)
	s.Tool.SummaryPanel = base.Background(panelBackground).Padding(0, 1)
	s.Tool.SummaryText = base
	s.Tool.SummaryTitle = base.Foreground(o.info).Bold(true)
	s.Tool.SummaryMeta = base.Foreground(o.fgSubtle)
	s.Tool.SummaryHint = base.Foreground(o.info)
	s.Tool.SummaryMatch = base.Foreground(o.info).Bold(true).Underline(true)

	// Deprecated - kept for backward compatibility
	s.Tool.ContentBg = muted.Background(panelBackground)
	s.Tool.ContentText = muted
	s.Tool.ContentLineNumber = base.Foreground(o.fgMoreSubtle).Background(panelBackground).PaddingRight(1).PaddingLeft(1)

	s.Tool.StateWaiting = base.Foreground(o.fgMostSubtle)
	s.Tool.StateCancelled = base.Foreground(o.fgMostSubtle)

	s.Tool.ErrorTag = base.Padding(0, 1).Background(o.destructive).Foreground(o.onPrimary)
	s.Tool.ErrorMessage = base.Foreground(o.fgSubtle)

	s.Tool.WarnTag = base.Padding(0, 1).Background(o.attention).Foreground(o.bgBase).Bold(true)
	s.Tool.WarnMessage = base.Foreground(o.fgSubtle)

	// Diff and multi-edit styles
	s.Tool.DiffTruncation = muted.Background(panelBackground).PaddingLeft(2)
	s.Tool.NoteTag = base.Padding(0, 1).Background(o.info).Foreground(o.onPrimary)
	s.Tool.NoteMessage = base.Foreground(o.fgSubtle)

	// Job header styles
	s.Tool.JobIconPending = base.Foreground(o.successMostSubtle)
	s.Tool.JobIconError = base.Foreground(o.error)
	s.Tool.JobIconSuccess = base.Foreground(o.success)
	s.Tool.JobToolName = base.Foreground(o.info)
	s.Tool.JobAction = base.Foreground(o.infoMostSubtle)
	s.Tool.JobPID = muted
	s.Tool.JobDescription = subtle

	// Agent task styles
	s.Tool.AgentTaskTag = base.Bold(true).Padding(0, 1).MarginLeft(2).Background(o.infoMoreSubtle).Foreground(o.onPrimary)
	s.Tool.AgentPrompt = muted

	// Agentic fetch styles
	s.Tool.AgenticFetchPromptTag = base.Bold(true).Padding(0, 1).MarginLeft(2).Background(o.success).Foreground(o.separator)

	// Todo styles
	s.Tool.TodoRatio = base.Foreground(o.info).Bold(true)
	s.Tool.TodoCompletedIcon = base.Foreground(o.success)
	s.Tool.TodoInProgressIcon = base.Foreground(o.successMostSubtle)
	s.Tool.TodoPendingIcon = base.Foreground(o.fgMoreSubtle)
	s.Tool.TodoStatusNote = termstyle.NewStyle().Foreground(o.fgSubtle)
	s.Tool.TodoItem = termstyle.NewStyle().Foreground(o.fgBase)
	s.Tool.TodoJustStarted = termstyle.NewStyle().Foreground(o.fgBase)

	// MCP styles
	s.Tool.MCPName = base.Foreground(o.info)
	s.Tool.MCPToolName = base.Foreground(o.infoMostSubtle)
	s.Tool.MCPArrow = base.Foreground(o.info).SetString(ArrowRightIcon)

	// Loading indicators for images, skills
	s.Tool.ResourceLoadedText = base.Foreground(o.success)
	s.Tool.ResourceLoadedIndicator = base.Foreground(o.successMostSubtle)
	s.Tool.ResourceName = base
	s.Tool.MediaType = base
	s.Tool.ResourceSize = base.Foreground(o.fgMoreSubtle)

	// Hook styles
	s.Tool.HookLabel = base.Foreground(o.successMoreSubtle)
	s.Tool.HookName = base
	s.Tool.HookMatcher = base.Foreground(o.fgMoreSubtle)
	s.Tool.HookArrow = base.Foreground(o.successMoreSubtle)
	s.Tool.HookDetail = base.Foreground(o.fgMoreSubtle)
	s.Tool.HookOK = base.Foreground(o.successMostSubtle)
	s.Tool.HookDenied = base.Foreground(o.error)
	s.Tool.HookDeniedLabel = base.Foreground(o.destructive)
	s.Tool.HookDeniedReason = base.Foreground(o.bgMostVisible)
	s.Tool.HookRewrote = base.Foreground(o.bgMostVisible)

	// Tool-call action verbs and result-list styling.
	s.Tool.ActionCreate = termstyle.NewStyle().Foreground(o.successMoreSubtle)
	s.Tool.ActionDestroy = termstyle.NewStyle().Foreground(o.destructive)
	s.Tool.ResultEmpty = termstyle.NewStyle().Foreground(o.fgMostSubtle)
	s.Tool.ResultTruncation = termstyle.NewStyle().Foreground(o.fgMostSubtle)
	s.Tool.ResultItemName = termstyle.NewStyle().Foreground(o.fgBase)
	s.Tool.ResultItemDesc = termstyle.NewStyle().Foreground(o.fgMostSubtle)

	// Buttons
	s.Button.Focused = termstyle.NewStyle().Foreground(o.bgBase).Background(o.fgBase)
	s.Button.Blurred = termstyle.NewStyle().Foreground(o.fgBase).Background(panelBackground)
	s.Button.Hovered = termstyle.NewStyle().Foreground(o.fgBase).Background(o.bgMostVisible)
	s.Button.Negative = termstyle.NewStyle().Foreground(o.onPrimary).Background(o.error)

	// Editor
	s.Editor.DeliveryBadges = make(map[string]termstyle.Style, 6)
	for label, background := range map[string]string{
		"Q": "#BFBCC8", "S": "#F07178", "Yq": "#F5D67B",
		"Ys": "#F5A35C", "Pq": "#7AA2F7", "Ps": "#BB9AF7",
	} {
		s.Editor.DeliveryBadges[label] = termstyle.NewStyle().
			Foreground(termstyle.Color("#18171D")).Background(termstyle.Color(background)).
			Bold(true).Width(3).Align(termstyle.Center).MarginRight(1).SetString(label)
	}
	s.Editor.PromptNormalFocused = termstyle.NewStyle().Foreground(o.successMostSubtle).SetString("::: ")
	s.Editor.PromptNormalBlurred = s.Editor.PromptNormalFocused.Foreground(o.fgMoreSubtle)
	s.Editor.PromptYoloIconFocused = termstyle.NewStyle().MarginRight(1).Foreground(o.fgMostSubtle).Background(o.busy).Bold(true).SetString(" Y ")
	s.Editor.PromptYoloIconBlurred = s.Editor.PromptYoloIconFocused.Foreground(o.bgBase).Background(o.fgMoreSubtle)
	s.Editor.PromptYoloDotsFocused = termstyle.NewStyle().MarginRight(1).Foreground(o.warningSubtle).SetString(":::")
	s.Editor.PromptYoloDotsBlurred = s.Editor.PromptYoloDotsFocused.Foreground(o.fgMoreSubtle)
	s.Editor.PromptPlanIconFocused = termstyle.NewStyle().MarginRight(1).Foreground(o.onPrimary).Background(o.info).Bold(true).SetString("PLAN")
	s.Editor.PromptPlanIconBlurred = s.Editor.PromptPlanIconFocused.Foreground(o.bgBase).Background(o.infoMoreSubtle)
	s.Editor.PromptPlanDotsFocused = termstyle.NewStyle().MarginRight(1).Foreground(o.info).SetString(":::")
	s.Editor.PromptPlanDotsBlurred = s.Editor.PromptPlanDotsFocused.Foreground(o.infoMoreSubtle)
	s.Editor.PromptBangIconFocused = termstyle.NewStyle().MarginRight(1).Foreground(o.onPrimary).Background(o.primary).Bold(true).SetString(" ! ")
	s.Editor.PromptBangIconBlurred = s.Editor.PromptBangIconFocused.Foreground(o.bgBase).Background(o.fgMoreSubtle)
	s.Editor.PromptBangDotsFocused = termstyle.NewStyle().MarginRight(1).Foreground(o.primary).SetString(":::")
	s.Editor.PromptBangDotsBlurred = s.Editor.PromptBangDotsFocused.Foreground(o.fgMoreSubtle)
	s.Editor.PromptQuestionIconFocused = termstyle.NewStyle().MarginRight(1).Foreground(o.fgBase).Background(o.primary).Bold(true).SetString(" ? ")
	s.Editor.PromptQuestionIconBlurred = s.Editor.PromptQuestionIconFocused.Foreground(o.bgBase).Background(o.fgMoreSubtle)
	s.Editor.QuestionSelected = termstyle.NewStyle().Foreground(o.secondary).Bold(true)
	s.Editor.QuestionUnselected = termstyle.NewStyle().Foreground(o.fgBase)
	s.Editor.QuestionBody = termstyle.NewStyle().Foreground(o.fgMoreSubtle)
	s.Editor.QuestionConfirm = termstyle.NewStyle().Foreground(o.primary).Bold(true)
	s.Editor.QuestionNote = termstyle.NewStyle().Foreground(o.fgMostSubtle)
	s.Editor.QuestionCursorBar = termstyle.NewStyle().Foreground(o.secondary)
	s.Editor.QuestionRadioOn = termstyle.NewStyle().Foreground(o.secondary).SetString(RadioOn)
	s.Editor.QuestionRadioOff = termstyle.NewStyle().Foreground(o.fgSubtle).SetString(RadioOff)
	s.Editor.QuestionCheckOn = termstyle.NewStyle().Foreground(o.secondary).SetString(RadioOn)
	s.Editor.QuestionCheckOff = termstyle.NewStyle().Foreground(o.fgSubtle).SetString(RadioOff)
	s.Editor.TasksTab = termstyle.NewStyle().Bold(true)

	s.Radio.On = termstyle.NewStyle().Foreground(o.fgSubtle).SetString(RadioOn)
	s.Radio.Off = termstyle.NewStyle().Foreground(o.fgSubtle).SetString(RadioOff)
	s.Radio.Label = termstyle.NewStyle().Foreground(o.fgSubtle)

	// Tabs for batch question forms. All borders use charple
	// (primary). Active tab has an open bottom that merges with
	// the content area; inactive tabs have a closed bottom. First
	// tab gets a right-angle bottom-left corner at draw time.
	borderColor := termbuf.Style{Fg: o.primary}
	inactiveBorder := termbuf.RoundedBorder().Style(borderColor)
	inactiveBorder.BottomLeft = termbuf.Side{Content: "┴", Style: borderColor}
	inactiveBorder.BottomRight = termbuf.Side{Content: "┴", Style: borderColor}
	activeBorder := termbuf.RoundedBorder().Style(borderColor)
	activeBorder.Bottom = termbuf.Side{Content: " ", Style: borderColor}
	activeBorder.BottomLeft = termbuf.Side{Content: "┘", Style: borderColor}
	activeBorder.BottomRight = termbuf.Side{Content: "└", Style: borderColor}

	s.Tab.ActiveBorder = activeBorder
	s.Tab.InactiveBorder = inactiveBorder

	blurredBorderColor := termbuf.Style{Fg: o.fgMoreSubtle}
	inactiveBorderBlurred := termbuf.RoundedBorder().Style(blurredBorderColor)
	inactiveBorderBlurred.BottomLeft = termbuf.Side{Content: "┴", Style: blurredBorderColor}
	inactiveBorderBlurred.BottomRight = termbuf.Side{Content: "┴", Style: blurredBorderColor}
	activeBorderBlurred := termbuf.RoundedBorder().Style(blurredBorderColor)
	activeBorderBlurred.Bottom = termbuf.Side{Content: " ", Style: blurredBorderColor}
	activeBorderBlurred.BottomLeft = termbuf.Side{Content: "┘", Style: blurredBorderColor}
	activeBorderBlurred.BottomRight = termbuf.Side{Content: "└", Style: blurredBorderColor}
	s.Tab.ActiveBorderBlurred = activeBorderBlurred
	s.Tab.InactiveBorderBlurred = inactiveBorderBlurred

	s.Tab.ActiveStyle = termbuf.Style{Fg: o.fgBase}
	s.Tab.InactiveStyle = termbuf.Style{Fg: o.fgMoreSubtle}

	// Logo
	s.Logo.TitleColorA = termstyle.Color("#39FF14")
	s.Logo.TitleColorB = termstyle.Color("#FF3B1F")
	s.Logo.FieldColor = s.Logo.TitleColorA
	s.Logo.VersionColor = s.Logo.TitleColorB
	s.Logo.SmallDiagonals = termstyle.NewStyle().Foreground(o.primary)
	s.Logo.GradCanvas = termstyle.NewStyle()
	s.Logo.SmallGradFromColor = s.Logo.TitleColorA
	s.Logo.SmallGradToColor = s.Logo.TitleColorB

	// Section
	s.Section.Title = subtle
	s.Section.Line = base.Foreground(o.separator)

	// Initialize
	s.Initialize.Header = base
	s.Initialize.Content = muted
	s.Initialize.Accent = base.Foreground(o.successMostSubtle)

	// ResourceGroup (LSP/MCP/skills sidebar lists).
	s.Resource.Heading = termstyle.NewStyle().Foreground(o.fgMostSubtle)
	s.Resource.Name = termstyle.NewStyle().Foreground(o.fgMoreSubtle)
	s.Resource.StatusText = termstyle.NewStyle().Foreground(o.fgMostSubtle)
	s.Resource.OfflineIcon = termstyle.NewStyle().Foreground(o.bgMostVisible).SetString("●")
	s.Resource.BusyIcon = s.Resource.OfflineIcon.Foreground(o.busy)
	s.Resource.ErrorIcon = s.Resource.OfflineIcon.Foreground(o.destructive)
	s.Resource.OnlineIcon = s.Resource.OfflineIcon.Foreground(o.successMostSubtle)
	s.Resource.NeedsAuthIcon = s.Resource.OfflineIcon.Foreground(o.attention)
	s.Resource.DisabledIcon = termstyle.NewStyle().Foreground(o.fgMoreSubtle).SetString("●")
	s.Resource.AdditionalText = termstyle.NewStyle().Foreground(o.fgMostSubtle)
	s.Resource.CapabilityCount = termstyle.NewStyle().Foreground(o.fgMostSubtle)
	s.Resource.RowTitleBase = termstyle.NewStyle().Foreground(o.fgBase)
	s.Resource.RowDescBase = termstyle.NewStyle().Foreground(o.fgBase)
	s.Resource.DefaultTitleFg = o.fgMoreSubtle
	s.Resource.DefaultDescFg = o.fgMostSubtle

	// LSP
	s.LSP.ErrorDiagnostic = base.Foreground(o.error)
	s.LSP.WarningDiagnostic = base.Foreground(o.warningSubtle)
	s.LSP.HintDiagnostic = base.Foreground(o.fgSubtle)
	s.LSP.InfoDiagnostic = base.Foreground(o.info)

	// Files
	s.Files.Path = termstyle.NewStyle().Foreground(o.fgMoreSubtle)
	s.Files.Additions = termstyle.NewStyle().Foreground(o.successMostSubtle)
	s.Files.Deletions = termstyle.NewStyle().Foreground(o.error)
	s.Files.SectionTitle = termstyle.NewStyle().Foreground(o.fgMostSubtle)
	s.Files.EmptyMessage = termstyle.NewStyle().Foreground(o.fgMostSubtle)
	s.Files.TruncationHint = termstyle.NewStyle().Foreground(o.fgMostSubtle)

	// Sidebar
	s.Sidebar.Background = panelBackground
	s.Sidebar.SessionTitle = termstyle.NewStyle().Foreground(o.fgMoreSubtle)
	s.Sidebar.WorkingDir = termstyle.NewStyle().Foreground(o.fgMoreSubtle)
	s.Sidebar.Directory = termstyle.NewStyle().Foreground(blacksite.Pepper).Background(blacksite.Smoke).Bold(true)

	// ModelInfo
	s.ModelInfo.Icon = termstyle.NewStyle().Foreground(o.fgMostSubtle)
	s.ModelInfo.Name = termstyle.NewStyle().Foreground(o.fgBase)
	s.ModelInfo.Provider = termstyle.NewStyle().Foreground(o.fgMoreSubtle)
	s.ModelInfo.ProviderFallback = termstyle.NewStyle().Foreground(o.fgMoreSubtle).PaddingLeft(2)
	s.ModelInfo.Reasoning = termstyle.NewStyle().Foreground(o.fgMostSubtle).PaddingLeft(2)
	s.ModelInfo.TokenCount = termstyle.NewStyle().Foreground(o.fgMostSubtle)
	s.ModelInfo.TokenPercentage = termstyle.NewStyle().Foreground(o.fgMoreSubtle)
	s.ModelInfo.EstimatedUsagePrefix = s.ModelInfo.TokenPercentage
	s.ModelInfo.Cost = termstyle.NewStyle().Foreground(o.fgMoreSubtle)

	// ResourceGroup
	s.Resource.DefaultTitleFg = o.fgMoreSubtle
	s.Resource.DefaultDescFg = o.fgMostSubtle

	// Chat
	messageFocussedBorder := termstyle.Border{
		Left: "▌",
	}

	s.Messages.NoContent = termstyle.NewStyle().Foreground(o.fgBase)
	s.Messages.UserBlurred = s.Messages.NoContent.PaddingLeft(1).BorderLeft(true).
		BorderForeground(o.primary).BorderStyle(termstyle.NormalBorder())
	s.Messages.UserFocused = s.Messages.NoContent.PaddingLeft(1).BorderLeft(true).
		BorderForeground(o.primary).BorderStyle(messageFocussedBorder)
	s.Messages.AssistantBlurred = s.Messages.NoContent.PaddingLeft(2)
	s.Messages.AssistantFocused = s.Messages.NoContent.PaddingLeft(1).BorderLeft(true).
		BorderForeground(o.successMostSubtle).BorderStyle(messageFocussedBorder)
	s.Messages.SummaryBlurred = s.Messages.NoContent.PaddingLeft(1).BorderLeft(true).
		BorderForeground(o.secondary).BorderStyle(termstyle.NormalBorder())
	s.Messages.SummaryFocused = s.Messages.NoContent.PaddingLeft(1).BorderLeft(true).
		BorderForeground(o.secondary).BorderStyle(messageFocussedBorder)
	s.Messages.SummaryHeader = base.Foreground(o.secondary).Bold(true)
	s.Messages.SummaryHint = muted
	s.Messages.Thinking = termstyle.NewStyle().MaxHeight(10)
	s.Messages.ErrorTag = termstyle.NewStyle().Padding(0, 1).
		Background(o.destructive).Foreground(o.onPrimary)
	s.Messages.ErrorTitle = termstyle.NewStyle().Foreground(o.fgSubtle)
	s.Messages.ErrorDetails = termstyle.NewStyle().Foreground(o.fgMostSubtle)

	// Message item styles
	s.Messages.ToolCallFocused = muted.PaddingLeft(1).
		BorderStyle(messageFocussedBorder).
		BorderLeft(true).
		BorderForeground(o.successMostSubtle)
	s.Messages.ToolCallBlurred = muted.PaddingLeft(2)
	// No padding or border for compact tool calls within messages
	s.Messages.ToolCallCompact = muted

	// ANSI 16-color palette (indices 0-7 normal, 8-15 bright). Used to
	// remap raw terminal color codes in command output onto legible
	// colors. See [Styles.ANSI].
	s.ANSI = [16]color.Color{
		o.ansiBlack, o.ansiRed, o.ansiGreen, o.ansiYellow,
		o.ansiBlue, o.ansiMagenta, o.ansiCyan, o.ansiWhite,
		o.ansiBrightBlack, o.ansiBrightRed, o.ansiBrightGreen, o.ansiBrightYellow,
		o.ansiBrightBlue, o.ansiBrightMagenta, o.ansiBrightCyan, o.ansiBrightWhite,
	}

	// Shell (bang mode) item styles.
	s.Messages.ShellBarFocused = termstyle.NewStyle().PaddingLeft(1).
		BorderStyle(messageFocussedBorder).BorderLeft(true).
		BorderForeground(o.primary)
	s.Messages.ShellBarBlurred = termstyle.NewStyle().PaddingLeft(1).BorderLeft(true).
		BorderForeground(o.bgMostVisible).BorderStyle(termstyle.NormalBorder())
	s.Messages.ShellPrompt = base.Foreground(o.primary).Bold(true)
	s.Messages.ShellPromptBlurred = base.Foreground(o.fgMoreSubtle)
	s.Messages.ShellCommand = base.Foreground(o.fgBase)
	s.Messages.ShellOutput = termstyle.NewStyle().Foreground(o.fgSubtle)
	s.Messages.ShellExitCode = termstyle.NewStyle().Foreground(o.destructive)
	s.Messages.ShellTruncation = muted

	s.Messages.SectionHeader = base.PaddingLeft(2)
	s.Messages.AssistantInfoIcon = subtle
	s.Messages.AssistantInfoModel = muted
	s.Messages.AssistantInfoProvider = subtle
	s.Messages.AssistantInfoDuration = subtle
	s.Messages.AssistantCanceled = termstyle.NewStyle().Foreground(o.fgSubtle).Italic(true)

	// Thinking section styles
	s.Messages.ThinkingBox = base.Foreground(o.fgSubtle).Padding(0, 1)
	s.Messages.ThinkingTruncationHint = base.Foreground(o.info)
	s.Messages.ThinkingFooterTitle = base.Foreground(o.fgSubtle).PaddingLeft(1)
	s.Messages.ThinkingFooterDuration = base.Foreground(o.info)

	// Text selection & transcript search highlights.
	s.TextSelection = termstyle.NewStyle().Foreground(o.onPrimary).Background(o.primary)
	s.SearchMatch = termstyle.NewStyle().Foreground(termstyle.Color("#F5E6B8")).Background(termstyle.Color("#4A3B12"))
	s.SearchMatchActive = termstyle.NewStyle().Foreground(termstyle.Color("#141418")).Background(termstyle.Color("#E5B53B")).Bold(true)

	// Dialog styles
	s.Dialog.Title = base.Padding(0, 1).Foreground(o.primary)
	s.Dialog.TitleText = base.Foreground(o.primary)
	s.Dialog.TitleError = base.Foreground(o.destructive)
	s.Dialog.TitleAccent = base.Foreground(o.success).Bold(true)
	s.Dialog.TitleLineBase = termstyle.NewStyle()
	s.Dialog.TitleGradFromColor = o.primary
	s.Dialog.TitleGradToColor = o.secondary

	// Dialog.ListItem (commands, reasoning, models). The info column holds
	// secondary hints like keybind shortcuts, so mute it when blurred and
	// keep it readable on the focused row.
	s.Dialog.ListItem.InfoBlurred = termstyle.NewStyle().Foreground(o.fgMostSubtle)
	s.Dialog.ListItem.InfoFocused = termstyle.NewStyle().Foreground(o.fgBase)

	// Dialog.Models
	s.Dialog.Models.ConfiguredText = termstyle.NewStyle().Foreground(o.fgMostSubtle)

	// Dialog.Permissions
	s.Dialog.Permissions.KeyText = termstyle.NewStyle().Foreground(o.fgMoreSubtle)
	s.Dialog.Permissions.ValueText = termstyle.NewStyle().Foreground(o.fgBase)
	s.Dialog.Permissions.ParamsBg = panelBackground

	// Dialog.Quit
	s.Dialog.Quit.Content = termstyle.NewStyle().Foreground(o.fgBase)
	s.Dialog.Quit.Hint = termstyle.NewStyle().Foreground(o.fgMostSubtle)
	s.Dialog.Quit.Frame = termstyle.NewStyle().BorderForeground(o.primary).Border(termstyle.RoundedBorder()).Padding(1, 2)
	s.Dialog.View = base.Border(termstyle.RoundedBorder()).BorderForeground(o.primary)
	s.Dialog.PrimaryText = base.Padding(0, 1).Foreground(o.primary)
	s.Dialog.SecondaryText = base.Padding(0, 1).Foreground(o.fgMostSubtle)
	s.Dialog.HelpView = base.Padding(0, 1).AlignHorizontal(termstyle.Left)
	s.Dialog.Help.ShortKey = base.Foreground(o.fgMoreSubtle)
	s.Dialog.Help.ShortDesc = base.Foreground(o.fgMostSubtle)
	s.Dialog.Help.ShortSeparator = base.Foreground(o.separator)
	s.Dialog.Help.Ellipsis = base.Foreground(o.separator)
	s.Dialog.Help.FullKey = base.Foreground(o.fgMoreSubtle)
	s.Dialog.Help.FullDesc = base.Foreground(o.fgMostSubtle)
	s.Dialog.Help.FullSeparator = base.Foreground(o.separator)
	s.Dialog.NormalItem = base.Padding(0, 1).Foreground(o.fgBase)
	s.Dialog.SelectedItem = base.Padding(0, 1).Background(o.primary).Foreground(o.onPrimary)
	s.Dialog.InputPrompt = base.Margin(1, 1)

	s.Dialog.List = base.Margin(0, 0, 1, 0)
	s.Dialog.ContentPanel = base.Background(panelBackground).Foreground(o.fgBase).Padding(1, 2)
	s.Dialog.ContentPanelBg = panelBackground
	s.Dialog.CommandPanel = base.Background(panelBackground).Foreground(o.fgBase).Padding(0, 1)
	s.Dialog.TerminalPanel = base.Background(o.ansiBlack).Foreground(o.fgBase).Border(termstyle.NormalBorder()).BorderForeground(o.fgMostSubtle).Padding(0, 1)
	s.Dialog.TerminalPanelFocused = s.Dialog.TerminalPanel.BorderForeground(o.primary)
	s.Dialog.TaskStatus.Pending = base.Foreground(o.fgMoreSubtle)
	s.Dialog.TaskStatus.Running = base.Foreground(o.busy)
	s.Dialog.TaskStatus.Completed = base.Foreground(o.success)
	s.Dialog.TaskStatus.Failed = base.Foreground(o.error)
	s.Dialog.TaskStatus.Killed = base.Foreground(o.warningSubtle)
	s.Dialog.TaskStatus.Lost = base.Foreground(o.destructive)
	s.Dialog.Spinner = base.Foreground(o.secondary)
	s.Dialog.ScrollbarThumb = base.Foreground(o.secondary)
	s.Dialog.ScrollbarTrack = base.Foreground(o.separator)

	s.Dialog.ImagePreview = termstyle.NewStyle().Padding(0, 1).Foreground(o.fgMostSubtle)

	// API key input dialog
	s.Dialog.APIKey.Spinner = base.Foreground(o.success)

	// OAuth dialog
	s.Dialog.OAuth.Spinner = base.Foreground(o.successMoreSubtle)
	s.Dialog.OAuth.Instructions = termstyle.NewStyle().Foreground(o.fgBase)
	s.Dialog.OAuth.UserCode = termstyle.NewStyle().Bold(true).Foreground(o.fgBase)
	s.Dialog.OAuth.Success = termstyle.NewStyle().Foreground(o.successMoreSubtle)
	s.Dialog.OAuth.Link = termstyle.NewStyle().Foreground(o.successMostSubtle).Underline(true)
	s.Dialog.OAuth.Enter = termstyle.NewStyle().Foreground(o.keyword)
	s.Dialog.OAuth.ErrorText = termstyle.NewStyle().Foreground(o.error)
	s.Dialog.OAuth.StatusText = termstyle.NewStyle().Foreground(o.fgMoreSubtle)
	s.Dialog.OAuth.UserCodeBg = o.bgLeastVisible

	s.Dialog.Arguments.Content = base.Padding(1)
	s.Dialog.Arguments.Description = base.MarginBottom(1).MaxHeight(3)
	s.Dialog.Arguments.InputLabelBlurred = base.Foreground(o.fgMoreSubtle)
	s.Dialog.Arguments.InputLabelFocused = base.Bold(true)
	s.Dialog.Arguments.InputRequiredMarkBlurred = base.Foreground(o.fgMoreSubtle).SetString("*")
	s.Dialog.Arguments.InputRequiredMarkFocused = base.Foreground(o.primary).Bold(true).SetString("*")

	s.Dialog.Sessions.DeletingTitle = s.Dialog.Title.Foreground(o.destructive)
	s.Dialog.Sessions.DeletingView = s.Dialog.View.BorderForeground(o.destructive)
	s.Dialog.Sessions.DeletingMessage = base.Padding(1)
	s.Dialog.Sessions.DeletingTitleGradientFromColor = o.destructive
	s.Dialog.Sessions.DeletingTitleGradientToColor = o.primary
	s.Dialog.Sessions.DeletingItemBlurred = s.Dialog.NormalItem.Foreground(o.fgMostSubtle)
	s.Dialog.Sessions.DeletingItemFocused = s.Dialog.SelectedItem.Background(o.destructive).Foreground(o.onPrimary)

	s.Dialog.Sessions.RenamingingTitle = s.Dialog.Title.Foreground(o.warningSubtle)
	s.Dialog.Sessions.RenamingView = s.Dialog.View.BorderForeground(o.warningSubtle)
	s.Dialog.Sessions.RenamingingMessage = base.Padding(1)
	s.Dialog.Sessions.RenamingTitleGradientFromColor = o.warningSubtle
	s.Dialog.Sessions.RenamingTitleGradientToColor = o.accent
	s.Dialog.Sessions.RenamingItemBlurred = s.Dialog.NormalItem.Foreground(o.fgMostSubtle)
	s.Dialog.Sessions.RenamingingItemFocused = s.Dialog.SelectedItem.UnsetBackground().UnsetForeground()
	s.Dialog.Sessions.RenamingPlaceholder = base.Foreground(o.fgMoreSubtle)
	s.Dialog.Sessions.InfoBlurred = termstyle.NewStyle().Foreground(o.fgMostSubtle)
	s.Dialog.Sessions.InfoFocused = termstyle.NewStyle().Foreground(o.fgBase)

	s.Status.Help = termstyle.NewStyle().Padding(0, 1)
	s.Status.SuccessIndicator = base.Foreground(o.bgLessVisible).Background(o.success).Padding(0, 1).Bold(true).SetString("OKAY!")
	s.Status.InfoIndicator = s.Status.SuccessIndicator
	s.Status.UpdateIndicator = s.Status.SuccessIndicator.SetString("HEY!")
	s.Status.WarnIndicator = s.Status.SuccessIndicator.Foreground(o.bgMostVisible).Background(o.warning).SetString("WARNING")
	s.Status.ErrorIndicator = s.Status.SuccessIndicator.Foreground(o.bgBase).Background(o.destructive).SetString("ERROR")
	s.Status.SuccessMessage = base.Foreground(o.bgLessVisible).Background(o.successMostSubtle).Padding(0, 1)
	s.Status.InfoMessage = s.Status.SuccessMessage
	s.Status.UpdateMessage = s.Status.SuccessMessage
	s.Status.WarnMessage = s.Status.SuccessMessage.Foreground(o.bgMostVisible).Background(o.warningSubtle)
	s.Status.ErrorMessage = s.Status.SuccessMessage.Foreground(o.onPrimary).Background(o.error)

	// Completions styles
	s.Completions.Normal = base.Background(panelBackground).Foreground(o.fgBase)
	s.Completions.Focused = base.Background(o.primary).Foreground(o.onPrimary)
	s.Completions.Match = base.Underline(true)

	// Attachments styles
	attachmentIconStyle := base.Foreground(o.bgLessVisible).Background(o.success).Padding(0, 1)
	s.Attachments.Image = attachmentIconStyle.SetString(ImageIcon)
	s.Attachments.Text = attachmentIconStyle.SetString(TextIcon)
	s.Attachments.Skill = attachmentIconStyle.SetString(SkillIcon)
	s.Attachments.Normal = base.Padding(0, 1).Background(o.fgMoreSubtle).Foreground(o.fgBase)
	// Remove and Deleting share the same slot on the right side of a chip
	// and must keep the same geometry so toggling delete-mode doesn't
	// shift the chips. Padding(0, 1) puts a colored cell on each side of the
	// glyph so it isn't flush against the box edge, while MarginRight(1)
	// keeps a transparent gap between adjacent chips.
	s.Attachments.Remove = base.Padding(0, 1).MarginRight(1).Background(panelBackground).Foreground(o.fgSubtle).SetString(RemoveIcon)
	s.Attachments.Deleting = base.Padding(0, 1).MarginRight(1).Bold(true).Background(o.destructive).Foreground(o.fgBase)

	// Pills styles
	s.Pills.Base = base.Padding(0, 1)
	s.Pills.Focused = base.Padding(0, 1).BorderStyle(termstyle.RoundedBorder()).BorderForeground(o.bgMostVisible)
	s.Pills.QueueItemPrefix = termstyle.NewStyle().Foreground(o.fgMoreSubtle).SetString("  •")
	s.Pills.QueueItemText = termstyle.NewStyle().Foreground(o.fgMoreSubtle)
	s.Pills.QueueLabel = termstyle.NewStyle().Foreground(o.fgBase)
	s.Pills.QueueIconBase = termstyle.NewStyle().Foreground(o.fgBase)
	s.Pills.QueueGradFromColor = o.error
	s.Pills.QueueGradToColor = o.secondary
	s.Pills.TodoLabel = termstyle.NewStyle().Foreground(o.fgBase)
	s.Pills.TodoProgress = termstyle.NewStyle().Foreground(o.fgMoreSubtle)
	s.Pills.TodoCurrentTask = termstyle.NewStyle().Foreground(o.fgMostSubtle)
	s.Pills.TodoSpinner = termstyle.NewStyle().Foreground(o.successMostSubtle)
	s.Pills.HelpKey = termstyle.NewStyle().Foreground(o.fgMoreSubtle)
	s.Pills.HelpText = termstyle.NewStyle().Foreground(o.fgMostSubtle)
	s.Pills.Area = base

	return s
}
