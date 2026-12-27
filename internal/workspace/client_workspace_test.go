package workspace

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/internal/agent/notify"
	"github.com/example-git/crux/internal/client"
	"github.com/example-git/crux/internal/commands"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/message"
	"github.com/example-git/crux/internal/permission"
	"github.com/example-git/crux/internal/proto"
	"github.com/example-git/crux/internal/providerregistry"
	"github.com/example-git/crux/internal/pubsub"
	"github.com/example-git/crux/internal/session"
	"github.com/example-git/crux/internal/skills"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

func TestSessionProtocolPreservesContextOccupancy(t *testing.T) {
	wire := proto.Session{ID: "session", PromptTokens: 100000, CompletionTokens: 1000, UnseenLocalTokens: 35000}
	encoded, err := json.Marshal(wire)
	require.NoError(t, err)
	var decoded proto.Session
	require.NoError(t, json.Unmarshal(encoded, &decoded))
	current := protoToSession(decoded)
	require.EqualValues(t, 136000, current.ContextTokens())
	require.True(t, current.ContextEstimated())
	require.Equal(t, wire, sessionToProto(current))
}

func TestClientWorkspaceSessionGoalMutations(t *testing.T) {
	requests := make([]proto.SessionGoalRequest, 0, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPut, r.Method)
		require.Equal(t, "/v1/workspaces/ws-1/sessions/session-1/goal", r.URL.Path)
		var request proto.SessionGoalRequest
		require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
		requests = append(requests, request)

		goal := proto.Goal{}
		switch request.Action {
		case "set":
			goal = proto.Goal{
				Objective:  request.Objective,
				Status:     string(session.GoalStatusActive),
				Generation: 1,
			}
		case "status":
			goal = proto.Goal{
				Objective:  "ship the feature",
				Status:     request.Status,
				Generation: request.Generation,
				Error:      request.Error,
			}
		case "stop":
			goal = proto.Goal{Objective: "ship the feature", Status: string(session.GoalStatusPaused), Generation: request.Generation + 1}
		case "clear":
			goal.Generation = 3
		default:
			t.Fatalf("unexpected goal action %q", request.Action)
		}
		require.NoError(t, json.NewEncoder(w).Encode(proto.Session{
			ID:   "session-1",
			Goal: goal,
		}))
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	remote, err := client.NewClient(t.TempDir(), "tcp", u.Host)
	require.NoError(t, err)
	workspace := NewClientWorkspace(remote, proto.Workspace{ID: "ws-1"})

	set, err := workspace.SetSessionGoal(t.Context(), "session-1", "ship the feature")
	require.NoError(t, err)
	require.Equal(t, session.Goal{
		Objective:  "ship the feature",
		Status:     session.GoalStatusActive,
		Generation: 1,
	}, set.Goal)

	paused, err := workspace.SetSessionGoalStatus(t.Context(), "session-1", 1, session.GoalStatusPaused, "waiting")
	require.NoError(t, err)
	require.Equal(t, session.Goal{
		Objective:  "ship the feature",
		Status:     session.GoalStatusPaused,
		Generation: 1,
		Error:      "waiting",
	}, paused.Goal)

	stopped, err := workspace.StopSessionGoal(t.Context(), "session-1", 1)
	require.NoError(t, err)
	require.Equal(t, session.Goal{Objective: "ship the feature", Status: session.GoalStatusPaused, Generation: 2}, stopped.Goal)

	cleared, err := workspace.ClearSessionGoal(t.Context(), "session-1")
	require.NoError(t, err)
	require.Equal(t, session.Goal{Generation: 3}, cleared.Goal)
	require.Equal(t, []proto.SessionGoalRequest{
		{Action: "set", Objective: "ship the feature"},
		{Action: "status", Status: string(session.GoalStatusPaused), Generation: 1, Error: "waiting"},
		{Action: "stop", Generation: 1},
		{Action: "clear"},
	}, requests)
}

func TestClientWorkspaceRefreshRejectsReverseOrderOwnerSnapshot(t *testing.T) {
	ownerA := providerregistry.RegistrationOwner{
		ProviderID:      "same",
		Construction:    providerregistry.ConstructionGenericJSON,
		HasManifest:     true,
		ManifestID:      "plugin.same",
		ManifestVersion: "1.0.0",
	}
	ownerB := ownerA
	ownerB.ManifestVersion = "2.0.0"
	workspaceSnapshot := func(owner providerregistry.RegistrationOwner, model string) proto.Workspace {
		return proto.Workspace{
			ID: "ws-1",
			Config: &config.Config{
				Models: map[config.SelectedModelType]config.SelectedModel{
					config.SelectedModelTypeLarge: {Provider: owner.ProviderID, Model: model},
				},
				Options: &config.Options{},
			},
			ProviderSurfaces: []providerregistry.Surface{{ID: owner.ProviderID, Owner: &owner}},
		}
	}

	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	secondStarted := make(chan struct{})
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodGet, r.Method)
		require.Equal(t, "/v1/workspaces/ws-1", r.URL.Path)
		switch requests.Add(1) {
		case 1:
			close(firstStarted)
			<-releaseFirst
			require.NoError(t, json.NewEncoder(w).Encode(workspaceSnapshot(ownerA, "model-a")))
		case 2:
			close(secondStarted)
			require.NoError(t, json.NewEncoder(w).Encode(workspaceSnapshot(ownerB, "model-b")))
		default:
			http.Error(w, "unexpected refresh", http.StatusInternalServerError)
		}
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	remote, err := client.NewClient(t.TempDir(), "tcp", u.Host)
	require.NoError(t, err)
	workspace := NewClientWorkspace(remote, workspaceSnapshot(ownerA, "initial"))

	firstDone := make(chan struct{})
	go func() {
		workspace.refreshWorkspace()
		close(firstDone)
	}()
	<-firstStarted

	secondDone := make(chan struct{})
	go func() {
		workspace.refreshWorkspace()
		close(secondDone)
	}()
	<-secondStarted
	<-secondDone

	bound, ok := workspace.Config().ProviderOwner(ownerB.ProviderID)
	require.True(t, ok)
	require.Equal(t, ownerB, bound)
	require.Equal(t, "model-b", workspace.Config().Models[config.SelectedModelTypeLarge].Model)

	close(releaseFirst)
	<-firstDone
	bound, ok = workspace.Config().ProviderOwner(ownerB.ProviderID)
	require.True(t, ok)
	require.Equal(t, ownerB, bound)
	require.Equal(t, "model-b", workspace.Config().Models[config.SelectedModelTypeLarge].Model)
}

