package claudechat

import (
	"strings"
	"testing"
)

func TestParseRealClaudeRunsInShortened(t *testing.T) {
	s := ParseScreen(loadScreen(t, "runs-in.txt"))
	if s.Dialog == nil {
		t.Fatal("Dialog = nil")
	}
	if s.Dialog.Title != "Do you want to proceed?" || len(s.Dialog.Options) != 4 {
		t.Fatalf("dialog = %+v", s.Dialog)
	}
	if s.Command != "rm -rf build" {
		t.Fatalf("Command = %q, want rm -rf build without the Runs in row", s.Command)
	}
	wantDir := "/private/var/folders/nd/ffnkdj6…/lana-demo/project-worktree/claude-one"
	if s.WorkingDir != wantDir {
		t.Fatalf("WorkingDir = %q, want %q", s.WorkingDir, wantDir)
	}
	if !s.CutOff {
		t.Fatal("CutOff = false for a shortened Runs in directory; it cannot be read in full")
	}
}

func runsInLines(fullDir, command string) []string {
	rule := strings.Repeat("╌", 80)
	return []string{
		" " + strings.Repeat("─", 80),
		" Bash command",
		" Delete the build folder in the current directory",
		" " + rule,
		" " + command,
		" Runs in " + fullDir,
		" " + rule,
		" Do you want to proceed?",
		"  Delete the build folder in the current directory",
		" ❯ 1. Yes",
		"   2. No",
		" Esc to cancel · Tab to amend",
	}
}

func TestParseClaudeRunsInFullAndOutside(t *testing.T) {
	full := "/tmp/space/project-worktree/claude-one"
	s := ParseScreen(runsInLines(full, "rm -rf build"))
	if s.Dialog == nil {
		t.Fatal("Dialog = nil")
	}
	if s.Command != "rm -rf build" {
		t.Fatalf("Command = %q, want rm -rf build", s.Command)
	}
	if s.WorkingDir != full {
		t.Fatalf("WorkingDir = %q, want %q", s.WorkingDir, full)
	}
	if s.CutOff {
		t.Fatal("CutOff = true for a full directory")
	}
}

func TestParseClaudeRunsInCommandLineItself(t *testing.T) {
	rule := strings.Repeat("╌", 80)
	// A command line that starts with Runs in, in the middle of a multi-line
	// command, must not hide the later lines.
	s := ParseScreen([]string{
		" Bash command",
		" " + rule,
		" Run echo",
		" Runs in /tmp/foo",
		" echo hi",
		" " + rule,
		" Do you want to proceed?",
		" ❯ 1. Yes",
		"   2. No",
		" Esc to cancel · Tab to amend",
	})
	if s.Dialog == nil {
		t.Fatal("Dialog = nil")
	}
	if !strings.Contains(s.Command, "Runs in /tmp/foo") || !strings.Contains(s.Command, "echo hi") {
		t.Fatalf("Command = %q, later lines were hidden", s.Command)
	}
	if s.WorkingDir != "" {
		t.Fatalf("WorkingDir = %q for a command line starting with Runs in", s.WorkingDir)
	}
	if !s.CutOff {
		t.Fatal("CutOff = false for an ambiguous/wrapped Runs in row after the command")
	}

	// The same command starting with Runs in as its first line is kept whole too.
	s2 := ParseScreen([]string{
		" Bash command",
		" " + rule,
		" Runs in /tmp/foo",
		" echo hi",
		" " + rule,
		" Do you want to proceed?",
		" ❯ 1. Yes",
		"   2. No",
		" Esc to cancel · Tab to amend",
	})
	if s2.Dialog == nil {
		t.Fatal("Dialog = nil")
	}
	if !strings.Contains(s2.Command, "Runs in /tmp/foo") || !strings.Contains(s2.Command, "echo hi") {
		t.Fatalf("Command = %q, first-line Runs in hid later lines", s2.Command)
	}
	if s2.WorkingDir != "" {
		t.Fatalf("WorkingDir = %q for a single command line starting with Runs in", s2.WorkingDir)
	}
	if s2.CutOff {
		t.Fatal("CutOff = true merely because the command starts with Runs in")
	}

	// A lone Runs in row with no command before it is a command line, not metadata.
	s3 := ParseScreen([]string{
		" Bash command",
		" " + rule,
		" Runs in /tmp/foo",
		" " + rule,
		" Do you want to proceed?",
		" ❯ 1. Yes",
		"   2. No",
		" Esc to cancel · Tab to amend",
	})
	if s3.Dialog == nil {
		t.Fatal("Dialog = nil")
	}
	if s3.Command != "Runs in /tmp/foo" || s3.WorkingDir != "" || s3.CutOff {
		t.Fatalf("single Runs in row = command %q dir %q cut=%v", s3.Command, s3.WorkingDir, s3.CutOff)
	}
}

func TestParseClaudeRunsInWrappedOrEmpty(t *testing.T) {
	rule := strings.Repeat("╌", 80)
	s := ParseScreen([]string{
		" Bash command",
		" " + rule,
		" rm -rf build",
		" Runs in /very/long",
		" /path/continued",
		" " + rule,
		" Do you want to proceed?",
		" ❯ 1. Yes",
		"   2. No",
		" Esc to cancel · Tab to amend",
	})
	if s.Dialog == nil {
		t.Fatal("Dialog = nil")
	}
	if s.WorkingDir != "" {
		t.Fatalf("WorkingDir = %q for a wrapped Runs in path, want empty", s.WorkingDir)
	}
	if !s.CutOff {
		t.Fatal("CutOff = false for a wrapped Runs in path")
	}

	s2 := ParseScreen([]string{
		" Bash command",
		" " + rule,
		" rm -rf build",
		" Runs in ",
		" " + rule,
		" Do you want to proceed?",
		" ❯ 1. Yes",
		"   2. No",
		" Esc to cancel · Tab to amend",
	})
	if s2.Dialog == nil {
		t.Fatal("Dialog = nil")
	}
	if s2.Command != "rm -rf build" || s2.WorkingDir != "" || !s2.CutOff {
		t.Fatalf("empty Runs in row = command %q dir %q cut=%v", s2.Command, s2.WorkingDir, s2.CutOff)
	}
}
