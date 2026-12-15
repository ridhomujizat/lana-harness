package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/router"
)

// AC-CDX-002 / REQ-CDX-004: text, reasoning summary, two function calls, and
// usage in one stream, in the same core event order as the openai adapter.
func TestStreamTextReasoningToolsUsage(t *testing.T) {
	adapter, _, _ := newTestAdapter(t, func(w http.ResponseWriter, r *http.Request) {
		startStream(w)
		writeEvent(w, map[string]any{"type": "response.created"})
		writeEvent(w, map[string]any{"type": "response.reasoning_summary_text.delta", "delta": "Let me "})
		writeEvent(w, map[string]any{"type": "response.reasoning_summary_text.delta", "delta": "think."})
		writeEvent(w, map[string]any{
			"type": "response.output_item.done",
			"item": map[string]any{
				"type":              "reasoning",
				"id":                "rs_1",
				"summary":           []any{map[string]any{"type": "summary_text", "text": "Let me think."}},
				"encrypted_content": "enc",
			},
		})
		writeEvent(w, map[string]any{"type": "response.output_text.delta", "delta": "Hello"})
		writeEvent(w, map[string]any{
			"type": "response.output_item.done",
			"item": map[string]any{"type": "function_call", "id": "fc_1", "call_id": "call_1", "name": "read_file", "arguments": `{"path":"a.txt"}`},
		})
		writeEvent(w, map[string]any{
			"type": "response.output_item.done",
			"item": map[string]any{"type": "function_call", "id": "fc_2", "call_id": "call_2", "name": "list", "arguments": `{}`},
		})
		writeEvent(w, map[string]any{
			"type": "response.completed",
			"response": map[string]any{"usage": map[string]any{
				"input_tokens":         100,
				"input_tokens_details": map[string]any{"cached_tokens": 40},
				"output_tokens":        20,
			}},
		})
	}, nil)

	events := runStream(t, adapter)
	signature := reasoningPrefix + `{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"Let me think."}],"encrypted_content":"enc"}`
	want := []core.ChatEvent{
		{Kind: core.ChatThinkingDelta, Text: "Let me "},
		{Kind: core.ChatThinkingDelta, Text: "think."},
		{Kind: core.ChatBlock, Block: core.ContentBlock{Kind: core.BlockThinking, Text: "Let me think.", Signature: signature}},
		{Kind: core.ChatTextDelta, Text: "Hello"},
		{Kind: core.ChatBlock, Block: core.ContentBlock{Kind: core.BlockToolUse, ID: "call_1", Name: "read_file", Input: json.RawMessage(`{"path":"a.txt"}`)}},
		{Kind: core.ChatBlock, Block: core.ContentBlock{Kind: core.BlockToolUse, ID: "call_2", Name: "list", Input: json.RawMessage(`{}`)}},
		{Kind: core.ChatUsage, Usage: core.Usage{InputTokens: 100, OutputTokens: 20, CachedInputTokens: 40}},
		{Kind: core.ChatStop, StopReason: "tool_use"},
	}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("events =\n%#v\nwant\n%#v", events, want)
	}
}

// REQ-CDX-004: a text-only answer stops end_turn.
func TestStreamTextOnlyStopEndTurn(t *testing.T) {
	adapter, _, _ := newTestAdapter(t, func(w http.ResponseWriter, r *http.Request) {
		startStream(w)
		writeEvent(w, map[string]any{"type": "response.output_text.delta", "delta": "done"})
		writeEvent(w, map[string]any{"type": "response.completed", "response": map[string]any{}})
	}, nil)
	events := runStream(t, adapter)
	last := events[len(events)-1]
	if last.Kind != core.ChatStop || last.StopReason != "end_turn" {
		t.Fatalf("last event = %+v", last)
	}
}

