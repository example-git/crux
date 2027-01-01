package message

import (
	"bytes"
	"context"
	"database/sql"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/example-git/crux/internal/compaction/checkpoint"
	"github.com/example-git/crux/internal/db"
	"github.com/example-git/crux/internal/pubsub"
	"github.com/example-git/crux/internal/session"
	"github.com/stretchr/testify/require"
)

func TestUserTurnContextSurvivesDatabaseRestart(t *testing.T) {
	dir := t.TempDir()
	conn, err := db.Connect(t.Context(), dir)
	require.NoError(t, err)
	queries := db.New(conn)
	sessions := session.NewService(queries, conn)
	current, err := sessions.Create(t.Context(), "turn context")
	require.NoError(t, err)
	turn := UserTurnContext{TodoState: "empty", TodoReminder: "original reminder"}
	created, err := NewService(queries).Create(t.Context(), current.ID, CreateMessageParams{ID: "native-message", Role: User, SubmissionID: "desktop-message", RunID: "native-run", ItemID: "native-item", Parts: []ContentPart{TextContent{Text: "user text", Context: turn}}})
	require.NoError(t, err)
	require.NoError(t, db.Release(dir))
	conn, err = db.Connect(t.Context(), dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Release(dir) })
	loaded, err := NewService(db.New(conn)).Get(t.Context(), created.ID)
	require.NoError(t, err)
	require.Equal(t, "native-message", loaded.ID)
	require.Equal(t, turn, loaded.Content().Context)
	require.Equal(t, "desktop-message", loaded.SubmissionID)
	require.Equal(t, "native-run", loaded.RunID)
	require.Equal(t, "native-item", loaded.ItemID)
	require.Equal(t, "user text", loaded.Content().Text)
	clone := loaded.Clone()
	require.Equal(t, loaded.ToAIMessage(), clone.ToAIMessage())
	require.Len(t, loaded.ToAIMessage()[0].Content, 2)
}

func TestCodexTurnInputsSurviveDatabaseRestart(t *testing.T) {
	dir := t.TempDir()
	conn, err := db.Connect(t.Context(), dir)
	require.NoError(t, err)
	queries := db.New(conn)
	sessions := session.NewService(queries, conn)
	current, err := sessions.Create(t.Context(), "Codex turn inputs")
	require.NoError(t, err)
	parts := []ContentPart{
		TextContent{Text: "prompt", TextElements: []any{"mention", map[string]any{"type": "reference", "value": "file.go"}}},
		SkillContent{Name: "fixture", Path: "/skills/fixture/SKILL.md", Content: []byte("skill body")},
	}
	created, err := NewService(queries).Create(t.Context(), current.ID, CreateMessageParams{Role: User, Parts: parts})
	require.NoError(t, err)
	require.NoError(t, db.Release(dir))
	conn, err = db.Connect(t.Context(), dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Release(dir) })
	loaded, err := NewService(db.New(conn)).Get(t.Context(), created.ID)
	require.NoError(t, err)
	require.Equal(t, parts, loaded.Parts[:len(parts)])
}

func TestAllProviderMetadataScopesSurviveDatabaseRestart(t *testing.T) {
	dir := t.TempDir()
	conn, err := db.Connect(t.Context(), dir)
	require.NoError(t, err)

	q := db.New(conn)
	sessions := session.NewService(q, conn)
	sess, err := sessions.Create(t.Context(), "all metadata scopes")
	require.NoError(t, err)

	payload := []byte(`{ "precise" : -0.00e-0 }`)
	envelope := func(scope ProviderMetadataScope) ProviderMetadataEnvelope {
		value, envelopeErr := NewProviderMetadataEnvelope("missing.plugin", 23, scope, payload)
		require.NoError(t, envelopeErr)
		return value
	}
	parts := []ContentPart{
		TextContent{Text: "before", ProviderMetadata: ProviderMetadata{envelope(ProviderMetadataScopeText), envelope(ProviderMetadataScopeCompaction)}},
		ReasoningContent{Thinking: "reasoning", ProviderMetadata: ProviderMetadata{envelope(ProviderMetadataScopeReasoning)}},
		ToolCall{ID: "call", Name: "tool", Input: "{}", Finished: true, ProviderExecuted: true, ProviderMetadata: ProviderMetadata{envelope(ProviderMetadataScopeToolCall)}},
		ToolResult{ToolCallID: "call", Name: "tool", Content: "result", ProviderExecuted: true, ProviderMetadata: ProviderMetadata{envelope(ProviderMetadataScopeToolResult)}},
		ProviderMetadataContent{ProviderMetadata: ProviderMetadata{envelope(ProviderMetadataScopeMessage), envelope(ProviderMetadataScopeContinuation)}},
	}

	svc := NewService(q)
	created, err := svc.Create(t.Context(), sess.ID, CreateMessageParams{Role: Assistant, Parts: parts, Model: "future-model", Provider: "missing.plugin"})
	require.NoError(t, err)
	created.AppendContent(" after")
	require.NoError(t, svc.Update(t.Context(), created))
	require.NoError(t, db.Release(dir))

	conn, err = db.Connect(t.Context(), dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Release(dir) })
	loaded, err := NewService(db.New(conn)).Get(t.Context(), created.ID)
	require.NoError(t, err)
	require.Equal(t, "missing.plugin", loaded.Provider)
	require.Equal(t, "future-model", loaded.Model)

	var metadata ProviderMetadata
	for _, part := range loaded.Parts {
		switch value := part.(type) {
		case TextContent:
			require.Equal(t, "before after", value.Text)
			metadata = append(metadata, value.ProviderMetadata...)
		case ReasoningContent:
			metadata = append(metadata, value.ProviderMetadata...)
		case ToolCall:
			require.True(t, value.ProviderExecuted)
			metadata = append(metadata, value.ProviderMetadata...)
		case ToolResult:
			require.True(t, value.ProviderExecuted)
			metadata = append(metadata, value.ProviderMetadata...)
		case ProviderMetadataContent:
			metadata = append(metadata, value.ProviderMetadata...)
		}
	}
	require.Len(t, metadata, 7)
	for i, scope := range []ProviderMetadataScope{ProviderMetadataScopeText, ProviderMetadataScopeCompaction, ProviderMetadataScopeReasoning, ProviderMetadataScopeToolCall, ProviderMetadataScopeToolResult, ProviderMetadataScopeMessage, ProviderMetadataScopeContinuation} {
		require.Equal(t, scope, metadata[i].Scope)
		require.True(t, bytes.Equal(payload, metadata[i].Payload), "scope %s changed payload: %q", scope, metadata[i].Payload)
	}
}