// TestProtoToMessageToolResult ensures that ToolResult metadata,
// data, and MIME type survive the conversion from proto on the
// client. Without these fields the TUI cannot render rich tool
// output (e.g. syntax-highlighted code from view, diffs from edit,
// images, etc.) and falls back to the raw LLM-facing string.
func TestProtoToMessageToolResult(t *testing.T) {
	t.Parallel()

	payload := []byte("{ \"lexical\": 1.00e+2 }")
	envelope, err := message.NewProviderMetadataEnvelope("missing.plugin", 5, message.ProviderMetadataScopeToolResult, payload)
	require.NoError(t, err)

	src := proto.Message{
		ID:   "m1",
		Role: proto.Tool,
		Parts: []proto.ContentPart{
			proto.ToolResult{
				ToolCallID:       "call-1",
				Name:             "view",
				Content:          "<file>\n  1| hi\n</file>",
				Data:             "base64data",
				MIMEType:         "image/png",
				Metadata:         `{"file_path":"/tmp/x","content":"hi"}`,
				IsError:          false,
				ProviderExecuted: true,
				ProviderMetadata: message.ProviderMetadata{envelope},
			},
		},
	}

	got := protoToMessage(src)
	require.Len(t, got.Parts, 1)
	tr, ok := got.Parts[0].(message.ToolResult)
	require.True(t, ok, "expected message.ToolResult, got %T", got.Parts[0])
	require.Equal(t, "call-1", tr.ToolCallID)
	require.Equal(t, "view", tr.Name)
	require.Equal(t, "<file>\n  1| hi\n</file>", tr.Content)
	require.Equal(t, "base64data", tr.Data)
	require.Equal(t, "image/png", tr.MIMEType)
	require.Equal(t, `{"file_path":"/tmp/x","content":"hi"}`, tr.Metadata)
	require.False(t, tr.IsError)
	require.True(t, tr.ProviderExecuted)
	require.Len(t, tr.ProviderMetadata, 1)
	require.Equal(t, payload, tr.ProviderMetadata[0].Payload)
}

func TestProtoToMessagePreservesUserTurnContext(t *testing.T) {
	turn := message.UserTurnContext{TodoState: "empty", TodoReminder: "original reminder"}
	source := proto.Message{Role: proto.User, Parts: []proto.ContentPart{proto.TextContent{Text: "user text", Context: turn}}}
	decoded := protoToMessage(source)
	require.Equal(t, "user text", decoded.Content().Text)
	require.Equal(t, turn, decoded.Content().Context)
}

func TestProtoToMessagePreservesAllProviderMetadataScopes(t *testing.T) {
	t.Parallel()

	makeEnvelope := func(scope message.ProviderMetadataScope) message.ProviderMetadataEnvelope {
		envelope, err := message.NewProviderMetadataEnvelope("missing.plugin", 13, scope, []byte(`{ "number" : -0.00e-0 }`))
		require.NoError(t, err)
		return envelope
	}
	src := proto.Message{Role: proto.Assistant, Parts: []proto.ContentPart{
		proto.TextContent{Text: "text", ProviderMetadata: message.ProviderMetadata{makeEnvelope(message.ProviderMetadataScopeText), makeEnvelope(message.ProviderMetadataScopeCompaction)}},
		proto.ReasoningContent{Thinking: "reasoning", ProviderMetadata: message.ProviderMetadata{makeEnvelope(message.ProviderMetadataScopeReasoning)}},
		proto.ToolCall{ID: "call", Name: "tool", Input: "{}", Finished: true, ProviderExecuted: true, ProviderMetadata: message.ProviderMetadata{makeEnvelope(message.ProviderMetadataScopeToolCall)}},
		proto.ToolResult{ToolCallID: "call", Name: "tool", Content: "result", ProviderExecuted: true, ProviderMetadata: message.ProviderMetadata{makeEnvelope(message.ProviderMetadataScopeToolResult)}},
		proto.ProviderMetadataContent{ProviderMetadata: message.ProviderMetadata{
			makeEnvelope(message.ProviderMetadataScopeMessage),
			makeEnvelope(message.ProviderMetadataScopeContinuation),
		}},
	}}

	decoded := protoToMessage(src)
	require.Len(t, decoded.Parts, 5)
	text := decoded.Parts[0].(message.TextContent)
	require.Equal(t, message.ProviderMetadataScopeText, text.ProviderMetadata[0].Scope)
	require.Equal(t, message.ProviderMetadataScopeCompaction, text.ProviderMetadata[1].Scope)
	require.Equal(t, message.ProviderMetadataScopeReasoning, decoded.Parts[1].(message.ReasoningContent).ProviderMetadata[0].Scope)
	toolCall := decoded.Parts[2].(message.ToolCall)
	require.True(t, toolCall.ProviderExecuted)
	require.Equal(t, message.ProviderMetadataScopeToolCall, toolCall.ProviderMetadata[0].Scope)
	toolResult := decoded.Parts[3].(message.ToolResult)
	require.True(t, toolResult.ProviderExecuted)
	require.Equal(t, message.ProviderMetadataScopeToolResult, toolResult.ProviderMetadata[0].Scope)
	metadata := decoded.Parts[4].(message.ProviderMetadataContent).ProviderMetadata
	require.Equal(t, message.ProviderMetadataScopeMessage, metadata[0].Scope)
	require.Equal(t, message.ProviderMetadataScopeContinuation, metadata[1].Scope)
	var envelopes message.ProviderMetadata
	for _, part := range decoded.Parts {
		switch value := part.(type) {
		case message.TextContent:
			envelopes = append(envelopes, value.ProviderMetadata...)
		case message.ReasoningContent:
			envelopes = append(envelopes, value.ProviderMetadata...)
		case message.ToolCall:
			envelopes = append(envelopes, value.ProviderMetadata...)
		case message.ToolResult:
			envelopes = append(envelopes, value.ProviderMetadata...)
		case message.ProviderMetadataContent:
			envelopes = append(envelopes, value.ProviderMetadata...)
		}
	}
	require.Len(t, envelopes, 7)
	for _, envelope := range envelopes {
		require.Equal(t, []byte(`{ "number" : -0.00e-0 }`), envelope.Payload)
	}
}

