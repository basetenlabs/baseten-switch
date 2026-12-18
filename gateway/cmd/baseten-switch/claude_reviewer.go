package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"

	"github.com/basetenlabs/baseten-switch/gateway/internal/config"
	"github.com/basetenlabs/baseten-switch/gateway/internal/safefile"
)

const claudeReviewerEnvKey = "CLAUDE_CODE_AUTO_MODE_MODEL"

type claudeCodeReviewerStatus struct {
	Model           string `json:"model"`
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
	current, _ := envString(env, claudeReviewerEnvKey)
	bak, err := loadClaudeBackup(a.backupPath)
	if err != nil {
		return status, err
	}
	written, owned := backupWrittenValue(bak, claudeReviewerEnvKey)
	switch status.Model {
	case config.ClaudeAutoModeReviewerPreset:
		status.SettingsPending = !owned || written != status.Model || current != status.Model
	case "":
		status.SettingsPending = owned && current == written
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
	model, target := "", "off"
	if verb == "on" {
		model, target = config.ClaudeAutoModeReviewerPreset, config.ClaudeAutoModeReviewerPreset
	}
	spec := journaledMutationSpec{
		Operation: "set_claude_code_reviewer", Surface: mutationSurfaceClaude, Client: "claude-code",
		Key: "auto_mode_classifier_model", RequestedTarget: target,
		Apply: func(path string) error { return config.SetClientAutoModeClassifierModel(path, a.clientName, model) },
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
	if model != "" && (!status.Connected || !status.RoutingEnabled) {
		return failMutation(opts, output, result, "reviewer_claude_unavailable", "connect Claude Code and turn on routing overrides", false, 1)
	}
	settings, err := a.prepareReviewerSettings(model)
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
		// A replay may describe a mutation superseded by a later choice.
		// Apply settings only while the journal's desired config is current.
		raw, _, readErr := readExactConfig(a.configPath)
		if readErr != nil || exactConfigHash(raw) != result.DesiredConfigHash {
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
		fmt.Fprintln(out, "Claude Code reviewer preference saved. Restart the Claude Code session to apply.")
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

func (a *claudeAdapter) prepareReviewerSettings(model string) (*claudeReviewerSettings, error) {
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
	written, owned := backupWrittenValue(bak, claudeReviewerEnvKey)
	if model == "" && !owned {
		return nil, nil
	}
	if bak != nil && (bak.ConfigPath != a.settingsPath || !claudeBackupTargetSafe(bak, snap) || a.poisonedBackup(bak)) {
		return nil, fmt.Errorf("the Claude settings backup does not match the current settings file")
	}
	current, isString := envString(env, claudeReviewerEnvKey)
	if model != "" {
		url, _ := envString(env, claudeManagedEnvKey)
		if url != a.desiredURL() {
			return nil, fmt.Errorf("Claude Code settings are no longer connected to Switch")
		}
		if _, exists := env[claudeReviewerEnvKey]; exists && !isString {
			return nil, fmt.Errorf("the Claude reviewer setting is not a string")
		}
		if owned && current == model && written == model {
			return nil, nil
		}
		if owned && current != written {
			previous, existed := bak.Values[claudeReviewerEnvKey]
			if previous != current || existed != isString {
				return nil, fmt.Errorf("the Claude reviewer setting was changed outside Switch")
			}
		}
		if bak == nil {
			bak = &claudeBackup{
				ConfigPath: a.settingsPath, Existed: snap.Exists, EnvExisted: env != nil,
				WrittenHash: sha256Hex(snap.Data), Values: map[string]string{},
				WrittenValues: map[string]string{},
			}
		}
		a.initializeWrittenValues(bak, env)
		if !backupCovers(bak, claudeReviewerEnvKey) {
			recordBackupKey(bak, claudeReviewerEnvKey, current, isString)
		}
		env[claudeReviewerEnvKey] = model
		recordWrittenValues(bak, env, []string{claudeReviewerEnvKey})
	} else if isString && current == written {
		if previous, ok := bak.Values[claudeReviewerEnvKey]; ok {
			env[claudeReviewerEnvKey] = previous
		} else {
			delete(env, claudeReviewerEnvKey)
		}
	}
	recordClaudeBackupFile(bak, snap)
	return &claudeReviewerSettings{root: root, snapshot: snap, backup: bak, restore: model == ""}, nil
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
		delete(bak.WrittenValues, claudeReviewerEnvKey)
		delete(bak.Values, claudeReviewerEnvKey)
		for i, key := range bak.Missing {
			if key == claudeReviewerEnvKey {
				bak.Missing = append(bak.Missing[:i], bak.Missing[i+1:]...)
				break
			}
		}
	}
	bak.WrittenHash = sha256Hex(raw)
	recordClaudeBackupFile(bak, committed)
	return saveClaudeBackup(a.backupPath, bak)
}
