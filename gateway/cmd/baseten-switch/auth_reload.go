package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/basetenlabs/baseten-switch/gateway/cmd/gateway"
	"github.com/basetenlabs/baseten-switch/gateway/internal/auth"
)

var authReloadHTTPTimeout = 5 * time.Second
var reloadRouterAuth = confirmRouterAuthReload

type authRouter struct {
	client *http.Client
	addr   string
	path   string
	pid    int
	status routingAdminStatus
}

func (r *authRouter) snapshot() (routingAdminStatus, error) {
	var status routingAdminStatus
	resp, err := r.client.Get("http://" + r.addr + "/v1/admin/status")
	if err != nil {
		return status, fmt.Errorf("could not read router identity")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return status, fmt.Errorf("router status returned HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&status); err != nil {
		return status, fmt.Errorf("invalid router identity response")
	}
	if err := validateManagedRouterIdentity(status, r.pid); err != nil {
		return status, fmt.Errorf("admin listener does not match the managed router")
	}
	if status.RouterBootID == "" || status.ConfigPath == "" || canonicalPath(status.ConfigPath) != canonicalPath(r.path) {
		return status, fmt.Errorf("admin listener does not match the selected config or lacks runtime identity")
	}
	return status, nil
}

// A missing or stale pidfile alone cannot establish that no router can read the
// selected credential store. Only a refused connection establishes offline use.
func inspectAuthRouter(path string, forSavedKey bool) (*authRouter, error) {
	state, pid := classifyPidfile(gatewayPidfilePath())
	if state != pidfileAlive && !forSavedKey {
		return nil, nil
	}
	addr := envDefault("BASETEN_SWITCH_ADMIN_ADDR", gateway.DefaultAdminAddr)
	host, port, err := net.SplitHostPort(addr)
	n, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || portErr != nil || n == 0 || (!strings.EqualFold(host, "localhost") && !net.ParseIP(host).IsLoopback()) {
		return nil, fmt.Errorf("auth reload requires a loopback admin listener")
	}
	if state != pidfileAlive {
		conn, err := net.DialTimeout("tcp", addr, authReloadHTTPTimeout)
		if err == nil {
			conn.Close()
			return nil, fmt.Errorf("the admin port is in use without matching router process metadata; stop or restart Switch before changing the saved API key")
		}
		if errors.Is(err, syscall.ECONNREFUSED) {
			return nil, nil
		}
		return nil, fmt.Errorf("could not verify that the router is offline; check Switch status before changing the saved API key")
	}
	r := &authRouter{
		addr: addr,
		path: path,
		pid:  pid,
		client: &http.Client{Timeout: authReloadHTTPTimeout, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
	}
	r.status, err = r.snapshot()
	if err != nil {
		return nil, err
	}
	if forSavedKey && !containsString(r.status.Capabilities, gateway.LocalSavedAPIKeyCapability) {
		return nil, fmt.Errorf("upgrade and restart the router before changing the saved API key")
	}
	return r, nil
}

func confirmRouterAuthReload(path string) (bool, error) {
	return reloadCredentialStore(path, false, nil)
}

func reloadCredentialStore(path string, forSavedKey bool, previous *authRouter) (bool, error) {
	router, err := inspectAuthRouter(path, forSavedKey)
	if err != nil {
		return true, err
	}
	if previous != nil && (router == nil || router.status.RouterBootID != previous.status.RouterBootID) {
		return true, fmt.Errorf("router stopped or restarted during the saved API key change")
	}
	if router == nil {
		return false, nil
	}
	req, err := http.NewRequest(http.MethodPost, "http://"+router.addr+"/v1/admin/auth/reload", nil)
	if err != nil {
		return true, fmt.Errorf("could not create auth reload request")
	}
	req.Header.Set("X-Baseten-Switch-Admin", "1")
	resp, err := router.client.Do(req)
	if err != nil {
		return true, fmt.Errorf("router auth reload was not confirmed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return true, fmt.Errorf("router auth reload returned HTTP %d", resp.StatusCode)
	}
	var receipt struct {
		Source      string  `json:"source"`
		Profile     string  `json:"profile"`
		AuthType    string  `json:"auth_type"`
		Health      string  `json:"health"`
		SavedAPIKey *bool   `json:"saved_api_key"`
		SignedIn    *bool   `json:"signed_in"`
		Revision    *uint64 `json:"revision"`
	}
	dec := json.NewDecoder(io.LimitReader(resp.Body, 65536))
	if err := dec.Decode(&receipt); err != nil {
		return true, fmt.Errorf("invalid auth reload receipt")
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return true, fmt.Errorf("invalid auth reload receipt")
	}
	if receipt.Revision == nil || receipt.SavedAPIKey == nil || receipt.SignedIn == nil || receipt.Health == "" {
		return true, fmt.Errorf("router does not expose a complete auth reload receipt")
	}
	expectedType, known := map[string]string{
		"saved_api_key": "api_key", "profile_api_key": "api_key",
		"profile_oauth": "oauth", "environment_fallback": "api_key", "none": "none",
	}[receipt.Source]
	if !known || receipt.AuthType != expectedType {
		return true, fmt.Errorf("unsupported auth reload receipt")
	}
	switch receipt.Health {
	case "ok", "signed_out", "refresh_failed", "error":
	default:
		return true, fmt.Errorf("unsupported auth reload receipt")
	}
	if receipt.Source != "environment_fallback" && *receipt.SignedIn != (receipt.Source != "none") {
		return true, fmt.Errorf("inconsistent auth reload receipt")
	}
	after, err := router.snapshot()
	if err != nil {
		return true, err
	}
	if router.status.RouterBootID != after.RouterBootID {
		return true, fmt.Errorf("router restarted during auth reload")
	}
	key, keyErr := auth.LoadSavedAPIKey(path)
	if keyErr != nil {
		return true, fmt.Errorf("saved credential could not be verified after reload")
	}
	if (key != "") != *receipt.SavedAPIKey || (key != "" && (receipt.Source != "saved_api_key" || receipt.AuthType != "api_key" || !*receipt.SignedIn)) || (key == "" && receipt.Source == "saved_api_key") {
		return true, fmt.Errorf("router did not confirm the stored credential selection")
	}
	if key == "" {
		if err := auth.CheckStore(); err != nil {
			return true, fmt.Errorf("CLI credential store could not be verified after reload")
		}
		token, _, loadErr := auth.LoadDetailed(receipt.Profile)
		var profileKey *auth.APIKeyProfileError
		expectedSource := "none"
		switch {
		case token != nil && loadErr == nil:
			expectedSource = "profile_oauth"
		case errors.As(loadErr, &profileKey):
			if profileKey.Key == "" {
				return true, fmt.Errorf("selected CLI API key could not be loaded")
			}
			expectedSource = "profile_api_key"
		case loadErr != nil:
			return true, fmt.Errorf("selected CLI credential could not be verified")
		}
		if receipt.Source != expectedSource && !(expectedSource == "none" && receipt.Source == "environment_fallback") {
			return true, fmt.Errorf("router did not confirm the selected CLI credential")
		}
	}
	return true, nil
}

func cmdAuthReload(args []string) int {
	if len(args) != 0 {
		fmt.Fprintln(os.Stderr, "usage: baseten-switch auth reload")
		return 2
	}
	path, _ := resolveConfigPath()
	running, err := reloadRouterAuth(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Runtime credential application unconfirmed: %v. Retry 'baseten-switch auth reload'.\n", err)
		return 1
	}
	if !running {
		fmt.Fprintln(os.Stderr, "Router not running; stored credentials apply on the next start.")
		return 1
	}
	fmt.Fprintln(os.Stderr, "Router credentials reloaded and confirmed.")
	return 0
}
