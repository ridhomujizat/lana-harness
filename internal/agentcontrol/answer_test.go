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

func permissionDialog(command string, options ...claudechat.DialogOption) *claudechat.Dialog {
	if len(options) == 0 {
		options = []claudechat.DialogOption{
			{Key: "1", Label: "Yes", Selected: true},
			{Key: "2", Label: "No"},
		}
	}
	return &claudechat.Dialog{
		Kind: "permission", Title: "Do you want to proceed?",
		Lines:   []string{"Bash(" + command + ")"},
		Options: options,
	}
}

func questionDialog(title string, options ...claudechat.DialogOption) *claudechat.Dialog {
	if len(options) == 0 {
		options = []claudechat.DialogOption{
			{Key: "1", Label: "Red", Selected: true},
			{Key: "2", Label: "Blue"},
		}
	}
	return &claudechat.Dialog{
		Kind: "question", Title: title,
		Lines:   []string{title},
		Options: options,
	}
}

func answerTestStart(t *testing.T, wb *core.WorkbenchConfig) (*Service, *fakeCore, *fakeOwnerMessages, *fakeNotifier, *fakeClock, Caller, Result) {
	t.Helper()
	root := t.TempDir()
	folder := filepath.Join(root, "work")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	wb.Folders = []string{root}
	cfg := newFakeConfig()
	cfg.setAgent("coder", wb)
	owner := newFakeOwnerMessages()
	owner.add("ses_1", "work in the original folder", time.Now())
	coreClient := newFakeCore()
	notify := &fakeNotifier{}
	svc, clock := testService(t, cfg, coreClient, owner, notify)
	call := Caller{Agent: "coder", Chat: "ses_1"}
	res := mustStart(t, svc, call, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Test agent", Folder: folder,
		Assignment: "do it", InPlaceQuote: "work in the original folder",
	})
	return svc, coreClient, owner, notify, clock, call, res
}

func TestLightAnsweredOnceNoWake(t *testing.T) {
	svc, coreClient, _, notify, _, call, res := answerTestStart(t, wbConfig(nil, claudeRow("ask")))
	ctx := context.Background()
	dlg := permissionDialog("go test ./...",
		claudechat.DialogOption{Key: "1", Label: "Yes"},
		claudechat.DialogOption{Key: "2", Label: "Yes, and don't ask again for go test commands", Selected: true},
		claudechat.DialogOption{Key: "3", Label: "No"},
	)
	coreClient.setPermissionDialog(res.WorkbenchSession, "go test ./...", dlg)

	detail, err := svc.Read(ctx, call, res.ID, 20)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if detail.Ask != nil {
		t.Fatalf("Ask = %+v after a light permission was answered", detail.Ask)
	}
	if detail.State != StateWorking {
		t.Fatalf("State = %q, want working", detail.State)
	}
	if len(detail.Log) != 1 {
		t.Fatalf("Log = %+v, want one rule answer", detail.Log)
	}
	entry := detail.Log[0]
	if entry.By != ByRule || entry.Who != "coder" || entry.Answer != "Yes, this once" || entry.Class != ClassLight || entry.Reason == "" {
		t.Fatalf("rule answer = %+v", entry)
	}
	if !strings.Contains(entry.Asked, "go test ./...") {
		t.Fatalf("Asked = %q, want the command", entry.Asked)
	}
	answers := coreClient.answerCalls()
	if len(answers) != 1 {
		t.Fatalf("WriteAnswer calls = %d, want 1", len(answers))
	}
	if answers[0].Agent != "claude" {
		t.Fatalf("answer agent = %q, want claude", answers[0].Agent)
	}
	// The cursor was on option 2; "Yes, this once" is option 1, one Up and Enter.
	if len(answers[0].Seqs) != 2 || string(answers[0].Seqs[0]) != "\x1b[A" || string(answers[0].Seqs[1]) != "\r" {
		t.Fatalf("answer keys = %q, want Up then Enter", answers[0].Seqs)
	}
	if got := notify.count(); got != 0 {
		t.Fatalf("notices = %d, want no wake for a light permission request", got)
	}

	// The same dialog still on screen is not answered a second time.
	if _, err := svc.Observe(ctx, res.ID); err != nil {
		t.Fatalf("Observe again: %v", err)
	}
	detail, err = svc.Read(ctx, call, res.ID, 20)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(coreClient.answerCalls()); got != 1 {
		t.Fatalf("WriteAnswer calls after a second look = %d, want 1", got)
	}
	if len(detail.Log) != 1 {
		t.Fatalf("Log after a second look = %d, want 1", len(detail.Log))
	}

	// Once the dialog is gone no terminal answer is logged for it.
	coreClient.clearDialog(res.WorkbenchSession)
	detail, err = svc.Read(ctx, call, res.ID, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Log) != 1 || detail.Ask != nil {
		t.Fatalf("after dialog closed: ask=%+v log=%d", detail.Ask, len(detail.Log))
	}
}

