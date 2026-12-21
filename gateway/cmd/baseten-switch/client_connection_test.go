package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/basetenlabs/baseten-switch/gateway/internal/config"
)

func connectionCommand(t *testing.T, client, state, failure string, args ...string) clientConnection {
	t.Helper()
	var output string
	var rc int
	warnings := captureStderr(t, func() {
		output, rc = captureStdout(t, func() int {
			return dispatch(append([]string{client, "connection"}, args...))
		})
	})
	var got clientConnection
	if warnings != "" || json.Unmarshal([]byte(output), &got) != nil ||
		strings.Contains(output, "example.invalid") || strings.Contains(output, os.Getenv("BASETEN_SWITCH_CONFIG_PATH")) ||
		(rc == 0) != (failure == "") || got.State != state || got.Error != failure || (rc == 0 && got.Revision == "") {
		t.Fatalf("%s connection %v: exit %d, stdout=%q stderr=%q", client, args, rc, output, warnings)
	}
	return got
}

func TestClientConnectionClaude(t *testing.T) {
	env := newSubagentTestEnv(t, true)
	original := fileBytes(t, env.cfgPath)
	if err := os.Remove(env.settings); err != nil {
		t.Fatal(err)
	}
	off := connectionCommand(t, "claude", "disconnected", "", "status")
	if !off.Enabled {
		t.Fatal("an enabled listener must not be confused with a connected client")
	}
	connectionCommand(t, "claude", "unavailable", "invalid_request", "connect")
	if _, err := os.Stat(env.settings); !os.IsNotExist(err) {
		t.Fatal("read or invalid request created settings")
	}
	on := connectionCommand(t, "claude", "connected", "", "connect", "--revision", off.Revision)
	if _, ok := envValue(t, env.settings, claudeReviewerEnvKey); ok {
		t.Fatal("connecting opted into review")
	}
	if value, _ := envValue(t, env.settings, claudeManagedEnvKey); value != "http://127.0.0.1:8081" {
		t.Fatal("wrong door")
	}
	connectionCommand(t, "claude", "disconnected", "", "disconnect", "--revision", on.Revision)
	if _, err := os.Stat(env.settings); !os.IsNotExist(err) {
		t.Fatal("disconnect did not restore absent settings")
	}
	if !bytes.Equal(fileBytes(t, env.cfgPath), original) {
		t.Fatal("connecting changed routing or reviewer preferences")
	}
}

func TestClientConnectionPickerTimeoutAndRecovery(t *testing.T) {
	env := newSubagentTestEnv(t, false)
	if err := os.Remove(env.settings); err != nil {
		t.Fatal(err)
	}
	if err := config.SetClientModelPicker(env.cfgPath, "claude-code", &config.ModelPicker{
		Enabled: true, Models: []config.ModelPickerModel{{Alias: "claude-baseten-glm-5-2"}},
	}); err != nil {
		t.Fatal(err)
	}
	original := fileBytes(t, env.cfgPath)
	stubPickerVersion(t, "2.1.243")
	working := claudePickerCommand
	claudePickerVersionTimeout = 10 * time.Millisecond
	attempts := 0
	claudePickerCommand = func(ctx context.Context, _ string, _ ...string) ([]byte, error) {
		attempts++
		<-ctx.Done()
		return nil, ctx.Err()
	}
	off := connectionCommand(t, "claude", "disconnected", "", "status")
	on := connectionCommand(t, "claude", "connected", "", "connect", "--revision", off.Revision)
	if on.PickerIssue != "claude_version_timeout" || attempts != 2 {
		t.Fatalf("expected a connected client with a picker timeout after two probes, got %q in %d", on.PickerIssue, attempts)
	}
	connected := fileBytes(t, env.settings)
	if bytes.Contains(connected, []byte("\"modelPicker\"")) {
		t.Fatal("timeout wrote picker settings")
	}
	a, err := newClaudeAdapterFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	rc := a.picker([]string{"sync", "--json", "--operation-id", "retry-picker"}, &out)
	var result mutationResult
	if rc != 1 || json.Unmarshal(out.Bytes(), &result) != nil || result.Applied ||
		result.Error == nil || result.Error.Code != "settings_sync_failed" ||
		result.Error.PickerIssue != "claude_version_timeout" || attempts != 4 {
		t.Fatal("retry did not report the exhausted version check")
	}
	if !bytes.Equal(connected, fileBytes(t, env.settings)) {
		t.Fatal("failed retry changed Claude settings")
	}
	claudePickerCommand = working
	out.Reset()
	if a.picker([]string{"sync", "--json", "--operation-id", "retry-after-recovery"}, &out) != 0 {
		t.Fatal("sync after recovery failed")
	}
	status, err := a.currentPickerStatus()
	if err != nil || status.UserFileSync != "synced" || status.InstalledRows != 1 {
		t.Fatal("recovery did not install exactly one configured row")
	}
	if !bytes.Equal(original, fileBytes(t, env.cfgPath)) {
		t.Fatal("sync changed the gateway configuration")
	}
}