// REQ-CDX-005: a stream cut before response.completed is retryable.
func TestStreamCutBeforeCompletionIsRetryable(t *testing.T) {
	adapter, _, _ := newTestAdapter(t, func(w http.ResponseWriter, r *http.Request) {
		startStream(w)
		writeEvent(w, map[string]any{"type": "response.output_text.delta", "delta": "partial"})
	}, nil)
	stream, err := adapter.Stream(context.Background(), core.ChatRequest{Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	got := collectError(t, stream)
	var pe *core.ProviderError
	if !errors.As(got, &pe) || pe.Class != "network" {
		t.Fatalf("err = %v, want network", got)
	}
}

// REQ-CDX-003 / AC-CDX-003: a 401 refreshes once and the retry succeeds with
// the new access token.
func TestStreamRefreshesOn401AndRetries(t *testing.T) {
	home, oldAccess := testAccount(t)
	newAccess := tokenJWT(t, time.Now().Add(2*time.Hour), nil)
	id := fakeJWT(t, map[string]any{"email": "owner@example.com"})

	var tokenHits atomic.Int64
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokenHits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id_token":      id,
			"access_token":  newAccess,
			"refresh_token": "rt_new",
		})
	}))
	defer tokenSrv.Close()

	var mu sync.Mutex
	var authorizations []string
	var responseHits atomic.Int64
	responseSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		responseHits.Add(1)
		mu.Lock()
		authorizations = append(authorizations, r.Header.Get("Authorization"))
		mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+newAccess {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"detail":"Unauthorized"}`)
			return
		}
		startStream(w)
		writeEvent(w, map[string]any{"type": "response.output_text.delta", "delta": "ok"})
		writeEvent(w, map[string]any{"type": "response.completed", "response": map[string]any{}})
	}))
	defer responseSrv.Close()

	adapter, err := NewAdapter("codex", Config{Home: home, baseURL: responseSrv.URL, tokenURL: tokenSrv.URL})
	if err != nil {
		t.Fatal(err)
	}
	events := collectEvents(t, mustStream(t, adapter))
	if text := textOf(events); text != "ok" {
		t.Fatalf("text = %q", text)
	}
	if tokenHits.Load() != 1 || responseHits.Load() != 2 {
		t.Fatalf("token hits = %d, response hits = %d; want 1 and 2", tokenHits.Load(), responseHits.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(authorizations) != 2 || authorizations[0] != "Bearer "+oldAccess || authorizations[1] != "Bearer "+newAccess {
		t.Fatalf("authorizations = %v", authorizations)
	}
}

// REQ-CDX-005: a second 401 is the auth class and no error carries a token.
func TestStreamSecond401IsAuthWithoutToken(t *testing.T) {
	home, oldAccess := testAccount(t)
	newAccess := tokenJWT(t, time.Now().Add(2*time.Hour), nil)
	id := fakeJWT(t, map[string]any{"email": "owner@example.com"})
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"id_token": id, "access_token": newAccess, "refresh_token": "rt_new"})
	}))
	defer tokenSrv.Close()

	responseSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		// A hostile body that echoes both tokens must not reach the error.
		_, _ = fmt.Fprintf(w, `{"detail":"Unauthorized %s %s"}`, oldAccess, newAccess)
	}))
	defer responseSrv.Close()

	adapter, err := NewAdapter("codex", Config{Home: home, baseURL: responseSrv.URL, tokenURL: tokenSrv.URL})
	if err != nil {
		t.Fatal(err)
	}
	_, err = adapter.Stream(context.Background(), core.ChatRequest{Model: "m"})
	var pe *core.ProviderError
	if !errors.As(err, &pe) || pe.Class != "auth" {
		t.Fatalf("err = %v, want auth", err)
	}
	assertNoSecrets(t, err, oldAccess, newAccess, "rt_new")
}

// REQ-CDX-005: 429 usage_limit_reached is quota with the reset time.
func TestStream429UsageLimitIsQuotaWithReset(t *testing.T) {
	reset := time.Now().Add(2 * time.Hour).Unix()
	adapter, _, _ := newTestAdapter(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]any{
				"type":                 "usage_limit_reached",
				"plan_type":            "plus",
				"resets_at":            reset,
				"limit_window_minutes": 300,
			},
		})
	}, nil)
	_, err := adapter.Stream(context.Background(), core.ChatRequest{Model: "m"})
	var pe *core.ProviderError
	if !errors.As(err, &pe) || pe.Class != core.ErrorClassQuota {
		t.Fatalf("err = %v, want quota", err)
	}
	if pe.RetryAfter < 90*time.Minute || pe.RetryAfter > 2*time.Hour {
		t.Fatalf("RetryAfter = %v, want about 2h", pe.RetryAfter)
	}
}

// REQ-CDX-005: the HTTP error classes mirror the openai adapter.
func TestClassifyHTTP(t *testing.T) {
	reset := time.Now().Add(time.Hour).Unix()
	cases := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"unauthorized", 401, `{"detail":"Unauthorized"}`, "auth"},
		{"not found", 404, ``, core.ErrorClassNotFound},
		{"model not found", 400, `{"error":{"code":"model_not_found","message":"model x is not supported"}}`, core.ErrorClassNotFound},
		{"usage limit", 429, fmt.Sprintf(`{"error":{"type":"usage_limit_reached","resets_at":%d}}`, reset), core.ErrorClassQuota},
		{"not included", 429, `{"error":{"type":"usage_not_included"}}`, "auth"},
		{"insufficient quota", 429, `{"error":{"code":"insufficient_quota"}}`, core.ErrorClassQuota},
		{"other 429", 429, `{"error":{"type":"rate_limit_exceeded"}}`, "rate_limit"},
		{"server", 503, ``, "server"},
		{"client", 422, ``, "client"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyHTTP(tc.status, []byte(tc.body), time.Now())
			if got.Class != tc.want {
				t.Fatalf("class = %q, want %q (%+v)", got.Class, tc.want, got)
			}
		})
	}
}

// REQ-CDX-002: an API-key auth.json is the sign-in message, without a token.
func TestStreamNotSignedIn(t *testing.T) {
	home := t.TempDir()
	writeAuthFile(t, home, map[string]any{"OPENAI_API_KEY": "sk-fake", "auth_mode": "apikey"})
	adapter, err := NewAdapter("codex", Config{Home: home, baseURL: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = adapter.Stream(context.Background(), core.ChatRequest{Model: "m"})
	var pe *core.ProviderError
	if !errors.As(err, &pe) || pe.Class != "auth" {
		t.Fatalf("err = %v, want auth", err)
	}
	want := "Codex account codex is not signed in. Sign in on the Router page."
	if pe.Message != want {
		t.Fatalf("message = %q, want %q", pe.Message, want)
	}
	assertNoSecrets(t, err, "sk-fake")
}

// REQ-CDX-007: response headers update the primary and secondary windows.
func TestLimitsFromHeaders(t *testing.T) {
	resetPrimary := time.Now().Add(time.Hour).Unix()
	resetSecondary := time.Now().Add(7 * 24 * time.Hour).Unix()
	var mu sync.Mutex
	var updates []router.LimitUpdate
	adapter, _, _ := newTestAdapter(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("x-codex-primary-used-percent", "42.5")
		w.Header().Set("x-codex-primary-window-minutes", "300")
		w.Header().Set("x-codex-primary-reset-at", fmt.Sprintf("%d", resetPrimary))
		w.Header().Set("x-codex-secondary-used-percent", "10")
		w.Header().Set("x-codex-secondary-window-minutes", "10080")
		w.Header().Set("x-codex-secondary-reset-at", fmt.Sprintf("%d", resetSecondary))
		startStream(w)
		writeEvent(w, map[string]any{"type": "response.completed", "response": map[string]any{}})
	}, func(cfg *Config) {
		cfg.Limits = func(update router.LimitUpdate) {
			mu.Lock()
			updates = append(updates, update)
			mu.Unlock()
		}
	})
	runStream(t, adapter)

	mu.Lock()
	defer mu.Unlock()
	if len(updates) != 1 {
		t.Fatalf("updates = %d, want 1", len(updates))
	}
	if !updates[0].MergeWindows || updates[0].Kind != Kind {
		t.Fatalf("update = %+v", updates[0])
	}
	windows := updates[0].Windows
	if len(windows) != 2 {
		t.Fatalf("windows = %+v", windows)
	}
	if windows[0].Type != windowPrimary || windows[0].Label != "5h" || windows[0].Utilization == nil || *windows[0].Utilization != 0.425 || windows[0].Source != router.WindowSourceStream {
		t.Fatalf("primary = %+v", windows[0])
	}
	if windows[1].Type != windowSecondary || windows[1].Label != "weekly" || windows[1].Utilization == nil || *windows[1].Utilization != 0.1 {
		t.Fatalf("secondary = %+v", windows[1])
	}
	if windows[0].ResetsAt == nil || windows[0].ResetsAt.Unix() != resetPrimary {
		t.Fatalf("primary reset = %v", windows[0].ResetsAt)
	}
	if windows[1].ResetsAt == nil || windows[1].ResetsAt.Unix() != resetSecondary {
		t.Fatalf("secondary reset = %v", windows[1].ResetsAt)
	}
}

// REQ-CDX-004: the request carries the wire-fact headers.
func TestStreamHeaders(t *testing.T) {
	var mu sync.Mutex
	var header http.Header
	adapter, _, access := newTestAdapter(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		header = r.Header.Clone()
		mu.Unlock()
		startStream(w)
		writeEvent(w, map[string]any{"type": "response.completed", "response": map[string]any{}})
	}, nil)
	runStream(t, adapter)

	mu.Lock()
	defer mu.Unlock()
	if got := header.Get("Authorization"); got != "Bearer "+access {
		t.Fatalf("Authorization = %q", got)
	}
	if got := header.Get("chatgpt-account-id"); got != "acct-test" {
		t.Fatalf("chatgpt-account-id = %q", got)
	}
	if got := header.Get("originator"); got != "lana" {
		t.Fatalf("originator = %q", got)
	}
	if got := header.Get("User-Agent"); got != userAgent {
		t.Fatalf("User-Agent = %q", got)
	}
	if got := header.Get("Accept"); got != "text/event-stream" {
		t.Fatalf("Accept = %q", got)
	}
	if got := header.Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q", got)
	}
}

func mustStream(t *testing.T, adapter *Adapter) core.ChatStream {
	t.Helper()
	stream, err := adapter.Stream(context.Background(), core.ChatRequest{
		Model:    "gpt-6.2-sol",
		Messages: []core.Message{{Role: core.RoleUser, Content: []core.ContentBlock{{Kind: core.BlockText, Text: "hi"}}}},
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	return stream
}

func textOf(events []core.ChatEvent) string {
	var text string
	for _, event := range events {
		if event.Kind == core.ChatTextDelta {
			text += event.Text
		}
	}
	return text
}
