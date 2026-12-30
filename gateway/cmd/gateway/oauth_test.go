package gateway

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type tokenTransport func(*http.Request) (*http.Response, error)

func (f tokenTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOAuthRefreshDispatch(t *testing.T) {
	const path = "/v1/oauth/token"
	const body = `{"grant_type":"refresh_token","refresh_token":"synthetic","client_id":"example"}`
	a := resolvedAnthropicBaseten(t)
	a.HasGlobalRoutingGate = true
	native := a
	native.Route = "anthropic"
	native.GlobalRoutingEnabled = false
	restricted := a
	restricted.NativeDisabled = true
	o := resolvedOpenAIBaseten(t, "secondary", "openai")
	for _, tc := range []struct {
		name           string
		clients        []resolvedClientConfig
		method, path   string
		upstream, want int
	}{
		{"on", []resolvedClientConfig{a}, "POST", path, 200, 200},
		{"off", []resolvedClientConfig{native}, "POST", path, 200, 200},
		{"shared on", []resolvedClientConfig{o, a}, "POST", path, 200, 200},
		{"shared off", []resolvedClientConfig{o, native}, "POST", path, 200, 200},
		{"invalid grant", []resolvedClientConfig{a}, "POST", path, 400, 400},
		{"redirect", []resolvedClientConfig{a}, "POST", path, 307, 307},
		{"outage", []resolvedClientConfig{a}, "POST", path, 503, 503},
		{"transport failure", []resolvedClientConfig{a}, "POST", path, 0, 502},
		{"native disabled", []resolvedClientConfig{restricted}, "POST", path, 0, 404},
		{"openai", []resolvedClientConfig{o}, "POST", path, 0, 404},
		{"other method", []resolvedClientConfig{a}, "GET", path, 0, 404},
		{"other path", []resolvedClientConfig{a}, "POST", path + "/extra", 0, 404},
		{"encoded path", []resolvedClientConfig{a}, "POST", "/v1/oauth/%74oken", 0, 404},
		{"query", []resolvedClientConfig{a}, "POST", path + "?extra=true", 0, 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var lg listenerGroup
			lg.replaceClientConfigs(tc.clients)
			calls := 0
			blocked := []string{"Authorization", "X-Api-Key", "Cookie", "Idempotency-Key"}
			reply := `{"access_token":"example","refresh_token":"rotated"}`
			if tc.upstream != 200 {
				reply = `{"error":"example"}`
			}
			transport := tokenTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				defer r.Body.Close()
				b, err := io.ReadAll(r.Body)
				if err != nil || string(b) != body || r.Method != "POST" || r.URL.String() != "https://api.anthropic.com/v1/oauth/token" || r.GetBody != nil {
					t.Error("unexpected token request")
				}
				if r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Anthropic-Beta") != "example" || r.Header.Get("User-Agent") != "example-client" {
					t.Error("missing client headers")
				}
				for _, k := range blocked {
					if r.Header.Get(k) != "" {
						t.Errorf("forwarded %s", k)
					}
				}
				if tc.upstream == 0 {
					return nil, errors.New("private transport detail")
				}
				h := http.Header{"Content-Type": {"application/json"}, "Set-Cookie": {"private"}}
				if tc.upstream == 307 {
					h.Set("Location", "https://example.invalid/redirect")
				}
				return &http.Response{StatusCode: tc.upstream, Header: h, Body: io.NopCloser(strings.NewReader(reply))}, nil
			})
			g := &Gateway{client: &http.Client{Transport: transport}}
			r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(body))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Anthropic-Beta", "example")
			r.Header.Set("User-Agent", "example-client")
			for _, k := range blocked {
				r.Header.Set(k, "must-not-forward")
			}
			w := httptest.NewRecorder()
			g.groupHandle(&lg)(w, r)
			if w.Code != tc.want {
				t.Fatalf("status %d, want %d", w.Code, tc.want)
			}
			if tc.want == 404 {
				if calls != 0 {
					t.Error("unexpected exchange")
				}
				return
			}
			if calls != 1 || w.Header().Get("Cache-Control") != "no-store" {
				t.Error("expected a single uncached exchange")
			}
			if tc.upstream != 0 && (w.Body.String() != reply || w.Header().Get("Content-Type") != "application/json") {
				t.Error("lost upstream response")
			}
			if strings.Contains(w.Body.String(), "private") || w.Header().Get("Location") != "" || w.Header().Get("Set-Cookie") != "" {
				t.Error("leaked transport details or unsafe headers")
			}
		})
	}
}
