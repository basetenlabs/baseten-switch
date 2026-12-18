package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadRejectsUnknownTopLevelField(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway.yaml")
	if err := os.WriteFile(path, []byte("global:\n  routing_enabled: true\nmystery: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "field mystery not found") {
		t.Fatalf("Load error = %v, want unknown top-level field", err)
	}
}

func TestValidateRoutingPolicyRequiresProtocolShape(t *testing.T) {
	enabled := false
	err := ValidateRoutingPolicy(&File{
		Global: Global{RoutingEnabled: &enabled},
		Clients: []Client{{
			Name: "claude-code",
		}},
	})
	if err == nil || !strings.Contains(err.Error(), "protocol_shape must be explicitly") {
		t.Fatalf("ValidateRoutingPolicy() error = %v", err)
	}
}

func TestValidateAutoModeClassifierModel(t *testing.T) {
	routingOn, allowNative := true, false
	base := Client{
		Name:                    "claude-code",
		Enabled:                 true,
		BindAddr:                "127.0.0.1:8780",
		ProtocolShape:           "anthropic",
		DefaultModel:            "example/generation",
		AutoModeClassifierModel: "example/classifier",
	}
	for _, tc := range []struct {
		name  string
		edit  func(*Client)
		valid bool
	}{
		{"Claude Code", nil, true},
		{"server review with Flash", func(c *Client) {
			c.AutoModeServerReview = true
			c.AutoModeClassifierModel = ClaudeAutoModeReviewerPreset
		}, true},
		{"server review without reviewer", func(c *Client) { c.AutoModeServerReview = true; c.AutoModeClassifierModel = "" }, false},
		{"server review with custom reviewer", func(c *Client) { c.AutoModeServerReview = true }, false},
		{"Desktop selected model", func(c *Client) {
			c.Name = ClaudeDesktopClientName
			c.AllowNative = &allowNative
			c.ModelAliases = map[string]string{"claude-baseten-review": "example/classifier"}
			c.ModelPicker = &ModelPicker{Enabled: true, Models: []ModelPickerModel{{Alias: "claude-baseten-review"}}}
		}, true},
		{"Desktop missing selected model", func(c *Client) {
			c.Name = ClaudeDesktopClientName
			c.AllowNative = &allowNative
		}, false},
		{"native model", func(c *Client) { c.AutoModeClassifierModel = "claude-sonnet-example" }, false},
		{"malformed slug", func(c *Client) { c.AutoModeClassifierModel = "example/classifier[1m]" }, false},
		{"translated", func(c *Client) { c.UpstreamShape = "openai" }, false},
		{"independent", func(c *Client) { c.AllowNative = &allowNative }, false},
		{"other client", func(c *Client) { c.Name = "claude-desktop" }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := base
			if tc.edit != nil {
				tc.edit(&client)
			}
			err := ValidateRoutingPolicy(&File{Global: Global{RoutingEnabled: &routingOn}, Clients: []Client{client}})
			if tc.valid {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "auto_mode_classifier_model") {
				t.Fatalf("error = %v, want classifier config rejection", err)
			}
		})
	}
}
