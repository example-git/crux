package message

import (
	"context"
	"encoding/json"
	"errors"
)

type SubagentHistory struct {
	ID, Title string
	UpdatedAt int64
}

// Agent session IDs use messageID$$toolCallID. Exclude title-generation sessions.
const subagentHistoryWhere = `s.parent_session_id = ? AND instr(s.id, '$$') > 0 AND s.archived = 0`

func (s *service) ListSubagentHistory(ctx context.Context, parent string, limit, offset int) ([]SubagentHistory, error) {
	if s.db == nil {
		return nil, errors.New("conversation store unavailable")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT s.id, s.title, s.updated_at FROM sessions s WHERE `+subagentHistoryWhere+` ORDER BY s.updated_at DESC, s.id DESC LIMIT ? OFFSET ?`, parent, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []SubagentHistory
	for rows.Next() {
		var item SubagentHistory
		if err := rows.Scan(&item.ID, &item.Title, &item.UpdatedAt); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

type HistoryFilter struct {
	ParentSessionID  string
	SessionID        string
	MessageID        string
	Workspace        bool
	IncludeTools     bool
	IncludeSummaries bool
}

// WalkHistory streams committed messages newest first from a single SQLite
// snapshot. Unlike prompt assembly, it doesn't start at the compaction cut.
func (s *service) WalkHistory(ctx context.Context, filter HistoryFilter, visit func(Message) bool) error {
	if s.db == nil {
		return errors.New("conversation store unavailable")
	}
	query := `SELECT m.id, m.session_id, m.created_at, m.role, m.is_summary_message, m.parts
FROM messages m JOIN sessions s ON s.id = m.session_id
WHERE (m.role IN ('user', 'assistant') OR (? AND m.role = 'tool'))
AND (? OR m.is_summary_message = 0)`
	args := []any{filter.IncludeTools, filter.IncludeSummaries}
	if filter.ParentSessionID != "" {
		query += ` AND ` + subagentHistoryWhere
		args = append(args, filter.ParentSessionID)
	} else {
		query += ` AND s.parent_session_id IS NULL AND s.archived = 0`
	}
	if !filter.Workspace && (filter.ParentSessionID == "" || filter.SessionID != "") {
		query += ` AND m.session_id = ?`
		args = append(args, filter.SessionID)
	}
	if filter.MessageID != "" {
		query += ` AND m.id = ?`
		args = append(args, filter.MessageID)
	}
	rows, err := s.db.QueryContext(ctx, query+` ORDER BY m.created_at DESC, m.rowid DESC`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var m Message
		var raw []byte
		if err := rows.Scan(&m.ID, &m.SessionID, &m.CreatedAt, &m.Role, &m.IsSummaryMessage, &raw); err != nil {
			return err
		}
		// Don't decode attachments, turn context or opaque provider state.
		var parts []struct {
			Type partType `json:"type"`
			Data struct {
				ID         string `json:"id"`
				ToolCallID string `json:"tool_call_id"`
				IsError    bool   `json:"is_error"`
				Text       string `json:"text"`
				Name       string `json:"name"`
				Input      string `json:"input"`
				Content    string `json:"content"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &parts); err != nil {
			return errors.New("cannot decode conversation history")
		}
		for _, p := range parts {
			switch {
			case p.Type == textType:
				m.Parts = append(m.Parts, TextContent{Text: p.Data.Text})
			case filter.IncludeTools && p.Type == toolCallType:
				m.Parts = append(m.Parts, ToolCall{ID: p.Data.ID, Name: p.Data.Name, Input: p.Data.Input})
			case filter.IncludeTools && p.Type == toolResultType:
				m.Parts = append(m.Parts, ToolResult{ToolCallID: p.Data.ToolCallID, Name: p.Data.Name, Content: p.Data.Content, IsError: p.Data.IsError})
			}
		}
		if !visit(m) {
			break
		}
	}
	return rows.Err()
}