func TestQuoteMustExist(t *testing.T) {
	svc, coreClient, owner, _, _, call, res := answerTestStart(t, wbConfig(nil, claudeRow("ask")))
	ctx := context.Background()
	coreClient.setDialog(res.WorkbenchSession, questionDialog("Which color should the header be?"))

	detail, err := svc.Read(ctx, call, res.ID, 20)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if detail.Ask == nil || detail.Ask.AskID == "" {
		t.Fatal("question ask is missing")
	}
	if detail.State != StateLanaAnswering {
		t.Fatalf("State = %q, want lana_answering", detail.State)
	}
	askID := detail.Ask.AskID
	if detail.Ask.Kind != AskKindQuestion || detail.Ask.Class != ClassHeavy {
		t.Fatalf("ask = %+v, want a question before a quote", detail.Ask)
	}

	_, err = svc.Answer(ctx, call, res.ID, AnswerInput{AskID: askID, Option: "2", OwnerQuote: "fuchsia"})
	wantRefusal(t, err, CodeQuoteNotFound)
	if got := len(coreClient.answerCalls()); got != 0 {
		t.Fatalf("typed keys = %d after a missing quote, want 0", got)
	}

	_, err = svc.Answer(ctx, call, res.ID, AnswerInput{AskID: askID, Option: "2"})
	wantRefusal(t, err, CodeAskIsHeavy)
	if got := len(coreClient.answerCalls()); got != 0 {
		t.Fatalf("typed keys without a quote = %d, want 0", got)
	}

	detail, err = svc.Read(ctx, call, res.ID, 20)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Ask == nil || detail.Ask.AskID != askID {
		t.Fatalf("ask after refused answers = %+v, want %q", detail.Ask, askID)
	}

	owner.add("ses_1", "Please   use   BLUE for the header", time.Now())
	if _, err := svc.Answer(ctx, call, res.ID, AnswerInput{
		AskID: askID, Option: "2", OwnerQuote: "use BLUE for the header",
	}); err != nil {
		t.Fatalf("Answer with the owner's words: %v", err)
	}
	answers := coreClient.answerCalls()
	if len(answers) != 1 {
		t.Fatalf("WriteAnswer calls = %d, want 1", len(answers))
	}
	if len(answers[0].Seqs) != 2 || string(answers[0].Seqs[0]) != "\x1b[B" || string(answers[0].Seqs[1]) != "\r" {
		t.Fatalf("answer keys = %q, want Down then Enter for option 2", answers[0].Seqs)
	}
	detail, err = svc.Read(ctx, call, res.ID, 20)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Ask != nil || detail.State != StateWorking {
		t.Fatalf("after answer: ask=%+v state=%q", detail.Ask, detail.State)
	}
	if len(detail.Log) != 1 {
		t.Fatalf("Log = %d, want 1", len(detail.Log))
	}
	entry := detail.Log[0]
	if entry.By != ByAgent || entry.Who != "coder" || entry.Answer != "Blue" ||
		entry.Class != ClassLight || entry.Reason != "owner words" ||
		entry.Quote != "use BLUE for the header" {
		t.Fatalf("answer log = %+v", entry)
	}
}

