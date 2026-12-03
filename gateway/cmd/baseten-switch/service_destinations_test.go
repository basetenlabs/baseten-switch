package main

import (
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/basetenlabs/baseten-switch/gateway/cmd/gateway"
	"github.com/basetenlabs/baseten-switch/gateway/internal/launchd"
)

func useMemoryRouterApprovals() {
	var approvals sync.Map
	readRouterApproval = func(path string) (string, error) {
		value, _ := approvals.Load(path)
		digest, _ := value.(string)
		return digest, nil
	}
	writeRouterApproval = func(path, digest string) error {
		if digest == "" {
			approvals.Delete(path)
		} else {
			approvals.Store(path, digest)
		}
		return nil
	}
}

func TestExplicitServiceReinstallDropsUnapprovedCredentialSelection(t *testing.T) {
	f := useFake(t)
	f.respond("bootout", "", nil)
	t.Setenv("BASETEN_SWITCH_LAUNCHD", "")
	t.Setenv("HOME", t.TempDir())
	lc := &lifecycleConfig{path: filepath.Join(t.TempDir(), "gateway.yaml")}
	job := routerJob(lc, "/example/bin/baseten-switch")
	job.Env["BASETEN_BASE_URL"] = "https://prior.example.invalid"
	job.Env[serviceAuthFile] = filepath.Join(t.TempDir(), "unexpected-profile.json")
	writeJob := func() {
		t.Helper()
		if err := os.WriteFile(plistPathFor(launchd.RouterLabel), []byte(launchd.RenderPlist(job)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeJob()
	t.Setenv(serviceAuthFile, "")
	if err := os.Unsetenv(serviceAuthFile); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BASETEN_BASE_URL", "https://selected.example.invalid")
	settings, err := prepareRouterServiceSettings(lc)
	if err != nil || settings["BASETEN_BASE_URL"] != os.Getenv("BASETEN_BASE_URL") || settings[serviceAuthFile] != "" {
		t.Fatalf("explicit replacement inherited prior credential selection: %v", err)
	}
	if err := verifyManagedRouterEnvironment(lc.path); err != nil {
		t.Fatalf("explicitly selected service did not start: %v", err)
	}
	otherConfig := filepath.Join(t.TempDir(), "gateway.yaml")
	if !errors.Is(verifyManagedRouterEnvironment(otherConfig), errRouterUnapproved) {
		t.Fatal("approval was reused for another configuration")
	}
	t.Run("changed credential source", func(t *testing.T) {
		t.Setenv(serviceAuthFile, job.Env[serviceAuthFile])
		if !errors.Is(verifyManagedRouterEnvironment(lc.path), errRouterUnapproved) {
			t.Fatal("approval accepted a different credential source")
		}
	})
	job = routerJob(lc, "/example/bin/baseten-switch")
	maps.Copy(job.Env, settings)
	writeJob()
	t.Run("revocation can be retried", func(t *testing.T) {
		original := writeRouterApproval
		writeRouterApproval = func(string, string) error { return errors.New("login Keychain unavailable") }
		t.Cleanup(func() { writeRouterApproval = original })
		if rc := cmdUpUninstall(); rc != 1 {
			t.Fatalf("uninstall returned %d while revocation was unavailable", rc)
		}
		if _, err := os.Stat(plistPathFor(launchd.RouterLabel)); err != nil {
			t.Fatal("uninstall lost the service needed to retry revocation")
		}
	})
	if rc := cmdUpUninstall(); rc != 0 {
		t.Fatalf("uninstall returned %d", rc)
	}
	if !errors.Is(verifyManagedRouterEnvironment(lc.path), errRouterUnapproved) {
		t.Fatal("uninstalled service retained its approval")
	}
}

func TestServiceResetRevokesApprovalWithoutCustomPlist(t *testing.T) {
	for _, tc := range []string{"missing", "default service"} {
		t.Run(tc, func(t *testing.T) {
			useFake(t)
			t.Setenv("HOME", t.TempDir())
			for _, name := range routerServiceSettingNames() {
				t.Setenv(name, "")
			}
			lc := &lifecycleConfig{path: filepath.Join(t.TempDir(), "gateway.yaml")}
			const custom = "https://selected.example.invalid"
			t.Setenv("BASETEN_BASE_URL", custom)
			if _, err := prepareRouterServiceSettings(lc); err != nil {
				t.Fatal(err)
			}
			if tc == "default service" {
				job := routerJob(lc, "/example/bin/baseten-switch")
				if err := os.WriteFile(plistPathFor(launchd.RouterLabel), []byte(launchd.RenderPlist(job)), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("BASETEN_BASE_URL", "")
			if settings, err := prepareRouterServiceSettings(lc); err != nil || len(settings) != 0 {
				t.Fatalf("reset did not select defaults: %v", err)
			}
			t.Setenv("BASETEN_BASE_URL", custom)
			if !errors.Is(verifyManagedRouterEnvironment(lc.path), errRouterUnapproved) {
				t.Fatal("the old custom destination remained approved after reset")
			}
		})
	}
}

func TestServiceInstallRejectsInvalidDestinationBeforeReplacingAJob(t *testing.T) {
	f := useFake(t)
	f.respond("print", "services = {}", nil)
	t.Setenv("BASETEN_SWITCH_LAUNCHD", "")
	t.Setenv("BASETEN_SWITCH_ADMIN_ADDR", "")
	envPath := filepath.Join(t.TempDir(), "env")
	t.Setenv("BASETEN_SWITCH_ENV_FILE", envPath)
	if err := os.WriteFile(envPath, []byte("BASETEN_BASE_URL=https://saved.example.invalid\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	servicePath := plistPathFor(launchd.RouterLabel)
	lc := &lifecycleConfig{path: filepath.Join(t.TempDir(), "gateway.yaml")}
	original := launchd.RenderPlist(routerJob(lc, "/example/bin/baseten-switch"))
	if err := os.WriteFile(servicePath, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"", "https://user@models.example.invalid", "https://models.example.invalid?option=fixture", "https://models.example.invalid/#fixture"} {
		t.Setenv("BASETEN_BASE_URL", value)
		var rc int
		out := captureStderr(t, func() { rc = cmdUpInstall(lc) })
		if rc != 1 || !strings.Contains(out, "BASETEN_BASE_URL") || strings.Contains(out, "example.invalid") {
			t.Fatal("service install did not decline the destination with a setting-name-only diagnostic")
		}
	}
	if len(f.callsFor("bootout")) != 0 || len(f.callsFor("bootstrap")) != 0 {
		t.Fatal("service install changed running jobs")
	}
	b, err := os.ReadFile(servicePath)
	if err != nil || string(b) != original {
		t.Fatal("service install changed the existing definition")
	}
}

func TestServiceReinstallRefusesUntrustedExistingSettings(t *testing.T) {
	for _, tc := range []string{"symlink", "writable", "public settings", "other configuration", "owner-only without approval"} {
		t.Run(tc, func(t *testing.T) {
			f := useFake(t)
			f.respond("print", "services = {}", nil)
			t.Setenv("BASETEN_SWITCH_LAUNCHD", "")
			t.Setenv("BASETEN_SWITCH_ADMIN_ADDR", "")
			for _, name := range gateway.ServiceDestinationNames() {
				t.Setenv(name, "")
				if err := os.Unsetenv(name); err != nil {
					t.Fatal(err)
				}
			}
			lc := &lifecycleConfig{path: filepath.Join(t.TempDir(), "gateway.yaml")}
			previous := routerJob(lc, "/example/bin/baseten-switch")
			previous.Env["BASETEN_BASE_URL"] = "https://models.example.invalid"
			if tc == "other configuration" {
				previous.Env["BASETEN_SWITCH_CONFIG_PATH"] = filepath.Join(t.TempDir(), "other.yaml")
			}
			path := plistPathFor(launchd.RouterLabel)
			target := path
			if tc == "symlink" {
				target = filepath.Join(t.TempDir(), "router.plist")
				if err := os.Symlink(target, path); err != nil {
					t.Fatal(err)
				}
			}
			original := launchd.RenderPlist(previous)
			if err := os.WriteFile(target, []byte(original), 0o600); err != nil {
				t.Fatal(err)
			}
			if tc == "writable" || tc == "public settings" {
				mode := os.FileMode(0o644)
				if tc == "writable" {
					mode = 0o660
				}
				if err := os.Chmod(target, mode); err != nil {
					t.Fatal(err)
				}
			}
			var rc int
			out := captureStderr(t, func() { rc = cmdUpInstall(lc) })
			if rc != 1 || !strings.Contains(out, "service") || strings.Contains(out, "models.example.invalid") ||
				len(f.callsFor("bootout")) != 0 || len(f.callsFor("bootstrap")) != 0 {
				t.Fatal("ambiguous service settings were not declined before changing running jobs")
			}
			after, err := os.ReadFile(path)
			if err != nil || string(after) != original {
				t.Fatal("declined reinstall modified the service definition")
			}
		})
	}
}

func TestGatewayStartDeclinesSavedDestinationBeforeAnyProviderRequest(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		calls.Add(1)
	}))
	defer upstream.Close()
	dir := t.TempDir()
	envPath := filepath.Join(dir, "env")
	t.Setenv("BASETEN_SWITCH_ENV_FILE", envPath)
	t.Setenv("BASETEN_SWITCH_CONFIG_PATH", filepath.Join(dir, "gateway.yaml"))
	t.Setenv("BASETEN_SWITCH_AUTH_FILE", filepath.Join(dir, "auth.json"))
	t.Setenv("BASETEN_SWITCH_AUTH_NO_KEYRING", "1")
	t.Setenv("BASETEN_BASE_URL", "")
	if err := os.WriteFile(envPath, []byte("BASETEN_BASE_URL="+upstream.URL+"\nBASETEN_SWITCH_API_KEY_FALLBACK=1\nBASETEN_API_KEY=fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	previousSpawn := spawnDetached
	t.Cleanup(func() { spawnDetached = previousSpawn })
	spawnDetached = func(string, []string, map[string]string) (int, error) {
		t.Fatal("daemon launched before validating saved settings")
		return 0, errors.New("unexpected daemon start")
	}
	for _, args := range [][]string{{"--port", "0"}, {"--port", "0", "--foreground"}} {
		var rc int
		out := captureStderr(t, func() { rc = cmdGatewayStart(args) })
		if rc != 1 || !strings.Contains(out, "BASETEN_BASE_URL") || strings.Contains(out, upstream.URL) {
			t.Fatal("gateway start did not return the setting-name-only failure")
		}
	}
	if calls.Load() != 0 {
		t.Fatal("unconfirmed destination received an outbound request")
	}
}
