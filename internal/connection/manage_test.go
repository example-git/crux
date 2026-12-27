package connection

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRemoveRenameAndProbeConnections(t *testing.T) {
	setConnectionRoot(t, t.TempDir())
	ctx := context.Background()

	serverCode, err := EnsureServerIdentity(ctx)
	require.NoError(t, err)

	_, _, err = Add(ctx, "lab-box", "tcp://127.0.0.1:19999", serverCode)
	require.NoError(t, err)

	require.NoError(t, Rename(ctx, "lab-box", "rack-01"))
	_, exists, err := Get(ctx, "lab-box")
	require.NoError(t, err)
	require.False(t, exists)
	got, exists, err := Get(ctx, "rack-01")
	require.NoError(t, err)
	require.True(t, exists)
	require.Equal(t, "rack-01", got.Name)

	// Probing a closed local port populates Error instead of failing ProbeAll.
	results, err := ProbeAll(ctx)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, "rack-01", results[0].Name)
	require.False(t, results[0].Reachable)
	require.False(t, results[0].Authorized)
	require.NotEmpty(t, results[0].ServerFingerprint)
	require.NotEmpty(t, results[0].Error)

	require.NoError(t, Remove(ctx, "rack-01"))
	items, err := List(ctx)
	require.NoError(t, err)
	require.Empty(t, items)
}

func TestStartEnrollmentWithFinalAddressPairsAndPersistsMainEndpoint(t *testing.T) {
	setConnectionRoot(t, t.TempDir())
	ctx := context.Background()

	_, err := EnsureServerIdentity(ctx)
	require.NoError(t, err)

	approved := make(chan EnrollmentCandidate, 1)
	enrollment, err := StartEnrollmentWithFinalAddress(
		ctx,
		"tcp://127.0.0.1:0",
		"tcp://127.0.0.1:1", // replaced with ephemeral port because listenPort == 0
		"tcp://127.0.0.1:9443",
		time.Minute,
		SingleUseTokenApprover(func(c EnrollmentCandidate) { approved <- c }),
	)
	require.NoError(t, err)
	defer enrollment.Close()

	require.Equal(t, "tcp://127.0.0.1:9443", enrollment.Address())
	require.NotEqual(t, enrollment.Address(), enrollment.EnrollAddress())

	setup, err := DecodeEnrollmentSetup(enrollment.SetupCode())
	require.NoError(t, err)
	require.Equal(t, "tcp://127.0.0.1:9443", setup.Address)
	require.Equal(t, enrollment.EnrollAddress(), setup.EnrollAddress)

	saved, err := Pair(ctx, "workstation", enrollment.SetupCode())
	require.NoError(t, err)
	require.Equal(t, "tcp://127.0.0.1:9443", saved.Address)

	select {
	case c := <-approved:
		require.Equal(t, "workstation", c.ClientName)
	case <-time.After(3 * time.Second):
		t.Fatal("expected SingleUseTokenApprover callback")
	}
}