func TestLegacyProviderMetadataMigratesFromDatabaseAndSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	conn, err := db.Connect(t.Context(), dir)
	require.NoError(t, err)
	q := db.New(conn)
	sessions := session.NewService(q, conn)
	sess, err := sessions.Create(t.Context(), "legacy metadata")
	require.NoError(t, err)

	legacyPayload := `{ "type" : "future.private", "data" : { "number" : 1.00e+2 } }`
	parts := `[
		{"type":"text","data":{"text":"legacy","provider_options":{"missing.plugin":` + legacyPayload + `}}},
		{"type":"reasoning","data":{"thinking":"legacy","thought_signature":"signature","tool_id":"call","codex_reasoning_metadata":{"type":"codex.reasoning_metadata","data":{"encrypted_content":"opaque"}}}},
		{"type":"tool_call","data":{"id":"call","name":"tool","input":"{}","finished":true,"codex_item_id":"item"}}
	]`
	_, err = q.CreateMessage(t.Context(), db.CreateMessageParams{
		ID: "legacy-message", SessionID: sess.ID, Role: string(Assistant), Parts: parts,
		Model: sql.NullString{String: "legacy-model", Valid: true}, Provider: sql.NullString{String: "missing.plugin", Valid: true},
	})
	require.NoError(t, err)

	svc := NewService(q)
	loaded, err := svc.Get(t.Context(), "legacy-message")
	require.NoError(t, err)
	require.Equal(t, []byte(legacyPayload), loaded.Parts[0].(TextContent).ProviderMetadata[0].Payload)
	require.Len(t, loaded.Parts[1].(ReasoningContent).ProviderMetadata, 3)
	require.Len(t, loaded.Parts[2].(ToolCall).ProviderMetadata, 1)
	loaded.AppendContent(" migrated")
	require.NoError(t, svc.Update(t.Context(), loaded))
	require.NoError(t, db.Release(dir))

	conn, err = db.Connect(t.Context(), dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Release(dir) })
	reloaded, err := NewService(db.New(conn)).Get(t.Context(), "legacy-message")
	require.NoError(t, err)
	require.Equal(t, "legacy migrated", reloaded.Parts[0].(TextContent).Text)
	require.Equal(t, []byte(legacyPayload), reloaded.Parts[0].(TextContent).ProviderMetadata[0].Payload)
	require.Len(t, reloaded.Parts[1].(ReasoningContent).ProviderMetadata, 3)
	require.Len(t, reloaded.Parts[2].(ToolCall).ProviderMetadata, 1)
}

func TestUnknownProviderMetadataSurvivesDatabaseUpdate(t *testing.T) {
	conn, err := db.Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.ReleaseConnection(conn) })

	q := db.New(conn)
	sessions := session.NewService(q, conn)
	sess, err := sessions.Create(t.Context(), "metadata round trip")
	require.NoError(t, err)

	payload := []byte("{ \"precise\": 1.00e+7, \"ordered\": [\"b\", \"a\"] }")
	envelope, err := NewProviderMetadataEnvelope("missing.plugin", 9, ProviderMetadataScopeText, payload)
	require.NoError(t, err)

	svc := NewService(q)
	created, err := svc.Create(t.Context(), sess.ID, CreateMessageParams{
		Role: User,
		Parts: []ContentPart{TextContent{
			Text:             "original",
			ProviderMetadata: ProviderMetadata{envelope},
		}},
	})
	require.NoError(t, err)

	created.AppendContent(" updated")
	require.NoError(t, svc.Update(t.Context(), created))

	loaded, err := svc.Get(t.Context(), created.ID)
	require.NoError(t, err)
	metadata := loaded.Content().ProviderMetadata
	require.Len(t, metadata, 1)
	require.True(t, bytes.Equal(payload, metadata[0].Payload), "opaque payload changed: %q", metadata[0].Payload)
}

// slowUpdateQuerier wraps a [db.Querier] and forces UpdateMessage to
// hang on a release channel. Used to simulate an in-flight SQL write.
type slowUpdateQuerier struct {
	db.Querier
	release   chan struct{}
	started   chan struct{}
	startOnce sync.Once
}

func (s *slowUpdateQuerier) UpdateMessage(ctx context.Context, arg db.UpdateMessageParams) error {
	s.startOnce.Do(func() { close(s.started) })
	select {
	case <-s.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	return s.Querier.UpdateMessage(ctx, arg)
}

// newTestService spins up a fresh in-memory message.Service backed by a
// temporary on-disk SQLite database. Returns the service plus a session
// ID to attach messages to.
func TestCommitCompactionAtomicallyInstallsCheckpoint(t *testing.T) {
	conn, err := db.Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.ReleaseConnection(conn) })

	q := db.New(conn)
	sessions := session.NewService(q, conn)
	sess, err := sessions.Create(t.Context(), "original title")
	require.NoError(t, err)
	sess.Todos = []session.Todo{{Content: "keep", Status: session.TodoStatusPending, ActiveForm: "Keeping"}}
	sess.UnseenLocalTokens = 40000
	_, err = sessions.Save(t.Context(), sess)
	require.NoError(t, err)

	svc := NewService(q, WithCompactionStore(conn, sessions))
	messageEvents := svc.Subscribe(t.Context())
	sessionEvents := sessions.Subscribe(t.Context())
	placeholder, err := svc.Create(t.Context(), sess.ID, CreateMessageParams{
		Role:             Assistant,
		Model:            "gpt-test",
		Provider:         "codex",
		IsSummaryMessage: true,
	})
	require.NoError(t, err)
	require.False(t, placeholder.IsFinished())

	committed, err := svc.CommitCompaction(t.Context(), CommitCompactionParams{
		MessageID:        placeholder.ID,
		SessionID:        sess.ID,
		Parts:            []ContentPart{TextContent{Text: "checkpoint"}, Finish{Reason: FinishReasonEndTurn, Time: time.Now().Unix()}},
		PromptTokens:     321,
		CompletionTokens: 0,
		Cost:             1.25,
		EstimatedUsage:   true,
	})
	require.NoError(t, err)
	require.Equal(t, placeholder.ID, committed.ID)
	require.True(t, committed.IsSummaryMessage)
	require.True(t, committed.IsFinished())
	require.Equal(t, "checkpoint", committed.Content().Text)

	storedSession, err := sessions.Get(t.Context(), sess.ID)
	require.NoError(t, err)
	require.Equal(t, committed.ID, storedSession.SummaryMessageID)
	require.Equal(t, int64(321), storedSession.PromptTokens)
	require.Zero(t, storedSession.CompletionTokens)
	require.Zero(t, storedSession.UnseenLocalTokens)
	require.EqualValues(t, 321, storedSession.ContextTokens())
	require.Equal(t, 1.25, storedSession.Cost)
	require.True(t, storedSession.EstimatedUsage)
	require.Equal(t, "original title", storedSession.Title)
	require.Equal(t, sess.Todos, storedSession.Todos)

	dbMessage, err := q.GetMessage(t.Context(), committed.ID)
	require.NoError(t, err)
	require.True(t, dbMessage.FinishedAt.Valid)
	createdEvent := <-messageEvents
	require.Equal(t, pubsub.CreatedEvent, createdEvent.Type)
	require.Equal(t, placeholder.ID, createdEvent.Payload.ID)
	require.False(t, createdEvent.Payload.IsFinished())
	updatedEvent := <-messageEvents
	require.Equal(t, pubsub.UpdatedEvent, updatedEvent.Type)
	require.Equal(t, placeholder.ID, updatedEvent.Payload.ID)
	require.True(t, updatedEvent.Payload.IsFinished())
	sessionEvent := <-sessionEvents
	require.Equal(t, pubsub.UpdatedEvent, sessionEvent.Type)
	require.EqualValues(t, 321, sessionEvent.Payload.ContextTokens())
	require.Zero(t, sessionEvent.Payload.UnseenLocalTokens)
}

