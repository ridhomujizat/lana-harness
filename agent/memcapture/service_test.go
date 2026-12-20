package memcapture

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/agenthome"
	"github.com/ridhomujizat/lana-harness/store/memstore"
)

type fakeLLM struct{ provider core.Provider }

func (f fakeLLM) Provider(string) (core.Provider, bool) { return f.provider, true }
func (f fakeLLM) Names() []string                       { return []string{"mock"} }

// fakeProvider is a scripted provider. A non-nil gate blocks Stream until it is
// closed, so a test can hold a pass in flight.
type fakeProvider struct {
	mu      sync.Mutex
	text    string
	toolUse bool
	err     error
	gate    chan struct{}
	calls   int
	last    core.ChatRequest
}

func (p *fakeProvider) Stream(ctx context.Context, req core.ChatRequest) (core.ChatStream, error) {
	p.mu.Lock()
	p.calls++
	p.last = req
	text, toolUse, err, gate := p.text, p.toolUse, p.err, p.gate
	p.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if err != nil {
		return nil, err
	}
	return func(yield func(core.ChatEvent, error) bool) {
		if text != "" {
			if !yield(core.ChatEvent{Kind: core.ChatTextDelta, Text: text}, nil) {
				return
			}
		}
		if toolUse {
			if !yield(core.ChatEvent{Kind: core.ChatBlock, Block: core.ContentBlock{Kind: core.BlockToolUse, ID: "c1", Name: "x", Input: json.RawMessage(`{}`)}}, nil) {
				return
			}
		}
		yield(core.ChatEvent{Kind: core.ChatUsage, Usage: core.Usage{InputTokens: 10, OutputTokens: 2, CachedInputTokens: 3}}, nil)
		yield(core.ChatEvent{Kind: core.ChatStop, StopReason: "end_turn"}, nil)
	}, nil
}

func (p *fakeProvider) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func (p *fakeProvider) lastRequest() core.ChatRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.last
}

