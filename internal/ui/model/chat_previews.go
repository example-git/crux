package model

import (
	"context"
	"log/slog"
	"slices"
	"strings"

	"github.com/example-git/crux/foundation/tuiloop"
	agenttools "github.com/example-git/crux/internal/agent/tools"
	"github.com/example-git/crux/internal/message"
	"github.com/example-git/crux/internal/ui/chat"
	fimage "github.com/example-git/crux/internal/ui/image"
	"github.com/example-git/crux/internal/workspace"
)

// Only detach payloads when the workspace can retrieve the original result.
type previewStore interface {
	VisitSessionMessages(context.Context, string, func(message.Message)) error
	ReadSessionMessage(context.Context, string) (message.Message, error)
}

type storedPreview struct {
	messageID string
	info      fimage.PreviewInfo
}

type chatPreviews struct {
	stored  map[string]storedPreview
	enabled bool
	visible map[string]*previewRequest
	epoch   uint64
}

type previewRequest struct {
	id         string
	result     *message.ToolResult
	sizes      [2][2]int
	encoding   fimage.Encoding
	cell       fimage.CellSize
	tmux       bool
	generation uint64
	seen       uint64
}

type previewReadMsg struct {
	request *previewRequest
	data    string
	err     error
}

type (
	previewFinishedMsg   struct{}
	resetPreviewCacheMsg struct{}
)

func isViewImage(tr message.ToolResult) bool {
	return tr.Name == agenttools.ViewToolName && tr.ToolCallID != "" && !tr.IsError && strings.HasPrefix(tr.MIMEType, "image/")
}

func detachPreviews(msg message.Message, refs map[string]storedPreview) message.Message {
	if msg.Role != message.Tool || msg.ID == "" {
		return msg
	}
	cloned := false
	for i, part := range msg.Parts {
		tr, ok := part.(message.ToolResult)
		if !ok || !isViewImage(tr) || tr.Data == "" {
			continue
		}
		if !cloned {
			msg.Parts = slices.Clone(msg.Parts)
			cloned = true
		}
		refs[tr.ToolCallID] = storedPreview{msg.ID, fimage.PreviewHeader(tr.Data)}
		tr.Data = ""
		msg.Parts[i] = tr
	}
	return msg
}

func (m *UI) installToolResult(item chat.ToolMessageItem, msg message.Message, tr message.ToolResult) {
	delete(m.previews.stored, tr.ToolCallID)
	if _, ok := m.com.Workspace.(previewStore); ok && msg.ID != "" && isViewImage(tr) && tr.Data != "" {
		if m.previews.stored == nil {
			m.previews.stored = make(map[string]storedPreview)
		}
		m.previews.stored[tr.ToolCallID] = storedPreview{msg.ID, fimage.PreviewHeader(tr.Data)}
		tr.Data = ""
	}
	item.SetResult(&tr)
	m.registerPreview(item)
}

func (m *UI) registerPreview(item chat.ToolMessageItem) {
	tr := item.Result()
	if tr == nil {
		return
	}
	tc := item.ToolCall()
	switch tc.Name {
	case agenttools.ViewToolName:
		if ref, ok := m.previews.stored[tc.ID]; ok {
			if setter, ok := item.(interface{ SetPreviewInfo(fimage.PreviewInfo) }); ok {
				setter.SetPreviewInfo(ref.info)
			}
		} else if tr.Data == "" || !strings.HasPrefix(tr.MIMEType, "image/") {
			return
		}
	case agenttools.ImagegenToolName:
	default:
		return
	}
	m.previews.enabled = true
}

func (m *UI) syncVisiblePreviews() tuiloop.Cmd {
	p := &m.previews
	if !p.enabled || m.state != uiChat || m.chat == nil || m.chat.list == nil || m.chat.list.Len() == 0 || m.chat.list.Height() <= 0 {
		clear(p.visible)
		return nil
	}
	if m.chat.resizing {
		return nil
	}
	if p.visible == nil {
		p.visible = make(map[string]*previewRequest)
	}
	p.epoch++
	var cmds []tuiloop.Cmd
	start, end := m.chat.list.VisibleItemIndices()
	for i := start; i <= end; i++ {
		item, ok := m.chat.list.ItemAt(i).(chat.ToolMessageItem)
		if !ok || item.Result() == nil {
			continue
		}
		tc, tr := item.ToolCall(), item.Result()
		ref, stored := p.stored[tc.ID]
		viewImage := tc.Name == agenttools.ViewToolName && (stored || tr.Data != "" && strings.HasPrefix(tr.MIMEType, "image/"))
		if tc.Name != agenttools.ImagegenToolName && !viewImage {
			continue
		}
		sizes := m.inlineImageSizes()
		enc, cell, tmux := m.inlineImageEncoding()
		if prev := p.visible[tc.ID]; prev != nil && prev.result == tr && prev.sizes == sizes && prev.encoding == enc && prev.cell == cell && prev.tmux == tmux && prev.generation == m.sessionLoadGeneration {
			prev.seen = p.epoch
			continue
		}
		req := &previewRequest{id: tc.ID, result: tr, sizes: sizes, encoding: enc, cell: cell, tmux: tmux, generation: m.sessionLoadGeneration, seen: p.epoch}
		if !stored {
			cmds = append(cmds, m.preloadToolItemImages(item, tr.Data))
		} else if !fimage.PreviewSizesReady(enc, "tool:"+tc.ID, sizes[:]) {
			store, ok := m.com.Workspace.(previewStore)
			if !ok || m.session == nil || m.previewReads >= 2 {
				continue
			}
			m.previewReads++
			cmds = append(cmds, readPreview(store, m.com.Workspace.AuthenticationWorkspaceID(), m.session.ID, ref, req))
		}
		p.visible[tc.ID] = req
	}
	for id, req := range p.visible {
		if req.seen != p.epoch {
			delete(p.visible, id)
		}
	}
	return tuiloop.Batch(cmds...)
}

func readPreview(store previewStore, workspaceID, sessionID string, ref storedPreview, req *previewRequest) tuiloop.Cmd {
	return func() tuiloop.Msg {
		ctx := workspace.ContextWithSessionWorkspace(context.Background(), workspaceID)
		row, err := store.ReadSessionMessage(ctx, ref.messageID)
		out := previewReadMsg{request: req, err: err}
		if err == nil && row.ID == ref.messageID && row.SessionID == sessionID {
			for _, tr := range row.ToolResults() {
				if tr.ToolCallID == req.id && isViewImage(tr) && len(tr.Data) == ref.info.EncodedSize {
					out.data = tr.Data
					break
				}
			}
		}
		return out
	}
}

func (m *UI) acceptPreviewRead(msg previewReadMsg) tuiloop.Cmd {
	req := msg.request
	if msg.err != nil {
		slog.Debug("Reading chat preview", "error", msg.err)
	}
	if msg.data != "" && m.previews.visible[req.id] == req && req.generation == m.sessionLoadGeneration {
		if item, ok := m.chat.MessageItem(req.id).(chat.ToolMessageItem); ok && item.Result() == req.result {
			if cmd := m.preloadToolItemImages(item, msg.data); cmd != nil {
				// Keep the slot until decoding finishes so fast scrolling cannot queue payloads.
				return tuiloop.Sequence(cmd, func() tuiloop.Msg { return previewFinishedMsg{} })
			}
		}
	}
	m.previewReads--
	return nil
}
