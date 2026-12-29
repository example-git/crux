package responses

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const sessionStoreIdleTTL = 30 * time.Minute

// SessionStore owns reusable Codex WebSocket and response-chain state. A store
// must be scoped to one Crux workspace/coordinator and shared by rebuilt Codex
// provider instances so conversation state survives model refreshes.
type SessionStore struct {
	mu       sync.Mutex
	sessions map[transportStateKey]*sessionState
}

type sessionState struct {
	mu sync.Mutex

	conn       *websocket.Conn
	readEvents <-chan websocketReadResult
	readStop   chan struct{}
	traceID    string
	token      string
	accountID  string
	lastUsed   time.Time
	turnID     string
	turnState  string
	chain      *responseChain
}

type responseChain struct {
	properties        requestProperties
	sourceRepresented []inputItem
	dynamicContext    string
	responseID        string
}

type requestProperties struct {
	Model             string
	Instructions      string
	Tools             []wireTool
	ToolChoice        string
	ParallelToolCalls bool
	Reasoning         *wireReasoning
	Stream            bool
	Include           []string
	Text              *wireTextFormat
	PromptCacheKey    string
	ServiceTier       string
	Store             bool
}

// NewSessionStore creates an isolated Codex transport-state owner.
func NewSessionStore() *SessionStore {
	return &SessionStore{sessions: make(map[transportStateKey]*sessionState)}
}

func (s *SessionStore) state(key transportStateKey) *sessionState {
	if s == nil {
		return &sessionState{}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessions == nil {
		s.sessions = make(map[transportStateKey]*sessionState)
	}
	now := time.Now()
	for existingKey, state := range s.sessions {
		if !state.mu.TryLock() {
			continue
		}
		// A suggestion can arrive before the conversation request on resume.
		sameSession := existingKey.conversation == key.conversation && existingKey.runtimeScope == key.runtimeScope
		expired := !sameSession && now.Sub(state.lastUsed) > sessionStoreIdleTTL
		identityReplaced := existingKey != key && existingKey.sameConversationPurpose(key)
		if expired || identityReplaced {
			state.closeLocked()
			delete(s.sessions, existingKey)
		}
		state.mu.Unlock()
	}
	if state := s.sessions[key]; state != nil {
		return state
	}
	state := &sessionState{lastUsed: now}
	s.sessions[key] = state
	return state
}

// Close closes every reusable Codex connection and clears all chain state.
func (s *SessionStore) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	states := make([]*sessionState, 0, len(s.sessions))
	for _, state := range s.sessions {
		states = append(states, state)
	}
	s.sessions = make(map[transportStateKey]*sessionState)
	s.mu.Unlock()
	for _, state := range states {
		state.mu.Lock()
		state.closeLocked()
		state.mu.Unlock()
	}
}

func (s *SessionStore) clearChain(key transportStateKey) {
	if s == nil {
		return
	}
	s.mu.Lock()
	state := s.sessions[key]
	s.mu.Unlock()
	if state == nil {
		return
	}
	state.mu.Lock()
	state.clearChainLocked()
	state.lastUsed = time.Now()
	state.mu.Unlock()
}

func (s *SessionStore) resetConversation(endpoint, provider, account, conversationID string) {
	if s == nil || conversationID == "" {
		return
	}
	s.mu.Lock()
	states := make([]*sessionState, 0)
	for key, state := range s.sessions {
		if key.endpoint == endpoint && key.provider == provider && key.account == account && key.conversation == conversationID {
			states = append(states, state)
		}
	}
	s.mu.Unlock()
	for _, state := range states {
		state.mu.Lock()
		state.closeLocked()
		state.lastUsed = time.Now()
		state.mu.Unlock()
	}
}

func (s *sessionState) closeLocked() {
	if s.readStop != nil {
		close(s.readStop)
	}
	if s.conn != nil {
		_ = s.conn.Close()
	}
	s.conn = nil
	s.readEvents = nil
	s.readStop = nil
	s.traceID = ""
	s.token = ""
	s.accountID = ""
	s.turnID, s.turnState = "", ""
	s.chain = nil
}

func (s *sessionState) clearChainLocked() {
	s.chain = nil
}

func propertiesOf(frame *requestFrame) requestProperties {
	return requestProperties{
		Model:             frame.Model,
		Instructions:      frame.Instructions,
		Tools:             cloneWireTools(frame.Tools),
		ToolChoice:        frame.ToolChoice,
		ParallelToolCalls: frame.ParallelToolCalls,
		Reasoning:         cloneJSONValue(frame.Reasoning),
		Stream:            frame.Stream,
		Include:           append([]string(nil), frame.Include...),
		Text:              cloneJSONValue(frame.Text),
		PromptCacheKey:    frame.PromptCacheKey,
		ServiceTier:       frame.ServiceTier,
		Store:             frame.Store,
	}
}

