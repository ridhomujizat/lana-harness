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

func TestLightAutoAnswerForFourToolsAndClaudeFileEdit(t *testing.T) {
	root := t.TempDir()
	rows := []core.WorkbenchAgentConfig{
		{ID: core.WorkbenchAgentAntigravity, Permission: "accept-edits"},
		{ID: core.WorkbenchAgentCommandCode, Permission: "ask"},
		{ID: core.WorkbenchAgentOMP, Permission: "ask"},
		{ID: core.WorkbenchAgentDSH},
		{ID: core.WorkbenchAgentClaudeCode, Permission: "ask"},
	}
	wb := wbConfig([]string{root}, rows...)
	wb.MaxAgents = 6
	cfg := newFakeConfig()
	cfg.setAgent("coder", wb)
	owner := newFakeOwnerMessages()
	owner.add("ses_1", "work in the original folder", time.Now())
	coreClient := newFakeCore()
	notify := &fakeNotifier{}
	svc, _ := testService(t, cfg, coreClient, owner, notify)
	ctx := context.Background()
	call := Caller{Agent: "coder", Chat: "ses_1"}

	cases := []struct {
		name   string
		agent  string
		screen func() PaneScreen
	}{
		{
			name: "antigravity", agent: core.WorkbenchAgentAntigravity,
			screen: func() PaneScreen {
				return PaneScreen{State: StateWorking, Command: "go test ./...", Dialog: &claudechat.Dialog{
					Kind: "permission", Title: "Run this command?",
					Lines:   []string{"Requesting permission for:", "  go test ./..."},
					Options: []claudechat.DialogOption{{Key: "1", Label: "Yes, run command", Selected: true}, {Key: "2", Label: "No, cancel"}},
				}}
			},
		},
		{
			name: "command code", agent: core.WorkbenchAgentCommandCode,
			screen: func() PaneScreen {
				return PaneScreen{State: StateWorking, Command: "go test ./...", Dialog: &claudechat.Dialog{
					Kind: "permission", Title: "Command Code needs to execute go test ./....",
					Options: []claudechat.DialogOption{{Key: "1", Label: "Yes", Selected: true}, {Key: "2", Label: "No"}},
				}}
			},
		},
		{
			name: "omp", agent: core.WorkbenchAgentOMP,
			screen: func() PaneScreen {
				return PaneScreen{State: StateWorking, Command: "go test ./...", Dialog: &claudechat.Dialog{
					Kind: "permission", Title: "Allow tool: bash",
					Lines:   []string{"Command: go test ./..."},
					Options: []claudechat.DialogOption{{Key: "1", Label: "Approve", Selected: true}, {Key: "2", Label: "Deny"}},
				}}
			},
		},
		{
			name: "dsh", agent: core.WorkbenchAgentDSH,
			screen: func() PaneScreen {
				return PaneScreen{State: StateWorking, Command: "go test ./...", Dialog: &claudechat.Dialog{
					Kind: "permission", Title: "bash",
					Body:    []string{"go test ./..."},
					Options: []claudechat.DialogOption{{Key: "1", Label: "Allow once", Selected: true}, {Key: "2", Label: "Reject"}},
				}}
			},
		},
		{
			name: "claude file edit", agent: core.WorkbenchAgentClaudeCode,
			screen: func() PaneScreen {
				return PaneScreen{State: StateWorking, ToolName: "Edit", Path: "notes.txt", Dialog: &claudechat.Dialog{
					Kind: "permission", Title: "Do you want to proceed?",
					Lines:   []string{"Edit file", "notes.txt"},
					Options: []claudechat.DialogOption{{Key: "1", Label: "Yes", Selected: true}, {Key: "2", Label: "No"}},
				}}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(root, tc.name)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			res := mustStart(t, svc, call, StartInput{
				Agent: tc.agent, Name: "Agent " + tc.name, Folder: dir,
				Assignment: "run go test", InPlaceQuote: "work in the original folder",
			})
			coreClient.setScreen(res.WorkbenchSession, tc.screen())
			before := len(coreClient.answerCalls())
			if _, err := svc.Observe(ctx, res.ID); err != nil {
				t.Fatalf("Observe: %v", err)
			}
			detail, err := svc.Read(ctx, call, res.ID, 20)
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			if detail.Ask != nil {
				t.Fatalf("Ask = %+v after light request", detail.Ask)
			}
			if detail.State != StateWorking {
				t.Fatalf("State = %q, want working", detail.State)
			}
			if len(detail.Log) != 1 || detail.Log[0].By != ByRule || detail.Log[0].Answer != "Yes, this once" || detail.Log[0].Class != ClassLight {
				t.Fatalf("answer log = %+v", detail.Log)
			}
			if got := len(coreClient.answerCalls()); got != before+1 {
				t.Fatalf("WriteAnswer calls = %d, want %d", got, before+1)
			}
			// The dialog is not re-answered while it stays on screen.
			if _, err := svc.Observe(ctx, res.ID); err != nil {
				t.Fatalf("Observe again: %v", err)
			}
			if got := len(coreClient.answerCalls()); got != before+1 {
				t.Fatalf("WriteAnswer calls after second observe = %d, want %d", got, before+1)
			}
		})
	}
	if notify.count() != 0 {
		t.Fatalf("notices = %d, want no wake for light requests", notify.count())
	}
}

