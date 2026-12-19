package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const piModelsDevFixture = `{
  "anthropic": {
    "id": "anthropic",
    "models": {
      "claude-test": {
        "id": "claude-test",
        "name": "Claude Test",
        "reasoning": false,
        "modalities": {"input": ["text"], "output": ["text"]}
      }
    }
  },
  "openai": {
    "id": "openai",
    "models": {
      "gpt-test": {
        "id": "gpt-test",
        "name": "GPT Test",
        "reasoning": false,
        "modalities": {"input": ["text"], "output": ["text"]}
      }
    }
  },
  "baseten": {
    "id": "baseten",
    "models": {
      "example/vision": {
        "id": "example/vision",
        "name": "Vision",
        "reasoning": true,
        "reasoning_options": [{"type": "toggle"}],
        "modalities": {"input": ["text", "image", "audio"], "output": ["text"]}
      },
      "example/text": {
        "id": "example/text",
        "name": "Text",
        "reasoning": false,
        "modalities": {"input": ["text"], "output": ["text"]}
      }
    }
  }
}`

func TestModelsDevPiCapabilitySourceEnrichesExactModels(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet ||
				r.Header.Get("Accept") != "application/json" ||
				r.Header.Get("Authorization") != "" ||
				r.Header.Get("X-Api-Key") != "" {
				t.Fatalf("unexpected request: method=%s headers=%v", r.Method, r.Header)
			}
			w.Header().Set("ETag", `"fixture"`)
			_, _ = io.WriteString(w, piModelsDevFixture)
		},
	))
	defer server.Close()

	source := modelsDevPiCapabilitySource{
		client: server.Client(), endpoint: server.URL,
		timeout: time.Second,
		now: func() time.Time {
			return time.Date(2026, time.July, 30, 12, 0, 0, 0, time.UTC)
		},
	}
	models := []piProviderModel{
		{ID: "example/vision"},
		{ID: "example/text"},
		{ID: "example/missing"},
	}
	result, err := source.Enrich(context.Background(), models)
	if err != nil {
		t.Fatal(err)
	}
	if result.Matched != 2 {
		t.Fatalf("matched = %d, want 2", result.Matched)
	}
	if !result.Models[0].Reasoning ||
		!result.Models[0].CapabilityKnown ||
		!reflect.DeepEqual(result.Models[0].Input, []string{"text", "image"}) {
		t.Fatalf("vision model = %#v", result.Models[0])
	}
	if result.Models[1].Reasoning ||
		!result.Models[1].CapabilityKnown ||
		!reflect.DeepEqual(result.Models[1].Input, []string{"text"}) {
		t.Fatalf("text model = %#v", result.Models[1])
	}
	if result.Models[2].Reasoning ||
		result.Models[2].CapabilityKnown ||
		!reflect.DeepEqual(result.Models[2].Input, []string{"text"}) {
		t.Fatalf("missing model = %#v", result.Models[2])
	}
	if models[0].Input != nil || models[0].Reasoning {
		t.Fatalf("source mutated input models: %#v", models)
	}
}

