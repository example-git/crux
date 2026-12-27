package discover

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/example-git/crux/foundation/catalog"
	"github.com/stretchr/testify/require"
)

func TestOllamaEnricher(t *testing.T) {
	t.Parallel()

	t.Run("populates context window from /api/show", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/api/ps" {
				require.Equal(t, http.MethodGet, r.Method)
				json.NewEncoder(w).Encode(ollamaPsResponse{})
				return
			}
			require.Equal(t, "/api/show", r.URL.Path)
			require.Equal(t, http.MethodPost, r.Method)

			var req map[string]string
			json.NewDecoder(r.Body).Decode(&req)

			w.Header().Set("Content-Type", "application/json")
			switch req["model"] {
			case "llama3:latest":
				json.NewEncoder(w).Encode(ollamaShowResponse{
					ModelInfo: map[string]any{
						"llama.context_length": float64(8192),
					},
				})
			case "qwen2:latest":
				json.NewEncoder(w).Encode(ollamaShowResponse{
					ModelInfo: map[string]any{
						"qwen2.context_length": float64(32768),
					},
				})
			default:
				json.NewEncoder(w).Encode(ollamaShowResponse{})
			}
		}))
		defer srv.Close()

		// Base URL includes /v1 (as Crux configures it); the enricher
		// strips it so /api/show resolves at the server root.
		cfg := Config{ID: "test-ollama", BaseURL: srv.URL + "/v1"}
		models := []catalog.Model{
			{ID: "llama3:latest", Name: "llama3:latest"},
			{ID: "qwen2:latest", Name: "qwen2:latest"},
			{ID: "unknown:latest", Name: "unknown:latest"},
		}

		e := &ollamaEnricher{}
		result, err := e.EnrichModels(context.Background(), cfg, &mockResolver{}, models)
		require.NoError(t, err)
		require.Len(t, result, 3)
		require.Equal(t, int64(8192), result[0].ContextWindow)
		require.Equal(t, int64(32768), result[1].ContextWindow)
		require.Equal(t, int64(0), result[2].ContextWindow)
	})

	t.Run("preserves existing context window", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(ollamaShowResponse{
				ModelInfo: map[string]any{
					"llama.context_length": float64(8192),
				},
			})
		}))
		defer srv.Close()

		cfg := Config{ID: "test-ollama", BaseURL: srv.URL}
		models := []catalog.Model{
			{ID: "llama3:latest", ContextWindow: 16384},
		}

		e := &ollamaEnricher{}
		result, err := e.EnrichModels(context.Background(), cfg, &mockResolver{}, models)
		require.NoError(t, err)
		require.Equal(t, int64(16384), result[0].ContextWindow)
	})

	t.Run("skips /api/show call when context window already set", func(t *testing.T) {
		t.Parallel()
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls++
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(ollamaShowResponse{})
		}))
		defer srv.Close()

		cfg := Config{ID: "test-ollama", BaseURL: srv.URL}
		models := []catalog.Model{
			{ID: "m1", ContextWindow: 4096},
			{ID: "m2", ContextWindow: 8192},
		}

		e := &ollamaEnricher{}
		_, err := e.EnrichModels(context.Background(), cfg, &mockResolver{}, models)
		require.NoError(t, err)
		require.Equal(t, 0, calls)
	})

	t.Run("respects /api/ps running window and filters models without tools", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/api/ps" {
				json.NewEncoder(w).Encode(ollamaPsResponse{
					Models: []ollamaRunningModel{{Model: "llama3", ContextLength: 4096}},
				})
				return
			}
			var req map[string]string
			json.NewDecoder(r.Body).Decode(&req)
			switch req["model"] {
			case "llama3:latest":
				json.NewEncoder(w).Encode(ollamaShowResponse{
					ModelInfo:    map[string]any{"llama.context_length": float64(131072)},
					Capabilities: []string{"completion", "tools"},
				})
			case "embed:latest":
				json.NewEncoder(w).Encode(ollamaShowResponse{
					ModelInfo:    map[string]any{"bert.context_length": float64(512)},
					Capabilities: []string{"embedding"},
				})
			}
		}))
		defer srv.Close()

		cfg := Config{ID: "test-ollama", BaseURL: srv.URL + "/v1"}
		models := []catalog.Model{
			{ID: "llama3:latest", Name: "llama3:latest"},
			{ID: "embed:latest", Name: "embed:latest"},
		}
		e := &ollamaEnricher{}
		result, err := e.EnrichModels(context.Background(), cfg, &mockResolver{}, models)
		require.NoError(t, err)
		require.Len(t, result, 1)
		require.Equal(t, "llama3:latest", result[0].ID)
		require.Equal(t, int64(4096), result[0].ContextWindow)
	})
}

func TestExtractContextLength(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		info     map[string]any
		expected int64
	}{
		{"llama key", map[string]any{"llama.context_length": float64(8192)}, 8192},
		{"qwen2 key", map[string]any{"qwen2.context_length": float64(32768)}, 32768},
		{"no context key", map[string]any{"llama.block_count": float64(32)}, 0},
		{"empty map", map[string]any{}, 0},
		{"nil map", nil, 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.expected, extractContextLength(tt.info))
		})
	}
}
