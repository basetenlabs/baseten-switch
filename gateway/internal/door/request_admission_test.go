package door

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/basetenlabs/baseten-switch/gateway/internal/localhttp"
)

func TestDoorRequestAdmission(t *testing.T) {
	var routed, native atomic.Int32
	router := httptest.NewServer(localhttp.ForListener("127.0.0.1:0", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		routed.Add(1)
		w.Header().Set("Received-Origin", r.Header.Get("Origin"))
	})))
	defer router.Close()
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		native.Add(1)
		w.Header().Set("Received-Origin", r.Header.Get("Origin"))
	}))
	defer fallback.Close()
	d := startDoor(t, Config{Shape: ShapeAnthropic, RouterTarget: hostPort(t, router.URL), FallbackBase: fallback.URL})
	origin := doorURL(d, "")

	send := func(method, path, host string, origins []string, want int) http.Header {
		t.Helper()
		req, err := http.NewRequest(method, origin+"/"+strings.TrimPrefix(path, "/"), strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		if path == "*" {
			req.URL.Path = "*"
		}
		if host != "" {
			req.Host = host
		}
		for _, value := range origins {
			req.Header.Add("Origin", value)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		if resp.StatusCode != want {
			t.Fatalf("%s %s returned %d, want %d", method, path, resp.StatusCode, want)
		}
		return resp.Header
	}

	send(http.MethodOptions, "*", "other.example", nil, http.StatusForbidden)
	send(http.MethodOptions, "*", "", nil, http.StatusOK)
	send(http.MethodGet, "/doorz", "other.example", nil, http.StatusForbidden)
	send(http.MethodGet, "/doorz", "", []string{"null"}, http.StatusForbidden)
	send(http.MethodGet, "/doorz", "", nil, http.StatusOK)
	verifyRejected := func() {
		t.Helper()
		send(http.MethodPost, "/v1/messages", "other.example", nil, http.StatusForbidden)
		send(http.MethodPost, "/v1/messages", "", []string{"https://other.example"}, http.StatusForbidden)
		send(http.MethodPost, "/v1/messages", "", []string{origin, origin}, http.StatusForbidden)
	}
	verifyRejected()
	if routed.Load() != 0 || native.Load() != 0 {
		t.Fatal("rejected request reached an upstream")
	}
	h := send(http.MethodPost, "/v1/messages", "", []string{origin}, http.StatusOK)
	if h.Get("Received-Origin") != router.URL {
		t.Errorf("router received Origin %q, want %q", h.Get("Received-Origin"), router.URL)
	}
	h = send(http.MethodPost, "/v1/messages", "", nil, http.StatusOK)
	if h.Get("Received-Origin") != "" {
		t.Error("router received an Origin for a native request")
	}

	d.tripNow("test")
	verifyRejected()
	if routed.Load() != 2 || native.Load() != 0 {
		t.Fatal("rejected request was forwarded while the router was unavailable")
	}
	h = send(http.MethodPost, "/v1/messages", "", []string{origin}, http.StatusOK)
	if h.Get("Received-Origin") != origin || native.Load() != 1 {
		t.Errorf("native fallback received Origin %q on %d requests", h.Get("Received-Origin"), native.Load())
	}
}
