package pricing

import (
	"encoding/json"
	"strings"
)

// CodingCapabilities retains optional provider declarations without rejecting
// a model when individual capability fields have an unfamiliar shape.
// Embed it in catalog rows to share the text and tools eligibility rule.
type CodingCapabilities struct {
	InputModalities   json.RawMessage `json:"input_modalities,omitempty"`
	OutputModalities  json.RawMessage `json:"output_modalities,omitempty"`
	SupportedFeatures json.RawMessage `json:"supported_features,omitempty"`
}

// Incompatible reports only explicit, well-formed declarations that lack a
// required coding capability. Unknown fields do not mask independent negatives.
func (c CodingCapabilities) Incompatible() bool {
	return capabilityListExcludes(c.InputModalities, "text") ||
		capabilityListExcludes(c.OutputModalities, "text") ||
		capabilityListExcludes(c.SupportedFeatures, "tools")
}

func capabilityListExcludes(raw json.RawMessage, required string) bool {
	var values []json.RawMessage
	if json.Unmarshal(raw, &values) != nil || values == nil {
		return false
	}
	found := false
	for _, value := range values {
		var member string
		if json.Unmarshal(value, &member) != nil || strings.TrimSpace(member) == "" {
			return false
		}
		if strings.EqualFold(strings.TrimSpace(member), required) {
			found = true
		}
	}
	return !found
}
