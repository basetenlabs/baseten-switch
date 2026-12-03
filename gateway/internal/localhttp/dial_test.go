package localhttp

import "testing"

func TestLocalDialAddress(t *testing.T) {
	for input, want := range map[string]string{
		":1234": "127.0.0.1:1234", "0.0.0.0:1234": "127.0.0.1:1234",
		"[::]:1234": "[::1]:1234", "[::1]:1234": "[::1]:1234", "127.0.0.7:1234": "127.0.0.7:1234",
	} {
		got, err := DialAddress(input)
		if err != nil || got.String() != want {
			t.Errorf("DialAddress(%q) = %v, %v; want %s", input, got, err, want)
		}
	}
	if _, err := DialAddress("192.0.2.15:1234"); err == nil {
		t.Error("accepted a nonlocal listener")
	}
}
