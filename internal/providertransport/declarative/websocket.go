package declarative

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/example-git/crux/internal/providertransport"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/tidwall/sjson"
)

const (
	defaultDeclarativeWSMaxEventBytes  = int64(1 << 20)
	defaultDeclarativeWSIdleTimeout    = 60 * time.Second
	defaultDeclarativeWSConnectTimeout = 15 * time.Second
	defaultDeclarativeWSEventBuffer    = 64
)

var (
	errDeclarativeWSClosed        = errors.New("declarative WebSocket connection closed")
	errDeclarativeWSStreamIdle    = errors.New("declarative WebSocket stream idle timeout")
	errDeclarativeWSStreamBacklog = errors.New("declarative WebSocket stream event backlog exceeded")
)

type wsDialCall struct {
	done chan struct{}
	conn *declarativeWSConn
	err  error
}

type wsConnectionPool struct {
	mu      sync.Mutex
	conns   map[string]*declarativeWSConn
	dialing map[string]*wsDialCall
}

func newWSConnectionPool() *wsConnectionPool {
	return &wsConnectionPool{
		conns:   make(map[string]*declarativeWSConn),
		dialing: make(map[string]*wsDialCall),
	}
}

func (p *wsConnectionPool) acquire(ctx context.Context, key, targetURL string, headers http.Header, dialer websocket.Dialer, maxEventBytes int64, idleTimeout time.Duration) (*declarativeWSConn, error) {
	p.mu.Lock()
	if existing := p.conns[key]; existing != nil && !existing.isClosed() {
		p.mu.Unlock()
		return existing, nil
	}
	if inflight := p.dialing[key]; inflight != nil {
		p.mu.Unlock()
		select {
		case <-inflight.done:
			return inflight.conn, inflight.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	call := &wsDialCall{done: make(chan struct{})}
	p.dialing[key] = call
	p.mu.Unlock()

	conn, resp, err := dialer.DialContext(ctx, targetURL, headers)
	var dialErr error
	if err != nil {
		if resp != nil {
			defer resp.Body.Close()
			body, readErr := readProviderErrorBody(resp.Body)
			dialErr = &fantasy.ProviderError{
				Message:         fmt.Sprintf("WebSocket handshake failed with HTTP %d", resp.StatusCode),
				Cause:           errors.Join(err, readErr),
				URL:             targetURL,
				StatusCode:      resp.StatusCode,
				ResponseHeaders: responseHeaders(resp.Header),
				ResponseBody:    body,
			}
		} else {
			dialErr = err
		}
	}

	p.mu.Lock()
	delete(p.dialing, key)
	if dialErr != nil {
		call.err = dialErr
	} else {
		ws := newDeclarativeWSConn(conn, maxEventBytes, idleTimeout)
		p.conns[key] = ws
		call.conn = ws
	}
	close(call.done)
	p.mu.Unlock()
	return call.conn, call.err
}

func (p *wsConnectionPool) evict(key string, target *declarativeWSConn) {
	p.mu.Lock()
	if p.conns[key] == target {
		delete(p.conns, key)
	}
	p.mu.Unlock()
}

type wsFrameResult struct {
	raw json.RawMessage
	err error
}

type declarativeWSStream struct {
	id     string
	owner  *declarativeWSConn
	events chan wsFrameResult
	once   sync.Once
}

type declarativeWSConn struct {
	conn        *websocket.Conn
	idleTimeout time.Duration

	writeMu sync.Mutex
	mu      sync.Mutex
	streams map[string]*declarativeWSStream
	closed  bool
	err     error
}

func newDeclarativeWSConn(conn *websocket.Conn, maxEventBytes int64, idleTimeout time.Duration) *declarativeWSConn {
	if maxEventBytes <= 0 {
		maxEventBytes = defaultDeclarativeWSMaxEventBytes
	}
	if idleTimeout <= 0 {
		idleTimeout = defaultDeclarativeWSIdleTimeout
	}
	conn.SetReadLimit(maxEventBytes)
	c := &declarativeWSConn{
		conn:        conn,
		idleTimeout: idleTimeout,
		streams:     make(map[string]*declarativeWSStream),
	}
	go c.readLoop()
	return c
}

func (c *declarativeWSConn) isClosed() bool {
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	return closed
}

func (c *declarativeWSConn) open(ctx context.Context, streamID string, frame []byte) (*declarativeWSStream, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stream := &declarativeWSStream{
		id:     streamID,
		owner:  c,
		events: make(chan wsFrameResult, defaultDeclarativeWSEventBuffer),
	}

	c.mu.Lock()
	if c.closed {
		err := c.err
		if err == nil {
			err = errDeclarativeWSClosed
		}
		c.mu.Unlock()
		return nil, err
	}
	if _, exists := c.streams[streamID]; exists {
		c.mu.Unlock()
		return nil, fmt.Errorf("declarative WebSocket stream %q is already active", streamID)
	}
	c.streams[streamID] = stream
	c.mu.Unlock()

	c.writeMu.Lock()
	err := c.conn.WriteMessage(websocket.TextMessage, frame)
	c.writeMu.Unlock()
	if err != nil {
		c.remove(streamID, stream)
		_ = c.shutdown(fmt.Errorf("write declarative WebSocket frame: %w", err))
		return nil, fmt.Errorf("write declarative WebSocket frame: %w", err)
	}
	return stream, nil
}

func (c *declarativeWSConn) readLoop() {
	for {
		messageType, data, err := c.conn.ReadMessage()
		if err != nil {
			_ = c.shutdown(fmt.Errorf("read declarative WebSocket event: %w", err))
			return
		}
		if messageType != websocket.TextMessage && messageType != websocket.BinaryMessage {
			continue
		}
		raw := bytes.TrimSpace(data)
		if len(raw) == 0 {
			continue
		}
		var envelope struct {
			StreamID string `json:"stream_id"`
		}
		_ = json.Unmarshal(raw, &envelope)

		c.mu.Lock()
		var target *declarativeWSStream
		if envelope.StreamID != "" {
			target = c.streams[envelope.StreamID]
		} else if len(c.streams) == 1 {
			for _, only := range c.streams {
				target = only
			}
		} else if len(c.streams) > 1 {
			c.mu.Unlock()
			_ = c.shutdown(errors.New("declarative WebSocket frame is missing stream_id with multiple active streams"))
			return
		}
		c.mu.Unlock()

		if target == nil {
			// Late frame for an already-completed or canceled stream.
			continue
		}
		select {
		case target.events <- wsFrameResult{raw: bytes.Clone(raw)}:
		default:
			c.remove(target.id, target)
			target.close(errDeclarativeWSStreamBacklog)
		}
	}
}

func (c *declarativeWSConn) remove(id string, expected *declarativeWSStream) {
	c.mu.Lock()
	if c.streams[id] == expected {
		delete(c.streams, id)
	}
	c.mu.Unlock()
}

func (c *declarativeWSConn) shutdown(cause error) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.err = cause
	streams := make([]*declarativeWSStream, 0, len(c.streams))
	for _, stream := range c.streams {
		streams = append(streams, stream)
	}
	clear(c.streams)
	c.mu.Unlock()

	err := c.conn.Close()
	for _, stream := range streams {
		stream.close(cause)
	}
	return err
}

func (s *declarativeWSStream) recv(ctx context.Context) (json.RawMessage, error) {
	timer := time.NewTimer(s.owner.idleTimeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		s.cancel()
		return nil, ctx.Err()
	case <-timer.C:
		s.owner.remove(s.id, s)
		s.close(errDeclarativeWSStreamIdle)
		return nil, errDeclarativeWSStreamIdle
	case result, ok := <-s.events:
		if !ok {
			return nil, io.EOF
		}
		return result.raw, result.err
	}
}

func (s *declarativeWSStream) cancel() {
	s.owner.remove(s.id, s)
	s.close(context.Canceled)
}

func (s *declarativeWSStream) finish() {
	s.owner.remove(s.id, s)
	s.close(nil)
}

func (s *declarativeWSStream) close(err error) {
	s.once.Do(func() {
		if err != nil {
			select {
			case s.events <- wsFrameResult{err: err}:
			default:
			}
		}
		close(s.events)
	})
}

func (m *languageModel) websocketTargetAndHeaders(callHeaders map[string]string) (string, http.Header, string, error) {
	base, err := url.Parse(m.provider.Operation.Endpoint.BaseURL)
	if err != nil {
		return "", nil, "", err
	}
	path := strings.ReplaceAll(m.provider.Operation.Path, "{model}", url.PathEscape(m.modelID))
	reference, err := url.Parse(path)
	if err != nil {
		return "", nil, "", err
	}
	target := base.ResolveReference(reference)
	switch strings.ToLower(target.Scheme) {
	case "http":
		target.Scheme = "ws"
	case "https":
		target.Scheme = "wss"
	case "ws", "wss":
	default:
		return "", nil, "", fmt.Errorf("provider %s WebSocket endpoint uses unsupported scheme %q", m.provider.ID, target.Scheme)
	}
	merged := cloneHeaders(callHeaders)
	for key, value := range m.provider.Headers {
		merged[key] = value
	}
	header := make(http.Header, len(merged))
	keys := make([]string, 0, len(merged))
	for key, value := range merged {
		header.Set(key, value)
		keys = append(keys, strings.ToLower(key)+"="+value)
	}
	slices.Sort(keys)
	poolKey := target.String() + "\x00" + strings.Join(keys, "\x00")
	return target.String(), header, poolKey, nil
}

func (m *languageModel) websocketDialer() websocket.Dialer {
	connectTimeout := defaultDeclarativeWSConnectTimeout
	if m.provider.Operation != nil && m.provider.Operation.Timeouts != nil && m.provider.Operation.Timeouts.ConnectSeconds > 0 {
		connectTimeout = time.Duration(m.provider.Operation.Timeouts.ConnectSeconds) * time.Second
	}
	dialer := websocket.Dialer{
		Proxy:            http.ProxyFromEnvironment,
		HandshakeTimeout: connectTimeout,
	}
	client := m.provider.Operation.HTTPClient(m.provider.HTTPClient)
	if client != nil {
		if transport, ok := client.Transport.(*http.Transport); ok && transport != nil {
			if transport.TLSClientConfig != nil {
				dialer.TLSClientConfig = transport.TLSClientConfig.Clone()
			}
			if transport.Proxy != nil {
				dialer.Proxy = transport.Proxy
			}
		}
	}
	return dialer
}

func (m *languageModel) buildWebSocketFrame(document map[string]any, streamID string) ([]byte, error) {
	raw, err := json.Marshal(document)
	if err != nil {
		return nil, err
	}
	if _, hasStreamID := document["stream_id"]; !hasStreamID {
		raw, err = sjson.SetBytes(raw, "stream_id", streamID)
		if err != nil {
			return nil, err
		}
	}
	if m.provider.Operation.Key.Protocol == "openai-responses" {
		if _, hasType := document["type"]; !hasType {
			raw, err = sjson.SetBytes(raw, "type", "response.create")
			if err != nil {
				return nil, err
			}
		}
	}
	return raw, nil
}

func (m *languageModel) streamWebSocket(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	document, err := m.request(call)
	if err != nil {
		return nil, err
	}
	streaming := m.provider.Operation.Streaming
	if streaming == nil {
		return nil, fmt.Errorf("provider %s operation %q has no streaming policy", m.provider.ID, m.provider.Operation.ID)
	}
	targetURL, headers, poolKey, err := m.websocketTargetAndHeaders(call.Headers)
	if err != nil {
		return nil, err
	}
	dialer := m.websocketDialer()
	maxEventBytes := streaming.MaxEventBytes
	if maxEventBytes <= 0 {
		maxEventBytes = defaultDeclarativeWSMaxEventBytes
	}
	idleTimeout := defaultDeclarativeWSIdleTimeout
	if m.provider.Operation.Timeouts != nil && m.provider.Operation.Timeouts.IdleSeconds > 0 {
		idleTimeout = time.Duration(m.provider.Operation.Timeouts.IdleSeconds) * time.Second
	}
	pool := m.provider.wsPool
	if pool == nil {
		pool = newWSConnectionPool()
	}

	policy := m.provider.Operation.Retry
	attempts := max(policy.MaxAttempts, 1)
	attempt := 1

	openStream := func() (*declarativeWSConn, *declarativeWSStream, error) {
		streamID := uuid.NewString()
		frame, frameErr := m.buildWebSocketFrame(document, streamID)
		if frameErr != nil {
			return nil, nil, frameErr
		}
		conn, dialErr := pool.acquire(ctx, poolKey, targetURL, headers, dialer, maxEventBytes, idleTimeout)
		if dialErr != nil {
			return nil, nil, dialErr
		}
		stream, openErr := conn.open(ctx, streamID, frame)
		if openErr != nil {
			pool.evict(poolKey, conn)
			return nil, nil, openErr
		}
		return conn, stream, nil
	}

	conn, stream, err := openStream()
	for err != nil && attempt < attempts && providertransport.RetryOperationError(policy, m.provider.Errors, err, false) {
		retryAfter := ""
		if policy.RetryAfter {
			retryAfter = providertransport.RetryAfterHeader(err)
		}
		if err = providertransport.WaitForRetry(ctx, providertransport.RetryDelay(policy, attempt, retryAfter)); err != nil {
			return nil, err
		}
		attempt++
		conn, stream, err = openStream()
	}
	if err != nil {
		return nil, providertransport.MapError(m.provider.Errors, err)
	}

	return func(yield func(fantasy.StreamPart) bool) {
		for {
			state := &declarativeStreamState{}
			lifecycle := newStreamLifecycle(m.provider.ID)
			consumerStopped := false
			emitted := false
			var streamErr error
			var retryErr error

			for {
				raw, recvErr := stream.recv(ctx)
				if recvErr != nil {
					if !errors.Is(recvErr, io.EOF) {
						streamErr = recvErr
					}
					break
				}
				if streaming.DoneMarker != "" && string(raw) == streaming.DoneMarker {
					break
				}
				doc, decodeErr := decodeJSONDocument(raw)
				if decodeErr != nil {
					streamErr = decodeErr
					break
				}
				if transformErr := providertransport.ApplyJSONPipeline(doc, m.provider.Operation.ResponseTransform, m.provider.Values); transformErr != nil {
					streamErr = transformErr
					break
				}
				parts, terminal, mapErr := m.mapDocumentEventWithState(doc, usagePolicyForSource(m.provider.Usage, "stream"), state)
				if mapErr != nil {
					streamErr = mapErr
					break
				}
				parts, mapErr = lifecycle.normalize(parts)
				if mapErr != nil {
					streamErr = mapErr
					break
				}
				for _, part := range parts {
					if part.Type == fantasy.StreamPartTypeError {
						providertransport.MapError(m.provider.Errors, part.Error)
						if attempt < attempts && providertransport.RetryOperationError(policy, m.provider.Errors, part.Error, emitted) {
							retryErr = part.Error
							break
						}
					}
					if !yield(part) {
						consumerStopped = true
						break
					}
					if part.Type != fantasy.StreamPartTypeWarnings {
						emitted = true
					}
				}
				if consumerStopped || retryErr != nil {
					break
				}
				if terminal {
					stream.finish()
					break
				}
			}

			if consumerStopped {
				stream.cancel()
				return
			}
			if retryErr == nil && streamErr != nil && attempt < attempts && providertransport.RetryOperationError(policy, m.provider.Errors, streamErr, emitted) {
				retryErr = streamErr
			}
			if retryErr != nil {
				stream.cancel()
				if conn != nil && conn.isClosed() {
					pool.evict(poolKey, conn)
				}
				for {
					retryAfter := ""
					if policy.RetryAfter {
						retryAfter = providertransport.RetryAfterHeader(retryErr)
					}
					if waitErr := providertransport.WaitForRetry(ctx, providertransport.RetryDelay(policy, attempt, retryAfter)); waitErr != nil {
						yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: waitErr})
						return
					}
					attempt++
					conn, stream, err = openStream()
					if err == nil {
						break
					}
					providertransport.MapError(m.provider.Errors, err)
					if attempt >= attempts || !providertransport.RetryOperationError(policy, m.provider.Errors, err, false) {
						yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: err})
						return
					}
					retryErr = err
				}
				continue
			}
			stream.finish()
			if streamErr != nil {
				providertransport.MapError(m.provider.Errors, streamErr)
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: streamErr})
				return
			}
			if !state.terminal && streaming.RequireTerminal {
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: fmt.Errorf("provider %s stream ended without a mapped finish or error event", m.provider.ID)})
			}
			return
		}
	}, nil
}