func TestClientWorkspaceListMessagesPreservesUnknownProviderMetadata(t *testing.T) {
	payload := []byte(`{ "lexical" : 1.2300e+02 }`)
	envelope := func(scope message.ProviderMetadataScope) message.ProviderMetadataEnvelope {
		value, err := message.NewProviderMetadataEnvelope("missing.plugin", 29, scope, payload)
		require.NoError(t, err)
		return value
	}
	wire := []proto.Message{{
		ID:       "message-1",
		Role:     proto.Assistant,
		Provider: "missing.plugin",
		Model:    "future-model",
		Parts: []proto.ContentPart{
			proto.TextContent{Text: "text", ProviderMetadata: message.ProviderMetadata{envelope(message.ProviderMetadataScopeText), envelope(message.ProviderMetadataScopeCompaction)}},
			proto.ReasoningContent{Thinking: "reasoning", ProviderMetadata: message.ProviderMetadata{envelope(message.ProviderMetadataScopeReasoning)}},
			proto.ToolCall{ID: "call", Name: "tool", Input: "{}", ProviderExecuted: true, ProviderMetadata: message.ProviderMetadata{envelope(message.ProviderMetadataScopeToolCall)}},
			proto.ToolResult{ToolCallID: "call", Name: "tool", Content: "result", ProviderExecuted: true, ProviderMetadata: message.ProviderMetadata{envelope(message.ProviderMetadataScopeToolResult)}},
			proto.ProviderMetadataContent{ProviderMetadata: message.ProviderMetadata{envelope(message.ProviderMetadataScopeMessage), envelope(message.ProviderMetadataScopeContinuation)}},
		},
	}}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodGet, r.Method)
		require.Equal(t, "/v1/workspaces/ws-1/sessions/session-1/messages", r.URL.Path)
		require.NoError(t, json.NewEncoder(w).Encode(wire))
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
	require.NoError(t, err)

	messages, err := NewClientWorkspace(c, proto.Workspace{ID: "ws-1"}).ListMessages(t.Context(), "session-1")
	require.NoError(t, err)
	require.Len(t, messages, 1)
	require.Equal(t, "missing.plugin", messages[0].Provider)
	require.Equal(t, "future-model", messages[0].Model)

	var metadata message.ProviderMetadata
	for _, part := range messages[0].Parts {
		switch value := part.(type) {
		case message.TextContent:
			metadata = append(metadata, value.ProviderMetadata...)
		case message.ReasoningContent:
			metadata = append(metadata, value.ProviderMetadata...)
		case message.ToolCall:
			require.True(t, value.ProviderExecuted)
			metadata = append(metadata, value.ProviderMetadata...)
		case message.ToolResult:
			require.True(t, value.ProviderExecuted)
			metadata = append(metadata, value.ProviderMetadata...)
		case message.ProviderMetadataContent:
			metadata = append(metadata, value.ProviderMetadata...)
		}
	}
	require.Len(t, metadata, 7)
	for _, value := range metadata {
		require.Equal(t, payload, value.Payload)
	}
}

// TestClientWorkspace_PermissionGrantMapping verifies that
// PermissionGrant on the ClientWorkspace serializes a one-time grant
// (proto.PermissionAllow) and PermissionGrantPersistent serializes a
// persistent grant (proto.PermissionAllowForSession). A swap between
// these two would silently flip "allow once" into "remember for the
// session", and vice versa, so we pin the wire mapping here.
func TestClientWorkspace_PermissionGrantMapping(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		call func(*ClientWorkspace, permission.PermissionRequest)
		want proto.PermissionAction
	}{
		{
			name: "Grant -> PermissionAllow",
			call: func(w *ClientWorkspace, p permission.PermissionRequest) {
				w.PermissionGrant(p)
			},
			want: proto.PermissionAllow,
		},
		{
			name: "GrantPersistent -> PermissionAllowForSession",
			call: func(w *ClientWorkspace, p permission.PermissionRequest) {
				w.PermissionGrantPersistent(p)
			},
			want: proto.PermissionAllowForSession,
		},
		{
			name: "Deny -> PermissionDeny",
			call: func(w *ClientWorkspace, p permission.PermissionRequest) {
				w.PermissionDeny(p)
			},
			want: proto.PermissionDeny,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var got proto.PermissionGrant
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, http.MethodPost, r.Method)
				require.Equal(t, "/v1/workspaces/ws-1/permissions/grant", r.URL.Path)
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				require.NoError(t, json.Unmarshal(body, &got))
				require.NoError(t, json.NewEncoder(w).Encode(proto.PermissionGrantResponse{Resolved: true}))
			}))
			defer srv.Close()

			u, err := url.Parse(srv.URL)
			require.NoError(t, err)
			c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
			require.NoError(t, err)

			ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1"})

			perm := permission.PermissionRequest{
				ID:          "req-1",
				SessionID:   "sess-1",
				ToolCallID:  "tc-1",
				ToolName:    "tool",
				Description: "do thing",
				Action:      "act",
				Path:        "/tmp/p",
			}
			tc.call(ws, perm)

			require.Equal(t, tc.want, got.Action)
			require.Equal(t, "req-1", got.Permission.ID)
			require.Equal(t, "sess-1", got.Permission.SessionID)
			require.Equal(t, "tc-1", got.Permission.ToolCallID)
			require.Equal(t, "tool", got.Permission.ToolName)
			require.Equal(t, "act", got.Permission.Action)
			require.Equal(t, "/tmp/p", got.Permission.Path)
		})
	}
}

// TestProtoToSkillStates verifies that the wire representation of skill
// discovery states reconstructs identical values on the client,
// including synthetic errors derived from Error strings.
func TestProtoToSkillStates(t *testing.T) {
	t.Parallel()

	in := []proto.SkillState{
		{Name: "ok", Path: "/p/ok", State: proto.SkillStateNormal},
		{Name: "broken", Path: "/p/broken", State: proto.SkillStateError, Error: "bad frontmatter"},
	}

	got := protoToSkillStates(in)
	require.Len(t, got, 2)
	require.Equal(t, "ok", got[0].Name)
	require.Equal(t, skills.StateNormal, got[0].State)
	require.NoError(t, got[0].Err)
	require.Equal(t, "broken", got[1].Name)
	require.Equal(t, skills.StateError, got[1].State)
	require.EqualError(t, got[1].Err, "bad frontmatter")
}

// TestTranslateEvent_Skills verifies that an incoming proto.SkillsEvent
// is converted into pubsub.Event[skills.Event] and that the
// client-process skill cache is updated as a side effect, so callers
// reading skills.GetLatestStates see fresh data after each delta.
func TestTranslateEventPreservesAgentProvider(t *testing.T) {
	t.Parallel()

	owner := providerregistry.RegistrationOwner{
		ProviderID:      "provider",
		Construction:    providerregistry.ConstructionGenericJSON,
		HasManifest:     true,
		ManifestID:      "plugin.provider",
		ManifestVersion: "2.0.0",
	}
	w := NewClientWorkspace(nil, proto.Workspace{})
	out := w.translateEvent(pubsub.Event[proto.AgentEvent]{
		Type: pubsub.CreatedEvent,
		Payload: proto.AgentEvent{
			Type:       proto.AgentEventType("re_authenticate"),
			ProviderID: owner.ProviderID,
			Owner:      &owner,
		},
	})
	got, ok := out.(pubsub.Event[notify.Notification])
	require.True(t, ok)
	require.Equal(t, notify.TypeReAuthenticate, got.Payload.Type)
	require.Equal(t, owner.ProviderID, got.Payload.ProviderID)
	require.Equal(t, owner, got.Payload.Owner)
}

func TestTranslateEvent_Skills(t *testing.T) {
	// Not parallel - touches the package-level skills cache via the
	// manager constructed with WithGlobalMirror.
	prev := skills.GetLatestStates()
	t.Cleanup(func() { skills.SetLatestStates(prev) })

	skills.SetLatestStates(nil)

	w := NewClientWorkspace(nil, proto.Workspace{})
	ev := pubsub.Event[proto.SkillsEvent]{
		Type: pubsub.UpdatedEvent,
		Payload: proto.SkillsEvent{
			States: []proto.SkillState{
				{Name: "from-server", Path: "/p", State: proto.SkillStateNormal},
			},
		},
	}

	out := w.translateEvent(ev)
	got, ok := out.(pubsub.Event[skills.Event])
	require.True(t, ok, "expected pubsub.Event[skills.Event], got %T", out)
	require.Len(t, got.Payload.States, 1)
	require.Equal(t, "from-server", got.Payload.States[0].Name)

	// Manager (with WithGlobalMirror) propagated to the package cache.
	cached := skills.GetLatestStates()
	require.Len(t, cached, 1)
	require.Equal(t, "from-server", cached[0].Name)
}

