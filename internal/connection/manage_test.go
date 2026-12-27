package connection

import (
	"context"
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
