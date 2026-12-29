package message

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/example-git/crux/internal/oauth/codex/responses"
	"github.com/stretchr/testify/require"
)

func makeTestAttachments(n int, contentSize int) []Attachment {
	attachments := make([]Attachment, n)
	content := []byte(strings.Repeat("x", contentSize))
	for i := range n {
		attachments[i] = Attachment{
			FilePath: fmt.Sprintf("/path/to/file%d.txt", i),
			MimeType: "text/plain",
			Content:  content,
		}
	}
	return attachments
}

func TestToAIMessage_CorruptedMediaData(t *testing.T) {
	t.Parallel()

	msg := &Message{
		Role: Tool,
		Parts: []ContentPart{
			ToolResult{
				ToolCallID: "call_123",
				Name:       "screenshot",
				Content:    "Loaded image/png content",
				Data:       "abc\x80def",
				MIMEType:   "image/png",
			},
		},
	}

	messages := msg.ToAIMessage()
	require.Len(t, messages, 1)
	require.Len(t, messages[0].Content, 1)

	part, ok := messages[0].Content[0].(fantasy.ToolResultPart)
	require.True(t, ok)

	require.Equal(t, "call_123", part.ToolCallID)

	textContent, ok := part.Output.(fantasy.ToolResultOutputContentText)
	require.True(t, ok, "corrupted media should be downgraded to text")
	require.Equal(t, mediaLoadFailedPlaceholder, textContent.Text)
}

func TestToAIMessage_ValidMediaData(t *testing.T) {
	t.Parallel()

	validBase64 := base64.StdEncoding.EncodeToString([]byte{0x89, 0x50, 0x4E, 0x47})

	msg := &Message{
		Role: Tool,
		Parts: []ContentPart{
			ToolResult{
				ToolCallID: "call_456",
				Name:       "screenshot",
				Content:    "Loaded image/png content",
				Data:       validBase64,
				MIMEType:   "image/png",
			},
		},
	}

	messages := msg.ToAIMessage()
	require.Len(t, messages, 1)
	require.Len(t, messages[0].Content, 1)

	part, ok := messages[0].Content[0].(fantasy.ToolResultPart)
	require.True(t, ok)

	require.Equal(t, "call_456", part.ToolCallID)

	mediaContent, ok := part.Output.(fantasy.ToolResultOutputContentMedia)
	require.True(t, ok, "valid media should remain as media")
	require.Equal(t, validBase64, mediaContent.Data)
	require.Equal(t, "image/png", mediaContent.MediaType)
}

func TestToAIMessage_ASCIIButInvalidBase64(t *testing.T) {
	t.Parallel()

	msg := &Message{
		Role: Tool,
		Parts: []ContentPart{
			ToolResult{
				ToolCallID: "call_789",
				Name:       "screenshot",
				Content:    "Loaded image/png content",
				Data:       "not-valid-base64!!!",
				MIMEType:   "image/png",
			},
		},
	}

	messages := msg.ToAIMessage()
	require.Len(t, messages, 1)
	require.Len(t, messages[0].Content, 1)

	part, ok := messages[0].Content[0].(fantasy.ToolResultPart)
	require.True(t, ok)

	require.Equal(t, "call_789", part.ToolCallID)

	textContent, ok := part.Output.(fantasy.ToolResultOutputContentText)
	require.True(t, ok, "ASCII but invalid base64 should be downgraded to text")
	require.Equal(t, mediaLoadFailedPlaceholder, textContent.Text)
}

func TestToAIMessage_UserPartsPreserveMixedOrderAndExplicitEmpty(t *testing.T) {
	t.Parallel()

	msg := &Message{
		Role: User,
		Parts: []ContentPart{
			TextContent{Text: "before"},
			BinaryContent{Path: "first.png", MIMEType: "image/png", Data: []byte("first")},
			TextContent{Text: "after"},
			BinaryContent{Path: "second.png", MIMEType: "image/png", Data: []byte("second")},
		},
	}

	messages := msg.ToAIMessage()
	require.Len(t, messages, 1)
	require.Equal(t, []fantasy.MessagePart{
		fantasy.TextPart{Text: "before"},
		fantasy.FilePart{SourcePath: "first.png", Filename: "first.png", MediaType: "image/png", Data: []byte("first")},
		fantasy.TextPart{Text: "after"},
		fantasy.FilePart{SourcePath: "second.png", Filename: "second.png", MediaType: "image/png", Data: []byte("second")},
	}, messages[0].Content)

	empty := (&Message{Role: User, Parts: []ContentPart{}}).ToAIMessage()
	require.Len(t, empty, 1)
	require.NotNil(t, empty[0].Content)
	require.Empty(t, empty[0].Content)
}

