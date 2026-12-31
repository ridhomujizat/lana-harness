package claudechat

import (
	"strings"
	"testing"
)

func TestParseBashCommandMultilineAndCutOff(t *testing.T) {
	rule := strings.Repeat("╌", 80)
	lines := []string{
		" Bash command",
		rule,
		" ls",
		" rm -rf src",
		rule,
		" Do you want to proceed?",
		" ❯ 1. Yes",
		"   2. No",
		" Esc to cancel · Tab to amend",
	}
	s := ParseScreen(lines)
	if s.Dialog == nil {
		t.Fatal("Dialog = nil")
	}
	if s.Command != "ls\nrm -rf src" {
		t.Fatalf("Command = %q, want the two lines kept apart", s.Command)
	}
	if s.CutOff {
		t.Fatal("CutOff = true for a complete box")
	}

	unclosed := []string{
		" Bash command",
		strings.Repeat("╌", 20),
		" go test ./...",
		" Do you want to proceed?",
		" ❯ 1. Yes",
		"   2. No",
		" Esc to cancel",
	}
	if cmd, cut := parseBashCommandBox(unclosed); !strings.HasPrefix(cmd, "go test ./...") || !cut {
		t.Fatalf("cut box = %q %v, want cut off", cmd, cut)
	}
	if _, cut := parseBashCommandBox([]string{" Bash command", rule, " echo hi …", rule}); !cut {
		t.Fatal("CutOff = false for an ellipsis-truncated command")
	}
}

func TestParseFilePermissionDialog(t *testing.T) {
	cases := []struct {
		name     string
		d        *Dialog
		wantTool string
		wantPath string
	}{
		{
			name:     "title edit",
			d:        &Dialog{Title: "Do you want to make this edit to src/a.go?"},
			wantTool: "Edit", wantPath: "src/a.go",
		},
		{
			name:     "title create bare name is unknown",
			d:        &Dialog{Title: "Do you want to create hello.txt?"},
			wantTool: "Write", wantPath: "",
		},
		{
			name:     "title edit bare name is unknown",
			d:        &Dialog{Title: "Do you want to make this edit to notes.txt?"},
			wantTool: "Edit", wantPath: "",
		},
		{
			name:     "box edit label",
			d:        &Dialog{Title: "Do you want to proceed?", Lines: []string{"Edit file", "src/hello.go"}},
			wantTool: "Edit", wantPath: "src/hello.go",
		},
		{
			name:     "box write label",
			d:        &Dialog{Title: "Do you want to proceed?", Lines: []string{"Write file", "notes.txt"}},
			wantTool: "Write", wantPath: "notes.txt",
		},
		{
			name: "box header path wins over title basename",
			d: &Dialog{
				Title: "Do you want to make this edit to notes.txt?",
				Lines: []string{"Edit file", "../other/notes.txt", "1 -hello", "1 +bye"},
			},
			wantTool: "Edit", wantPath: "../other/notes.txt",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tool, path, cut := parseFilePermission(tc.d)
			if tool != tc.wantTool || path != tc.wantPath || cut {
				t.Fatalf("parseFilePermission = %q %q %v, want %q %q false", tool, path, cut, tc.wantTool, tc.wantPath)
			}
		})
	}

	s := ParseScreen([]string{
		strings.Repeat("─", 80),
		" Edit file",
		" src/hello.txt",
		strings.Repeat("╌", 80),
		" Do you want to proceed?",
		" ❯ 1. Yes",
		"   2. No",
		" Esc to cancel · Tab to amend",
	})
	if s.Dialog == nil {
		t.Fatal("Dialog = nil for file edit screen")
	}
	if s.ToolName != "Edit" || s.Path != "src/hello.txt" {
		t.Fatalf("ToolName/Path = %q/%q, want Edit/src/hello.txt", s.ToolName, s.Path)
	}
	if s.Command != "" {
		t.Fatalf("Command = %q, want empty for a file dialog", s.Command)
	}
}

// TestParseRealClaudeEditOutsideDialog uses a dialog captured from Claude Code
// 2.1.358 (testdata/screens/edit-outside.txt): the question names only the base
// name while the box header names the real path outside the folder.
func TestParseRealClaudeEditOutsideDialog(t *testing.T) {
	s := ParseScreen(loadScreen(t, "edit-outside.txt"))
	if s.Dialog == nil {
		t.Fatal("Dialog = nil for the captured edit dialog")
	}
	if s.Dialog.Title != "Do you want to make this edit to notes.txt?" {
		t.Fatalf("title = %q, want the edit question", s.Dialog.Title)
	}
	if s.ToolName != "Edit" || s.Path != "../other/notes.txt" {
		t.Fatalf("ToolName/Path = %q/%q, want Edit/../other/notes.txt", s.ToolName, s.Path)
	}
	if s.Command != "" || s.CutOff {
		t.Fatalf("Command = %q CutOff = %v, want empty/false", s.Command, s.CutOff)
	}
}
