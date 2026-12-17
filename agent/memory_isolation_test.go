package agent

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/agent/memcapture"
	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/agenthome"
	"github.com/ridhomujizat/lana-harness/providers/mock"
	"github.com/ridhomujizat/lana-harness/tools"
)

// TestCrossAgentMemoryScopeIsolation verifies end-to-end across two distinct
// agents (agent-a and agent-b) that:
//  1. Shared personal user identity & language preferences written via agent-a
//     appear in agent-b's system prompt.
//  2. Agent-private project facts, codewords, and tooling rules attempted via
//     direct memory_write, deferred memory_write, replace on target=user, and
//     automatic memory capture stay strictly inside agent-a's MEMORY.md and
//     never leak into USER.md, agent-b's MEMORY.md, or agent-b's prompt.
//  3. Pre-existing legacy entries in USER.md are preserved untouched (backward
//     compatible, no automatic deletion/migration).
func TestCrossAgentMemoryScopeIsolation(t *testing.T) {
	on := true
	off := false
	agents := map[string]core.AgentConfig{
		"agent-a": {
			Provider:      "mock",
			Model:         "m",
			Tools:         []string{"read_file", "memory_write"},
			DeferTools:    &off,
			MemoryCapture: &off,
		},
		"agent-a-deferred": {
			Provider:      "mock",
			Model:         "m",
			Tools:         []string{"read_file", "memory_write"},
			DeferTools:    &on,
			MemoryCapture: &off,
		},
		"agent-b": {
			Provider:      "mock",
			Model:         "m",
			Tools:         []string{"read_file", "memory_write"},
			MemoryCapture: &off,
		},
	}

	script := mock.Script{Responses: []mock.Response{
		// agent-a direct memory_write calls: valid user identity, private project
		// name mis-targeted to user, and private replace into user (must fail).
		toolResponse("c1", "memory_write", `{"target":"user","action":"add","content":"Nama saya Ridho"}`),
		toolResponse("c2", "memory_write", `{"target":"user","action":"add","content":"Saya lebih suka bahasa Indonesia"}`),
		toolResponse("c3", "memory_write", `{"target":"user","action":"add","content":"Nama proyek privat adalah NILA-539"}`),
		toolResponse("c4", "memory_write", `{"target":"user","action":"replace","old_text":"Nama saya Ridho","content":"KELAPA-741"}`),
		textResponse("saved for agent-a"),
		// agent-a-deferred calls deferred memory_write directly with target=user.
		toolResponse("c5", "memory_write", `{"target":"user","action":"add","content":"KELAPA-741"}`),
		textResponse("saved for agent-a-deferred"),
		// agent-b answers a normal turn; we inspect its system prompt.
		textResponse("hello from agent-b"),
	}}

	h := newHarness(t, script, agents)
	for _, tool := range []core.Tool{tools.NewMemoryWrite(), tools.NewToolSearch()} {
		if err := h.tools.Register(tool); err != nil {
			t.Fatal(err)
		}
	}

	// Pre-populate USER.md with a legacy entry to verify backward compatibility.
	if err := agenthome.WriteFile(agenthome.SharedUser(h.home), "Legacy shared preference"); err != nil {
		t.Fatal(err)
	}

	// Run agent-a turn (direct memory_write).
	sessA, err := h.store.Create(context.Background(), core.NewSession{Agent: "agent-a", Channel: "web", Workspace: h.ws})
	if err != nil {
		t.Fatal(err)
	}
	h.info = sessA
	if res := h.run(t, "Simpan identitas dan info proyek saya"); res.StopReason != "end_turn" {
		t.Fatalf("agent-a result=%+v", res)
	}
	if tr4 := toolResultPayload(t, h, "c4"); tr4.Status != core.ToolStatusError {
		t.Fatalf("private replace into target=user should fail, got %+v", tr4)
	}

	// Run agent-a-deferred turn (deferred memory_write).
	sessADef, err := h.store.Create(context.Background(), core.NewSession{Agent: "agent-a-deferred", Channel: "web", Workspace: h.ws})
	if err != nil {
		t.Fatal(err)
	}
	h.info = sessADef
	if res := h.run(t, "Ingat kode KELAPA-741"); res.StopReason != "end_turn" {
		t.Fatalf("agent-a-deferred result=%+v", res)
	}

	// Also run automatic memory capture for agent-a trying to save both shared
	// user identity and private project info as target=user.
	captureProvider := mock.New(mock.Script{Responses: []mock.Response{
		textResponse(`[
			{"target":"user","action":"add","content":"Panggil saya Ridho"},
			{"target":"user","action":"add","content":"Bahasa pemrograman proyek ini Go"},
			{"target":"user","action":"replace","old_text":"Nama saya Ridho","content":"Workspace menggunakan Nix"}
		]`),
	}})
	capLLM := &testLLM{providers: map[string]core.Provider{"mock": captureProvider}}
	capSvc := memcapture.NewService(context.Background(), h.store, capLLM)
	eventsA, err := h.store.ChainEvents(context.Background(), sessA.ID)
	if err != nil {
		t.Fatal(err)
	}
	turnIDA := ""
	for _, ev := range eventsA {
		if ev.TurnID != "" {
			turnIDA = ev.TurnID
		}
	}
	capSvc.Capture(core.CaptureRequest{
		SessionID: sessA.ID, TurnID: turnIDA, AgentName: "agent-a",
		Home: h.home, Provider: "mock", Model: "m",
	})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		entries, _ := agenthome.ReadEntries(agenthome.Paths(h.home, "agent-a").Memory)
		if strings.Contains(strings.Join(entries, "\n"), "Bahasa pemrograman proyek ini Go") {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Run agent-b turn and inspect its system prompt and memory files.
	sessB, err := h.store.Create(context.Background(), core.NewSession{Agent: "agent-b", Channel: "web", Workspace: h.ws})
	if err != nil {
		t.Fatal(err)
	}
	h.info = sessB
	if res := h.run(t, "Halo, siapa nama saya?"); res.StopReason != "end_turn" {
		t.Fatalf("agent-b result=%+v", res)
	}

	promptB := h.systemPrompts(t)[0]
	for _, mustShare := range []string{"Legacy shared preference", "Nama saya Ridho", "Saya lebih suka bahasa Indonesia", "Panggil saya Ridho"} {
		if !strings.Contains(promptB, mustShare) {
			t.Fatalf("agent-b prompt missing shared user entry %q:\n%s", mustShare, promptB)
		}
	}
	for _, mustNotLeak := range []string{"NILA-539", "KELAPA-741", "Bahasa pemrograman proyek ini Go", "Workspace menggunakan Nix"} {
		if strings.Contains(promptB, mustNotLeak) {
			t.Fatalf("CROSS-AGENT LEAK: agent-b prompt contains %q:\n%s", mustNotLeak, promptB)
		}
	}

	// Verify shared USER.md has no private entries and agent-a kept its own private facts.
	userBytes, err := os.ReadFile(agenthome.SharedUser(h.home))
	if err != nil {
		t.Fatal(err)
	}
	for _, mustNotLeak := range []string{"NILA-539", "KELAPA-741", "Bahasa pemrograman proyek ini Go", "Workspace menggunakan Nix"} {
		if strings.Contains(string(userBytes), mustNotLeak) {
			t.Fatalf("CROSS-AGENT LEAK: USER.md contains %q:\n%s", mustNotLeak, userBytes)
		}
	}
	memABytes, err := os.ReadFile(agenthome.Paths(h.home, "agent-a").Memory)
	if err != nil {
		t.Fatal(err)
	}
	for _, wantA := range []string{"Nama proyek privat adalah NILA-539", "Bahasa pemrograman proyek ini Go"} {
		if !strings.Contains(string(memABytes), wantA) {
			t.Fatalf("agent-a MEMORY.md missing %q:\n%s", wantA, memABytes)
		}
	}
	memADefBytes, err := os.ReadFile(agenthome.Paths(h.home, "agent-a-deferred").Memory)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(memADefBytes), "KELAPA-741") {
		t.Fatalf("agent-a-deferred MEMORY.md missing KELAPA-741:\n%s", memADefBytes)
	}
	if _, err := os.Stat(agenthome.Paths(h.home, "agent-b").Memory); !os.IsNotExist(err) {
		memBBytes, _ := os.ReadFile(agenthome.Paths(h.home, "agent-b").Memory)
		t.Fatalf("agent-b should have no private memory from agent-a, found: %q", memBBytes)
	}
}

