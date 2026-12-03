//go:build !darwin

package auth

import "errors"

var errRouterApprovalUnavailable = errors.New("custom launchd service settings require the macOS login Keychain")

func ReadRouterServiceApproval(string) (string, error) { return "", errRouterApprovalUnavailable }

func WriteRouterServiceApproval(string, string) error { return errRouterApprovalUnavailable }
