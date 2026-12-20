package localaddon

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/example-git/crux/internal/client"
	"github.com/example-git/crux/internal/compatibility"
	"github.com/stretchr/testify/require"
)

func TestCodexAttachmentsPreservesNonCodexSources(t *testing.T) {
	dir := t.TempDir()
	notePath := filepath.Join(dir, "note.txt")
	require.NoError(t, os.WriteFile(notePath, []byte("hello copilot"), 0o600))

	attachments, err := codexAttachments(compatibility.Request{
		Source:      "copilot",
		WorkingDir:  dir,
		Attachments: []string{"note.txt"},
	})
	require.NoError(t, err)
	require.Len(t, attachments, 1)
	require.Equal(t, "note.txt", attachments[0].FileName)
	require.Equal(t, []byte("hello copilot"), attachments[0].Content)
}

func TestOneShotStreamCodexEmitsDeltasAndUsage(t *testing.T) {
	var out bytes.Buffer
	stream := newOneShotStream(&out, compatibility.Request{
		Source: "codex",
		Output: compatibility.Output{Mode: compatibility.OutputJSONLines},
	})
	stream.conversationID = "conv-1"
	stream.usage = nativeCompatUsage{InputTokens: 120, OutputTokens: 45, Cost: 0.01}

	require.NoError(t, stream.start())
	_, err := stream.Write([]byte("Hello"))
	require.NoError(t, err)
	_, err = stream.Write([]byte(", world"))
	require.NoError(t, err)
	require.NoError(t, stream.complete())

	var events []map[string]any
	scanner := bufio.NewScanner(&out)
	for scanner.Scan() {
		var event map[string]any
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &event))
		events = append(events, event)
	}
	require.NoError(t, scanner.Err())
	require.Len(t, events, 7)
	require.Equal(t, "thread.started", events[0]["type"])
	require.Equal(t, "turn.started", events[1]["type"])
	require.Equal(t, "item.started", events[2]["type"])
	require.Equal(t, "item.updated", events[3]["type"])
	require.Equal(t, "Hello", events[3]["item"].(map[string]any)["text"])
	require.Equal(t, "item.updated", events[4]["type"])
	require.Equal(t, "Hello, world", events[4]["item"].(map[string]any)["text"])
	require.Equal(t, "item.completed", events[5]["type"])
	require.Equal(t, "turn.completed", events[6]["type"])
	usage := events[6]["usage"].(map[string]any)
	require.EqualValues(t, 120, usage["input_tokens"])
	require.EqualValues(t, 45, usage["output_tokens"])
}

func TestCodexNativeBridgeCloseUsesGracefulIdleShutdownAndPreservesBusyServer(t *testing.T) {
	t.Run("idle server shuts down gracefully without SIGKILL", func(t *testing.T) {
		var shutdownRequested atomic.Bool
		cmd := exec.CommandContext(t.Context(), "sleep", "30")
		require.NoError(t, cmd.Start())
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		t.Cleanup(func() {
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
		})

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/control" {
				shutdownRequested.Store(true)
				w.WriteHeader(http.StatusOK)
				// Simulate the server exiting cleanly right after acknowledging shutdown_if_idle.
				go func() { _ = cmd.Process.Signal(os.Interrupt) }()
				return
			}
			w.WriteHeader(http.StatusOK)
		}))
		defer ts.Close()

		previous := codexClientFactory
		codexClientFactory = func(path string) (*client.Client, error) {
			return client.NewClient(path, "tcp", strings.TrimPrefix(ts.URL, "http://"))
		}
		t.Cleanup(func() { codexClientFactory = previous })

		b := &codexNativeBridge{
			request:    compatibility.Request{WorkingDir: t.TempDir()},
			server:     cmd,
			serverDone: done,
			ready:      true,
		}
		_ = b.Close()
		require.True(t, shutdownRequested.Load(), "Close should request graceful shutdown_if_idle before killing")
	})

	t.Run("busy shared server is not killed on Close", func(t *testing.T) {
		var shutdownRequested atomic.Bool
		cmd := exec.CommandContext(t.Context(), "sleep", "30")
		require.NoError(t, cmd.Start())
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		t.Cleanup(func() {
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
				<-done
			}
		})

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/control":
				shutdownRequested.Store(true)
				w.WriteHeader(http.StatusConflict)
			case "/v1/health":
				w.WriteHeader(http.StatusOK)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		previous := codexClientFactory
		codexClientFactory = func(path string) (*client.Client, error) {
			return client.NewClient(path, "tcp", strings.TrimPrefix(ts.URL, "http://"))
		}
		t.Cleanup(func() { codexClientFactory = previous })

		b := &codexNativeBridge{
			request:    compatibility.Request{WorkingDir: t.TempDir()},
			server:     cmd,
			serverDone: done,
			ready:      true,
		}
		require.NoError(t, b.Close())
		require.True(t, shutdownRequested.Load())
		select {
		case err := <-done:
			t.Fatalf("busy shared server should not have been killed (exited with %v)", err)
		default:
		}
	})
}
