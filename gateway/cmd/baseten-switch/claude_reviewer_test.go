package main

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"github.com/basetenlabs/baseten-switch/gateway/internal/config"
)

func TestClaudeReviewerOptInsAreIndependent(t *testing.T) {
	env := newSubagentTestEnv(t, false)
	desktopSuccess(t, "setup")
	desktopSuccess(t, "models", "add", config.ClaudeAutoModeReviewerPreset)
	a, err := newClaudeAdapterFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	writeSettingsFile(t, a, `{"env":{"ANTHROPIC_BASE_URL":"http://127.0.0.1:8081","CLAUDE_CODE_AUTO_MODE_MODEL":"claude-custom","CLAUDE_CODE_AUTO_MODE_SERVER":"0","OTHER":"keep"},"permissions":{"allow":[]}}`)

	code := func(verb string) mutationResult {
		t.Helper()
		var out bytes.Buffer
		rc := a.reviewer([]string{verb, "--json"}, &out)
		var receipt mutationResult
		if rc != 0 || json.Unmarshal(out.Bytes(), &receipt) != nil || !receipt.OK || !receipt.Applied {
			t.Fatalf("reviewer %s: status %d, receipt %s", verb, rc, out.Bytes())
		}
		return receipt
	}
	assertChoices := func(codeOn, desktopOn bool) {
		t.Helper()
		file, err := config.Load(env.cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		codeStatus, err := a.reviewerStatus()
		if err != nil || codeStatus.SettingsPending {
			t.Fatalf("pending Code settings: %+v, %v", codeStatus, err)
		}
		preset := config.ClaudeAutoModeReviewerPreset
		if (file.Clients[0].AutoModeClassifierModel == preset) != codeOn ||
			(codeStatus.Model == preset) != codeOn || codeStatus.ServerReview != codeOn ||
			file.Clients[0].AutoModeServerReview != codeOn ||
			(desktopConfigClient(file).AutoModeClassifierModel == preset) != desktopOn {
			t.Fatalf("expected Code on=%v and Desktop on=%v", codeOn, desktopOn)
		}
		want, server := "claude-custom", "0"
		if codeOn {
			want, server = preset, "1"
		}
		if got, _ := envValue(t, env.settings, claudeReviewerEnvKey); got != want {
			t.Fatalf("Code selector %q, want %q", got, want)
		}
		if got, _ := envValue(t, env.settings, "CLAUDE_CODE_AUTO_MODE_SERVER"); got != server {
			t.Fatalf("Code server checks %q, want %q", got, server)
		}
	}
	assertChoices(false, false)
	code("on")
	assertChoices(true, false)
	desktopSuccess(t, "reviewer", "on")
	assertChoices(true, true)
	code("off")
	assertChoices(false, true)
	desktopSuccess(t, "reviewer", "off")
	assertChoices(false, false)
	if value, _ := envValue(t, env.settings, "OTHER"); value != "keep" {
		t.Fatal("unrelated settings were changed")
	}
}

func TestClaudeReviewerOptOutPreservesConcurrentUserEdit(t *testing.T) {
	env := newSubagentTestEnv(t, false)
	a, err := newClaudeAdapterFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if rc := a.reviewer([]string{"on", "--json"}, &out); rc != 0 {
		t.Fatalf("reviewer on: %d %s", rc, out.Bytes())
	}
	data := bytes.Replace(fileBytes(t, env.settings), []byte(config.ClaudeAutoModeReviewerPreset), []byte("claude-new-custom"), 1)
	if err := os.WriteFile(env.settings, data, 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if rc := a.reviewer([]string{"off", "--json"}, &out); rc != 0 {
		t.Fatalf("reviewer off: %d %s", rc, out.Bytes())
	}
	if got, _ := envValue(t, env.settings, claudeReviewerEnvKey); got != "claude-new-custom" {
		t.Fatalf("opt-out overwrote user's new reviewer %q", got)
	}
	if _, ok := envValue(t, env.settings, "CLAUDE_CODE_AUTO_MODE_SERVER"); ok {
		t.Fatal("opt-out retained server checks")
	}
}

func TestClaudeReviewerResyncAndDisconnect(t *testing.T) {
	env := newSubagentTestEnv(t, false)
	a, err := newClaudeAdapterFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	writeSettingsFile(t, a, `{"env":{"CLAUDE_CODE_AUTO_MODE_MODEL":"prior"}}`)
	if a.on() != 0 {
		t.Fatal("Claude connection failed")
	}
	if _, ok := envValue(t, env.settings, "CLAUDE_CODE_AUTO_MODE_SERVER"); ok {
		t.Fatal("connecting without opting in changed server checks")
	}
	var out bytes.Buffer
	if rc := a.reviewer([]string{"on", "--json"}, &out); rc != 0 {
		t.Fatalf("reviewer on: %d %s", rc, out.Bytes())
	}
	// If the server setting disappears after opting in, retry must restore it.
	root := readTree(t, env.settings)
	delete(root["env"].(map[string]any), "CLAUDE_CODE_AUTO_MODE_SERVER")
	raw, err := json.Marshal(root)
	if err != nil {
		t.Fatal(err)
	}
	writeSettingsFile(t, a, string(raw))
	if status, err := a.reviewerStatus(); err != nil || !status.SettingsPending {
		t.Fatalf("expected pending settings: %+v, %v", status, err)
	}
	out.Reset()
	if rc := a.reviewer([]string{"on", "--json"}, &out); rc != 0 {
		t.Fatalf("reviewer retry: %d %s", rc, out.Bytes())
	}
	if server, _ := envValue(t, env.settings, "CLAUDE_CODE_AUTO_MODE_SERVER"); server != "1" {
		t.Fatal("retry did not enable server checks")
	}
	if a.off() != 0 {
		t.Fatal("Claude disconnect failed")
	}
	if _, ok := envValue(t, env.settings, "CLAUDE_CODE_AUTO_MODE_SERVER"); ok {
		t.Fatal("disconnect retained server checks")
	}
	if got, _ := envValue(t, env.settings, claudeReviewerEnvKey); got != "prior" {
		t.Fatalf("disconnect changed prior reviewer %q", got)
	}
}

func TestClaudeReviewerFailedOptInLeavesSettingsAndConfigAlone(t *testing.T) {
	for _, tc := range []struct {
		name      string
		routing   bool
		wantError string
	}{
		{"non-string server setting", true, "reviewer_settings_conflict"},
		{"routing off", false, "reviewer_claude_unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newSubagentTestEnv(t, false)
			a, err := newClaudeAdapterFromEnv()
			if err != nil {
				t.Fatal(err)
			}
			if !tc.routing {
				if err := config.SetGlobalRoutingEnabled(env.cfgPath, false); err != nil {
					t.Fatal(err)
				}
			} else {
				writeSettingsFile(t, a, `{"env":{"ANTHROPIC_BASE_URL":"http://127.0.0.1:8081","CLAUDE_CODE_AUTO_MODE_SERVER":false}}`)
			}
			settings, cfg := fileBytes(t, env.settings), fileBytes(t, env.cfgPath)
			var out bytes.Buffer
			var receipt mutationResult
			if rc := a.reviewer([]string{"on", "--json"}, &out); rc == 0 || json.Unmarshal(out.Bytes(), &receipt) != nil || receipt.Error == nil || receipt.Error.Code != tc.wantError {
				t.Fatalf("reviewer on: status %d, receipt %s", rc, out.Bytes())
			}
			if !bytes.Equal(settings, fileBytes(t, env.settings)) || !bytes.Equal(cfg, fileBytes(t, env.cfgPath)) {
				t.Fatal("failed opt-in changed settings or routes")
			}
		})
	}
}

func TestClaudeReviewerStandaloneNeedsFreshOptIn(t *testing.T) {
	env := newSubagentTestEnv(t, false)
	a, err := newClaudeAdapterFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	// A standalone reviewer install with a completed pre-server operation.
	const preset = config.ClaudeAutoModeReviewerPreset
	opts := mutationOptions{JSON: true, OperationID: "standalone-opt-in", hasOperationID: true}
	var out bytes.Buffer
	if rc := a.runClaudeJournaledMutationLocked(opts, &out, journaledMutationSpec{
		Operation: "set_claude_code_reviewer", Client: "claude-code", Key: "auto_mode_classifier_model", RequestedTarget: preset,
		Apply: func(path string) error {
			return config.SetClientScalars(path, a.clientName, map[string]string{"auto_mode_classifier_model": preset})
		},
	}); rc != 0 {
		t.Fatalf("standalone setup: %d %s", rc, out.Bytes())
	}
	writeSettingsFile(t, a, `{"env":{"ANTHROPIC_BASE_URL":"http://127.0.0.1:8081","CLAUDE_CODE_AUTO_MODE_MODEL":"`+preset+`"}}`)
	_, snap, err := readClaudeSettings(env.settings)
	if err != nil {
		t.Fatal(err)
	}
	settings := snap.Data
	bak := &claudeBackup{
		ConfigPath: a.settingsPath, Existed: true, EnvExisted: true, WrittenHash: sha256Hex(settings),
		Missing: []string{claudeReviewerEnvKey}, WrittenValues: map[string]string{claudeReviewerEnvKey: preset},
	}
	recordClaudeBackupFile(bak, snap)
	if err := saveClaudeBackup(a.backupPath, bak); err != nil {
		t.Fatal(err)
	}
	if status, err := a.reviewerStatus(); err != nil || status.Model != preset || status.ServerReview || status.SettingsPending {
		t.Fatalf("standalone install no longer in sync: %+v, %v", status, err)
	}
	out.Reset()
	if rc := a.reviewer([]string{"on", "--json", "--operation-id", opts.OperationID}, &out); rc == 0 || !bytes.Equal(settings, fileBytes(t, env.settings)) {
		t.Fatal("accepted old reviewer receipt as a server opt-in")
	}
	out.Reset()
	if rc := a.reviewer([]string{"on", "--json"}, &out); rc != 0 {
		t.Fatalf("fresh opt-in: %d %s", rc, out.Bytes())
	}
	if status, err := a.reviewerStatus(); err != nil || !status.ServerReview || status.SettingsPending {
		t.Fatalf("missing server opt-in after explicit request: %+v, %v", status, err)
	}
}
