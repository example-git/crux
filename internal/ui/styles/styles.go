// Package styles define styling and theming for the project.
package styles

import (
	"fmt"
	"image/color"
	"strings"

	"github.com/alecthomas/chroma/v2"
	"github.com/example-git/crux/foundation/mdrender/ansi"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/termstyle"
	"github.com/example-git/crux/foundation/tuiwidgets/filepicker"
	"github.com/example-git/crux/foundation/tuiwidgets/help"
	"github.com/example-git/crux/foundation/tuiwidgets/textarea"
	"github.com/example-git/crux/foundation/tuiwidgets/textinput"
	"github.com/example-git/crux/internal/ui/diffview"
)

const (
	CheckIcon   string = "✓"
	SpinnerIcon string = "⋯"
	LoadingIcon string = "⟳"
	ModelIcon   string = "◇"

	ArrowRightIcon string = "→"

	ToolPending string = "●"
	ToolSuccess string = "✓"
	ToolError   string = "×"

	RadioOn  string = "◉"
	RadioOff string = "○"

	BorderThin  string = "│"
	BorderThick string = "▌"

	SectionSeparator string = "─"

	TodoCompletedIcon  string = "✓"
	TodoPendingIcon    string = "•"
	TodoInProgressIcon string = "→"

	ImageIcon  string = "■"
	TextIcon   string = "≡"
	SkillIcon  string = "▲"
	RemoveIcon string = "✕"

	ScrollbarThumb string = "┃"
	ScrollbarTrack string = "│"

	LSPErrorIcon   string = "E"
	LSPWarningIcon string = "W"
	LSPInfoIcon    string = "I"
	LSPHintIcon    string = "H"
)

const (
	defaultMargin     = 2
	defaultListIndent = 2
)

