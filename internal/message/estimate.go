package message

import (
	"strings"

	"github.com/example-git/crux/internal/compaction/checkpoint"
	"github.com/example-git/crux/internal/session"
)

const (
	CharsPerToken = 4
	// Tool framing includes IDs, names and role markers.
	ToolFramingTokens = 16
	// Images are billed by tile, not by the length of their base64 encoding.
	ImageTokens = 1_600
)

func EstimateTextTokens(text string) int64 {
	return int64((len(text) + CharsPerToken - 1) / CharsPerToken)
}

// EstimatedTokens excludes local metadata such as spill paths and exit status.
func (result ToolResult) EstimatedTokens() int64 {
	total := int64(ToolFramingTokens) + EstimateTextTokens(result.Content)
	if result.Data != "" && strings.HasPrefix(result.MIMEType, "image/") {
		return total + ImageTokens
	}
	return total + EstimateTextTokens(result.Data)
}

// EstimatedTokens approximates the context occupied by one message.
func (msg Message) EstimatedTokens() int64 {
	var total int64
	for _, part := range msg.Parts {
		switch p := part.(type) {
		case TextContent:
			if msg.IsSummaryMessage {
				for _, envelope := range p.ProviderMetadata {
					if envelope.Scope == ProviderMetadataScopeCompaction {
						// The visible label stands in for the opaque provider history.
						return int64((len(envelope.Payload) + CharsPerToken - 1) / CharsPerToken)
					}
				}
			}
			total += EstimateTextTokens(p.Text)
		case ReasoningContent:
			total += EstimateTextTokens(p.Thinking)
		case ToolCall:
			total += ToolFramingTokens + EstimateTextTokens(p.Name) + EstimateTextTokens(p.Input)
		case ToolResult:
			total += p.EstimatedTokens()
		case ShellCommand:
			total += ToolFramingTokens + EstimateTextTokens(p.Command) + EstimateTextTokens(p.Output)
		case ImageURLContent:
			total += ImageTokens
		case BinaryContent:
			if strings.HasPrefix(p.MIMEType, "text/") {
				total += EstimateTextTokens(string(p.Data))
			} else {
				total += ImageTokens
			}
		}
	}
	return total
}

// RepairPrefixContext restores the checkpoints and usage of a retained history
// before any branch-specific ID remapping.
func RepairPrefixContext(s *session.Session, history []Message) {
	positions := make(map[string]int, len(history))
	for i := range history {
		positions[history[i].ID] = i
	}
	// Respect an explicitly restored checkpoint. If both session pointers
	// were removed, walk the retained transcript in stable message order.
	active, ok := positions[s.SummaryMessageID]
	if !ok {
		active, ok = positions[s.PrevSummaryMessageID]
		if !ok {
			active = previousCheckpoint(history, len(history))
		}
	}
	previous, known := positions[s.PrevSummaryMessageID]
	if !known || previous >= active {
		previous = previousCheckpoint(history, active)
	}
	resolve := func(index int) (string, string) {
		if index < 0 {
			return "", ""
		}
		msg := history[index]
		var cut string
		switch msg.ID {
		case s.SummaryMessageID:
			cut = s.SummaryCutMessageID
		case s.PrevSummaryMessageID:
			cut = s.PrevSummaryCutMessageID
		}
		if cut == "" {
			cut = checkpointTail(history, index)
		} else if _, exists := positions[cut]; !exists {
			cut = ""
		}
		return msg.ID, cut
	}
	prevID, prevCut := resolve(previous)
	s.SummaryMessageID, s.SummaryCutMessageID = resolve(active)
	s.PrevSummaryMessageID, s.PrevSummaryCutMessageID = prevID, prevCut

	// Match getSessionMessages: an inclusive tail can precede the summary.
	s.PromptTokens, s.CompletionTokens, s.UnseenLocalTokens = 0, 0, 0
	s.EstimatedUsage = true
	start := positions[s.SummaryMessageID]
	withTail := s.SummaryCutMessageID != "" && s.SummaryCutMessageID != s.SummaryMessageID
	if withTail {
		s.PromptTokens = history[start].EstimatedTokens()
		start = positions[s.SummaryCutMessageID]
	}
	for _, msg := range history[start:] {
		if withTail && (msg.IsSummaryMessage || msg.ID == s.SummaryMessageID) {
			continue
		}
		s.PromptTokens += msg.EstimatedTokens()
	}
}

func previousCheckpoint(history []Message, before int) int {
	for i := before - 1; i >= 0; i-- {
		msg := &history[i]
		if msg.IsSummaryMessage && msg.Role == Assistant && msg.FinishReason() == FinishReasonEndTurn {
			return i
		}
	}
	return -1
}

// Local summaries record how many non-summary messages were kept verbatim.
// Counting backwards also works after a fork has replaced every message ID.
func checkpointTail(history []Message, index int) string {
	text := history[index].Content()
	for _, envelope := range text.ProviderMetadata {
		if envelope.Scope == ProviderMetadataScopeCompaction {
			return ""
		}
	}
	info, ok := checkpoint.ParseInfo(text.Text)
	if !ok || info.KeptMessages <= 0 {
		return ""
	}
	for i := index - 1; i >= 0; i-- {
		if !history[i].IsSummaryMessage {
			info.KeptMessages--
			if info.KeptMessages == 0 {
				return history[i].ID
			}
		}
	}
	return ""
}