// TestNewClientWorkspace_SeedsSkillsCache verifies that the snapshot in
// proto.Workspace.Skills populates the package-level cache the TUI
// reads at construction time, eliminating the race between TUI startup
// and the first workspace-channel event.
func TestNewClientWorkspace_SeedsSkillsCache(t *testing.T) {
	// Not parallel - touches the package-level skills cache.
	prev := skills.GetLatestStates()
	t.Cleanup(func() { skills.SetLatestStates(prev) })

	skills.SetLatestStates(nil)

	_ = NewClientWorkspace(nil, proto.Workspace{
		Skills: []proto.SkillState{
			{Name: "seeded", Path: "/p", State: proto.SkillStateNormal},
		},
	})

	got := skills.GetLatestStates()
	require.Len(t, got, 1)
	require.Equal(t, "seeded", got[0].Name)
}

func TestClientWorkspaceListMCPPrompts(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v1/workspaces/ws-1/mcp/prompts", r.URL.Path)
		require.NoError(t, json.NewEncoder(w).Encode([]proto.MCPPrompt{
			{
				ID:       "server:review",
				PromptID: "review",
				ClientID: "server",
				Arguments: []proto.MCPPromptArgument{
					{ID: "focus", Title: "Focus", Required: true},
				},
			},
		}))
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
	require.NoError(t, err)
	workspace := NewClientWorkspace(c, proto.Workspace{ID: "ws-1"})

	got, err := workspace.ListMCPPrompts(t.Context())
	require.NoError(t, err)
	require.Equal(t, []commands.MCPPrompt{
		{
			ID:       "server:review",
			PromptID: "review",
			ClientID: "server",
			Arguments: []commands.Argument{
				{ID: "focus", Title: "Focus", Required: true},
			},
		},
	}, got)
}

func TestClientWorkspaceListMCPPromptsServerError(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
	require.NoError(t, err)
	workspace := NewClientWorkspace(c, proto.Workspace{ID: "ws-1"})

	_, err = workspace.ListMCPPrompts(t.Context())
	require.Error(t, err)
	require.Contains(t, err.Error(), "status code 500")
}

// TestClientWorkspace_ReconnectsOnStreamDrop verifies that the event
// subscription loop reconnects after the workspace channel drops instead of
// leaving the TUI permanently orphaned (which surfaced as a stuck
// "coder agent is offline"), and that Shutdown stops the loop.
// newUnixHTTPServer starts an HTTP server bound to a local unix socket and
// returns a client connected to it. The real peer-channel dial refuses
// insecure TCP (mutual TLS or a local socket are required), so every test
// below that exercises the actual subscription loop needs this instead of
// httptest.NewServer's TCP listener.
func newUnixHTTPServer(t *testing.T, handler http.Handler) *client.Client {
	t.Helper()
	root, err := os.MkdirTemp("", "crx-workspace-test-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	address := filepath.Join(root, "test.sock")
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", address)
	require.NoError(t, err)
	srv := &http.Server{Handler: handler}
	finished := make(chan error, 1)
	go func() { finished <- srv.Serve(listener) }()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = listener.Close()
		select {
		case <-finished:
		case <-time.After(5 * time.Second):
			t.Error("unix http test server did not stop")
		}
	})
	c, err := client.NewClient(t.TempDir(), "unix", address)
	require.NoError(t, err)
	return c
}

// peerChannelHandshakeForTest upgrades r to the real peer-channel v2
// subprotocol, completes the hello/ready handshake, and returns the
// client's workspace-attach request so the caller can decide how to
// acknowledge it. Production's subscription loop dials exclusively
// through this v2 protocol; it has no v1 fallback.
// peerWriteOrAbandon writes a peer-channel frame and reports whether the
// write succeeded. Several tests here shut a client down while it is mid
// reconnect, which races the client closing this very connection; that is
// an expected outcome of the test, not a protocol bug, so the caller
// abandons the connection instead of failing.
func peerWriteOrAbandon(t *testing.T, connection *websocket.Conn, data []byte) bool {
	t.Helper()
	return connection.WriteMessage(websocket.TextMessage, data) == nil
}

// peerReadOrAbandon reads one peer-channel frame for the same reason
// peerWriteOrAbandon exists: a read failure here (deadline, EOF, reset)
// means the client already went away, not that the mock got bad data.
func peerReadOrAbandon(t *testing.T, connection *websocket.Conn) ([]byte, bool) {
	t.Helper()
	_, data, err := connection.ReadMessage()
	if err != nil {
		return nil, false
	}
	return data, true
}

func peerChannelHandshakeForTest(t *testing.T, w http.ResponseWriter, r *http.Request) (*websocket.Conn, string, proto.PeerDecodedMessage, bool) {
	t.Helper()
	require.Equal(t, "/v1/peer-channel", r.URL.Path)
	connection, err := (&websocket.Upgrader{Subprotocols: []string{proto.PeerChannelProtocol}}).Upgrade(w, r, nil)
	require.NoError(t, err)

	data, ok := peerReadOrAbandon(t, connection)
	if !ok {
		_ = connection.Close()
		return nil, "", proto.PeerDecodedMessage{}, false
	}
	hello, err := proto.DecodePeerMessage(data, proto.PeerDirectionClientToServer)
	require.NoError(t, err)
	require.Equal(t, proto.PeerTypeHello, hello.Envelope.Type)
	epoch := hello.Envelope.Epoch

	ackData, err := proto.EncodePeerMessage(epoch, 1, "server-1", hello.Envelope.MessageID, "", proto.PeerTypeAcknowledgement, proto.PeerAcknowledgement{Status: proto.WorkspaceChannelStatusOK})
	require.NoError(t, err)
	if !peerWriteOrAbandon(t, connection, ackData) {
		_ = connection.Close()
		return nil, "", proto.PeerDecodedMessage{}, false
	}
	readyData, err := proto.EncodePeerMessage(epoch, 2, "server-2", "", "", proto.PeerTypeReady, proto.PeerReady{})
	require.NoError(t, err)
	if !peerWriteOrAbandon(t, connection, readyData) {
		_ = connection.Close()
		return nil, "", proto.PeerDecodedMessage{}, false
	}

	data, ok = peerReadOrAbandon(t, connection)
	if !ok {
		_ = connection.Close()
		return nil, "", proto.PeerDecodedMessage{}, false
	}
	attach, err := proto.DecodePeerMessage(data, proto.PeerDirectionClientToServer)
	require.NoError(t, err)
	require.Equal(t, proto.PeerTypeWorkspaceAttach, attach.Envelope.Type)
	return connection, epoch, attach, true
}