type Styles struct {
	// ANSI holds the 16 standard ANSI colors (0-7 normal, 8-15 bright)
	// used to remap legible colors onto raw terminal output, such as the
	// output of bang-mode shell commands. Terminal programs emit the
	// basic 16-color SGR codes (red, green, blue, …) and leave the actual
	// colors up to the terminal; without this palette they fall through
	// to the user's terminal defaults, which are often illegible on
	// Crux's background. Defining them here keeps output readable and
	// on-brand regardless of terminal configuration.
	ANSI            [16]color.Color
	PanelBackground color.Color
	TaskPanel       struct {
		OutputBackground   color.Color
		OutputForeground   color.Color
		ControlsBackground color.Color
		Title              termstyle.Style
		Metadata           termstyle.Style
	}

	// Header
	Header struct {
		Diagonals         termstyle.Style // Style for diagonal separators (╱)
		Percentage        termstyle.Style // Style for context percentage
		Keystroke         termstyle.Style // Style for keystroke hints (e.g., "ctrl+d")
		KeystrokeTip      termstyle.Style // Style for keystroke action text (e.g., "open", "close")
		WorkingDir        termstyle.Style // Style for current working directory
		Separator         termstyle.Style // Style for separator dots (•)
		Wrapper           termstyle.Style // Outer container for the entire header row
		LogoGradCanvas    termstyle.Style // Canvas for the compact "CRUX" gradient
		LogoGradFromColor color.Color     // "CRUX" wordmark gradient start
		LogoGradToColor   color.Color     // "CRUX" wordmark gradient end
	}

	CompactDetails struct {
		View    termstyle.Style
		Version termstyle.Style
		Title   termstyle.Style
	}

	// Tool calls
	ToolCallSuccess termstyle.Style

	// Text selection & transcript search highlights
	TextSelection     termstyle.Style
	SearchMatch       termstyle.Style
	SearchMatchActive termstyle.Style

	// Markdown & Chroma
	Markdown         ansi.StyleConfig
	QuietMarkdown    ansi.StyleConfig
	ThinkingMarkdown ansi.StyleConfig

	// Inputs
	TextInput textinput.Styles

	// Help
	Help help.Styles

	// Diff
	Diff diffview.Style

	// FilePicker
	FilePicker filepicker.Styles

	// Buttons
	Button struct {
		Focused  termstyle.Style
		Blurred  termstyle.Style
		Hovered  termstyle.Style
		Negative termstyle.Style // Selected negative/destructive action.
	}

	// Editor
	Editor struct {
		Textarea       textarea.Styles
		Background     color.Color
		DeliveryBadges map[string]termstyle.Style

		// Normal mode prompt (default "::: ").
		PromptNormalFocused termstyle.Style
		PromptNormalBlurred termstyle.Style

		// YOLO mode prompt (" ! " icon + ":::" dots).
		PromptYoloIconFocused termstyle.Style
		PromptYoloIconBlurred termstyle.Style
		PromptYoloDotsFocused termstyle.Style
		PromptYoloDotsBlurred termstyle.Style

		PromptPlanIconFocused termstyle.Style
		PromptPlanIconBlurred termstyle.Style
		PromptPlanDotsFocused termstyle.Style
		PromptPlanDotsBlurred termstyle.Style

		// Bang mode prompt (" ! " icon + ":::" dots, Turtle color).
		PromptBangIconFocused termstyle.Style
		PromptBangIconBlurred termstyle.Style
		PromptBangDotsFocused termstyle.Style
		PromptBangDotsBlurred termstyle.Style

		// Question mode prompt (" ? " icon + ":::" dots).
		PromptQuestionIconFocused termstyle.Style
		PromptQuestionIconBlurred termstyle.Style

		// Question choice styling.
		QuestionSelected   termstyle.Style // Active choice text (Dolly).
		QuestionUnselected termstyle.Style // Inactive header text (Sash).
		QuestionBody       termstyle.Style // Description/body text.
		QuestionConfirm    termstyle.Style // Confirm tab title (primary).
		QuestionNote       termstyle.Style // Saved note text (dimmer than body).
		QuestionCursorBar  termstyle.Style // Active cursor indicator bar.
		QuestionRadioOn    termstyle.Style // Selected single-choice radio.
		QuestionRadioOff   termstyle.Style // Unselected single-choice radio.
		QuestionCheckOn    termstyle.Style // Checked multi-choice indicator.
		QuestionCheckOff   termstyle.Style // Unchecked multi-choice indicator.
		TasksTab           termstyle.Style
	}

	// Radio
	Radio struct {
		On    termstyle.Style
		Off   termstyle.Style
		Label termstyle.Style // Text next to a radio button
	}

	// Tabs for batch question forms. Uses uv types for direct
	// screen rendering without lipgloss.
	Tab struct {
		ActiveBorder          termbuf.Border
		InactiveBorder        termbuf.Border
		ActiveBorderBlurred   termbuf.Border
		InactiveBorderBlurred termbuf.Border
		ActiveStyle           termbuf.Style
		InactiveStyle         termbuf.Style
	}

	// Background
	Background color.Color

	// Logo
	Logo struct {
		FieldColor         color.Color
		TitleColorA        color.Color
		TitleColorB        color.Color
		VersionColor       color.Color
		SmallDiagonals     termstyle.Style // Diagonal line fill in SmallRender
		GradCanvas         termstyle.Style // Blank canvas for gradient painting
		SmallGradFromColor color.Color     // Small "Crux" wordmark gradient start
		SmallGradToColor   color.Color     // Small "Crux" wordmark gradient end
	}

	// Working indicator gradient (spinners/shimmers on assistant "thinking",
	// tool-call pending, CLI generating, startup).
	WorkingGradFromColor color.Color
	WorkingGradToColor   color.Color
	WorkingLabelColor    color.Color // Label text color next to the indicator
	WorkingTimerColor    color.Color // Elapsed timer suffix color
	RetryLabelColor      color.Color

	// Section Title
	Section struct {
		Title termstyle.Style
		Line  termstyle.Style
	}

	// Initialize
	Initialize struct {
		Header  termstyle.Style
		Content termstyle.Style
		Accent  termstyle.Style
	}

	// LSP
	LSP struct {
		ErrorDiagnostic   termstyle.Style
		WarningDiagnostic termstyle.Style
		HintDiagnostic    termstyle.Style
		InfoDiagnostic    termstyle.Style
	}

	// Sidebar
	Sidebar struct {
		Background   color.Color
		SessionTitle termstyle.Style // Current session title at top of sidebar
		WorkingDir   termstyle.Style // Working directory path (PrettyPath)
		Directory    termstyle.Style // Highlighted, single-row session directory
	}

	// ModelInfo (model name, provider, reasoning, token/cost summary)
	ModelInfo struct {
		Icon                 termstyle.Style // Model icon (◇)
		Name                 termstyle.Style // Model name text
		Provider             termstyle.Style // "via <provider>" text
		ProviderFallback     termstyle.Style // Provider on its own second line
		Reasoning            termstyle.Style // Reasoning effort text
		TokenCount           termstyle.Style // "(42K)" token count
		TokenPercentage      termstyle.Style // "42%" percent of context window
		EstimatedUsagePrefix termstyle.Style // "~" prefix for estimated usage
		Cost                 termstyle.Style // "$0.42" cost readout
	}

	// Resource styles the LSP/MCP/skills sidebar lists: their heading,
	// each row's status icon, name, status text, and truncation hints.
	Resource struct {
		Heading         termstyle.Style // Section header ("LSPs", "MCPs", "Skills")
		Name            termstyle.Style // Resource name (e.g. "gopls")
		StatusText      termstyle.Style // Row status description (e.g. "starting...")
		OfflineIcon     termstyle.Style // Offline/unstarted/stopped status icon
		DisabledIcon    termstyle.Style // Disabled status icon
		BusyIcon        termstyle.Style // Busy/starting status icon
		ErrorIcon       termstyle.Style // Error status icon
		OnlineIcon      termstyle.Style // Online/ready status icon
		NeedsAuthIcon   termstyle.Style // Needs authentication status icon
		AdditionalText  termstyle.Style // "None" and "…and N more" text
		CapabilityCount termstyle.Style // "N tools" / "N prompts" / "N resources"
		RowTitleBase    termstyle.Style // Base style applied over row titles in common.Status
		RowDescBase     termstyle.Style // Base style applied over row descriptions in common.Status
		DefaultTitleFg  color.Color     // Default title color when opt is zero
		DefaultDescFg   color.Color     // Default description color when opt is zero
	}

	// Files
	Files struct {
		Path           termstyle.Style
		Additions      termstyle.Style
		Deletions      termstyle.Style
		SectionTitle   termstyle.Style // "Modified Files" heading
		EmptyMessage   termstyle.Style // "None" placeholder when no files
		TruncationHint termstyle.Style // "…and N more" message
	}

	// Chat
	// Messages - chat message item styles
	Messages struct {
		UserBlurred      termstyle.Style
		UserFocused      termstyle.Style
		AssistantBlurred termstyle.Style
		AssistantFocused termstyle.Style
		SummaryBlurred   termstyle.Style
		SummaryFocused   termstyle.Style
		SummaryHeader    termstyle.Style
		SummaryHint      termstyle.Style
		NoContent        termstyle.Style
		Thinking         termstyle.Style
		ErrorTag         termstyle.Style
		ErrorTitle       termstyle.Style
		ErrorDetails     termstyle.Style
		ToolCallFocused  termstyle.Style
		ToolCallCompact  termstyle.Style
		ToolCallBlurred  termstyle.Style

		// Shell (bang mode) item styles.
		ShellBarFocused    termstyle.Style // Left vertical bar when focused.
		ShellBarBlurred    termstyle.Style // Left vertical bar when blurred.
		ShellPrompt        termstyle.Style // "$" prompt symbol (focused).
		ShellPromptBlurred termstyle.Style // "$" prompt symbol (blurred).
		ShellCommand       termstyle.Style // Command text (syntax-highlighted).
		ShellOutput        termstyle.Style // Plain output text.
		ShellExitCode      termstyle.Style // Non-zero exit code indicator.
		ShellTruncation    termstyle.Style // "N more lines" hint.
		SectionHeader      termstyle.Style

		// Thinking section styles
		ThinkingBox            termstyle.Style
		ThinkingTruncationHint termstyle.Style // "… (N lines hidden)" hint
		ThinkingFooterTitle    termstyle.Style // "Thought for" text
		ThinkingFooterDuration termstyle.Style // Duration value
		AssistantInfoIcon      termstyle.Style
		AssistantInfoModel     termstyle.Style
		AssistantInfoProvider  termstyle.Style
		AssistantInfoDuration  termstyle.Style
		AssistantCanceled      termstyle.Style // Italic "Canceled" footer
	}

	// Tool - styles for tool call rendering
	Tool struct {
		// Icon styles with tool status
		IconPending   termstyle.Style
		IconSuccess   termstyle.Style
		IconError     termstyle.Style
		IconCancelled termstyle.Style

		// Tool name styles
		NameNormal termstyle.Style // Top-level tool name
		NameNested termstyle.Style // Nested child tool name (inside Agent/Agentic Fetch)

		// Parameter list styles
		ParamMain termstyle.Style
		ParamKey  termstyle.Style

		// Content rendering styles
		ContentLine           termstyle.Style // Individual content line with background and width
		ContentTruncation     termstyle.Style // Truncation message "… (N lines)"
		ContentCodeLine       termstyle.Style // Code line with background and width
		ContentCodeTruncation termstyle.Style // Code truncation message with bgBase
		ContentCodeBg         color.Color     // Background color for syntax highlighting
		Body                  termstyle.Style // Body content padding (PaddingLeft(2))
		SummaryPanel          termstyle.Style
		SummaryText           termstyle.Style
		SummaryTitle          termstyle.Style
		SummaryMeta           termstyle.Style
		SummaryHint           termstyle.Style
		SummaryMatch          termstyle.Style

		// Deprecated - kept for backward compatibility
		ContentBg         termstyle.Style // Content background
		ContentText       termstyle.Style // Content text
		ContentLineNumber termstyle.Style // Line numbers in code

		// State message styles
		StateWaiting   termstyle.Style // "Waiting for tool response..."
		StateCancelled termstyle.Style // "Canceled."

		// Error styles
		ErrorTag     termstyle.Style // ERROR tag
		ErrorMessage termstyle.Style // Error message text

		// Warning styles (used for permission denied)
		WarnTag     termstyle.Style // WARN tag
		WarnMessage termstyle.Style // Warning message text

		// Diff styles
		DiffTruncation termstyle.Style // Diff truncation message with padding

		// Multi-edit note styles
		NoteTag     termstyle.Style // NOTE tag (yellow background)
		NoteMessage termstyle.Style // Note message text

		// Job header styles (for bash jobs)
		JobIconPending termstyle.Style // Pending job icon (green dark)
		JobIconError   termstyle.Style // Error job icon (red dark)
		JobIconSuccess termstyle.Style // Success job icon (green)
		JobToolName    termstyle.Style // Job tool name "Bash" (blue)
		JobAction      termstyle.Style // Action text (Start, Output, Kill)
		JobPID         termstyle.Style // PID text
		JobDescription termstyle.Style // Description text

		// Agent task styles
		AgentTaskTag termstyle.Style // Agent task tag (blue background, bold)
		AgentPrompt  termstyle.Style // Agent prompt text

		// Agentic fetch styles
		AgenticFetchPromptTag termstyle.Style // Agentic fetch prompt tag (green background, bold)

		// Todo styles
		TodoRatio          termstyle.Style // Todo ratio (e.g., "2/5")
		TodoCompletedIcon  termstyle.Style // Completed todo icon
		TodoInProgressIcon termstyle.Style // In-progress todo icon
		TodoPendingIcon    termstyle.Style // Pending todo icon
		TodoStatusNote     termstyle.Style // " · completed N" / " · starting task" trailing note
		TodoItem           termstyle.Style // Default body text for todo list items
		TodoJustStarted    termstyle.Style // Text of the just-started todo in tool-call bodies

		// MCP tools
		MCPName     termstyle.Style // The mcp name
		MCPToolName termstyle.Style // The mcp tool name
		MCPArrow    termstyle.Style // The mcp arrow icon

		// Images and external resources
		ResourceLoadedText      termstyle.Style
		ResourceLoadedIndicator termstyle.Style
		ResourceName            termstyle.Style
		ResourceSize            termstyle.Style
		MediaType               termstyle.Style

		// Hooks
		HookLabel        termstyle.Style // "Hook" label
		HookName         termstyle.Style // Hook command name
		HookMatcher      termstyle.Style // Matcher regex pattern
		HookArrow        termstyle.Style // Arrow indicator
		HookDetail       termstyle.Style // Decision detail text
		HookOK           termstyle.Style // "OK" status
		HookDenied       termstyle.Style // "Denied" status
		HookDeniedLabel  termstyle.Style // "Hook" label when denied
		HookDeniedReason termstyle.Style // Denied reason text
		HookRewrote      termstyle.Style // "Rewrote Input" indicator

		// Action verb colors for tool-call headers.
		ActionCreate  termstyle.Style // Constructive actions (e.g. "Add", "Create")
		ActionDestroy termstyle.Style // Destructive actions (e.g. "Remove", "Delete")

		// Tool result helpers.
		ResultEmpty      termstyle.Style // "No results" placeholder
		ResultTruncation termstyle.Style // "… and N more" truncation line
		ResultItemName   termstyle.Style // Item name (left column in result lists)
		ResultItemDesc   termstyle.Style // Item description (right column)
	}

	// Dialog styles
	Dialog struct {
		Title              termstyle.Style
		TitleText          termstyle.Style
		TitleError         termstyle.Style
		TitleAccent        termstyle.Style
		TitleLineBase      termstyle.Style // Base for the gradient ╱╱╱ next to dialog titles
		TitleGradFromColor color.Color     // Default dialog title ╱╱╱ gradient start
		TitleGradToColor   color.Color     // Default dialog title ╱╱╱ gradient end
		// View is the main content area style.
		View          termstyle.Style
		PrimaryText   termstyle.Style
		SecondaryText termstyle.Style
		// HelpView is the line that contains the help.
		HelpView termstyle.Style
		Help     struct {
			Ellipsis       termstyle.Style
			ShortKey       termstyle.Style
			ShortDesc      termstyle.Style
			ShortSeparator termstyle.Style
			FullKey        termstyle.Style
			FullDesc       termstyle.Style
			FullSeparator  termstyle.Style
		}

		NormalItem   termstyle.Style
		SelectedItem termstyle.Style
		InputPrompt  termstyle.Style

		List termstyle.Style

		Spinner termstyle.Style

		// ContentPanel is used for content blocks with subtle background.
		ContentPanel         termstyle.Style
		ContentPanelBg       color.Color // Background color for ContentPanel syntax highlighting.
		CommandPanel         termstyle.Style
		TerminalPanel        termstyle.Style
		TerminalPanelFocused termstyle.Style
		TaskStatus           struct {
			Pending   termstyle.Style
			Running   termstyle.Style
			Completed termstyle.Style
			Failed    termstyle.Style
			Killed    termstyle.Style
			Lost      termstyle.Style
		}

		// Scrollbar styles for scrollable content.
		ScrollbarThumb termstyle.Style
		ScrollbarTrack termstyle.Style

		// Arguments
		Arguments struct {
			Content                  termstyle.Style
			Description              termstyle.Style
			InputLabelBlurred        termstyle.Style
			InputLabelFocused        termstyle.Style
			InputRequiredMarkBlurred termstyle.Style
			InputRequiredMarkFocused termstyle.Style
		}

		// ListItem styles the info-text rendered alongside list items (commands,
		// models, reasoning options). Sessions have their own overrides below.
		ListItem struct {
			InfoBlurred termstyle.Style
			InfoFocused termstyle.Style
		}

		Models struct {
			ConfiguredText termstyle.Style // "Configured" badge shown on the ModelGroup header
		}

		Permissions struct {
			KeyText   termstyle.Style // Left key cell of a key/value row
			ValueText termstyle.Style // Right value cell of a key/value row
			ParamsBg  color.Color     // Background color behind highlighted JSON parameters
		}

		Quit struct {
			Content termstyle.Style // Wrapper for the quit dialog's inner content
			Hint    termstyle.Style // Style for quit hint
			Frame   termstyle.Style // Outer rounded border framing the quit dialog
		}

		APIKey struct {
			Spinner termstyle.Style // Loading spinner while validating the key
		}

		OAuth struct {
			Spinner      termstyle.Style // Loading spinner
			Instructions termstyle.Style // Emphasized instruction text
			UserCode     termstyle.Style // Prominent user code display
			Success      termstyle.Style // Positive status text (e.g. "Authentication successful!")
			Link         termstyle.Style // Underlined verification URL
			Enter        termstyle.Style // "enter" keyword highlight in instructions
			ErrorText    termstyle.Style // Error message when authentication fails
			StatusText   termstyle.Style // Narrative status text ("Initializing...", "Verifying...", etc.)
			UserCodeBg   color.Color     // Background color of the centered user-code box
		}

		ImagePreview termstyle.Style

		Sessions struct {
			// styles for when we are in delete mode
			DeletingView                   termstyle.Style
			DeletingItemFocused            termstyle.Style
			DeletingItemBlurred            termstyle.Style
			DeletingTitle                  termstyle.Style
			DeletingMessage                termstyle.Style
			DeletingTitleGradientFromColor color.Color
			DeletingTitleGradientToColor   color.Color

			// styles for when we are in update mode
			RenamingView                   termstyle.Style
			RenamingingItemFocused         termstyle.Style
			RenamingItemBlurred            termstyle.Style
			RenamingingTitle               termstyle.Style
			RenamingingMessage             termstyle.Style
			RenamingTitleGradientFromColor color.Color
			RenamingTitleGradientToColor   color.Color
			RenamingPlaceholder            termstyle.Style

			InfoBlurred termstyle.Style // Timestamp text on unfocused session items
			InfoFocused termstyle.Style // Timestamp text on the focused session item
		}
	}

	// Status bar and help
	Status struct {
		Help termstyle.Style

		ErrorIndicator   termstyle.Style
		WarnIndicator    termstyle.Style
		InfoIndicator    termstyle.Style
		UpdateIndicator  termstyle.Style
		SuccessIndicator termstyle.Style

		ErrorMessage   termstyle.Style
		WarnMessage    termstyle.Style
		InfoMessage    termstyle.Style
		UpdateMessage  termstyle.Style
		SuccessMessage termstyle.Style
	}

	// Completions popup styles
	Completions struct {
		Normal  termstyle.Style
		Focused termstyle.Style
		Match   termstyle.Style
	}

	// Attachments styles
	Attachments struct {
		Normal   termstyle.Style
		Image    termstyle.Style
		Text     termstyle.Style
		Skill    termstyle.Style
		Remove   termstyle.Style
		Deleting termstyle.Style
	}

	// Pills styles for todo/queue pills
	Pills struct {
		Base               termstyle.Style // Base pill style with padding
		Focused            termstyle.Style // Pill with visible rounded border
		QueueItemPrefix    termstyle.Style // Prefix for queue list items
		QueueItemText      termstyle.Style // Queue list item body text
		QueueLabel         termstyle.Style // "N Queued" label text
		QueueIconBase      termstyle.Style // Base style for queue gradient triangles
		QueueGradFromColor color.Color     // Start color for queue indicator gradient
		QueueGradToColor   color.Color     // End color for queue indicator gradient
		TodoLabel          termstyle.Style // "To-Do" label
		TodoProgress       termstyle.Style // Todo ratio (e.g. "2/5")
		TodoCurrentTask    termstyle.Style // Current in-progress task name
		TodoSpinner        termstyle.Style // Todo spinner style
		HelpKey            termstyle.Style // Keystroke hint style
		HelpText           termstyle.Style // Help action text style
		Area               termstyle.Style // Pills area container
	}
}