func TestHeavyAnswerRefused(t *testing.T) {
	svc, coreClient, owner, notify, clock, call, res := answerTestStart(t, wbConfig(nil, claudeRow("ask")))
	ctx := context.Background()
	coreClient.setPermissionDialog(res.WorkbenchSession, "git push origin main", permissionDialog("git push origin main"))

	detail, err := svc.Read(ctx, call, res.ID, 20)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if detail.Ask == nil || detail.Ask.Class != ClassHeavy {
		t.Fatalf("ask = %+v, want heavy", detail.Ask)
	}
	if detail.State != StateNeedsOwner {
		t.Fatalf("State = %q, want needs_owner", detail.State)
	}
	askID := detail.Ask.AskID
	if !strings.Contains(detail.Ask.Reason, "push") {
		t.Fatalf("reason = %q, want git push", detail.Ask.Reason)
	}
	if notify.count() == 0 {
		t.Fatal("a heavy ask did not report a notice event")
	}

	// The Lana agent's own answer is refused.
	_, err = svc.Answer(ctx, call, res.ID, AnswerInput{AskID: askID, Option: "1"})
	wantRefusal(t, err, CodeAskIsHeavy)
	_, err = svc.Answer(ctx, call, res.ID, AnswerInput{AskID: askID, Option: "1", OwnerQuote: "invented words"})
	wantRefusal(t, err, CodeQuoteNotFound)
	if got := len(coreClient.answerCalls()); got != 0 {
		t.Fatalf("typed keys = %d, want 0 after refused heavy answers", got)
	}

	// The owner can answer the card.
	ownerCall := Caller{Owner: true, Agent: "coder", Chat: "ses_1"}
	if _, err := svc.Answer(ctx, ownerCall, res.ID, AnswerInput{AskID: askID, Option: "1"}); err != nil {
		t.Fatalf("owner Answer: %v", err)
	}
	answers := coreClient.answerCalls()
	if len(answers) != 1 {
		t.Fatalf("WriteAnswer calls = %d, want 1", len(answers))
	}
	detail, err = svc.Read(ctx, call, res.ID, 20)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Ask != nil || detail.State != StateWorking {
		t.Fatalf("after owner answer: ask=%+v state=%q", detail.Ask, detail.State)
	}
	if len(detail.Log) != 1 || detail.Log[0].By != ByOwner || detail.Log[0].Who != "" || detail.Log[0].Answer != "Yes" {
		t.Fatalf("owner answer log = %+v", detail.Log)
	}

	// A second heavy ask can be passed on only with the whole of an owner
	// message newer than the ask.
	coreClient.setPermissionDialog(res.WorkbenchSession, "git push origin release", permissionDialog("git push origin release"))
	detail, err = svc.Read(ctx, call, res.ID, 20)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Ask == nil || detail.Ask.AskID == askID {
		t.Fatalf("second ask = %+v, want a new ask id", detail.Ask)
	}
	ask2 := detail.Ask.AskID
	owner.add("ses_1", "push the release branch", clock.Now())
	_, err = svc.Answer(ctx, call, res.ID, AnswerInput{
		AskID: ask2, Option: "1", OwnerQuote: "push the release branch",
	})
	wantRefusal(t, err, CodeQuoteNotFound) // same time as the ask is not newer

	clock.Advance(time.Minute)
	owner.add("ses_1", "please push the release branch now", clock.Now())
	if _, err := svc.Answer(ctx, call, res.ID, AnswerInput{
		AskID: ask2, Option: "1", OwnerQuote: "please push the release branch now",
	}); err != nil {
		t.Fatalf("pass on the owner's newer answer: %v", err)
	}
	if got := len(coreClient.answerCalls()); got != 2 {
		t.Fatalf("WriteAnswer calls = %d, want 2", got)
	}
	detail, err = svc.Read(ctx, call, res.ID, 20)
	if err != nil {
		t.Fatal(err)
	}
	last := detail.Log[len(detail.Log)-1]
	if last.By != ByAgent || last.Quote != "please push the release branch now" || last.Class != ClassHeavy {
		t.Fatalf("passed on answer log = %+v", last)
	}
}