// serveWorkspaceChannelForTest completes the peer-channel v2 handshake,
// acknowledges the workspace-attach successfully, and then either holds
// the connection open (reading until the client disconnects) or closes it
// immediately to simulate a stream drop.
func serveWorkspaceChannelForTest(t *testing.T, w http.ResponseWriter, r *http.Request, hold bool) {
	t.Helper()
	connection, epoch, attach, ok := peerChannelHandshakeForTest(t, w, r)
	if !ok {
		return
	}
	defer connection.Close()
	data, err := proto.EncodePeerMessage(epoch, 3, "server-3", attach.Envelope.MessageID, attach.Envelope.WorkspaceID, proto.PeerTypeAcknowledgement, proto.PeerAcknowledgement{Status: proto.WorkspaceChannelStatusOK})
	require.NoError(t, err)
	if !peerWriteOrAbandon(t, connection, data) {
		return
	}
	if hold {
		_, _, _ = connection.ReadMessage()
	}
}

func TestClientWorkspaceReconnectRefreshesMissedConfiguration(t *testing.T) {
	originalInitial, originalMax := channelReconnectInitialBackoff, channelReconnectMaxBackoff
	channelReconnectInitialBackoff, channelReconnectMaxBackoff = time.Millisecond, time.Millisecond
	defer func() { channelReconnectInitialBackoff, channelReconnectMaxBackoff = originalInitial, originalMax }()
	var subscriptions, refreshes atomic.Int32
	snapshot := func(model string) proto.Workspace {
		return proto.Workspace{ID: "ws-1", Config: &config.Config{
			Models:  map[config.SelectedModelType]config.SelectedModel{config.SelectedModelTypeLarge: {Provider: "test", Model: model}},
			Options: &config.Options{},
		}}
	}
	sdk := newUnixHTTPServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/peer-channel":
			count := subscriptions.Add(1)
			serveWorkspaceChannelForTest(t, w, r, count > 1)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/workspaces/ws-1":
			if refreshes.Add(1) == 1 {
				http.Error(w, "temporary snapshot failure", http.StatusServiceUnavailable)
				return
			}
			_ = json.NewEncoder(w).Encode(snapshot("changed-while-detached"))
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	workspace := NewClientWorkspace(sdk, snapshot("original"))
	messages := make(chan ConnectionEvent, 10)
	done := make(chan struct{})
	go func() {
		workspace.SubscribeEvents(func(message tuiloop.Msg) {
			if event, ok := message.(ConnectionEvent); ok {
				messages <- event
			}
		})
		close(done)
	}()
	defer func() {
		workspace.subCancel()
		<-done
	}()
	for {
		select {
		case event := <-messages:
			if event.State == ConnectionRecovered {
				require.False(t, event.Recreated)
				require.Equal(t, "changed-while-detached", workspace.Config().Models[config.SelectedModelTypeLarge].Model)
				require.EqualValues(t, 2, refreshes.Load())
				require.EqualValues(t, 3, subscriptions.Load())
				return
			}
		case <-time.After(3 * time.Second):
			t.Fatal("reconnect did not refresh the missed configuration")
		}
	}
}

func TestClientWorkspace_ReconnectsOnStreamDrop(t *testing.T) {
	// Shrink the backoff so several reconnects happen quickly.
	origInitial, origMax := channelReconnectInitialBackoff, channelReconnectMaxBackoff
	channelReconnectInitialBackoff = 5 * time.Millisecond
	channelReconnectMaxBackoff = 20 * time.Millisecond
	t.Cleanup(func() {
		channelReconnectInitialBackoff = origInitial
		channelReconnectMaxBackoff = origMax
	})

	var subscribes atomic.Int32
	c := newUnixHTTPServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/workspaces/ws-1" && r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(proto.Workspace{ID: "ws-1"})
			return
		}
		if r.URL.Path != "/v1/peer-channel" {
			w.WriteHeader(http.StatusOK)
			return
		}
		subscribes.Add(1)
		serveWorkspaceChannelForTest(t, w, r, false)
	}))

	ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1"})

	done := make(chan struct{})
	go func() {
		ws.runSubscription(func(tuiloop.Msg) {})
		close(done)
	}()

	// The loop must reconnect several times as the server keeps
	// dropping the channel.
	require.Eventually(t, func() bool { return subscribes.Load() >= 3 },
		2*time.Second, 5*time.Millisecond,
		"subscription loop should reconnect after the channel drops")

	// Shutdown cancels the subscription context; the loop must return.
	ws.Shutdown()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("runSubscription did not return after Shutdown")
	}
}

// TestClientWorkspace_SubscriptionStopsWhenServerDown verifies the
// reconnect loop does not spin forever after Shutdown even when it can
// never connect (server unreachable).
func TestClientWorkspace_SubscriptionStopsWhenServerDown(t *testing.T) {
	origInitial, origMax := channelReconnectInitialBackoff, channelReconnectMaxBackoff
	channelReconnectInitialBackoff = 5 * time.Millisecond
	channelReconnectMaxBackoff = 20 * time.Millisecond
	t.Cleanup(func() {
		channelReconnectInitialBackoff = origInitial
		channelReconnectMaxBackoff = origMax
	})

	// Port 1 is not listening: SubscribeEvents fails on every attempt.
	c, err := client.NewClient(t.TempDir(), "tcp", "127.0.0.1:1")
	require.NoError(t, err)
	ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1"})

	done := make(chan struct{})
	go func() {
		ws.runSubscription(func(tuiloop.Msg) {})
		close(done)
	}()

	// Let it retry a few times, then shut down.
	time.Sleep(30 * time.Millisecond)
	ws.Shutdown()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("runSubscription did not return after Shutdown while server was down")
	}
}

// TestClientWorkspace_AgentReadyErr distinguishes a server that reports
// an uninitialized agent from a server that cannot be reached, so the UI
// can show an actionable message instead of a blanket "agent offline".
func TestClientWorkspace_AgentReadyErr(t *testing.T) {
	t.Parallel()

	t.Run("ready", func(t *testing.T) {
		t.Parallel()
		ws := agentInfoWorkspace(t, proto.AgentInfo{IsReady: true})
		require.NoError(t, ws.AgentReadyErr())
		require.True(t, ws.AgentIsReady())
	})

	t.Run("not initialized", func(t *testing.T) {
		t.Parallel()
		ws := agentInfoWorkspace(t, proto.AgentInfo{IsReady: false})
		err := ws.AgentReadyErr()
		require.ErrorIs(t, err, ErrAgentNotInitialized)
		require.NotErrorIs(t, err, ErrServerUnreachable)
		require.False(t, ws.AgentIsReady())
	})

	t.Run("server unreachable", func(t *testing.T) {
		t.Parallel()
		c, err := client.NewClient(t.TempDir(), "tcp", "127.0.0.1:1")
		require.NoError(t, err)
		ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1"})
		readyErr := ws.AgentReadyErr()
		require.ErrorIs(t, readyErr, ErrServerUnreachable)
		require.NotErrorIs(t, readyErr, ErrAgentNotInitialized)
		require.False(t, ws.AgentIsReady())
	})
}