func TestCommitCompactionRollsBackWhenCheckpointUpdateFails(t *testing.T) {
	conn, err := db.Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.ReleaseConnection(conn) })

	q := db.New(conn)
	sessions := session.NewService(q, conn)
	sess, err := sessions.Create(t.Context(), "test")
	require.NoError(t, err)
	svc := NewService(q, WithCompactionStore(conn, sessions))
	messageEvents := svc.Subscribe(t.Context())
	sessionEvents := sessions.Subscribe(t.Context())
	placeholder, err := svc.Create(t.Context(), sess.ID, CreateMessageParams{
		Role:             Assistant,
		Model:            "gpt-test",
		Provider:         "codex",
		IsSummaryMessage: true,
	})
	require.NoError(t, err)

	_, err = conn.ExecContext(t.Context(), `
		CREATE TRIGGER reject_compaction
		BEFORE UPDATE OF summary_message_id ON sessions
		WHEN new.summary_message_id IS NOT NULL
		BEGIN
			SELECT RAISE(ABORT, 'rejected compaction');
		END;
	`)
	require.NoError(t, err)

	_, err = svc.CommitCompaction(t.Context(), CommitCompactionParams{
		MessageID:      placeholder.ID,
		SessionID:      sess.ID,
		Parts:          []ContentPart{TextContent{Text: "must roll back"}, Finish{Reason: FinishReasonEndTurn, Time: time.Now().Unix()}},
		PromptTokens:   99,
		Cost:           2,
		EstimatedUsage: true,
	})
	require.ErrorContains(t, err, "installing compacted checkpoint")

	messages, err := svc.List(t.Context(), sess.ID)
	require.NoError(t, err)
	require.Len(t, messages, 1)
	require.Equal(t, placeholder.ID, messages[0].ID)
	require.Empty(t, messages[0].Content().Text)
	require.False(t, messages[0].IsFinished())
	storedSession, err := sessions.Get(t.Context(), sess.ID)
	require.NoError(t, err)
	require.Empty(t, storedSession.SummaryMessageID)
	require.Zero(t, storedSession.PromptTokens)
	require.Zero(t, storedSession.Cost)

	createdEvent := <-messageEvents
	require.Equal(t, pubsub.CreatedEvent, createdEvent.Type)
	require.Equal(t, placeholder.ID, createdEvent.Payload.ID)
	select {
	case event := <-messageEvents:
		t.Fatalf("unexpected message event: %#v", event)
	default:
	}
	select {
	case event := <-sessionEvents:
		t.Fatalf("unexpected session event: %#v", event)
	default:
	}
}

func TestBranchAndRollbackBeforeCompaction(t *testing.T) {
	ctx := t.Context()
	conn, err := db.Connect(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.ReleaseConnection(conn) })
	q := db.New(conn)
	sessions := session.NewService(q, conn)
	src, err := sessions.Create(ctx, "source")
	require.NoError(t, err)
	svc := NewService(q, WithCompactionStore(conn, sessions))
	for i, text := range []string{"archived content", "tail", "previous", "last", "new summary"} {
		_, err := svc.Create(ctx, src.ID, CreateMessageParams{
			Role: Assistant, Parts: []ContentPart{TextContent{Text: text}}, IsSummaryMessage: i == 2 || i == 4,
		})
		require.NoError(t, err)
	}
	history, err := svc.List(ctx, src.ID)
	require.NoError(t, err)
	src.SummaryMessageID, src.SummaryCutMessageID = history[4].ID, history[3].ID
	src.PrevSummaryMessageID, src.PrevSummaryCutMessageID = history[2].ID, history[1].ID
	src.PromptTokens, src.CompletionTokens, src.UnseenLocalTokens = 100, 20, 5
	src, err = sessions.Save(ctx, src)
	require.NoError(t, err)
	full, err := svc.CloneSession(ctx, CloneSessionParams{Source: src, Messages: history})
	require.NoError(t, err)
	require.Equal(t, src.ContextTokens(), full.ContextTokens())
	require.Equal(t, src.EstimatedUsage, full.EstimatedUsage)

	branch, err := svc.CloneSession(ctx, CloneSessionParams{Source: src, Messages: history[:4]})
	require.NoError(t, err)
	copied, err := svc.List(ctx, branch.ID)
	require.NoError(t, err)
	check := func(s session.Session, msgs []Message) {
		t.Helper()
		require.Equal(t, msgs[2].ID, s.SummaryMessageID)
		require.Equal(t, msgs[1].ID, s.SummaryCutMessageID)
		require.Empty(t, s.PrevSummaryMessageID)
		require.Empty(t, s.PrevSummaryCutMessageID)
		require.True(t, s.EstimatedUsage)
		require.EqualValues(t, 4, s.PromptTokens)
		require.Zero(t, s.CompletionTokens)
		require.Zero(t, s.UnseenLocalTokens)
	}
	check(branch, copied)
	stored, err := sessions.Get(ctx, branch.ID)
	require.NoError(t, err)
	check(stored, copied)
	rolled, err := svc.Rollback(ctx, src.ID, history[4].ID)
	require.NoError(t, err)
	check(rolled.Session, history)
}

func TestDeepCheckpointRecovery(t *testing.T) {
	ctx := t.Context()
	conn, err := db.Connect(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.ReleaseConnection(conn) })
	q := db.New(conn)
	sessions := session.NewService(q, conn)
	svc := NewService(q, WithCompactionStore(conn, sessions))
	src, err := sessions.Create(ctx, "deep history")
	require.NoError(t, err)
	footer := checkpoint.Info{KeptMessages: 1}.Render()
	for i, text := range []string{"archived", "first", "tail", "second\n" + footer, "last", "third", "fourth"} {
		_, err := svc.Create(ctx, src.ID, CreateMessageParams{
			Role: Assistant, IsSummaryMessage: i == 1 || i == 3 || i >= 5,
			Parts: []ContentPart{TextContent{Text: text}, Finish{Reason: FinishReasonEndTurn}},
		})
		require.NoError(t, err)
	}
	history, err := svc.List(ctx, src.ID)
	require.NoError(t, err)
	src.SummaryMessageID, src.PrevSummaryMessageID = history[6].ID, history[5].ID
	src.PromptTokens = 700000
	src, err = sessions.Save(ctx, src)
	require.NoError(t, err)
	check := func(got session.Session, msgs []Message) {
		t.Helper()
		require.Equal(t, msgs[3].ID, got.SummaryMessageID)
		require.Equal(t, msgs[2].ID, got.SummaryCutMessageID)
		require.Equal(t, msgs[1].ID, got.PrevSummaryMessageID)
		require.Equal(t, history[3].EstimatedTokens()+2, got.ContextTokens())
		require.True(t, got.EstimatedUsage)
	}
	branch, err := svc.CloneSession(ctx, CloneSessionParams{Source: src, Messages: history[:5]})
	require.NoError(t, err)
	copied, err := svc.List(ctx, branch.ID)
	require.NoError(t, err)
	check(branch, copied)
	rolled, err := svc.Rollback(ctx, src.ID, history[5].ID)
	require.NoError(t, err)
	check(rolled.Session, history)

	branch.SummaryMessageID, branch.SummaryCutMessageID, branch.PrevSummaryMessageID = "", "", ""
	branch.PromptTokens = 700000
	_, err = sessions.Save(ctx, branch)
	require.NoError(t, err)
	require.NoError(t, RecoverMissingCheckpoints(ctx, conn))
	stored, err := sessions.Get(ctx, branch.ID)
	require.NoError(t, err)
	check(stored, copied)
}

