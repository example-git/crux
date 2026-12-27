package cmd

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSetSoftMemoryLimitRespectsUserEnv(t *testing.T) {
	t.Parallel()

	called := false
	ok := setSoftMemoryLimit(
		func(k string) string {
			if k == "GOMEMLIMIT" {
				return "2GiB"
			}
			return ""
		},
		func(int64) int64 { called = true; return 0 },
		func() func() { called = true; return func() {} },
	)
	require.False(t, ok)
	require.False(t, called)

	var applied int64
	tracked := false
	ok = setSoftMemoryLimit(
		func(string) string { return "" },
		func(v int64) int64 { applied = v; return 0 },
		func() func() { tracked = true; return func() {} },
	)
	require.True(t, ok)
	require.Equal(t, int64(softMemoryLimit), applied)
	require.True(t, tracked)
}

func TestMemoryLimitForFloorAndScaling(t *testing.T) {
	t.Parallel()
	require.Equal(t, int64(softMemoryLimit), memoryLimitFor(10<<20, 5<<20))
	require.Equal(t, int64(170<<20), memoryLimitFor(100<<20, 20<<20))
}