// ChromaTheme converts the current markdown chroma styles to a chroma
// StyleEntries map.
func (s *Styles) ChromaTheme() chroma.StyleEntries {
	rules := s.Markdown.CodeBlock

	return chroma.StyleEntries{
		chroma.Text:                chromaStyle(rules.Chroma.Text),
		chroma.Error:               chromaStyle(rules.Chroma.Error),
		chroma.Comment:             chromaStyle(rules.Chroma.Comment),
		chroma.CommentPreproc:      chromaStyle(rules.Chroma.CommentPreproc),
		chroma.Keyword:             chromaStyle(rules.Chroma.Keyword),
		chroma.KeywordReserved:     chromaStyle(rules.Chroma.KeywordReserved),
		chroma.KeywordNamespace:    chromaStyle(rules.Chroma.KeywordNamespace),
		chroma.KeywordType:         chromaStyle(rules.Chroma.KeywordType),
		chroma.Operator:            chromaStyle(rules.Chroma.Operator),
		chroma.Punctuation:         chromaStyle(rules.Chroma.Punctuation),
		chroma.Name:                chromaStyle(rules.Chroma.Name),
		chroma.NameBuiltin:         chromaStyle(rules.Chroma.NameBuiltin),
		chroma.NameTag:             chromaStyle(rules.Chroma.NameTag),
		chroma.NameAttribute:       chromaStyle(rules.Chroma.NameAttribute),
		chroma.NameClass:           chromaStyle(rules.Chroma.NameClass),
		chroma.NameConstant:        chromaStyle(rules.Chroma.NameConstant),
		chroma.NameDecorator:       chromaStyle(rules.Chroma.NameDecorator),
		chroma.NameException:       chromaStyle(rules.Chroma.NameException),
		chroma.NameFunction:        chromaStyle(rules.Chroma.NameFunction),
		chroma.NameOther:           chromaStyle(rules.Chroma.NameOther),
		chroma.Literal:             chromaStyle(rules.Chroma.Literal),
		chroma.LiteralNumber:       chromaStyle(rules.Chroma.LiteralNumber),
		chroma.LiteralDate:         chromaStyle(rules.Chroma.LiteralDate),
		chroma.LiteralString:       chromaStyle(rules.Chroma.LiteralString),
		chroma.LiteralStringEscape: chromaStyle(rules.Chroma.LiteralStringEscape),
		chroma.GenericDeleted:      chromaStyle(rules.Chroma.GenericDeleted),
		chroma.GenericEmph:         chromaStyle(rules.Chroma.GenericEmph),
		chroma.GenericInserted:     chromaStyle(rules.Chroma.GenericInserted),
		chroma.GenericStrong:       chromaStyle(rules.Chroma.GenericStrong),
		chroma.GenericSubheading:   chromaStyle(rules.Chroma.GenericSubheading),
		chroma.Background:          chromaStyle(rules.Chroma.Background),
	}
}

