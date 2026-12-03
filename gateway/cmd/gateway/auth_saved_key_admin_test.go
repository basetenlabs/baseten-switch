package gateway

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/basetenlabs/baseten-switch/gateway/internal/auth"
)

func TestSavedAPIKeyCannotBeChangedOverHTTP(t *testing.T) {
	cfg := testConfig(t, "http://127.0.0.1:1", "http://127.0.0.1:1")
	cfg.ConfigPath = filepath.Join(t.TempDir(), "gateway.yaml")
	const key = "synthetic-existing-key"
	if err := auth.SaveSavedAPIKey(cfg.ConfigPath, key); err != nil {
		t.Fatal(err)
	}
	g := newAuthReloadTestGateway(t, cfg)
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		t.Run(method, func(t *testing.T) {
			var body string
			if method == http.MethodPut {
				body = `{"api_key":"synthetic-replacement"}`
			}
			req := httptest.NewRequest(method, "http://127.0.0.1/v1/admin/auth/api-key", strings.NewReader(body))
			req.Header.Set(adminMutationHeader, adminMutationHeaderValue)
			w := httptest.NewRecorder()
			g.adminServer.Handler.ServeHTTP(w, req)
			if w.Code != http.StatusNotFound {
				t.Fatalf("status = %d, want 404", w.Code)
			}
			assertResponseOmits(t, w, key, "synthetic-replacement")
			if got, err := auth.LoadSavedAPIKey(cfg.ConfigPath); err != nil || got != key {
				t.Fatal("HTTP request changed the stored key")
			}
		})
	}
}