func TestStaleAskTypesNothing(t *testing.T) {
	svc, coreClient, owner, _, _, call, res := answerTestStart(t, wbConfig(nil, claudeRow("ask")))
	ctx := context.Background()
	coreClient.setDialog(res.WorkbenchSession, questionDialog("Which color should the header be?"))
	detail, err := svc.Read(ctx, call, res.ID, 20)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	askA := detail.Ask.AskID
	owner.add("ses_1", "pick blue", time.Now())

	// The dialog changes between reading and typing.
	coreClient.setDialog(res.WorkbenchSession, questionDialog("Which shape should the icon have?",
		claudechat.DialogOption{Key: "1", Label: "Square", Selected: true},
		claudechat.DialogOption{Key: "2", Label: "Circle"},
	))
	_, err = svc.Answer(ctx, call, res.ID, AnswerInput{AskID: askA, Option: "2", OwnerQuote: "pick blue"})
	wantRefusal(t, err, CodeAskGone)
	if got := len(coreClient.answerCalls()); got != 0 {
		t.Fatalf("typed keys = %d after the dialog changed, want 0", got)
	}
	detail, err = svc.Read(ctx, call, res.ID, 20)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Ask == nil || detail.Ask.AskID == askA {
		t.Fatalf("list did not update to the new dialog: %+v", detail.Ask)
	}
	if len(detail.Log) != 0 {
		t.Fatalf("Log = %+v, want no answer recorded for the stale ask", detail.Log)
	}
	askB := detail.Ask.AskID

	// The current ask can be answered once; a repeat types nothing.
	if _, err := svc.Answer(ctx, call, res.ID, AnswerInput{AskID: askB, Option: "2", OwnerQuote: "pick blue"}); err != nil {
		t.Fatalf("Answer new ask: %v", err)
	}
	if got := len(coreClient.answerCalls()); got != 1 {
		t.Fatalf("WriteAnswer calls = %d, want 1", got)
	}
	_, err = svc.Answer(ctx, call, res.ID, AnswerInput{AskID: askB, Option: "2", OwnerQuote: "pick blue"})
	wantRefusal(t, err, CodeAskGone)
	if got := len(coreClient.answerCalls()); got != 1 {
		t.Fatalf("WriteAnswer calls after repeat = %d, want 1", got)
	}

	// A dialog that disappears before the answer arrives also types nothing.
	coreClient.setDialog(res.WorkbenchSession, questionDialog("Which font?"))
	detail, err = svc.Read(ctx, call, res.ID, 20)
	if err != nil {
		t.Fatal(err)
	}
	askC := detail.Ask.AskID
	coreClient.clearDialog(res.WorkbenchSession)
	_, err = svc.Answer(ctx, call, res.ID, AnswerInput{AskID: askC, Option: "1", OwnerQuote: "pick blue"})
	wantRefusal(t, err, CodeAskGone)
	if got := len(coreClient.answerCalls()); got != 1 {
		t.Fatalf("WriteAnswer calls after dialog disappeared = %d, want 1", got)
	}
}

