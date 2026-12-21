package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"slices"

	"github.com/basetenlabs/baseten-switch/gateway/internal/config"
	"github.com/basetenlabs/baseten-switch/gateway/internal/safefile"
)

const (
	claudeReviewerEnvKey       = "CLAUDE_CODE_AUTO_MODE_MODEL"
	claudeReviewerServerEnvKey = "CLAUDE_CODE_AUTO_MODE_SERVER"
)

// Claude Code can change models during a session. The gateway checks the
// resolved route per request. Older clients still use the standalone model.
var claudeReviewerEnv = [...]struct{ key, value string }{
	{claudeReviewerEnvKey, config.ClaudeAutoModeReviewerPreset},
	{claudeReviewerServerEnvKey, "1"},
}

type claudeCodeReviewerStatus struct {
	Model           string `json:"model"`
	ServerReview    bool   `json:"server_review"`
	Connected       bool   `json:"connected"`
	RoutingEnabled  bool   `json:"routing_enabled"`
	SettingsPending bool   `json:"settings_pending"`
}

func (a *claudeAdapter) reviewerStatus() (claudeCodeReviewerStatus, error) {
	var status claudeCodeReviewerStatus
	f, err := config.Load(a.configPath)
	if err != nil {
		return status, err
	}
	if a.clientName != "claude-code" {
		return status, nil
	}
	for _, c := range f.Clients {
		if c.Name == a.clientName {
			status.Model = c.AutoModeClassifierModel
			status.ServerReview = c.AutoModeServerReview
			status.Connected = c.Enabled
			break
		}
	}
	status.RoutingEnabled = f.Global.RoutingEnabled == nil || *f.Global.RoutingEnabled
	root, _, err := readClaudeSettings(a.settingsPath)
	if err != nil {
		return status, err
	}
	env, err := settingsEnv(root)
	if err != nil {
		return status, err
	}
	url, _ := envString(env, claudeManagedEnvKey)
	status.Connected = status.Connected && url == a.desiredURL()
	bak, err := loadClaudeBackup(a.backupPath)
	if err != nil {
		return status, err
	}
	for _, setting := range claudeReviewerEnv {
		current, ok := envString(env, setting.key)
		written, owned := backupWrittenValue(bak, setting.key)
		switch status.Model {
		case config.ClaudeAutoModeReviewerPreset:
			if setting.key == claudeReviewerServerEnvKey && !status.ServerReview {
				continue
			}
			status.SettingsPending = !owned || written != setting.value || current != setting.value
		case "":
			status.SettingsPending = owned && ok && current == written
		}
		if status.SettingsPending {
			break
		}
	}
	return status, nil
}

func (a *claudeAdapter) reviewer(args []string, out io.Writer) int {
	opts, positional, err := parseMutationOptions(args)
	if err != nil || len(positional) != 1 {
		fmt.Fprintln(a.out, "usage: baseten-switch claude reviewer on|off|status [--json]")
		return 2
	}
	verb := positional[0]
	if verb == "status" {
		status, err := a.reviewerStatus()
		if err != nil {
			fmt.Fprintln(a.out, "could not read Claude Code reviewer settings")
			return 1
		}
		_ = json.NewEncoder(out).Encode(status)
		return 0
	}
	if verb != "on" && verb != "off" {
		fmt.Fprintln(a.out, "usage: baseten-switch claude reviewer on|off|status [--json]")
		return 2
	}
	enabled := verb == "on"
	model, target := "", "off"
	if enabled {
		model, target = config.ClaudeAutoModeReviewerPreset, config.ClaudeAutoModeReviewerPreset
	}
	spec := journaledMutationSpec{
		Operation: "set_claude_code_reviewer", Surface: mutationSurfaceClaude, Client: "claude-code",
		Key: "auto_mode_classifier_model", RequestedTarget: target,
		Apply: func(path string) error {
			return config.SetClientAutoModeReviewer(path, a.clientName, model, enabled)
		},
	}
	output := out
	if !opts.JSON {
		output = a.out
	}
	result := mutationResultForSpec(spec, opts.OperationID, a.configPath, "")
	settingsLock, err := a.acquireSettingsMutationLock()
	if err != nil {
		return failMutation(opts, output, result, "reviewer_settings_conflict", err.Error(), true, 1)
	}
	defer settingsLock.close()
	configLock, err := acquireConfigMutationLock(a.configPath)
	if err != nil {
		return failMutation(opts, output, result, "mutation_locked", err.Error(), true, 1)
	}
	defer configLock.close()
	if err := recoverInterruptedExactConfigCommit(a.configPath); err != nil {
		return failMutation(opts, output, result, "commit_recovery_failed", err.Error(), true, 1)
	}

	status, err := a.reviewerStatus()
	if err != nil || a.clientName != spec.Client {
		return failMutation(opts, output, result, "reviewer_settings_conflict", "could not read Claude Code reviewer settings", true, 1)
	}
	if status.Model != "" && status.Model != config.ClaudeAutoModeReviewerPreset {
		return failMutation(opts, output, result, "custom_reviewer_configured", "a custom reviewer is configured", false, 1)
	}
	if enabled && (!status.Connected || !status.RoutingEnabled) {
		return failMutation(opts, output, result, "reviewer_claude_unavailable", "connect Claude Code and turn on routing overrides", false, 1)
	}
	settings, err := a.prepareReviewerSettings(enabled)
	if err != nil {
		return failMutation(opts, output, result, "reviewer_settings_conflict", err.Error(), true, 1)
	}

	var receipt bytes.Buffer
	jsonOpts := opts
	jsonOpts.JSON = true
	rc := a.runClaudeJournaledMutationLocked(jsonOpts, &receipt, spec)
	if err := json.Unmarshal(receipt.Bytes(), &result); err != nil {
		return failMutation(opts, output, result, "reviewer_settings_conflict", "could not confirm the reviewer config mutation", true, 1)
	}
	if rc == 0 {
		// A replay can describe a superseded choice, or a standalone
		// opt-in from an older release with the same reviewer model.
		raw, _, readErr := readExactConfig(a.configPath)
		var current config.File
		if readErr != nil || exactConfigHash(raw) != result.DesiredConfigHash ||
			config.UnmarshalStrict(raw, &current) != nil || !slices.ContainsFunc(current.Clients, func(c config.Client) bool {
			return c.Name == a.clientName && c.AutoModeClassifierModel == model && c.AutoModeServerReview == enabled
		}) {
			return failMutation(opts, output, result, "stale_config_hash", "the reviewer setting changed", true, 1)
		}
		if err := a.commitReviewerSettings(settings); err != nil {
			result.OK = false
			result.Outcome = "settings_sync_pending"
			result.Error = &mutationError{Code: "reviewer_settings_conflict", Message: reviewedMutationMessage("reviewer_settings_conflict"), Retryable: true}
			rc = 1
		}
	}
	if opts.JSON {
		emitMutationResult(out, result)
	} else if result.Error != nil {
		fmt.Fprintln(a.out, result.Error.Message)
	} else {
		fmt.Fprintln(out, "Claude Code reviewer preference saved. New sessions use this setting. Restart only the open sessions you want to update.")
		if result.ReconciliationRequired {
			fmt.Fprintf(a.out, "Confirm gateway activation with baseten-switch mutation reconcile %s after startup.\n", result.OperationID)
		}
	}
	return rc
}

