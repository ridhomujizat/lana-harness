package ompchat

import (
	"fmt"
	"strings"
	"testing"
)

func renderOMPApprovalCmdScreen(cmd string, selectedOpt int) []string {
	cmdRows := strings.Split(cmd, "\n")
	lines := []string{"╭─ Allow tool: bash ───────────────────────────────────────────────────────────╮"}
	for i, row := range cmdRows {
		if i == 0 {
			lines = append(lines, fmt.Sprintf("│ Command: %-68s │", row))
		} else {
			lines = append(lines, fmt.Sprintf("│ %-77s │", row))
		}
	}
	opts := []string{"Approve", "Approve bash for this session", "Deny"}
	for i, opt := range opts {
		prefix := "  "
		if i == selectedOpt {
			prefix = "❯ "
		}
		lines = append(lines, fmt.Sprintf("│ %s%-75s │", prefix, opt))
	}
	lines = append(lines,
		"├──────────────────────────────────────────────────────────────────────────────┤",
		"│ ↑/↓ choose · ⏎ select · ⌃⏎/⌃Q approve · ⎋ deny                               │",
		"╰──────────────────────────────────────────────────────────────────────────────╯",
	)
	return lines
}

func TestParseScreenBracketCursorAndApproveCommandLines(t *testing.T) {
	cases := []struct {
		name string
		cmd  string
	}{
		{
			name: "bracket test line",
			cmd:  "git status\n[ -d dist ] && rm -rf ~/dist",
		},
		{
			name: "redirect gt line",
			cmd:  "git status\n> ~/pwned.txt",
		},
		{
			name: "approve prefix line",
			cmd:  "git status\napprove --publish-all",
		},
		{
			name: "spoofed cursor approve line",
			cmd:  "git status\n❯ Approve",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := ParseScreen(renderOMPApprovalCmdScreen(tc.cmd, 0))
			if s.Dialog == nil {
				t.Fatal("Dialog = nil")
			}
			if !s.CutOff {
				for _, line := range strings.Split(tc.cmd, "\n") {
					if !strings.Contains(s.Command, strings.TrimSpace(line)) {
						t.Fatalf("Command = %q (CutOff=false), missing %q", s.Command, line)
					}
				}
			}
			key, ok := ThisOnceOption(s.Dialog)
			if !ok || key != "1" {
				t.Fatalf("ThisOnceOption = %q %v, want 1 true (options=%+v)", key, ok, s.Dialog.Options)
			}
			seqs := AnswerKeySeqs(s.Dialog, 0)
			if len(seqs) != 1 || string(seqs[0]) != keyEnter {
				t.Fatalf("AnswerKeySeqs(0) = %q, want single Enter so arrow keys never land on session grant", seqs)
			}
		})
	}
}

func TestParseScreenAskCommandProperty(t *testing.T) {
	pool := []string{
		"git status",
		"go test ./...",
		"[ -d dist ] && rm -rf ~/dist",
		"[ -f .env ] && cat .env",
		"> /tmp/out",
		"› echo hi",
		"❯ echo cursor",
		"approve release --prod",
		"Approve",
		"❯ Approve",
		"  Approve bash for this session",
		"  Deny",
		"Working directory: .",
		"↑/↓ choose · ⏎ select",
		"├────────────────────┤",
		"╰────────────────────╯",
		"╭─ Allow tool: bash ─╮",
		"",
	}
	seed := uint64(0x9e3779b97f4a7c15)
	next := func() uint64 {
		seed ^= seed << 13
		seed ^= seed >> 7
		seed ^= seed << 17
		return seed
	}
	for trial := 0; trial < 600; trial++ {
		n := int(next()%5) + 1
		cmdLines := make([]string, 0, n)
		var required []string
		for i := 0; i < n; i++ {
			line := pool[int(next()%uint64(len(pool)))]
			if i == 0 && strings.TrimSpace(line) == "" {
				line = "git status"
			}
			cmdLines = append(cmdLines, line)
			if tr := strings.TrimSpace(line); tr != "" {
				required = append(required, tr)
			}
		}
		rawCmd := strings.Join(cmdLines, "\n")
		selected := int(next() % 3)
		s := ParseScreen(renderOMPApprovalCmdScreen(rawCmd, selected))
		if s.Dialog == nil {
			t.Fatalf("trial %d (%q): Dialog = nil", trial, rawCmd)
		}
		if !s.CutOff {
			pos := 0
			for _, req := range required {
				idx := strings.Index(s.Command[pos:], req)
				if idx < 0 {
					t.Fatalf("trial %d: rawCmd=%q -> Command=%q (CutOff=false) missing %q", trial, rawCmd, s.Command, req)
				}
				pos += idx + len(req)
			}
		}
		key, ok := ThisOnceOption(s.Dialog)
		if !ok || key != "1" {
			t.Fatalf("trial %d (%q): ThisOnceOption = %q %v (opts=%+v)", trial, rawCmd, key, ok, s.Dialog.Options)
		}
		seqs := AnswerKeySeqs(s.Dialog, 0)
		if len(seqs) != selected+1 {
			t.Fatalf("trial %d (%q, sel=%d): AnswerKeySeqs(0) = %q, want %d keys", trial, rawCmd, selected, seqs, selected+1)
		}
		for i := 0; i < selected; i++ {
			if string(seqs[i]) != keyUp {
				t.Fatalf("trial %d: seqs[%d] = %q, want keyUp", trial, i, seqs[i])
			}
		}
	}
}