func TestRemoteCheckpointPrefixSkipsUnfinishedSummary(t *testing.T) {
	payload := []byte(`{"items":[{"text":"retained provider context"}]}`)
	metadata := ProviderMetadata{{Scope: ProviderMetadataScopeCompaction, Payload: payload}}
	history := []Message{
		{ID: "old", Parts: []ContentPart{TextContent{Text: "archived text"}}},
		{ID: "active", Role: Assistant, IsSummaryMessage: true, Parts: []ContentPart{TextContent{Text: "label", ProviderMetadata: metadata}, Finish{Reason: FinishReasonEndTurn}}},
		{ID: "tail", Parts: []ContentPart{TextContent{Text: "tail"}}},
		{ID: "pending", Role: Assistant, IsSummaryMessage: true},
	}
	var s session.Session
	RepairPrefixContext(&s, history)
	require.Equal(t, "active", s.SummaryMessageID)
	require.Empty(t, s.SummaryCutMessageID)
	require.Equal(t, EstimateTextTokens(string(payload))+1, s.ContextTokens())
}

func TestRollbackAtomicallyDeletesSuffixAndRepairsSession(t *testing.T) {
	conn, err := db.Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.ReleaseConnection(conn) })

	q := db.New(conn)
	sessions := session.NewService(q, conn)
	sess, err := sessions.Create(t.Context(), "original title")
	require.NoError(t, err)
	svc := NewService(q, WithCompactionStore(conn, sessions))

	first, err := svc.Create(t.Context(), sess.ID, CreateMessageParams{Role: User, Parts: []ContentPart{TextContent{Text: "first"}}})
	require.NoError(t, err)
	second, err := svc.Create(t.Context(), sess.ID, CreateMessageParams{Role: Assistant, Parts: []ContentPart{TextContent{Text: "answer"}}})
	require.NoError(t, err)
	cutoff, err := svc.Create(t.Context(), sess.ID, CreateMessageParams{Role: User, Parts: []ContentPart{TextContent{Text: "remove"}}})
	require.NoError(t, err)
	summary, err := svc.Create(t.Context(), sess.ID, CreateMessageParams{Role: Assistant, Parts: []ContentPart{TextContent{Text: "summary"}}, IsSummaryMessage: true})
	require.NoError(t, err)

	sess.SummaryMessageID = summary.ID
	sess.PromptTokens = 90
	sess.CompletionTokens = 10
	sess.UnseenLocalTokens = 5
	sess.EstimatedUsage = false
	sess.Cost = 2.5
	sess.Todos = []session.Todo{{Content: "keep", Status: session.TodoStatusInProgress, ActiveForm: "Keeping"}}
	_, err = sessions.Save(t.Context(), sess)
	require.NoError(t, err)
	require.NoError(t, sessions.SetPlanState(t.Context(), sess.ID, session.ModePlanExecution, "approved plan"))

	messageEvents := svc.Subscribe(t.Context())
	sessionEvents := sessions.Subscribe(t.Context())
	result, err := svc.Rollback(t.Context(), sess.ID, cutoff.ID)
	require.NoError(t, err)

	require.Equal(t, []string{first.ID, second.ID}, []string{result.Messages[0].ID, result.Messages[1].ID})
	require.Equal(t, []string{cutoff.ID, summary.ID}, []string{result.Deleted[0].ID, result.Deleted[1].ID})
	storedMessages, err := svc.List(t.Context(), sess.ID)
	require.NoError(t, err)
	require.Equal(t, []string{first.ID, second.ID}, []string{storedMessages[0].ID, storedMessages[1].ID})

	storedSession, err := sessions.Get(t.Context(), sess.ID)
	require.NoError(t, err)
	require.Equal(t, int64(2), storedSession.MessageCount)
	require.EqualValues(t, 4, storedSession.PromptTokens)
	require.Zero(t, storedSession.CompletionTokens)
	require.Zero(t, storedSession.UnseenLocalTokens)
	require.True(t, storedSession.EstimatedUsage)
	require.Empty(t, storedSession.SummaryMessageID)
	require.Equal(t, "original title", storedSession.Title)
	require.Equal(t, 2.5, storedSession.Cost)
	require.Equal(t, sess.Todos, storedSession.Todos)
	require.Equal(t, session.ModePlanExecution, storedSession.Mode)
	require.Equal(t, "approved plan", storedSession.Plan)
	require.Equal(t, storedSession, result.Session)

	firstDeleted := <-messageEvents
	require.Equal(t, pubsub.DeletedEvent, firstDeleted.Type)
	require.Equal(t, cutoff.ID, firstDeleted.Payload.ID)
	secondDeleted := <-messageEvents
	require.Equal(t, pubsub.DeletedEvent, secondDeleted.Type)
	require.Equal(t, summary.ID, secondDeleted.Payload.ID)
	sessionEvent := <-sessionEvents
	require.Equal(t, pubsub.UpdatedEvent, sessionEvent.Type)
	require.Equal(t, storedSession, sessionEvent.Payload)
}

