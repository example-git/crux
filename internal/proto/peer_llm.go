package proto

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	fantasy "github.com/example-git/crux/foundation"
	codexresponses "github.com/example-git/crux/internal/oauth/codex/responses"
	oauthusage "github.com/example-git/crux/internal/oauth/usage"
)

const (
	PeerFeatureLLMRelay = "llm_relay_v1"

	PeerDeliveryLLM PeerDeliveryClass = "llm"

	PeerTypeLLMCallStart  PeerMessageType = "llm.call.start"
	PeerTypeLLMCallCancel PeerMessageType = "llm.call.cancel"
	PeerTypeLLMCallPart   PeerMessageType = "llm.call.part"
	PeerTypeLLMCallResult PeerMessageType = "llm.call.result"
	PeerTypeLLMCallError  PeerMessageType = "llm.call.error"

	PeerLLMOpStream         = "stream"
	PeerLLMOpGenerate       = "generate"
	PeerLLMOpGenerateObject = "generate_object"
	PeerLLMOpStreamObject   = "stream_object"
	PeerLLMOpCompact        = "compact"
	PeerLLMOpResetChain     = "reset_chain"
	PeerLLMOpProviderUsage  = "provider_usage"
)

// PeerLLMWireError preserves structured upstream error details across the
// peer-channel boundary so server-side retry, refusal, overflow, and manifest
// error-mapping middlewares behave identically to in-process calls.
type PeerLLMWireError struct {
	Message          string            `json:"message"`
	IsProviderError  bool              `json:"is_provider_error,omitempty"`
	Title            string            `json:"title,omitempty"`
	URL              string            `json:"url,omitempty"`
	StatusCode       int               `json:"status_code,omitempty"`
	RequestBody      []byte            `json:"request_body,omitempty"`
	ResponseHeaders  map[string]string `json:"response_headers,omitempty"`
	ResponseBody     []byte            `json:"response_body,omitempty"`
	Canceled         bool              `json:"canceled,omitempty"`
	DeadlineExceeded bool              `json:"deadline_exceeded,omitempty"`
}

func EncodePeerLLMError(err error) PeerLLMWireError {
	if err == nil {
		return PeerLLMWireError{}
	}
	wire := PeerLLMWireError{
		Message:          err.Error(),
		Canceled:         errors.Is(err, context.Canceled),
		DeadlineExceeded: errors.Is(err, context.DeadlineExceeded),
	}
	var providerErr *fantasy.ProviderError
	if errors.As(err, &providerErr) && providerErr != nil {
		wire.IsProviderError = true
		wire.Title = providerErr.Title
		wire.Message = providerErr.Message
		wire.URL = providerErr.URL
		wire.StatusCode = providerErr.StatusCode
		wire.RequestBody = append([]byte(nil), providerErr.RequestBody...)
		if len(providerErr.ResponseHeaders) > 0 {
			wire.ResponseHeaders = make(map[string]string, len(providerErr.ResponseHeaders))
			for k, v := range providerErr.ResponseHeaders {
				wire.ResponseHeaders[k] = v
			}
		}
		wire.ResponseBody = append([]byte(nil), providerErr.ResponseBody...)
	}
	return wire
}

func (e PeerLLMWireError) DecodeError() error {
	if e.Canceled && !e.IsProviderError {
		return context.Canceled
	}
	if e.DeadlineExceeded && !e.IsProviderError {
		return context.DeadlineExceeded
	}
	if e.IsProviderError {
		return &fantasy.ProviderError{
			Title:           e.Title,
			Message:         e.Message,
			URL:             e.URL,
			StatusCode:      e.StatusCode,
			RequestBody:     append([]byte(nil), e.RequestBody...),
			ResponseHeaders: e.ResponseHeaders,
			ResponseBody:    append([]byte(nil), e.ResponseBody...),
		}
	}
	if e.Message == "" {
		return errors.New("relayed LLM call failed")
	}
	return errors.New(e.Message)
}

// PeerObjectCall is the wire-serializable mirror of foundation.ObjectCall.
// RepairText closures stay on the server and run locally if parsing fails.
type PeerObjectCall struct {
	Prompt            fantasy.Prompt          `json:"prompt"`
	Schema            fantasy.Schema          `json:"schema"`
	SchemaName        string                  `json:"schema_name,omitempty"`
	SchemaDescription string                  `json:"schema_description,omitempty"`
	MaxOutputTokens   *int64                  `json:"max_output_tokens,omitempty"`
	Temperature       *float64                `json:"temperature,omitempty"`
	TopP              *float64                `json:"top_p,omitempty"`
	TopK              *int64                  `json:"top_k,omitempty"`
	PresencePenalty   *float64                `json:"presence_penalty,omitempty"`
	FrequencyPenalty  *float64                `json:"frequency_penalty,omitempty"`
	ProviderOptions   fantasy.ProviderOptions `json:"provider_options,omitempty"`
}