type claudeReviewerSettings struct {
	root     map[string]any
	snapshot *safefile.Snapshot
	backup   *claudeBackup
	restore  bool
}

func (a *claudeAdapter) prepareReviewerSettings(enabled bool) (*claudeReviewerSettings, error) {
	root, snap, err := readClaudeSettings(a.settingsPath)
	if err != nil {
		return nil, err
	}
	env, err := settingsEnv(root)
	if err != nil {
		return nil, err
	}
	bak, err := loadClaudeBackup(a.backupPath)
	if err != nil {
		return nil, err
	}
	if bak != nil && (bak.ConfigPath != a.settingsPath || !claudeBackupTargetSafe(bak, snap) || a.poisonedBackup(bak)) {
		return nil, fmt.Errorf("the Claude settings backup does not match the current settings file")
	}
	if enabled {
		url, _ := envString(env, claudeManagedEnvKey)
		if url != a.desiredURL() {
			return nil, fmt.Errorf("Claude Code settings are no longer connected to Switch")
		}
		if bak == nil {
			bak = &claudeBackup{
				ConfigPath: a.settingsPath, Existed: snap.Exists, EnvExisted: env != nil,
				WrittenHash: sha256Hex(snap.Data), Values: map[string]string{},
				WrittenValues: map[string]string{},
			}
		}
		a.initializeWrittenValues(bak, env)
	}
	changed := false
	for _, setting := range claudeReviewerEnv {
		key := setting.key
		current, isString := envString(env, key)
		written, owned := backupWrittenValue(bak, key)
		if !enabled {
			if !owned {
				continue
			}
			if isString && current == written {
				if previous, ok := bak.Values[key]; ok {
					env[key] = previous
				} else {
					delete(env, key)
				}
			}
			changed = true
			continue
		}
		if _, exists := env[key]; exists && !isString {
			return nil, fmt.Errorf("the Claude reviewer setting is not a string")
		}
		if owned && current == setting.value && written == setting.value {
			continue
		}
		if owned && current != written {
			previous, existed := bak.Values[key]
			if previous != current || existed != isString {
				return nil, fmt.Errorf("the Claude reviewer setting was changed outside Switch")
			}
		}
		if !backupCovers(bak, key) {
			recordBackupKey(bak, key, current, isString)
		}
		env[key] = setting.value
		bak.WrittenValues[key] = setting.value
		changed = true
	}
	if !changed {
		return nil, nil
	}
	recordClaudeBackupFile(bak, snap)
	return &claudeReviewerSettings{root: root, snapshot: snap, backup: bak, restore: !enabled}, nil
}

func (a *claudeAdapter) commitReviewerSettings(settings *claudeReviewerSettings) error {
	if settings == nil {
		return nil
	}
	bak := settings.backup
	// Preserve the prior value before changing settings. The written-value
	// receipt also makes an interrupted opt-in safe to retry or opt out of.
	if !settings.restore {
		if err := saveClaudeBackup(a.backupPath, bak); err != nil {
			return err
		}
	}
	raw, committed, err := writeClaudeSettings(settings.snapshot, settings.root)
	if err != nil {
		return err
	}
	if settings.restore {
		for _, setting := range claudeReviewerEnv {
			delete(bak.WrittenValues, setting.key)
			delete(bak.Values, setting.key)
			bak.Missing = slices.DeleteFunc(bak.Missing, func(key string) bool { return key == setting.key })
		}
	}
	bak.WrittenHash = sha256Hex(raw)
	recordClaudeBackupFile(bak, committed)
	return saveClaudeBackup(a.backupPath, bak)
}
