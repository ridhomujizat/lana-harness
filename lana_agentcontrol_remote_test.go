package lana

import (
	"context"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/config"
	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/providers/mock"
)

func TestLockedRemoteMessageNeverCountsAsOwnerQuote(t *testing.T) {
	home := t.TempDir()
	st := openRouterTestStore(t)
	text, end := "ok", "end_turn"
	cfg := `
[providers.mock]
kind = "openai_compat"
base_url = "mock://local"

[agents.coder]
toolset = "custom"
provider = "mock"
model = "m"

[[routes]]
channel = "web"
agent = "coder"
`
	rt, err := New(context.Background(), Options{
		Home: home, Store: st, Layers: []config.Layer{{Name: "test", TOML: []byte(cfg)}},
		Providers: map[string]core.Provider{"mock": mock.New(mock.Script{Responses: []mock.Response{
			{Events: []mock.Event{{Text: &text}, {Stop: &end}}},
			{Events: []mock.Event{{Text: &text}, {Stop: &end}}},
		}})},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = rt.Close() }()
	ctx := context.Background()
	info := titledSession(t, rt, "web", "Locked quote")

	waitTurns := func(want int) {
		t.Helper()
		waitFor(t, "turn ends", func() bool {
			events, herr := rt.History(ctx, info.ID)
			if herr != nil {
				return false
			}
			n := 0
			for _, ev := range events {
				if ev.Kind == core.KindTurnEnd {
					n++
				}
			}
			return n >= want
		})
	}

	if err := rt.SendReply(core.WithLockedOwnerMessage(ctx), info.ID, "locked words never quote", 0); err != nil {
		t.Fatalf("SendReply locked: %v", err)
	}
	waitTurns(1)
	msgs, err := rt.agentControlOwnerMessages(ctx, info.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		if strings.Contains(m.Text, "locked words never quote") {
			t.Fatalf("locked remote message counted as an owner quote: %+v", msgs)
		}
	}

	// After the chat is unlocked by an owner message from a device with
	// control, the earlier locked words still never count; the new ones do.
	if err := rt.SendReply(ctx, info.ID, "unlocked owner words", 0); err != nil {
		t.Fatalf("SendReply unlocked: %v", err)
	}
	waitTurns(2)
	msgs, err = rt.agentControlOwnerMessages(ctx, info.ID)
	if err != nil {
		t.Fatal(err)
	}
	foundUnlocked := false
	for _, m := range msgs {
		if strings.Contains(m.Text, "locked words never quote") {
			t.Fatalf("locked message counted after unlock: %+v", msgs)
		}
		if strings.Contains(m.Text, "unlocked owner words") {
			foundUnlocked = true
		}
	}
	if !foundUnlocked {
		t.Fatalf("unlocked owner message missing from %+v", msgs)
	}
}
