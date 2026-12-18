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
	writeSettingsFile(t, a, `{"env":{"ANTHROPIC_BASE_URL":"http://127.0.0.1:8081","CLAUDE_CODE_AUTO_MODE_MODEL":"claude-custom","OTHER":"keep"},"permissions":{"allow":[]}}`)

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
			(codeStatus.Model == preset) != codeOn ||
			(desktopConfigClient(file).AutoModeClassifierModel == preset) != desktopOn {
			t.Fatalf("expected Code on=%v and Desktop on=%v", codeOn, desktopOn)
		}
		want := "claude-custom"
		if codeOn {
			want = preset
		}
		if got, _ := envValue(t, env.settings, claudeReviewerEnvKey); got != want {
			t.Fatalf("Code selector %q, want %q", got, want)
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
}
