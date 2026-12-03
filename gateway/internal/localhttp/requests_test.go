package localhttp

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestListenerAuthority(t *testing.T) {
	const loopback = "127.0.0.1:0"
	tests := []struct {
		name, bind, local, host string
		allowed                 bool
	}{
		{"local name", loopback, "127.0.0.1", "LoCaLhOsT:32100", true},
		{"local v4", loopback, "127.0.0.1", "127.0.0.2", true},
		{"local v6", "[::1]:0", "::1", "[0:0:0:0:0:0:0:1]:32100", true},
		{"mapped loopback", loopback, "127.0.0.1", "[::ffff:127.0.0.1]", true},
		{"unrelated name", loopback, "127.0.0.1", "client.example", false},
		{"local suffix", loopback, "127.0.0.1", "localhost.example", false},
		{"local prefix", loopback, "127.0.0.1", "api.localhost", false},
		{"empty", loopback, "127.0.0.1", "", false},
		{"empty port", loopback, "127.0.0.1", "localhost:", false},
		{"nonnumeric port", loopback, "127.0.0.1", "localhost:service", false},
		{"out of range port", loopback, "127.0.0.1", "localhost:65536", false},
		{"unbracketed v6", loopback, "::1", "::1", false},
		{"bracketed name", loopback, "127.0.0.1", "[localhost]:80", false},
		{"bracketed v4", loopback, "127.0.0.1", "[127.0.0.1]", false},
		{"scoped v6", loopback, "::1", "[::1%25en0]", false},
		{"userinfo", loopback, "127.0.0.1", "x@localhost", false},
		{"path", loopback, "127.0.0.1", "localhost/", false},
		{"trailing root", loopback, "127.0.0.1", "localhost.", false},
		{"whitespace", loopback, "127.0.0.1", " localhost", false},
		{"specific name", "client.example:0", "192.0.2.7", "CLIENT.example:80", true},
		{"specific local ip", "client.example:0", "192.0.2.7", "192.0.2.7", true},
		{"specific different ip", "client.example:0", "192.0.2.7", "192.0.2.8", false},
		{"specific ip", "192.0.2.7:0", "192.0.2.7", "192.0.2.7", true},
		{"specific loopback alias", "192.0.2.7:0", "192.0.2.7", "localhost", false},
		{"wildcard accepted v4", "0.0.0.0:0", "192.0.2.7", "192.0.2.7", true},
		{"wildcard accepted v6", "[::]:0", "2001:db8::1", "[2001:db8::1]", true},
		{"wildcard other ip", ":0", "192.0.2.7", "192.0.2.8", false},
		{"wildcard name", ":0", "192.0.2.7", "client.example", false},
		{"wildcard as destination", ":0", "192.0.2.7", "0.0.0.0", false},
		{"wildcard local name", ":0", "127.0.0.1", "localhost", true},
		{"wildcard nonlocal name", ":0", "192.0.2.7", "localhost", false},
		{"wildcard other loopback", ":0", "127.0.0.1", "127.0.0.2", false},
		{"wildcard no local address", ":0", "", "127.0.0.1", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.Host = tc.host
			r.Header.Set("Forwarded", "host=localhost")
			r.Header.Set("X-Forwarded-Host", "localhost")
			local := &net.TCPAddr{IP: net.ParseIP(tc.local), Port: 32100}
			r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, local))
			checkAdmission(t, r, tc.bind, tc.allowed)
		})
	}
}

func TestBrowserSiteWithoutOrigin(t *testing.T) {
	for site, allowed := range map[string]bool{"same-origin": true, "none": true, "same-site": false, "cross-site": false} {
		r := httptest.NewRequest(http.MethodGet, "http://localhost/", nil)
		r.Header.Set("Sec-Fetch-Site", site)
		checkAdmission(t, r, "localhost:80", allowed)
	}
}

func TestBrowserOrigin(t *testing.T) {
	tests := []struct {
		name, url, host string
		origins         []string
		allowed         bool
	}{
		{"native", "http://localhost/", "localhost", nil, true},
		{"default port", "http://localhost/", "localhost:80", []string{"http://LOCALHOST"}, true},
		{"explicit port", "http://localhost/", "localhost:32100", []string{"http://localhost:32100"}, true},
		{"secure default", "https://localhost/", "localhost", []string{"https://localhost:443"}, true},
		{"v6 spelling", "http://localhost/", "[::1]:32100", []string{"http://[0:0:0:0:0:0:0:1]:32100"}, true},
		{"different host", "http://localhost/", "localhost", []string{"http://site.example"}, false},
		{"different local host", "http://localhost/", "localhost", []string{"http://127.0.0.1"}, false},
		{"different scheme", "http://localhost/", "localhost", []string{"https://localhost"}, false},
		{"non-ASCII scheme", "https://localhost/", "localhost", []string{"http\u017f://localhost"}, false},
		{"different port", "http://localhost/", "localhost:32100", []string{"http://localhost:32101"}, false},
		{"null", "http://localhost/", "localhost", []string{"null"}, false},
		{"empty", "http://localhost/", "localhost", []string{""}, false},
		{"path", "http://localhost/", "localhost", []string{"http://localhost/"}, false},
		{"empty query", "http://localhost/", "localhost", []string{"http://localhost?"}, false},
		{"empty fragment", "http://localhost/", "localhost", []string{"http://localhost#"}, false},
		{"userinfo", "http://localhost/", "localhost", []string{"http://x@localhost"}, false},
		{"two headers", "http://localhost/", "localhost", []string{"http://localhost", "http://localhost"}, false},
		{"list", "http://localhost/", "localhost", []string{"http://localhost, http://localhost"}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, tc.url, nil)
			r.Host = tc.host
			for _, origin := range tc.origins {
				r.Header.Add("Origin", origin)
			}
			checkAdmission(t, r, "127.0.0.1:0", tc.allowed)
		})
	}
}

func checkAdmission(t *testing.T, r *http.Request, bind string, allowed bool) {
	t.Helper()
	called := false
	w := httptest.NewRecorder()
	ForListener(bind, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusNoContent)
	})).ServeHTTP(w, r)
	want := http.StatusForbidden
	if allowed {
		want = http.StatusNoContent
	}
	if w.Code != want || called != allowed {
		t.Errorf("status %d, handler called %t; want %d, %t", w.Code, called, want, allowed)
	}
}
