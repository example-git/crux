package server

import (
	"context"
	"errors"
	"sync"
	"time"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/example-git/crux/internal/agent"
	"github.com/example-git/crux/internal/config"
	codexresponses "github.com/example-git/crux/internal/oauth/codex/responses"
	oauthusage "github.com/example-git/crux/internal/oauth/usage"
	"github.com/example-git/crux/internal/proto"
	"github.com/google/uuid"
)

const defaultLLMRelayAttachWait = 10 * time.Second

type llmPeerKey struct {
	workspaceID string
	principal   string
}

type serverInFlightLLMCall struct {
	peer   *serverPeerChannel
	parts  chan proto.PeerLLMCallPart
	result chan proto.PeerLLMCallResult
	errCh  chan error
	done   chan struct{}
	once   sync.Once
}

func newServerInFlightLLMCall(peer *serverPeerChannel) *serverInFlightLLMCall {
	return &serverInFlightLLMCall{
		peer:   peer,
		parts:  make(chan proto.PeerLLMCallPart, 256),
		result: make(chan proto.PeerLLMCallResult, 1),
		errCh:  make(chan error, 1),
		done:   make(chan struct{}),
	}
}

func (call *serverInFlightLLMCall) fail(err error) {
	call.once.Do(func() {
		select {
		case call.errCh <- err:
		default:
		}
		close(call.done)
	})
}

func (call *serverInFlightLLMCall) finish(result proto.PeerLLMCallResult) {
	call.once.Do(func() {
		select {
		case call.result <- result:
		default:
		}
		close(call.done)
	})
}

type peerLLMHub struct {
	mu             sync.Mutex
	peers          map[llmPeerKey][]*serverPeerChannel
	principalPeers map[string][]*serverPeerChannel
	inFlight       map[string]*serverInFlightLLMCall
	notify         chan struct{}
}

func newPeerLLMHub() *peerLLMHub {
	return &peerLLMHub{
		peers:          map[llmPeerKey][]*serverPeerChannel{},
		principalPeers: map[string][]*serverPeerChannel{},
		inFlight:       map[string]*serverInFlightLLMCall{},
		notify:         make(chan struct{}),
	}
}

func (h *peerLLMHub) signalLocked() {
	close(h.notify)
	h.notify = make(chan struct{})
}

func (h *peerLLMHub) register(workspaceID, principal string, peer *serverPeerChannel) {
	h.mu.Lock()
	defer h.mu.Unlock()
	key := llmPeerKey{workspaceID: workspaceID, principal: principal}
	list := h.peers[key]
	for _, existing := range list {
		if existing == peer {
			return
		}
	}
	h.peers[key] = append(list, peer)
	h.signalLocked()
}

func (h *peerLLMHub) unregister(workspaceID, principal string, peer *serverPeerChannel) {
	h.mu.Lock()
	defer h.mu.Unlock()
	key := llmPeerKey{workspaceID: workspaceID, principal: principal}
	list := h.peers[key]
	for i, existing := range list {
		if existing == peer {
			list = append(list[:i], list[i+1:]...)
			break
		}
	}
	if len(list) == 0 {
		delete(h.peers, key)
	} else {
		h.peers[key] = list
	}
	h.signalLocked()
}

func (h *peerLLMHub) registerPrincipal(principal string, peer *serverPeerChannel) {
	h.mu.Lock()
	defer h.mu.Unlock()
	list := h.principalPeers[principal]
	for _, existing := range list {
		if existing == peer {
			return
		}
	}
	h.principalPeers[principal] = append(list, peer)
	h.signalLocked()
}

func (h *peerLLMHub) unregisterPrincipal(principal string, peer *serverPeerChannel) {
	h.mu.Lock()
	defer h.mu.Unlock()
	list := h.principalPeers[principal]
	for i, existing := range list {
		if existing == peer {
			list = append(list[:i], list[i+1:]...)
			break
		}
	}
	if len(list) == 0 {
		delete(h.principalPeers, principal)
	} else {
		h.principalPeers[principal] = list
	}
	h.signalLocked()
}

func (h *peerLLMHub) failPeer(peer *serverPeerChannel, err error) {
	h.mu.Lock()
	var failed []*serverInFlightLLMCall
	for id, call := range h.inFlight {
		if call.peer == peer {
			failed = append(failed, call)
			delete(h.inFlight, id)
		}
	}
	h.mu.Unlock()
	for _, call := range failed {
		call.fail(err)
	}
}

