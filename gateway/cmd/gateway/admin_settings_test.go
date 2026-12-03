package gateway

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/basetenlabs/baseten-switch/gateway/internal/config"
)

func TestAdminSettingsMethods(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "gateway.yaml")
	envPath := filepath.Join(root, "env")
	initialConfig := []byte("global: {}\nclients: []\n")
	initialEnv := []byte("SWITCH_TEST_SETTING=before\n")
	if err := os.WriteFile(path, initialConfig, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(envPath, initialEnv, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BASETEN_SWITCH_ENV_FILE", envPath)
	t.Setenv("SWITCH_TEST_SETTING", "before")
	g := &Gateway{cfg: Config{ConfigPath: path}}
	mux := http.NewServeMux()
	g.registerAdmin(mux)
	for _, tc := range []struct{ path, body string }{
		{"/v1/admin/config", `{"global":{"routing_enabled":true},"clients":[]}`},
		{"/v1/admin/secrets", `{"name":"SWITCH_TEST_SETTING","value":"after"}`},
	} {
		t.Run(tc.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, tc.path, strings.NewReader(tc.body)))
			if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != http.MethodGet {
				t.Fatalf("status %d, Allow %q", rec.Code, rec.Header().Get("Allow"))
			}
		})
	}
	for name, want := range map[string][]byte{path: initialConfig, envPath: initialEnv} {
		data, err := os.ReadFile(name)
		if err != nil || !bytes.Equal(data, want) {
			t.Fatalf("settings changed in %s", filepath.Base(name))
		}
	}
	if os.Getenv("SWITCH_TEST_SETTING") != "before" {
		t.Fatal("process setting changed")
	}
}

func TestAdminConfigDisplaysReferences(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway.yaml")
	cfg := &config.File{Global: config.Global{Auth: map[string]string{
		"baseten": "example-literal", "anthropic": "${EXAMPLE_KEY}",
	}}, Clients: []config.Client{{Name: "sample", AuthToken: &config.AuthToken{
		Value: "sample-${EXAMPLE_KEY}",
	}}}}
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	g := &Gateway{cfg: Config{ConfigPath: path}}
	rec := httptest.NewRecorder()
	g.adminConfig(rec, httptest.NewRequest(http.MethodGet, "/v1/admin/config", nil))
	var got config.File
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
		t.Fatalf("could not read configuration, status %d", rec.Code)
	}
	if got.Global.Auth["baseten"] != "[redacted]" || got.Global.Auth["anthropic"] != "${EXAMPLE_KEY}" ||
		len(got.Clients) != 1 || got.Clients[0].AuthToken == nil || got.Clients[0].AuthToken.Value != "[redacted]" {
		t.Error("unexpected credential projection")
	}
	onDisk, err := config.Load(path)
	if err != nil || onDisk.Global.Auth["baseten"] != "example-literal" {
		t.Error("reading the configuration modified the file")
	}
}
