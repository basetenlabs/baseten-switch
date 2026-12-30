package door

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type oauthTransport func(*http.Request) (*http.Response, error)

func (f oauthTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOAuthRefreshBypassesRouter(t *testing.T) {
	const fallback = "https://fallback.example.invalid"
	const body = `{"grant_type":"refresh_token","refresh_token":"test-only","client_id":"example"}`
	const reply = `{"access_token":"synthetic"}`
	shared := []FallbackRule{
		{Prefix: "/v1/chat/completions", Shape: ShapeOpenAI, Base: "https://other.example.invalid"},
		{Prefix: "/v1/messages", Shape: ShapeAnthropic, Base: fallback},
	}
	for _, tc := range []struct {
		name  string
		shape Shape
		rules []FallbackRule
		want  int
	}{
		{"anthropic", ShapeAnthropic, nil, 200},
		{"shared", "", shared, 200},
		{"openai", ShapeOpenAI, nil, 404},
	} {
		for _, state := range []string{"healthy", "tripped"} {
			t.Run(tc.name+"/"+state, func(t *testing.T) {
				d, err := New(Config{
					Shape: tc.shape, RouterTarget: "127.0.0.1:1",
					FallbackBase: fallback, Fallbacks: tc.rules, MaxReplay: 1, Logf: t.Logf,
				})
				if err != nil {
					t.Fatal(err)
				}
				d.routerClient.Transport = oauthTransport(func(r *http.Request) (*http.Response, error) {
					defer r.Body.Close()
					t.Error("refresh reached router")
					return &http.Response{StatusCode: 404, Body: http.NoBody}, nil
				})
				calls := 0
				d.client.Transport = oauthTransport(func(r *http.Request) (*http.Response, error) {
					calls++
					defer r.Body.Close()
					b, err := io.ReadAll(r.Body)
					if err != nil || string(b) != body || r.GetBody != nil {
						t.Error("refresh must preserve the body without enabling replay")
					}
					if r.Method != "POST" || r.URL.String() != "https://api.anthropic.com/v1/oauth/token" {
						t.Error("expected a POST directly to Anthropic")
					}
					return &http.Response{
						StatusCode: 200, Body: io.NopCloser(strings.NewReader(reply)),
						Header: http.Header{"Content-Type": {"application/json"}},
					}, nil
				})

				if state == "tripped" {
					d.tripNow("test")
				}

				req := httptest.NewRequest("POST", "/v1/oauth/token", strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				d.ServeHTTP(w, req)
				if w.Code != tc.want {
					t.Fatalf("status = %d, want %d", w.Code, tc.want)
				}
				if tc.want == 200 && (calls != 1 || w.Body.String() != reply || w.Header().Get("Content-Type") != "application/json") {
					t.Errorf("expected one exchange and the original response, got %d calls", calls)
				}
				if tc.want == 404 && calls != 0 {
					t.Errorf("unexpected refresh on OpenAI port")
				}
			})
		}
	}
}