func (h *peerLLMHub) waitForPeer(ctx context.Context, workspaceID, principal string, budget time.Duration) (*serverPeerChannel, error) {
	deadline := time.Now().Add(budget)
	key := llmPeerKey{workspaceID: workspaceID, principal: principal}
	for {
		h.mu.Lock()
		if list := h.peers[key]; len(list) > 0 {
			// Prefer the most recently attached active channel for this workspace.
			peer := list[len(list)-1]
			h.mu.Unlock()
			return peer, nil
		}
		if list := h.principalPeers[principal]; len(list) > 0 {
			// Fall back to the most recent ready connection-level peer for this
			// principal so headless callers don't need to subscribe to workspace events.
			peer := list[len(list)-1]
			h.mu.Unlock()
			return peer, nil
		}
		waitCh := h.notify
		h.mu.Unlock()
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, errors.New("owning client peer channel is not attached for LLM relay")
		}
		timer := time.NewTimer(remaining)
		select {
		case <-waitCh:
			timer.Stop()
		case <-timer.C:
			return nil, errors.New("timed out waiting for owning client peer channel to attach for LLM relay")
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		}
	}
}

func (h *peerLLMHub) track(requestID string, call *serverInFlightLLMCall) {
	h.mu.Lock()
	h.inFlight[requestID] = call
	h.mu.Unlock()
}

func (h *peerLLMHub) untrack(requestID string) {
	h.mu.Lock()
	call := h.inFlight[requestID]
	delete(h.inFlight, requestID)
	h.mu.Unlock()
	if call != nil {
		call.fail(context.Canceled)
	}
}

func (h *peerLLMHub) handlePart(peer *serverPeerChannel, part proto.PeerLLMCallPart) {
	h.mu.Lock()
	call := h.inFlight[part.RequestID]
	h.mu.Unlock()
	if call == nil || call.peer != peer {
		return
	}
	select {
	case call.parts <- part:
	case <-call.done:
	}
}

func (h *peerLLMHub) handleResult(peer *serverPeerChannel, result proto.PeerLLMCallResult) {
	h.mu.Lock()
	call := h.inFlight[result.RequestID]
	if call != nil && call.peer == peer {
		delete(h.inFlight, result.RequestID)
	}
	h.mu.Unlock()
	if call == nil || call.peer != peer {
		return
	}
	call.finish(result)
}

func (h *peerLLMHub) handleError(peer *serverPeerChannel, payload proto.PeerLLMCallError) {
	h.mu.Lock()
	call := h.inFlight[payload.RequestID]
	if call != nil && call.peer == peer {
		delete(h.inFlight, payload.RequestID)
	}
	h.mu.Unlock()
	if call == nil || call.peer != peer {
		return
	}
	call.fail(payload.Error.DecodeError())
}

func (c *controllerV1) llmHubInstance() *peerLLMHub {
	c.peerLLMHubMu.Lock()
	defer c.peerLLMHubMu.Unlock()
	if c.peerLLMHub == nil {
		c.peerLLMHub = newPeerLLMHub()
	}
	return c.peerLLMHub
}

func (c *controllerV1) registerLLMPeer(workspaceID, principal string, peer *serverPeerChannel) {
	c.llmHubInstance().register(workspaceID, principal, peer)
}

func (c *controllerV1) unregisterLLMPeer(workspaceID, principal string, peer *serverPeerChannel) {
	c.llmHubInstance().unregister(workspaceID, principal, peer)
}

func (c *controllerV1) registerPrincipalLLMPeer(principal string, peer *serverPeerChannel) {
	c.llmHubInstance().registerPrincipal(principal, peer)
}

func (c *controllerV1) unregisterPrincipalLLMPeer(principal string, peer *serverPeerChannel) {
	c.llmHubInstance().unregisterPrincipal(principal, peer)
}

func (c *controllerV1) failLLMPeer(peer *serverPeerChannel, err error) {
	c.llmHubInstance().failPeer(peer, err)
}

func (c *controllerV1) clientLLMRelayForWorkspace(workspaceID string) agent.ClientLLMRelay {
	return &serverPeerLLMRelay{
		hub:         c.llmHubInstance(),
		workspaceID: workspaceID,
	}
}

