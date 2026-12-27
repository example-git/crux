package model

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIsAuthTimeoutIgnoresMCPRequestTimeout(t *testing.T) {
	t.Parallel()

	reqTimeout := fmt.Errorf("MCP server %q did not answer tools/list within 10s: %w", "srv", context.DeadlineExceeded)
	require.False(t, isAuthTimeout(reqTimeout))
	require.True(t, isAuthTimeout(context.DeadlineExceeded))
	require.True(t, isAuthTimeout(context.Canceled))
}
