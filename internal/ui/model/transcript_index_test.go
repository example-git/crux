package model

import (
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTranscriptBlocksVerifyRenderedLines(t *testing.T) {
	t.Parallel()
	text := strings.Repeat("abc\n", 2100) + "\x1b[31mKey\x1b[0m target TARGET\n"
	var blocks searchBlocks
	require.Empty(t, blocks.scan(nil, text, "not present", 0, 0, false, true))
	require.Len(t, blocks, 2)
	for _, q := range []string{"k", "ey", "key", "target", "abcabc"} {
		var fresh searchBlocks
		require.Equal(t, fresh.scan(nil, text, q, 0, 0, false, false), blocks.scan(nil, text, q, 0, 0, false, true))
	}
	matches := blocks.scan(nil, text, "target", 0, 0, false, true)
	require.Len(t, matches, 2)
	require.Equal(t, 2100, matches[0].Line)
	require.Equal(t, 4, matches[0].StartCol)
	require.Equal(t, 11, matches[1].StartCol)
}

type indexedTestItem struct {
	testMessageItem
	version uint64
	reads   int
}

func (i *indexedTestItem) Version() uint64 { return i.version }
func (i *indexedTestItem) RawRender(int) string {
	i.reads++
	return i.text
}

func TestTranscriptIndexSkipsAndInvalidatesItems(t *testing.T) {
	t.Parallel()
	ui := newTestUI()
	ui.chat.SetSize(80, 20)
	item := &indexedTestItem{testMessageItem: testMessageItem{id: "one", text: "abc"}}
	ui.chat.SetMessages(item)
	ui.updateChatSearch("missing")
	reads := item.reads
	require.Positive(t, reads)
	ui.updateChatSearch("another missing term")
	require.Equal(t, reads, item.reads)
	item.text = "new term"
	item.version++
	ui.chat.AppendMessages(testMessageItem{id: "two", text: "new term"})
	ui.updateChatSearch("new term")
	require.Len(t, ui.chatSearchMatches, 2)
	ui.chat.SetMessages(testMessageItem{id: "replacement", text: "different"})
	ui.updateChatSearch("different")
	require.Len(t, ui.chatSearchMatches, 1)
}

func TestTranscriptSearchDiscardsCancelledBatch(t *testing.T) {
	t.Parallel()
	ui := newTestUI()
	ui.chat.SetSize(80, 20)
	for i := range warmMaxBatchSize + 1 {
		ui.chat.AppendMessages(testMessageItem{id: strconv.Itoa(i), text: "target"})
	}
	cmd := ui.updateChatSearch("target")
	require.NotNil(t, cmd)
	ui.clearChatSearchResults()
	require.Nil(t, ui.acceptTranscriptBatch(cmd().(transcriptBatch)))
	require.Empty(t, ui.chatSearchMatches)
	cmd = ui.updateChatSearch("target")
	for ui.pendingSearch != nil {
		cmd = ui.acceptTranscriptBatch(cmd().(transcriptBatch))
	}
	require.Len(t, ui.chatSearchMatches, warmMaxBatchSize+1)
}
