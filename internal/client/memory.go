package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"

	"github.com/example-git/crux/internal/automemory"
)

// MemoryOverview fetches a scope's memory topics, pending conflicts, and recent history.
func (c *Client) MemoryOverview(ctx context.Context, workspaceID string, scope automemory.Scope) (automemory.Overview, error) {
	query := url.Values{"scope": []string{string(scope)}}
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/memory", workspaceID), query, nil)
	if err != nil {
		return automemory.Overview{}, fmt.Errorf("failed to list workspace memory: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return automemory.Overview{}, fmt.Errorf("failed to list workspace memory: %w", err)
	}
	var overview automemory.Overview
	if err := json.NewDecoder(rsp.Body).Decode(&overview); err != nil {
		return automemory.Overview{}, fmt.Errorf("failed to decode workspace memory: %w", err)
	}
	return overview, nil
}

// MemoryTopic fetches one memory topic with its full body.
func (c *Client) MemoryTopic(ctx context.Context, workspaceID string, scope automemory.Scope, file string) (automemory.Entry, error) {
	query := url.Values{
		"scope": []string{string(scope)},
		"file":  []string{file},
	}
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/memory/topic", workspaceID), query, nil)
	if err != nil {
		return automemory.Entry{}, fmt.Errorf("failed to read workspace memory topic: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return automemory.Entry{}, fmt.Errorf("failed to read workspace memory topic: %w", err)
	}
	var entry automemory.Entry
	if err := json.NewDecoder(rsp.Body).Decode(&entry); err != nil {
		return automemory.Entry{}, fmt.Errorf("failed to decode workspace memory topic: %w", err)
	}
	return entry, nil
}

// MemoryOperation applies one user-initiated memory management action.
func (c *Client) MemoryOperation(ctx context.Context, workspaceID string, op automemory.Operation) (*automemory.Entry, error) {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/memory", workspaceID), nil, jsonBody(op), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return nil, fmt.Errorf("failed to apply workspace memory operation: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode == http.StatusNoContent {
		return nil, nil
	}
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to apply workspace memory operation: %w", err)
	}
	var entry automemory.Entry
	if err := json.NewDecoder(rsp.Body).Decode(&entry); err != nil {
		return nil, fmt.Errorf("failed to decode workspace memory result: %w", err)
	}
	return &entry, nil
}
