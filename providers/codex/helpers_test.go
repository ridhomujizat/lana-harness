package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
)

// TestMain points every home at a scratch folder so no test can read the
// owner's real ~/.codex (spec 87 acceptance).
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "lana-codex-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "temp dir:", err)
		os.Exit(1)
	}
	for name, path := range map[string]string{
		"CODEX_HOME": filepath.Join(dir, "codex-home"),
		"HOME":       filepath.Join(dir, "home"),
		"LANA_HOME":  filepath.Join(dir, "lana"),
	} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			fmt.Fprintln(os.Stderr, "mkdir:", err)
			os.Exit(1)
		}
		if err := os.Setenv(name, path); err != nil {
			fmt.Fprintln(os.Stderr, "setenv:", err)
			os.Exit(1)
		}
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// testAccount creates a scratch CODEX_HOME with a ChatGPT login and returns
// it with the access token.
func testAccount(t *testing.T) (string, string) {
	t.Helper()
	home := t.TempDir()
	access := tokenJWT(t, time.Now().Add(time.Hour), nil)
	id := fakeJWT(t, map[string]any{"email": "owner@example.com"})
	writeAuthFile(t, home, chatgptAuth(id, access, "rt_test", "acct-test"))
	return home, access
}

// newTestAdapter builds an adapter against handler, with a scratch login.
func newTestAdapter(t *testing.T, handler http.HandlerFunc, mutate func(*Config)) (*Adapter, *httptest.Server, string) {
	t.Helper()
	home, access := testAccount(t)
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	cfg := Config{Home: home, baseURL: srv.URL, StreamIdleTimeout: "5s"}
	if mutate != nil {
		mutate(&cfg)
	}
	adapter, err := NewAdapter("codex", cfg)
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	return adapter, srv, access
}

func collectEvents(t *testing.T, stream core.ChatStream) []core.ChatEvent {
	t.Helper()
	var events []core.ChatEvent
	for event, err := range stream {
		if err != nil {
			t.Fatalf("stream error: %v", err)
		}
		events = append(events, event)
	}
	return events
}

func collectError(t *testing.T, stream core.ChatStream) error {
	t.Helper()
	var got error
	for _, err := range stream {
		if err != nil {
			got = err
		}
	}
	return got
}

// writeEvent writes one SSE data event.
func writeEvent(w http.ResponseWriter, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
}

func streamHeader(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream")
}

// startStream begins a 200 SSE answer. The handler must call the returned
// function after the events.
func startStream(w http.ResponseWriter) {
	streamHeader(w)
}

func runStream(t *testing.T, adapter *Adapter) []core.ChatEvent {
	t.Helper()
	stream, err := adapter.Stream(context.Background(), core.ChatRequest{
		Model:    "gpt-6.2-sol",
		System:   "sys",
		Messages: []core.Message{{Role: core.RoleUser, Content: []core.ContentBlock{{Kind: core.BlockText, Text: "hi"}}}},
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	return collectEvents(t, stream)
}
