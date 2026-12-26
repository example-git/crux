package tools

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRefuseMetadata(t *testing.T) {
	t.Parallel()

	blocked := []string{
		"169.254.169.254:80",
		"169.254.170.2:80",
		"169.254.170.23:80",
		"100.100.100.200:80",
		"[fd00:ec2::254]:80",
		"[fd20:ce::254]:80",
		"[::ffff:169.254.169.254]:80",
	}
	for _, addr := range blocked {
		err := refuseMetadata("tcp", addr, nil)
		require.Error(t, err, "expected metadata address %s to be blocked", addr)
	}

	allowed := []string{
		"127.0.0.1:8080",
		"[::1]:8080",
		"93.184.216.34:443",
	}
	for _, addr := range allowed {
		require.NoError(t, refuseMetadata("tcp", addr, nil), "expected %s to be allowed", addr)
	}
}