func TestRollbackLeavesHistoryUntouchedWhenSessionRepairFails(t *testing.T) {
	conn, err := db.Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.ReleaseConnection(conn) })

	q := db.New(conn)
	sessions := session.NewService(q, conn)
	sess, err := sessions.Create(t.Context(), "test")
	require.NoError(t, err)
	sess.PromptTokens = 11
	sess.CompletionTokens = 7
	sess.Cost = 3
	sess, err = sessions.Save(t.Context(), sess)
	require.NoError(t, err)
	svc := NewService(q, WithCompactionStore(conn, sessions))
	first, err := svc.Create(t.Context(), sess.ID, CreateMessageParams{Role: User, Parts: []ContentPart{TextContent{Text: "first"}}})
	require.NoError(t, err)
	second, err := svc.Create(t.Context(), sess.ID, CreateMessageParams{Role: Assistant, Parts: []ContentPart{TextContent{Text: "second"}}})
	require.NoError(t, err)

	_, err = conn.ExecContext(t.Context(), `
		CREATE TRIGGER reject_rollback
		BEFORE UPDATE OF prompt_tokens ON sessions
		WHEN old.prompt_tokens <> 0 AND new.prompt_tokens = 0
		BEGIN
			SELECT RAISE(ABORT, 'rejected rollback');
		END;
	`)
	require.NoError(t, err)
	messageEvents := svc.Subscribe(t.Context())
	sessionEvents := sessions.Subscribe(t.Context())

	_, err = svc.Rollback(t.Context(), sess.ID, first.ID)
	require.ErrorContains(t, err, "repairing rollback session state")

	storedMessages, err := svc.List(t.Context(), sess.ID)
	require.NoError(t, err)
	require.Equal(t, []string{first.ID, second.ID}, []string{storedMessages[0].ID, storedMessages[1].ID})
	storedSession, err := sessions.Get(t.Context(), sess.ID)
	require.NoError(t, err)
	require.Equal(t, int64(2), storedSession.MessageCount)
	require.Equal(t, int64(11), storedSession.PromptTokens)
	require.Equal(t, int64(7), storedSession.CompletionTokens)
	require.Equal(t, 3.0, storedSession.Cost)
	select {
	case event := <-messageEvents:
		t.Fatalf("unexpected message event: %#v", event)
	default:
	}
	select {
	case event := <-sessionEvents:
		t.Fatalf("unexpected session event: %#v", event)
	default:
	}
}

func TestRollbackDrainsPendingUpdateWithoutResurrection(t *testing.T) {
	conn, err := db.Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.ReleaseConnection(conn) })

	q := db.New(conn)
	sessions := session.NewService(q, conn)
	sess, err := sessions.Create(t.Context(), "test")
	require.NoError(t, err)
	svc := NewService(q, WithCompactionStore(conn, sessions), WithDebounce(50*time.Millisecond))
	_, err = svc.Create(t.Context(), sess.ID, CreateMessageParams{Role: User, Parts: []ContentPart{TextContent{Text: "keep"}}})
	require.NoError(t, err)
	cutoff, err := svc.Create(t.Context(), sess.ID, CreateMessageParams{Role: Assistant})
	require.NoError(t, err)
	cutoff.AppendContent("buffered")
	require.NoError(t, svc.Update(t.Context(), cutoff))

	_, err = svc.Rollback(t.Context(), sess.ID, cutoff.ID)
	require.NoError(t, err)
	concrete := svc.(*service)
	concrete.mu.Lock()
	_, pending := concrete.pending[cutoff.ID]
	concrete.mu.Unlock()
	require.False(t, pending)

	time.Sleep(100 * time.Millisecond)
	require.NoError(t, svc.Flush(t.Context(), cutoff.ID))
	_, err = svc.Get(t.Context(), cutoff.ID)
	require.ErrorIs(t, err, sql.ErrNoRows)
	storedSession, err := sessions.Get(t.Context(), sess.ID)
	require.NoError(t, err)
	require.Equal(t, int64(1), storedSession.MessageCount)
}

func newTestService(t *testing.T, opts ...ServiceOption) (Service, string) {
	t.Helper()
	conn, err := db.Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.ReleaseConnection(conn) })

	q := db.New(conn)
	sessions := session.NewService(q, conn)
	sess, err := sessions.Create(t.Context(), "test")
	require.NoError(t, err)

	svc := NewService(q, opts...)
	return svc, sess.ID
}

// eventCollector consumes broker events into a slice in a goroutine
// and exposes thread-safe Snapshot / Reset helpers for assertions.
type eventCollector struct {
	mu     sync.Mutex
	events []pubsub.Event[Message]
}

func collect(ctx context.Context, sub <-chan pubsub.Event[Message]) *eventCollector {
	c := &eventCollector{}
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-sub:
				if !ok {
					return
				}
				c.mu.Lock()
				c.events = append(c.events, ev)
				c.mu.Unlock()
			}
		}
	}()
	return c
}

func (c *eventCollector) snapshot() []pubsub.Event[Message] {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]pubsub.Event[Message], len(c.events))
	copy(out, c.events)
	return out
}

func (c *eventCollector) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.events = nil
}

func TestListFromUsesStableCheckpointOrder(t *testing.T) {
	t.Parallel()

	svc, sessionID := newTestService(t)
	first, err := svc.Create(t.Context(), sessionID, CreateMessageParams{Role: User, Parts: []ContentPart{TextContent{Text: "first"}}})
	require.NoError(t, err)
	checkpoint, err := svc.Create(t.Context(), sessionID, CreateMessageParams{Role: Assistant, Parts: []ContentPart{TextContent{Text: "summary"}}})
	require.NoError(t, err)
	last, err := svc.Create(t.Context(), sessionID, CreateMessageParams{Role: User, Parts: []ContentPart{TextContent{Text: "last"}}})
	require.NoError(t, err)

	all, err := svc.List(t.Context(), sessionID)
	require.NoError(t, err)
	require.Equal(t, []string{first.ID, checkpoint.ID, last.ID}, []string{all[0].ID, all[1].ID, all[2].ID})

	fromCheckpoint, err := svc.ListFrom(t.Context(), sessionID, checkpoint.ID)
	require.NoError(t, err)
	require.Equal(t, []string{checkpoint.ID, last.ID}, []string{fromCheckpoint[0].ID, fromCheckpoint[1].ID})

	stale, err := svc.ListFrom(t.Context(), sessionID, "missing")
	require.NoError(t, err)
	require.Empty(t, stale)
}

func TestUpdate_DebouncesTextDeltas(t *testing.T) {
	t.Parallel()

	// Long-enough debounce that we can verify nothing flushes prematurely.
	svc, sessionID := newTestService(t, WithDebounce(50*time.Millisecond))

	subCtx, cancelSub := context.WithCancel(t.Context())
	defer cancelSub()
	sub := svc.Subscribe(subCtx)
	collector := collect(subCtx, sub)

	msg, err := svc.Create(t.Context(), sessionID, CreateMessageParams{
		Role: Assistant,
	})
	require.NoError(t, err)
	// Drop the CreatedEvent emitted by Create.
	require.Eventually(t, func() bool {
		return len(collector.snapshot()) == 1
	}, time.Second, 5*time.Millisecond)
	require.Equal(t, pubsub.CreatedEvent, collector.snapshot()[0].Type)
	collector.reset()

	// Push 5 deltas inside a single debounce window.
	for i := 0; i < 5; i++ {
		msg.AppendContent("a")
		require.NoError(t, svc.Update(t.Context(), msg))
	}

	// Before the debounce expires no UpdatedEvent should have landed.
	time.Sleep(10 * time.Millisecond)
	require.Empty(t, collector.snapshot(), "no events should land before debounce window expires")

	// Wait for the debounce timer to fire.
	require.Eventually(t, func() bool {
		return len(collector.snapshot()) >= 1
	}, time.Second, 5*time.Millisecond)
	events := collector.snapshot()
	require.Len(t, events, 1, "5 deltas should coalesce into 1 UpdatedEvent")
	require.Equal(t, pubsub.UpdatedEvent, events[0].Type)
	require.Equal(t, "aaaaa", events[0].Payload.Content().Text)

	// Final state must be persisted.
	got, err := svc.Get(t.Context(), msg.ID)
	require.NoError(t, err)
	require.Equal(t, "aaaaa", got.Content().Text)
}

