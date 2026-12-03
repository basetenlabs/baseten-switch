package auth

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"unicode"
)

// CheckSameOriginRedirect keeps upstream requests within their initial HTTP origin.
func CheckSameOriginRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if len(via) == 0 || !sameHTTPOrigin(via[0].URL, req.URL) {
		return errors.New("upstream redirect changes origin")
	}
	return nil
}

func sameHTTPOrigin(a, b *url.URL) bool {
	if a.User != nil || b.User != nil || a.Scheme != b.Scheme || (a.Scheme != "http" && a.Scheme != "https") {
		return false
	}
	return a.Hostname() != "" && originHostname(a) == originHostname(b) && originPort(a) == originPort(b)
}

func originHostname(u *url.URL) string {
	host := u.Hostname()
	if strings.Contains(host, "%") || strings.ContainsFunc(host, func(r rune) bool { return r > unicode.MaxASCII }) {
		return host
	}
	return strings.ToLower(host)
}

func originPort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}