func TestRemoveManyAndRemoveAllPreserveServerState(t *testing.T) {
	setConnectionRoot(t, t.TempDir())
	ctx := context.Background()

	serverCode, err := EnsureServerIdentity(ctx)
	require.NoError(t, err)
	_, clientCode, err := Add(ctx, "box-a", "tcp://127.0.0.1:19001", serverCode)
	require.NoError(t, err)
	_, _, err = Add(ctx, "box-b", "tcp://127.0.0.1:19002", serverCode)
	require.NoError(t, err)
	_, _, err = Add(ctx, "box-c", "tcp://127.0.0.1:19003", serverCode)
	require.NoError(t, err)
	require.NoError(t, AuthorizeClient(ctx, "laptop", clientCode))

	// Batch remove is all-or-nothing if any name is missing.
	_, err = RemoveMany(ctx, []string{"box-a", "missing"})
	require.Error(t, err)
	items, err := List(ctx)
	require.NoError(t, err)
	require.Len(t, items, 3)

	// Deduplicated sorted removal works and preserves server identity/clients.
	removed, err := RemoveMany(ctx, []string{" box-c ", "box-a", "box-a"})
	require.NoError(t, err)
	require.Equal(t, []string{"box-a", "box-c"}, removed)
	items, err = List(ctx)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, "box-b", items[0].Name)

	removedAll, err := RemoveAll(ctx)
	require.NoError(t, err)
	require.Equal(t, []string{"box-b"}, removedAll)
	items, err = List(ctx)
	require.NoError(t, err)
	require.Empty(t, items)

	// Empty RemoveAll is a clean no-op.
	removedAll, err = RemoveAll(ctx)
	require.NoError(t, err)
	require.Empty(t, removedAll)

	_, hasServer, err := ServerIdentity(ctx)
	require.NoError(t, err)
	require.True(t, hasServer)
	clients, err := ListAuthorizedClients(ctx)
	require.NoError(t, err)
	require.Len(t, clients, 1)
}

func TestResetServerStateServerOnlyAndFull(t *testing.T) {
	ctx := context.Background()

	t.Run("server-only preserves client connections", func(t *testing.T) {
		dir := t.TempDir()
		setConnectionRoot(t, dir)
		path, err := filepath.Abs(storePath())
		require.NoError(t, err)

		serverCode, err := EnsureServerIdentity(ctx)
		require.NoError(t, err)
		_, clientCode, err := Add(ctx, "remote-1", "tcp://127.0.0.1:19100", serverCode)
		require.NoError(t, err)
		require.NoError(t, AuthorizeClient(ctx, "laptop", clientCode))
		require.NoError(t, RevokeClient(ctx, "laptop"))

		summary, err := resetServerStateAt(ctx, path, false)
		require.NoError(t, err)
		require.True(t, summary.HadServerIdentity)
		require.Equal(t, 0, summary.AuthorizedRemoved)
		require.Equal(t, 1, summary.RecordsCleared)
		require.Equal(t, 1, summary.RevocationsCleared)
		require.Equal(t, 0, summary.ConnectionsCleared)
		require.False(t, summary.PendingPairingsCleared)

		data, err := readStoreAt(path)
		require.NoError(t, err)
		require.Nil(t, data.Server)
		require.Empty(t, data.AuthorizedClients)
		require.Empty(t, data.AuthorizationRecords)
		require.Empty(t, data.Revocations)
		require.Empty(t, data.RevocationResolutions)
		require.Contains(t, data.Connections, "remote-1")
	})

	t.Run("full clears client connections and pending pairing file", func(t *testing.T) {
		dir := t.TempDir()
		setConnectionRoot(t, dir)
		path, err := filepath.Abs(storePath())
		require.NoError(t, err)

		serverCode, err := EnsureServerIdentity(ctx)
		require.NoError(t, err)
		_, clientCode, err := Add(ctx, "remote-1", "tcp://127.0.0.1:19100", serverCode)
		require.NoError(t, err)
		require.NoError(t, AuthorizeClient(ctx, "laptop", clientCode))
		require.NoError(t, os.WriteFile(pendingPairingPath(path), []byte(`{"version":1,"entries":{}}`), 0o600))

		summary, err := resetServerStateAt(ctx, path, true)
		require.NoError(t, err)
		require.True(t, summary.HadServerIdentity)
		require.Equal(t, 1, summary.AuthorizedRemoved)
		require.Equal(t, 1, summary.ConnectionsCleared)
		require.True(t, summary.PendingPairingsCleared)

		data, err := readStoreAt(path)
		require.NoError(t, err)
		require.Nil(t, data.Server)
		require.Empty(t, data.AuthorizedClients)
		require.Empty(t, data.Connections)
		_, statErr := os.Stat(pendingPairingPath(path))
		require.True(t, os.IsNotExist(statErr))
	})
}
