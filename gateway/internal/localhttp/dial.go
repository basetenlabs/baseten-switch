package localhttp

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

// DialAddress returns a concrete local endpoint for a configured listener.
func DialAddress(bindAddr string) (*net.TCPAddr, error) {
	addr, err := net.ResolveTCPAddr("tcp", bindAddr)
	if err != nil {
		return nil, err
	}
	if addr.Port == 0 {
		return nil, fmt.Errorf("listener address requires a port")
	}
	if len(addr.IP) == 0 || addr.IP.IsUnspecified() {
		if len(addr.IP) == 0 || addr.IP.To4() != nil {
			addr.IP = net.IPv4(127, 0, 0, 1)
		} else {
			addr.IP = net.IPv6loopback
		}
	}
	if addr.IP.IsLoopback() {
		return addr, nil
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	for _, candidate := range addrs {
		if network, ok := candidate.(*net.IPNet); ok && network.IP.Equal(addr.IP) {
			return addr, nil
		}
	}
	return nil, fmt.Errorf("listener address is not assigned to this machine")
}

func EndpointURL(addr *net.TCPAddr, target string) string {
	path, query, hasQuery := strings.Cut(target, "?")
	return (&url.URL{Scheme: "http", Host: addr.String(), Path: path, RawQuery: query, ForceQuery: hasQuery}).String()
}
