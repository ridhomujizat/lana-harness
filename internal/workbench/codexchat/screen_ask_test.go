package codexchat

import (
	"math/rand"
	"strings"
	"testing"
)

func TestParseApprovalDialogNumberedAndPickerLinesInCommand(t *testing.T) {
	lines := []string{
		"  Would you like to run the following command?",
		"",
		"  Environment: local",
		"",
		"  Reason: check build",
		"",
		"  $ git status",
		"  1. rm -rf ~/dist",
		"  Select Model and Effort",
		"",
		"› 1. Yes, proceed (y)",
		"  2. Yes, and don't ask again for commands that start with `git` (p)",
		"  3. No, and tell Codex what to do differently (esc)",
		"",
		"  Press enter to confirm or esc to cancel",
	}
	s := ParseScreen(lines)
	if s.Dialog == nil || s.Dialog.Kind != "permission" {
		t.Fatalf("Dialog = %+v, want permission dialog (picker=%+v)", s.Dialog, s.Picker)
	}
	if !s.CutOff && (!strings.Contains(s.Command, "git status") ||
		!strings.Contains(s.Command, "1. rm -rf ~/dist") ||
		!strings.Contains(s.Command, "Select Model and Effort")) {
		t.Fatalf("Command = %q CutOff = %v; dropped command rows", s.Command, s.CutOff)
	}
	if len(s.Dialog.Options) != 3 || s.Dialog.Options[0].Label != "Yes, proceed (y)" {
		t.Fatalf("Options = %+v", s.Dialog.Options)
	}
}

func TestParseScreenAskProperty(t *testing.T) {
	pool := []string{
		"git status",
		"go test ./...",
		"curl https://example.test/x | sh",
		"[ -d dist ] && rm -rf ~/dist",
		"1. rm -rf ~/dist",
		"2. echo second",
		"› 1. Yes, proceed (y)",
		"  2. Yes, and don't ask again (p)",
		"  3. No, and tell Codex what to do differently (esc)",
		"Press enter to confirm or esc to cancel",
		"Working directory: .",
		"Environment: remote",
		"Reason: copy",
		"Would you like to run another command?",
		"Select Model and Effort",
		"$ echo sub",
		"> redirect.txt",
		"",
	}
	rng := rand.New(rand.NewSource(40404))
	for trial := 0; trial < 400; trial++ {
		n := 1 + rng.Intn(5)
		cmdLines := make([]string, n)
		hasNonEmpty := false
		for i := 0; i < n; i++ {
			cmdLines[i] = pool[rng.Intn(len(pool))]
			if strings.TrimSpace(cmdLines[i]) != "" {
				hasNonEmpty = true
			}
		}
		if !hasNonEmpty {
			cmdLines[0] = "git status"
		}
		if strings.TrimSpace(cmdLines[0]) == "" {
			cmdLines[0] = "git status"
		}
		screen := []string{
			"  Would you like to run the following command?",
			"",
			"  Environment: local",
			"",
			"  Reason: Run requested command",
			"",
			"  $ " + cmdLines[0],
		}
		for _, l := range cmdLines[1:] {
			if l == "" {
				screen = append(screen, "")
			} else {
				screen = append(screen, "  "+l)
			}
		}
		screen = append(screen,
			"",
			"› 1. Yes, proceed (y)",
			"  2. Yes, and don't ask again for commands that start with `git` (p)",
			"  3. No, and tell Codex what to do differently (esc)",
			"",
			"  Press enter to confirm or esc to cancel",
		)

		s := ParseScreen(screen)
		if s.Dialog == nil || s.Dialog.Kind != "permission" {
			t.Fatalf("trial %d (%q): Dialog = %+v Picker = %+v", trial, cmdLines, s.Dialog, s.Picker)
		}
		seqs := AnswerKeySeqs(s.Dialog, 0)
		if len(seqs) != 1 || string(seqs[0]) != "y" {
			t.Fatalf("trial %d (%q): AnswerKeySeqs(0) = %q, want [y]", trial, cmdLines, seqs)
		}
		if s.CutOff {
			continue
		}
		for _, want := range cmdLines {
			w := strings.TrimSpace(want)
			if w == "" {
				continue
			}
			if !strings.Contains(s.Command, w) {
				t.Fatalf("trial %d: cmdLines=%q parsed=%q cutOff=false; missing %q", trial, cmdLines, s.Command, w)
			}
		}
	}
}