// agentInfoWorkspace returns a ClientWorkspace whose server answers the
// agent-info endpoint with the given info.
func agentInfoWorkspace(t *testing.T, info proto.AgentInfo) *ClientWorkspace {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v1/workspaces/ws-1/agent", r.URL.Path)
		require.NoError(t, json.NewEncoder(w).Encode(info))
	}))
	t.Cleanup(srv.Close)

	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
	require.NoError(t, err)
	return NewClientWorkspace(c, proto.Workspace{ID: "ws-1"})
}

// -- Workspace recovery --
//
// The bug these cover: the reconnect loop retried SubscribeEvents with
// the workspace ID captured at startup, forever. Once the server no
// longer knew that ID — because the workspace was torn down under the
// client, or the server was replaced — every retry and every other
// request answered 404 permanently, and a sibling session kept the
// server (and its 404s) alive.

// recoveryServer is a scripted server for the recovery tests. It 404s
// event subscriptions for stale workspace IDs, mints a new ID on create,
// and records what the client did.
type recoveryServer struct {
	mu sync.Mutex
	// liveID is the only workspace ID whose channel is served.
	liveID string
	// nextID names the workspace the next create hands back.
	nextID string
	// createErr, when set, fails creates instead of serving them.
	createErr func() int
	// hangUpOnCreate drops the connection mid-response so the client
	// never learns the ID of a workspace the server did register.
	hangUpOnCreate bool

	creates      int
	streams      int
	sessionPosts []string
	retired      []string
	deleted      []string
}

func (s *recoveryServer) start(t *testing.T) *client.Client {
	t.Helper()
	return newUnixHTTPServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/workspaces/"):
			id := strings.TrimPrefix(r.URL.Path, "/v1/workspaces/")
			s.mu.Lock()
			live := s.liveID
			s.mu.Unlock()
			if live == "" || id != live {
				http.Error(w, "workspace not found", http.StatusNotFound)
				return
			}
			require.NoError(t, json.NewEncoder(w).Encode(proto.Workspace{ID: live, Path: "/tmp/recover"}))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/workspaces":
			s.mu.Lock()
			s.creates++
			createErr := s.createErr
			hangUp := s.hangUpOnCreate
			nextID := s.nextID
			s.mu.Unlock()
			if createErr != nil {
				http.Error(w, "no", createErr())
				return
			}
			if hangUp {
				// Register the workspace, then hang up before the client
				// can read the ID. This is the case no amount of client
				// bookkeeping can name.
				s.mu.Lock()
				s.liveID = nextID
				s.mu.Unlock()
				if hj, ok := w.(http.Hijacker); ok {
					conn, _, err := hj.Hijack()
					require.NoError(t, err)
					_ = conn.Close()
				}
				return
			}
			s.mu.Lock()
			s.liveID = nextID
			s.mu.Unlock()
			require.NoError(t, json.NewEncoder(w).Encode(proto.Workspace{
				ID: nextID, Path: "/tmp/recover",
			}))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/clients/"):
			s.mu.Lock()
			s.retired = append(s.retired, strings.TrimPrefix(r.URL.Path, "/v1/clients/"))
			s.liveID = ""
			s.mu.Unlock()
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/workspaces/"):
			s.mu.Lock()
			s.deleted = append(s.deleted, strings.TrimPrefix(r.URL.Path, "/v1/workspaces/"))
			s.mu.Unlock()
		case r.URL.Path == "/v1/peer-channel":
			// The workspace ID isn't known until the client's
			// workspace-attach request is read (the peer-channel dial
			// itself has no per-workspace path), so the not-found check
			// that v1 made at the HTTP layer instead becomes a rejected
			// acknowledgement here. The lock must not be held across the
			// blocking reads below: production re-asserts the current
			// session over this same connection right after reconnecting
			// (see SendCurrentSessionSelection), and that re-assertion
			// itself waits on a concurrent GET to this same handler.
			//
			// Production caches one peer connection per client and reuses
			// it for every subsequent workspace-attach attempt: a
			// rejected (not-found) attach does not terminate the
			// underlying socket, so a client that lost its workspace
			// keeps retrying the attach on this SAME connection until a
			// re-registration succeeds. The mock has to stay alive across
			// that whole sequence instead of hanging up after the first
			// attach.
			connection, epoch, attach, ok := peerChannelHandshakeForTest(t, w, r)
			if !ok {
				return
			}
			defer connection.Close()
			seq := uint64(3)
			ackAttach := func(env proto.PeerEnvelope) bool {
				s.mu.Lock()
				live := s.liveID
				s.mu.Unlock()
				status := proto.WorkspaceChannelStatusOK
				if env.WorkspaceID != live {
					status = proto.WorkspaceChannelStatusNotFound
				} else {
					s.mu.Lock()
					s.streams++
					s.mu.Unlock()
				}
				data, err := proto.EncodePeerMessage(epoch, seq, "server-cmd", env.MessageID, env.WorkspaceID, proto.PeerTypeAcknowledgement, proto.PeerAcknowledgement{Status: status})
				require.NoError(t, err)
				seq++
				return peerWriteOrAbandon(t, connection, data)
			}
			ackCommand := func(env proto.PeerEnvelope) bool {
				ack, err := proto.EncodePeerMessage(epoch, seq, "server-cmd", env.MessageID, env.WorkspaceID, proto.PeerTypeAcknowledgement, proto.PeerAcknowledgement{Status: proto.WorkspaceChannelStatusOK})
				require.NoError(t, err)
				seq++
				return peerWriteOrAbandon(t, connection, ack)
			}
			if !ackAttach(attach.Envelope) {
				return
			}
			for {
				_ = connection.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
				raw, ok := peerReadOrAbandon(t, connection)
				if !ok {
					return
				}
				msg, err := proto.DecodePeerMessage(raw, proto.PeerDirectionClientToServer)
				require.NoError(t, err)
				switch msg.Envelope.Type {
				case proto.PeerTypeWorkspaceAttach:
					// A retried attach for a (possibly different, freshly
					// re-created) workspace ID, sent over the same
					// connection as the original rejected attach.
					if !ackAttach(msg.Envelope) {
						return
					}
				case proto.PeerTypeSessionCurrentSet:
					if sess, ok := msg.Payload.(*proto.CurrentSession); ok {
						s.mu.Lock()
						s.sessionPosts = append(s.sessionPosts, sess.SessionID)
						s.mu.Unlock()
					}
					if !ackCommand(msg.Envelope) {
						return
					}
				default:
					if !ackCommand(msg.Envelope) {
						return
					}
				}
			}
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
}

func (s *recoveryServer) snapshot(f func(*recoveryServer)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s)
}

// connectionRecorder collects the ConnectionEvents the subscription loop
// reports to the UI.
type connectionRecorder struct {
	mu     sync.Mutex
	events []ConnectionEvent
}

func (r *connectionRecorder) send(msg tuiloop.Msg) {
	ev, ok := msg.(ConnectionEvent)
	if !ok {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, ev)
}

