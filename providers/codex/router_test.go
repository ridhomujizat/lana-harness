package codex

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/router"
)

// REQ-CDX-001, REQ-CDX-004: a router built with the codex kind streams a turn
// through the adapter to a fake backend.
func TestRouterIntegration(t *testing.T) {
	home, _ := testAccount(t)
	t.Setenv("CODEX_HOME", home)

	var mu sync.Mutex
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		path = r.URL.Path
		mu.Unlock()
		startStream(w)
		writeEvent(w, map[string]any{"type": "response.output_text.delta", "delta": "via router"})
		writeEvent(w, map[string]any{"type": "response.completed", "response": map[string]any{}})
	}))
	defer srv.Close()

	oldBase := testBaseURL
	testBaseURL = srv.URL
	defer func() { testBaseURL = oldBase }()

	r, err := router.New(router.Config{})
	if err != nil {
		t.Fatalf("router.New: %v", err)
	}
	defer func() { _ = r.Close() }()
	if names := r.Names(); len(names) != 1 || names[0] != Kind {
		t.Fatalf("names = %v, want the built-in codex account", names)
	}

	stream, target, err := r.StreamChain(context.Background(),
		[]router.Target{{Provider: Kind, Model: "gpt-6.2-sol"}},
		core.ChatRequest{
			Model:    "gpt-6.2-sol",
			System:   "sys",
			Messages: []core.Message{{Role: core.RoleUser, Content: []core.ContentBlock{{Kind: core.BlockText, Text: "hi"}}}},
		},
		core.LLMCallMeta{Source: "turn"}, nil)
	if err != nil {
		t.Fatalf("StreamChain: %v", err)
	}
	if target.Provider != Kind || target.Model != "gpt-6.2-sol" {
		t.Fatalf("target = %+v", target)
	}
	events := collectEvents(t, stream)
	if text := textOf(events); text != "via router" {
		t.Fatalf("text = %q", text)
	}
	mu.Lock()
	defer mu.Unlock()
	if path != "/codex/responses" {
		t.Fatalf("path = %q", path)
	}
}
