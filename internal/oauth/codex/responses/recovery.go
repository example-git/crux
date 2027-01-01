package responses

import (
	"encoding/json"
	"strings"

	"golang.org/x/net/http/httpguts"
)

func metadataTurnState(data []byte) string {
	var event struct {
		Headers map[string]json.RawMessage `json:"headers"`
	}
	if json.Unmarshal(data, &event) != nil {
		return ""
	}
	for name, raw := range event.Headers {
		if !strings.EqualFold(name, turnStateHeader) {
			continue
		}
		var value string
		if json.Unmarshal(raw, &value) != nil {
			var values []string
			if json.Unmarshal(raw, &values) != nil || len(values) == 0 {
				return ""
			}
			value = values[0]
		}
		if httpguts.ValidHeaderFieldValue(value) {
			return value
		}
	}
	return ""
}

// A connection rollover can continue from finished assistant items, but not
// from partial text, an unpaired tool invocation or an unknown event stream.
type responseCheckpoint struct {
	blocked       bool
	restartUnsafe bool
	openID        string
	kind          string
	text          strings.Builder
}

// These frames only populate attempt-local stream state. No tool is
// dispatched until output_item.done, and empty deltas emit nothing.
func stagedStreamEvent(event *eventFrame) bool {
	switch event.Type {
	case "response.function_call_arguments.delta", "response.function_call_arguments.done",
		"response.reasoning_summary_part.added", "response.reasoning_summary_part.done":
		return true
	case "response.output_text.delta", "response.reasoning_summary_text.delta":
		return event.Delta == ""
	case "response.output_item.added":
		var item outputItem
		return json.Unmarshal(event.Item, &item) == nil && (item.Type == "function_call" || item.Type == "reasoning" || item.Type == "message")
	}
	return false
}

func (c *responseCheckpoint) observe(event *eventFrame) {
	if !c.restartUnsafe && !stagedStreamEvent(event) {
		c.restartUnsafe = true
	}
	if c.blocked {
		return
	}
	switch event.Type {
	case "response.output_item.added":
		var item outputItem
		if c.kind != "" || json.Unmarshal(event.Item, &item) != nil || (item.Type != "message" && item.Type != "reasoning") {
			c.blocked = true
			return
		}
		c.openID, c.kind = item.ID, item.Type
	case "response.output_text.delta":
		c.expect("message", event.ItemID)
		c.text.WriteString(event.Delta)
	case "response.reasoning_summary_part.added", "response.reasoning_summary_part.done", "response.reasoning_summary_text.delta":
		c.expect("reasoning", event.ItemID)
	case "response.output_item.done":
		var item outputItem
		if json.Unmarshal(event.Item, &item) != nil {
			c.blocked = true
			return
		}
		c.expect(item.Type, item.ID)
		switch item.Type {
		case "message":
			if item.Role != "assistant" || len(item.Content) != 1 || item.Content[0].Type != "output_text" || c.text.Len() == 0 || item.Content[0].Text != c.text.String() {
				c.blocked = true
			}
		case "reasoning":
			if item.EncryptedContent == "" {
				c.blocked = true
			}
		default:
			c.blocked = true
		}
		c.restartUnsafe = c.blocked
		c.kind, c.openID = "", ""
		c.text.Reset()
	default:
		c.blocked = true
	}
}

func (c *responseCheckpoint) expect(kind, id string) {
	if (c.kind != "" && c.kind != kind) || (c.openID != "" && id != "" && c.openID != id) {
		c.blocked = true
	}
	c.kind = kind
	if id != "" {
		c.openID = id
	}
}

func (c *responseCheckpoint) completedItems(raw []json.RawMessage) ([]inputItem, bool) {
	if c.blocked || c.kind != "" || len(raw) == 0 {
		return nil, false
	}
	return responseInputItems(raw)
}
