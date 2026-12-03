package auth

import (
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
)

const routerApprovalService = "co.baseten.switch.router-settings"

// The login account selects the Keychain independently of the service environment.
func routerApprovalKeychain() (macOSKeychain, error) {
	login, err := user.LookupId(strconv.Itoa(os.Geteuid()))
	if err != nil || !filepath.IsAbs(login.HomeDir) {
		return macOSKeychain{}, errors.New("could not locate the current login Keychain")
	}
	return macOSKeychain{path: filepath.Join(login.HomeDir, "Library", "Keychains", "login.keychain-db")}, nil
}

// ReadRouterServiceApproval returns the settings digest confirmed for this configuration.
func ReadRouterServiceApproval(configPath string) (string, error) {
	keychain, err := routerApprovalKeychain()
	if err != nil {
		return "", err
	}
	return keychain.readRouterApproval(configPath)
}

func (k macOSKeychain) readRouterApproval(configPath string) (string, error) {
	output, err := k.run("", "find-generic-password", "-s", routerApprovalService, "-a", savedAPIKeyAccount(configPath), "-w", k.path)
	if errors.Is(err, errSavedAPIKeyNotFound) {
		return "", nil
	}
	if err != nil {
		return "", errors.New("could not read router service settings approval from the login Keychain")
	}
	return strings.TrimSpace(string(output)), nil
}

// WriteRouterServiceApproval replaces the prior choice. An empty digest revokes it.
func WriteRouterServiceApproval(configPath, digest string) error {
	keychain, err := routerApprovalKeychain()
	if err != nil {
		return err
	}
	return keychain.writeRouterApproval(configPath, digest)
}

func (k macOSKeychain) writeRouterApproval(configPath, digest string) error {
	account := savedAPIKeyAccount(configPath)
	var err error
	if digest == "" {
		_, err = k.run("", "delete-generic-password", "-s", routerApprovalService, "-a", account, k.path)
		if errors.Is(err, errSavedAPIKeyNotFound) {
			return nil
		}
	} else {
		_, err = k.run("", "add-generic-password", "-U", "-s", routerApprovalService, "-a", account, "-w", digest, k.path)
	}
	if err != nil {
		return errors.New("could not update router service settings approval in the login Keychain")
	}
	return nil
}
