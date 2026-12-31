package agentcontrol

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
)

func TestFullAutoSentenceTable(t *testing.T) {
	at := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name     string
		sentence string
		quote    string
		want     bool
	}{
		{"bare English", "full auto", "full auto", true},
		{"bare Indonesian particle", "full auto aja", "full auto", true},
		{"saja", "full auto saja", "full auto", true},
		{"please", "full auto please", "full auto", true},
		{"pakai", "pakai full auto", "pakai full auto", true},
		{"use", "use full auto", "use full auto", true},
		{"suruh", "suruh full auto", "suruh full auto", true},
		{"run it in", "run it in full auto", "run it in full auto", true},
		{"please use", "please use full auto", "use full auto", true},
		{"make this one", "make this one full auto please", "this one full auto", true},
		{"task before with in", "please fix the login test in full auto", "full auto", true},
		{"task before with di", "tolong kerjakan ini di full auto", "di full auto", true},
		{"task after untuk", "full auto untuk fix login test", "full auto", true},
		{"task after colon", "full auto: fix the login test", "full auto", true},
		{"task after comma", "full auto, fix the login test", "full auto", true},
		{"task before comma", "fix the login test, full auto", "full auto", true},
		{"use to task", "use full auto to fix the login test", "use full auto", true},
		{"pakai untuk task", "pakai full auto untuk fix login test", "pakai full auto", true},
		{"suruh untuk task", "suruh full auto untuk task ini", "suruh full auto", true},
		{"jalankan", "jalankan full auto", "jalankan full auto", true},
		{"turn on", "turn on full auto", "full auto", true},
		{"do it in", "do it in full auto", "it in full auto", true},
		{"thanks suffix", "please fix the login test in full auto, thanks", "full auto", true},
		{"task before pakai", "fix login test pakai full auto", "pakai full auto", true},

		{"do not", "do not use full auto", "full auto", false},
		{"dont apostrophe", "don't use full auto", "full auto", false},
		{"jangan", "jangan pakai full auto", "full auto", false},
		{"tidak", "tidak pakai full auto", "full auto", false},
		{"nggak", "nggak usah full auto", "full auto", false},
		{"ga", "ga full auto", "full auto", false},
		{"bukan", "bukan full auto", "full auto", false},
		{"never", "never use full auto", "full auto", false},
		{"no", "no full auto", "full auto", false},
		{"without", "without full auto", "full auto", false},
		{"stop", "stop full auto", "full auto", false},
		{"off", "turn off full auto", "full auto", false},
		{"matikan", "matikan full auto", "full auto", false},
		{"question mark", "what does full auto do?", "full auto", false},
		{"question no mark", "what does full auto do", "full auto", false},
		{"question is", "is full auto on", "full auto", false},
		{"question indonesian", "apakah full auto aman?", "full auto", false},
		{"question buat apa", "full auto buat apa", "full auto", false},
		{"if before", "if you use full auto", "full auto", false},
		{"if after", "use full auto if tests fail", "full auto", false},
		{"unless", "unless full auto", "full auto", false},
		{"kalau", "kalau full auto", "full auto", false},
		{"kecuali", "kecuali full auto", "full auto", false},
		{"nanti", "nanti full auto", "full auto", false},
		{"double quoted", `use "full auto"`, "full auto", false},
		{"single quoted", `use 'full auto'`, "full auto", false},
		{"backtick", "use `full auto`", "full auto", false},
		{"code fence", "```\nfull auto\n```", "full auto", false},
		{"code fence same line", "``` full auto ```", "full auto", false},
		{"statement is broken", "full auto is broken", "full auto", false},
		{"statement before", "broken full auto", "full auto", false},
		{"full auto question", "full auto?", "full auto", false},
		{"maybe", "full auto maybe", "full auto", false},
		{"mode is on", "full auto mode is on", "full auto", false},
		{"we use statement", "kami pakai full auto", "full auto", false},
		{"quote not in sentence", "use full auto", "full auto aja", false},
		{"fragment quote", "use full auto", "ful auto", false},
		{"quote missing", "use full auto", "not in chat", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := quoteAsksFullAuto([]OwnerMessage{{Text: tc.sentence, At: at}}, tc.quote)
			if got != tc.want {
				t.Fatalf("quoteAsksFullAuto(%q, %q) = %v, want %v", tc.sentence, tc.quote, got, tc.want)
			}
		})
	}
}

