package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"

	"github.com/basetenlabs/baseten-switch/gateway/internal/config"
	"github.com/basetenlabs/baseten-switch/gateway/internal/safefile"
)

// The app needs saved connection state, never the URLs, credentials or
// backup values that the adapters may include in their terminal output.
type clientConnection struct {
	State       string `json:"state"`
	Enabled     bool   `json:"enabled"`
	Revision    string `json:"revision"`
	Error       string `json:"error,omitempty"`
	PickerIssue string `json:"picker_issue,omitempty"`
}

func cmdClientConnection(client string, args []string, out io.Writer) int {
	result := runClientConnection(client, args)
	if json.NewEncoder(out).Encode(result) != nil || result.Error != "" {
		return 1
	}
	return 0
}

func runClientConnection(client string, args []string) clientConnection {
	path, _ := resolveConfigPath()
	if len(args) == 1 && args[0] == "status" {
		status, _ := inspectClientConnection(client, path)
		return status
	}
	enable := len(args) == 4 && args[3] == "--enable-client" && client == codexHarnessName && args[0] == "connect"
	if (len(args) != 3 && !enable) || args[1] != "--revision" || args[2] == "" {
		return clientConnection{State: "unavailable", Error: "invalid_request"}
	}
	action, revision := args[0], args[2]
	if action != "connect" && action != "disconnect" && !(client == claudeHarnessName && action == "replace") {
		return clientConnection{State: "unavailable", Error: "invalid_request"}
	}
	// Enabling a parked Codex client also updates gateway.yaml. Serialize
	// that change with the other settings controls, including recovery.
	if client == codexHarnessName {
		lock, err := acquireConfigMutationLock(path)
		if err != nil {
			return clientConnection{State: "unavailable", Error: "update_failed"}
		}
		defer lock.close()
		if recoverInterruptedExactConfigCommit(path) != nil {
			return clientConnection{State: "unavailable", Error: "update_failed"}
		}
	}
	before, apply := inspectClientConnection(client, path)
	if before.Error != "" {
		return before
	}
	disconnect := action == "disconnect"
	switch {
	case before.Revision != revision, enable && before.Enabled, action == "replace" && before.State != "conflict":
		before.Error = "stale"
	case before.State == "conflict" && action != "replace":
		before.Error = "conflict"
	case !disconnect && !before.Enabled && !enable:
		before.Error = "disabled"
	case disconnect && before.State == "disconnected", !disconnect && before.State == "connected" && before.Enabled:
		return before
	default:
		rc, pickerErr := apply(disconnect)
		after, _ := inspectClientConnection(client, path)
		// Restoring the user's other gateway/profile leaves a conflict
		// for the next connection, but is a successful disconnect.
		applied := after.State == "connected" && after.Enabled
		if disconnect {
			applied = after.State == "disconnected" || after.State == "conflict"
		}
		if rc != 0 || !applied {
			after.Error = "update_failed"
		} else if pickerErr != nil {
			after.PickerIssue = pickerVersionIssue(pickerErr)
			if after.PickerIssue == "" {
				after.PickerIssue = "settings_sync_failed"
			}
		}
		return after
	}
	return before
}

// Bind consent to both file generations. Hash only file metadata, not
// settings contents. Snapshot commits revalidate the file at write time.
func connectionRevision(cfg, settings *safefile.Snapshot) string {
	return sha256Hex(fmt.Appendf(nil, "%q %v %q %v", cfg.ResolvedPath, cfg.Identity, settings.ResolvedPath, settings.Identity))
}

func inspectClientConnection(client, path string) (clientConnection, func(bool) (int, error)) {
	unavailable := clientConnection{State: "unavailable", Error: "unavailable"}
	snap, err := safefile.Read(path)
	var f config.File
	if err != nil || !snap.Exists || config.UnmarshalStrict(snap.Data, &f) != nil {
		return unavailable, nil
	}
	status := clientConnection{State: "disconnected"}
	if client == claudeHarnessName {
		a, err := claudeAdapterFromConfig(&f, path)
		if err != nil || a.clientName != "claude-code" {
			return unavailable, nil
		}
		for _, c := range f.Clients {
			if c.Name == a.clientName {
				status.Enabled = c.Enabled
				break
			}
		}
		root, settings, err := readClaudeSettings(a.settingsPath)
		if err != nil || root == nil || (settings.Exists && !json.Valid(settings.Data)) {
			return unavailable, nil
		}
		env, err := settingsEnv(root)
		if err != nil {
			return unavailable, nil
		}
		for _, key := range claudeOnEnvKeys {
			if _, exists := env[key]; !exists {
				continue
			}
			if _, ok := envString(env, key); !ok {
				return unavailable, nil
			}
		}
		if base, _ := envString(env, claudeManagedEnvKey); base == a.desiredURL() {
			status.State = "connected"
		} else if base != "" && !a.isGatewayURL(base) {
			status.State = "conflict"
		}
		status.Revision = connectionRevision(snap, settings)
		return status, func(disconnect bool) (int, error) {
			if snap.Verify() != nil {
				return 1, nil
			}
			a.confirmedSettings = settings
			a.out = io.Discard
			if disconnect {
				return a.off(), nil
			}
			return a.connect()
		}
	}
	a, err := codexAdapterFromConfig(&f, path)
	if err != nil || a.clientName != codexHarnessName {
		return unavailable, nil
	}
	profile, err := safefile.Read(a.overlayPath)
	if err != nil || profile.FinalLinked {
		return unavailable, nil
	}
	status.Enabled = a.clientEnabled
	status.Revision = connectionRevision(snap, profile)
	if profile.Exists {
		if bytes.Equal(profile.Data, a.desiredOverlay()) {
			status.State = "connected"
		} else {
			status.State = "conflict"
		}
	}
	return status, func(disconnect bool) (int, error) {
		if snap.Verify() != nil || profile.Verify() != nil {
			return 1, nil
		}
		a.confirmedOverlay = profile
		a.out = io.Discard
		if disconnect {
			return a.off(), nil
		}
		return a.installProfile(snap), nil
	}
}
