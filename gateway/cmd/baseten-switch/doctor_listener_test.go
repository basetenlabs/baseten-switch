package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestDoctorUsesConcreteListenerAddress(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil || host != "127.0.0.1" {
			t.Errorf("request host %q", r.Host)
		}
		if r.URL.Path == "/healthz" {
			w.Write([]byte(`{"version":"example"}`))
			return
		}
		w.Write([]byte(`{"model":"example"}`))
	}))
	defer server.Close()
	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	bind := net.JoinHostPort("0.0.0.0", port)
	if state := probePortTimeout(bind, "/healthz", "version", time.Second); state != portOurs {
		t.Fatalf("health state %v", state)
	}
	if version, err := runningVersionAt(bind, "/healthz"); err != nil || version != "example" {
		t.Fatalf("version %q, error %v", version, err)
	}
	if result := doctorProbeClient(server.Client(), doctorProbeTarget{BindAddr: bind, ProtocolShape: "openai"}); !doctorProbeOK(result) || result.Model != "example" {
		t.Fatalf("unexpected diagnostic result: %+v", result)
	}
}

func TestLocalChecksKeepTheirDestination(t *testing.T) {
	var followed atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { followed.Store(true) }))
	defer target.Close()
	server := httptest.NewServer(http.RedirectHandler(target.URL, http.StatusTemporaryRedirect))
	defer server.Close()
	client := localProbeClient(time.Second)
	if client.Transport.(*http.Transport).Proxy != nil {
		t.Fatal("local client has a proxy")
	}
	result := doctorProbeClient(client, doctorProbeTarget{BindAddr: server.Listener.Addr().String(), ProtocolShape: "openai"})
	if result.Status != http.StatusTemporaryRedirect || followed.Load() {
		t.Fatal("diagnostic followed a redirect")
	}
}