func (c *PeerObjectCall) UnmarshalJSON(data []byte) error {
	var aux struct {
		Prompt            fantasy.Prompt             `json:"prompt"`
		Schema            fantasy.Schema             `json:"schema"`
		SchemaName        string                     `json:"schema_name"`
		SchemaDescription string                     `json:"schema_description"`
		MaxOutputTokens   *int64                     `json:"max_output_tokens"`
		Temperature       *float64                   `json:"temperature"`
		TopP              *float64                   `json:"top_p"`
		TopK              *int64                     `json:"top_k"`
		PresencePenalty   *float64                   `json:"presence_penalty"`
		FrequencyPenalty  *float64                   `json:"frequency_penalty"`
		ProviderOptions   map[string]json.RawMessage `json:"provider_options"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&aux); err != nil {
		return err
	}
	c.Prompt = aux.Prompt
	c.Schema = aux.Schema
	c.SchemaName = aux.SchemaName
	c.SchemaDescription = aux.SchemaDescription
	c.MaxOutputTokens = aux.MaxOutputTokens
	c.Temperature = aux.Temperature
	c.TopP = aux.TopP
	c.TopK = aux.TopK
	c.PresencePenalty = aux.PresencePenalty
	c.FrequencyPenalty = aux.FrequencyPenalty
	if len(aux.ProviderOptions) > 0 {
		opts, err := fantasy.UnmarshalProviderOptions(aux.ProviderOptions)
		if err != nil {
			return fmt.Errorf("unmarshal object call provider options: %w", err)
		}
		c.ProviderOptions = opts
	}
	return nil
}

// PeerObjectResponse wraps foundation.ObjectResponse with polymorphic ProviderMetadata decoding.
type PeerObjectResponse struct {
	Object           any                      `json:"object,omitempty"`
	RawText          string                   `json:"raw_text,omitempty"`
	Usage            fantasy.Usage            `json:"usage"`
	FinishReason     fantasy.FinishReason     `json:"finish_reason,omitempty"`
	Warnings         []fantasy.CallWarning    `json:"warnings,omitempty"`
	ProviderMetadata fantasy.ProviderMetadata `json:"provider_metadata,omitempty"`
}

func (r *PeerObjectResponse) UnmarshalJSON(data []byte) error {
	var aux struct {
		Object           any                        `json:"object"`
		RawText          string                     `json:"raw_text"`
		Usage            fantasy.Usage              `json:"usage"`
		FinishReason     fantasy.FinishReason       `json:"finish_reason"`
		Warnings         []fantasy.CallWarning      `json:"warnings"`
		ProviderMetadata map[string]json.RawMessage `json:"provider_metadata"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&aux); err != nil {
		return err
	}
	r.Object = aux.Object
	r.RawText = aux.RawText
	r.Usage = aux.Usage
	r.FinishReason = aux.FinishReason
	r.Warnings = aux.Warnings
	if len(aux.ProviderMetadata) > 0 {
		meta, err := fantasy.UnmarshalProviderMetadata(aux.ProviderMetadata)
		if err != nil {
			return fmt.Errorf("unmarshal object response provider metadata: %w", err)
		}
		r.ProviderMetadata = meta
	}
	return nil
}

// PeerObjectStreamPart wraps foundation.ObjectStreamPart with polymorphic ProviderMetadata decoding.
type PeerObjectStreamPart struct {
	Type             fantasy.ObjectStreamPartType `json:"type"`
	Object           any                          `json:"object,omitempty"`
	Delta            string                       `json:"delta,omitempty"`
	Usage            fantasy.Usage                `json:"usage"`
	FinishReason     fantasy.FinishReason         `json:"finish_reason,omitempty"`
	Warnings         []fantasy.CallWarning        `json:"warnings,omitempty"`
	ProviderMetadata fantasy.ProviderMetadata     `json:"provider_metadata,omitempty"`
}

