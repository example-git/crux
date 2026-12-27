package log

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/example-git/crux/internal/redact"
)

// NewHTTPClient creates an HTTP client with debug logging enabled when debug mode is on.
func NewHTTPClient() *http.Client {
	return &http.Client{
		Transport: &HTTPRoundTripLogger{
			Transport: http.DefaultTransport,
		},
	}
}

// HTTPRoundTripLogger is an http.RoundTripper that logs requests and responses.
type HTTPRoundTripLogger struct {
	Transport http.RoundTripper
}

// RoundTrip implements http.RoundTripper interface with logging.
func (h *HTTPRoundTripLogger) RoundTrip(req *http.Request) (*http.Response, error) {
	if isPrivateProviderAuthentication(req) {
		// Never inspect arbitrary source input or a rejected response echo.
		return h.Transport.RoundTrip(req)
	}
	debugEnabled := slog.Default().Enabled(req.Context(), slog.LevelDebug)
	if debugEnabled {
		var err error
		var save io.ReadCloser
		save, req.Body, err = drainBody(req.Body)
		if err != nil {
			slog.Error(
				"HTTP request failed",
				"method", req.Method,
				"url", req.URL,
				"error", err,
			)
			return nil, err
		}
		slog.Debug(
			"HTTP Request",
			"method", req.Method,
			"url", req.URL,
			"body", bodyToString(save),
		)
	}

	start := time.Now()
	resp, err := h.Transport.RoundTrip(req)
	duration := time.Since(start)
	if err != nil {
		slog.Error(
			"HTTP request failed",
			"method", req.Method,
			"url", req.URL,
			"duration_ms", duration.Milliseconds(),
			"error", err,
		)
		return resp, err
	}

	if !debugEnabled {
		return resp, nil
	}

	// Recorded as the body is read, not drained up front: draining waits for
	// EOF, which on a stream only arrives when the turn ends.
	logResponse := func(body string, truncated bool) {
		slog.Debug(
			"HTTP Response",
			"status_code", resp.StatusCode,
			"status", resp.Status,
			"headers", formatHeaders(resp.Header),
			"body", body,
			"body_truncated", truncated,
			"content_length", resp.ContentLength,
			"headers_ms", duration.Milliseconds(),
			"body_ms", time.Since(start).Milliseconds(),
		)
	}
	if resp.Body == nil || resp.Body == http.NoBody {
		logResponse("", false)
		return resp, nil
	}
	resp.Body = &recordingBody{inner: resp.Body, log: logResponse}
	return resp, nil
}

// maxRecordedBodyBytes caps how much of a logged body is held in memory. The
// useful part of a stall is the last events before it, so the tail is kept.
const maxRecordedBodyBytes = 1 << 20

// recordingBody keeps the tail of what is read through a response body and
// logs it once the body ends. Reads pass straight through, so streams stream.
//
// A body may be closed from one goroutine while another is blocked in Read,
// which is how a stream gets aborted, so the buffer is guarded.
type recordingBody struct {
	inner     io.ReadCloser
	mu        sync.Mutex
	buf       bytes.Buffer
	truncated bool
	logged    bool
	log       func(body string, truncated bool)
}

func (r *recordingBody) Read(p []byte) (int, error) {
	n, err := r.inner.Read(p)
	if n > 0 {
		r.record(p[:n])
	}
	if err != nil {
		r.flush()
	}
	return n, err
}

func (r *recordingBody) Close() error {
	r.flush()
	return r.inner.Close()
}

// record appends to the tail buffer. The head is discarded only once the
// buffer reaches twice the cap, so a long stream pays one discard per cap's
// worth of bytes rather than one per read.
func (r *recordingBody) record(p []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf.Write(p)
	if r.buf.Len() > 2*maxRecordedBodyBytes {
		r.dropHead()
	}
}

// dropHead discards everything but the last maxRecordedBodyBytes. Callers
// hold mu.
func (r *recordingBody) dropHead() {
	r.truncated = true
	r.buf.Next(r.buf.Len() - maxRecordedBodyBytes)
}

// flush writes the log line once, whether the body ended on its own or was
// closed early.
func (r *recordingBody) flush() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.logged {
		return
	}
	r.logged = true
	if r.buf.Len() > maxRecordedBodyBytes {
		r.dropHead()
	}
	r.log(prettyJSON(r.buf.Bytes()), r.truncated)
}

func bodyToString(body io.ReadCloser) string {
	if body == nil {
		return ""
	}
	src, err := io.ReadAll(body)
	if err != nil {
		slog.Error("Failed to read body", "error", err)
		return ""
	}
	return prettyJSON(src)
}

// prettyJSON indents src when it is JSON and redacts registered runtime secrets.
func prettyJSON(src []byte) string {
	var b bytes.Buffer
	if json.Indent(&b, bytes.TrimSpace(src), "", "  ") != nil {
		return redact.String(string(src))
	}
	return redact.String(b.String())
}

// formatHeaders formats HTTP headers for logging, filtering out sensitive information.
func formatHeaders(headers http.Header) map[string][]string {
	filtered := make(map[string][]string)
	for key, values := range headers {
		if sensitiveName(key) {
			filtered[key] = []string{"[REDACTED]"}
		} else {
			filteredValues := make([]string, len(values))
			for i, value := range values {
				filteredValues[i] = redact.String(value)
			}
			filtered[key] = filteredValues
		}
	}
	return filtered
}

func drainBody(b io.ReadCloser) (r1, r2 io.ReadCloser, err error) {
	if b == nil || b == http.NoBody {
		return http.NoBody, http.NoBody, nil
	}
	var buf bytes.Buffer
	if _, err = buf.ReadFrom(b); err != nil {
		return nil, b, err
	}
	if err = b.Close(); err != nil {
		return nil, b, err
	}
	return io.NopCloser(&buf), io.NopCloser(bytes.NewReader(buf.Bytes())), nil
}
