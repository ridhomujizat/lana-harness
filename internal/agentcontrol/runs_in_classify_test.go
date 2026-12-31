package agentcontrol

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

func runsInScreen(t *testing.T, path string) claudechat.Screen {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "workbench", "claudechat", "testdata", "screens", path))
	if err != nil {
		t.Fatal(err)
	}
	return claudechat.ParseScreen(strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n"))
}

func runsInClassifierAsk(s claudechat.Screen) ClassifyAsk {
	return ClassifyAsk{
		Kind: AskKindPermission, Title: s.Dialog.Title, Command: s.Command,
		WorkingDir: s.WorkingDir, CutOff: s.CutOff, ScreenText: s.Command,
	}
}

func TestRunsInWorkingDirectoryClassification(t *testing.T) {
	folder := "/private/var/folders/nd/ffnkdj6n0cvb2r08c3grsg200000gn/T/lana-demo/project-worktree/claude-one"
	real := runsInScreen(t, "runs-in.txt")
	if real.Dialog == nil {
		t.Fatal("real fixture dialog nil")
	}
	realAsk := runsInClassifierAsk(real)
	r := (Classifier{}).Detailed(realAsk, folder, "claude-code")
	if r.Class != ClassHeavy || !r.Outside || !strings.Contains(r.Reason, "cut off") {
		t.Fatalf("real shortened Runs in classification = %+v, want heavy outside cut off", r)
	}

	// Full directory equal to the agent folder, with a light command: readable in full and inside.
	rule := strings.Repeat("╌", 80)
	lines := []string{
		" Bash command", " " + rule, " go test ./...", " Runs in " + folder, " " + rule,
		" Do you want to proceed?", " ❯ 1. Yes", "   2. No", " Esc to cancel · Tab to amend",
	}
	full := claudechat.ParseScreen(lines)
	if full.Dialog == nil || full.WorkingDir != folder || full.CutOff {
		t.Fatalf("full fixture = %+v", full)
	}
	r2 := (Classifier{}).Detailed(runsInClassifierAsk(full), folder, "claude-code")
	if r2.Class != ClassLight || r2.Outside {
		t.Fatalf("full inside Runs in classification = %+v, want light inside", r2)
	}

	// Full directory outside the agent folder stays heavy and outside.
	outsideLines := []string{
		" Bash command", " " + rule, " go test ./...", " Runs in /tmp/other-project", " " + rule,
		" Do you want to proceed?", " ❯ 1. Yes", "   2. No", " Esc to cancel · Tab to amend",
	}
	outside := claudechat.ParseScreen(outsideLines)
	r3 := (Classifier{}).Detailed(runsInClassifierAsk(outside), folder, "claude-code")
	if r3.Class != ClassHeavy || !r3.Outside {
		t.Fatalf("outside Runs in classification = %+v, want heavy outside", r3)
	}
}
