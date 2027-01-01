package compaction

import "github.com/example-git/crux/internal/message"

const (
	charsPerToken = message.CharsPerToken
	framingTokens = message.ToolFramingTokens
	imageTokens   = message.ImageTokens
)

// Estimate returns the approximate number of context tokens a message
// occupies when it is sent to a model.
func Estimate(msg message.Message) int64 {
	return msg.EstimatedTokens()
}

// EstimateAll sums Estimate over msgs.
func EstimateAll(msgs []message.Message) int64 {
	var total int64
	for _, msg := range msgs {
		total += Estimate(msg)
	}
	return total
}

func toolResultTokens(result message.ToolResult) int64 {
	return result.EstimatedTokens()
}

// TokensForChars converts a byte count already written by a streaming
// request into the same token measure Tokens applies to text, so progress and
// budget speak one unit without keeping a string around to count.
func TokensForChars(chars int64) int64 {
	if chars <= 0 {
		return 0
	}
	return (chars + charsPerToken - 1) / charsPerToken
}

// Tokens returns the approximate context cost of a plain string, using the
// same measure as Estimate so checkpoint bookkeeping adds up.
func Tokens(s string) int64 {
	return message.EstimateTextTokens(s)
}
