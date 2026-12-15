package codex

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
)

// REQ-CDX-006 / AC-CDX-005: the models endpoint keeps only visibility list,
// maps the fields, and is cached for one hour.
func TestListModelsEndpoint(t *testing.T) {
	var mu sync.Mutex
	var query string
	var hits atomic.Int64
	adapter, _, _ := newTestAdapter(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/codex/models" {
			t.Errorf("path = %q", r.URL.Path)
		}
		mu.Lock()
		query = r.URL.RawQuery
		mu.Unlock()
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"models": []any{
			map[string]any{"slug": "hidden", "visibility": "hidden"},
			map[string]any{
				"slug":             "gpt-6.2-sol",
				"display_name":     "GPT-6.2 Sol",
				"visibility":       "list",
				"context_window":   400000,
				"input_modalities": []string{"text", "image"},
				"supported_reasoning_levels": []any{
					map[string]any{"effort": "low"},
					map[string]any{"effort": "high"},
				},
				"default_reasoning_level": "high",
			},
		}})
	}, nil)

	models, err := adapter.ListModels(context.Background())
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	if len(models) != 1 {
		t.Fatalf("models = %+v", models)
	}
	want := []string{"gpt-6.2-sol", "ChatGPT · GPT-6.2 Sol"}
	got := models[0]
	if got.ID != want[0] || got.Name != want[1] || got.ContextWindow != 400000 || !got.Vision || !got.Thinking ||
		got.Source != "provider" || got.DefaultEffort != "high" || !reflect.DeepEqual(got.Efforts, []string{"low", "high"}) {
		t.Fatalf("model = %+v", got)
	}
	mu.Lock()
	if query != "client_version="+codexClientVersion {
		t.Fatalf("query = %q", query)
	}
	mu.Unlock()

	if _, err := adapter.ListModels(context.Background()); err != nil {
		t.Fatalf("cached ListModels: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("endpoint hits = %d, want 1 (cached)", hits.Load())
	}
}

// REQ-CDX-006 / AC-CDX-005: a failed endpoint falls back to
// <home>/models_cache.json.
func TestListModelsCacheFileFallback(t *testing.T) {
	home, _ := testAccount(t)
	cache := map[string]any{"models": []any{
		map[string]any{
			"slug":             "gpt-6.1-sol",
			"visibility":       "list",
			"context_window":   200000,
			"input_modalities": []string{"text"},
			"supported_reasoning_levels": []any{
				map[string]any{"effort": "medium"},
			},
			"default_reasoning_level": "medium",
		},
		map[string]any{"slug": "secret", "visibility": "hide"},
	}}
	data, _ := json.Marshal(cache)
	if err := os.WriteFile(filepath.Join(home, "models_cache.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	adapter, err := NewAdapter("codex", Config{Home: home, baseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	models, err := adapter.ListModels(context.Background())
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	if len(models) != 1 || models[0].ID != "gpt-6.1-sol" || models[0].ContextWindow != 200000 ||
		models[0].Vision || !reflect.DeepEqual(models[0].Efforts, []string{"medium"}) || models[0].DefaultEffort != "medium" {
		t.Fatalf("models = %+v", models)
	}
}

// REQ-CDX-006 / AC-CDX-005: a missing cache file falls back to the list built
// into lana.
func TestListModelsBuiltinFallback(t *testing.T) {
	home, _ := testAccount(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	adapter, err := NewAdapter("codex", Config{Home: home, baseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	models, err := adapter.ListModels(context.Background())
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	if len(models) != len(builtinModels) {
		t.Fatalf("models = %d, want %d", len(models), len(builtinModels))
	}
	first := models[0]
	if first.ID != builtinModels[0].slug || first.Name != "ChatGPT · "+builtinModels[0].slug ||
		!first.Thinking || first.Source != "provider" || first.DefaultEffort != "medium" ||
		!reflect.DeepEqual(first.Efforts, []string{"low", "medium", "high", "xhigh"}) {
		t.Fatalf("first model = %+v", first)
	}
	if lowestEffort("gpt-6.2-sol") != "low" || lowestEffort("unknown") != "low" {
		t.Fatalf("lowestEffort = %q / %q", lowestEffort("gpt-6.2-sol"), lowestEffort("unknown"))
	}
}
