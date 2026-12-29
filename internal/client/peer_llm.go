package client

import (
	"context"
	"errors"
	"time"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/example-git/crux/internal/agent"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/proto"
	"github.com/example-git/crux/internal/stats"
)

func (c *Client) ensureLLMExecutor() *agent.ClientLLMExecutor {
	c.llmExecutorMu.Lock()
	defer c.llmExecutorMu.Unlock()
	if c.llmExecutor == nil {
		c.llmExecutor = agent.NewClientLLMExecutor()
	}
	return c.llmExecutor
}

func (c *Client) closeLLMExecutor() {
	c.llmExecutorMu.Lock()
	exec := c.llmExecutor
	c.llmExecutor = nil
	c.llmExecutorMu.Unlock()
	if exec != nil {
		exec.Close()
	}
}

const (
	canceledLLMCallTTL      = 5 * time.Minute
	maxCanceledLLMCallCache = 4096
)

func (peer *peerChannel) handleLLMCallStart(workspaceID string, start proto.PeerLLMCallStart) {
	if start.Operation == proto.PeerLLMOpResetChain {
		peer.client.ensureLLMExecutor().ResetConversationChain(start.SessionID)
		return
	}
	ctx, cancel := context.WithCancel(peer.ctx)
	peer.llmMu.Lock()
	if _, preCanceled := peer.canceledLLMCalls[start.RequestID]; preCanceled {
		delete(peer.canceledLLMCalls, start.RequestID)
		peer.llmMu.Unlock()
		cancel()
		peer.sendLLMError(workspaceID, start.RequestID, context.Canceled)
		return
	}
	if peer.activeLLMCalls == nil {
		peer.activeLLMCalls = map[string]context.CancelFunc{}
	}
	peer.activeLLMCalls[start.RequestID] = cancel
	peer.llmMu.Unlock()
	go func() {
		defer func() {
			cancel()
			peer.llmMu.Lock()
			delete(peer.activeLLMCalls, start.RequestID)
			peer.llmMu.Unlock()
		}()
		peer.executeLLMCall(ctx, workspaceID, start)
	}()
}

func (peer *peerChannel) handleLLMCallCancel(cancel proto.PeerLLMCallCancel) {
	if cancel.RequestID == "" {
		return
	}
	now := time.Now()
	peer.llmMu.Lock()
	for id, ts := range peer.canceledLLMCalls {
		if now.Sub(ts) > canceledLLMCallTTL {
			delete(peer.canceledLLMCalls, id)
		}
	}
	if fn, exists := peer.activeLLMCalls[cancel.RequestID]; exists {
		delete(peer.activeLLMCalls, cancel.RequestID)
		peer.llmMu.Unlock()
		fn()
		return
	}
	if peer.canceledLLMCalls == nil {
		peer.canceledLLMCalls = map[string]time.Time{}
	}
	if len(peer.canceledLLMCalls) >= maxCanceledLLMCallCache {
		for id := range peer.canceledLLMCalls {
			delete(peer.canceledLLMCalls, id)
			break
		}
	}
	peer.canceledLLMCalls[cancel.RequestID] = now
	peer.llmMu.Unlock()
}

func (peer *peerChannel) sendLLMError(workspaceID, requestID string, err error) {
	_ = peer.enqueue(peerChannelWrite{
		workspaceID: workspaceID,
		messageType: proto.PeerTypeLLMCallError,
		payload: proto.PeerLLMCallError{
			RequestID: requestID,
			Error:     proto.EncodePeerLLMError(err),
		},
	})
}

func (peer *peerChannel) recordRemoteUsage(store *config.ConfigStore, workspaceID string, req agent.ClientLLMRequest, usage fantasy.Usage, cost float64) {
	if peer.client == nil || peer.client.localRuntimeTransport() {
		return
	}
	total := usage.TotalTokens
	if total == 0 {
		total = usage.InputTokens + usage.OutputTokens
	}
	if total == 0 && cost == 0 {
		return
	}
	provider := req.LocalProviderID
	if provider == "" {
		provider = req.ProviderID
	}
	entry := stats.RemoteRelayUsageEntry{
		Timestamp:        time.Now().UTC(),
		ServerAddr:       peer.client.addr,
		WorkspaceID:      workspaceID,
		SessionID:        req.SessionID,
		Provider:         provider,
		Model:            req.ModelID,
		PromptTokens:     max(usage.InputTokens, total-usage.OutputTokens),
		CompletionTokens: usage.OutputTokens,
		TotalTokens:      total,
		Cost:             cost,
	}
	if store != nil {
		_ = stats.RecordRemoteRelayUsageAt(store.RuntimeSnapshot().CentralizedWorkspacesDir(), entry)
		return
	}
	_ = stats.RecordRemoteRelayUsage(entry)
}