func (s *sessionState) wireRequestLocked(logical *requestFrame) (*requestFrame, bool, string) {
	wire := fullWireRequest(logical)
	if s.chain == nil {
		return wire, false, "no_previous_response"
	}
	if s.chain.responseID == "" {
		s.clearChainLocked()
		return wire, false, "empty_previous_response"
	}
	if !reflect.DeepEqual(s.chain.properties, propertiesOf(logical)) {
		s.clearChainLocked()
		return wire, false, "request_properties_changed"
	}
	if !hasInputPrefix(logical.Input, s.chain.sourceRepresented) {
		if slog.Default().Enabled(context.Background(), slog.LevelDebug) {
			index, field := firstHistoryDifference(logical.Input, s.chain.sourceRepresented)
			slog.Debug("Codex continuation mismatch", "index", index, "field", field, "expected_items", len(s.chain.sourceRepresented), "actual_items", len(logical.Input))
		}
		s.clearChainLocked()
		return wire, false, "history_not_append_only"
	}
	wire.PreviousResponseID = s.chain.responseID
	wire.Input = cloneInputItems(logical.Input[len(s.chain.sourceRepresented):])
	if logical.DynamicContext != "" && logical.DynamicContext != s.chain.dynamicContext {
		wire.Input = append([]inputItem{environmentItem(logical.InstructionItems, logical.DynamicContext)}, wire.Input...)
	}
	return wire, true, ""
}

func (s *sessionState) commitLocked(logical *requestFrame, response *wireResponse) bool {
	if response == nil || response.ID == "" {
		s.clearChainLocked()
		return false
	}
	output, ok := responseInputItems(response.Output)
	if !ok {
		s.clearChainLocked()
		return false
	}
	if logical.ResponsesLite {
		applyFunctionNamespace(output)
	}
	representedInput := logical.Input
	includeOutput := true
	if logical.RequestKind == "compaction" {
		if len(representedInput) == 0 || representedInput[len(representedInput)-1].Type != "compaction_trigger" {
			s.clearChainLocked()
			return false
		}
		representedInput = representedInput[:len(representedInput)-1]
		includeOutput = false
	}
	sourceRepresented := make([]inputItem, 0, len(representedInput)+len(output))
	sourceRepresented = append(sourceRepresented, cloneInputItems(representedInput)...)
	if includeOutput {
		sourceRepresented = append(sourceRepresented, output...)
	}
	s.chain = &responseChain{
		properties:        propertiesOf(logical),
		sourceRepresented: sourceRepresented,
		dynamicContext:    logical.DynamicContext,
		responseID:        response.ID,
	}
	return true
}

func fullWireRequest(logical *requestFrame) *requestFrame {
	wire := cloneRequestFrame(logical)
	wire.PreviousResponseID = ""
	if logical.DynamicContext != "" {
		dynamic := environmentItem(logical.InstructionItems, logical.DynamicContext)
		index := 0
		if logical.InstructionItems && len(wire.Input) > 0 && isBaseInstructionsItem(wire.Input[0]) {
			index = 1
		}
		wire.Input = append(wire.Input, inputItem{})
		copy(wire.Input[index+1:], wire.Input[index:])
		wire.Input[index] = dynamic
	}
	// Tools remain logical request properties for continuation checks. Only a
	// full replay sends their developer prefix; a delta inherits it.
	if logical.ResponsesLite && len(wire.Tools) > 0 {
		wire.Input = append([]inputItem{additionalToolsItem(wire.Tools)}, wire.Input...)
		wire.Tools = nil
	}
	return wire
}

func isBaseInstructionsItem(item inputItem) bool {
	metadata := item.InternalChatMessageMetadataPassthrough
	return item.Type == "message" && item.Role == "developer" && metadata != nil && slices.Contains(metadata.ContentItemKinds, "model.base_instructions")
}

func hasInputPrefix(input, prefix []inputItem) bool {
	if len(input) < len(prefix) {
		return false
	}
	return reflect.DeepEqual(input[:len(prefix)], prefix)
}

// Report only schema names and positions, never content or provider identifiers.
func firstHistoryDifference(input, prefix []inputItem) (int, string) {
	for i := range min(len(input), len(prefix)) {
		if reflect.DeepEqual(input[i], prefix[i]) {
			continue
		}
		a, b := reflect.ValueOf(input[i]), reflect.ValueOf(prefix[i])
		for j := range a.NumField() {
			if !reflect.DeepEqual(a.Field(j).Interface(), b.Field(j).Interface()) {
				return i, a.Type().Field(j).Name
			}
		}
	}
	return len(input), "length"
}

