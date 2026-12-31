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
	"github.com/ridhomujizat/lana-harness/internal/workbench/livechat"
)

func readLinesFixture(t *testing.T, rel string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "workbench", rel))
	if err != nil {
		t.Fatalf("read fixture %s: %v", rel, err)
	}
	return strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
}

func wrapFingerprintString(s string, width int) string {
	runes := []rune(s)
	if len(runes) == 0 {
		return s
	}
	var rows []string
	for i := 0; i < len(runes); i += width {
		end := i + width
		if end > len(runes) {
			end = len(runes)
		}
		rows = append(rows, string(runes[i:end]))
	}
	return strings.Join(rows, "\n")
}

func wrapFingerprintRows(rows []string, width int) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, wrapFingerprintString(row, width))
		out = append(out, strings.Repeat("─", width))
	}
	if len(out) > 0 {
		out = append(out, "  "+strings.Repeat("╌", width+3))
	}
	return out
}

func wrappedFingerprintScreen(sc livechat.Screen, width int) (PaneScreen, *claudechat.Dialog) {
	d := *sc.Dialog
	d.Title = wrapFingerprintString(d.Title, width)
	d.Lines = wrapFingerprintRows(d.Lines, width)
	d.Body = wrapFingerprintRows(d.Body, width)
	if len(d.Options) > 0 {
		opts := make([]claudechat.DialogOption, len(d.Options))
		for i, opt := range d.Options {
			opt.Label = wrapFingerprintString(opt.Label, width)
			opt.Description = wrapFingerprintString(opt.Description, width)
			opts[i] = opt
		}
		d.Options = opts
	}
	p := PaneScreen{
		Command:    wrapFingerprintString(sc.Command, width),
		ToolName:   wrapFingerprintString(sc.ToolName, width),
		Path:       wrapFingerprintString(sc.Path, width),
		WorkingDir: wrapFingerprintString(sc.WorkingDir, width),
		Dialog:     &d,
	}
	return p, &d
}

func fixtureScreen(t *testing.T, agent, rel string) livechat.Screen {
	t.Helper()
	adapter, ok := livechat.AdapterFor(agent)
	if !ok {
		t.Fatalf("no adapter for %q", agent)
	}
	screen := adapter.Screen(livechat.ScreenContext{}, readLinesFixture(t, rel))
	if screen.Dialog == nil {
		t.Fatalf("%s fixture %s parsed no dialog", agent, rel)
	}
	return screen
}

func TestDialogFingerprintSameAcrossWidthsForSixTools(t *testing.T) {
	fixtures := []struct {
		agent string
		rel   string
	}{
		{"claude", "claudechat/testdata/screens/p-permission.txt"},
		{"codex", "codexchat/testdata/screens/approval.txt"},
		{"agy", "agychat/testdata/screens/dialog-permission.txt"},
		{"cmd", "cmdchat/testdata/screens/dialog-shell-permission.txt"},
		{"omp", "ompchat/testdata/screens/approval.txt"},
		{"dsh", "dshchat/testdata/screens/approval.txt"},
	}
	for _, fx := range fixtures {
		t.Run(fx.agent, func(t *testing.T) {
			sc := fixtureScreen(t, fx.agent, fx.rel)
			basePane := PaneScreen{
				Command: sc.Command, ToolName: sc.ToolName, Path: sc.Path,
				WorkingDir: sc.WorkingDir, CutOff: sc.CutOff, Dialog: sc.Dialog,
			}
			base := dialogInfoFromScreen(basePane, sc.Dialog).fingerprint
			for _, width := range []int{18, 41, 73} {
				pane, dlg := wrappedFingerprintScreen(sc, width)
				got := dialogInfoFromScreen(pane, dlg).fingerprint
				if got != base {
					t.Fatalf("%s width %d fingerprint = %q, want %q", fx.agent, width, got, base)
				}
			}
		})
	}
}

