package proxy

import (
	"context"
	"io"
	"net/http"
	"time"
)

const AnthropicTokenPath = "/v1/oauth/token"

// ForwardAnthropicToken keeps refresh credentials out of model routing, capture
// and fallback. Neither a configured inference base nor a redirect may select
// the destination. A refresh token can be single-use.
func ForwardAnthropicToken(w http.ResponseWriter, r *http.Request, transport http.RoundTripper) {
	if r.Method != http.MethodPost || r.URL.RequestURI() != AnthropicTokenPath {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	w.Header().Set("Cache-Control", "no-store")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.anthropic.com"+AnthropicTokenPath, r.Body)
	if err != nil {
		http.Error(w, "invalid token request", http.StatusBadRequest)
		return
	}
	req.ContentLength = r.ContentLength
	for _, name := range []string{"Content-Type", "Anthropic-Beta", "Anthropic-Version", "User-Agent"} {
		for _, value := range r.Header.Values(name) {
			req.Header.Add(name, value)
		}
	}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		http.Error(w, "token exchange unavailable", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	for _, name := range []string{"Content-Type", "Retry-After", "Request-Id"} {
		if value := resp.Header.Get(name); value != "" {
			w.Header().Set(name, value)
		}
	}
	w.WriteHeader(resp.StatusCode)
	if _, err := io.Copy(w, resp.Body); err != nil {
		panic(http.ErrAbortHandler)
	}
}
