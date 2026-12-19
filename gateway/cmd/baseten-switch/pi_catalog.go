package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/basetenlabs/baseten-switch/gateway/internal/pricing"
)

// Pi runs without a gateway. Consult the same inference catalog using the
// direct provider credential only on the fixed Baseten origin. This request
// must never follow a redirect or share headers with the public metadata fetch.
func piCodingExclusions(ctx context.Context, transport http.RoundTripper, key, agentDir string) (map[string]bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, piProviderBaseURL+"/models", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Api-Key "+key)
	client := &http.Client{
		Transport:     transport,
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	catalog := pricing.NewWithPrices(nil)
	if err := catalog.HydrateFromRequest(client, req, ""); err != nil {
		return nil, err
	}
	snapshot := catalog.Capture()
	saved, err := piSavedModels(agentDir)
	if err != nil {
		return nil, err
	}
	excluded := make(map[string]bool)
	for _, record := range snapshot.Models(pricing.ProviderBaseten) {
		id := record.CanonicalModelID
		if record.CodingIncompatible && !saved[id] {
			excluded[id] = true
		}
	}
	return excluded, nil
}

// Keep the current default and explicit cycling selections on reinstall.
// Broad patterns still apply to the newly eligible catalog.
func piSavedModels(agentDir string) (map[string]bool, error) {
	data, err := os.ReadFile(filepath.Join(agentDir, "settings.json"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var settings struct {
		DefaultProvider string   `json:"defaultProvider"`
		DefaultModel    string   `json:"defaultModel"`
		EnabledModels   []string `json:"enabledModels"`
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		return nil, err
	}
	saved := make(map[string]bool)
	if settings.DefaultProvider == "" || settings.DefaultProvider == piProviderID {
		saved[settings.DefaultModel] = true
	}
	for _, name := range settings.EnabledModels {
		name, _, _ = strings.Cut(name, ":")
		saved[strings.TrimPrefix(name, piProviderID+"/")] = true
	}
	return saved, nil
}

type modelsDevPiCapabilitySource struct {
	client   *http.Client
	endpoint string
	timeout  time.Duration
	now      func() time.Time
}

func newModelsDevPiCapabilitySource() piCapabilitySource {
	return modelsDevPiCapabilitySource{
		client:   &http.Client{},
		endpoint: pricing.ModelsDevURL,
		timeout:  pricing.ModelsDevFetchTimeout,
		now:      time.Now,
	}
}

func (s modelsDevPiCapabilitySource) Enrich(
	ctx context.Context,
	models []piProviderModel,
) (piCapabilityEnrichment, error) {
	timeout := s.timeout
	if timeout <= 0 {
		timeout = pricing.ModelsDevFetchTimeout
	}
	fetchCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	result, err := pricing.FetchModelsDev(
		fetchCtx,
		s.client,
		s.endpoint,
		"",
		pricing.ModelsDevMaxResponseBytes,
	)
	if err != nil {
		return piCapabilityEnrichment{}, err
	}
	if result.NotModified {
		return piCapabilityEnrichment{}, fmt.Errorf(
			"models.dev returned not-modified without a local candidate",
		)
	}
	capturedAt := time.Now().UTC()
	if s.now != nil {
		capturedAt = s.now().UTC()
	}
	catalog := pricing.New()
	if err := catalog.ReplaceModelsDev(
		result.Body,
		capturedAt,
		result.ETag,
	); err != nil {
		return piCapabilityEnrichment{}, err
	}
	snapshot := catalog.Capture()
	enriched := make([]piProviderModel, len(models))
	matched := 0
	for index, model := range models {
		enriched[index] = model
		enriched[index].Input = []string{"text"}
		reasoning, reasoningKnown := snapshot.ModelReasoning(
			pricing.ProviderBaseten,
			model.ID,
		)
		if reasoningKnown {
			enriched[index].Reasoning = reasoning.Supported
		}
		modalities, modalitiesKnown := snapshot.ModelInputModalities(
			pricing.ProviderBaseten,
			model.ID,
		)
		if projected, ok := piInputModalities(modalities); modalitiesKnown && ok {
			enriched[index].Input = projected
		} else {
			modalitiesKnown = false
		}
		enriched[index].CapabilityKnown = reasoningKnown && modalitiesKnown
		if enriched[index].CapabilityKnown {
			matched++
		}
	}
	return piCapabilityEnrichment{
		Models:  enriched,
		Matched: matched,
	}, nil
}

func piInputModalities(source []string) ([]string, bool) {
	projected := make([]string, 0, 2)
	hasText := false
	for _, modality := range source {
		switch modality {
		case "text":
			hasText = true
			projected = append(projected, modality)
		case "image":
			projected = append(projected, modality)
		}
	}
	if !hasText {
		return nil, false
	}
	return projected, true
}