func TestClientConnectionClaudeReplace(t *testing.T) {
	env := newSubagentTestEnv(t, true)
	existing := []byte(`{"env":{"ANTHROPIC_BASE_URL":"https://old.example.invalid","ENABLE_TOOL_SEARCH":"false","CLAUDE_CODE_AUTO_MODE_MODEL":"custom"},"other":42}`)
	if err := os.WriteFile(env.settings, existing, 0o600); err != nil {
		t.Fatal(err)
	}
	status := connectionCommand(t, "claude", "conflict", "", "status")
	connectionCommand(t, "claude", "conflict", "conflict", "connect", "--revision", status.Revision)
	if !bytes.Equal(fileBytes(t, env.settings), existing) {
		t.Fatal("silently replaced another gateway")
	}
	updated := bytes.Replace(existing, []byte("old."), []byte("new."), 1)
	if err := os.WriteFile(env.settings, updated, 0o600); err != nil {
		t.Fatal(err)
	}
	connectionCommand(t, "claude", "conflict", "stale", "replace", "--revision", status.Revision)
	if !bytes.Equal(fileBytes(t, env.settings), updated) {
		t.Fatal("overwrote an edit made during confirmation")
	}
	reviewed := connectionCommand(t, "claude", "conflict", "", "status")
	connected := connectionCommand(t, "claude", "connected", "", "replace", "--revision", reviewed.Revision)
	if value, _ := envValue(t, env.settings, claudeReviewerEnvKey); value != "custom" {
		t.Fatal("overwrote existing reviewer")
	}
	connectionCommand(t, "claude", "conflict", "", "disconnect", "--revision", connected.Revision)
	if base, _ := envValue(t, env.settings, claudeManagedEnvKey); base != "https://new.example.invalid" {
		t.Fatal("did not restore previous gateway")
	}
	if tool, _ := envValue(t, env.settings, claudeToolSearchEnvKey); tool != "false" {
		t.Fatal("did not restore tool search")
	}
}

