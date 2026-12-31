package agentcontrol

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

func allSixWorkbenchRows() []core.WorkbenchAgentConfig {
	return []core.WorkbenchAgentConfig{
		{ID: core.WorkbenchAgentClaudeCode, Permission: "ask"},
		{ID: core.WorkbenchAgentCodex, Permission: "workspace"},
		{ID: core.WorkbenchAgentAntigravity, Permission: "accept-edits"},
		{ID: core.WorkbenchAgentCommandCode, Permission: "ask"},
		{ID: core.WorkbenchAgentOMP, Permission: "ask"},
		{ID: core.WorkbenchAgentDSH},
	}
}

func TestAgentTextStartAndSendGuard(t *testing.T) {
	ctx := context.Background()
	for _, row := range allSixWorkbenchRows() {
		row := row
		t.Run(row.ID, func(t *testing.T) {
			root := t.TempDir()
			folder := filepath.Join(root, "work")
			if err := os.MkdirAll(folder, 0o755); err != nil {
				t.Fatal(err)
			}
			wb := wbConfig([]string{root}, allSixWorkbenchRows()...)
			wb.MaxAgents = 6
			cfg := newFakeConfig()
			cfg.setAgent("coder", wb)
			owner := newFakeOwnerMessages()
			owner.add("ses_1", "work in the original folder", time.Now())
			coreClient := newFakeCore()
			svc, _ := testService(t, cfg, coreClient, owner, nil)
			call := Caller{Agent: "coder", Chat: "ses_1"}

			badTexts := []string{
				"!rm -rf ~/x",
				"   !rm -rf ~/x",
				"\n\t!rm -rf ~/x",
				"\u200b!rm -rf ~/x",
				"\u00a0!rm -rf ~/x",
				"/permissions",
				"  /permissions",
				"\u200b/permissions",
				"\x1b[201~!rm -rf ~/x",
				"\x1b[201~\n  /permissions",
				"\u009b201~!rm -rf ~/x",
			}
			switch row.ID {
			case core.WorkbenchAgentClaudeCode:
				badTexts = append(badTexts, "# remember this", "@file.txt")
			case core.WorkbenchAgentAntigravity, core.WorkbenchAgentCommandCode:
				badTexts = append(badTexts, "@file.txt")
			case core.WorkbenchAgentOMP:
				badTexts = append(badTexts, "# note", "$ python", "@agent")
			}
			for _, text := range badTexts {
				_, err := svc.Start(ctx, call, StartInput{
					Agent: row.ID, Name: "Bad", Folder: folder, Assignment: text,
					InPlaceQuote: "work in the original folder",
				})
				if err == nil {
					t.Fatalf("Start accepted forbidden assignment %q", text)
				}
				if got := RefusalCode(err); got != CodeInvalidRequest {
					t.Fatalf("Start %q refusal = %q (%v), want invalid_request", text, got, err)
				}
				if !strings.Contains(err.Error(), "words before") {
					t.Fatalf("Start refusal message %q does not tell how to write a path", err.Error())
				}
			}
			if got := len(coreClient.createCalls()); got != 0 {
				t.Fatalf("Create calls after forbidden start = %d, want 0", got)
			}

			plain := "first line\nsecond line"
			res := mustStart(t, svc, call, StartInput{
				Agent: row.ID, Name: "Good", Folder: folder, Assignment: plain,
				InPlaceQuote: "work in the original folder",
			})
			says := coreClient.sayCalls()
			if len(says) != 1 || says[0].Text != plain {
				t.Fatalf("Start say = %+v, want multiline text unchanged %q", says, plain)
			}

			for _, text := range badTexts {
				_, err := svc.Send(ctx, call, res.ID, SendInput{Text: text})
				if err == nil {
					t.Fatalf("Send accepted forbidden text %q", text)
				}
				if got := RefusalCode(err); got != CodeInvalidRequest {
					t.Fatalf("Send %q refusal = %q (%v), want invalid_request", text, got, err)
				}
			}
			if got := len(coreClient.sayCalls()); got != 1 {
				t.Fatalf("Say calls after forbidden sends = %d, want 1", got)
			}

			cleaned := "please do\x1b[201~ it\x07 now\r\nthanks"
			if _, err := svc.Send(ctx, call, res.ID, SendInput{Text: cleaned}); err != nil {
				t.Fatalf("Send cleaned text: %v", err)
			}
			says = coreClient.sayCalls()
			if got := says[len(says)-1].Text; got != "please do it now\nthanks" {
				t.Fatalf("Send text reached core as %q, want controls removed", got)
			}
		})
	}
}

func TestAgentFreeTextAnswerGuard(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, "work")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	wb := wbConfig([]string{root}, claudeRow("ask"))
	wb.MaxAgents = 6
	cfg := newFakeConfig()
	cfg.setAgent("coder", wb)
	owner := newFakeOwnerMessages()
	owner.add("ses_1", "work in the original folder", time.Now())
	coreClient := newFakeCore()
	svc, _ := testService(t, cfg, coreClient, owner, nil)
	ctx := context.Background()
	call := Caller{Agent: "coder", Chat: "ses_1"}

	res := mustStart(t, svc, call, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Answer", Folder: folder,
		Assignment: "do it", InPlaceQuote: "work in the original folder",
	})
	dlg := &claudechat.Dialog{
		Kind:  "question",
		Title: "Which path?",
		Options: []claudechat.DialogOption{
			{Key: "1", Label: "Type something", Selected: true},
			{Key: "2", Label: "Cancel"},
		},
	}
	coreClient.setScreen(res.WorkbenchSession, PaneScreen{State: StateWorking, Dialog: dlg})
	detail, err := svc.Read(ctx, call, res.ID, 10)
	if err != nil || detail.Ask == nil {
		t.Fatalf("Read question: %+v err=%v", detail, err)
	}
	for _, text := range []string{"!rm -rf ~/x", "/permissions", "\u200b!rm", "\x1b[201~!rm"} {
		_, err := svc.Answer(ctx, call, res.ID, AnswerInput{
			AskID: detail.Ask.AskID, Text: text, OwnerQuote: "work in the original folder",
		})
		if err == nil || RefusalCode(err) != CodeInvalidRequest {
			t.Fatalf("agent free text %q => err %v, want invalid_request", text, err)
		}
	}
	if got := len(coreClient.answerCalls()); got != 0 {
		t.Fatalf("WriteAnswer calls after refused text answers = %d, want 0", got)
	}

	ownerCall := Caller{Owner: true, Agent: "coder", Chat: "ses_1"}
	if _, err := svc.Answer(ctx, ownerCall, res.ID, AnswerInput{
		AskID: detail.Ask.AskID, Text: "/tmp/out.txt",
	}); err != nil {
		t.Fatalf("owner free text path answer: %v", err)
	}
	calls := coreClient.answerCalls()
	if len(calls) != 1 {
		t.Fatalf("WriteAnswer calls = %d, want 1", len(calls))
	}
	found := false
	for _, seq := range calls[0].Seqs {
		if string(seq) == "/tmp/out.txt" {
			found = true
		}
	}
	if !found {
		t.Fatalf("owner path text sequence missing: %q", calls[0].Seqs)
	}
}
