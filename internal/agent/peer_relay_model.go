package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/example-git/crux/foundation/schema"
	"github.com/example-git/crux/internal/config"
	codexresponses "github.com/example-git/crux/internal/oauth/codex/responses"
	"github.com/example-git/crux/internal/providerregistry"
)

type clientLLMRelayContextKey struct{}

// WithClientLLMRelay attaches a peer-channel LLM relay to ctx so app.New can
// wire it into the initial coordinator before InitCoderAgent runs.
func WithClientLLMRelay(ctx context.Context, relay ClientLLMRelay) context.Context {
	if relay == nil {
		return ctx
	}
	return context.WithValue(ctx, clientLLMRelayContextKey{}, relay)
}

// ClientLLMRelayFromContext retrieves a peer-channel LLM relay attached to ctx.
func ClientLLMRelayFromContext(ctx context.Context) ClientLLMRelay {
	if ctx == nil {
		return nil
	}
	relay, _ := ctx.Value(clientLLMRelayContextKey{}).(ClientLLMRelay)
	return relay
}

// ClientLLMRequest carries the non-secret routing and identity metadata for a
// single client-relayed LLM operation executed on the owning principal's machine.
type ClientLLMRequest struct {
	Principal         string
	AuthorityRevision uint64
	AuthorityDigest   string
	ProviderID        string
	LocalProviderID   string
	ModelID           string
	IsSubAgent        bool
	SessionID         string
	Headers           map[string]string
	UserAgent         string
	ResponseVerbosity        string
	AnalysisEffort           string
	ExpectedAuthKind         string
	ExpectedAccountID        string
	ExpectedCredentialID     string
	ExpectedDefinitionDigest string
}

// ClientLLMRelay dispatches LLM inference, object generation, and remote
// compaction to the owning client over crux-peer-channel-v2 so LLM credentials
// never leave the client.
type ClientLLMRelay interface {
	Generate(ctx context.Context, meta ClientLLMRequest, call fantasy.Call) (*fantasy.Response, error)
	Stream(ctx context.Context, meta ClientLLMRequest, call fantasy.Call) (fantasy.StreamResponse, error)
	GenerateObject(ctx context.Context, meta ClientLLMRequest, call fantasy.ObjectCall) (*fantasy.ObjectResponse, error)
	StreamObject(ctx context.Context, meta ClientLLMRequest, call fantasy.ObjectCall) (fantasy.ObjectStreamResponse, error)
	Compact(ctx context.Context, meta ClientLLMRequest, call fantasy.Call) (*codexresponses.CompactionResult, error)
	ResetConversationChain(ctx context.Context, meta ClientLLMRequest, sessionID string)
}

type peerRelayLanguageModel struct {
	relay             ClientLLMRelay
	store             *config.ConfigStore
	snapshot          config.RuntimeSnapshot
	owner             providerregistry.RegistrationOwner
	principal         string
	providerID        string
	localProviderID   string
	modelID           string
	isSubAgent        bool
	responseVerbosity string
	analysisEffort    string
}

type peerRelayCompactorModel struct {
	peerRelayLanguageModel
}

func newPeerRelayLanguageModel(
	relay ClientLLMRelay,
	store *config.ConfigStore,
	snapshot config.RuntimeSnapshot,
	owner providerregistry.RegistrationOwner,
	principal string,
	providerID string,
	localProviderID string,
	modelID string,
	isSubAgent bool,
	supportsRemoteCompaction bool,
	runtimeOptions *config.Options,
) fantasy.LanguageModel {
	if localProviderID == "" {
		localProviderID = providerID
	}
	var verbosity, effort string
	if runtimeOptions != nil {
		verbosity = runtimeOptions.ResponseVerbosity
		effort = runtimeOptions.AnalysisEffort
	}
	base := peerRelayLanguageModel{
		relay:             relay,
		store:             store,
		snapshot:          snapshot,
		owner:             owner,
		principal:         principal,
		providerID:        providerID,
		localProviderID:   localProviderID,
		modelID:           modelID,
		isSubAgent:        isSubAgent,
		responseVerbosity: verbosity,
		analysisEffort:    effort,
	}
	if supportsRemoteCompaction {
		return peerRelayCompactorModel{peerRelayLanguageModel: base}
	}
	return base
}

func (m peerRelayLanguageModel) Provider() string { return m.providerID }
func (m peerRelayLanguageModel) Model() string    { return m.modelID }