func (r *connectionRecorder) states() []ConnectionState {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]ConnectionState, len(r.events))
	for i, ev := range r.events {
		out[i] = ev.State
	}
	return out
}

func (r *connectionRecorder) sawStuck() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, ev := range r.events {
		if ev.Stuck {
			return true
		}
	}
	return false
}

// TestClientWorkspace_RecoversFromWorkspaceGone is the headline client
// regression: a 404 for the cached workspace ID must make the client
// re-register, adopt the new ID, re-assert the session it was viewing,
// and tell the UI to resync — not retry a dead ID forever.
func TestClientWorkspace_RecoversFromWorkspaceGone(t *testing.T) {
	t.Cleanup(SetChannelBackoffForTest(time.Millisecond, 5*time.Millisecond))

	srv := &recoveryServer{liveID: "", nextID: "ws-2"}
	c := srv.start(t)

	ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1", Path: "/tmp/recover"})
	// The client was viewing a session, so recovery has to restore that
	// selection: the server's presence entry died with the workspace.
	_, err := c.PrepareCurrentSession(ws.workspaceID(), "sess-1", nil)
	require.NoError(t, err)

	rec := &connectionRecorder{}
	done := make(chan struct{})
	go func() {
		ws.runSubscription(rec.send)
		close(done)
	}()

	require.Eventually(t, func() bool { return ws.workspaceID() == "ws-2" },
		3*time.Second, 5*time.Millisecond,
		"a 404 must make the client re-register instead of retrying a dead ID")
	require.Eventually(t, func() bool {
		var posts []string
		srv.snapshot(func(s *recoveryServer) { posts = append(posts, s.sessionPosts...) })
		return len(posts) > 0 && posts[0] == "sess-1"
	}, 3*time.Second, 5*time.Millisecond,
		"the recovered workspace must be told which session the client is on")

	require.Eventually(t, func() bool {
		states := rec.states()
		var degraded, recovered bool
		for _, s := range states {
			degraded = degraded || s == ConnectionDegraded
			recovered = recovered || s == ConnectionRecovered
		}
		return degraded && recovered
	}, 3*time.Second, 5*time.Millisecond,
		"the UI must be told to resync after the workspace was re-created")

	ws.Shutdown()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("runSubscription did not return after Shutdown")
	}
}

// TestClientWorkspace_ResyncsAfterPlainStreamDrop covers the quieter
// failure: the stream closes and the very next subscribe succeeds. That
// used to be treated as a non-event, so the TUI silently showed state
// frozen at the moment of the drop — everything published while the
// client was away is gone, and the server had dropped its presence entry.
func TestClientWorkspace_ResyncsAfterPlainStreamDrop(t *testing.T) {
	t.Cleanup(SetChannelBackoffForTest(time.Millisecond, 5*time.Millisecond))

	srv := &recoveryServer{liveID: "ws-1"}
	c := srv.start(t)

	ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1", Path: "/tmp/blip"})
	_, err := c.PrepareCurrentSession(ws.workspaceID(), "sess-9", nil)
	require.NoError(t, err)

	rec := &connectionRecorder{}
	done := make(chan struct{})
	go func() {
		ws.runSubscription(rec.send)
		close(done)
	}()

	require.Eventually(t, func() bool {
		states := rec.states()
		var degraded, recovered bool
		for _, s := range states {
			degraded = degraded || s == ConnectionDegraded
			recovered = recovered || s == ConnectionRecovered
		}
		return degraded && recovered
	}, 3*time.Second, 5*time.Millisecond,
		"a reconnect that succeeds first try must still resync")

	var posts int
	var creates int
	srv.snapshot(func(s *recoveryServer) { posts, creates = len(s.sessionPosts), s.creates })
	require.Positive(t, posts, "the session selection must be re-asserted after the drop")
	require.Zero(t, creates, "a live workspace must not be re-created")
	require.Equal(t, "ws-1", ws.workspaceID())

	ws.Shutdown()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("runSubscription did not return after Shutdown")
	}
}

// TestClientWorkspace_EscalatesUnrecoverableConnection checks the loop
// keeps trying when re-registration itself keeps failing, and escalates
// the UI notice rather than stopping: a hard stop would strand a user
// whose server comes back a minute later.
func TestClientWorkspace_EscalatesUnrecoverableConnection(t *testing.T) {
	t.Cleanup(SetChannelBackoffForTest(time.Millisecond, 2*time.Millisecond))

	srv := &recoveryServer{createErr: func() int { return http.StatusInternalServerError }}
	c := srv.start(t)

	ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1", Path: "/tmp/hopeless"})
	rec := &connectionRecorder{}
	done := make(chan struct{})
	go func() {
		ws.runSubscription(rec.send)
		close(done)
	}()

	require.Eventually(t, rec.sawStuck, 5*time.Second, 5*time.Millisecond,
		"repeated recovery failures must escalate to a persistent notice")
	var creates int
	srv.snapshot(func(s *recoveryServer) { creates = s.creates })
	require.GreaterOrEqual(t, creates, maxRecoveryEscalate,
		"the loop must keep retrying rather than giving up")

	ws.Shutdown()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("runSubscription did not return after Shutdown")
	}
}

// TestClientWorkspace_ShutdownRetiresAfterLostCreateResponse is the
// quit-during-recovery case, in its nastiest form: the client asks for a
// replacement workspace and the connection dies before it can read the
// ID. The server registered the workspace anyway, so the client is
// holding a claim it cannot name. Retiring the client is what makes
// teardown exact here — there is nothing to guess and nothing to scan.
func TestClientWorkspace_ShutdownRetiresAfterLostCreateResponse(t *testing.T) {
	t.Cleanup(SetChannelBackoffForTest(time.Millisecond, 5*time.Millisecond))

	srv := &recoveryServer{nextID: "ws-orphan", hangUpOnCreate: true}
	c := srv.start(t)

	ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1", Path: "/tmp/recover"})
	done := make(chan struct{})
	go func() {
		ws.runSubscription(func(tuiloop.Msg) {})
		close(done)
	}()

	// Wait until the server has registered a workspace the client never
	// learned about: that is the state Shutdown has to clean up.
	require.Eventually(t, func() bool {
		var live string
		srv.snapshot(func(s *recoveryServer) { live = s.liveID })
		return live == "ws-orphan"
	}, 3*time.Second, 5*time.Millisecond)
	require.NotEqual(t, "ws-orphan", ws.workspaceID(),
		"the client must genuinely not know the workspace's ID")

	ws.Shutdown()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("runSubscription did not return after Shutdown")
	}

	srv.snapshot(func(s *recoveryServer) {
		require.Equal(t, []string{c.ClientID()}, s.retired,
			"Shutdown must retire the client, which releases claims it cannot name")
		require.Empty(t, s.liveID, "no workspace may be left holding the server open")
	})
}

