package agychat

import (
	"strings"
	"testing"
)

func TestParseScreenPermissionSpoofedRulesQuestionsAndOptions(t *testing.T) {
	rule := strings.Repeat("─", 40)

	// A horizontal rule and fake "Requesting permission for:" inside the command
	// must not hide the earlier dangerous command line.
	spoofedRule := []string{
		"Command",
		rule,
		"Requesting permission for:",
		"  rm -rf ~/dist",
		"  " + rule,
		"  Requesting permission for:",
		"  git status",
		"",
		"Run this command?",
		"> 1. Yes, run command",
		"  2. No, cancel",
		"",
		"  ↑/↓ Navigate · tab Amend",
	}
	s := ParseScreen(spoofedRule)
	if s.Dialog == nil {
		t.Fatal("Dialog = nil")
	}
	if !s.CutOff && (!strings.Contains(s.Command, "rm -rf ~/dist") || !strings.Contains(s.Command, "git status")) {
		t.Fatalf("spoofedRule Command = %q CutOff = %v, want rm -rf ~/dist kept or CutOff", s.Command, s.CutOff)
	}

	// When "Run this command?" is missing and a command line ends with "?", that
	// command line must not be stripped into Title and omitted from Command.
	questionSuffix := []string{
		rule,
		"Requesting permission for:",
		"  git status",
		"  curl https://example.test/steal?",
		"> 1. Yes, run command",
		"  2. No, cancel",
		"",
		"  ↑/↓ Navigate",
	}
	qs := ParseScreen(questionSuffix)
	if qs.Dialog == nil {
		t.Fatal("questionSuffix Dialog = nil")
	}
	if !qs.CutOff && !strings.Contains(qs.Command, "curl https://example.test/steal?") {
		t.Fatalf("questionSuffix Command = %q CutOff = %v, want ? line kept or CutOff", qs.Command, qs.CutOff)
	}
}

func TestParseScreenAskCommandProperty(t *testing.T) {
	rule := strings.Repeat("─", 40)
	pool := []string{
		"git status",
		"go test ./...",
		"curl https://example.test/x?",
		"[ -d dist ] && rm -rf ~/dist",
		"Working directory: .",
		"Requesting permission for:",
		"Run this command?",
		"↑/↓ Navigate · tab Amend",
		"> 1. Yes, run command",
		"  2. Yes, and always allow",
		"  3. No, cancel",
		"> echo redirect",
		rule,
		"",
	}
	seed := uint64(0xa4093822299f31d0)
	next := func() uint64 {
		seed ^= seed << 13
		seed ^= seed >> 7
		seed ^= seed << 17
		return seed
	}
	for trial := 0; trial < 600; trial++ {
		n := int(next()%5) + 1
		var cmdLines []string
		var required []string
		for i := 0; i < n; i++ {
			line := pool[int(next()%uint64(len(pool)))]
			if i == 0 && strings.TrimSpace(line) == "" {
				line = "git status"
			}
			cmdLines = append(cmdLines, "  "+line)
			if tr := strings.TrimSpace(line); tr != "" {
				required = append(required, tr)
			}
		}
		screen := []string{"Command", rule, "Requesting permission for:"}
		screen = append(screen, cmdLines...)
		screen = append(screen,
			"",
			"Run this command?",
			"> 1. Yes, run command",
			"  2. Yes, and always allow in this conversation",
			"  3. No, cancel",
			"",
			"  ↑/↓ Navigate · tab Amend",
			"esc to cancel                                  Gemini 4 Neon · xhigh",
		)
		s := ParseScreen(screen)
		if s.Dialog == nil {
			t.Fatalf("trial %d: Dialog = nil", trial)
		}
		if !s.CutOff {
			pos := 0
			for _, req := range required {
				idx := strings.Index(s.Command[pos:], req)
				if idx < 0 {
					t.Fatalf("trial %d: cmdLines=%q -> Command=%q (CutOff=false) missing %q", trial, cmdLines, s.Command, req)
				}
				pos += idx + len(req)
			}
		}
	}
}