func TestToAIMessage_AssistantReplayOrder(t *testing.T) {
	envelope, err := NewProviderMetadataValue(responses.Name, 1, ProviderMetadataScopeReasoning, &responses.ReasoningMetadata{
		ItemID: "rs_1", EncryptedContent: "opaque",
	})
	require.NoError(t, err)
	reasoning := ReasoningContent{ProviderMetadata: ProviderMetadata{envelope}}
	text := TextContent{Text: "answer"}
	for _, parts := range [][]ContentPart{{reasoning, text}, {text, reasoning}} {
		msg := Message{Role: Assistant, Parts: parts}
		replay := msg.ToAIMessage()[0].Content
		require.Len(t, replay, 2)
		for i, part := range parts {
			switch part.(type) {
			case ReasoningContent:
				require.IsType(t, fantasy.ReasoningPart{}, replay[i])
				require.Contains(t, replay[i].(fantasy.ReasoningPart).ProviderOptions, responses.Name)
			case TextContent:
				require.Equal(t, fantasy.TextPart{Text: "answer"}, replay[i])
			}
		}
	}
}

func TestToAIMessage_CodexReasoningMetadata(t *testing.T) {
	t.Parallel()

	metadata := &responses.ReasoningMetadata{
		ItemID:           "rs_1",
		EncryptedContent: "opaque",
		Summary:          json.RawMessage(`[{"kind":"summary"}]`),
	}
	envelope, err := NewProviderMetadataValue(responses.Name, 1, ProviderMetadataScopeReasoning, metadata)
	require.NoError(t, err)
	msg := &Message{
		Role: Assistant,
		Parts: []ContentPart{
			ReasoningContent{
				Thinking:         "opaque thought",
				ProviderMetadata: ProviderMetadata{envelope},
			},
		},
	}

	messages := msg.ToAIMessage()
	require.Len(t, messages, 1)
	require.Len(t, messages[0].Content, 1)

	part, ok := messages[0].Content[0].(fantasy.ReasoningPart)
	require.True(t, ok)

	meta, ok := part.ProviderOptions[responses.Name].(*responses.ReasoningMetadata)
	require.True(t, ok)
	require.Equal(t, "rs_1", meta.ItemID)
	require.Equal(t, "opaque", meta.EncryptedContent)
	require.Equal(t, json.RawMessage(`[{"kind":"summary"}]`), meta.Summary)
}

func BenchmarkPromptWithTextAttachments(b *testing.B) {
	cases := []struct {
		name        string
		numFiles    int
		contentSize int
	}{
		{"1file_100bytes", 1, 100},
		{"5files_1KB", 5, 1024},
		{"10files_10KB", 10, 10 * 1024},
		{"20files_50KB", 20, 50 * 1024},
	}

	for _, tc := range cases {
		attachments := makeTestAttachments(tc.numFiles, tc.contentSize)
		prompt := "Process these files"

		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				_ = PromptWithTextAttachments(prompt, attachments)
			}
		})
	}
}

func TestResetStreamedContent(t *testing.T) {
	t.Parallel()

	msg := &Message{}
	msg.AddImageURL("https://example.com/img.png", "high")
	msg.AppendContent("partial answer")
	msg.AppendReasoningContent("thinking...")
	msg.AddToolCall(ToolCall{ID: "1", Name: "bash"})
	msg.AddToolResult(ToolResult{ToolCallID: "1", Content: "output"})
	msg.AddFinish(FinishReasonError, "boom", "stream died")

	msg.ResetStreamedContent()

	// Streamed parts are gone.
	require.Empty(t, msg.Content().Text, "text should be cleared")
	require.Empty(t, msg.ReasoningContent().Thinking, "reasoning should be cleared")
	require.Empty(t, msg.ToolCalls(), "tool calls should be cleared")
	require.Nil(t, msg.FinishPart(), "finish should be cleared")

	// Non-streamed parts survive.
	require.Len(t, msg.ImageURLContent(), 1, "image should survive")
	require.Len(t, msg.ToolResults(), 1, "tool results should survive")
}

func TestRetryingContentClearsWhenRetryStreams(t *testing.T) {
	t.Parallel()

	tests := map[string]func(*Message){
		"text":      func(msg *Message) { msg.AppendContent("answer") },
		"reasoning": func(msg *Message) { msg.AppendReasoningContent("thinking") },
		"tool call": func(msg *Message) { msg.AddToolCall(ToolCall{ID: "call", Name: "bash"}) },
		"finish":    func(msg *Message) { msg.AddFinish(FinishReasonEndTurn, "", "") },
	}
	for name, stream := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			msg := &Message{}
			msg.SetRetrying()
			_, retrying := msg.Retrying()
			require.True(t, retrying)

			stream(msg)
			_, retrying = msg.Retrying()
			require.False(t, retrying)
		})
	}
}

func TestResetStreamedContentEmpty(t *testing.T) {
	t.Parallel()

	// Reset on an empty message is a no-op and must not panic.
	msg := &Message{}
	msg.ResetStreamedContent()
	require.Empty(t, msg.Parts)
}
