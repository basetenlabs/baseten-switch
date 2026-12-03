package auth

import (
	"net/http"
	"testing"
)

func TestCheckSameOriginRedirect(t *testing.T) {
	for _, tc := range []struct {
		from, to string
		allow    bool
	}{
		{"https://API.example.com/a", "https://api.example.com:443/b", true},
		{"http://[::1]:8080/a", "http://[::1]:8080/b", true},
		{"https://api.example.com", "http://api.example.com", false},
		{"http://localhost:8001", "http://localhost:8002", false},
		{"https://api.example.com", "https://other.api.example.com", false},
		{"https://api.example.com", "https://someone@api.example.com", false},
		{"http://[fe80::1%25enA]", "http://[fe80::1%25ena]", false},
	} {
		from, err := http.NewRequest(http.MethodGet, tc.from, nil)
		if err != nil {
			t.Fatal(err)
		}
		to, err := http.NewRequest(http.MethodGet, tc.to, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := CheckSameOriginRedirect(to, []*http.Request{from}); (err == nil) != tc.allow {
			t.Errorf("redirect from %s to %s: %v", tc.from, tc.to, err)
		}
	}
	req, err := http.NewRequest(http.MethodGet, "https://example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckSameOriginRedirect(req, make([]*http.Request, 10)); err == nil {
		t.Fatal("redirect loop accepted")
	}
}
