package memcapture

import (
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
)

func userTurn(text string) []core.Message {
	return []core.Message{
		{Role: core.RoleUser, Content: []core.ContentBlock{
			{Kind: core.BlockText, Text: "<context>\ndate: 2026-12-17\n</context>"},
			{Kind: core.BlockText, Text: text},
		}},
		{Role: core.RoleAssistant, Content: []core.ContentBlock{
			{Kind: core.BlockText, Text: "Siap!"},
		}},
	}
}

func TestShouldCaptureTurn(t *testing.T) {
	cases := []struct {
		name string
		text string
		want bool
	}{
		{"greeting halo", "halo", false},
		{"greeting hai punct", "Hai!", false},
		{"ack oke makasih", "oke makasih", false},
		{"ack ok thanks", "Ok, thanks!", false},
		{"bare continue", "lanjut", false},
		{"preference concise", "mulai sekarang jawab singkat", true},
		{"preference tool", "jangan gunakan npm, gunakan pnpm", true},
		{"correction", "cara sebelumnya salah, harus begini", true},
		{"substantive question", "tolong jelaskan arsitektur router di repo ini", true},
		{"short fact", "nama saya Ridho", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldCaptureTurn(userTurn(tc.text)); got != tc.want {
				t.Fatalf("shouldCaptureTurn(%q) = %v, want %v", tc.text, got, tc.want)
			}
		})
	}
}

func TestShouldCaptureTurnWithToolActivity(t *testing.T) {
	// Even a short "lanjut" captures when tools ran and produced real work.
	history := []core.Message{
		{Role: core.RoleUser, Content: []core.ContentBlock{{Kind: core.BlockText, Text: "lanjut"}}},
		{Role: core.RoleAssistant, Content: []core.ContentBlock{
			{Kind: core.BlockToolUse, ID: "c1", Name: "bash"},
		}},
		{Role: core.RoleUser, Content: []core.ContentBlock{
			{Kind: core.BlockToolResult, ID: "c1", Output: "ok"},
		}},
		{Role: core.RoleAssistant, Content: []core.ContentBlock{{Kind: core.BlockText, Text: "done"}}},
	}
	if !shouldCaptureTurn(history) {
		t.Fatal("expected turn with tool activity to qualify for capture")
	}
}

func TestServiceSkipsTrivialGreetingWithoutLLMCall(t *testing.T) {
	provider := &fakeProvider{text: `[{"target":"user","action":"add","content":"should not run"}]`}
	store, svc, sid, home := newTestService(t, provider)
	_, err := store.Append(t.Context(), sid, []core.EventDraft{
		{Kind: core.KindTurnStart, TurnID: "t1", Payload: core.TurnStart{V: 1, TurnID: "t1"}},
		{Kind: core.KindUserMessage, TurnID: "t1", Payload: core.UserMessage{V: 1, Content: []core.ContentBlock{{Kind: core.BlockText, Text: "halo"}}}},
		{Kind: core.KindAssistantMessage, TurnID: "t1", Payload: core.AssistantMessage{V: 1, Content: []core.ContentBlock{{Kind: core.BlockText, Text: "Halo!"}}}},
		{Kind: core.KindTurnEnd, TurnID: "t1", Payload: core.TurnEnd{V: 1, TurnID: "t1", Reason: "end_turn"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.Capture(core.CaptureRequest{SessionID: sid, TurnID: "t1", AgentName: "assistant", Home: home, Provider: "mock", Model: "m"})
	waitIdle(t, svc, sid)
	if provider.count() != 0 {
		t.Fatalf("provider calls = %d, want 0 for trivial greeting", provider.count())
	}
}

func TestNormalizeOpScope(t *testing.T) {
	cases := []struct {
		name        string
		op          core.MemoryOp
		wantTarget  string
		wantAllowed bool
	}{
		{"nama saya ridho -> user", core.MemoryOp{Target: "user", Action: "add", Content: "Nama saya Ridho"}, "user", true},
		{"panggil saya ridho -> user", core.MemoryOp{Target: "user", Action: "add", Content: "Panggil saya Ridho"}, "user", true},
		{"saya lebih suka bahasa indonesia -> user", core.MemoryOp{Target: "user", Action: "add", Content: "Saya lebih suka bahasa Indonesia"}, "user", true},
		{"nama proyek privat -> memory", core.MemoryOp{Target: "user", Action: "add", Content: "Nama proyek privat adalah NILA-539"}, "memory", true},
		{"bahasa pemrograman proyek -> memory", core.MemoryOp{Target: "user", Action: "add", Content: "Bahasa pemrograman proyek ini Go"}, "memory", true},
		{"gunakan pnpm -> memory", core.MemoryOp{Target: "user", Action: "add", Content: "Gunakan pnpm untuk proyek ini"}, "memory", true},
		{"jawab lebih singkat -> memory", core.MemoryOp{Target: "user", Action: "add", Content: "Jawab lebih singkat"}, "memory", true},
		{"workspace nix -> memory", core.MemoryOp{Target: "user", Action: "add", Content: "Workspace menggunakan Nix"}, "memory", true},
		{"codeword KELAPA-741 -> memory", core.MemoryOp{Target: "user", Action: "add", Content: "KELAPA-741"}, "memory", true},
		{"ambiguous -> memory", core.MemoryOp{Target: "user", Action: "add", Content: "Informasi ambigu"}, "memory", true},
		{"replace user with private rejected", core.MemoryOp{Target: "user", Action: "replace", OldText: "Nama saya Ridho", Content: "Use pnpm instead of npm"}, "user", false},
		{"replace user with identity allowed", core.MemoryOp{Target: "user", Action: "replace", OldText: "Nama saya Ridho", Content: "Panggil saya Ridho"}, "user", true},
		{"remove user allowed without redirect", core.MemoryOp{Target: "user", Action: "remove", OldText: "old"}, "user", true},
		{"already memory stays memory", core.MemoryOp{Target: "memory", Action: "add", Content: "Use pnpm"}, "memory", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, allowed := normalizeOpScope(tc.op)
			if allowed != tc.wantAllowed || got.Target != tc.wantTarget {
				t.Fatalf("normalizeOpScope(%+v) = (%q, %v), want (%q, %v)", tc.op, got.Target, allowed, tc.wantTarget, tc.wantAllowed)
			}
		})
	}
}