func fullAutoStartCase(t *testing.T, messages []OwnerMessage, at time.Time, quote string) (Result, error) {
	t.Helper()
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	initGitRepo(t, repo)
	cfg := newFakeConfig()
	wb := wbConfig([]string{root}, claudeRow("ask"))
	wb.MaxAgents = 10
	cfg.setAgent("coder", wb)
	owner := newFakeOwnerMessages()
	for _, m := range messages {
		owner.add("ses_1", m.Text, m.At)
	}
	coreClient := newFakeCore()
	svc, _ := testService(t, cfg, coreClient, owner, nil)
	return svc.Start(context.Background(), Caller{Agent: "coder", Chat: "ses_1"}, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Full auto case", Folder: repo,
		Assignment: "fix the login test", FullAutoQuote: quote,
	})
}

func TestFullAutoNewestMessageAndOlderMessage(t *testing.T) {
	t0 := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Minute)

	t.Run("later negative wins over earlier yes", func(t *testing.T) {
		res, err := fullAutoStartCase(t, []OwnerMessage{
			{Text: "use full auto", At: t0},
			{Text: "jangan full auto", At: t1},
		}, t1, "full auto")
		wantRefusal(t, err, CodeQuoteNotFound)
		if !strings.Contains(err.Error(), "ask the owner") || !strings.Contains(err.Error(), "without Full auto") {
			t.Fatalf("refusal %q does not tell the agent to ask the owner or go on without Full auto", err.Error())
		}
		if res.ID != "" {
			t.Fatalf("ID = %q after refusal, want empty", res.ID)
		}
	})

	t.Run("later yes wins over earlier negative", func(t *testing.T) {
		res, err := fullAutoStartCase(t, []OwnerMessage{
			{Text: "jangan full auto", At: t0},
			{Text: "use full auto", At: t1},
		}, t1, "use full auto")
		if err != nil {
			t.Fatalf("Start with later yes: %v", err)
		}
		if !res.FullAuto {
			t.Fatal("FullAuto = false, want true")
		}
	})

	t.Run("quote message older than the newest owner request is refused", func(t *testing.T) {
		_, err := fullAutoStartCase(t, []OwnerMessage{
			{Text: "use full auto", At: t0},
			{Text: "fix the login test", At: t1},
		}, t1, "use full auto")
		wantRefusal(t, err, CodeQuoteNotFound)
		if !strings.Contains(err.Error(), "without Full auto") {
			t.Fatalf("refusal %q lacks the without Full auto guidance", err.Error())
		}
	})

	t.Run("quote from an older yes while a newer full auto sentence exists", func(t *testing.T) {
		_, err := fullAutoStartCase(t, []OwnerMessage{
			{Text: "full auto aja", At: t0},
			{Text: "use full auto", At: t1},
		}, t1, "full auto aja")
		wantRefusal(t, err, CodeQuoteNotFound)
	})
}

func TestFullAutoSendRefusesStaleOwnerMessage(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, "work")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := newFakeConfig()
	wb := wbConfig([]string{root}, claudeRow("ask"))
	wb.MaxAgents = 6
	cfg.setAgent("coder", wb)
	owner := newFakeOwnerMessages()
	coreClient := newFakeCore()
	svc, clock := testService(t, cfg, coreClient, owner, nil)
	ctx := context.Background()
	call := Caller{Agent: "coder", Chat: "ses_1"}

	owner.add("ses_1", "work in the original folder", clock.Now().Add(-2*time.Hour))
	owner.add("ses_1", "use full auto", clock.Now().Add(-time.Hour))
	res := mustStart(t, svc, call, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Stale", Folder: folder,
		Assignment: "do it", InPlaceQuote: "work in the original folder",
	})

	// The full auto words came before this coding agent started.
	_, err := svc.Send(ctx, call, res.ID, SendInput{Text: "continue", FullAutoQuote: "use full auto"})
	wantRefusal(t, err, CodeQuoteNotFound)
	detail, err := svc.Read(ctx, call, res.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if detail.FullAuto {
		t.Fatal("FullAuto turned on from a stale owner message")
	}

	clock.Advance(2 * time.Hour)
	owner.add("ses_1", "use full auto", clock.Now())
	if _, err := svc.Send(ctx, call, res.ID, SendInput{Text: "continue", FullAutoQuote: "use full auto"}); err != nil {
		t.Fatalf("Send with fresh owner message: %v", err)
	}
	detail, err = svc.Read(ctx, call, res.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if !detail.FullAuto {
		t.Fatal("FullAuto = false after a fresh owner message")
	}
}