func TestUpdate_TerminalUpdatesFlushSynchronously(t *testing.T) {
	t.Parallel()

	svc, sessionID := newTestService(t, WithDebounce(time.Hour))

	subCtx, cancelSub := context.WithCancel(t.Context())
	defer cancelSub()
	sub := svc.Subscribe(subCtx)
	collector := collect(subCtx, sub)

	msg, err := svc.Create(t.Context(), sessionID, CreateMessageParams{Role: Assistant})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return len(collector.snapshot()) == 1
	}, time.Second, 5*time.Millisecond)
	require.Equal(t, pubsub.CreatedEvent, collector.snapshot()[0].Type)
	collector.reset()

	// AddFinish makes the message terminal; Update must flush
	// synchronously even with a 1-hour debounce.
	msg.AppendContent("done")
	msg.AddFinish(FinishReasonEndTurn, "", "")
	require.NoError(t, svc.Update(t.Context(), msg))

	require.Eventually(t, func() bool {
		return len(collector.snapshot()) >= 1
	}, time.Second, 5*time.Millisecond,
		"terminal update must publish without waiting for debounce")
	events := collector.snapshot()
	require.Len(t, events, 1)
	require.True(t, events[0].Payload.IsFinished())

	got, err := svc.Get(t.Context(), msg.ID)
	require.NoError(t, err)
	require.True(t, got.IsFinished())
}

func TestUpdate_ToolCallStructuralChangeFlushes(t *testing.T) {
	t.Parallel()

	svc, sessionID := newTestService(t, WithDebounce(time.Hour))

	msg, err := svc.Create(t.Context(), sessionID, CreateMessageParams{Role: Assistant})
	require.NoError(t, err)

	// Adding a new tool call is a structural change → sync flush.
	msg.AddToolCall(ToolCall{ID: "tc1", Name: "view", Finished: false})
	require.NoError(t, svc.Update(t.Context(), msg))

	got, err := svc.Get(t.Context(), msg.ID)
	require.NoError(t, err)
	require.Len(t, got.ToolCalls(), 1)
	require.Equal(t, "tc1", got.ToolCalls()[0].ID)

	// Marking the tool call finished is also a structural change.
	msg.AddToolCall(ToolCall{ID: "tc1", Name: "view", Input: "{}", Finished: true})
	require.NoError(t, svc.Update(t.Context(), msg))

	got, err = svc.Get(t.Context(), msg.ID)
	require.NoError(t, err)
	require.True(t, got.ToolCalls()[0].Finished)
}

func TestUpdate_ReasoningEndFlushes(t *testing.T) {
	t.Parallel()

	svc, sessionID := newTestService(t, WithDebounce(time.Hour))

	msg, err := svc.Create(t.Context(), sessionID, CreateMessageParams{Role: Assistant})
	require.NoError(t, err)

	// Reasoning deltas alone debounce.
	msg.AppendReasoningContent("hmm")
	require.NoError(t, svc.Update(t.Context(), msg))
	got, err := svc.Get(t.Context(), msg.ID)
	require.NoError(t, err)
	require.Empty(t, got.ReasoningContent().Thinking, "reasoning delta should still be in the debounce buffer")

	// FinishThinking sets FinishedAt → terminal flush.
	msg.FinishThinking()
	require.NoError(t, svc.Update(t.Context(), msg))

	got, err = svc.Get(t.Context(), msg.ID)
	require.NoError(t, err)
	require.Equal(t, "hmm", got.ReasoningContent().Thinking)
	require.NotZero(t, got.ReasoningContent().FinishedAt)
}

func TestFlush_DrainsPendingDebouncedUpdates(t *testing.T) {
	t.Parallel()

	svc, sessionID := newTestService(t, WithDebounce(time.Hour))

	msg, err := svc.Create(t.Context(), sessionID, CreateMessageParams{Role: Assistant})
	require.NoError(t, err)
	msg.AppendContent("buffered")
	require.NoError(t, svc.Update(t.Context(), msg))

	// Without a flush the SQL row is unchanged from Create.
	got, err := svc.Get(t.Context(), msg.ID)
	require.NoError(t, err)
	require.Empty(t, got.Content().Text)

	require.NoError(t, svc.Flush(t.Context(), msg.ID))

	got, err = svc.Get(t.Context(), msg.ID)
	require.NoError(t, err)
	require.Equal(t, "buffered", got.Content().Text)

	// Subsequent Flush is a no-op.
	require.NoError(t, svc.Flush(t.Context(), msg.ID))
}

func TestFlushAll_DrainsAllPending(t *testing.T) {
	t.Parallel()

	svc, sessionID := newTestService(t, WithDebounce(time.Hour))

	const n = 5
	msgs := make([]Message, n)
	for i := range msgs {
		m, err := svc.Create(t.Context(), sessionID, CreateMessageParams{Role: Assistant})
		require.NoError(t, err)
		m.AppendContent("hi")
		require.NoError(t, svc.Update(t.Context(), m))
		msgs[i] = m
	}

	require.NoError(t, svc.FlushAll(t.Context()))

	for _, m := range msgs {
		got, err := svc.Get(t.Context(), m.ID)
		require.NoError(t, err)
		require.Equal(t, "hi", got.Content().Text, "FlushAll should drain every pending message")
	}
}

func TestUpdate_OrderingMatchesNonCoalesced(t *testing.T) {
	t.Parallel()

	// Compare the final state after coalesced vs zero-debounce updates.
	// A sequence of interleaved text/reasoning/tool-call updates must
	// converge to the same final DB row either way.
	build := func(svc Service, sessionID string) Message {
		msg, err := svc.Create(t.Context(), sessionID, CreateMessageParams{Role: Assistant})
		require.NoError(t, err)
		msg.AppendReasoningContent("thinking 1 ")
		require.NoError(t, svc.Update(t.Context(), msg))
		msg.AppendReasoningContent("thinking 2")
		require.NoError(t, svc.Update(t.Context(), msg))
		msg.FinishThinking()
		require.NoError(t, svc.Update(t.Context(), msg))
		msg.AppendContent("hello ")
		require.NoError(t, svc.Update(t.Context(), msg))
		msg.AppendContent("world")
		require.NoError(t, svc.Update(t.Context(), msg))
		msg.AddToolCall(ToolCall{ID: "tc", Name: "x", Finished: false})
		require.NoError(t, svc.Update(t.Context(), msg))
		msg.AddToolCall(ToolCall{ID: "tc", Name: "x", Input: "{}", Finished: true})
		require.NoError(t, svc.Update(t.Context(), msg))
		msg.AddFinish(FinishReasonEndTurn, "", "")
		require.NoError(t, svc.Update(t.Context(), msg))
		return msg
	}

	coalesced, sid1 := newTestService(t, WithDebounce(20*time.Millisecond))
	a := build(coalesced, sid1)
	require.NoError(t, coalesced.FlushAll(t.Context()))
	gotA, err := coalesced.Get(t.Context(), a.ID)
	require.NoError(t, err)

	immediate, sid2 := newTestService(t, WithDebounce(0))
	b := build(immediate, sid2)
	gotB, err := immediate.Get(t.Context(), b.ID)
	require.NoError(t, err)

	require.Equal(t, gotA.Content().Text, gotB.Content().Text)
	require.Equal(t, gotA.ReasoningContent().Thinking, gotB.ReasoningContent().Thinking)
	require.Equal(t, len(gotA.ToolCalls()), len(gotB.ToolCalls()))
	require.Equal(t, gotA.IsFinished(), gotB.IsFinished())
}

