package db

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCheckDiskSpace(t *testing.T) {
	orig := diskFree
	t.Cleanup(func() { diskFree = orig })

	diskFree = func(string) (uint64, bool) { return minFreeBytes - 1, true }
	err := checkDiskSpace(t.TempDir())
	require.ErrorIs(t, err, ErrDiskFull)

	diskFree = func(string) (uint64, bool) { return minFreeBytes, true }
	require.NoError(t, checkDiskSpace(t.TempDir()))

	diskFree = func(string) (uint64, bool) { return 0, false }
	require.NoError(t, checkDiskSpace(t.TempDir()))
}

func TestCompactAndReclaim(t *testing.T) {
	ctx := context.Background()
	conn, err := Connect(ctx, t.TempDir())
	require.NoError(t, err)
	defer func() { _ = ReleaseConnection(conn) }()

	require.NoError(t, Compact(ctx, conn))
	require.NoError(t, Reclaim(ctx, conn))
}
