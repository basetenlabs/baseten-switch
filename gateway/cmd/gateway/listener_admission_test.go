package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestAdminAndModelRequestAdmissionAcrossReload(t *testing.T) {
	var posts atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, "{}")
	}))
	defer upstream.Close()
	cfg := testConfig(t, upstream.URL, upstream.URL)
	cfg.OpenAIURL = upstream.URL
	cfg.ConfigPath = filepath.Join(t.TempDir(), "gateway.yaml")
	t.Setenv("BASETEN_BASE_URL", upstream.URL)
	t.Setenv("ANTHROPIC_API_BASE_URL", upstream.URL)
	t.Setenv("OPENAI_BASE_URL", upstream.URL)
	rc := resolvedOpenAIBaseten(t, "first", "openai")
	writeGatewayYAML(t, cfg.ConfigPath, []resolvedClientConfig{rc})
	g, _, _ := newGateway(t, cfg, rc)
	stop := start(t, g)
	defer stop()

	check := func(method, url, host string, origins []string, want int) {
		t.Helper()
		req, err := http.NewRequest(method, url, strings.NewReader("{\"model\":\"example\",\"messages\":[]}"))
		if err != nil {
			t.Fatal(err)
		}
		if method == http.MethodOptions {
			req.URL.Path = "*"
		}
		if host != "" {
			req.Host = host
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Baseten-Switch-Admin", "1")
		req.Header.Set("X-Forwarded-Host", "localhost")
		for _, value := range origins {
			req.Header.Add("Origin", value)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		if resp.StatusCode != want {
			t.Errorf("%s %s returned %d, want %d", method, url, resp.StatusCode, want)
		}
	}
	admin := adminURL(g, "/v1/admin/status")
	check(http.MethodOptions, admin, "other.example", nil, http.StatusForbidden)
	check(http.MethodOptions, admin, "", nil, http.StatusOK)
	check(http.MethodGet, admin, "other.example", nil, http.StatusForbidden)
	check(http.MethodGet, admin, "", []string{"https://other.example"}, http.StatusForbidden)
	check(http.MethodGet, admin, "", nil, http.StatusOK)

	checkModel := func(name string) {
		t.Helper()
		base := clientURL(g, name, "")
		model := base + "/v1/chat/completions"
		before := posts.Load()
		check(http.MethodOptions, base, "other.example", nil, http.StatusForbidden)
		check(http.MethodOptions, base, "", nil, http.StatusOK)
		check(http.MethodPost, model, "other.example", nil, http.StatusForbidden)
		check(http.MethodPost, model, "", []string{"null"}, http.StatusForbidden)
		check(http.MethodPost, model, "", []string{base, base}, http.StatusForbidden)
		if posts.Load() != before {
			t.Fatal("rejected model request reached the upstream")
		}
		check(http.MethodPost, model, "", []string{base}, http.StatusOK)
		if posts.Load() != before+1 {
			t.Fatal("admitted model request did not reach the upstream once")
		}
	}
	checkModel(rc.Name)

	second := resolvedOpenAIBaseten(t, "second", "openai")
	firstAddr := g.ClientAddr(rc.Name).String()
	writeGatewayYAML(t, cfg.ConfigPath, []resolvedClientConfig{rc, second})
	g.reloadConfig()
	if g.ClientAddr(rc.Name).String() != firstAddr || g.ClientAddr(second.Name) == nil {
		t.Fatal("reload did not keep the first listener and add the second")
	}
	checkModel(rc.Name)
	checkModel(second.Name)
}