func (p *PeerObjectStreamPart) UnmarshalJSON(data []byte) error {
	var aux struct {
		Type             fantasy.ObjectStreamPartType `json:"type"`
		Object           any                          `json:"object"`
		Delta            string                       `json:"delta"`
		Usage            fantasy.Usage                `json:"usage"`
		FinishReason     fantasy.FinishReason         `json:"finish_reason"`
		Warnings         []fantasy.CallWarning        `json:"warnings"`
		ProviderMetadata map[string]json.RawMessage   `json:"provider_metadata"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&aux); err != nil {
		return err
	}
	p.Type = aux.Type
	p.Object = aux.Object
	p.Delta = aux.Delta
	p.Usage = aux.Usage
	p.FinishReason = aux.FinishReason
	p.Warnings = aux.Warnings
	if len(aux.ProviderMetadata) > 0 {
		meta, err := fantasy.UnmarshalProviderMetadata(aux.ProviderMetadata)
		if err != nil {
			return fmt.Errorf("unmarshal object stream part provider metadata: %w", err)
		}
		p.ProviderMetadata = meta
	}
	return nil
}

type PeerLLMCallStart struct {
	RequestID                string            `json:"request_id"`
	AuthorityRevision        uint64            `json:"authority_revision"`
	AuthorityDigest          string            `json:"authority_digest"`
	ProviderID               string            `json:"provider_id"`
	LocalProviderID          string            `json:"local_provider_id,omitempty"`
	ModelID                  string            `json:"model_id"`
	IsSubAgent               bool              `json:"is_sub_agent,omitempty"`
	SessionID                string            `json:"session_id,omitempty"`
	Operation                string            `json:"operation"`
	Call                     *fantasy.Call     `json:"call,omitempty"`
	ObjectCall               *PeerObjectCall   `json:"object_call,omitempty"`
	Headers                  map[string]string `json:"headers,omitempty"`
	UserAgent                string            `json:"user_agent,omitempty"`
	ResponseVerbosity        string            `json:"response_verbosity,omitempty"`
	AnalysisEffort           string            `json:"analysis_effort,omitempty"`
	ExpectedAuthKind         string            `json:"expected_auth_kind,omitempty"`
	ExpectedAccountID        string            `json:"expected_account_id,omitempty"`
	ExpectedCredentialID     string            `json:"expected_credential_id,omitempty"`
	ExpectedDefinitionDigest string            `json:"expected_definition_digest,omitempty"`
}

type PeerLLMCallCancel struct {
	RequestID string `json:"request_id"`
	Reason    string `json:"reason,omitempty"`
}

type PeerLLMCallPart struct {
	RequestID  string                `json:"request_id"`
	Sequence   uint64                `json:"sequence"`
	StreamPart *fantasy.StreamPart   `json:"stream_part,omitempty"`
	ObjectPart *PeerObjectStreamPart `json:"object_part,omitempty"`
	WireError  *PeerLLMWireError     `json:"wire_error,omitempty"`
}

type PeerLLMCallResult struct {
	RequestID        string                           `json:"request_id"`
	Response         *fantasy.Response                `json:"response,omitempty"`
	ObjectResponse   *PeerObjectResponse              `json:"object_response,omitempty"`
	CompactionResult *codexresponses.CompactionResult `json:"compaction_result,omitempty"`
	Usage            *oauthusage.Usage                `json:"usage,omitempty"`
}

type PeerLLMCallError struct {
	RequestID string           `json:"request_id"`
	Error     PeerLLMWireError `json:"error"`
}

func validateLLMCallStart(payload any) error {
	v, ok := peerPayload[PeerLLMCallStart](payload)
	if !ok {
		return errors.New("invalid LLM call start payload")
	}
	if !validPeerID(v.RequestID) || v.ProviderID == "" || (v.ModelID == "" && v.Operation != PeerLLMOpProviderUsage) {
		return errors.New("LLM call start requires request_id, provider_id, and model_id")
	}
	switch v.Operation {
	case PeerLLMOpStream, PeerLLMOpGenerate, PeerLLMOpCompact:
		if v.Call == nil {
			return errors.New("LLM call start requires call payload")
		}
	case PeerLLMOpGenerateObject, PeerLLMOpStreamObject:
		if v.ObjectCall == nil {
			return errors.New("LLM object call start requires object_call payload")
		}
	case PeerLLMOpResetChain:
		if v.SessionID == "" {
			return errors.New("LLM reset_chain requires session_id")
		}
	case PeerLLMOpProviderUsage:
		// Provider usage requires only request_id and provider_id.
	default:
		return fmt.Errorf("unsupported LLM relay operation %q", v.Operation)
	}
	return nil
}

func validateLLMCallCancel(payload any) error {
	v, ok := peerPayload[PeerLLMCallCancel](payload)
	if !ok || !validPeerID(v.RequestID) {
		return errors.New("invalid LLM call cancel payload")
	}
	return nil
}

func validateLLMCallPart(payload any) error {
	v, ok := peerPayload[PeerLLMCallPart](payload)
	if !ok || !validPeerID(v.RequestID) {
		return errors.New("invalid LLM call part payload")
	}
	if v.StreamPart == nil && v.ObjectPart == nil && v.WireError == nil {
		return errors.New("LLM call part requires a stream_part, object_part, or wire_error")
	}
	return nil
}

func validateLLMCallResult(payload any) error {
	v, ok := peerPayload[PeerLLMCallResult](payload)
	if !ok || !validPeerID(v.RequestID) {
		return errors.New("invalid LLM call result payload")
	}
	return nil
}

func validateLLMCallError(payload any) error {
	v, ok := peerPayload[PeerLLMCallError](payload)
	if !ok || !validPeerID(v.RequestID) {
		return errors.New("invalid LLM call error payload")
	}
	return nil
}
