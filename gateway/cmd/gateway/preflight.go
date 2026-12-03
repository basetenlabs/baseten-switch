package gateway

// Preflight checks run at startup and on SIGHUP reload. They are warn-only:
// they log actionable lines and never stop the gateway.

import (
	"errors"
	"fmt"
	"io"

	"github.com/basetenlabs/baseten-switch/gateway/internal/auth"
	"github.com/basetenlabs/baseten-switch/gateway/internal/config"
)

// preflightConfigPath mirrors Gateway.activeConfigPath for a bare Config.
func preflightConfigPath(cfg *Config) string {
	if cfg.ConfigPath != "" {
		return cfg.ConfigPath
	}
	return config.DefaultPath()
}

// A configured fallback key belongs to the gateway handling this snapshot.
func (cfg *Config) applyGlobalAuth(f *config.File) {
	if key := cfg.savedEnv.Expand(f.Global.Auth["baseten"]); key != "" {
		cfg.BasetenKey = key
	}
}

// UnresolvedPlaceholders returns the names missing from both the launch and
// saved environments. The CLI doctor and gateway use the same lookup order.
func UnresolvedPlaceholders(f *config.File, saved config.EnvFile) []string {
	var out []string
	for _, name := range f.CollectPlaceholders() {
		if saved.Value(name) == "" {
			out = append(out, name)
		}
	}
	return out
}

// warnUnresolvedPlaceholders logs one actionable line per unresolved
// ${VAR}, naming the variable and where to set it.
func warnUnresolvedPlaceholders(f *config.File, saved config.EnvFile, out io.Writer) {
	for _, name := range UnresolvedPlaceholders(f, saved) {
		fmt.Fprintf(out,
			"[gateway] warning: gateway.yaml references ${%s} but %s is not set; it expands to empty. Fix: add %s=... to %s or export it in the gateway's environment\n",
			name, name, name, config.EnvFilePath())
	}
}

// basetenRoutedClients returns a display entry per enabled client whose
// route or fallback_route is baseten. Passthrough routes (anthropic,
// openai) are excluded: they use harness credential passthrough and need
// no gateway-side key.
func basetenRoutedClients(resolved []resolvedClientConfig) []string {
	var out []string
	for _, rc := range resolved {
		switch {
		case rc.Route == "baseten":
			out = append(out, rc.Name+" (route: baseten)")
		case rc.FallbackRoute == "baseten":
			out = append(out, rc.Name+" (fallback_route: baseten)")
		}
	}
	return out
}

// hasBasetenCredential reports whether any Baseten credential is
// available: an enabled, non-empty environment fallback key; an OAuth
// credential loadable from the baseten CLI store; or an api_key-type CLI
// profile whose key is readable.
func hasBasetenCredential(profile, apiKey string, apiKeyFallback bool) bool {
	if apiKeyFallback && apiKey != "" {
		return true
	}
	tok, _, err := auth.Load(profile)
	if err != nil {
		var ak *auth.APIKeyProfileError
		if errors.As(err, &ak) {
			return ak.Key != ""
		}
		return false
	}
	return tok != nil
}

// warnMissingBasetenCreds prints a prominent banner naming the affected
// clients and the fix. Warn-only.
func warnMissingBasetenCreds(names []string, apiKeyIgnored bool, out io.Writer) {
	if len(names) == 0 {
		return
	}
	rule := "[gateway] =============================================================="
	fmt.Fprintln(out, rule)
	fmt.Fprintln(out, "[gateway] WARNING: no Baseten credential found that the router can use.")
	fmt.Fprintln(out, "[gateway] These clients")
	fmt.Fprintln(out, "[gateway] cannot use Baseten until a credential is configured;")
	fmt.Fprintln(out, "[gateway] a configured native fallback may serve their requests instead:")
	for _, n := range names {
		fmt.Fprintf(out, "[gateway]   - %s\n", n)
	}
	if apiKeyIgnored {
		fmt.Fprintln(out, "[gateway] BASETEN_API_KEY is set but ignored because")
		fmt.Fprintln(out, "[gateway] BASETEN_SWITCH_API_KEY_FALLBACK is not enabled.")
	}
	fmt.Fprintln(out, "[gateway] Fix: run 'baseten auth login', or set BASETEN_API_KEY and")
	fmt.Fprintf(out, "[gateway] BASETEN_SWITCH_API_KEY_FALLBACK=1 in %s.\n", config.EnvFilePath())
	fmt.Fprintln(out, rule)
}

// runPreflight runs the warn-only checks: unresolved ${VAR} placeholders
// against the process environment, and baseten-routed clients without a
// usable credential. Never fatal.
func runPreflight(cfg *Config, resolved []resolvedClientConfig, out io.Writer) {
	if f, err := config.Load(preflightConfigPath(cfg)); err == nil {
		warnUnresolvedPlaceholders(f, cfg.savedEnv, out)
	}
	names := basetenRoutedClients(resolved)
	if len(names) == 0 {
		return
	}
	savedKey, savedErr := auth.LoadSavedAPIKey(cfg.ConfigPath)
	if savedErr != nil {
		fmt.Fprintln(out, "[gateway] WARNING: saved API key is unavailable; remove or replace it in Switch settings")
		return
	}
	if savedKey != "" || hasBasetenCredential(cfg.OAuthProfile, cfg.BasetenKey, cfg.APIKeyFallback) {
		return
	}
	warnMissingBasetenCreds(names, cfg.BasetenKey != "" && !cfg.APIKeyFallback, out)
}
