package responses

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

func TestIdleSessionReuseAcrossSuggestion(t *testing.T) {
	store := NewSessionStore()
	defer store.Close()
	key := transportStateKey{conversation: "current", purpose: "conversation"}
	state := store.state(key)
	state.lastUsed = time.Now().Add(-45 * time.Minute)
	state.chain = &responseChain{responseID: "previous"}
	store.state(transportStateKey{conversation: "current", purpose: "suggestion"})
	require.Same(t, state, store.state(key))
	require.NotNil(t, state.chain)
	store.state(transportStateKey{conversation: "other", purpose: "conversation"})
	require.Nil(t, state.chain)
	require.NotContains(t, store.sessions, key)
}

func TestConnectionLimitResumesCompletedReasoning(t *testing.T) {
	var connections atomic.Int32
	requests := make(chan requestFrame, 4)
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		n := connections.Add(1)
		if n == 2 && r.Header.Get(turnStateHeader) != "route" {
			t.Error("missing route on reconnect")
		}
		for {
			var request requestFrame
			if conn.ReadJSON(&request) != nil {
				return
			}
			requests <- request
			if n == 1 {
				_ = conn.WriteJSON(map[string]any{"type": "response.metadata", "headers": map[string]string{"X-Codex-Turn-State": "route"}})
				_ = conn.WriteJSON(map[string]any{"type": "response.output_item.done", "item": inputItem{Type: "reasoning", ID: "rs_1", EncryptedContent: "opaque"}})
				_ = conn.WriteJSON(map[string]any{"type": "error", "error": map[string]string{"code": "websocket_connection_limit_reached", "message": fantasy.ConnectionLimitMessage}})
				return
			}
			_ = conn.WriteJSON(map[string]any{"type": "response.output_text.delta", "delta": "finished"})
			_ = conn.WriteJSON(map[string]any{"type": "response.completed", "response": map[string]any{"id": "resp"}})
		}
	}))
	defer server.Close()
	store := NewSessionStore()
	defer store.Close()
	model := lifecycleModel(server, store, func() string { return "token" })
	call := fantasy.Call{Headers: map[string]string{"x-session-id": "conversation", TurnIDHeader: "first"}, Prompt: fantasy.Prompt{fantasy.NewUserMessage("start")}}
	response, err := model.Generate(t.Context(), call)
	require.NoError(t, err)
	require.Equal(t, "finished", response.Content.Text())
	require.Empty(t, response.Warnings)
	require.Len(t, response.Content, 2)
	require.Len(t, (<-requests).Input, 1)
	resumed := <-requests
	require.Empty(t, resumed.PreviousResponseID)
	require.Equal(t, "route", resumed.ClientMetadata[turnStateHeader])
	require.Len(t, resumed.Input, 2)
	require.Equal(t, "opaque", resumed.Input[1].EncryptedContent)
	_, err = model.Generate(t.Context(), call)
	require.NoError(t, err)
	require.Equal(t, "route", (<-requests).ClientMetadata[turnStateHeader])
	call.Headers[TurnIDHeader] = "second"
	_, err = model.Generate(t.Context(), call)
	require.NoError(t, err)
	require.NotContains(t, (<-requests).ClientMetadata, turnStateHeader)
	require.Equal(t, int32(2), connections.Load())
}

func TestStreamedReasoningPreservesContinuation(t *testing.T) {
	requests := make(chan requestFrame, 2)
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			var request requestFrame
			if conn.ReadJSON(&request) != nil {
				return
			}
			requests <- request
			raw := json.RawMessage(`{"type":"reasoning","id":"rs_1","content":[],"encrypted_content":"opaque"}`)
			_ = conn.WriteJSON(map[string]any{"type": "response.output_item.done", "item": raw})
			item := inputItem{Type: "reasoning", ID: "rs_1"}
			_ = conn.WriteJSON(map[string]any{"type": "response.completed", "response": map[string]any{"id": "resp", "output": []inputItem{item}}})
		}
	}))
	defer server.Close()
	store := NewSessionStore()
	defer store.Close()
	model := lifecycleModel(server, store, func() string { return "token" })
	call := fantasy.Call{Headers: map[string]string{"x-session-id": "conversation"}, Prompt: fantasy.Prompt{fantasy.NewUserMessage("start")}}
	_, err := model.Generate(t.Context(), call)
	require.NoError(t, err)
	<-requests
	call.Prompt = append(call.Prompt, fantasy.Message{Role: fantasy.MessageRoleAssistant, Content: []fantasy.MessagePart{
		fantasy.ReasoningPart{ProviderOptions: fantasy.ProviderOptions{Name: &ReasoningMetadata{ItemID: "rs_1", EncryptedContent: "opaque"}}},
	}}, fantasy.NewUserMessage("next"))
	_, err = model.Generate(t.Context(), call)
	require.NoError(t, err)
	next := <-requests
	require.Equal(t, "resp", next.PreviousResponseID)
	require.Equal(t, []inputItem{testMessageItem("user", "next")}, next.Input)
}

