package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/ridhomujizat/lana-harness/router"
)

const (
	// codexClientVersion is the client_version the models endpoint expects
	// (wire facts).
	codexClientVersion = "0.172.0"
	// modelCacheTTL is how long the adapter keeps the Codex model list.
	modelCacheTTL = time.Hour
	// maxModelsBody caps the model list response.
	maxModelsBody = 8 << 20
)

// builtinModel is one model of the list built into lana, used when both the
// endpoint and models_cache.json are unavailable (REQ-CDX-006).
type builtinModel struct {
	slug    string
	efforts []string
}

// builtinModels is the fallback list, updated with each release
// (REQ-CDX-006).
var builtinModels = []builtinModel{
	{slug: "gpt-6.2-sol", efforts: []string{"low", "medium", "high", "xhigh"}},
	{slug: "gpt-6.2-astra", efforts: []string{"low", "medium", "high", "xhigh"}},
	{slug: "gpt-6.1-terra", efforts: []string{"low", "medium", "high", "xhigh"}},
	{slug: "gpt-6.1-sol", efforts: []string{"low", "medium", "high", "xhigh"}},
	{slug: "gpt-6-astra", efforts: []string{"low", "medium", "high", "xhigh"}},
	{slug: "gpt-6-sol", efforts: []string{"low", "medium", "high", "xhigh"}},
	{slug: "gpt-6-luna", efforts: []string{"low", "medium", "high", "xhigh"}},
	{slug: "gpt-5.6-luna", efforts: []string{"low", "medium", "high", "xhigh"}},
}

// lowestEffort returns the lowest effort level of a model from the built-in
// list, fallback "low" (REQ-CDX-004, wire facts).
func lowestEffort(model string) string {
	for _, entry := range builtinModels {
		if entry.slug == model && len(entry.efforts) > 0 {
			return entry.efforts[0]
		}
	}
	return "low"
}

// wireModel is one row of GET /codex/models and models_cache.json.
type wireModel struct {
	Slug                     string               `json:"slug"`
	ID                       string               `json:"id"`
	DisplayName              string               `json:"display_name"`
	Visibility               string               `json:"visibility"`
	ContextWindow            int                  `json:"context_window"`
	InputModalities          []string             `json:"input_modalities"`
	SupportedReasoningLevels []wireReasoningLevel `json:"supported_reasoning_levels"`
	DefaultReasoningLevel    string               `json:"default_reasoning_level"`
}

type wireReasoningLevel struct {
	Effort string `json:"effort"`
}

type modelsPayload struct {
	Models []wireModel `json:"models"`
	Data   []wireModel `json:"data"`
}

// ListModels returns the models of GET {base}/codex/models, cached for one
// hour (REQ-CDX-006). On failure it reads <home>/models_cache.json, then the
// list built into lana.
func (a *Adapter) ListModels(ctx context.Context) ([]router.ModelInfo, error) {
	now := a.now()
	a.modelsMu.Lock()
	if !a.modelsAt.IsZero() && now.Sub(a.modelsAt) < modelCacheTTL {
		out := append([]router.ModelInfo(nil), a.models...)
		a.modelsMu.Unlock()
		return out, nil
	}
	a.modelsMu.Unlock()

	listed, err := a.fetchModels(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		listed = a.fileModels()
		if len(listed) == 0 {
			listed = builtinModelList()
		}
	}
	a.modelsMu.Lock()
	a.models = listed
	a.modelsAt = a.now()
	a.modelsMu.Unlock()
	return append([]router.ModelInfo(nil), listed...), nil
}

// fetchModels reads the models endpoint.
func (a *Adapter) fetchModels(ctx context.Context) ([]router.ModelInfo, error) {
	endpoint := a.base + "/codex/models?client_version=" + codexClientVersion
	resp, secrets, err := a.doAuth(ctx, http.MethodGet, endpoint, nil, false)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, a.responseError(resp, secrets...)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxModelsBody))
	if err != nil {
		return nil, err
	}
	return decodeModels(data)
}

// fileModels reads <home>/models_cache.json.
func (a *Adapter) fileModels() []router.ModelInfo {
	data, err := os.ReadFile(filepath.Join(a.home, "models_cache.json"))
	if err != nil {
		return nil
	}
	models, err := decodeModels(data)
	if err != nil {
		return nil
	}
	return models
}

// decodeModels parses a models answer or models_cache.json.
func decodeModels(data []byte) ([]router.ModelInfo, error) {
	var payload modelsPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		var rows []wireModel
		if err := json.Unmarshal(data, &rows); err != nil {
			return nil, fmt.Errorf("codex models: invalid response")
		}
		payload.Models = rows
	}
	rows := payload.Models
	if len(rows) == 0 {
		rows = payload.Data
	}
	return modelInfos(rows), nil
}

// modelInfos converts the wire rows, keeping only visibility "list"
// (REQ-CDX-006).
func modelInfos(rows []wireModel) []router.ModelInfo {
	out := make([]router.ModelInfo, 0, len(rows))
	for _, row := range rows {
		if row.Visibility != "list" {
			continue
		}
		slug := firstNonEmpty(row.Slug, row.ID)
		if slug == "" {
			continue
		}
		name := row.DisplayName
		if name == "" {
			name = slug
		}
		info := router.ModelInfo{
			ID:            slug,
			Name:          "ChatGPT · " + name,
			ContextWindow: row.ContextWindow,
			Vision:        slices.Contains(row.InputModalities, "image"),
			Thinking:      true,
			Source:        "provider",
			DefaultEffort: row.DefaultReasoningLevel,
		}
		for _, level := range row.SupportedReasoningLevels {
			if level.Effort != "" {
				info.Efforts = append(info.Efforts, level.Effort)
			}
		}
		out = append(out, info)
	}
	return out
}

// builtinModelList is the list built into lana (REQ-CDX-006).
func builtinModelList() []router.ModelInfo {
	out := make([]router.ModelInfo, 0, len(builtinModels))
	for _, entry := range builtinModels {
		out = append(out, router.ModelInfo{
			ID:            entry.slug,
			Name:          "ChatGPT · " + entry.slug,
			Thinking:      true,
			Source:        "provider",
			Efforts:       append([]string(nil), entry.efforts...),
			DefaultEffort: "medium",
		})
	}
	return out
}