func TestDelete_DropsPendingState(t *testing.T) {
	t.Parallel()

	svc, sessionID := newTestService(t, WithDebounce(time.Hour))
	msg, err := svc.Create(t.Context(), sessionID, CreateMessageParams{Role: Assistant})
	require.NoError(t, err)
	msg.AppendContent("dropped")
	require.NoError(t, svc.Update(t.Context(), msg))

	require.NoError(t, svc.Delete(t.Context(), msg.ID))

	// FlushAll after Delete must not write to the deleted row.
	require.NoError(t, svc.FlushAll(t.Context()))

	_, err = svc.Get(t.Context(), msg.ID)
	require.Error(t, err, "deleted message must remain deleted")
}

func TestBroker_PublishLossyDropCounter(t *testing.T) {
	t.Parallel()

	// Tiny channel buffer so we can saturate from a single sender.
	b := pubsub.NewBrokerWithOptions[int](1)
	defer b.Shutdown()

	subCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sub := b.Subscribe(subCtx)
	require.NotNil(t, sub)

	// Don't read from sub. Saturate the buffer.
	for range 100 {
		b.Publish(pubsub.UpdatedEvent, 1)
	}

	require.GreaterOrEqual(t, b.DropCount(), uint64(1),
		"lossy Publish must increment the drop counter under contention")
}

func TestBroker_PublishMustDeliverHonorsTimeout(t *testing.T) {
	t.Parallel()

	b := pubsub.NewBrokerWithOptions[int](1)
	b.SetMustDeliverTimeout(20 * time.Millisecond)
	defer b.Shutdown()

	subCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sub := b.Subscribe(subCtx)
	require.NotNil(t, sub)

	// Saturate: one event sits in the buffer, the second must wait.
	b.Publish(pubsub.UpdatedEvent, 1)

	// PublishMustDeliver should block up to 20ms then drop.
	start := time.Now()
	b.PublishMustDeliver(t.Context(), pubsub.UpdatedEvent, 2)
	elapsed := time.Since(start)

	require.GreaterOrEqual(t, elapsed, 20*time.Millisecond,
		"PublishMustDeliver should block at least the timeout under contention")
	require.Less(t, elapsed, 200*time.Millisecond,
		"PublishMustDeliver must not block indefinitely")
	require.GreaterOrEqual(t, b.MustDeliverDropCount(), uint64(1),
		"timeout must increment the must-deliver drop counter")
}

func TestBroker_PublishMustDeliverWithReader(t *testing.T) {
	t.Parallel()

	b := pubsub.NewBrokerWithOptions[int](1)
	b.SetMustDeliverTimeout(50 * time.Millisecond)
	defer b.Shutdown()

	subCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sub := b.Subscribe(subCtx)

	var received atomic.Uint64
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-subCtx.Done():
				return
			case _, ok := <-sub:
				if !ok {
					return
				}
				received.Add(1)
			}
		}
	}()

	for i := range 10 {
		b.PublishMustDeliver(t.Context(), pubsub.UpdatedEvent, i)
	}

	// All 10 should land within the must-deliver timeout window.
	require.Eventually(t, func() bool { return received.Load() == 10 },
		time.Second, 5*time.Millisecond,
		"all must-deliver events should reach an active subscriber")
	require.Zero(t, b.MustDeliverDropCount(),
		"no drops expected when subscriber drains promptly")
}

func TestUpdate_TerminalEventUsesMustDeliver(t *testing.T) {
	t.Parallel()

	svc, sessionID := newTestService(t, WithDebounce(time.Hour))

	subCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sub := svc.Subscribe(subCtx)

	var seenFinish atomic.Bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-subCtx.Done():
				return
			case ev, ok := <-sub:
				if !ok {
					return
				}
				if ev.Type == pubsub.UpdatedEvent && ev.Payload.IsFinished() {
					seenFinish.Store(true)
				}
			}
		}
	}()

	msg, err := svc.Create(t.Context(), sessionID, CreateMessageParams{Role: Assistant})
	require.NoError(t, err)
	msg.AppendContent("final")
	msg.AddFinish(FinishReasonEndTurn, "", "")
	require.NoError(t, svc.Update(t.Context(), msg))

	require.Eventually(t, func() bool { return seenFinish.Load() },
		time.Second, 10*time.Millisecond,
		"terminal update must reach subscribers via the must-deliver path")
}

func TestUpdate_ZeroDebounceFlushesEveryUpdate(t *testing.T) {
	t.Parallel()

	svc, sessionID := newTestService(t, WithDebounce(0))

	msg, err := svc.Create(t.Context(), sessionID, CreateMessageParams{Role: Assistant})
	require.NoError(t, err)

	for i := 0; i < 3; i++ {
		msg.AppendContent("x")
		require.NoError(t, svc.Update(t.Context(), msg))
		got, err := svc.Get(t.Context(), msg.ID)
		require.NoError(t, err)
		require.Len(t, got.Content().Text, i+1, "every update must land synchronously when debounce is 0")
	}
}

// TestFlush_WaitsForInFlightWrite reproduces the failure where Flush
// or FlushAll could return before a concurrent in-flight SQL write
// completed. We block UpdateMessage on a release channel, fire the
// debounce timer, then call Flush and assert it does not return until
// the in-flight write actually lands.
func TestFlush_WaitsForInFlightWrite(t *testing.T) {
	t.Parallel()

	conn, err := db.Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.ReleaseConnection(conn) })

	q := db.New(conn)
	sessions := session.NewService(q, conn)
	sess, err := sessions.Create(t.Context(), "test")
	require.NoError(t, err)

	slow := &slowUpdateQuerier{
		Querier: q,
		release: make(chan struct{}),
		started: make(chan struct{}),
	}
	// Short debounce so the timer fires quickly.
	svc := NewService(slow, WithDebounce(10*time.Millisecond))

	msg, err := svc.Create(t.Context(), sess.ID, CreateMessageParams{Role: Assistant})
	require.NoError(t, err)
	msg.AppendContent("payload")
	require.NoError(t, svc.Update(t.Context(), msg))

	// Wait for the timer-fired flush to enter UpdateMessage.
	select {
	case <-slow.started:
	case <-time.After(time.Second):
		t.Fatal("timer-fired flush never reached UpdateMessage")
	}

	// At this point the buffer is dirty=false but flushing=true. A
	// naive Flush would early-return on !dirty. Spawn Flush in a
	// goroutine and assert it has not returned while the write is
	// still blocked.
	flushDone := make(chan error, 1)
	go func() { flushDone <- svc.Flush(t.Context(), msg.ID) }()

	select {
	case err := <-flushDone:
		t.Fatalf("Flush returned %v while in-flight write was still blocked", err)
	case <-time.After(50 * time.Millisecond):
		// Expected: Flush is correctly waiting.
	}

	// Release the slow write; Flush must now return cleanly.
	close(slow.release)
	select {
	case err := <-flushDone:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("Flush did not return after in-flight write completed")
	}

	// The SQL row should now reflect the buffered payload.
	got, err := svc.Get(t.Context(), msg.ID)
	require.NoError(t, err)
	require.Equal(t, "payload", got.Content().Text)
}