func (peer *peerChannel) executeLLMCall(ctx context.Context, workspaceID string, start proto.PeerLLMCallStart) {
	store := peer.client.LocalRuntimeStore()
	if store == nil {
		peer.sendLLMError(workspaceID, start.RequestID, context.Canceled)
		return
	}
	peer.client.attachmentMu.RLock()
	att, hasAtt := peer.client.attachments[workspaceID]
	peer.client.attachmentMu.RUnlock()
	if hasAtt && att.Mode == "client" && att.Revision == start.AuthorityRevision && start.AuthorityDigest != "" && att.Digest != "" && att.Digest != start.AuthorityDigest {
		peer.sendLLMError(workspaceID, start.RequestID, errors.New("relayed LLM call authority digest does not match client accepted runtime"))
		return
	}
	executor := peer.client.ensureLLMExecutor()
	req := agent.ClientLLMRequest{
		AuthorityRevision:        start.AuthorityRevision,
		AuthorityDigest:          start.AuthorityDigest,
		ProviderID:               start.ProviderID,
		LocalProviderID:          start.LocalProviderID,
		ModelID:                  start.ModelID,
		IsSubAgent:               start.IsSubAgent,
		SessionID:                start.SessionID,
		Headers:                  start.Headers,
		UserAgent:                start.UserAgent,
		ResponseVerbosity:        start.ResponseVerbosity,
		AnalysisEffort:           start.AnalysisEffort,
		ExpectedAuthKind:         start.ExpectedAuthKind,
		ExpectedAccountID:        start.ExpectedAccountID,
		ExpectedCredentialID:     start.ExpectedCredentialID,
		ExpectedDefinitionDigest: start.ExpectedDefinitionDigest,
	}
	switch start.Operation {
	case proto.PeerLLMOpGenerate:
		resp, cost, err := executor.Generate(ctx, store, req, *start.Call)
		if err != nil {
			peer.sendLLMError(workspaceID, start.RequestID, err)
			return
		}
		if resp != nil {
			peer.recordRemoteUsage(store, workspaceID, req, resp.Usage, cost)
		}
		_ = peer.enqueue(peerChannelWrite{
			workspaceID: workspaceID,
			messageType: proto.PeerTypeLLMCallResult,
			payload: proto.PeerLLMCallResult{
				RequestID: start.RequestID,
				Response:  resp,
			},
		})
	case proto.PeerLLMOpStream:
		stream, catModel, flatRate, err := executor.Stream(ctx, store, req, *start.Call)
		if err != nil {
			peer.sendLLMError(workspaceID, start.RequestID, err)
			return
		}
		var seq uint64
		var finishUsage fantasy.Usage
		for part := range stream {
			if ctx.Err() != nil {
				peer.sendLLMError(workspaceID, start.RequestID, ctx.Err())
				return
			}
			seq++
			sp := part
			var wireErr *proto.PeerLLMWireError
			if part.Error != nil {
				encoded := proto.EncodePeerLLMError(part.Error)
				wireErr = &encoded
				sp.Error = nil
			}
			if part.Type == fantasy.StreamPartTypeFinish {
				finishUsage = part.Usage
			}
			if err := peer.enqueue(peerChannelWrite{
				workspaceID: workspaceID,
				messageType: proto.PeerTypeLLMCallPart,
				payload: proto.PeerLLMCallPart{
					RequestID:  start.RequestID,
					Sequence:   seq,
					StreamPart: &sp,
					WireError:  wireErr,
				},
			}); err != nil {
				return
			}
		}
		var cost float64
		if !flatRate {
			cost = catModel.CostPer1MIn/1e6*float64(finishUsage.InputTokens) +
				catModel.CostPer1MOut/1e6*float64(finishUsage.OutputTokens) +
				catModel.CostPer1MInCached/1e6*float64(finishUsage.CacheCreationTokens) +
				catModel.CostPer1MOutCached/1e6*float64(finishUsage.CacheReadTokens)
		}
		peer.recordRemoteUsage(store, workspaceID, req, finishUsage, cost)
		_ = peer.enqueue(peerChannelWrite{
			workspaceID: workspaceID,
			messageType: proto.PeerTypeLLMCallResult,
			payload:     proto.PeerLLMCallResult{RequestID: start.RequestID},
		})
	case proto.PeerLLMOpGenerateObject:
		objCall := fantasy.ObjectCall{
			Prompt:            start.ObjectCall.Prompt,
			Schema:            start.ObjectCall.Schema,
			SchemaName:        start.ObjectCall.SchemaName,
			SchemaDescription: start.ObjectCall.SchemaDescription,
			MaxOutputTokens:   start.ObjectCall.MaxOutputTokens,
			Temperature:       start.ObjectCall.Temperature,
			TopP:              start.ObjectCall.TopP,
			TopK:              start.ObjectCall.TopK,
			PresencePenalty:   start.ObjectCall.PresencePenalty,
			FrequencyPenalty:  start.ObjectCall.FrequencyPenalty,
			ProviderOptions:   start.ObjectCall.ProviderOptions,
		}
		resp, cost, err := executor.GenerateObject(ctx, store, req, objCall)
		if err != nil {
			peer.sendLLMError(workspaceID, start.RequestID, err)
			return
		}
		var wireResp *proto.PeerObjectResponse
		if resp != nil {
			peer.recordRemoteUsage(store, workspaceID, req, resp.Usage, cost)
			wireResp = &proto.PeerObjectResponse{
				Object:           resp.Object,
				RawText:          resp.RawText,
				Usage:            resp.Usage,
				FinishReason:     resp.FinishReason,
				Warnings:         resp.Warnings,
				ProviderMetadata: resp.ProviderMetadata,
			}
		}
		_ = peer.enqueue(peerChannelWrite{
			workspaceID: workspaceID,
			messageType: proto.PeerTypeLLMCallResult,
			payload: proto.PeerLLMCallResult{
				RequestID:      start.RequestID,
				ObjectResponse: wireResp,
			},
		})
	case proto.PeerLLMOpStreamObject:
		objCall := fantasy.ObjectCall{
			Prompt:            start.ObjectCall.Prompt,
			Schema:            start.ObjectCall.Schema,
			SchemaName:        start.ObjectCall.SchemaName,
			SchemaDescription: start.ObjectCall.SchemaDescription,
			MaxOutputTokens:   start.ObjectCall.MaxOutputTokens,
			Temperature:       start.ObjectCall.Temperature,
			TopP:              start.ObjectCall.TopP,
			TopK:              start.ObjectCall.TopK,
			PresencePenalty:   start.ObjectCall.PresencePenalty,
			FrequencyPenalty:  start.ObjectCall.FrequencyPenalty,
			ProviderOptions:   start.ObjectCall.ProviderOptions,
		}
		stream, catModel, flatRate, err := executor.StreamObject(ctx, store, req, objCall)
		if err != nil {
			peer.sendLLMError(workspaceID, start.RequestID, err)
			return
		}
		var seq uint64
		var finishUsage fantasy.Usage
		for part := range stream {
			if ctx.Err() != nil {
				peer.sendLLMError(workspaceID, start.RequestID, ctx.Err())
				return
			}
			seq++
			var wireErr *proto.PeerLLMWireError
			if part.Error != nil {
				encoded := proto.EncodePeerLLMError(part.Error)
				wireErr = &encoded
			}
			if part.Type == fantasy.ObjectStreamPartTypeFinish {
				finishUsage = part.Usage
			}
			if err := peer.enqueue(peerChannelWrite{
				workspaceID: workspaceID,
				messageType: proto.PeerTypeLLMCallPart,
				payload: proto.PeerLLMCallPart{
					RequestID: start.RequestID,
					Sequence:  seq,
					ObjectPart: &proto.PeerObjectStreamPart{
						Type:             part.Type,
						Object:           part.Object,
						Delta:            part.Delta,
						Usage:            part.Usage,
						FinishReason:     part.FinishReason,
						Warnings:         part.Warnings,
						ProviderMetadata: part.ProviderMetadata,
					},
					WireError: wireErr,
				},
			}); err != nil {
				return
			}
		}
		var cost float64
		if !flatRate {
			cost = catModel.CostPer1MIn/1e6*float64(finishUsage.InputTokens) +
				catModel.CostPer1MOut/1e6*float64(finishUsage.OutputTokens) +
				catModel.CostPer1MInCached/1e6*float64(finishUsage.CacheCreationTokens) +
				catModel.CostPer1MOutCached/1e6*float64(finishUsage.CacheReadTokens)
		}
		peer.recordRemoteUsage(store, workspaceID, req, finishUsage, cost)
		_ = peer.enqueue(peerChannelWrite{
			workspaceID: workspaceID,
			messageType: proto.PeerTypeLLMCallResult,
			payload:     proto.PeerLLMCallResult{RequestID: start.RequestID},
		})
	case proto.PeerLLMOpCompact:
		result, cost, err := executor.Compact(ctx, store, req, *start.Call)
		if err != nil {
			peer.sendLLMError(workspaceID, start.RequestID, err)
			return
		}
		if result != nil {
			peer.recordRemoteUsage(store, workspaceID, req, result.Usage, cost)
		}
		_ = peer.enqueue(peerChannelWrite{
			workspaceID: workspaceID,
			messageType: proto.PeerTypeLLMCallResult,
			payload: proto.PeerLLMCallResult{
				RequestID:        start.RequestID,
				CompactionResult: result,
			},
		})
	case proto.PeerLLMOpProviderUsage:
		localID := start.LocalProviderID
		if localID == "" {
			localID = start.ProviderID
		}
		usage, err := store.FetchRelayedProviderUsage(ctx, start.ProviderID, localID, start.ExpectedDefinitionDigest, start.ExpectedAuthKind, start.ExpectedAccountID, start.ExpectedCredentialID)
		if err != nil {
			peer.sendLLMError(workspaceID, start.RequestID, err)
			return
		}
		_ = peer.enqueue(peerChannelWrite{
			workspaceID: workspaceID,
			messageType: proto.PeerTypeLLMCallResult,
			payload: proto.PeerLLMCallResult{
				RequestID: start.RequestID,
				Usage:     usage,
			},
		})
	}
}