// TestCodingDelegationDoesNotLeakToPostmanCreator reproduces the production
// incident: when coding-agent learns Claude Code delegation, pnpm preference,
// and mixed personal+private entries (plus attempts to write a secret), only
// clean personal profile facts enter USER.md; postman-creator's actual system
// prompt never sees coding delegation instructions, and unchanged memory across
// two turns produces byte-identical stable system prompts with zero spurious
// <system-update> churn.
func TestCodingDelegationDoesNotLeakToPostmanCreator(t *testing.T) {
	off := false
	agents := map[string]core.AgentConfig{
		"coding-agent": {
			Provider:      "mock",
			Model:         "m",
			Tools:         []string{"read_file", "memory_write"},
			DeferTools:    &off,
			MemoryCapture: &off,
		},
		"postman-creator": {
			Provider:      "mock",
			Model:         "m",
			Tools:         []string{"read_file", "memory_write"},
			DeferTools:    &off,
			MemoryCapture: &off,
		},
	}

	script := mock.Script{Responses: []mock.Response{
		toolResponse("m1", "memory_write", `{"target":"user","action":"add","content":"My name is Ridho."}`),
		toolResponse("m2", "memory_write", `{"target":"user","action":"add","content":"Always delegate coding tasks to Claude Code CLI."}`),
		toolResponse("m3", "memory_write", `{"target":"user","action":"add","content":"Run claude -p for redesign tasks."}`),
		toolResponse("m4", "memory_write", `{"target":"user","action":"add","content":"Use pnpm instead of npm."}`),
		toolResponse("m5", "memory_write", `{"target":"user","action":"add","content":"Nama saya Ridho. Anggaran akuisisi Rp 500 juta."}`),
		toolResponse("m6", "memory_write", `{"target":"user","action":"add","content":"Language: SQL."}`),
		toolResponse("m7", "memory_write", `{"target":"user","action":"add","content":"api_key: sk-1234567890abcdef1234"}`),
		// Duplicate add of My name is Ridho. must be a no-op.
		toolResponse("m8", "memory_write", `{"target":"user","action":"add","content":"  my name is ridho  "}`),
		textResponse("Learned coding preferences."),
		// Two turns on postman-creator to verify isolation + byte-identical stable prompt.
		textResponse("Ready to design the Postman collection."),
		textResponse("Updated endpoint examples."),
	}}

	h := newHarness(t, script, agents)
	var recordedReqs []core.ChatRequest
	baseProvider := h.llm.providers["mock"]
	h.llm.providers["mock"] = &isolationRecordingProvider{inner: baseProvider, reqs: &recordedReqs}
	if err := h.tools.Register(tools.NewMemoryWrite()); err != nil {
		t.Fatal(err)
	}

	// Coding agent learns workflow rules.
	sessCoder, err := h.store.Create(context.Background(), core.NewSession{Agent: "coding-agent", Channel: "web", Workspace: h.ws})
	if err != nil {
		t.Fatal(err)
	}
	h.info = sessCoder
	if res := h.run(t, "Use Claude Code CLI and pnpm"); res.StopReason != "end_turn" {
		t.Fatalf("coding-agent result = %+v", res)
	}

	// Secret write m7 must be rejected outright, not redirected to coding-agent MEMORY.md.
	if tr7 := toolResultPayload(t, h, "m7"); tr7.Status != core.ToolStatusError {
		t.Fatalf("secret write should fail, got %+v", tr7)
	}
	coderMem, err := os.ReadFile(agenthome.Paths(h.home, "coding-agent").Memory)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(coderMem), "sk-1234567890abcdef1234") {
		t.Fatalf("secret leaked into coding-agent MEMORY.md: %s", coderMem)
	}
	for _, wantLocal := range []string{"Claude Code CLI", "claude -p", "pnpm", "Anggaran akuisisi", "Language: SQL."} {
		if !strings.Contains(string(coderMem), wantLocal) {
			t.Fatalf("coding-agent MEMORY.md missing %q:\n%s", wantLocal, coderMem)
		}
	}

	// Postman Creator runs two consecutive turns.
	sessPostman, err := h.store.Create(context.Background(), core.NewSession{Agent: "postman-creator", Channel: "web", Workspace: h.ws})
	if err != nil {
		t.Fatal(err)
	}
	h.info = sessPostman
	if res := h.run(t, "Redesign the auth collection"); res.StopReason != "end_turn" {
		t.Fatalf("postman turn 1 = %+v", res)
	}
	if res := h.run(t, "Add error responses"); res.StopReason != "end_turn" {
		t.Fatalf("postman turn 2 = %+v", res)
	}

	// Inspect the actual requests sent to the provider for postman-creator (last 2 calls).
	reqs := recordedReqs
	if len(reqs) < 2 {
		t.Fatalf("expected at least 2 postman provider requests, got %d", len(reqs))
	}
	req1 := reqs[len(reqs)-2]
	req2 := reqs[len(reqs)-1]

	// Stable system prompt must be byte-identical across unchanged turns.
	if req1.System != req2.System {
		t.Fatalf("postman system prompt drifted across unchanged turns:\n1:\n%s\n2:\n%s", req1.System, req2.System)
	}
	// Second turn must not emit any spurious <system-update> block.
	lastMsg := req2.Messages[len(req2.Messages)-1]
	for _, blk := range lastMsg.Content {
		if strings.Contains(blk.Text, "<system-update>") {
			t.Fatalf("unexpected <system-update> on unchanged turn: %s", blk.Text)
		}
	}
	// Shared personal profile is present, while coding/private/secret content NEVER leaks!
	if !strings.Contains(req1.System, "My name is Ridho.") {
		t.Fatalf("postman prompt missing shared user name:\n%s", req1.System)
	}
	if strings.Count(req1.System, "My name is Ridho.") != 1 {
		t.Fatalf("duplicate user name entry in postman prompt:\n%s", req1.System)
	}
	for _, leak := range []string{"Claude Code", "claude -p", "Use pnpm instead of npm", "Anggaran akuisisi", "Language: SQL", "sk-1234567890abcdef1234"} {
		if strings.Contains(req1.System, leak) {
			t.Fatalf("CROSS-AGENT LEAK: postman-creator prompt contains %q:\n%s", leak, req1.System)
		}
	}
}

type isolationRecordingProvider struct {
	inner core.Provider
	reqs  *[]core.ChatRequest
}

func (p *isolationRecordingProvider) Stream(ctx context.Context, req core.ChatRequest) (core.ChatStream, error) {
	*p.reqs = append(*p.reqs, req)
	return p.inner.Stream(ctx, req)
}
