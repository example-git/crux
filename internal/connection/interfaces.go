package connection

import (
	"net"
	"sort"
	"strconv"
)

// NetworkInterfaceAddr describes a non-loopback, globally routable or private
// unicast IP address bound to an active OS network interface.
type NetworkInterfaceAddr struct {
	Interface string
	IP        string
	IPv6      bool
}

// DetectNonLoopbackAddrs enumerates active non-loopback network interfaces and
// returns their unicast IPv4/IPv6 addresses (excluding link-local), sorted with
// IPv4 before IPv6, then by interface name and IP.
func DetectNonLoopbackAddrs() ([]NetworkInterfaceAddr, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var out []NetworkInterfaceAddr
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			var ip net.IP
			switch v := addr.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || !ip.IsGlobalUnicast() {
				continue
			}
			isIPv6 := ip.To4() == nil
			out = append(out, NetworkInterfaceAddr{
				Interface: iface.Name,
				IP:        ip.String(),
				IPv6:      isIPv6,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IPv6 != out[j].IPv6 {
			return !out[i].IPv6
		}
		if out[i].Interface != out[j].Interface {
			return out[i].Interface < out[j].Interface
		}
		return out[i].IP < out[j].IP
	})
	return out, nil
}

// FormatTCPAddress formats an IP or hostname and port as tcp://HOST:PORT,
// bracketing IPv6 literals automatically.
func FormatTCPAddress(host string, port int) string {
	return "tcp://" + net.JoinHostPort(host, strconv.Itoa(port))
}
