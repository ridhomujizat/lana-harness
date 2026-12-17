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