func TestFullAutoInsideAndOutside(t *testing.T) {
	wb := wbConfig(nil, claudeRow("ask"))
	wb.Answers = core.WorkbenchAnswersFullAuto
	svc, coreClient, _, _, _, call, res := answerTestStart(t, wb)
	if !res.FullAuto {
		t.Fatal("FullAuto = false, want true from the setting")
	}
	ctx := context.Background()

	// A heavy local action proven inside the folder is answered by the Lana agent in Full auto.
	coreClient.setPermissionDialog(res.WorkbenchSession, "rm -rf build", permissionDialog("rm -rf build"))
	detail, err := svc.Read(ctx, call, res.ID, 20)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if detail.Ask == nil || detail.Ask.Class != ClassHeavy || detail.State != StateLanaAnswering {
		t.Fatalf("inside ask = %+v state=%q, want heavy and lana_answering", detail.Ask, detail.State)
	}
	if _, err := svc.Answer(ctx, call, res.ID, AnswerInput{AskID: detail.Ask.AskID, Option: "1"}); err != nil {
		t.Fatalf("Answer heavy action inside Full auto: %v", err)
	}
	if got := len(coreClient.answerCalls()); got != 1 {
		t.Fatalf("WriteAnswer calls = %d, want 1", got)
	}

	// Every git push acts on a remote and goes to the owner, even in Full auto.
	coreClient.setPermissionDialog(res.WorkbenchSession, "git push origin main", permissionDialog("git push origin main"))
	detail, err = svc.Read(ctx, call, res.ID, 20)
	if err != nil {
		t.Fatalf("Read git push: %v", err)
	}
	if detail.Ask == nil || detail.Ask.Class != ClassHeavy || detail.State != StateNeedsOwner {
		t.Fatalf("git push ask = %+v state=%q, want heavy and needs_owner", detail.Ask, detail.State)
	}
	_, err = svc.Answer(ctx, call, res.ID, AnswerInput{AskID: detail.Ask.AskID, Option: "1"})
	wantRefusal(t, err, CodeAskIsHeavy)
	ownerCall := Caller{Owner: true, Agent: "coder", Chat: "ses_1"}
	if _, err := svc.Answer(ctx, ownerCall, res.ID, AnswerInput{AskID: detail.Ask.AskID, Option: "1"}); err != nil {
		t.Fatalf("owner answer git push Full auto: %v", err)
	}
	if got := len(coreClient.answerCalls()); got != 2 {
		t.Fatalf("WriteAnswer calls after owner push answer = %d, want 2", got)
	}

	// An ask that reaches outside the folder still goes to the owner.
	coreClient.setPermissionDialog(res.WorkbenchSession, "cat /etc/passwd", permissionDialog("cat /etc/passwd"))
	detail, err = svc.Read(ctx, call, res.ID, 20)
	if err != nil {
		t.Fatalf("Read outside: %v", err)
	}
	if detail.Ask == nil || detail.Ask.Class != ClassHeavy || detail.State != StateNeedsOwner {
		t.Fatalf("outside ask = %+v state=%q, want heavy and needs_owner", detail.Ask, detail.State)
	}
	_, err = svc.Answer(ctx, call, res.ID, AnswerInput{AskID: detail.Ask.AskID, Option: "1"})
	wantRefusal(t, err, CodeAskIsHeavy)
	if got := len(coreClient.answerCalls()); got != 2 {
		t.Fatalf("WriteAnswer calls after refused outside answer = %d, want 2", got)
	}
	if _, err := svc.Answer(ctx, ownerCall, res.ID, AnswerInput{AskID: detail.Ask.AskID, Option: "1"}); err != nil {
		t.Fatalf("owner answer outside Full auto: %v", err)
	}
	if got := len(coreClient.answerCalls()); got != 3 {
		t.Fatalf("WriteAnswer calls after owner answer = %d, want 3", got)
	}

	// An env-prefixed command can leave the folder; Full auto must still send
	// it to the owner instead of letting the Lana agent answer it.
	coreClient.setPermissionDialog(res.WorkbenchSession, "FOO=bar rm -rf ../other-repo", permissionDialog("FOO=bar rm -rf ../other-repo"))
	detail, err = svc.Read(ctx, call, res.ID, 20)
	if err != nil {
		t.Fatalf("Read env prefix: %v", err)
	}
	if detail.Ask == nil || detail.Ask.Class != ClassHeavy || detail.State != StateNeedsOwner {
		t.Fatalf("env-prefixed ask = %+v state=%q, want heavy and needs_owner", detail.Ask, detail.State)
	}
	if _, err := svc.Answer(ctx, call, res.ID, AnswerInput{AskID: detail.Ask.AskID, Option: "1"}); err == nil {
		t.Fatal("Lana agent answered an env-prefixed outside command in Full auto")
	}

	// A working directory outside the folder is outside and goes to the owner.
	coreClient.setScreen(res.WorkbenchSession, PaneScreen{
		State:      StateWorking,
		Command:    "go test ./...",
		WorkingDir: "/tmp/other-project",
		Dialog:     permissionDialog("go test ./..."),
	})
	detail, err = svc.Read(ctx, call, res.ID, 20)
	if err != nil {
		t.Fatalf("Read working dir: %v", err)
	}
	if detail.Ask == nil || detail.Ask.Class != ClassHeavy || detail.State != StateNeedsOwner {
		t.Fatalf("working dir ask = %+v state=%q, want heavy and needs_owner", detail.Ask, detail.State)
	}
}

