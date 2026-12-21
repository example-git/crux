package backend

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/example-git/crux/internal/agent"
	"github.com/example-git/crux/internal/agent/agenttest"
	"github.com/example-git/crux/internal/db"
	"github.com/example-git/crux/internal/message"
	"github.com/example-git/crux/internal/proto"
	"github.com/example-git/crux/internal/session"
	"github.com/stretchr/testify/require"
)

// gatedCoordinator wraps a real agent.Coordinator and parks RunAccepted
// before delegating to it. Every method other than RunAccepted is
// inherited from the embedded coordinator, so BeginAccepted (called by
// Backend.SendMessage) and RunAccepted (called by the dispatched run)
// are the production agent.Coordinator implementations under test, not
// stubs. The gate only delays entry into the real RunAccepted so a
// cancel can be made to land in the accepted-but-not-yet-active window
// deterministically: the accept handle is not consumed by
// sessionAgent.Run until the real RunAccepted runs after the gate opens.
type gatedCoordinator struct {
	agent.Coordinator
	entered chan struct{}
	gate    chan struct{}
}

func (c *gatedCoordinator) RunAccepted(ctx context.Context, accept *agent.AcceptedRun, sessionID, prompt string, attachments ...message.Attachment) (*fantasy.AgentResult, error) {
	close(c.entered)
	<-c.gate
	return c.Coordinator.RunAccepted(ctx, accept, sessionID, prompt, attachments...)
}

// newRealCoordinator builds a production agent.Coordinator over a
// DB-backed session/message store, wrapped in a gate. It is constructed
// through the real agent.NewCoordinator path (via the test-only
// agenttest helper) with an offline-resolvable model: the
// cancel-on-entry path under test persists a canceled turn and returns
// before any model call, so no network I/O happens.
func newRealCoordinator(t *testing.T) (*gatedCoordinator, session.Service, message.Service) {
	t.Helper()
	providerRoot := t.TempDir()
	t.Setenv("CRUX_GLOBAL_DATA", filepath.Join(providerRoot, "data"))
	t.Setenv("CRUX_CACHE_DIR", filepath.Join(providerRoot, "cache"))
	conn, err := db.Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.ReleaseConnection(conn) })

	q := db.New(conn)
	sessions := session.NewService(q, conn)
	messages := message.NewService(q)

	coord, err := agenttest.NewCoordinator(t.Context(), t.TempDir(), sessions, messages)
	require.NoError(t, err)

	return &gatedCoordinator{
		Coordinator: coord,
		entered:     make(chan struct{}),
		gate:        make(chan struct{}),
	}, sessions, messages
}

// TestSendMessage_AcceptedCancelRace_RealMachinery exercises the
// 202/cancel race end-to-end through Backend.SendMessage against the
// production agent.Coordinator (BeginAccepted + RunAccepted), not a
// stub. It asserts that a cancel arriving after the prompt is accepted
// but before the run becomes active is not lost: the accepted handle
// reaches sessionAgent.Run and drives cancel-on-entry, which persists a
// canceled turn instead of streaming.
//
// This test would fail if Coordinator.BeginAccepted returned nil (Cancel
// would find no accepted run and record no mark, and the run would
// receive a nil Accepted handle and skip cancel-on-entry) or if
// Coordinator.RunAccepted dropped the handle on its way into
// sessionAgent.Run (the run would likewise skip cancel-on-entry and try
// to stream the model). In either case no FinishReasonCanceled turn
// would be persisted.
func TestSendMessage_AcceptedCancelRace_RealMachinery(t *testing.T) {
	for _, mode := range []agent.DeliveryMode{agent.DeliveryQueue, agent.DeliverySteer} {
		t.Run(string(mode), func(t *testing.T) {
			b, _ := newTestBackend(t)

			coord, sessions, messages := newRealCoordinator(t)
			sess, err := sessions.Create(t.Context(), "session")
			require.NoError(t, err)

			ws := insertAgentWorkspace(t, b, coord)

			require.NoError(t, b.SendMessage(ws.ID, proto.AgentMessage{SessionID: sess.ID, Prompt: "hi", DeliveryMode: string(mode)}))

			// Coordinator.BeginAccepted ran synchronously inside SendMessage
			// before dispatch; the dispatched run has now entered the gate but
			// has not yet called the real RunAccepted, so the accept handle is
			// not yet consumed: the prompt is accepted but not active.
			select {
			case <-coord.entered:
			case <-time.After(2 * time.Second):
				t.Fatal("dispatched run never entered RunAccepted")
			}

			// A cancel arriving now lands in the accepted-but-not-yet-active
			// window and is only recorded because BeginAccepted incremented the
			// accept counter.
			require.NoError(t, b.CancelSession(ws.ID, sess.ID))

			// Release the gate so the real RunAccepted threads the handle into
			// sessionAgent.Run, which drives cancel-on-entry.
			close(coord.gate)

			// The dispatched run returns nil (cancel-on-entry), so runWG drains.
			waited := make(chan struct{})
			go func() {
				ws.runWG.Wait()
				close(waited)
			}()
			select {
			case <-waited:
			case <-time.After(5 * time.Second):
				t.Fatal("runWG.Wait did not complete after the canceled run returned")
			}

			// The accepted-but-not-yet-active cancel persisted a canceled turn
			// rather than streaming a real response.
			msgs, err := messages.List(t.Context(), sess.ID)
			require.NoError(t, err)
			require.Len(t, msgs, 2)
			require.Equal(t, message.User, msgs[0].Role)
			require.Equal(t, message.Assistant, msgs[1].Role)
			require.Equal(t, message.FinishReasonCanceled, msgs[1].FinishReason())
		})
	}
}

func TestSendMessageActiveOnlySteeringRejectsIdleSession(t *testing.T) {
	b, _ := newTestBackend(t)
	coord, sessions, messages := newRealCoordinator(t)
	close(coord.gate)
	sess, err := sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	ws := insertAgentWorkspace(t, b, coord)

	for _, mode := range []string{"", string(agent.DeliveryQueue)} {
		require.ErrorContains(t, b.SendMessage(ws.ID, proto.AgentMessage{
			SessionID: sess.ID, Prompt: "invalid request", DeliveryMode: mode, RequireActiveRun: true,
		}), "requiring an active run is only supported for steer delivery")
	}

	result := make(chan error, 1)
	go func() {
		result <- b.SendMessage(ws.ID, proto.AgentMessage{
			SessionID: sess.ID, Prompt: "stale direction", DeliveryMode: string(agent.DeliverySteer),
			RequireActiveRun: true, WaitForAdmission: true,
		})
	}()
	select {
	case err := <-result:
		require.ErrorIs(t, err, agent.ErrNoActiveRunToSteer)
	case <-time.After(5 * time.Second):
		t.Fatal("active-only steering did not resolve admission")
	}
	ws.runWG.Wait()
	stored, err := messages.List(t.Context(), sess.ID)
	require.NoError(t, err)
	require.Empty(t, stored)
	require.False(t, coord.IsSessionBusy(sess.ID))
	require.Zero(t, coord.QueuedPrompts(sess.ID))
}
