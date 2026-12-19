package pricing

import (
	"encoding/json"
	"testing"
	"time"
)

func TestCodingCapabilities(t *testing.T) {
	tests := []struct {
		name, fields string
		incompatible bool
	}{
		{"omitted", `{}`, false},
		{"null", `{"input_modalities":null,"output_modalities":null,"supported_features":null}`, false},
		{"mixed and normalized", `{"input_modalities":[" IMAGE "," Text "],"output_modalities":["TEXT"],"supported_features":[" TOOLS "]}`, false},
		{"input negative", `{"input_modalities":["audio"]}`, true},
		{"output negative", `{"output_modalities":["video"]}`, true},
		{"features empty", `{"supported_features":[]}`, true},
		{"input empty", `{"input_modalities":[]}`, true},
		{"output empty", `{"output_modalities":[]}`, true},
		{"scalar", `{"input_modalities":"audio","output_modalities":12,"supported_features":{}}`, false},
		{"non-string", `{"input_modalities":["audio",2],"output_modalities":[false],"supported_features":[null]}`, false},
		{"blank", `{"input_modalities":["audio"," "],"output_modalities":[""],"supported_features":["reasoning"," "]}`, false},
		{"independent input negative", `{"input_modalities":["audio"],"supported_features":[null]}`, true},
		{"independent features negative", `{"input_modalities":{},"output_modalities":null,"supported_features":[]}`, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Exercise anonymous embedding: an unmarshaler on the embedded struct
			// would accidentally swallow identity and pricing fields in catalog rows.
			var row struct {
				CodingCapabilities
				ID string `json:"id"`
			}
			body := `{"id":"example/model"}`
			if tt.fields != "{}" {
				body = `{"id":"example/model",` + tt.fields[1:]
			}
			if err := json.Unmarshal([]byte(body), &row); err != nil {
				t.Fatal(err)
			}
			if row.ID != "example/model" {
				t.Fatal("embedded capabilities swallowed identity")
			}
			if got := row.Incompatible(); got != tt.incompatible {
				t.Fatalf("Incompatible()=%t, want %t", got, tt.incompatible)
			}
		})
	}
}

func TestCodingCapabilitiesCatalogRefreshAndCache(t *testing.T) {
	const id = "example/model"
	now := time.Unix(100, 0).UTC()
	p := NewWithPrices(nil)
	replace := func(fields string) {
		t.Helper()
		if err := p.ReplaceBasetenCatalog([]byte(`{"data":[{"id":"example/model","pricing":{"prompt":0.000001,"completion":0.000002}`+fields+`}]}`), "baseten_v1_models", now, ""); err != nil {
			t.Fatal(err)
		}
	}
	assertDecision := func(p *Pricing, want bool) {
		t.Helper()
		record, ok := p.Capture().Model(ProviderBaseten, id)
		if !ok || record.CodingIncompatible != want {
			t.Fatalf("record found=%t incompatible=%t, want %t", ok, record.CodingIncompatible, want)
		}
	}
	replace(`,"supported_features":[]`)
	assertDecision(p, true)
	first := p.Capture()
	quote := p.Quote(ProviderBaseten, id)
	if !quote.Priced || quote.Price.Prompt != 1 || quote.Price.Completion != 2 {
		t.Fatalf("capability parsing lost pricing: %+v", quote)
	}
	if err := p.ReplaceProviderAvailability(ProviderBaseten, []AvailabilityModel{{CanonicalModelID: id, DisplayName: "Example"}}, "baseten_model_apis", now, "availability"); err != nil {
		t.Fatal(err)
	}
	assertDecision(p, true)
	record, _ := p.Capture().Model(ProviderBaseten, id)
	if record.Availability.Account == nil || record.DisplayName != "Example" {
		t.Fatal("capabilities interfered with account availability or display")
	}
	cache, err := p.Capture().ExportProviderCache(ProviderBaseten)
	if err != nil {
		t.Fatal(err)
	}
	restored := NewWithPrices(nil)
	if err := restored.ImportProviderCache(cache); err != nil {
		t.Fatal(err)
	}
	assertDecision(restored, true)
	for _, fields := range []string{``, `,"supported_features":["tools"]`} {
		replace(fields)
		assertDecision(p, false)
		if p.Capture().BasetenMetadata().Revision == first.BasetenMetadata().Revision {
			t.Fatal("capability-only refresh did not change revision")
		}
		record, _ := first.Model(ProviderBaseten, id)
		if !record.CodingIncompatible {
			t.Fatal("refresh mutated captured snapshot")
		}
	}
	// A live unknown observation must override an incompatible cached record.
	if err := restored.ReplaceBasetenCatalog([]byte(`{"data":[{"id":"example/model"}]}`), "baseten_v1_models", now, ""); err != nil {
		t.Fatal(err)
	}
	assertDecision(restored, false)
	if err := restored.ReplaceBasetenCatalog([]byte(`{"data":[{"id":"example/model","supported_features":[]}]}`), "baseten_v1_models", now, ""); err != nil {
		t.Fatal(err)
	}
	assertDecision(restored, true)
	if err := restored.ReplaceBasetenCatalog([]byte(`{"data":[{"id":"example/different"}]}`), "baseten_v1_models", now, ""); err != nil {
		t.Fatal(err)
	}
	assertDecision(restored, false)
	// A legacy cache has no boolean. Recompute its envelope checksum exactly as
	// an older writer would, then ensure it remains readable and eligible.
	var envelope providerCacheEnvelope
	if err := json.Unmarshal(cache, &envelope); err != nil {
		t.Fatal(err)
	}
	for key, record := range envelope.Models {
		record.CodingIncompatible = false
		envelope.Models[key] = record
	}
	envelope.ContentSHA256, err = cachedModelsSHA256(envelope.Models)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	old := NewWithPrices(nil)
	if err := old.ImportProviderCache(legacy); err != nil {
		t.Fatal(err)
	}
	assertDecision(old, false)
}
