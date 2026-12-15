package router

import (
	"reflect"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
)

// useCodexKind registers a fake adapter for kind codex for one test. RegisterKind
// panics on a duplicate and is process-wide, so the test writes the package
// table directly and removes the kind when it ends.
func useCodexKind(t *testing.T) {
	t.Helper()
	registerTestKind(t, core.CodexKind, func(name string, cfg core.ProviderConfig, deps Deps) (Adapter, error) {
		return &fakeAdapter{name: name, b: &fakeBehavior{}, deps: deps}, nil
	})
}

func registerTestKind(t *testing.T, kind string, f Factory) {
	t.Helper()
	kindsMu.Lock()
	if _, ok := kinds[kind]; ok {
		kindsMu.Unlock()
		t.Fatalf("kind %q is already registered", kind)
	}
	kinds[kind] = f
	kindsMu.Unlock()
	t.Cleanup(func() {
		kindsMu.Lock()
		delete(kinds, kind)
		kindsMu.Unlock()
	})
}

// REQ-CDX-001: the built-in codex account exists without a config table, is an
// API connection, and has no default API key.
func TestCodexBuiltinWithoutConfig(t *testing.T) {
	useCodexKind(t)
	h := newHarness(t, Config{})
	if got := h.r.Names(); !reflect.DeepEqual(got, []string{Codex}) {
		t.Fatalf("names = %v", got)
	}
	if kind, ok := h.r.Kind(Codex); !ok || kind != core.CodexKind {
		t.Fatalf("kind = %q %v", kind, ok)
	}
	if h.r.Disabled(Codex) {
		t.Fatal("built-in codex is disabled")
	}
	if env := EffectiveKeyEnv(core.ProviderConfig{Kind: core.CodexKind}, Codex); env != "" {
		t.Fatalf("default key env = %q", env)
	}
	if chain, err := h.r.Resolve("codex/gpt-6.2-sol"); err != nil || len(chain) != 1 || chain[0].Provider != Codex {
		t.Fatalf("resolve = %v, %v", chain, err)
	}
}

// REQ-CDX-001, REQ-CDX-005: all codex accounts share one pool (its base URL is
// empty), and the built-in account comes first.
func TestCodexPoolBuiltinFirst(t *testing.T) {
	useCodexKind(t)
	h := newHarness(t, Config{Providers: map[string]core.ProviderConfig{
		"codex-2": {Kind: core.CodexKind},
	}})
	want := []string{Codex, "codex-2"}
	if got := h.r.APIPool(Codex); !reflect.DeepEqual(got, want) {
		t.Fatalf("pool from built-in = %v", got)
	}
	if got := h.r.APIPool("codex-2"); !reflect.DeepEqual(got, want) {
		t.Fatalf("pool from named = %v", got)
	}
}

// REQ-CDX-001: a disabled built-in codex account is left out of its pool.
func TestCodexDisabledBuiltinExcluded(t *testing.T) {
	useCodexKind(t)
	h := newHarness(t, Config{Providers: map[string]core.ProviderConfig{
		Codex:     {Kind: core.CodexKind, Disabled: true},
		"codex-2": {Kind: core.CodexKind},
	}})
	if !h.r.Disabled(Codex) {
		t.Fatal("built-in codex is not disabled")
	}
	if got := h.r.APIPool("codex-2"); got != nil {
		t.Fatalf("pool = %v, want nil (one connection left)", got)
	}
	if got := h.r.APIPool(Codex); got != nil {
		t.Fatalf("disabled pool = %v", got)
	}
}

// REQ-CDX-001: [providers.codex] holds the built-in account's settings; it may
// omit kind, but never takes a home or another kind.
func TestCodexBuiltinSettings(t *testing.T) {
	useCodexKind(t)
	h := newHarness(t, Config{Providers: map[string]core.ProviderConfig{
		Codex: {Label: "Mine", Disabled: true, Priority: intPtr(7)},
	}})
	cfg := h.r.Config().Providers[Codex]
	if kind, ok := h.r.Kind(Codex); !ok || kind != core.CodexKind {
		t.Fatalf("kind = %q %v", kind, ok)
	}
	if cfg.Kind != core.CodexKind || cfg.Label != "Mine" || !cfg.Disabled || cfg.Priority == nil || *cfg.Priority != 7 {
		t.Fatalf("config = %+v", cfg)
	}
	if _, err := New(Config{Providers: map[string]core.ProviderConfig{Codex: {Kind: core.CodexKind, Home: "/x"}}}); err == nil || !strings.Contains(err.Error(), "not allowed for the built-in account") {
		t.Fatalf("home: err = %v", err)
	}
	if _, err := New(Config{Providers: map[string]core.ProviderConfig{Codex: {Kind: "openai"}}}); err == nil || !strings.Contains(err.Error(), "codex is built in") {
		t.Fatalf("kind: err = %v", err)
	}
}

// REQ-CDX-001: without the Codex adapter the built-in account is skipped.
func TestCodexBuiltinSkippedWithoutKind(t *testing.T) {
	h := newHarness(t, Config{})
	for _, name := range h.r.Names() {
		if name == Codex {
			t.Fatalf("names = %v", h.r.Names())
		}
	}
}

// REQ-CDX-001: a Codex account has no API key, so the boot check skips it even
// when a config names one.
func TestCodexNoBootKeyCheck(t *testing.T) {
	if misses := missingSecrets(core.Config{
		Providers: map[string]core.ProviderConfig{"codex-2": {Kind: core.CodexKind, APIKeyEnv: "CODEX_KEY"}},
		Knowledge: core.KnowledgeConfig{EmbeddingProvider: "codex-2"},
	}, nil); len(misses) != 0 {
		t.Fatalf("missingSecrets = %+v", misses)
	}
}