// DialogHelpStyles returns the styles for dialog help.
func (s *Styles) DialogHelpStyles() help.Styles {
	return help.Styles(s.Dialog.Help)
}

// hex returns a pointer to the "#rrggbb" representation of c. It's used to
// satisfy glamour's string-pointer API when configuring markdown colors
// from the theme palette.
func hex(c color.Color) *string {
	r, g, b, _ := c.RGBA()
	s := fmt.Sprintf("#%02x%02x%02x", r>>8, g>>8, b>>8)
	return &s
}

func chromaStyle(style ansi.StylePrimitive) string {
	var s strings.Builder

	if style.Color != nil {
		s.WriteString(*style.Color)
	}
	if style.BackgroundColor != nil {
		if s.Len() > 0 {
			s.WriteString(" ")
		}
		s.WriteString("bg:")
		s.WriteString(*style.BackgroundColor)
	}
	if style.Italic != nil && *style.Italic {
		if s.Len() > 0 {
			s.WriteString(" ")
		}
		s.WriteString("italic")
	}
	if style.Bold != nil && *style.Bold {
		if s.Len() > 0 {
			s.WriteString(" ")
		}
		s.WriteString("bold")
	}
	if style.Underline != nil && *style.Underline {
		if s.Len() > 0 {
			s.WriteString(" ")
		}
		s.WriteString("underline")
	}

	return s.String()
}