func TestModelsDevPiCapabilitySourceRejectsInvalidCatalog(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"baseten":`)
		},
	))
	defer server.Close()
	source := modelsDevPiCapabilitySource{
		client: server.Client(), endpoint: server.URL, timeout: time.Second,
	}
	if _, err := source.Enrich(
		context.Background(),
		[]piProviderModel{{ID: "example/model"}},
	); err == nil {
		t.Fatal("expected invalid catalog error")
	}
}

type piCatalogTransport func(*http.Request) (*http.Response, error)

func (f piCatalogTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestPiInstallFiltersOnlyNewIncompatibleChoices(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   []string
	}{
		{"exact ids", 200, `{"data":[
			{"id":"example/action","supported_features":[]},
			{"id":"example/video","output_modalities":["video"]},
			{"id":"example/chat","input_modalities":["image","text"],"supported_features":["tools"]},
			{"id":"example/saved","supported_features":[]},
			{"id":"example/cycle","supported_features":[]},
			{"id":"example/other","supported_features":["tools"]}
		]}`, []string{"example/chat", "example/cycle", "example/missing", "example/saved", "other/action"}},
		{"redirect", 302, "", nil},
		{"missing metadata", 200, `{"data":[{"id":"example/action"}]}`, nil},
		{"invalid", 200, "invalid", nil},
		{"unavailable", 503, "", nil},
		{"empty after filtering", 200, `{"data":[{"id":"example/action","supported_features":[]}]}`, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "settings.json")
			const settings = `{"defaultProvider":"baseten","defaultModel":"example/saved","enabledModels":["baseten/example/cycle:high","baseten/*"]}`
			if err := os.WriteFile(path, []byte(settings), 0600); err != nil {
				t.Fatal(err)
			}
			all := []string{"example/action", "example/chat", "example/cycle", "example/missing", "example/saved", "example/video", "other/action"}
			if tc.want != nil && len(tc.want) == 0 {
				all = all[:1]
			}
			catalog := basetenCLICatalogSource{
				find:    func() (string, error) { return "/usr/local/bin/baseten", nil },
				version: func(string) string { return "baseten 0.3.0" },
				run: func(context.Context, string, ...string) ([]byte, error) {
					var items []map[string]any
					for _, id := range all {
						item := map[string]any{"name": id}
						if tc.name != "exact ids" || id != "example/video" {
							item["context_length"] = 128000
							item["cost_per_million_input_tokens"] = 1
							item["cost_per_million_output_tokens"] = 2
						}
						items = append(items, item)
					}
					return json.Marshal(map[string]any{"items": items})
				},
			}
			store := &fakePiStore{}
			deps := piTestDependencies(catalog, store, map[string]string{"BASETEN_API_KEY": "example-value", "PI_CODING_AGENT_DIR": dir})
			calls := 0
			deps.codingTransport = piCatalogTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Method != "GET" || r.URL.String() != piProviderBaseURL+"/models" || r.Header.Get("Authorization") != "Api-Key example-value" {
					t.Fatal("unexpected catalog request")
				}
				header := make(http.Header)
				header.Set("Location", "https://example.invalid/redirect")
				return &http.Response{StatusCode: tc.status, Header: header, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})
			var stderr strings.Builder
			rc := runPi(context.Background(), []string{"install"}, deps, io.Discard, &stderr)
			if data, err := os.ReadFile(path); err != nil || string(data) != settings {
				t.Fatal("saved settings changed")
			}
			if calls != 1 || strings.Contains(stderr.String(), "example-value") {
				t.Fatal("unexpected catalog credentials or retry")
			}
			if tc.want != nil && len(tc.want) == 0 {
				if rc != 1 || len(store.installRequests) != 0 {
					t.Fatal("empty catalog changed provider")
				}
				return
			}
			if rc != 0 || len(store.installRequests) != 1 {
				t.Fatalf("install failed: %s", stderr.String())
			}
			var got []string
			for _, model := range store.installRequests[0].Provider.Models {
				got = append(got, model.ID)
			}
			want := tc.want
			if want == nil {
				want = all
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("models %v, want %v", got, want)
			}
		})
	}
}

func TestPiInputModalities(t *testing.T) {
	for _, test := range []struct {
		name   string
		source []string
		want   []string
		ok     bool
	}{
		{"text", []string{"text"}, []string{"text"}, true},
		{"image", []string{"text", "image"}, []string{"text", "image"}, true},
		{"unsupported ignored", []string{"text", "audio"}, []string{"text"}, true},
		{"no text", []string{"image"}, nil, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, ok := piInputModalities(test.source)
			if ok != test.ok || !reflect.DeepEqual(got, test.want) {
				t.Fatalf("piInputModalities(%v) = %v, %v; want %v, %v",
					test.source, got, ok, test.want, test.ok)
			}
		})
	}
}
