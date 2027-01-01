package model

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/png"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/example-git/crux/internal/message"
	"github.com/example-git/crux/internal/session"
	"github.com/example-git/crux/internal/ui/chat"
	fimage "github.com/example-git/crux/internal/ui/image"
	"github.com/example-git/crux/internal/workspace"
)

type previewTestStore struct {
	workspace.Workspace
	row message.Message
}

func (s *previewTestStore) AuthenticationWorkspaceID() string { return "local" }
func (s *previewTestStore) VisitSessionMessages(_ context.Context, _ string, visit func(message.Message)) error {
	visit(s.row)
	return nil
}

func (s *previewTestStore) ReadSessionMessage(context.Context, string) (message.Message, error) {
	return s.row, nil
}

func TestStoredPreviewsFollowViewport(t *testing.T) {
	fimage.ResetCache()
	t.Cleanup(fimage.ResetCache)
	u := newTestUI()
	u.session = &session.Session{ID: "session"}
	store := &previewTestStore{}
	u.com.Workspace = store
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewGray(image.Rect(0, 0, 120, 180))))
	data := base64.StdEncoding.EncodeToString(buf.Bytes())
	refs := make(map[string]storedPreview)
	var items []chat.MessageItem
	for _, id := range []string{"first", "last"} {
		tr := message.ToolResult{ToolCallID: id, Name: "view", MIMEType: "image/png", Data: data}
		store.row = message.Message{ID: "row-" + id, SessionID: u.session.ID, Role: message.Tool, Parts: []message.ContentPart{tr}}
		detached := detachPreviews(store.row, refs)
		card := detached.ToolResults()[0]
		require.Empty(t, card.Data)
		require.Equal(t, data, store.row.ToolResults()[0].Data)
		require.Equal(t, 180, refs[id].info.Height)
		item := chat.NewViewToolMessageItem(u.com.Styles, message.ToolCall{ID: id, Name: "view", Input: `{"file_path":"preview.png"}`, Finished: true}, &card, false)
		u.previews.stored = refs
		u.registerPreview(item)
		items = append(items, item)
	}
	u.chat.list.SetSize(80, 2)
	u.chat.SetMessages(items...)
	cmd := u.syncVisiblePreviews()
	require.NotNil(t, cmd)
	require.Nil(t, u.syncVisiblePreviews())
	require.Equal(t, 1, u.previewReads)
	read := cmd().(previewReadMsg)
	require.Equal(t, "last", read.request.id)
	require.Equal(t, data, read.data)
	u.chat.list.ScrollToTop()
	require.NotNil(t, u.syncVisiblePreviews())
	require.Nil(t, u.acceptPreviewRead(read))
	require.False(t, fimage.HasPreviewSource("tool:last"))
	require.Equal(t, 1, u.previewReads)
}
