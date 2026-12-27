package agent

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"sync"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/example-git/crux/foundation/catalog"
	"github.com/example-git/crux/internal/config"
	codexresponses "github.com/example-git/crux/internal/oauth/codex/responses"
	"github.com/example-git/crux/internal/providerregistry"
	openairesponsestransport "github.com/example-git/crux/internal/providertransport/openairesponses"
)

type clientLLMModelKey struct {
	store                    *config.ConfigStore
	providerID               string
	modelID                  string
	isSubAgent               bool
	responseVerbosity        string
	analysisEffort           string
	expectedCredentialID     string
	expectedDefinitionDigest string
}

type cachedClientLLMModel struct {
	snapshot config.RuntimeSnapshot
	result   clientLLMModelResult
}

// ClientLLMExecutor runs relayed LLM calls directly on the owning client using
// its local ConfigStore, credentials, OAuth refresh state, and stateful
// transport stores (codexSessions, responsesContinuations). Built providers
// and language models are cached per accepted RuntimeSnapshot publication so
// session.id header affinity, TLS/HTTP2 pooling, and declarative WebSocket
// pools remain identical to in-process execution.
type ClientLLMExecutor struct {
	mu                     sync.Mutex
	codexSessions          *codexresponses.SessionStore
	responsesContinuations *openairesponsestransport.ContinuationStore
	models                 map[clientLLMModelKey]cachedClientLLMModel
	closed                 bool
}

func NewClientLLMExecutor() *ClientLLMExecutor {
	return &ClientLLMExecutor{
		codexSessions:          codexresponses.NewSessionStore(),
		responsesContinuations: openairesponsestransport.NewContinuationStore(),
		models:                 make(map[clientLLMModelKey]cachedClientLLMModel),
	}
}

