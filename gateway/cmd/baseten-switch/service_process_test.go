package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/basetenlabs/baseten-switch/gateway/internal/auth"
	"github.com/basetenlabs/baseten-switch/gateway/internal/launchd"
)

func TestServiceProcessInList(t *testing.T) {
	const header = "PID\tStatus\tLabel\n"
	for _, tc := range []struct {
		name, output string
		terminal     bool
		want         bool
	}{
		{"direct job", header + "48 0 example.router\n", false, true},
		{"router through a wrapper", header + "23 0 co.baseten.switch.router\n", false, true},
		{"other background service", header + "23 0 example.worker\n", false, true},
		{"app launches CLI", header + "23 0 application.example.1\n", false, false},
		{"app label on a wrapper", header + "37 0 application.example.2\n", false, true},
		{"interactive shell", header + "23 0 example.terminal\n", true, false},
		{"orphaned unattended process", header + "- 0 co.baseten.switch.router\n", false, true},
		{"unknown format", "unexpected\n", true, true},
		{"incomplete row", header + "48 0\n", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parents := map[int]int{48: 37, 37: 23, 23: 1}
			got := serviceProcessInList(tc.output, 48, tc.terminal,
				func(pid int) (int, error) { return parents[pid], nil },
				func(pid int) bool { return pid == 23 },
			)
			if got != tc.want {
				t.Fatalf("requires approval = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestManagedRouterCatalogDestination(t *testing.T) {
	const configEnv = "SWITCH_TEST_SERVICE_CONFIG"
	if path := os.Getenv(configEnv); path != "" {
		t.Setenv("BASETEN_SWITCH_CONFIG_PATH", path)
		job := routerJob(&lifecycleConfig{path: path}, "/example/bin/baseten-switch")
		job.Env["BASETEN_BASE_URL"] = os.Getenv("BASETEN_BASE_URL")
		if err := os.WriteFile(plistPathFor(launchd.RouterLabel), []byte(launchd.RenderPlist(job)), 0o600); err != nil {
			t.Fatal(err)
		}
		mode := os.Getenv("SWITCH_TEST_SERVICE_MODE")
		wantError := errRouterUnapproved.Error()
		switch mode {
		case "forward proxy":
			// A previously approved HTTP destination now has a different network path.
			if err := writeRouterApproval(path, routerSettingsDigest(routerServiceEnvironment(os.Getenv))); err != nil {
				t.Fatal(err)
			}
			wantError = "direct HTTP connection"
		case "confirmed":
			if _, err := prepareRouterServiceSettings(&lifecycleConfig{path: path}); err != nil {
				t.Fatal(err)
			}
		}
		isServiceProcess = func() bool { return true }
		var rc int
		output := captureStderr(t, func() { rc = cmdGatewayStart([]string{"--foreground", "--port", "0"}) })
		if rc != 1 || !strings.Contains(output, wantError) {
			t.Fatalf("unexpected service start result %d: %s", rc, output)
		}
		return
	}

	for _, mode := range []string{"unconfirmed", "confirmed", "forward proxy"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != http.MethodGet || r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Api-Key service-fixture" {
					t.Error("unexpected catalog request or credential")
				}
				w.WriteHeader(http.StatusOK)
				cancel()
			}))
			defer server.Close()

			dir := t.TempDir()
			path := filepath.Join(dir, "gateway.yaml")
			config := `global:
  routing_enabled: false
  telemetry_enabled: false
clients:
  - name: example
    enabled: true
    bind_addr: 127.0.0.1:0
    protocol_shape: anthropic
    default_model: example/model
`
			if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := auth.SaveSavedAPIKey(path, "service-fixture"); err != nil {
				t.Fatal(err)
			}
			destination, httpProxy := server.URL, "http://127.0.0.1:0"
			if mode == "forward proxy" {
				destination, httpProxy = "http://models.example.invalid", server.URL
			}
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestManagedRouterCatalogDestination$")
			cmd.Env = []string{
				configEnv + "=" + path,
				"SWITCH_TEST_SERVICE_MODE=" + mode,
				"BASETEN_BASE_URL=" + destination,
				"BASETEN_SWITCH_ADMIN_ADDR=127.0.0.1:0",
				"HOME=" + dir, "TMPDIR=" + dir,
				"HTTPS_PROXY=http://127.0.0.1:0", "HTTP_PROXY=" + httpProxy,
			}
			output, err := cmd.CombinedOutput()
			if mode == "confirmed" {
				if calls.Load() != 1 || ctx.Err() != context.Canceled {
					t.Fatalf("confirmed startup made %d catalog requests: %s", calls.Load(), output)
				}
			} else if calls.Load() != 0 || err != nil {
				t.Fatalf("unconfirmed startup made %d requests: %v\n%s", calls.Load(), err, output)
			}
		})
	}
}
