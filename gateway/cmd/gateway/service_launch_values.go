package gateway

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// ServiceDestinationNames returns the destination variables accepted at startup.
func ServiceDestinationNames() []string {
	names := make([]string, 0, len(providerDestinations))
	for _, destination := range providerDestinations {
		names = append(names, destination.name)
	}
	return names
}

// ValidateServiceDestinations checks the URLs and network path a service will use.
func ValidateServiceDestinations(settings map[string]string) error {
	for _, dest := range providerDestinations {
		value := settings[dest.name]
		if value == "" {
			continue
		}
		u, err := url.Parse(value)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
			u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.Contains(value, "#") {
			return fmt.Errorf("%s must be an HTTP(S) base URL without user information, query or fragment for service installation", dest.name)
		}
		if u.Scheme == "http" {
			proxy, err := http.ProxyFromEnvironment(&http.Request{URL: u})
			if err != nil || proxy != nil {
				return fmt.Errorf("%s needs a direct HTTP connection. Use HTTPS or include the host in NO_PROXY", dest.name)
			}
		}
	}
	return nil
}