func responseInputItems(rawItems []json.RawMessage) ([]inputItem, bool) {
	items := make([]inputItem, 0, len(rawItems))
	for _, raw := range rawItems {
		var item inputItem
		if err := json.Unmarshal(raw, &item); err != nil {
			return nil, false
		}
		switch item.Type {
		case "message":
			item.ID = ""
		case "reasoning":
			// Replay omits empty content, including an explicit [] on the stream.
			if len(item.Content) == 0 {
				item.Content = nil
			}
			item.Summary = replaySummary(item.Summary)
		case "function_call", "compaction":
		default:
			return nil, false
		}
		items = append(items, item)
	}
	return items, true
}

func cloneRequestFrame(frame *requestFrame) *requestFrame {
	if frame == nil {
		return nil
	}
	clone := *frame
	clone.Input = cloneInputItems(frame.Input)
	clone.Tools = cloneWireTools(frame.Tools)
	clone.Reasoning = cloneJSONValue(frame.Reasoning)
	clone.Include = append([]string(nil), frame.Include...)
	clone.Text = cloneJSONValue(frame.Text)
	clone.ClientMetadata = cloneStringMap(frame.ClientMetadata)
	return &clone
}

func cloneInputItems(items []inputItem) []inputItem {
	if items == nil {
		return nil
	}
	clone := make([]inputItem, len(items))
	for i, item := range items {
		clone[i] = item
		clone[i].Content = append([]messageContent(nil), item.Content...)
		clone[i].Tools = slices.Clone(item.Tools)
		for j := range clone[i].Tools {
			clone[i].Tools[j].Tools = cloneWireTools(item.Tools[j].Tools)
		}
		clone[i].Summary = append(json.RawMessage(nil), item.Summary...)
		if item.InternalChatMessageMetadataPassthrough != nil {
			metadata := *item.InternalChatMessageMetadataPassthrough
			metadata.ContentItemKinds = append([]string(nil), item.InternalChatMessageMetadataPassthrough.ContentItemKinds...)
			clone[i].InternalChatMessageMetadataPassthrough = &metadata
		}
		if item.Output != nil {
			output := *item.Output
			clone[i].Output = &output
		}
	}
	return clone
}

func cloneWireTools(tools []wireTool) []wireTool {
	return cloneJSONValue(tools)
}

func cloneStringMap(values map[string]string) map[string]string {
	if values == nil {
		return nil
	}
	clone := make(map[string]string, len(values))
	for key, value := range values {
		clone[key] = value
	}
	return clone
}

func cloneJSONValue[T any](value T) T {
	data, err := json.Marshal(value)
	if err != nil {
		return value
	}
	var clone T
	if err := json.Unmarshal(data, &clone); err != nil {
		return value
	}
	return clone
}

type transportStateKey struct {
	endpoint     string
	provider     string
	account      string
	model        string
	conversation string
	purpose      string
	transport    string
	runtimeScope string
}

func (k transportStateKey) sameConversationPurpose(other transportStateKey) bool {
	return k.runtimeScope == other.runtimeScope && k.conversation == other.conversation && k.purpose == other.purpose
}

func newTransportStateKey(endpoint, provider, account, modelID, conversationID, purpose, transportIdentity string, runtimeScope ...string) transportStateKey {
	key := transportStateKey{
		endpoint:     endpoint,
		provider:     provider,
		account:      account,
		model:        modelID,
		conversation: conversationID,
		purpose:      purpose,
		transport:    transportIdentity,
	}
	if len(runtimeScope) > 0 {
		key.runtimeScope = runtimeScope[0]
	}
	return key
}

func accountDiscriminator(accountID, token string) string {
	if accountID != "" {
		return "account:" + stableHash(accountID)
	}
	if token != "" {
		return "credential:" + stableHash(token)
	}
	return "anonymous"
}

func promptCacheKey(provider, account, conversationID, purpose string, runtimeScope ...string) string {
	return scopedIdentityHash("crux-codex-cache\x00"+provider+"\x00"+account+"\x00"+conversationID+"\x00"+purpose, runtimeScope)
}

func compatibilityIdentity(provider, account, conversationID, purpose string, runtimeScope ...string) string {
	return scopedIdentityHash("crux-codex-compatibility\x00"+provider+"\x00"+account+"\x00"+conversationID+"\x00"+purpose, runtimeScope)
}

func scopedIdentityHash(identity string, runtimeScope []string) string {
	if len(runtimeScope) > 0 && runtimeScope[0] != "" {
		identity += "\x00client-runtime\x00" + runtimeScope[0]
	}
	return stableHash(identity)
}

func stableHash(value string) string {
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:])
}

func shortHash(value string) string {
	if value == "" {
		return ""
	}
	return stableHash(value)[:12]
}

func toolOutputBytes(items []inputItem) int {
	total := 0
	for _, item := range items {
		if item.Output != nil {
			total += len(*item.Output)
		}
	}
	return total
}