// TestFlushAll_WaitsForInFlightWrite asserts FlushAll picks up IDs
// whose buffer is currently flushing (dirty=false) so shutdown and
// session-switch callers don't return while an SQL write is mid-flight.
func TestFlushAll_WaitsForInFlightWrite(t *testing.T) {
	t.Parallel()

	conn, err := db.Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.ReleaseConnection(conn) })

	q := db.New(conn)
	sessions := session.NewService(q, conn)
	sess, err := sessions.Create(t.Context(), "test")
	require.NoError(t, err)

	slow := &slowUpdateQuerier{
		Querier: q,
		release: make(chan struct{}),
		started: make(chan struct{}),
	}
	svc := NewService(slow, WithDebounce(10*time.Millisecond))

	msg, err := svc.Create(t.Context(), sess.ID, CreateMessageParams{Role: Assistant})
	require.NoError(t, err)
	msg.AppendContent("payload")
	require.NoError(t, svc.Update(t.Context(), msg))

	select {
	case <-slow.started:
	case <-time.After(time.Second):
		t.Fatal("timer-fired flush never reached UpdateMessage")
	}

	flushDone := make(chan error, 1)
	go func() { flushDone <- svc.FlushAll(t.Context()) }()

	select {
	case err := <-flushDone:
		t.Fatalf("FlushAll returned %v while in-flight write was still blocked", err)
	case <-time.After(50 * time.Millisecond):
	}

	close(slow.release)
	select {
	case err := <-flushDone:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("FlushAll did not return after in-flight write completed")
	}

	got, err := svc.Get(t.Context(), msg.ID)
	require.NoError(t, err)
	require.Equal(t, "payload", got.Content().Text)
}

// TestUpdate_StructuralFlushUsesMustDeliver covers the second review
// finding: structural terminal events (tool-call add, tool-call
// finish, reasoning end) must publish via the must-deliver path even
// when the message itself is not yet IsFinished.
//
// We detect which path was taken by saturating a subscriber's channel
// buffer with no reader. With a short must-deliver timeout, the
// must-deliver path increments [pubsub.Broker.MustDeliverDropCount]
// after the timeout expires; the lossy path increments
// [pubsub.Broker.DropCount] immediately. The two counters are
// disjoint, so they precisely identify which call site published the
// event.
func TestUpdate_StructuralFlushUsesMustDeliver(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		mut  func(*Message)
	}{
		{
			name: "tool call add",
			mut: func(m *Message) {
				m.AddToolCall(ToolCall{ID: "tc1", Name: "view"})
			},
		},
		{
			name: "tool call finish",
			mut: func(m *Message) {
				m.AddToolCall(ToolCall{ID: "tc1", Name: "view", Input: "{}", Finished: true})
			},
		},
		{
			name: "reasoning end",
			mut: func(m *Message) {
				m.AppendReasoningContent("hmm")
				m.FinishThinking()
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			conn, err := db.Connect(t.Context(), t.TempDir())
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.ReleaseConnection(conn) })

			q := db.New(conn)
			sessions := session.NewService(q, conn)
			sess, err := sessions.Create(t.Context(), "test")
			require.NoError(t, err)

			// Replace the default broker with a tiny buffer + short
			// must-deliver timeout so we can fully saturate from a
			// single sender and observe drops without long waits.
			svc := NewService(q, WithDebounce(time.Hour))
			impl := svc.(*service)
			impl.Shutdown()
			impl.Broker = pubsub.NewBrokerWithOptions[Message](1)
			impl.SetMustDeliverTimeout(40 * time.Millisecond)

			subCtx, cancel := context.WithCancel(t.Context())
			defer cancel()
			sub := svc.Subscribe(subCtx)

			msg, err := svc.Create(t.Context(), sess.ID, CreateMessageParams{Role: Assistant})
			require.NoError(t, err)

			// Saturate the subscriber's buffer (capacity 1). The
			// CreatedEvent from Create above already left one event
			// in the buffer; we never read sub, so the next publish
			// has nowhere to go.
			_ = sub // intentionally not drained.

			// Drive the structural change. With debounce=1h, Update
			// flushes synchronously and routes through whichever
			// publish path the service chose for structural events.
			tc.mut(&msg)
			require.NoError(t, svc.Update(t.Context(), msg))

			// Must-deliver timeout (40ms) should have expired with
			// no drain. If structural events are routed through
			// must-deliver: MustDeliverDropCount > 0, DropCount
			// unchanged. If routed through lossy Publish:
			// DropCount > 0, MustDeliverDropCount == 0.
			require.Eventually(t, func() bool {
				return impl.MustDeliverDropCount() >= 1
			}, time.Second, 5*time.Millisecond,
				"structural terminal event should publish via must-deliver, not lossy Publish")
			require.Zero(t, impl.DropCount(),
				"structural terminal event must not be silently dropped via lossy Publish")
		})
	}
}

func TestClonedSessionKeepsModelSelection(t *testing.T) {
	conn, err := db.Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.ReleaseConnection(conn) })
	queries := db.New(conn)
	sessions := session.NewService(queries, conn)
	original, err := sessions.Create(t.Context(), "original")
	require.NoError(t, err)
	models := []byte(`{"large":{"model":{"provider":"fixture","model":"main","provider_options":{"precise":9007199254740993}}}}`)
	original, err = sessions.SetModels(t.Context(), original.ID, 0, models)
	require.NoError(t, err)
	service := NewService(queries, WithCompactionStore(conn, sessions))
	cloned, err := service.CloneSession(t.Context(), CloneSessionParams{Source: original, RecordOrigin: true})
	require.NoError(t, err)
	require.Equal(t, original.Models, cloned.Models)
	persisted, err := sessions.Get(t.Context(), cloned.ID)
	require.NoError(t, err)
	require.Equal(t, original.Models, persisted.Models)
	require.EqualValues(t, 1, persisted.ModelRevision)
	require.Equal(t, original.Provider, persisted.Provider)
	require.Empty(t, persisted.Goal.Objective)
}
