package agentcontrol

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

func TestAnswerPermissionOnceOnlyAndWriteInSanitized(t *testing.T) {
	root := t.TempDir()
	for _, sub := range []string{"codex", "agy", "omp"} {
		if err := os.MkdirAll(filepath.Join(root, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	wb := wbConfig([]string{root},
		core.WorkbenchAgentConfig{ID: core.WorkbenchAgentCodex},
		core.WorkbenchAgentConfig{ID: core.WorkbenchAgentAntigravity, Permission: "accept-edits"},
		core.WorkbenchAgentConfig{ID: core.WorkbenchAgentOMP, Permission: "ask"},
	)
	wb.MaxAgents = 6
	wb.Answers = core.WorkbenchAnswersFullAuto
	cfg := newFakeConfig()
	cfg.setAgent("coder", wb)
	owner := newFakeOwnerMessages()
	owner.add("ses_1", "work in the original folder", time.Now())
	coreClient := newFakeCore()
	svc, clock := testService(t, cfg, coreClient, owner, &fakeNotifier{})
	ctx := context.Background()
	call := Caller{Agent: "coder", Chat: "ses_1"}

	res := mustStart(t, svc, call, StartInput{
		Agent: core.WorkbenchAgentCodex, Name: "Codex", Folder: filepath.Join(root, "codex"),
		Assignment: "work", InPlaceQuote: "work in the original folder",
	})

	// 1. Permission ask on Codex with "(p)" shortcut for "don't ask again":
	// text "p", digit "2", non-once option "3", text alongside option "1", and
	// dialogs with no known this-once option must all be refused.
	codexPerm := &claudechat.Dialog{
		Kind:  "permission",
		Title: "Would you like to run the following command?",
		Lines: []string{"$ rm -rf build"},
		Options: []claudechat.DialogOption{
			{Key: "1", Label: "Yes, proceed (y)", Selected: true},
			{Key: "2", Label: "Yes, and don't ask again for commands that start with `rm` (p)"},
			{Key: "3", Label: "No, and tell Codex what to do differently (esc)"},
		},
	}
	coreClient.setPermissionDialog(res.WorkbenchSession, "rm -rf build", codexPerm)
	detail, err := svc.Read(ctx, call, res.ID, 10)
	if err != nil || detail.Ask == nil {
		t.Fatalf("Read: detail=%+v err=%v", detail, err)
	}
	askID := detail.Ask.AskID
	ownerCall := Caller{Owner: true, Agent: "coder", Chat: "ses_1"}

	for _, bad := range []struct {
		name   string
		caller Caller
		in     AnswerInput
	}{
		{"agent text p shortcut", call, AnswerInput{AskID: askID, Text: "p"}},
		{"agent text digit 2", call, AnswerInput{AskID: askID, Text: "2"}},
		{"owner text p shortcut without write-in", ownerCall, AnswerInput{AskID: askID, Text: "p"}},
		{"owner text digit 2 without write-in", ownerCall, AnswerInput{AskID: askID, Text: "2"}},
		{"agent option 1 with escape text", call, AnswerInput{AskID: askID, Option: "1", Text: "\x1b[B"}},
		{"owner option 1 with text", ownerCall, AnswerInput{AskID: askID, Option: "1", Text: "p"}},
		{"agent standing option 2", call, AnswerInput{AskID: askID, Option: "2"}},
		{"agent non-this-once option 3", call, AnswerInput{AskID: askID, Option: "3"}},
	} {
		t.Run(bad.name, func(t *testing.T) {
			_, err := svc.Answer(ctx, bad.caller, res.ID, bad.in)
			wantRefusal(t, err, CodeInvalidRequest)
		})
	}
	if got := len(coreClient.answerCalls()); got != 0 {
		t.Fatalf("WriteAnswer calls = %d after refused answers, want 0", got)
	}

	// Dialog without any known this-once option must also refuse agent answer.
	noOnceDlg := &claudechat.Dialog{
		Kind:  "permission",
		Title: "Would you like to run the following command?",
		Lines: []string{"$ rm -rf build"},
		Options: []claudechat.DialogOption{
			{Key: "1", Label: "Approve custom rule", Selected: true},
			{Key: "2", Label: "Cancel"},
		},
	}
	coreClient.setPermissionDialog(res.WorkbenchSession, "rm -rf build", noOnceDlg)
	detail, err = svc.Read(ctx, call, res.ID, 10)
	if err != nil || detail.Ask == nil {
		t.Fatalf("Read noOnce: %+v %v", detail, err)
	}
	_, err = svc.Answer(ctx, call, res.ID, AnswerInput{AskID: detail.Ask.AskID, Option: "1"})
	wantRefusal(t, err, CodeInvalidRequest)

	// 2. Question without a write-in option refuses text (such as "2" or "p"),
	// and a non-write-in option refuses attached text.
	qNoWriteIn := &claudechat.Dialog{
		Kind:  "question",
		Title: "Pick a color",
		Options: []claudechat.DialogOption{
			{Key: "1", Label: "Red", Selected: true},
			{Key: "2", Label: "Blue"},
		},
	}
	clock.Advance(time.Second)
	owner.add("ses_1", "pick option 2 or Purple", clock.Now())
	coreClient.setScreen(res.WorkbenchSession, PaneScreen{State: StateWorking, Dialog: qNoWriteIn})
	detail, err = svc.Read(ctx, call, res.ID, 10)
	if err != nil || detail.Ask == nil {
		t.Fatalf("Read qNoWriteIn: %+v %v", detail, err)
	}
	_, err = svc.Answer(ctx, call, res.ID, AnswerInput{AskID: detail.Ask.AskID, Text: "2", OwnerQuote: "option 2"})
	wantRefusal(t, err, CodeInvalidRequest)
	_, err = svc.Answer(ctx, call, res.ID, AnswerInput{AskID: detail.Ask.AskID, Option: "1", Text: "Purple", OwnerQuote: "option 2"})
	wantRefusal(t, err, CodeInvalidRequest)

	// 3. Real write-in field on Antigravity question strips escape sequences
	// and control characters, refuses pure-control text, and opens Write-in
	// with Enter before typing a digit so "2" cannot pick option 2.
	agyRes := mustStart(t, svc, call, StartInput{
		Agent: core.WorkbenchAgentAntigravity, Name: "Agy", Folder: filepath.Join(root, "agy"),
		Assignment: "ask", InPlaceQuote: "work in the original folder",
	})
	agyQ := &claudechat.Dialog{
		Kind:  "question",
		Title: "Pick a number or custom value",
		Options: []claudechat.DialogOption{
			{Key: "1", Label: "One", Selected: true},
			{Key: "2", Label: "Don't ask again"},
			{Key: "3", Label: "Write-in..."},
		},
	}
	coreClient.setScreen(agyRes.WorkbenchSession, PaneScreen{State: StateWorking, Dialog: agyQ})
	detail, err = svc.Read(ctx, call, agyRes.ID, 10)
	if err != nil || detail.Ask == nil {
		t.Fatalf("Read agyQ: %+v %v", detail, err)
	}
	// Pure control / escape sequence text is refused.
	_, err = svc.Answer(ctx, ownerCall, agyRes.ID, AnswerInput{
		AskID: detail.Ask.AskID, Text: "\x1b[B\r\n\t\x03",
	})
	wantRefusal(t, err, CodeInvalidRequest)

	// Sanitized text strips CSI, OSC and control bytes, moves down twice to
	// "3. Write-in...", presses Enter to open "Your answer:", types "2", then Enter.
	if _, err := svc.Answer(ctx, ownerCall, agyRes.ID, AnswerInput{
		AskID: detail.Ask.AskID, Text: "\x1b[B\x1b]0;evil\x072\r\n\x03",
	}); err != nil {
		t.Fatalf("owner write-in answer: %v", err)
	}
	calls := coreClient.answerCalls()
	if len(calls) != 1 {
		t.Fatalf("WriteAnswer calls = %d, want 1", len(calls))
	}
	wantSeqs := [][]byte{[]byte("\x1b[B"), []byte("\x1b[B"), []byte("\r"), []byte("2"), []byte("\r")}
	if len(calls[0].Seqs) != len(wantSeqs) {
		t.Fatalf("agy write-in seqs = %q, want %q", calls[0].Seqs, wantSeqs)
	}
	for i := range wantSeqs {
		if !bytes.Equal(calls[0].Seqs[i], wantSeqs[i]) {
			t.Fatalf("agy write-in seq[%d] = %q, want %q (all=%q)", i, calls[0].Seqs[i], wantSeqs[i], calls[0].Seqs)
		}
	}

	// 4. OMP's "Other: type your own" question option is recognized as a real write-in field.
	ompRes := mustStart(t, svc, call, StartInput{
		Agent: core.WorkbenchAgentOMP, Name: "OMP", Folder: filepath.Join(root, "omp"),
		Assignment: "ask", InPlaceQuote: "work in the original folder",
	})
	ompQ := &claudechat.Dialog{
		Kind:  "question",
		Title: "Which color?",
		Options: []claudechat.DialogOption{
			{Key: "1", Label: "Red", Selected: true},
			{Key: "2", Label: "Other: type your own"},
		},
	}
	coreClient.setScreen(ompRes.WorkbenchSession, PaneScreen{State: StateWorking, Dialog: ompQ})
	detail, err = svc.Read(ctx, call, ompRes.ID, 10)
	if err != nil || detail.Ask == nil {
		t.Fatalf("Read ompQ: %+v %v", detail, err)
	}
	if _, err := svc.Answer(ctx, call, ompRes.ID, AnswerInput{
		AskID: detail.Ask.AskID, Text: "Purple\x1b[A", OwnerQuote: "option 2",
	}); err != nil {
		t.Fatalf("OMP write-in answer: %v", err)
	}
	calls = coreClient.answerCalls()
	last := calls[len(calls)-1].Seqs
	for _, seq := range last {
		if bytes.Contains(seq, []byte("Purple\x1b")) {
			t.Fatalf("escape sequence leaked into typed text: %q", last)
		}
	}
}
