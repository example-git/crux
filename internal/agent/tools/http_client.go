package tools

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"syscall"
	"time"

	cruxlog "github.com/example-git/crux/internal/log"
)

// metadataAddresses are link-local / cloud instance metadata endpoints where
// cloud hosts serve IAM credentials (AWS/GCP/Azure IMDS, ECS, EKS, Alibaba,
// and IPv6 IMDS).
var metadataAddresses = []netip.Addr{
	netip.MustParseAddr("169.254.169.254"),
	netip.MustParseAddr("169.254.170.2"),
	netip.MustParseAddr("169.254.170.23"),
	netip.MustParseAddr("100.100.100.200"),
	netip.MustParseAddr("fd00:ec2::254"),
	netip.MustParseAddr("fd20:ce::254"),
}

// refuseMetadata rejects connections to cloud instance metadata endpoints on
// every resolved IP address so DNS rebinding and HTTP redirects from fetched
// web pages cannot reach cloud credentials via the LLM fetch/download tools.
// Operators who intentionally inspect IMDS can opt in via
// `permissions.allow_metadata_fetch` (`permissions allow-metadata-fetch on`)
// globally or per project, or query IMDS directly from bash.
func refuseMetadata(_, address string, _ syscall.RawConn) error {
	addr, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	if ip := addr.Addr().Unmap().WithZone(""); slices.Contains(metadataAddresses, ip) {
		return fmt.Errorf("refusing to connect to cloud metadata address %s", ip)
	}
	return nil
}

// NewFetchHTTPClient builds an HTTP client for agent web-fetch/download tools
// with Crux traffic logging and optional cloud-metadata SSRF blocking.
func NewFetchHTTPClient(timeout time.Duration, allowMetadata bool) *http.Client {
	transport := cruxlog.CloneDefaultHTTPTransport()
	dialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	if !allowMetadata {
		dialer.Control = refuseMetadata
	}
	transport.DialContext = dialer.DialContext
	transport.MaxIdleConns = 100
	transport.MaxIdleConnsPerHost = 10
	transport.IdleConnTimeout = 90 * time.Second

	return &http.Client{
		Timeout:   timeout,
		Transport: cruxlog.WrapHTTPTransport(transport),
	}
}

func newFetchHTTPClient(timeout time.Duration) *http.Client {
	return NewFetchHTTPClient(timeout, false)
}
