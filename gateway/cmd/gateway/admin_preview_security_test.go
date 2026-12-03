package gateway

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestPreviewAdminSecretsMethods(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	envPath := filepath.Join(root, "env")
	configPath := filepath.Join(root, "gateway.yaml")
	if err := os.WriteFile(configPath, []byte("global: {}\nclients: []\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(envPath, nil, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BASETEN_SWITCH_PRIVATE_RUNTIME", "1")
	t.Setenv("BASETEN_SWITCH_ENV_FILE", envPath)
	g := &Gateway{cfg: Config{ConfigPath: configPath}}
	request := func(method string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		g.adminSecrets(rec, httptest.NewRequest(method, "/v1/admin/secrets", nil))
		return rec
	}
	if rec := request(http.MethodGet); rec.Code != http.StatusOK {
		t.Fatalf("GET status %d", rec.Code)
	}
	other := filepath.Join(t.TempDir(), "env")
	if err := os.WriteFile(other, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(envPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, envPath); err != nil {
		t.Fatal(err)
	}
	if rec := request(http.MethodGet); rec.Code != http.StatusForbidden {
		t.Fatalf("GET with linked environment returned %d", rec.Code)
	}
	if rec := request(http.MethodPut); rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != http.MethodGet {
		t.Fatalf("PUT status %d, Allow %q", rec.Code, rec.Header().Get("Allow"))
	}
}