func TestDialogFingerprintDiffersOnAnyOtherCharacter(t *testing.T) {
	baseDlg := &claudechat.Dialog{
		Kind:  "permission",
		Title: "Do you want to proceed?",
		Lines: []string{"Bash command", "rm -rf build"},
		Body:  []string{"Delete the build folder"},
		Options: []claudechat.DialogOption{
			{Key: "1", Label: "Yes", Description: "Run it once"},
			{Key: "2", Label: "No"},
		},
	}
	base := dialogFingerprint(baseDlg, "rm -rf build", "", "", "/work/project")

	variants := []struct {
		name string
		dlg  *claudechat.Dialog
		cmd  string
		tool string
		path string
		wd   string
	}{
		{"title", func() *claudechat.Dialog { d := *baseDlg; d.Title = "Do you want to proceep?"; return &d }(), "rm -rf build", "", "", "/work/project"},
		{"line", func() *claudechat.Dialog {
			d := *baseDlg
			d.Lines = []string{"Bash command", "rm -rf buila"}
			return &d
		}(), "rm -rf build", "", "", "/work/project"},
		{"body", func() *claudechat.Dialog { d := *baseDlg; d.Body = []string{"Delete the build foldes"}; return &d }(), "rm -rf build", "", "", "/work/project"},
		{"option label", func() *claudechat.Dialog {
			d := *baseDlg
			d.Options = append([]claudechat.DialogOption(nil), baseDlg.Options...)
			d.Options[0].Label = "Yep"
			return &d
		}(), "rm -rf build", "", "", "/work/project"},
		{"option description", func() *claudechat.Dialog {
			d := *baseDlg
			d.Options = append([]claudechat.DialogOption(nil), baseDlg.Options...)
			d.Options[0].Description = "Run it twic"
			return &d
		}(), "rm -rf build", "", "", "/work/project"},
		{"option key", func() *claudechat.Dialog {
			d := *baseDlg
			d.Options = append([]claudechat.DialogOption(nil), baseDlg.Options...)
			d.Options[0].Key = "7"
			return &d
		}(), "rm -rf build", "", "", "/work/project"},
		{"kind", func() *claudechat.Dialog { d := *baseDlg; d.Kind = "question"; return &d }(), "rm -rf build", "", "", "/work/project"},
		{"command one char", baseDlg, "rm -rf buila", "", "", "/work/project"},
		{"command missing char", baseDlg, "rm -rf buil", "", "", "/work/project"},
		{"tool", baseDlg, "rm -rf build", "Bash", "", "/work/project"},
		{"path", baseDlg, "rm -rf build", "", "/work/project/a", "/work/project"},
		{"working dir", baseDlg, "rm -rf build", "", "", "/work/projec"},
	}
	for _, tc := range variants {
		t.Run(tc.name, func(t *testing.T) {
			got := dialogFingerprint(tc.dlg, tc.cmd, tc.tool, tc.path, tc.wd)
			if got == base {
				t.Fatalf("%s fingerprint %q equals base; different asks must stay different", tc.name, got)
			}
		})
	}
}

func TestDialogFingerprintWhitespaceAndFrameRows(t *testing.T) {
	a := &claudechat.Dialog{
		Kind:  "permission",
		Title: "Do you want to proceed?",
		Lines: []string{"Bash command", "rm -rf build"},
		Body:  []string{"Delete the build folder"},
		Options: []claudechat.DialogOption{
			{Key: "1", Label: "Yes", Description: "Run it once"},
			{Key: "2", Label: "No"},
		},
	}
	b := &claudechat.Dialog{
		Kind:  "permission",
		Title: "Do  you\nwant to   proceed?",
		Lines: []string{"   Bash", "command  rm -rf", "build", strings.Repeat("─", 70), "╭────╮"},
		Body:  []string{"Delete", "the build", "   folder  ", "│   │"},
		Options: []claudechat.DialogOption{
			{Key: "1", Label: "Ye\ns", Description: "Run  it once"},
			{Key: "2", Label: "N o"},
		},
	}
	fpA := dialogFingerprint(a, "rm -rf build", "Bash", "/w/a.txt", "/work")
	fpB := dialogFingerprint(b, " rm -rf \n build ", "Bash", "/w/a.txt", "/work")
	if fpA != fpB {
		t.Fatalf("fingerprints differ after only whitespace/frame changes: %q vs %q", fpA, fpB)
	}
}