func (c *controllerV1) clientUsageFetcherForWorkspace(workspaceID string) config.ClientUsageFetcher {
	relay := &serverPeerLLMRelay{
		hub:         c.llmHubInstance(),
		workspaceID: workspaceID,
	}
	return relay.FetchProviderUsage
}

type serverPeerLLMRelay struct {
	hub         *peerLLMHub
	workspaceID string
}

func (r *serverPeerLLMRelay) start(ctx context.Context, meta agent.ClientLLMRequest, op string, call *fantasy.Call, objCall *proto.PeerObjectCall) (string, *serverPeerChannel, *serverInFlightLLMCall, error) {
	peer, err := r.hub.waitForPeer(ctx, r.workspaceID, meta.Principal, defaultLLMRelayAttachWait)
	if err != nil {
		return "", nil, nil, err
	}
	reqID := uuid.NewString()
	flight := newServerInFlightLLMCall(peer)
	r.hub.track(reqID, flight)
	payload := proto.PeerLLMCallStart{
		RequestID:                reqID,
		AuthorityRevision:        meta.AuthorityRevision,
		AuthorityDigest:          meta.AuthorityDigest,
		ProviderID:               meta.ProviderID,
		LocalProviderID:          meta.LocalProviderID,
		ModelID:                  meta.ModelID,
		IsSubAgent:               meta.IsSubAgent,
		SessionID:                meta.SessionID,
		Operation:                op,
		Call:                     call,
		ObjectCall:               objCall,
		Headers:                  meta.Headers,
		UserAgent:                meta.UserAgent,
		ResponseVerbosity:        meta.ResponseVerbosity,
		AnalysisEffort:           meta.AnalysisEffort,
		ExpectedAuthKind:         meta.ExpectedAuthKind,
		ExpectedAccountID:        meta.ExpectedAccountID,
		ExpectedCredentialID:     meta.ExpectedCredentialID,
		ExpectedDefinitionDigest: meta.ExpectedDefinitionDigest,
	}
	if err := peer.enqueue(peerChannelOutbound{workspaceID: r.workspaceID, messageType: proto.PeerTypeLLMCallStart, payload: payload}); err != nil {
		r.hub.untrack(reqID)
		return "", nil, nil, err
	}
	return reqID, peer, flight, nil
}

func (r *serverPeerLLMRelay) cancelRemote(peer *serverPeerChannel, reqID, reason string) {
	if peer == nil {
		return
	}
	_ = peer.enqueue(peerChannelOutbound{
		workspaceID: r.workspaceID,
		messageType: proto.PeerTypeLLMCallCancel,
		payload:     proto.PeerLLMCallCancel{RequestID: reqID, Reason: reason},
	})
}

func (r *serverPeerLLMRelay) Generate(ctx context.Context, meta agent.ClientLLMRequest, call fantasy.Call) (*fantasy.Response, error) {
	reqID, peer, flight, err := r.start(ctx, meta, proto.PeerLLMOpGenerate, &call, nil)
	if err != nil {
		return nil, err
	}
	defer r.hub.untrack(reqID)
	select {
	case res := <-flight.result:
		if res.Response == nil {
			return nil, errors.New("relayed generate call returned no response")
		}
		return res.Response, nil
	case err := <-flight.errCh:
		return nil, err
	case <-ctx.Done():
		r.cancelRemote(peer, reqID, "context canceled")
		return nil, ctx.Err()
	}
}

func (r *serverPeerLLMRelay) Stream(ctx context.Context, meta agent.ClientLLMRequest, call fantasy.Call) (fantasy.StreamResponse, error) {
	reqID, peer, flight, err := r.start(ctx, meta, proto.PeerLLMOpStream, &call, nil)
	if err != nil {
		return nil, err
	}
	return func(yield func(fantasy.StreamPart) bool) {
		defer r.hub.untrack(reqID)
		for {
			select {
			case part := <-flight.parts:
				if part.StreamPart == nil {
					if part.WireError != nil {
						yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: part.WireError.DecodeError()})
						return
					}
					continue
				}
				sp := *part.StreamPart
				if part.WireError != nil {
					sp.Error = part.WireError.DecodeError()
				}
				if !yield(sp) {
					r.cancelRemote(peer, reqID, "consumer stopped")
					return
				}
			case <-flight.done:
				for {
					select {
					case part := <-flight.parts:
						if part.StreamPart == nil {
							continue
						}
						sp := *part.StreamPart
						if part.WireError != nil {
							sp.Error = part.WireError.DecodeError()
						}
						if !yield(sp) {
							return
						}
					default:
						select {
						case err := <-flight.errCh:
							yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: err})
						default:
						}
						return
					}
				}
			case <-ctx.Done():
				r.cancelRemote(peer, reqID, "context canceled")
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: ctx.Err()})
				return
			}
		}
	}, nil
}

