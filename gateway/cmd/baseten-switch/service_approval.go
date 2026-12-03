package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/basetenlabs/baseten-switch/gateway/cmd/gateway"
	"github.com/basetenlabs/baseten-switch/gateway/internal/auth"
)

const (
	serviceEnvFile      = "BASETEN_SWITCH_ENV_FILE"
	serviceAuthFile     = "BASETEN_SWITCH_AUTH_FILE"
	serviceConfigDir    = "BASETEN_CONFIG_DIR"
	serviceOAuthProfile = "BASETEN_SWITCH_OAUTH_PROFILE"
	serviceNoKeyring    = "BASETEN_SWITCH_AUTH_NO_KEYRING"
)

var (
	readRouterApproval  = auth.ReadRouterServiceApproval
	writeRouterApproval = auth.WriteRouterServiceApproval
	errRouterUnapproved = errors.New("router service settings need confirmation. Set the intended values in your terminal and run baseten-switch up --install")
)

func routerServiceSettingNames() []string {
	return append(gateway.ServiceDestinationNames(), serviceEnvFile, serviceAuthFile, serviceConfigDir, serviceOAuthProfile, serviceNoKeyring)
}

func explicitRouterSetting(names []string) bool {
	return slices.ContainsFunc(names, func(name string) bool {
		_, supplied := os.LookupEnv(name)
		return supplied
	})
}

func routerServiceEnvironment(lookup func(string) string) map[string]string {
	settings := make(map[string]string)
	for _, name := range routerServiceSettingNames() {
		if value := lookup(name); value != "" {
			settings[name] = value
		}
	}
	return settings
}

func routerSettingsDigest(settings map[string]string) string {
	if len(settings) == 0 {
		return ""
	}
	hash := sha256.New()
	for _, name := range slices.Sorted(maps.Keys(settings)) {
		// Environment names and values cannot contain NUL.
		fmt.Fprintf(hash, "%s\x00%s\x00", name, settings[name])
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// Verify the launch environment before opening settings or credentials selected by it.
func verifyManagedRouterEnvironment(configPath string) error {
	settings := routerServiceEnvironment(os.Getenv)
	if len(settings) == 0 {
		return nil
	}
	path, err := filepath.Abs(configPath)
	if err != nil {
		return err
	}
	approved, err := readRouterApproval(path)
	if err != nil {
		return err
	}
	if approved != routerSettingsDigest(settings) {
		return errRouterUnapproved
	}
	return gateway.ValidateServiceDestinations(settings)
}

func priorRouterSettings(configPath string) (map[string]string, string, error) {
	installed, err := installedRouterEnvironment()
	if err != nil || installed == nil {
		return nil, "", err
	}
	if installed.configPath != configPath {
		return nil, "", errors.New("cannot reuse router service settings for a different configuration")
	}
	previous := installed.settings
	approved, err := readRouterApproval(configPath)
	if err != nil {
		return nil, "", err
	}
	if routerSettingsDigest(previous) == approved {
		return previous, approved, nil
	}
	// An explicit destination starts a new selection. Drop every former
	// credential selector, including paths the caller did not supply.
	if explicitRouterSetting(gateway.ServiceDestinationNames()) {
		return nil, approved, nil
	}
	// A service with just an environment file can likewise be replaced by
	// setting or clearing the old choice explicitly.
	for name := range previous {
		if _, explicit := os.LookupEnv(name); !explicit {
			return nil, "", errRouterUnapproved
		}
	}
	return nil, approved, nil
}

func revokeInstalledRouterApproval() error {
	installed, err := installedRouterEnvironment()
	if err != nil || installed == nil {
		// An unknown or damaged definition must still be removable.
		return nil
	}
	approved, err := readRouterApproval(installed.configPath)
	if err != nil {
		return err
	}
	if approved == routerSettingsDigest(installed.settings) {
		return writeRouterApproval(installed.configPath, "")
	}
	return nil
}