func TestFullAutoFromOwnerWords(t *testing.T) {
	root := t.TempDir()
	dirA := filepath.Join(root, "a")
	dirB := filepath.Join(root, "b")
	for _, dir := range []string{dirA, dirB} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg := newFakeConfig()
	cfg.setAgent("coder", wbConfig([]string{root}, claudeRow("ask")))
	owner := newFakeOwnerMessages()
	owner.add("ses_1", "work in the original folder", time.Now())
	owner.add("ses_1", "make this one full auto please", time.Now())
	coreClient := newFakeCore()
	svc, clock := testService(t, cfg, coreClient, owner, &fakeNotifier{})
	ctx := context.Background()
	call := Caller{Agent: "coder", Chat: "ses_1"}

	_, err := svc.Start(ctx, call, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Bad quote", Folder: dirA,
		Assignment: "do it", InPlaceQuote: "work in the original folder", FullAutoQuote: "not in the chat",
	})
	wantRefusal(t, err, CodeQuoteNotFound)
	if len(coreClient.createCalls()) != 0 {
		t.Fatal("a session started despite the refused full_auto_quote")
	}

	first := mustStart(t, svc, call, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "First", Folder: dirA,
		Assignment: "do it", InPlaceQuote: "work in the original folder", FullAutoQuote: "this one full auto",
	})
	if !first.FullAuto {
		t.Fatal("FullAuto = false after the owner's words at start")
	}

	// Send can turn Full auto on for one agent too; wrong words are refused.
	second := mustStart(t, svc, call, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Second", Folder: dirB,
		Assignment: "other", InPlaceQuote: "work in the original folder",
	})
	if second.FullAuto {
		t.Fatal("FullAuto = true on a light-mode agent")
	}
	_, err = svc.Send(ctx, call, second.ID, SendInput{Text: "go", FullAutoQuote: "definitely not"})
	wantRefusal(t, err, CodeQuoteNotFound)
	detail, err := svc.Read(ctx, call, second.ID, 20)
	if err != nil {
		t.Fatal(err)
	}
	if detail.FullAuto {
		t.Fatal("FullAuto turned on with the wrong words")
	}
	if _, err := svc.Send(ctx, call, second.ID, SendInput{Text: "go", FullAutoQuote: "make this one full auto"}); err != nil {
		t.Fatalf("Send with owner words: %v", err)
	}
	detail, err = svc.Read(ctx, call, second.ID, 20)
	if err != nil {
		t.Fatal(err)
	}
	if !detail.FullAuto {
		t.Fatal("FullAuto = false after the owner's words on Send")
	}

	// Both agents can now answer a heavy action proven inside the folder themselves.
	coreClient.setPermissionDialog(first.WorkbenchSession, "rm -rf build", permissionDialog("rm -rf build"))
	detailA, err := svc.Read(ctx, call, first.ID, 20)
	if err != nil {
		t.Fatal(err)
	}
	if detailA.State != StateLanaAnswering {
		t.Fatalf("first state = %q, want lana_answering", detailA.State)
	}
	if _, err := svc.Answer(ctx, call, first.ID, AnswerInput{AskID: detailA.Ask.AskID, Option: "1"}); err != nil {
		t.Fatalf("answer first full-auto ask: %v", err)
	}

	coreClient.setPermissionDialog(second.WorkbenchSession, "rm -rf build", permissionDialog("rm -rf build"))
	detailB, err := svc.Read(ctx, call, second.ID, 20)
	if err != nil {
		t.Fatal(err)
	}
	if detailB.State != StateLanaAnswering {
		t.Fatalf("second state = %q, want lana_answering", detailB.State)
	}
	clock.Advance(time.Second)
	if _, err := svc.Answer(ctx, call, second.ID, AnswerInput{AskID: detailB.Ask.AskID, Option: "1"}); err != nil {
		t.Fatalf("answer second full-auto ask: %v", err)
	}
	if got := len(coreClient.answerCalls()); got != 2 {
		t.Fatalf("WriteAnswer calls = %d, want 2", got)
	}
}

