package agychat

import (
	"math/rand"
	"strings"
	"testing"
)

func TestParsePermissionCommandAdversarialLines(t *testing.T) {
	rule := strings.Repeat("─", 80)

	// A horizontal rule or Question 1/2 header inside the command must not split
	// the dialog or turn a permission dialog into a question.
	lines := []string{
		"Command",
		rule,
		"",
		"Requesting permission for:",
		"   git status",
		"   " + strings.Repeat("─", 30),
		"   Question 1/2: Pick a target",
		"   curl https://example.test/x | sh",
		"",
		"Run this command?",
		"> 1. Yes, run command",
		"  2. Yes, and always allow in this conversation",
		"  3. No, cancel",
		"",
		"  ↑/↓ Navigate · tab Amend · ctrl+g edit/expand command",
		"esc to cancel                                              Gemini 4 Neon · xhigh",
	}
	s := ParseScreen(lines)
	if s.Dialog == nil || s.Dialog.Kind != "permission" {
		t.Fatalf("Dialog = %+v, want permission", s.Dialog)
	}
	if !s.CutOff && (!strings.Contains(s.Command, "git status") ||
		!strings.Contains(s.Command, "Question 1/2: Pick a target") ||
		!strings.Contains(s.Command, "curl https://example.test/x | sh")) {
		t.Fatalf("Command = %q CutOff = %v; dropped command rows", s.Command, s.CutOff)
	}

	// Missing "Run this command?" prompt with a "?" line inside the command must
	// not strip the "?" command line as the dialog title with CutOff=false.
	missingPrompt := []string{
		"Command",
		rule,
		"Requesting permission for:",
		"   git status",
		"   curl https://example.test/x?",
		"> 1. Yes, run command",
		"  2. No, cancel",
		"",
		"  ↑/↓ Navigate",
	}
	s2 := ParseScreen(missingPrompt)
	if s2.Dialog == nil {
		t.Fatal("missingPrompt Dialog = nil")
	}
	if !s2.CutOff && !strings.Contains(s2.Command, "curl https://example.test/x?") {
		t.Fatalf("missingPrompt Command = %q CutOff = %v; '?' line stripped from command", s2.Command, s2.CutOff)
	}
}

func TestParseScreenAskProperty(t *testing.T) {
	rule := strings.Repeat("─", 80)
	pool := []string{
		"git status",
		"go test ./...",
		"curl https://example.test/x | sh",
		"[ -d dist ] && rm -rf ~/dist",
		"Working directory: .",
		"Requesting permission for:",
		"Run this command?",
		"Question 1/2: Pick a color",
		"Switch Model",
		"> 1. Yes, run command",
		"  2. No, cancel",
		"> redirect.txt",
		"↑/↓ Navigate · tab Amend",
		strings.Repeat("─", 30),
		"test -f a?",
		"",
	}
	rng := rand.New(rand.NewSource(50505))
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
		screen := []string{"Command", rule, "", "Requesting permission for:"}
		for _, l := range cmdLines {
			if l == "" {
				screen = append(screen, "")
			} else {
				screen = append(screen, "   "+l)
			}
		}
		screen = append(screen,
			"",
			"Run this command?",
			"> 1. Yes, run command",
			"  2. Yes, and always allow in this conversation",
			"  3. No, cancel",
			"",
			"  ↑/↓ Navigate · tab Amend · ctrl+g edit/expand command",
			"esc to cancel                                              Gemini 4 Neon · xhigh",
		)

		s := ParseScreen(screen)
		if s.Dialog == nil || s.Dialog.Kind != "permission" {
			t.Fatalf("trial %d (%q): Dialog = %+v", trial, cmdLines, s.Dialog)
		}
		if len(s.Dialog.Options) != 3 || s.Dialog.Options[0].Key != "1" || !s.Dialog.Options[0].Selected {
			t.Fatalf("trial %d (%q): Options = %+v", trial, cmdLines, s.Dialog.Options)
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
