package log

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestHTTPRoundTripLoggerStreamsWithoutBlocking(t *testing.T) {
	prev := slog.Default()
	var logBuf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	pr, pw := io.Pipe()
	rt := &HTTPRoundTripLogger{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Status:     "200 OK",
				Header:     http.Header{"Content-Type": {"text/event-stream"}},
				Body:       pr,
			}, nil
		}),
	}

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://example.invalid/stream", nil)
	require.NoError(t, err)

	// RoundTrip MUST return before the pipe writer sends EOF.
	resp, err := rt.RoundTrip(req)
	require.NoError(t, err)

	go func() {
		_, _ = pw.Write([]byte("chunk-1\n"))
		_, _ = pw.Write([]byte("chunk-2\n"))
		_ = pw.Close()
	}()

	got, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, "chunk-1\nchunk-2\n", string(got))
	require.True(t, strings.Contains(logBuf.String(), "HTTP Response"))
}