func TestClientConnectionClaudeMalformed(t *testing.T) {
	env := newSubagentTestEnv(t, true)
	for _, contents := range []string{`null`, `{} trailing`, `{"env":1}`, `{"env":{"ANTHROPIC_BASE_URL":true}}`} {
		if err := os.WriteFile(env.settings, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
		connectionCommand(t, "claude", "unavailable", "unavailable", "status")
		connectionCommand(t, "claude", "unavailable", "unavailable", "connect", "--revision", "old")
		if string(fileBytes(t, env.settings)) != contents {
			t.Fatal("overwrote malformed settings")
		}
	}
}

func parkedCodexConnection(t *testing.T) *codexAdapter {
	t.Helper()
	a, _ := testCodexAdapter(t)
	writeParkedGatewayYAML(t, a)
	t.Setenv("BASETEN_SWITCH_CONFIG_PATH", a.configPath)
	t.Setenv("BASETEN_SWITCH_BACKUP_DIR", filepath.Dir(filepath.Dir(a.backupPath)))
	t.Setenv("BASETEN_SWITCH_CODEX_HOME", filepath.Dir(a.overlayPath))
	t.Setenv("BASETEN_SWITCH_ENV_FILE", a.envFilePath)
	return a
}

func TestClientConnectionModelChoiceLeavesCodexParked(t *testing.T) {
	a := parkedCodexConnection(t)
	original := connectionCommand(t, "codex", "disconnected", "", "status")
	var output bytes.Buffer
	if rc := a.route([]string{"example/model", "--json", "--operation-id", "choose-before-setup"}, &output); rc != 0 {
		t.Fatalf("could not save the model before setting up a profile: %d", rc)
	}
	if !bytes.Contains(fileBytes(t, a.configPath), []byte("example/model")) || loadCodexEnabled(t, a.configPath) {
		t.Fatal("expected a saved model without enabling the Codex listener")
	}
	connectionCommand(t, "codex", "disconnected", "stale", "connect", "--revision", original.Revision, "--enable-client")
	if _, err := os.Stat(a.overlayPath); !os.IsNotExist(err) {
		t.Fatal("choosing a model or using an outdated confirmation created a profile")
	}
}

func TestClientConnectionCodex(t *testing.T) {
	a := parkedCodexConnection(t)
	if err := os.MkdirAll(filepath.Dir(a.overlayPath), 0o700); err != nil {
		t.Fatal(err)
	}
	defaults := filepath.Join(filepath.Dir(a.overlayPath), "config.toml")
	original := []byte("model = \"original\"\n")
	if err := os.WriteFile(defaults, original, 0o600); err != nil {
		t.Fatal(err)
	}
	off := connectionCommand(t, "codex", "disconnected", "", "status")
	if off.Enabled {
		t.Fatal("parked client was shown as enabled")
	}
	connectionCommand(t, "codex", "disconnected", "disabled", "connect", "--revision", off.Revision)
	if _, err := os.Stat(a.overlayPath); !os.IsNotExist(err) || loadCodexEnabled(t, a.configPath) {
		t.Fatal("installed or enabled before consent")
	}
	on := connectionCommand(t, "codex", "connected", "", "connect", "--revision", off.Revision, "--enable-client")
	if !on.Enabled || !loadCodexEnabled(t, a.configPath) || !bytes.Equal(fileBytes(t, a.overlayPath), a.desiredOverlay()) {
		t.Fatal("profile was not installed and enabled")
	}
	if !bytes.Equal(fileBytes(t, defaults), original) {
		t.Fatal("changed Codex defaults")
	}
	removed := connectionCommand(t, "codex", "disconnected", "", "disconnect", "--revision", on.Revision)
	if _, err := os.Stat(a.overlayPath); !os.IsNotExist(err) || !removed.Enabled || !bytes.Equal(fileBytes(t, defaults), original) {
		t.Fatal("disconnect should remove only the profile")
	}
	connectionCommand(t, "codex", "connected", "", "connect", "--revision", removed.Revision)
}

func TestClientConnectionCodexConflict(t *testing.T) {
	a := parkedCodexConnection(t)
	off := connectionCommand(t, "codex", "disconnected", "", "status")
	writeOverlayFile(t, a, codexTestForeignOverlay)
	connectionCommand(t, "codex", "conflict", "stale", "connect", "--revision", off.Revision, "--enable-client")
	for _, existing := range []string{codexTestForeignOverlay, string(a.desiredOverlay()) + "# personal edits\n"} {
		writeOverlayFile(t, a, existing)
		conflict := connectionCommand(t, "codex", "conflict", "", "status")
		connectionCommand(t, "codex", "conflict", "conflict", "connect", "--revision", conflict.Revision, "--enable-client")
		connectionCommand(t, "codex", "conflict", "conflict", "disconnect", "--revision", conflict.Revision)
		connectionCommand(t, "codex", "unavailable", "invalid_request", "replace", "--revision", conflict.Revision)
		if string(fileBytes(t, a.overlayPath)) != existing || loadCodexEnabled(t, a.configPath) {
			t.Fatal("existing profile or gateway changed")
		}
	}
}

func TestClientConnectionCodexChangedConfig(t *testing.T) {
	a := parkedCodexConnection(t)
	writeOverlayFile(t, a, string(a.desiredOverlay()))
	status := connectionCommand(t, "codex", "connected", "", "status")
	if status.Enabled {
		t.Fatal("profile must not implicitly unpark a client")
	}
	if err := os.WriteFile(a.configPath, []byte(codexParkedGatewayYAML+"# changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	connectionCommand(t, "codex", "connected", "stale", "connect", "--revision", status.Revision, "--enable-client")
	if loadCodexEnabled(t, a.configPath) {
		t.Fatal("accepted consent for a stale config")
	}
	latest := connectionCommand(t, "codex", "connected", "", "status")
	connectionCommand(t, "codex", "connected", "", "connect", "--revision", latest.Revision, "--enable-client")
	if !loadCodexEnabled(t, a.configPath) {
		t.Fatal("did not enable a parked client with an existing managed profile")
	}
}

func TestClientConnectionClaudeKeepsGatewayIfBackupIsStale(t *testing.T) {
	env := newSubagentTestEnv(t, true)
	if err := os.Remove(env.settings); err != nil {
		t.Fatal(err)
	}
	off := connectionCommand(t, "claude", "disconnected", "", "status")
	connectionCommand(t, "claude", "connected", "", "connect", "--revision", off.Revision)
	backup := claudeBackupPath(env.backupDir, env.settings)
	receipt := fileBytes(t, backup)
	external := []byte(`{"env":{"ANTHROPIC_BASE_URL":"https://other.example.invalid"}}`)
	if err := os.WriteFile(env.settings, external, 0o600); err != nil {
		t.Fatal(err)
	}
	other := connectionCommand(t, "claude", "conflict", "", "status")
	connectionCommand(t, "claude", "conflict", "update_failed", "replace", "--revision", other.Revision)
	if !bytes.Equal(fileBytes(t, env.settings), external) || !bytes.Equal(fileBytes(t, backup), receipt) {
		t.Fatal("replaced a gateway that could not be restored")
	}
}

func TestClientConnectionCodexWithoutHome(t *testing.T) {
	a := parkedCodexConnection(t)
	home := filepath.Dir(a.overlayPath)
	off := connectionCommand(t, "codex", "disconnected", "", "status")
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatal("checking status created the directory")
	}
	on := connectionCommand(t, "codex", "connected", "", "connect", "--revision", off.Revision, "--enable-client")
	if !bytes.Equal(fileBytes(t, a.overlayPath), a.desiredOverlay()) {
		t.Fatal("did not create the profile")
	}
	connectionCommand(t, "codex", "disconnected", "", "disconnect", "--revision", on.Revision)
	if files, err := os.ReadDir(home); err != nil || len(files) != 0 {
		t.Fatal("disconnect left unexpected files in Codex home")
	}
	if _, err := os.Stat(a.backupPath); !os.IsNotExist(err) {
		t.Fatal("disconnect left a stale profile backup")
	}
}