// TestClientWorkspace_ShutdownFallsBackForLegacyServer keeps quits working
// against a server that predates client retirement: a 404 for the retire
// endpoint must fall back to releasing the workspace by ID, not be
// reported as a failed teardown.
func TestClientWorkspace_ShutdownFallsBackForLegacyServer(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	var deleted []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.HasPrefix(r.URL.Path, "/v1/clients/"):
			http.NotFound(w, r)
		case r.Method == http.MethodDelete:
			deleted = append(deleted, strings.TrimPrefix(r.URL.Path, "/v1/workspaces/"))
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	t.Cleanup(srv.Close)

	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
	require.NoError(t, err)

	NewClientWorkspace(c, proto.Workspace{ID: "ws-1"}).Shutdown()

	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []string{"ws-1"}, deleted)
}

// TestClientWorkspace_AgentReadyErr_WorkspaceGone checks the status the
// UI is given while recovery runs. A 404 from a live server used to print
// "lost connection to the crux server: ... status code 404", which is
// both wrong and unactionable.
func TestClientWorkspace_AgentReadyErr_WorkspaceGone(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)

	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
	require.NoError(t, err)

	ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1"})
	readyErr := ws.AgentReadyErr()
	require.ErrorIs(t, readyErr, ErrWorkspaceGone)
	require.NotErrorIs(t, readyErr, ErrServerUnreachable)
	require.NotErrorIs(t, readyErr, ErrAgentNotInitialized)
}

// TestClientWorkspace_ShutdownWaitsForInFlightRecovery pins the ordering
// requirement: quitting must stop recovery before saying goodbye to the
// server. Cancelling alone does not unwind a create that is already in
// flight, so a goodbye sent first would be followed by the workspace the
// create went on to register — an orphan keeping the server alive and
// blocking the next upgrade.
func TestClientWorkspace_ShutdownWaitsForInFlightRecovery(t *testing.T) {
	t.Cleanup(SetChannelBackoffForTest(time.Millisecond, 5*time.Millisecond))

	var mu sync.Mutex
	var ops []string
	creating := make(chan struct{})
	var once sync.Once
	live := ""

	c := newUnixHTTPServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/workspaces":
			once.Do(func() { close(creating) })
			// Slow enough that Shutdown lands mid-create.
			//nolint:forbidigo // The overlap is the point of the test.
			time.Sleep(300 * time.Millisecond)
			mu.Lock()
			ops = append(ops, "create")
			live = "ws-2"
			mu.Unlock()
			require.NoError(t, json.NewEncoder(w).Encode(proto.Workspace{ID: "ws-2"}))
		case strings.HasPrefix(r.URL.Path, "/v1/clients/"):
			mu.Lock()
			ops = append(ops, "retire")
			live = ""
			mu.Unlock()
		case r.URL.Path == "/v1/peer-channel":
			// The workspace ID isn't known until the client's
			// workspace-attach request is read, so the not-found check
			// that v1 made at the HTTP layer instead becomes a rejected
			// acknowledgement here.
			connection, epoch, attach, ok := peerChannelHandshakeForTest(t, w, r)
			if !ok {
				return
			}
			defer connection.Close()
			mu.Lock()
			known := live == attach.Envelope.WorkspaceID
			mu.Unlock()
			status := proto.WorkspaceChannelStatusOK
			if !known {
				status = proto.WorkspaceChannelStatusNotFound
			}
			data, err := proto.EncodePeerMessage(epoch, 3, "server-3", attach.Envelope.MessageID, attach.Envelope.WorkspaceID, proto.PeerTypeAcknowledgement, proto.PeerAcknowledgement{Status: status})
			require.NoError(t, err)
			if !peerWriteOrAbandon(t, connection, data) {
				return
			}
			if known {
				_, _, _ = connection.ReadMessage()
			}
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))

	ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1", Path: "/tmp/quit-mid-recovery"})
	done := make(chan struct{})
	go func() {
		ws.runSubscription(func(tuiloop.Msg) {})
		close(done)
	}()

	<-creating
	ws.Shutdown()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("runSubscription did not return after Shutdown")
	}

	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []string{"create", "retire"}, ops,
		"the goodbye must follow the create it was racing, not precede it")
	require.Empty(t, live, "the recovered workspace must not outlive the client")
	require.Equal(t, "ws-2", ws.workspaceID(),
		"the client must have adopted the workspace it created before releasing it")
}

// TestClientWorkspace_RecoveryCreateIsBounded checks a wedged server cannot
// pin the recovery attempt forever. The client SDK sets no request timeout,
// so without a bound here the subscription goroutine would block for good
// on a server that accepts the create and never answers.
func TestClientWorkspace_RecoveryCreateIsBounded(t *testing.T) {
	t.Parallel()

	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/workspaces" {
			<-release // Accept the create and never answer it.
			return
		}
		http.NotFound(w, r)
	}))
	// Unwedge the handler before closing the server, which waits on it.
	t.Cleanup(func() {
		close(release)
		srv.Close()
	})

	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
	require.NoError(t, err)

	ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1", Path: "/tmp/wedged"})
	// Shrink the bound so the test does not wait out the production window.
	// The recovery must give up on its own, without anything cancelling it:
	// the create is deliberately detached from the subscription context.
	orig := recoveryCreateTimeoutForTest(50 * time.Millisecond)
	t.Cleanup(orig)

	done := make(chan error, 1)
	go func() { done <- ws.recoverWorkspace() }()

	select {
	case err := <-done:
		require.Error(t, err, "a create that never answers must not report success")
	case <-time.After(5 * time.Second):
		t.Fatal("recoverWorkspace blocked on an unresponsive server")
	}
}

func TestAuthenticatedServerOwnedRecoveryPreservesRequestedDataRoot(t *testing.T) {
	for _, root := range []string{"", "/original-data-root"} {
		t.Run(root, func(t *testing.T) {
			requests := make(chan proto.CreateWorkspaceRequest, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				if request.Method != http.MethodPost {
					writer.WriteHeader(http.StatusNoContent)
					return
				}
				var args proto.CreateWorkspaceRequest
				require.NoError(t, json.NewDecoder(request.Body).Decode(&args))
				requests <- args
				require.NoError(t, json.NewEncoder(writer).Encode(proto.Workspace{ID: "recovered", Path: "/workspace", DataDir: "/resolved/remote/principal", RequestedDataDir: root, Authority: &config.RemoteAuthority{Mode: "server", Principal: strings.Repeat("a", 64)}}))
			}))
			defer srv.Close()
			endpoint, err := url.Parse(srv.URL)
			require.NoError(t, err)
			c, err := client.NewClient("/workspace", "tcp", endpoint.Host)
			require.NoError(t, err)
			w := NewClientWorkspace(c, proto.Workspace{ID: "old", Path: "/workspace", DataDir: "/resolved/remote/principal", RequestedDataDir: root, Authority: &config.RemoteAuthority{Mode: "server", Principal: strings.Repeat("a", 64)}})
			defer w.Shutdown()
			require.NoError(t, w.recoverWorkspace())
			args := <-requests
			require.Equal(t, root, args.DataDir)
			require.Equal(t, "server", args.AuthorityMode)
			require.Nil(t, args.Runtime)
			require.Equal(t, "recovered", w.workspaceID())
		})
	}
}
