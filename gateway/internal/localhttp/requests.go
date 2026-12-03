// Package localhttp checks requests at Switch's HTTP listeners.
package localhttp

import (
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
)

// Loopback guards the administration listener regardless of the port it uses.
func Loopback(next http.Handler) http.Handler {
	return guard("localhost", next)
}

// ForListener accepts the configured hostname or the local address of the connection.
func ForListener(bindAddr string, next http.Handler) http.Handler {
	host, _, err := net.SplitHostPort(bindAddr)
	if err != nil {
		return http.HandlerFunc(forbidden)
	}
	return guard(host, next)
}

func forbidden(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
}

func guard(bindHost string, next http.Handler) http.Handler {
	bindIP, _ := netip.ParseAddr(bindHost)
	if bindIP.IsValid() {
		bindHost = bindIP.String()
	} else if bindHost != "" && !validDNSName(bindHost) {
		return http.HandlerFunc(forbidden)
	}
	loopback := strings.EqualFold(bindHost, "localhost") || bindIP.Unmap().IsLoopback()
	wildcard := bindHost == "" || bindIP.IsUnspecified()

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scheme, defaultPort := "http", uint16(80)
		if r.TLS != nil {
			scheme, defaultPort = "https", 443
		}
		host, ok := parseAuthority(r.Host, defaultPort)
		if !ok || !host.matches(bindHost, loopback, wildcard, r) || !sameOrigin(r.Header, scheme, defaultPort, host) {
			forbidden(w, r)
			return
		}
		if r.Method == http.MethodOptions && r.RequestURI == "*" {
			w.Header().Set("Content-Length", "0")
			return
		}
		next.ServeHTTP(w, r)
	})
}

type authority struct {
	host string
	port uint16
}

func (a authority) matches(bindHost string, loopback, wildcard bool, r *http.Request) bool {
	ip, _ := netip.ParseAddr(a.host)
	if loopback {
		return a.host == "localhost" || ip.Unmap().IsLoopback()
	}
	if !wildcard && strings.EqualFold(a.host, bindHost) {
		return true
	}
	local, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
	if !ok || local == nil {
		return false
	}
	localIP := local.AddrPort().Addr().Unmap().WithZone("")
	if !localIP.IsValid() || localIP.IsUnspecified() {
		return false
	}
	return ip.Unmap() == localIP || (wildcard && localIP.IsLoopback() && a.host == "localhost")
}

func sameOrigin(headers http.Header, scheme string, defaultPort uint16, host authority) bool {
	sites := headers.Values("Sec-Fetch-Site")
	if len(sites) > 0 && (len(sites) != 1 || (sites[0] != "same-origin" && sites[0] != "none")) {
		return false
	}
	origins := headers.Values("Origin")
	if len(origins) == 0 {
		return true
	}
	if len(origins) != 1 {
		return false
	}
	originScheme, raw, ok := strings.Cut(origins[0], "://")
	if !ok || strings.ToLower(originScheme) != scheme {
		return false
	}
	origin, ok := parseAuthority(raw, defaultPort)
	return ok && origin == host
}

func parseAuthority(raw string, defaultPort uint16) (authority, bool) {
	host, port := raw, defaultPort
	bracketed := strings.HasPrefix(raw, "[")
	if bracketed && strings.HasSuffix(raw, "]") {
		host = raw[1 : len(raw)-1]
	} else if strings.Contains(raw, ":") {
		h, p, err := net.SplitHostPort(raw)
		if err != nil {
			return authority{}, false
		}
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil || n == 0 {
			return authority{}, false
		}
		host, port = h, uint16(n)
	}
	if bracketed {
		ip, err := netip.ParseAddr(host)
		if err != nil || !ip.Is6() || ip.Zone() != "" {
			return authority{}, false
		}
		host = ip.String()
	} else {
		if !validDNSName(host) {
			return authority{}, false
		}
		host = strings.ToLower(host)
	}
	return authority{host: host, port: port}, true
}

func validDNSName(name string) bool {
	name = strings.TrimSuffix(name, ".")
	if len(name) == 0 || len(name) > 253 {
		return false
	}
	for label := range strings.SplitSeq(name, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}