func (e *ClientLLMExecutor) Close() {
	if e == nil {
		return
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	e.closed = true
	e.models = nil
	sessions := e.codexSessions
	continuations := e.responsesContinuations
	e.mu.Unlock()
	if sessions != nil {
		sessions.Close()
	}
	if continuations != nil {
		continuations.Close()
	}
}

type clientLLMModelResult struct {
	model     fantasy.LanguageModel
	compactor RemoteCompactor
	catalog   catalog.Model
	flatRate  bool
}

func (e *ClientLLMExecutor) verifyAcceptedIdentity(ctx context.Context, snapshot config.RuntimeSnapshot, providerID string, req ClientLLMRequest) error {
	if req.ExpectedDefinitionDigest != "" {
		def, _, err := snapshot.ClientProviderRefreshDefinition(providerID)
		if err != nil {
			return fmt.Errorf("relayed LLM call rejected: local provider definition diverged from accepted workspace runtime: %w", err)
		}
		actualDefDigest, err := def.LocalRefreshIdentityDigest()
		if err != nil || actualDefDigest != req.ExpectedDefinitionDigest {
			return errors.New("relayed LLM call rejected: local provider definition diverged from accepted workspace runtime")
		}
	}
	if req.ExpectedAuthKind != "" || req.ExpectedCredentialID != "" {
		actualKind, actualAccount, actualCred, err := snapshot.LocalRelayCredentialIdentity(ctx, providerID)
		if err != nil {
			return fmt.Errorf("relayed LLM call rejected: %w", err)
		}
		if req.ExpectedAuthKind != "" && actualKind != req.ExpectedAuthKind {
			return errors.New("relayed LLM call rejected: local credential type changed from accepted workspace runtime")
		}
		if req.ExpectedAccountID != "" && actualAccount != req.ExpectedAccountID {
			return errors.New("relayed LLM call rejected: active OAuth account changed from accepted workspace runtime")
		}
		if req.ExpectedCredentialID != "" && actualCred != req.ExpectedCredentialID {
			if (actualKind == config.AuthKindOAuthAccount || actualKind == config.AuthKindOAuthToken) && actualAccount == req.ExpectedAccountID {
				return &fantasy.ProviderError{
					StatusCode: http.StatusUnauthorized,
					Title:      "Unauthorized",
					Message:    "accepted OAuth credential rotated on owning client; runtime refresh required",
				}
			}
			return errors.New("relayed LLM call rejected: local credential changed from accepted workspace runtime")
		}
	}
	return nil
}

func (e *ClientLLMExecutor) buildModel(ctx context.Context, store *config.ConfigStore, req ClientLLMRequest) (clientLLMModelResult, error) {
	if store == nil {
		return clientLLMModelResult{}, errors.New("client local runtime store is unavailable")
	}
	e.mu.Lock()
	closed := e.closed
	e.mu.Unlock()
	if closed {
		return clientLLMModelResult{}, errors.New("client LLM executor is closed")
	}
	snapshot := store.RuntimeSnapshot()
	providerID := req.LocalProviderID
	if providerID == "" {
		providerID = req.ProviderID
	}
	providerCfg, ok := snapshot.Config().Providers.Get(providerID)
	if !ok && req.ProviderID != providerID {
		providerID = req.ProviderID
		providerCfg, ok = snapshot.Config().Providers.Get(providerID)
	}
	if !ok {
		return clientLLMModelResult{}, fmt.Errorf("client provider %q is not configured locally", providerID)
	}
	if err := e.verifyAcceptedIdentity(ctx, snapshot, providerID, req); err != nil {
		return clientLLMModelResult{}, err
	}
	key := clientLLMModelKey{
		store:                    store,
		providerID:               providerID,
		modelID:                  req.ModelID,
		isSubAgent:               req.IsSubAgent,
		responseVerbosity:        req.ResponseVerbosity,
		analysisEffort:           req.AnalysisEffort,
		expectedCredentialID:     req.ExpectedCredentialID,
		expectedDefinitionDigest: req.ExpectedDefinitionDigest,
	}
	e.mu.Lock()
	if cached, found := e.models[key]; found && cached.snapshot.SamePublication(snapshot) {
		e.mu.Unlock()
		return cached.result, nil
	}
	e.mu.Unlock()
	var catalogModel catalog.Model
	foundModel := false
	for _, m := range providerCfg.Models {
		if m.ID == req.ModelID {
			catalogModel = m
			foundModel = true
			break
		}
	}
	if !foundModel {
		catalogModel = catalog.Model{ID: req.ModelID}
	}
	selected := config.SelectedModel{Provider: providerID, Model: req.ModelID}
	coord := &coordinator{
		cfg:                    store,
		trafficContext:         ctx,
		codexSessions:          e.codexSessions,
		responsesContinuations: e.responsesContinuations,
	}
	buildOptions := snapshot.Config().Options
	if req.ResponseVerbosity != "" || req.AnalysisEffort != "" {
		var cloned config.Options
		if buildOptions != nil {
			cloned = *buildOptions
		}
		if req.ResponseVerbosity != "" {
			cloned.ResponseVerbosity = req.ResponseVerbosity
		}
		if req.AnalysisEffort != "" {
			cloned.AnalysisEffort = req.AnalysisEffort
		}
		buildOptions = &cloned
	}
	provider, err := coord.buildProviderWithOptions(snapshot, providerCfg, selected, req.IsSubAgent, buildOptions)
	if err != nil {
		return clientLLMModelResult{}, err
	}
	languageModel, err := provider.LanguageModel(ctx, req.ModelID)
	if err != nil {
		return clientLLMModelResult{}, err
	}
	registration, registered := snapshot.ProviderBehaviorRegistration(providerID, providerCfg)
	compaction, _, err := manifestCompaction(registration, registered)
	if err != nil {
		return clientLLMModelResult{}, fmt.Errorf("provider %s compaction: %w", providerID, err)
	}
	var compactor RemoteCompactor
	if compaction != nil && compaction.Mode == "remote-operation" {
		if rc, ok := languageModel.(RemoteCompactor); ok {
			compactor = mapRemoteCompactorErrors(rc, registration)
		}
	}
	if registered {
		languageModel = mapLanguageModelErrors(languageModel, registration)
		if registration.Construction == providerregistry.ConstructionOpenAIResponses {
			continuationProvider, ok := provider.(nativeResponsesContinuationProvider)
			if !ok || continuationProvider.continuationOwner() == "" {
				return clientLLMModelResult{}, fmt.Errorf("provider %s native Responses continuation owner is unavailable", providerID)
			}
			languageModel = openairesponsestransport.NewLifecycleModelWithErrorMappingsAndStore(
				languageModel,
				registration.Operation.Retry,
				registration.Operation.Continuation,
				registration.Errors,
				e.responsesContinuations,
				continuationProvider.continuationOwner(),
				registration.Operation.ToolCodec,
			)
		}
	}
	result := clientLLMModelResult{
		model:     languageModel,
		compactor: compactor,
		catalog:   catalogModel,
		flatRate:  providerCfg.FlatRate,
	}
	e.mu.Lock()
	if !e.closed {
		if e.models == nil {
			e.models = make(map[clientLLMModelKey]cachedClientLLMModel)
		}
		e.models[key] = cachedClientLLMModel{snapshot: snapshot, result: result}
	}
	e.mu.Unlock()
	return result, nil
}

func mergeCallHeaders(existing, override map[string]string) map[string]string {
	if len(existing) == 0 && len(override) == 0 {
		return nil
	}
	merged := maps.Clone(existing)
	if merged == nil {
		merged = make(map[string]string, len(override))
	}
	for k, v := range override {
		merged[k] = v
	}
	return merged
}

func calculateClientUsageCost(model catalog.Model, flatRate bool, usage fantasy.Usage) float64 {
	if flatRate {
		return 0
	}
	return model.CostPer1MIn/1e6*float64(usage.InputTokens) +
		model.CostPer1MOut/1e6*float64(usage.OutputTokens) +
		model.CostPer1MInCached/1e6*float64(usage.CacheCreationTokens) +
		model.CostPer1MOutCached/1e6*float64(usage.CacheReadTokens)
}

func (e *ClientLLMExecutor) Generate(ctx context.Context, store *config.ConfigStore, req ClientLLMRequest, call fantasy.Call) (*fantasy.Response, float64, error) {
	built, err := e.buildModel(ctx, store, req)
	if err != nil {
		return nil, 0, err
	}
	call.Headers = mergeCallHeaders(call.Headers, req.Headers)
	call.UserAgent = req.UserAgent
	resp, err := built.model.Generate(ctx, call)
	if err != nil {
		return nil, 0, err
	}
	cost := 0.0
	if resp != nil {
		cost = calculateClientUsageCost(built.catalog, built.flatRate, resp.Usage)
	}
	return resp, cost, nil
}

func (e *ClientLLMExecutor) Stream(ctx context.Context, store *config.ConfigStore, req ClientLLMRequest, call fantasy.Call) (fantasy.StreamResponse, catalog.Model, bool, error) {
	built, err := e.buildModel(ctx, store, req)
	if err != nil {
		return nil, catalog.Model{}, false, err
	}
	call.Headers = mergeCallHeaders(call.Headers, req.Headers)
	call.UserAgent = req.UserAgent
	stream, err := built.model.Stream(ctx, call)
	if err != nil {
		return nil, catalog.Model{}, false, err
	}
	return stream, built.catalog, built.flatRate, nil
}

func (e *ClientLLMExecutor) GenerateObject(ctx context.Context, store *config.ConfigStore, req ClientLLMRequest, call fantasy.ObjectCall) (*fantasy.ObjectResponse, float64, error) {
	built, err := e.buildModel(ctx, store, req)
	if err != nil {
		return nil, 0, err
	}
	call.Headers = mergeCallHeaders(call.Headers, req.Headers)
	call.UserAgent = req.UserAgent
	resp, err := built.model.GenerateObject(ctx, call)
	if err != nil {
		return nil, 0, err
	}
	cost := 0.0
	if resp != nil {
		cost = calculateClientUsageCost(built.catalog, built.flatRate, resp.Usage)
	}
	return resp, cost, nil
}

func (e *ClientLLMExecutor) StreamObject(ctx context.Context, store *config.ConfigStore, req ClientLLMRequest, call fantasy.ObjectCall) (fantasy.ObjectStreamResponse, catalog.Model, bool, error) {
	built, err := e.buildModel(ctx, store, req)
	if err != nil {
		return nil, catalog.Model{}, false, err
	}
	call.Headers = mergeCallHeaders(call.Headers, req.Headers)
	call.UserAgent = req.UserAgent
	stream, err := built.model.StreamObject(ctx, call)
	if err != nil {
		return nil, catalog.Model{}, false, err
	}
	return stream, built.catalog, built.flatRate, nil
}

func (e *ClientLLMExecutor) Compact(ctx context.Context, store *config.ConfigStore, req ClientLLMRequest, call fantasy.Call) (*codexresponses.CompactionResult, float64, error) {
	built, err := e.buildModel(ctx, store, req)
	if err != nil {
		return nil, 0, err
	}
	if built.compactor == nil {
		return nil, 0, fmt.Errorf("client provider %q remote compaction executor is unavailable", req.ProviderID)
	}
	call.Headers = mergeCallHeaders(call.Headers, req.Headers)
	call.UserAgent = req.UserAgent
	result, err := built.compactor.Compact(ctx, call)
	if err != nil {
		return nil, 0, err
	}
	cost := 0.0
	if result != nil {
		cost = calculateClientUsageCost(built.catalog, built.flatRate, result.Usage)
	}
	return result, cost, nil
}

func (e *ClientLLMExecutor) ResetConversationChain(sessionID string) {
	if e == nil || sessionID == "" {
		return
	}
	if e.responsesContinuations != nil {
		e.responsesContinuations.ResetConversation(sessionID)
	}
	e.mu.Lock()
	models := make([]fantasy.LanguageModel, 0, len(e.models))
	for _, cached := range e.models {
		models = append(models, cached.result.model)
	}
	e.mu.Unlock()
	for _, m := range models {
		if resetter, ok := m.(interface{ ResetConversationChain(string) }); ok {
			resetter.ResetConversationChain(sessionID)
		}
	}
}