func (m peerRelayLanguageModel) meta(headers map[string]string, userAgent string) (ClientLLMRequest, error) {
	if m.relay == nil {
		return ClientLLMRequest{}, errors.New("client LLM relay transport is unavailable")
	}
	if err := m.snapshot.RuntimeRevocation(); err != nil {
		return ClientLLMRequest{}, err
	}
	if unavailable := m.snapshot.ClientProviderUnavailable(m.providerID); unavailable != nil {
		return ClientLLMRequest{}, unavailable
	}
	if m.store != nil {
		if err := m.store.RuntimeSnapshot().ValidateClientProviderAdmission(m.snapshot, m.owner); err != nil {
			return ClientLLMRequest{}, err
		}
	}
	authority := m.snapshot.RemoteAuthority()
	if authority == nil {
		return ClientLLMRequest{}, errors.New("client runtime authority is unavailable for LLM relay")
	}
	var sessionID string
	var clonedHeaders map[string]string
	if len(headers) > 0 {
		clonedHeaders = maps.Clone(headers)
		sessionID = clonedHeaders["x-session-id"]
	}
	var expectedAuthKind, expectedAccountID, expectedCredentialID, expectedDefinitionDigest string
	if binding, ok := m.snapshot.ClientProviderRelayed(m.providerID); ok {
		expectedAuthKind = binding.AuthKind
		expectedAccountID = binding.AccountID
		expectedCredentialID = binding.CredentialID
	}
	if def, _, err := m.snapshot.RetainedClientProviderDefinition(m.providerID); err == nil {
		if digest, err := def.LocalRefreshIdentityDigest(); err == nil {
			expectedDefinitionDigest = digest
		}
	}
	return ClientLLMRequest{
		Principal:                m.principal,
		AuthorityRevision:        authority.Revision,
		AuthorityDigest:          authority.Digest,
		ProviderID:               m.providerID,
		LocalProviderID:          m.localProviderID,
		ModelID:                  m.modelID,
		IsSubAgent:               m.isSubAgent,
		SessionID:                sessionID,
		Headers:                  clonedHeaders,
		UserAgent:                userAgent,
		ResponseVerbosity:        m.responseVerbosity,
		AnalysisEffort:           m.analysisEffort,
		ExpectedAuthKind:         expectedAuthKind,
		ExpectedAccountID:        expectedAccountID,
		ExpectedCredentialID:     expectedCredentialID,
		ExpectedDefinitionDigest: expectedDefinitionDigest,
	}, nil
}

func (m peerRelayLanguageModel) Generate(ctx context.Context, call fantasy.Call) (*fantasy.Response, error) {
	meta, err := m.meta(call.Headers, call.UserAgent)
	if err != nil {
		return nil, err
	}
	return m.relay.Generate(ctx, meta, call)
}

func (m peerRelayLanguageModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	meta, err := m.meta(call.Headers, call.UserAgent)
	if err != nil {
		return nil, err
	}
	stream, err := m.relay.Stream(ctx, meta, call)
	if err != nil {
		return nil, err
	}
	return func(yield func(fantasy.StreamPart) bool) {
		for part := range stream {
			if err := m.snapshot.RuntimeRevocation(); err != nil {
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: err})
				return
			}
			if !yield(part) {
				return
			}
		}
	}, nil
}

func (m peerRelayLanguageModel) GenerateObject(ctx context.Context, call fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
	meta, err := m.meta(call.Headers, call.UserAgent)
	if err != nil {
		return nil, err
	}
	// Detach RepairText before calling across the relay; run it locally if
	// the client returned RawText that failed schema validation.
	repair := call.RepairText
	wireCall := call
	wireCall.RepairText = nil
	resp, err := m.relay.GenerateObject(ctx, meta, wireCall)
	if err != nil {
		var parseErr *schema.ParseError
		if repair != nil && errors.As(err, &parseErr) && parseErr.RawText != "" {
			repaired, repairErr := repair(ctx, parseErr.RawText, parseErr)
			if repairErr == nil && repaired != "" {
				var parsed any
				if jsonErr := json.Unmarshal([]byte(repaired), &parsed); jsonErr == nil {
					if valErr := schema.ValidateAgainstSchema(parsed, call.Schema); valErr == nil {
						return &fantasy.ObjectResponse{Object: parsed, RawText: repaired}, nil
					}
				}
			}
		}
		return nil, err
	}
	if resp != nil && resp.Object == nil && resp.RawText != "" && repair != nil {
		var parsed any
		if jsonErr := json.Unmarshal([]byte(resp.RawText), &parsed); jsonErr != nil {
			if repaired, repairErr := repair(ctx, resp.RawText, jsonErr); repairErr == nil {
				if jsonErr := json.Unmarshal([]byte(repaired), &parsed); jsonErr == nil {
					if valErr := schema.ValidateAgainstSchema(parsed, call.Schema); valErr != nil {
						return nil, fmt.Errorf("repaired object failed schema validation: %w", valErr)
					}
					resp.Object = parsed
					resp.RawText = repaired
				}
			}
		}
	}
	return resp, nil
}

func (m peerRelayLanguageModel) StreamObject(ctx context.Context, call fantasy.ObjectCall) (fantasy.ObjectStreamResponse, error) {
	meta, err := m.meta(call.Headers, call.UserAgent)
	if err != nil {
		return nil, err
	}
	wireCall := call
	wireCall.RepairText = nil
	stream, err := m.relay.StreamObject(ctx, meta, wireCall)
	if err != nil {
		return nil, err
	}
	return func(yield func(fantasy.ObjectStreamPart) bool) {
		for part := range stream {
			if err := m.snapshot.RuntimeRevocation(); err != nil {
				yield(fantasy.ObjectStreamPart{Type: fantasy.ObjectStreamPartTypeError, Error: err})
				return
			}
			if !yield(part) {
				return
			}
		}
	}, nil
}

func (m peerRelayLanguageModel) ResetConversationChain(sessionID string) {
	meta, err := m.meta(nil, "")
	if err != nil {
		return
	}
	meta.SessionID = sessionID
	m.relay.ResetConversationChain(context.Background(), meta, sessionID)
}

func (m peerRelayCompactorModel) Compact(ctx context.Context, call fantasy.Call) (*codexresponses.CompactionResult, error) {
	meta, err := m.meta(call.Headers, call.UserAgent)
	if err != nil {
		return nil, err
	}
	return m.relay.Compact(ctx, meta, call)
}
