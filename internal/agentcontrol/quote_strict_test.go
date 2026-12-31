package agentcontrol

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
)

func TestQuotesRequireWholeWordsAndRealAsk(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, "work")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := newFakeConfig()
	cfg.setAgent("coder", wbConfig([]string{root}, claudeRow("ask")))
	owner := newFakeOwnerMessages()
	t0 := time.Now().Add(-time.Minute)
	t1 := time.Now()
	owner.add("ses_1", "please work in the original folder and langsung di folder asli and tanpa worktree and no worktree", t0)
	owner.add("ses_1", "make this one full auto please", t1)
	coreClient := newFakeCore()
	svc, _ := testService(t, cfg, coreClient, owner, nil)
	ctx := context.Background()
	call := Caller{Agent: "coder", Chat: "ses_1"}

	start := func(name string, in StartInput) (Result, error) {
		in.Agent = core.WorkbenchAgentClaudeCode
		in.Name = name
		in.Folder = folder
		in.Assignment = "do it"
		return svc.Start(ctx, call, in)
	}

	// in_place_quote: fragments of words, whole words that do not ask for the
	// original folder, and ordinary phrases are refused on a plain folder.
	before := len(coreClient.createCalls())
	for _, bad := range []string{
		"ea", "he", "ork here", "work her", "in the original fold",
		"here", "thanks", "in this repo", "in place", "repo ini", "this folder",
	} {
		t.Run("in place refuses "+bad, func(t *testing.T) {
			_, err := start("BadInPlace", StartInput{InPlaceQuote: bad})
			wantRefusal(t, err, CodeQuoteNotFound)
		})
	}
	if got := len(coreClient.createCalls()); got != before {
		t.Fatalf("sessions created after bad in-place quotes = %d, want %d", got, before)
	}

	// in_place_quote: clear words that ask for the original folder are accepted.
	for i, good := range []string{
		"work in the original folder",
		"work in   the original folder",
		"langsung di folder asli",
		"tanpa worktree",
		"no worktree",
	} {
		res, err := start("GoodInPlace", StartInput{InPlaceQuote: good})
		if err != nil {
			t.Fatalf("good in-place quote %q #%d: %v", good, i, err)
		}
		if _, err := svc.Stop(ctx, call, res.ID); err != nil {
			t.Fatalf("Stop: %v", err)
		}
	}

	// full_auto_quote: fragments and whole words that do not ask for full auto
	// are refused, also on Send.
	for _, bad := range []string{
		"ll au", "full au", "full", "auto", "please", "this one", "make this",
		"do not use full auto", "what does full auto do?",
	} {
		t.Run("full auto refuses "+bad, func(t *testing.T) {
			before := len(coreClient.createCalls())
			_, err := start("BadFullAuto", StartInput{InPlaceQuote: "work in the original folder", FullAutoQuote: bad})
			wantRefusal(t, err, CodeQuoteNotFound)
			if len(coreClient.createCalls()) != before {
				t.Fatal("a session was created despite the refused full auto quote")
			}
		})
	}

	// full_auto_quote: whole words that really ask for full auto are accepted.
	for _, good := range []string{"full auto", "this one full auto", "make this one full auto"} {
		res, err := start("GoodFullAuto", StartInput{InPlaceQuote: "work in the original folder", FullAutoQuote: good})
		if err != nil {
			t.Fatalf("good full auto quote %q: %v", good, err)
		}
		if !res.FullAuto {
			t.Fatalf("full auto quote %q: FullAuto = false", good)
		}
		if _, err := svc.Stop(ctx, call, res.ID); err != nil {
			t.Fatalf("Stop: %v", err)
		}
	}

	// Send uses the same whole-sentence, real-ask rule for full_auto_quote.
	res, err := start("SendFullAuto", StartInput{InPlaceQuote: "work in the original folder"})
	if err != nil {
		t.Fatalf("start for Send: %v", err)
	}
	for _, bad := range []string{"ll au", "please", "do not use full auto", "what does full auto do"} {
		if _, err := svc.Send(ctx, call, res.ID, SendInput{Text: "go", FullAutoQuote: bad}); err == nil {
			t.Fatalf("Send accepted bad full_auto_quote %q", bad)
		} else {
			wantRefusal(t, err, CodeQuoteNotFound)
		}
	}
	if _, err := svc.Send(ctx, call, res.ID, SendInput{Text: "go", FullAutoQuote: "make this one full auto"}); err != nil {
		t.Fatalf("Send with real full auto words: %v", err)
	}
	detail, err := svc.Read(ctx, call, res.ID, 20)
	if err != nil || !detail.FullAuto {
		t.Fatalf("after Send full auto: %+v err=%v", detail, err)
	}
}
