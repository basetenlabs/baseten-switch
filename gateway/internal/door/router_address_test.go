package door

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/basetenlabs/baseten-switch/gateway/internal/config"
	"github.com/basetenlabs/baseten-switch/gateway/internal/localhttp"
)

func TestDoorConnectsToWildcardRouter(t *testing.T) {
	for _, tc := range []struct{ network, bind string }{{"tcp4", "0.0.0.0:0"}, {"tcp6", "[::]:0"}} {
		t.Run(tc.network, func(t *testing.T) {
			ln, err := net.Listen(tc.network, tc.bind)
			if err != nil {
				if tc.network == "tcp6" {
					t.Skipf("IPv6 unavailable: %v", err)
				}
				t.Fatal(err)
			}
			bind := ln.Addr().String()
			var probes, models, fallbacks atomic.Int32
			router := httptest.NewUnstartedServer(localhttp.ForListener(bind, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/healthz":
					probes.Add(1)
				case "/v1/messages":
					models.Add(1)
				default:
					t.Errorf("unexpected router path %s", r.URL.Path)
				}
				w.WriteHeader(http.StatusOK)
			})))
			router.Listener.Close()
			router.Listener = ln
			router.Start()
			defer router.Close()
			native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fallbacks.Add(1) }))
			defer native.Close()
			cfg := &config.File{
				Clients: []config.Client{{Name: "sample", Enabled: true, ProtocolShape: "anthropic", BindAddr: bind}},
				Door:    &config.Door{Ports: []config.DoorPort{{BindAddr: "127.0.0.1:0", RouterAddr: bind}}},
			}
			specs, err := SpecsFromConfig(cfg, SpecsOptions{AnthropicBase: native.URL})
			if err != nil {
				t.Fatal(err)
			}
			d := startDoor(t, specs[0])
			d.tripNow("starting probe")
			d.probeOnce()
			resp, err := http.Post(doorURL(d, "/v1/messages"), "application/json", strings.NewReader("{}"))
			if err != nil {
				t.Fatal(err)
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK || resp.Header.Get("X-Baseten-Switch-Door") != "router" ||
				probes.Load() == 0 || models.Load() != 1 || fallbacks.Load() != 0 {
				t.Fatalf("status %d, probes %d, model calls %d, fallback calls %d", resp.StatusCode, probes.Load(), models.Load(), fallbacks.Load())
			}
		})
	}
}
