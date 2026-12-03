package main

import (
	"fmt"
	"io"
	"os"

	"github.com/basetenlabs/baseten-switch/gateway/internal/auth"
)

func cmdAuthAPIKey(args []string, input io.Reader, out, errOut io.Writer) int {
	if len(args) != 1 || (args[0] != "set" && args[0] != "remove") {
		fmt.Fprintln(errOut, "usage: baseten-switch auth api-key set < key-file | baseten-switch auth api-key remove")
		return 2
	}
	path, _ := resolveConfigPath()
	var key string
	if args[0] == "set" {
		const maxInput = 4096
		var raw []byte
		var err error
		if file, ok := input.(*os.File); ok && isTerminal(file) {
			raw, err = readAPIKeyTerminal(file, errOut, maxInput)
			if err != nil {
				fmt.Fprintf(errOut, "auth api-key: %v\n", err)
				return 1
			}
		} else {
			raw, err = io.ReadAll(io.LimitReader(input, maxInput+1))
		}
		if err != nil || len(raw) > maxInput {
			fmt.Fprintln(errOut, "auth api-key: could not read API key from stdin (maximum 4096 bytes)")
			return 1
		}
		key, err = auth.ValidateSavedAPIKey(string(raw))
		if err != nil {
			fmt.Fprintf(errOut, "auth api-key: %v\n", err)
			return 1
		}
	}
	router, err := inspectAuthRouter(path, true)
	if err != nil {
		fmt.Fprintf(errOut, "auth api-key: %v\n", err)
		return 1
	}
	var mutationErr error
	if args[0] == "set" {
		mutationErr = auth.SaveSavedAPIKey(path, key)
		if mutationErr == nil {
			fmt.Fprintln(out, "Saved API key. Switch prioritizes it over Baseten CLI authentication.")
		}
	} else {
		mutationErr = auth.RemoveSavedAPIKey(path)
		if mutationErr == nil {
			fmt.Fprintln(out, "Removed saved API key. Switch uses Baseten CLI authentication when available.")
		}
	}
	if mutationErr != nil {
		fmt.Fprintf(errOut, "auth api-key: %v\n", mutationErr)
	}
	running, reloadErr := reloadCredentialStore(path, true, router)
	if reloadErr != nil {
		fmt.Fprintf(errOut, "Stored credential result above; runtime application unconfirmed: %v. Retry 'baseten-switch auth reload'.\n", reloadErr)
		return 1
	}
	if running {
		fmt.Fprintln(out, "Router credentials reloaded and confirmed.")
	} else if mutationErr == nil {
		fmt.Fprintln(out, "Router not running; the setting applies on the next start.")
	}
	if mutationErr != nil {
		return 1
	}
	return 0
}