func TestServiceRestartRecovery(t *testing.T) {
	const pending = `{"type":"response.output_item.added","item":{"type":"function_call","id":"fn","name":"view"}}`
	const reasoning = `{"type":"response.output_item.done","item":{"type":"reasoning","id":"rs","encrypted_content":"opaque"}}`
	for _, tc := range []struct {
		name     string
		events   []string
		attempts int32
		fail     bool
	}{
		{"before output", nil, 2, false},
		{"pending call", []string{pending, `{"type":"response.function_call_arguments.delta","item_id":"fn","delta":"{"}`}, 2, false},
		{"checkpoint then pending call", []string{reasoning, pending}, 2, false},
		{"partial text", []string{`{"type":"response.output_text.delta","delta":"partial"}`}, 1, true},
		{"completed call", []string{pending, `{"type":"response.output_item.done","item":{"type":"function_call","id":"fn","name":"view","arguments":"{}"}}`}, 1, true},
		{"retry budget", []string{pending}, 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var connections atomic.Int32
			upgrader := websocket.Upgrader{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := upgrader.Upgrade(w, r, nil)
				if err != nil {
					return
				}
				defer conn.Close()
				var request requestFrame
				if conn.ReadJSON(&request) != nil {
					return
				}
				n := connections.Add(1)
				if n == 1 || (tc.fail && n <= tc.attempts) {
					for _, frame := range tc.events {
						_ = conn.WriteMessage(websocket.TextMessage, []byte(frame))
					}
					_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseServiceRestart, ""))
					return
				}
				if request.PreviousResponseID != "" || len(request.Input) == 0 || request.Input[0].Type != "message" {
					t.Error("expected full replay")
				}
				if len(tc.events) > 0 && tc.events[0] == reasoning && (len(request.Input) != 2 || request.Input[1].EncryptedContent != "opaque") {
					t.Error("missing completed reasoning")
				}
				_ = conn.WriteJSON(map[string]any{"type": "response.output_text.delta", "delta": "finished"})
				_ = conn.WriteJSON(map[string]any{"type": "response.completed", "response": map[string]string{"id": "resp"}})
			}))
			defer server.Close()
			store := NewSessionStore()
			defer store.Close()
			model := lifecycleModel(server, store, func() string { return "token" })
			response, err := model.Generate(t.Context(), fantasy.Call{Headers: map[string]string{"x-session-id": "conversation"}, Prompt: fantasy.Prompt{fantasy.NewUserMessage("start")}})
			require.Equal(t, tc.attempts, connections.Load())
			if tc.fail {
				require.ErrorContains(t, err, "1012")
				return
			}
			require.NoError(t, err)
			require.Empty(t, response.Warnings)
			require.Equal(t, "finished", response.Content.Text())
		})
	}
}

func TestCheckpointRejectsUnfinishedAndToolOutput(t *testing.T) {
	raw := json.RawMessage(`{"type":"reasoning","encrypted_content":"opaque"}`)
	for _, event := range []eventFrame{
		{Type: "response.output_text.delta", Delta: "partial"},
		{Type: "response.output_item.done", Item: json.RawMessage(`{"type":"function_call"}`)},
		{Type: "response.output_item.added", Item: json.RawMessage(`{"type":"reasoning"}`)},
	} {
		var checkpoint responseCheckpoint
		checkpoint.observe(&eventFrame{Type: "response.output_item.done", Item: raw})
		checkpoint.observe(&event)
		_, ok := checkpoint.completedItems([]json.RawMessage{raw})
		require.False(t, ok)
	}
}
