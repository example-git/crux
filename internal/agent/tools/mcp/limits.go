package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/example-git/crux/internal/config"
	mcpoauth "github.com/example-git/crux/internal/oauth/mcp"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const noAnswer = "did not answer"

var listKinds = []string{"tools", "prompts", "resources"}

// IsRequestTimeout reports whether an MCP server failed to answer a request in time.
func IsRequestTimeout(err error) bool {
	return err != nil && strings.Contains(err.Error(), "MCP server") && strings.Contains(err.Error(), noAnswer)
}

// limitRequests bounds individual MCP calls and capability lists so a hung
// server cannot stall an agent turn or OAuth refresh indefinitely.
func limitRequests(name string, m config.MCPConfig, oauth *mcpoauth.Handler) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			limit, hint := requestLimit(ctx, method, m, oauth)
			if limit == 0 {
				return next(ctx, method, req)
			}
			timedOut := fmt.Errorf("MCP server %q "+noAnswer+" %s within %s%s: %w", name, method, limit, hint, context.DeadlineExceeded)
			ctx, cancel := context.WithTimeoutCause(ctx, limit, timedOut)
			defer cancel()
			result, err := next(ctx, method, req)
			if err != nil && context.Cause(ctx) == timedOut {
				return nil, timedOut
			}
			return result, err
		}
	}
}

func requestLimit(ctx context.Context, method string, m config.MCPConfig, oauth *mcpoauth.Handler) (time.Duration, string) {
	if isCall(method) {
		return m.GetToolTimeout(), " (the user can raise its tool_timeout setting)"
	}
	switch method {
	case "tools/list", "prompts/list", "resources/list":
		if oauth.MaySignIn(ctx) {
			return config.DefaultMCPToolTimeout, ""
		}
		return mcpTimeout(m), " (the user can raise its timeout setting)"
	}
	return 0, ""
}

func isCall(method string) bool {
	return method == "tools/call" || method == "resources/read" || method == "prompts/get"
}

// stdioTransport wraps CommandTransport so writes respect caller cancellation
// when a stdio child stops reading stdin.
type stdioTransport struct {
	*mcp.CommandTransport
}

func (t stdioTransport) unwrapTransport() mcp.Transport { return t.CommandTransport }

func (t stdioTransport) Connect(ctx context.Context) (mcp.Connection, error) {
	conn, err := t.CommandTransport.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return stdioConn{conn, make(chan struct{}, 1)}, nil
}

type stdioConn struct {
	mcp.Connection
	writing chan struct{}
}

func (c stdioConn) Write(ctx context.Context, msg jsonrpc.Message) error {
	select {
	case c.writing <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	written := make(chan error, 1)
	go func() {
		defer func() { <-c.writing }()
		err := c.Connection.Write(ctx, msg)
		written <- err
		if err == nil && ctx.Err() != nil {
			c.cancel(ctx, msg)
		}
	}()
	select {
	case err := <-written:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c stdioConn) cancel(ctx context.Context, msg jsonrpc.Message) {
	req, ok := msg.(*jsonrpc.Request)
	if !ok || !req.IsCall() {
		return
	}
	params, err := json.Marshal(mcp.CancelledParams{RequestID: req.ID.Raw(), Reason: ctx.Err().Error()})
	if err != nil {
		return
	}
	_ = c.Connection.Write(context.WithoutCancel(ctx), &jsonrpc.Request{Method: "notifications/cancelled", Params: params})
}

type staleList struct {
	name string
	kind string
}

func (runtime *Manager) markStale(name, kind string, retry func()) {
	if runtime.stale == nil || retry == nil {
		return
	}
	runtime.stale.Set(staleList{name: name, kind: kind}, retry)
}

func (runtime *Manager) clearStale(name string) {
	if runtime.stale == nil {
		return
	}
	for _, kind := range listKinds {
		runtime.stale.Del(staleList{name: name, kind: kind})
	}
}

func (runtime *Manager) retryStaleLists(name string) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			result, err := next(ctx, method, req)
			if err == nil && isCall(method) && runtime.stale != nil {
				for _, kind := range listKinds {
					key := staleList{name: name, kind: kind}
					if retry, ok := runtime.stale.Take(key); ok {
						go retry()
					}
				}
			}
			return result, err
		}
	}
}
