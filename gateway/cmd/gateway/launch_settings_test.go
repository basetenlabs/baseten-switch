package gateway

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/basetenlabs/baseten-switch/gateway/internal/auth"
	"github.com/basetenlabs/baseten-switch/gateway/internal/config"
)

func TestSavedDestinationsRequireAnExplicitLaunchSetting(t *testing.T) {
	const savedURL = "https://models.example.invalid/saved"
	const replacementURL = "https://models.example.invalid/replacement"
	for _, tc := range []struct {
		name    string
		def     string
		current func(Config) string
	}{
		{basetenBaseEnv, DefaultBasetenURL, func(c Config) string { return c.BasetenURL }},
		{anthropicBaseEnv, DefaultAnthropicURL, func(c Config) string { return c.AnthropicURL }},
		{openAIBaseEnv, DefaultOpenAIURL, func(c Config) string { return c.OpenAIURL }},
		{auth.RemoteURLEnv, auth.DefaultRemoteURL, func(c Config) string { return c.OAuthHost }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(tc.name, "")
			path := filepath.Join(t.TempDir(), "env")
			t.Setenv("BASETEN_SWITCH_ENV_FILE", path)
			writeSaved := func(value string) {
				t.Helper()
				if err := os.WriteFile(path, []byte(tc.name+"='"+value+"'\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			writeSaved(tc.def + "/")
			cfg, err := LoadConfig()
			if err != nil || tc.current(cfg) != tc.def {
				t.Fatalf("default destination should remain usable: %v", err)
			}

			writeSaved(savedURL)
			for range 2 {
				_, err := LoadConfig()
				if err == nil || !strings.Contains(err.Error(), tc.name) || strings.Contains(err.Error(), savedURL) {
					t.Fatal("unconfirmed destination should name only the setting in the error")
				}
				if os.Getenv(tc.name) != "" {
					t.Fatal("saved destination was exported")
				}
			}
			for _, selected := range []string{savedURL, replacementURL} {
				t.Setenv(tc.name, selected)
				cfg, err := LoadConfig()
				if err != nil || tc.current(cfg) != selected {
					t.Fatalf("explicit launch destination should win: %v", err)
				}
			}
		})
	}
}

func TestSavedPlaceholdersDoNotChangeTheLaunchEnvironment(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "env")
	t.Setenv("BASETEN_SWITCH_ENV_FILE", path)
	names := []string{"BASETEN_SWITCH_OAUTH_PROFILE", "BASETEN_CONFIG_DIR", "HTTPS_PROXY", "SSL_CERT_FILE", "EXAMPLE_TOKEN", "BASETEN_API_KEY", "BASETEN_SWITCH_API_KEY_FALLBACK"}
	for _, name := range names {
		t.Setenv(name, "")
	}
	const raw = "BASETEN_SWITCH_OAUTH_PROFILE=alternate\nBASETEN_CONFIG_DIR=/example\nHTTPS_PROXY=http://proxy.example.invalid\nSSL_CERT_FILE=/example\n" +
		"BASETEN_SWITCH_ENV_FILE=/example\nBASETEN_SWITCH_API_KEY_FALLBACK='true'\nBASETEN_API_KEY='fallback fixture'\nEXAMPLE_TOKEN='placeholder fixture'\n"
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.APIKeyFallback || cfg.BasetenKey != "fallback fixture" || cfg.OAuthProfile != "" || config.EnvFilePath() != path {
		t.Fatal("saved credentials or launch settings were incorrectly resolved")
	}
	cfg.applyGlobalAuth(&config.File{Global: config.Global{Auth: map[string]string{"baseten": "${EXAMPLE_TOKEN}"}}})
	if cfg.BasetenKey != "placeholder fixture" {
		t.Fatal("saved credential placeholder was not resolved")
	}
	for _, name := range names {
		if os.Getenv(name) != "" {
			t.Fatalf("%s was exported", name)
		}
	}
	t.Setenv("EXAMPLE_TOKEN", "launch fixture")
	if cfg.savedEnv.Expand("${EXAMPLE_TOKEN}") != "launch fixture" {
		t.Fatal("explicit launch placeholder should take precedence")
	}
}

func TestReloadKeepsAcceptedSettingsUntilSavedDestinationsAreResolved(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "env")
	t.Setenv("BASETEN_SWITCH_ENV_FILE", path)
	t.Setenv("BASETEN_SWITCH_CONFIG_PATH", filepath.Join(dir, "gateway.yaml"))
	t.Setenv("BASETEN_SWITCH_AUTH_FILE", filepath.Join(dir, "auth.json"))
	t.Setenv("BASETEN_SWITCH_AUTH_NO_KEYRING", "1")
	t.Setenv("BASETEN_API_KEY", "")
	t.Setenv("BASETEN_SWITCH_API_KEY_FALLBACK", "")
	t.Setenv(basetenBaseEnv, "")
	writeEnv := func(contents string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeEnv("BASETEN_API_KEY=first fixture\nBASETEN_SWITCH_API_KEY_FALLBACK=1\n")
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	writeGatewayYAML(t, cfg.ConfigPath, nil)
	g, listener, _ := newGateway(t, cfg)
	defer listener.Close()

	writeEnv("BASETEN_BASE_URL=https://models.example.invalid\nBASETEN_API_KEY=second fixture\n")
	g.reloadConfig()
	if active := g.runtimeConfig(); active.BasetenURL != DefaultBasetenURL || active.BasetenKey != "first fixture" || !active.APIKeyFallback {
		t.Fatal("declined reload changed the accepted settings")
	}
	if !strings.Contains(g.activeRoutingState().reloadErr, basetenBaseEnv) {
		t.Fatal("declined reload did not identify the setting")
	}
	writeEnv("BASETEN_API_KEY=second fixture\n")
	g.reloadConfig()
	if active := g.runtimeConfig(); active.BasetenURL != DefaultBasetenURL || active.BasetenKey != "second fixture" || active.APIKeyFallback {
		t.Fatal("corrected saved settings were not applied together")
	}
	if g.activeRoutingState().reloadErr != "" {
		t.Fatal("corrected reload did not clear the previous failure")
	}
}