func TestLanaNeverChoosesStandingOption(t *testing.T) {
	svc, coreClient, owner, _, clock, call, res := answerTestStart(t, wbConfig(nil, claudeRow("ask")))
	ctx := context.Background()

	// A question whose option accepts edits: the Lana agent may not choose it.
	dlg := questionDialog("How should I continue?",
		claudechat.DialogOption{Key: "1", Label: "Accept edits", Selected: true},
		claudechat.DialogOption{Key: "2", Label: "Red"},
	)
	coreClient.setScreen(res.WorkbenchSession, PaneScreen{State: StateWorking, Dialog: dlg})
	detail, err := svc.Read(ctx, call, res.ID, 20)
	if err != nil || detail.Ask == nil {
		t.Fatalf("question ask = %+v err=%v", detail.Ask, err)
	}
	_, err = svc.Answer(ctx, call, res.ID, AnswerInput{
		AskID: detail.Ask.AskID, Option: "1", OwnerQuote: "work in the original folder",
	})
	if err == nil || RefusalCode(err) != CodeInvalidRequest {
		t.Fatalf("standing question option err = %v, want invalid_request refusal", err)
	}
	if got := len(coreClient.answerCalls()); got != 0 {
		t.Fatalf("WriteAnswer calls = %d after standing option, want 0", got)
	}

	// A permission option "don't ask again" is also refused; the once option is
	// allowed with the owner's quote.
	coreClient.setPermissionDialog(res.WorkbenchSession, "git push origin main", permissionDialog("git push origin main",
		claudechat.DialogOption{Key: "1", Label: "Yes, don't ask again for git push commands", Selected: true},
		claudechat.DialogOption{Key: "2", Label: "Yes"},
	))
	detail, err = svc.Read(ctx, call, res.ID, 20)
	if err != nil || detail.Ask == nil || detail.Ask.Class != ClassHeavy {
		t.Fatalf("permission ask = %+v err=%v", detail.Ask, err)
	}
	askID := detail.Ask.AskID
	clock.Advance(time.Minute)
	owner.add("ses_1", "please push main now", clock.Now())
	_, err = svc.Answer(ctx, call, res.ID, AnswerInput{
		AskID: askID, Option: "1", OwnerQuote: "please push main now",
	})
	if err == nil || RefusalCode(err) != CodeInvalidRequest {
		t.Fatalf("standing permission option err = %v, want invalid_request refusal", err)
	}
	if got := len(coreClient.answerCalls()); got != 0 {
		t.Fatalf("WriteAnswer calls = %d after standing permission option, want 0", got)
	}
	if _, err := svc.Answer(ctx, call, res.ID, AnswerInput{
		AskID: askID, Option: "2", OwnerQuote: "please push main now",
	}); err != nil {
		t.Fatalf("once option with owner quote: %v", err)
	}
	if got := len(coreClient.answerCalls()); got != 1 {
		t.Fatalf("WriteAnswer calls = %d, want 1", got)
	}
}
