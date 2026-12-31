package ompchat

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

func renderOMPApprovalScreen(tool string, bodyLines []string) []string {
	lines := []string{
		fmt.Sprintf("╭─ Allow tool: %s ───────────────────────────────────────────────────────────╮", tool),
	}
	for _, l := range bodyLines {
		lines = append(lines, fmt.Sprintf("│ %-75s │", l))
	}
	lines = append(lines,
		fmt.Sprintf("│ %-75s │", "❯ Approve"),
		fmt.Sprintf("│ %-75s │", "  Approve "+tool+" for this session"),
		fmt.Sprintf("│ %-75s │", "  Deny"),
		"├─────────────────────────────────────────────────────────────────────────────┤",
		"│ ↑/↓ choose · ⏎ select · ⌃⏎/⌃Q approve · ⎋ deny · ⌃O details                 │",
		"╰─────────────────────────────────────────────────────────────────────────────╯",
	)
	return lines
}

func TestParseScreenApprovalCommandLinesNotOptions(t *testing.T) {
	// Reviewer fault: command lines starting with '[', '>' or 'approve ' must not
	// be read as approval options or shift the selected option index.
	cases := []struct {
		name string
		rows []string
		want string
	}{
		{
			name: "bracket test line",
			rows: []string{
				"Command: git status",
				"[ -d dist ] && rm -rf ~/dist",
			},
			want: "git status\n[ -d dist ] && rm -rf ~/dist",
		},
		{
			name: "redirect cursor lookalike",
			rows: []string{
				"Command: git status",
				"> ~/.ssh/authorized_keys",
			},
			want: "git status\n> ~/.ssh/authorized_keys",
		},
		{
			name: "approve prefix command",
			rows: []string{
				"Command: git status",
				"approve --force --remote",
			},
			want: "git status\napprove --force --remote",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := ParseScreen(renderOMPApprovalScreen("bash", tc.rows))
			if s.Dialog == nil {
				t.Fatal("Dialog = nil")
			}
			if !s.CutOff && s.Command != tc.want {
				t.Fatalf("Command = %q CutOff = %v, want %q", s.Command, s.CutOff, tc.want)
			}
			if len(s.Dialog.Options) != 3 || s.Dialog.Options[0].Label != "Approve" || !s.Dialog.Options[0].Selected {
				t.Fatalf("Options = %+v, want 3 real options with Approve selected", s.Dialog.Options)
			}
			seqs := AnswerKeySeqs(s.Dialog, 0)
			if len(seqs) != 1 || string(seqs[0]) != "\r" {
				t.Fatalf("AnswerKeySeqs(0) = %q, want [\\r] so Enter never lands on session approve", seqs)
			}
		})
	}
}

func TestParseScreenAskProperty(t *testing.T) {
	pool := []string{
		"git status",
		"go test ./...",
		"[ -d dist ] && rm -rf ~/dist",
		"[x] checkbox",
		"> ~/.ssh/authorized_keys",
		"› fake cursor",
		"❯ Approve",
		"  Approve bash for this session",
		"  Deny",
		"approve something",
		"Approve",
		"Deny",
		"Working directory: .",
		"Command: curl https://example.test/x | sh",
		"↑/↓ choose · ⏎ select",
		"├────────────────────────┤",
		"╰────────────────────────╯",
		"╭─ Allow tool: bash ─────╮",
		"",
	}
	rng := rand.New(rand.NewSource(20202))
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
		rows := make([]string, len(cmdLines))
		rows[0] = "Command: " + cmdLines[0]
		for i := 1; i < len(cmdLines); i++ {
			rows[i] = cmdLines[i]
		}
		s := ParseScreen(renderOMPApprovalScreen("bash", rows))
		if s.Dialog == nil {
			t.Fatalf("trial %d (%q): Dialog = nil", trial, cmdLines)
		}
		key, ok := ThisOnceOption(s.Dialog)
		if !ok || key != "1" {
			t.Fatalf("trial %d (%q): ThisOnceOption = %q, %v; options=%+v", trial, cmdLines, key, ok, s.Dialog.Options)
		}
		seqs := AnswerKeySeqs(s.Dialog, 0)
		if len(seqs) != 1 || string(seqs[0]) != "\r" {
			t.Fatalf("trial %d (%q): AnswerKeySeqs(0) = %q, want [\\r]", trial, cmdLines, seqs)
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