func TestAnswerAfterResizeKeepsSameAskAndStillChecksScreen(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, "plain")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := newFakeConfig()
	wb := wbConfig([]string{root}, claudeRow("ask"))
	wb.MaxAgents = 6
	cfg.setAgent("coder", wb)
	owner := newFakeOwnerMessages()
	owner.add("ses_1", overlapOwnerWords, time.Now())
	coreClient := newFakeCore()
	notify := &fakeNotifier{}
	svc, _ := testService(t, cfg, coreClient, owner, notify)
	ctx := context.Background()
	call := Caller{Agent: "coder", Chat: "ses_1"}
	res := mustStart(t, svc, call, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Resize", Folder: folder,
		Assignment: "do it", InPlaceQuote: overlapOwnerWords,
	})

	dlg := &claudechat.Dialog{
		Kind:  "permission",
		Title: "Do you want to proceed?",
		Lines: []string{"Bash command", "rm -rf build", "Runs in /tmp/x"},
		Options: []claudechat.DialogOption{
			{Key: "1", Label: "Yes", Selected: true},
			{Key: "2", Label: "Yes, and always allow this command from this project"},
			{Key: "3", Label: "No"},
		},
	}
	coreClient.setScreen(res.WorkbenchSession, PaneScreen{
		State: StateWorking, Command: "rm -rf build", Dialog: dlg,
	})
	detail, err := svc.Read(ctx, call, res.ID, 10)
	if err != nil || detail.Ask == nil {
		t.Fatalf("Read ask: %+v err=%v", detail.Ask, err)
	}
	askID := detail.Ask.AskID
	eventsBefore := notify.count()

	sc := livechat.Screen{Command: "rm -rf build", Dialog: dlg}
	pane, wrapped := wrappedFingerprintScreen(sc, 21)
	pane.State = StateWorking
	coreClient.setScreen(res.WorkbenchSession, pane)
	detail, err = svc.Read(ctx, call, res.ID, 10)
	if err != nil || detail.Ask == nil {
		t.Fatalf("Read after resize: %+v err=%v", detail.Ask, err)
	}
	if detail.Ask.AskID != askID {
		t.Fatalf("ask id after resize = %q, want unchanged %q", detail.Ask.AskID, askID)
	}
	if notify.count() != eventsBefore {
		t.Fatalf("notices after resize = %d, want unchanged %d", notify.count(), eventsBefore)
	}

	ownerCall := Caller{Owner: true, Agent: "coder", Chat: "ses_1"}
	if _, err := svc.Answer(ctx, ownerCall, res.ID, AnswerInput{AskID: askID, Option: "1"}); err != nil {
		t.Fatalf("Answer after resize: %v", err)
	}
	if got := len(coreClient.answerCalls()); got != 1 {
		t.Fatalf("WriteAnswer calls after resize answer = %d, want 1", got)
	}
	if wrapped == nil {
		t.Fatal("wrapped dialog nil")
	}

	// A one-character change still counts as a different ask and types nothing.
	dlg2 := &claudechat.Dialog{
		Kind:  "permission",
		Title: "Do you want to proceed?",
		Lines: []string{"Bash command", "rm -rf build"},
		Options: []claudechat.DialogOption{
			{Key: "1", Label: "Yes", Selected: true},
			{Key: "2", Label: "No"},
		},
	}
	coreClient.setScreen(res.WorkbenchSession, PaneScreen{State: StateWorking, Command: "rm -rf build", Dialog: dlg2})
	detail, err = svc.Read(ctx, call, res.ID, 10)
	if err != nil || detail.Ask == nil {
		t.Fatalf("Read second ask: %+v err=%v", detail.Ask, err)
	}
	ask2 := detail.Ask.AskID
	dlg3 := *dlg2
	dlg3.Lines = []string{"Bash command", "rm -rf buila"}
	coreClient.setScreen(res.WorkbenchSession, PaneScreen{State: StateWorking, Command: "rm -rf buila", Dialog: &dlg3})
	_, err = svc.Answer(ctx, ownerCall, res.ID, AnswerInput{AskID: ask2, Option: "1"})
	wantRefusal(t, err, CodeAskGone)
	if got := len(coreClient.answerCalls()); got != 1 {
		t.Fatalf("WriteAnswer calls after stale changed ask = %d, want 1", got)
	}
}
