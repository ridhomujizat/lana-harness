package agentcontrol

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

func TestQuoteMatchesPartWholeWords(t *testing.T) {
	msgs := []OwnerMessage{
		{Text: "Please use BLUE for the header", At: time.Now()},
		{Text: "Blue", At: time.Now()},
		{Text: "yes!", At: time.Now()},
	}
	cases := []struct {
		name  string
		quote string
		want  bool
	}{
		{"two char fragment", "th", false},
		{"inside word", "lue", false},
		{"word fragment", "head", false},
		{"one word not complete", "header", false},
		{"one word not complete use", "use", false},
		{"whole words two", "use BLUE", true},
		{"whole words lowercase", "use blue", true},
		{"three words", "BLUE for the header", true},
		{"whole message", "Please use BLUE for the header", true},
		{"whole one word message", "Blue", true},
		{"whole one word case", "blue", true},
		{"whole message with punctuation", "yes!", true},
		{"punctuation stripped not complete", "yes", false},
		{"fragment across words", "use BL", false},
		{"empty", "", false},
		{"one char", "B", false},
		{"missing", "red", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := quoteMatchesPart(msgs, tc.quote); got != tc.want {
				t.Fatalf("quoteMatchesPart(%q) = %v, want %v", tc.quote, got, tc.want)
			}
		})
	}
}

func TestQuestionAnswerRefusesTwoCharacterFragment(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, "plain")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	wb := wbConfig([]string{root}, claudeRow("ask"))
	wb.MaxAgents = 6
	cfg := newFakeConfig()
	cfg.setAgent("coder", wb)
	owner := newFakeOwnerMessages()
	owner.add("ses_1", overlapOwnerWords, time.Now())
	coreClient := newFakeCore()
	svc, _ := testService(t, cfg, coreClient, owner, nil)
	ctx := context.Background()
	call := Caller{Agent: "coder", Chat: "ses_1"}
	res := mustStart(t, svc, call, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Quote", Folder: folder,
		Assignment: "do it", InPlaceQuote: overlapOwnerWords,
	})
	coreClient.setScreen(res.WorkbenchSession, PaneScreen{
		State: StateWorking,
		Dialog: &claudechat.Dialog{
			Kind: "question", Title: "Which color?",
			Options: []claudechat.DialogOption{
				{Key: "1", Label: "Red", Selected: true},
				{Key: "2", Label: "Blue"},
			},
		},
	})
	detail, err := svc.Read(ctx, call, res.ID, 10)
	if err != nil || detail.Ask == nil {
		t.Fatalf("Read: %+v err=%v", detail.Ask, err)
	}
	owner.add("ses_1", "Please use BLUE for the header", time.Now())
	for _, quote := range []string{"th", "lue", "header", "use", "BL"} {
		_, err := svc.Answer(ctx, call, res.ID, AnswerInput{
			AskID: detail.Ask.AskID, Option: "2", OwnerQuote: quote,
		})
		wantRefusal(t, err, CodeQuoteNotFound)
	}
	if got := len(coreClient.answerCalls()); got != 0 {
		t.Fatalf("WriteAnswer calls after fragment quotes = %d, want 0", got)
	}
	if _, err := svc.Answer(ctx, call, res.ID, AnswerInput{
		AskID: detail.Ask.AskID, Option: "2", OwnerQuote: "use BLUE",
	}); err != nil {
		t.Fatalf("Answer with whole words: %v", err)
	}
	if got := len(coreClient.answerCalls()); got != 1 {
		t.Fatalf("WriteAnswer calls = %d, want 1", got)
	}
}