func (r *serverPeerLLMRelay) GenerateObject(ctx context.Context, meta agent.ClientLLMRequest, call fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
	objCall := peerObjectCallFromFantasy(call)
	reqID, peer, flight, err := r.start(ctx, meta, proto.PeerLLMOpGenerateObject, nil, &objCall)
	if err != nil {
		return nil, err
	}
	defer r.hub.untrack(reqID)
	select {
	case res := <-flight.result:
		if res.ObjectResponse == nil {
			return nil, errors.New("relayed generate_object call returned no response")
		}
		return &fantasy.ObjectResponse{
			Object:           res.ObjectResponse.Object,
			RawText:          res.ObjectResponse.RawText,
			Usage:            res.ObjectResponse.Usage,
			FinishReason:     res.ObjectResponse.FinishReason,
			Warnings:         res.ObjectResponse.Warnings,
			ProviderMetadata: res.ObjectResponse.ProviderMetadata,
		}, nil
	case err := <-flight.errCh:
		return nil, err
	case <-ctx.Done():
		r.cancelRemote(peer, reqID, "context canceled")
		return nil, ctx.Err()
	}
}

func (r *serverPeerLLMRelay) StreamObject(ctx context.Context, meta agent.ClientLLMRequest, call fantasy.ObjectCall) (fantasy.ObjectStreamResponse, error) {
	objCall := peerObjectCallFromFantasy(call)
	reqID, peer, flight, err := r.start(ctx, meta, proto.PeerLLMOpStreamObject, nil, &objCall)
	if err != nil {
		return nil, err
	}
	return func(yield func(fantasy.ObjectStreamPart) bool) {
		defer r.hub.untrack(reqID)
		for {
			select {
			case part := <-flight.parts:
				if part.ObjectPart == nil {
					if part.WireError != nil {
						yield(fantasy.ObjectStreamPart{Type: fantasy.ObjectStreamPartTypeError, Error: part.WireError.DecodeError()})
						return
					}
					continue
				}
				op := fantasy.ObjectStreamPart{
					Type:             part.ObjectPart.Type,
					Object:           part.ObjectPart.Object,
					Delta:            part.ObjectPart.Delta,
					Usage:            part.ObjectPart.Usage,
					FinishReason:     part.ObjectPart.FinishReason,
					Warnings:         part.ObjectPart.Warnings,
					ProviderMetadata: part.ObjectPart.ProviderMetadata,
				}
				if part.WireError != nil {
					op.Error = part.WireError.DecodeError()
				}
				if !yield(op) {
					r.cancelRemote(peer, reqID, "consumer stopped")
					return
				}
			case <-flight.done:
				for {
					select {
					case part := <-flight.parts:
						if part.ObjectPart == nil {
							continue
						}
						op := fantasy.ObjectStreamPart{
							Type:             part.ObjectPart.Type,
							Object:           part.ObjectPart.Object,
							Delta:            part.ObjectPart.Delta,
							Usage:            part.ObjectPart.Usage,
							FinishReason:     part.ObjectPart.FinishReason,
							Warnings:         part.ObjectPart.Warnings,
							ProviderMetadata: part.ObjectPart.ProviderMetadata,
						}
						if part.WireError != nil {
							op.Error = part.WireError.DecodeError()
						}
						if !yield(op) {
							return
						}
					default:
						select {
						case err := <-flight.errCh:
							yield(fantasy.ObjectStreamPart{Type: fantasy.ObjectStreamPartTypeError, Error: err})
						default:
						}
						return
					}
				}
			case <-ctx.Done():
				r.cancelRemote(peer, reqID, "context canceled")
				yield(fantasy.ObjectStreamPart{Type: fantasy.ObjectStreamPartTypeError, Error: ctx.Err()})
				return
			}
		}
	}, nil
}

