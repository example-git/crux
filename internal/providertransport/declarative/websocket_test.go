package declarative

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/example-git/crux/internal/providerplugin/manifest"
	"github.com/example-git/crux/internal/providertransport"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

func testWebSocketProvider(baseURL string, retry manifest.RetryPolicy) *Provider {
	return &Provider{
		ID: "ws-test",
		Operation: &providertransport.Operation{
			ID:     "responses",
			Method: http.MethodPost,
			Path:   "/ws",
			Key: providertransport.Key{
				Protocol:  "openai-responses",
				Transport: "websocket-json",
			},
			Endpoint: manifest.Endpoint{
				BaseURL: baseURL,
			},
			Retry: retry,
			Streaming: &manifest.StreamingPolicy{
				EventSource:      "websocket-json",
				EventTypePointer: "/type",
				RequireTerminal:  true,
				MaxEventBytes:    1 << 20,
				Mappings: []manifest.EventMapping{
					{
						Source: "response.output_text.delta",
						Event:  "text-delta",
						Fields: map[string]string{
							"id":    "/item_id",
							"delta": "/delta",
						},
					},
					{
						Source: "response.completed",
						Event:  "finish",
						Fields: map[string]string{
							"finish_reason": "/finish_reason",
						},
					},
					{
						Source: "error",
						Event:  "error",
						Fields: map[string]string{
							"message": "/message",
						},
					},
				},
			},
		},
		Usage: &manifest.UsagePolicy{
			Source:   "stream",
			Fallback: "zero",
			Mappings: []manifest.UsageMapping{
				{Target: "input_tokens", Pointer: "/usage/input_tokens"},
				{Target: "output_tokens", Pointer: "/usage/output_tokens"},
			},
		},
		Errors: []manifest.ErrorMapping{
			{
				Class:       "rate-limit",
				Codes:       []string{"rate_limited"},
				CodePointer: "/code",
				Retryable:   true,
			},
		},
	}
}

func TestDeclarativeWebSocketStreamAndMultiplexing(t *testing.T) {
	t.Parallel()

	var connections atomic.Int32
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		connections.Add(1)
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		var writeMu sync.Mutex
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var req struct {
				Type     string `json:"type"`
				StreamID string `json:"stream_id"`
			}
			if err := json.Unmarshal(data, &req); err != nil {
				return
			}
			go func(streamID, reqType string) {
				frames := []map[string]any{
					{"type": "response.output_text.delta", "stream_id": streamID, "item_id": "t1", "delta": reqType + ":" + streamID[:4]},
					{"type": "response.completed", "stream_id": streamID, "finish_reason": "stop", "usage": map[string]any{"input_tokens": 5, "output_tokens": 7, "total_tokens": 12}},
				}
				for _, frame := range frames {
					raw, _ := json.Marshal(frame)
					writeMu.Lock()
					_ = conn.WriteMessage(websocket.TextMessage, raw)
					writeMu.Unlock()
				}
			}(req.StreamID, req.Type)
		}
	}))
	t.Cleanup(server.Close)

	provider := testWebSocketProvider(server.URL, manifest.RetryPolicy{MaxAttempts: 1})
	model, err := provider.LanguageModel(t.Context(), "gpt-test")
	require.NoError(t, err)

	// Two concurrent Generate calls multiplex over one WebSocket connection.
	var wg sync.WaitGroup
	results := make([]*fantasy.Response, 2)
	errs := make([]error, 2)
	for i := range 2 {
		wg.Go(func() {
			results[i], errs[i] = model.Generate(t.Context(), fantasy.Call{
				Prompt: fantasy.Prompt{fantasy.NewUserMessage("hello")},
			})
		})
	}
	wg.Wait()

	for i := range 2 {
		require.NoError(t, errs[i])
		require.NotNil(t, results[i])
		require.Contains(t, results[i].Content.Text(), "response.create:")
		require.EqualValues(t, 5, results[i].Usage.InputTokens)
		require.EqualValues(t, 7, results[i].Usage.OutputTokens)
	}
	require.EqualValues(t, 1, connections.Load(), "concurrent calls should reuse one multiplexed WebSocket connection")
}

func TestDeclarativeWebSocketRetriesTransientErrorFrame(t *testing.T) {
	t.Parallel()

	var attempts atomic.Int32
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var req struct {
				StreamID string `json:"stream_id"`
			}
			if err := json.Unmarshal(data, &req); err != nil {
				return
			}
			n := attempts.Add(1)
			if n == 1 {
				raw, _ := json.Marshal(map[string]any{
					"type":      "error",
					"stream_id": req.StreamID,
					"code":      "rate_limited",
					"message":   "slow down",
				})
				_ = conn.WriteMessage(websocket.TextMessage, raw)
				continue
			}
			for _, frame := range []map[string]any{
				{"type": "response.output_text.delta", "stream_id": req.StreamID, "item_id": "t1", "delta": "recovered"},
				{"type": "response.completed", "stream_id": req.StreamID, "finish_reason": "stop"},
			} {
				raw, _ := json.Marshal(frame)
				_ = conn.WriteMessage(websocket.TextMessage, raw)
			}
		}
	}))
	t.Cleanup(server.Close)

	provider := testWebSocketProvider(server.URL, manifest.RetryPolicy{
		MaxAttempts:       2,
		InitialDelayMS:    5,
		MaxDelayMS:        10,
		Codes:             []string{"rate_limited"},
		ReplayRequirement: "before-first-event",
	})
	model, err := provider.LanguageModel(t.Context(), "gpt-test")
	require.NoError(t, err)

	resp, err := model.Generate(t.Context(), fantasy.Call{
		Prompt: fantasy.Prompt{fantasy.NewUserMessage("retry me")},
	})
	require.NoError(t, err)
	require.Equal(t, "recovered", resp.Content.Text())
	require.EqualValues(t, 2, attempts.Load())
}
