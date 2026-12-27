package connection

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDetectNonLoopbackAddrsAndFormatTCPAddress(t *testing.T) {
	t.Parallel()

	addrs, err := DetectNonLoopbackAddrs()
	require.NoError(t, err)
	for _, a := range addrs {
		require.NotEmpty(t, a.Interface)
		require.NotEmpty(t, a.IP)
		require.NotEqual(t, "127.0.0.1", a.IP)
		require.NotEqual(t, "::1", a.IP)
	}

	require.Equal(t, "tcp://192.0.2.10:9090", FormatTCPAddress("192.0.2.10", 9090))
	require.Equal(t, "tcp://[2001:db8::1]:9090", FormatTCPAddress("2001:db8::1", 9090))
}