func TestCutOffAskGoesToOwnerEvenWithFullAuto(t *testing.T) {
	root := t.TempDir()
	wb := wbConfig([]string{root}, core.WorkbenchAgentConfig{ID: core.WorkbenchAgentClaudeCode, Permission: "ask"})
	wb.Answers = core.WorkbenchAnswersFullAuto
	cfg := newFakeConfig()
	cfg.setAgent("coder", wb)
	owner := newFakeOwnerMessages()
	owner.add("ses_1", "please pick Red for the button", time.Now().Add(-2*time.Minute))
	owner.add("ses_1", "work in the original folder in full auto", time.Now().Add(-time.Minute))
	coreClient := newFakeCore()
	notify := &fakeNotifier{}
	svc, _ := testService(t, cfg, coreClient, owner, notify)
	ctx := context.Background()
	call := Caller{Agent: "coder", Chat: "ses_1"}

	res := mustStart(t, svc, call, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Claude", Folder: root,
		Assignment: "run tests", InPlaceQuote: "work in the original folder",
	})

	// 1. Cut-off permission ask is heavy and outside, also with Full auto.
	coreClient.setScreen(res.WorkbenchSession, PaneScreen{
		State: StateWorking, Command: "go test ./...", CutOff: true,
		Dialog: &claudechat.Dialog{
			Kind: "permission", Title: "Do you want to proceed?",
			Options: []claudechat.DialogOption{{Key: "1", Label: "Yes", Selected: true}, {Key: "2", Label: "No"}},
		},
	})
	ask, err := svc.Observe(ctx, res.ID)
	if err != nil || ask == nil {
		t.Fatalf("Observe cut-off permission: ask=%+v err=%v", ask, err)
	}
	detail, err := svc.Read(ctx, call, res.ID, 10)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if detail.State != StateNeedsOwner {
		t.Fatalf("State = %q, want %q for cut-off permission ask under full auto", detail.State, StateNeedsOwner)
	}
	if _, err := svc.Answer(ctx, call, res.ID, AnswerInput{AskID: ask.AskID, Option: "1"}); err == nil {
		t.Fatal("agent answered cut-off permission ask under full auto without owner")
	}

	// 2. Cut-off question ask also goes to the owner and cannot be answered on an
	// earlier partial quote.
	coreClient.setScreen(res.WorkbenchSession, PaneScreen{
		State: StateWorking, CutOff: true,
		Dialog: &claudechat.Dialog{
			Kind: "question", Title: "Pick a color…",
			Options: []claudechat.DialogOption{{Key: "1", Label: "Red", Selected: true}, {Key: "2", Label: "Blue"}},
		},
	})
	qAsk, err := svc.Observe(ctx, res.ID)
	if err != nil || qAsk == nil {
		t.Fatalf("Observe cut-off question: ask=%+v err=%v", qAsk, err)
	}
	qDetail, err := svc.Read(ctx, call, res.ID, 10)
	if err != nil {
		t.Fatalf("Read question: %v", err)
	}
	if qDetail.State != StateNeedsOwner {
		t.Fatalf("State = %q, want %q for cut-off question ask", qDetail.State, StateNeedsOwner)
	}
	if _, err := svc.Answer(ctx, call, res.ID, AnswerInput{AskID: qAsk.AskID, Option: "1", OwnerQuote: "pick Red"}); err == nil {
		t.Fatal("agent answered cut-off question ask on old partial quote")
	}
}
