package agent

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/providers/mock"
)

func lastUserMessageFresh(t *testing.T, h *harness) core.UserMessage {
	t.Helper()
	var last core.UserMessage
	have := false
	for _, event := range h.events(t) {
		if event.Kind != core.KindUserMessage {
			continue
		}
		var msg core.UserMessage
		if err := json.Unmarshal(event.Payload, &msg); err != nil {
			t.Fatal(err)
		}
		last = msg
		have = true
	}
	if !have {
		t.Fatal("no user/message")
	}
	return last
}

func waitTurn(t *testing.T, h *harness, ctx context.Context, text string) {
	t.Helper()
	turnID, err := h.reg.Start(ctx, h.info.ID, text)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if _, err := h.reg.Wait(context.Background(), turnID); err != nil {
		t.Fatalf("Wait: %v", err)
	}
}

// REQ-WBA-051: a message from a device without Workbench control is saved with
// Locked on the built-in runtime and on an external runtime such as Claude
// Code, so it never counts as the owner's words.
func TestLockedOwnerMessageStoredOnBothRuntimes(t *testing.T) {
	ctx := context.Background()

	t.Run("built-in runtime", func(t *testing.T) {
		text, stop := "ok", "end_turn"
		h := newHarness(t, mock.Script{Responses: []mock.Response{
			{Events: []mock.Event{{Text: &text}, {Stop: &stop}}},
			{Events: []mock.Event{{Text: &text}, {Stop: &stop}}},
		}}, nil)
		waitTurn(t, h, core.WithLockedOwnerMessage(ctx), "locked built-in words")
		if last := lastUserMessageFresh(t, h); !last.Locked {
			t.Fatalf("locked built-in message saved with Locked=false: %+v", last)
		}
		waitTurn(t, h, ctx, "unlocked built-in words")
		if last := lastUserMessageFresh(t, h); last.Locked {
			t.Fatalf("unlocked built-in message saved with Locked=true: %+v", last)
		}
	})

	t.Run("group room", func(t *testing.T) {
		h := newDiscussionHarness(t, mock.Script{Responses: []mock.Response{
			textResponse("ok"),
			textResponse("PASS"),
			textResponse("PASS"),
		}}, core.TeamConfig{Mode: core.TeamModeGroup})
		turnID, err := h.reg.Start(core.WithLockedOwnerMessage(ctx), h.info.ID, "locked group words")
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		if _, err := h.reg.Wait(context.Background(), turnID); err != nil {
			t.Fatalf("Wait: %v", err)
		}
		if last := lastUserMessageFresh(t, h); !last.Locked {
			t.Fatalf("locked group message saved with Locked=false: %+v", last)
		}
	})

	t.Run("claude code runtime", func(t *testing.T) {
		script := func(_ context.Context, _ *fakeRuntime, turn core.RuntimeTurn) error {
			turn.Emit(core.RuntimeEvent{Kind: core.RuntimeSessionMeta, ClaudeSessionID: fakeClaudeID, Model: "claude-haiku-5-5"})
			turn.Emit(core.RuntimeEvent{Kind: core.RuntimeAssistantMessage, Text: "ok"})
			return end(turn, core.RuntimeEvent{StopReason: core.RuntimeStopEndTurn})
		}
		h, _ := newExternalHarness(t, core.AgentConfig{}, script)
		waitTurn(t, h, core.WithLockedOwnerMessage(ctx), "locked external words")
		if last := lastUserMessageFresh(t, h); !last.Locked {
			t.Fatalf("locked external message saved with Locked=false: %+v", last)
		}
		waitTurn(t, h, ctx, "unlocked external words")
		if last := lastUserMessageFresh(t, h); last.Locked {
			t.Fatalf("unlocked external message saved with Locked=true: %+v", last)
		}
	})
}