// newTestService builds a Service over a fresh store and home.
func newTestService(t *testing.T, provider *fakeProvider) (*memstore.Store, *Service, string, string) {
	t.Helper()
	store := memstore.New()
	home := t.TempDir()
	info, err := store.Create(context.Background(), core.NewSession{Agent: "assistant", Channel: "library", Workspace: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(context.Background(), store, fakeLLM{provider: provider})
	return store, svc, info.ID, home
}

func seedHistory(t *testing.T, store *memstore.Store, sessionID string) {
	t.Helper()
	_, err := store.Append(context.Background(), sessionID, []core.EventDraft{
		{Kind: core.KindTurnStart, TurnID: "t", Payload: core.TurnStart{V: 1, TurnID: "t"}},
		{Kind: core.KindUserMessage, TurnID: "t", Payload: core.UserMessage{V: 1, Content: []core.ContentBlock{{Kind: core.BlockText, Text: "please always use pnpm instead of npm"}}}},
		{Kind: core.KindAssistantMessage, TurnID: "t", Payload: core.AssistantMessage{V: 1, Content: []core.ContentBlock{{Kind: core.BlockText, Text: "noted, I will use pnpm"}}}},
		{Kind: core.KindTurnEnd, TurnID: "t", Payload: core.TurnEnd{V: 1, TurnID: "t", Reason: "end_turn"}},
	})
	if err != nil {
		t.Fatal(err)
	}
}

// waitIdle waits for the session's pass to finish.
func waitIdle(t *testing.T, svc *Service, sessionID string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		svc.mu.Lock()
		busy := svc.inFlight[sessionID] != nil
		svc.mu.Unlock()
		if !busy {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("capture pass did not finish")
}

// waitCalls waits until the provider has been called at least n times.
func waitCalls(t *testing.T, provider *fakeProvider, n int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if provider.count() >= n {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("provider calls = %d, want %d", provider.count(), n)
}

func capturedEvents(t *testing.T, store *memstore.Store, sessionID string) []core.MemoryCaptured {
	t.Helper()
	events, err := store.ChainEvents(context.Background(), sessionID)
	if err != nil {
		t.Fatal(err)
	}
	var out []core.MemoryCaptured
	for _, event := range events {
		if event.Kind != core.KindMemoryCaptured {
			continue
		}
		var payload core.MemoryCaptured
		if err := json.Unmarshal(event.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		out = append(out, payload)
	}
	return out
}

func writeUserFile(t *testing.T, home, text string) {
	t.Helper()
	if err := os.WriteFile(agenthome.SharedUser(home), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func userEntries(t *testing.T, home string) []string {
	t.Helper()
	entries, err := agenthome.ReadEntries(agenthome.SharedUser(home))
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func memoryEntries(t *testing.T, home, agent string) []string {
	t.Helper()
	entries, err := agenthome.ReadEntries(agenthome.Paths(home, agent).Memory)
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func TestCaptureReplaceOp(t *testing.T) {
	provider := &fakeProvider{text: `[{"target":"user","action":"replace","old_text":"Dipanggil \"Pak Ridho\"","content":"Dipanggil \"boss\""}]`}
	store, svc, id, home := newTestService(t, provider)
	writeUserFile(t, home, "Dipanggil \"Pak Ridho\"\n")
	seedHistory(t, store, id)

	svc.Capture(core.CaptureRequest{SessionID: id, TurnID: "t", AgentName: "assistant", Home: home, Provider: "mock", Model: "m", System: "head"})
	waitIdle(t, svc, id)

	entries := userEntries(t, home)
	if len(entries) != 1 || entries[0] != `Dipanggil "boss"` {
		t.Fatalf("user entries = %v", entries)
	}
	captured := capturedEvents(t, store, id)
	if len(captured) != 1 {
		t.Fatalf("captured events = %d, want 1", len(captured))
	}
	if captured[0].TurnID != "t" || len(captured[0].Ops) != 1 || captured[0].Ops[0].Action != "replace" {
		t.Fatalf("captured payload = %+v", captured[0])
	}
	if captured[0].Usage.InputTokens != 10 || captured[0].Usage.OutputTokens != 2 {
		t.Fatalf("captured usage = %+v", captured[0].Usage)
	}
}

func TestCaptureEmptyArrayWritesNothing(t *testing.T) {
	provider := &fakeProvider{text: "[]"}
	store, svc, id, home := newTestService(t, provider)
	writeUserFile(t, home, "keep me\n")
	seedHistory(t, store, id)

	svc.Capture(core.CaptureRequest{SessionID: id, TurnID: "t", AgentName: "assistant", Home: home, Provider: "mock", Model: "m"})
	waitIdle(t, svc, id)

	if entries := userEntries(t, home); len(entries) != 1 || entries[0] != "keep me" {
		t.Fatalf("user entries = %v", entries)
	}
	if captured := capturedEvents(t, store, id); len(captured) != 0 {
		t.Fatalf("captured events = %d, want 0", len(captured))
	}
}

func TestCaptureDropsBadReplies(t *testing.T) {
	cases := []struct {
		name     string
		provider *fakeProvider
	}{
		{name: "tool use", provider: &fakeProvider{text: `[{"target":"user","action":"add","content":"x"}]`, toolUse: true}},
		{name: "bad json", provider: &fakeProvider{text: "not a json array"}},
		{name: "json object", provider: &fakeProvider{text: `{"target":"user"}`}},
		{name: "secret content", provider: &fakeProvider{text: `[{"target":"user","action":"add","content":"token: abcdef123456"}]`}},
		{name: "provider error", provider: &fakeProvider{err: errors.New("boom")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store, svc, id, home := newTestService(t, tc.provider)
			writeUserFile(t, home, "keep me\n")
			seedHistory(t, store, id)

			svc.Capture(core.CaptureRequest{SessionID: id, TurnID: "t", AgentName: "assistant", Home: home, Provider: "mock", Model: "m"})
			waitIdle(t, svc, id)

			if entries := userEntries(t, home); len(entries) != 1 || entries[0] != "keep me" {
				t.Fatalf("user entries = %v", entries)
			}
			if captured := capturedEvents(t, store, id); len(captured) != 0 {
				t.Fatalf("captured events = %d, want 0", len(captured))
			}
		})
	}
}

func TestCaptureTakesFirstFiveOps(t *testing.T) {
	provider := &fakeProvider{text: `[
		{"target":"memory","action":"add","content":"one"},
		{"target":"memory","action":"add","content":"two"},
		{"target":"memory","action":"add","content":"three"},
		{"target":"memory","action":"add","content":"four"},
		{"target":"memory","action":"add","content":"five"},
		{"target":"memory","action":"add","content":"six"}
	]`}
	store, svc, id, home := newTestService(t, provider)
	seedHistory(t, store, id)

	svc.Capture(core.CaptureRequest{SessionID: id, TurnID: "t", AgentName: "assistant", Home: home, Provider: "mock", Model: "m"})
	waitIdle(t, svc, id)

	entries := memoryEntries(t, home, "assistant")
	if len(entries) != 5 {
		t.Fatalf("memory entries = %v, want 5", entries)
	}
	for _, entry := range entries {
		if entry == "six" {
			t.Fatalf("the sixth op was applied: %v", entries)
		}
	}
	captured := capturedEvents(t, store, id)
	if len(captured) != 1 || len(captured[0].Ops) != 5 {
		t.Fatalf("captured = %+v", captured)
	}
}

// Invalid operations must not consume the maxOps quota: a valid op that follows
// five invalid ones is still applied (REQ-MEM-012, REQ-MEM-013).
func TestCaptureCountsOnlyValidOpsAgainstQuota(t *testing.T) {
	invalid := `{"target":"bogus","action":"add","content":"x"}`
	reply := "[" + strings.Join([]string{invalid, invalid, invalid, invalid, invalid, `{"target":"memory","action":"add","content":"kept"}`}, ",") + "]"
	provider := &fakeProvider{text: reply}
	store, svc, id, home := newTestService(t, provider)
	seedHistory(t, store, id)

	svc.Capture(core.CaptureRequest{SessionID: id, TurnID: "t", AgentName: "assistant", Home: home, Provider: "mock", Model: "m"})
	waitIdle(t, svc, id)

	entries := memoryEntries(t, home, "assistant")
	if len(entries) != 1 || entries[0] != "kept" {
		t.Fatalf("memory entries = %v, want [kept]", entries)
	}
	if captured := capturedEvents(t, store, id); len(captured) != 1 || len(captured[0].Ops) != 1 {
		t.Fatalf("captured = %+v, want one applied op", captured)
	}
}

func TestCaptureSecondPassIgnoredWhileInFlight(t *testing.T) {
	gate := make(chan struct{})
	provider := &fakeProvider{text: "[]", gate: gate}
	store, svc, id, home := newTestService(t, provider)
	seedHistory(t, store, id)

	req := core.CaptureRequest{SessionID: id, TurnID: "t", AgentName: "assistant", Home: home, Provider: "mock", Model: "m"}
	svc.Capture(req)
	waitCalls(t, provider, 1)
	svc.Capture(req)
	close(gate)
	waitIdle(t, svc, id)

	if calls := provider.count(); calls != 1 {
		t.Fatalf("provider calls = %d, want 1", calls)
	}
}

func TestCaptureKeepsCorrectionsWhileBusy(t *testing.T) {
	gate := make(chan struct{})
	provider := &fakeProvider{text: "[]", gate: gate}
	store, svc, id, home := newTestService(t, provider)
	seedHistory(t, store, id)
	path := agenthome.Paths(home, "assistant").Memory
	if err := agenthome.WriteFile(path, "Lead with the totals."); err != nil {
		t.Fatal(err)
	}
	req := core.CaptureRequest{SessionID: id, TurnID: "t", AgentName: "assistant", Home: home, Provider: "mock", Model: "m"}
	svc.Capture(req)
	waitCalls(t, provider, 1)
	provider.mu.Lock()
	provider.text = `[{"target":"memory","action":"replace","old_text":"Lead with the totals.","content":"Lead with the risks."}]`
	provider.mu.Unlock()
	for _, turn := range []string{"correction", "follow-up"} {
		if _, err := store.Append(context.Background(), id, []core.EventDraft{
			{Kind: core.KindTurnStart, TurnID: turn, Payload: core.TurnStart{V: 1, TurnID: turn}},
			{Kind: core.KindUserMessage, TurnID: turn, Payload: core.UserMessage{V: 1, Content: []core.ContentBlock{{Kind: core.BlockText, Text: turn}}}},
			{Kind: core.KindTurnEnd, TurnID: turn, Payload: core.TurnEnd{V: 1, TurnID: turn, Reason: "end_turn"}},
		}); err != nil {
			t.Fatal(err)
		}
		req.TurnID = turn
		svc.Capture(req)
		svc.Capture(req)
	}
	close(gate)
	waitIdle(t, svc, id)

	if provider.count() != 3 {
		t.Fatalf("wanted one pass per distinct turn, got %d calls", provider.count())
	}
	last := provider.lastRequest().Messages[0].Content[0].Text
	if !strings.Contains(last, "owner: follow-up") || !strings.Contains(last, "Lead with the risks.") {
		t.Fatalf("follow-up missed the correction: %s", last)
	}
	if saved := capturedEvents(t, store, id); len(saved) != 1 || saved[0].TurnID != "correction" {
		t.Fatalf("expected the correction, got %+v", saved)
	}
	if entries, err := agenthome.ReadEntries(path); err != nil || len(entries) != 1 || entries[0] != "Lead with the risks." {
		t.Fatalf("agent memory = %v, err = %v", entries, err)
	}
	if entries := userEntries(t, home); len(entries) != 0 {
		t.Fatalf("shared memory = %v", entries)
	}
}

func TestCaptureRequestShape(t *testing.T) {
	provider := &fakeProvider{text: "[]"}
	store, svc, id, home := newTestService(t, provider)
	// Seed an earlier turn plus the latest turn with a huge tool result to
	// prove capture only sends the latest turn with bounded tool outputs and no
	// tool schemas.
	if _, err := store.Append(context.Background(), id, []core.EventDraft{
		{Kind: core.KindTurnStart, TurnID: "t1", Payload: core.TurnStart{V: 1, TurnID: "t1"}},
		{Kind: core.KindUserMessage, TurnID: "t1", Payload: core.UserMessage{V: 1, Content: []core.ContentBlock{{Kind: core.BlockText, Text: "old turn secret marker"}}}},
		{Kind: core.KindAssistantMessage, TurnID: "t1", Payload: core.AssistantMessage{V: 1, Content: []core.ContentBlock{{Kind: core.BlockText, Text: "old reply"}}}},
		{Kind: core.KindTurnEnd, TurnID: "t1", Payload: core.TurnEnd{V: 1, TurnID: "t1", Reason: "end_turn"}},
		{Kind: core.KindTurnStart, TurnID: "t2", Payload: core.TurnStart{V: 1, TurnID: "t2"}},
		{Kind: core.KindUserMessage, TurnID: "t2", Payload: core.UserMessage{V: 1, Content: []core.ContentBlock{{Kind: core.BlockText, Text: "latest owner message"}}}},
		{Kind: core.KindAssistantMessage, TurnID: "t2", Payload: core.AssistantMessage{V: 1, Content: []core.ContentBlock{
			{Kind: core.BlockText, Text: "fetching"},
			{Kind: core.BlockToolUse, ID: "c1", Name: "web_fetch", Input: json.RawMessage(`{"url":"https://example.com"}`)},
		}}},
		{Kind: core.KindToolResult, TurnID: "t2", Payload: core.ToolResultPayload{
			V: 1, CallID: "c1", Status: core.ToolStatusSuccess, Output: strings.Repeat("w", 16000),
		}},
		{Kind: core.KindAssistantMessage, TurnID: "t2", Payload: core.AssistantMessage{V: 1, Content: []core.ContentBlock{{Kind: core.BlockText, Text: "latest reply"}}}},
		{Kind: core.KindTurnEnd, TurnID: "t2", Payload: core.TurnEnd{V: 1, TurnID: "t2", Reason: "end_turn"}},
	}); err != nil {
		t.Fatal(err)
	}
	tools := []core.ToolSpec{{Name: "memory_write", Description: "d", InputSchema: json.RawMessage(`{"type":"object"}`)}}

	svc.Capture(core.CaptureRequest{SessionID: id, TurnID: "t2", AgentName: "assistant", Home: home, Provider: "mock", Model: "m", System: "the huge agent system prompt", Tools: tools})
	waitIdle(t, svc, id)

	req := provider.lastRequest()
	if req.System != captureSystem {
		t.Fatalf("system = %q, want %q", req.System, captureSystem)
	}
	if len(req.Tools) != 0 {
		t.Fatalf("tools = %v, want nil (capture must not send tool schemas)", req.Tools)
	}
	if req.MaxTokens != captureMaxTokens {
		t.Fatalf("MaxTokens = %d", req.MaxTokens)
	}
	if req.ReasoningEffort != "off" {
		t.Fatalf("ReasoningEffort = %q, want off", req.ReasoningEffort)
	}
	if len(req.Messages) != 1 || req.Messages[0].Role != core.RoleUser || len(req.Messages[0].Content) != 1 {
		t.Fatalf("messages = %+v, want one user transcript message", req.Messages)
	}
	body := req.Messages[0].Content[0].Text
	if strings.Contains(body, "old turn secret marker") {
		t.Fatalf("capture resent previous turn:\n%s", body)
	}
	if !strings.Contains(body, "latest owner message") || !strings.Contains(body, "latest reply") {
		t.Fatalf("capture missing latest turn content:\n%s", body)
	}
	if !strings.Contains(body, "truncated") || len(body) > 6000 {
		t.Fatalf("capture did not truncate large tool output (len=%d)", len(body))
	}
	if !strings.Contains(body, "<memory-capture>") || !strings.Contains(body, "Current owner file (target=user):") {
		t.Fatalf("capture missing memory-capture instruction")
	}
}

func TestInstructionListsEntries(t *testing.T) {
	text := captureInstruction([]string{"Dipanggil \"boss\""}, nil, false)
	if !strings.Contains(text, `Dipanggil "boss"`) {
		t.Fatalf("instruction misses the user entry:\n%s", text)
	}
	if !strings.Contains(text, "Current agent memory (target=memory):\n(empty)") {
		t.Fatalf("instruction misses the empty memory list:\n%s", text)
	}
}

// REQ-ECX-026: the capture instruction keeps memory hygienic and lets the turn
// prove an entry wrong, not only the owner's words.
func TestInstructionMemoryHygiene(t *testing.T) {
	text := captureInstruction(nil, []string{"nohup server & disown"}, false)
	for _, want := range []string{
		agenthome.MemoryScope,
		"Look at what the latest turn proved, not only at what the owner said",
		"replace or remove that entry instead of adding a second one",
		"including a workaround that a tool now covers",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("instruction lacks %q:\n%s", want, text)
		}
	}
	for _, word := range []string{"MUST", "ALWAYS", "NEVER", "CRITICAL", "IMPORTANT"} {
		if strings.Contains(text, word) {
			t.Fatalf("instruction uses %q:\n%s", word, text)
		}
	}
}

// In index mode the capture instruction still lists every entry, because a
// replace or remove needs an exact old_text.
func TestInstructionListsAllEntries(t *testing.T) {
	entries := make([]string, 100)
	for i := range entries {
		entries[i] = fmt.Sprintf("entry %03d", i+1)
	}
	text := captureInstruction(nil, entries, false)
	for _, entry := range entries {
		if !strings.Contains(text, entry) {
			t.Fatalf("instruction misses %q", entry)
		}
	}
}

func TestCaptureSkillReview(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		provider := &fakeProvider{text: `[{"target":"skill","action":"propose","name":"mygo","description":"Native UI","content":"Inspect go.mod, then verify using go test ./..."},{"target":"memory","action":"add","content":"Build with Go."}]`}
		store, svc, id, home := newTestService(t, provider)
		events := []core.EventDraft{
			{Kind: core.KindTurnStart, TurnID: "t", Payload: core.TurnStart{V: 1, TurnID: "t"}},
			{Kind: core.KindUserMessage, TurnID: "t", Payload: core.UserMessage{V: 1, Content: []core.ContentBlock{{Kind: core.BlockText, Text: "Verify this desktop build"}}}},
		}
		for _, cmd := range []string{"cat go.mod", "go test ./..."} {
			events = append(events, core.EventDraft{Kind: core.KindAssistantMessage, TurnID: "t", Payload: core.AssistantMessage{V: 1, Content: []core.ContentBlock{{Kind: core.BlockToolUse, ID: cmd, Name: "bash", Input: json.RawMessage(fmt.Sprintf(`{"command":%q}`, cmd))}}}},
				core.EventDraft{Kind: core.KindToolResult, TurnID: "t", Payload: core.ToolResultPayload{V: 1, CallID: cmd, Status: core.ToolStatusSuccess, Output: "ok"}})
		}
		if _, err := store.Append(context.Background(), id, events); err != nil {
			t.Fatal(err)
		}
		req := core.CaptureRequest{SessionID: id, TurnID: "t", Home: home, AgentName: "coder", Provider: "mock", Model: "m", CaptureSkills: enabled}
		svc.run(req)
		if len(memoryEntries(t, home, "coder")) != 1 {
			t.Fatal("missing memory")
		}
		if got := strings.Contains(provider.lastRequest().Messages[0].Content[0].Text, "Optional skill proposal"); got != enabled {
			t.Fatal("wrong capture prompt")
		}
		proposals, err := agenthome.SkillProposals(home)
		if err != nil || (len(proposals) == 1) != enabled {
			t.Fatalf("proposals %v err %v", proposals, err)
		}
		if visible, _ := agenthome.VisibleSkills(home, "coder", nil); len(visible) != 0 {
			t.Fatal("unapproved skill visible")
		}
		if enabled {
			if proposals[0].SessionID != id || proposals[0].Name != "mygo" {
				t.Fatal(proposals)
			}
			if err := agenthome.ApproveSkill(home, "coder", "mygo"); err != nil {
				t.Fatal(err)
			}
			svc.run(req)
			if p, _ := agenthome.SkillProposals(home); len(p) != 0 {
				t.Fatal("duplicate proposal")
			}
		}
	}
}

func TestReusableTurnRequiresSuccessfulResults(t *testing.T) {
	blocks := []core.ContentBlock{{Kind: core.BlockToolUse, ID: "1", Name: "bash"}, {Kind: core.BlockToolResult, ID: "1"}, {Kind: core.BlockToolUse, ID: "2", Name: "bash"}, {Kind: core.BlockToolResult, ID: "2", IsError: true}}
	if reusableTurn([]core.Message{{Content: blocks}}) {
		t.Fatal("counted failure")
	}
	blocks[3].IsError = false
	blocks = append(blocks, core.ContentBlock{Kind: core.BlockToolUse, Name: "skill_write"})
	if reusableTurn([]core.Message{{Content: blocks}}) {
		t.Fatal("duplicate explicit write")
	}
}