func (r *serverPeerLLMRelay) Compact(ctx context.Context, meta agent.ClientLLMRequest, call fantasy.Call) (*codexresponses.CompactionResult, error) {
	reqID, peer, flight, err := r.start(ctx, meta, proto.PeerLLMOpCompact, &call, nil)
	if err != nil {
		return nil, err
	}
	defer r.hub.untrack(reqID)
	select {
	case res := <-flight.result:
		if res.CompactionResult == nil {
			return nil, errors.New("relayed compaction call returned no result")
		}
		return res.CompactionResult, nil
	case err := <-flight.errCh:
		return nil, err
	case <-ctx.Done():
		r.cancelRemote(peer, reqID, "context canceled")
		return nil, ctx.Err()
	}
}

func (r *serverPeerLLMRelay) ResetConversationChain(ctx context.Context, meta agent.ClientLLMRequest, sessionID string) {
	peer, err := r.hub.waitForPeer(ctx, r.workspaceID, meta.Principal, 250*time.Millisecond)
	if err != nil {
		return
	}
	_ = peer.enqueue(peerChannelOutbound{
		workspaceID: r.workspaceID,
		messageType: proto.PeerTypeLLMCallStart,
		payload: proto.PeerLLMCallStart{
			RequestID:         uuid.NewString(),
			AuthorityRevision: meta.AuthorityRevision,
			AuthorityDigest:   meta.AuthorityDigest,
			ProviderID:        meta.ProviderID,
			LocalProviderID:   meta.LocalProviderID,
			ModelID:           meta.ModelID,
			IsSubAgent:        meta.IsSubAgent,
			SessionID:         sessionID,
			Operation:         proto.PeerLLMOpResetChain,
		},
	})
}

func (r *serverPeerLLMRelay) FetchProviderUsage(ctx context.Context, snapshot config.RuntimeSnapshot, binding config.RemoteCredentialBinding, request config.ProviderUsageRequest) (*oauthusage.Usage, error) {
	providerID := request.Owner.ProviderID
	principal := snapshot.ProviderOwnerPrincipal(providerID)
	localProviderID := providerID
	var expectedDefinitionDigest string
	if def, _, err := snapshot.RetainedClientProviderDefinition(providerID); err == nil {
		localProviderID = def.EffectiveLocalProviderID()
		if digest, err := def.LocalRefreshIdentityDigest(); err == nil {
			expectedDefinitionDigest = digest
		}
	}
	meta := agent.ClientLLMRequest{
		Principal:                principal,
		AuthorityRevision:        request.Revision,
		AuthorityDigest:          request.Digest,
		ProviderID:               providerID,
		LocalProviderID:          localProviderID,
		ExpectedAuthKind:         binding.AuthKind,
		ExpectedAccountID:        binding.AccountID,
		ExpectedCredentialID:     binding.CredentialID,
		ExpectedDefinitionDigest: expectedDefinitionDigest,
	}
	reqID, peer, flight, err := r.start(ctx, meta, proto.PeerLLMOpProviderUsage, nil, nil)
	if err != nil {
		return nil, err
	}
	defer r.hub.untrack(reqID)
	select {
	case res := <-flight.result:
		return res.Usage, nil
	case err := <-flight.errCh:
		switch err.Error() {
		case config.ErrProviderUsageAuthority.Error():
			return nil, config.ErrProviderUsageAuthority
		case config.ErrProviderUsageOwner.Error():
			return nil, config.ErrProviderUsageOwner
		case config.ErrProviderUsageCredential.Error():
			return nil, config.ErrProviderUsageCredential
		default:
			return nil, err
		}
	case <-ctx.Done():
		r.cancelRemote(peer, reqID, "context canceled")
		return nil, ctx.Err()
	}
}

func peerObjectCallFromFantasy(call fantasy.ObjectCall) proto.PeerObjectCall {
	return proto.PeerObjectCall{
		Prompt:            call.Prompt,
		Schema:            call.Schema,
		SchemaName:        call.SchemaName,
		SchemaDescription: call.SchemaDescription,
		MaxOutputTokens:   call.MaxOutputTokens,
		Temperature:       call.Temperature,
		TopP:              call.TopP,
		TopK:              call.TopK,
		PresencePenalty:   call.PresencePenalty,
		FrequencyPenalty:  call.FrequencyPenalty,
		ProviderOptions:   call.ProviderOptions,
	}
}
