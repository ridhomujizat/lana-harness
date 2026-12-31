package agychat

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

// loadScreen reads a rendered screen fixture as it is stored: plain text split
// on "\n", trailing spaces preserved.
func loadScreen(t *testing.T, name string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "screens", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return strings.Split(string(b), "\n")
}

func TestParseScreenFixtures(t *testing.T) {
	cases := []struct {
		file       string
		working    bool
		status     string
		mode       string
		model      string
		effort     string
		inputEmpty bool
		input      string
		version    string
		dialog     bool
	}{
		{
			file: "idle-default.txt", mode: "default", model: "Gemini 4 Neon", effort: "xhigh",
			inputEmpty: true, version: "1.5.27",
		},
		{
			file: "idle-auto.txt", mode: "auto", model: "Gemini 4 Neon", effort: "xhigh",
			inputEmpty: true, version: "1.5.27",
		},
		{
			file: "idle-plan.txt", mode: "plan", model: "Gemini 4 Neon", effort: "xhigh",
			inputEmpty: true, version: "1.5.27",
		},
		{
			file: "idle-accept-edits.txt", mode: "acceptEdits", model: "Gemini 4 Neon", effort: "xhigh",
			inputEmpty: true, version: "1.5.27",
		},
		{
			file: "after-answer.txt", mode: "default", model: "Gemini 4 Neon", effort: "xhigh",
			inputEmpty: true, version: "1.5.27",
		},
		{
			file: "working-reading.txt", working: true, status: "Reading file...",
			mode: "auto", model: "Gemini 4 Neon", effort: "xhigh",
			inputEmpty: true, version: "1.5.27",
		},
		{
			file: "dialog-permission.txt", working: true, mode: "default",
			model: "Gemini 4 Neon", effort: "xhigh", version: "1.5.27", dialog: true,
		},
		{
			file: "dialog-permission-second.txt", working: true, mode: "default",
			model: "Gemini 4 Neon", effort: "xhigh", version: "1.5.27", dialog: true,
		},
		{
			file: "dialog-trust.txt", dialog: true,
		},
		{
			// Real 1.6.7 screen: the hint is in lower case.
			file: "dialog-trust-1.6.7.txt", dialog: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			s := ParseScreen(loadScreen(t, tc.file))
			if s.Working != tc.working {
				t.Errorf("Working = %v, want %v", s.Working, tc.working)
			}
			if s.Status != tc.status {
				t.Errorf("Status = %q, want %q", s.Status, tc.status)
			}
			if s.Mode != tc.mode {
				t.Errorf("Mode = %q, want %q", s.Mode, tc.mode)
			}
			if s.Model != tc.model {
				t.Errorf("Model = %q, want %q", s.Model, tc.model)
			}
			if s.Effort != tc.effort {
				t.Errorf("Effort = %q, want %q", s.Effort, tc.effort)
			}
			if s.InputEmpty != tc.inputEmpty {
				t.Errorf("InputEmpty = %v, want %v", s.InputEmpty, tc.inputEmpty)
			}
			if s.Input != tc.input {
				t.Errorf("Input = %q, want %q", s.Input, tc.input)
			}
			if s.Version != tc.version {
				t.Errorf("Version = %q, want %q", s.Version, tc.version)
			}
			if (s.Dialog != nil) != tc.dialog {
				t.Errorf("Dialog = %+v, want present=%v", s.Dialog, tc.dialog)
			}
		})
	}
}

func TestParseScreenPermissionDialog(t *testing.T) {
	s := ParseScreen(loadScreen(t, "dialog-permission.txt"))
	d := s.Dialog
	if d == nil {
		t.Fatal("Dialog = nil")
	}
	if d.Kind != "permission" {
		t.Errorf("Kind = %q, want permission", d.Kind)
	}
	if d.Title != "Run this command?" {
		t.Errorf("Title = %q, want %q", d.Title, "Run this command?")
	}
	wantLines := []string{"Requesting permission for:", "   rm a.txt"}
	if len(d.Lines) != len(wantLines) {
		t.Fatalf("Lines = %q, want %q", d.Lines, wantLines)
	}
	for i := range wantLines {
		if d.Lines[i] != wantLines[i] {
			t.Errorf("Lines[%d] = %q, want %q", i, d.Lines[i], wantLines[i])
		}
	}
	wantOptions := []struct {
		key      string
		label    string
		selected bool
	}{
		{"1", "Yes, run command", true},
		{"2", "Yes, and always allow in this conversation for commands that start with 'rm a.txt'", false},
		{"3", "Yes, and always allow for commands that start with 'rm a.txt' (Persist to settings.json)", false},
		{"4", "No, cancel", false},
	}
	if len(d.Options) != len(wantOptions) {
		t.Fatalf("Options = %+v, want %d", d.Options, len(wantOptions))
	}
	for i, want := range wantOptions {
		if d.Options[i].Key != want.key || d.Options[i].Label != want.label || d.Options[i].Selected != want.selected {
			t.Errorf("Options[%d] = %+v, want %+v", i, d.Options[i], want)
		}
	}
}

func TestParseScreenPermissionDialogSecondSelected(t *testing.T) {
	s := ParseScreen(loadScreen(t, "dialog-permission-second.txt"))
	if s.Dialog == nil || len(s.Dialog.Options) != 4 {
		t.Fatalf("Dialog = %+v, want 4 options", s.Dialog)
	}
	for i, opt := range s.Dialog.Options {
		want := i == 1
		if opt.Selected != want {
			t.Errorf("Options[%d].Selected = %v, want %v", i, opt.Selected, want)
		}
	}
}

func TestParseScreenTrustDialog(t *testing.T) {
	for _, file := range []string{"dialog-trust.txt", "dialog-trust-1.6.7.txt"} {
		t.Run(file, func(t *testing.T) { checkTrustDialog(t, file) })
	}
}

func checkTrustDialog(t *testing.T, file string) {
	t.Helper()
	s := ParseScreen(loadScreen(t, file))
	d := s.Dialog
	if d == nil {
		t.Fatal("Dialog = nil")
	}
	if d.Kind != "permission" {
		t.Errorf("Kind = %q, want permission", d.Kind)
	}
	if d.Title != "Do you trust the contents of this project?" {
		t.Errorf("Title = %q", d.Title)
	}
	if len(d.Options) != 2 {
		t.Fatalf("Options = %+v, want 2", d.Options)
	}
	if d.Options[0].Key != "1" || d.Options[0].Label != "Yes, I trust this folder" || !d.Options[0].Selected {
		t.Errorf("Options[0] = %+v", d.Options[0])
	}
	if d.Options[1].Key != "2" || d.Options[1].Label != "No, exit" || d.Options[1].Selected {
		t.Errorf("Options[1] = %+v", d.Options[1])
	}
	wantLines := []string{
		"Accessing workspace:",
		"/private/tmp/agytest",
		"Antigravity CLI requires permission to read, edit, and execute files here.",
	}
	if len(d.Lines) != len(wantLines) {
		t.Fatalf("Lines = %q, want %q", d.Lines, wantLines)
	}
	for i := range wantLines {
		if d.Lines[i] != wantLines[i] {
			t.Errorf("Lines[%d] = %q, want %q", i, d.Lines[i], wantLines[i])
		}
	}
}

func TestParseScreenTypedInput(t *testing.T) {
	lines := []string{
		"Antigravity CLI 1.5.27",
		strings.Repeat("─", 40),
		"> hello world",
		strings.Repeat("─", 40),
		"? for shortcuts        Gemini 4 Neon · xhigh",
	}
	s := ParseScreen(lines)
	if s.InputEmpty || s.Input != "hello world" {
		t.Errorf("Input = %q empty = %v", s.Input, s.InputEmpty)
	}
}

func TestParseScreenPlaceholderIsEmpty(t *testing.T) {
	for _, placeholder := range []string{
		"Plan mode: research & plan only (shift+tab to cycle)",
		"Auto mode: edits & safe commands auto-approved (shift+tab to cycle)",
		"Accept-edits mode: file edits auto-approved (shift+tab to cycle)",
	} {
		lines := []string{
			strings.Repeat("─", 40),
			"> " + placeholder,
			strings.Repeat("─", 40),
			"? for shortcuts        Gemini 4 Neon · xhigh",
		}
		s := ParseScreen(lines)
		if !s.InputEmpty || s.Input != "" {
			t.Errorf("%q: Input = %q empty = %v", placeholder, s.Input, s.InputEmpty)
		}
	}
}

func TestParseScreenEmpty(t *testing.T) {
	for _, lines := range [][]string{nil, {}} {
		s := ParseScreen(lines)
		if s.Working || s.Dialog != nil || s.Input != "" {
			t.Errorf("ParseScreen(%v) = %+v", lines, s)
		}
	}
}

func TestValidMode(t *testing.T) {
	for _, m := range []string{"default", "acceptEdits", "plan", "auto"} {
		if !ValidMode(m) {
			t.Errorf("ValidMode(%q) = false", m)
		}
	}
	for _, m := range []string{"", "auto-edit", "bypassPermissions", "accept-edits"} {
		if ValidMode(m) {
			t.Errorf("ValidMode(%q) = true", m)
		}
	}
	if got := strings.Join(ModeCycle, ","); got != "auto,plan,default,acceptEdits" {
		t.Errorf("ModeCycle = %q", got)
	}
}

func TestParseScreenQuestionDialogs(t *testing.T) {
	type option struct {
		key      string
		label    string
		selected bool
	}
	firstOfTwo := []claudechat.DialogTab{
		{Label: "Q1", Active: true},
		{Label: "Q2"},
	}
	secondOfTwo := []claudechat.DialogTab{
		{Label: "Q1", Done: true},
		{Label: "Q2", Active: true},
	}
	colorOptions := func(writein bool, selected int) []option {
		opts := []option{
			{"1", "Red", selected == 0},
			{"2", "Green", selected == 1},
			{"3", "Blue", selected == 2},
		}
		if writein {
			opts = append(opts, option{"4", "Write-in...", selected == 3})
		}
		return opts
	}

	cases := []struct {
		file    string
		title   string
		tabs    []claudechat.DialogTab
		options []option
		body    []string
	}{
		{
			file: "question-1of2.txt", title: "Pick a color",
			tabs: firstOfTwo, options: colorOptions(true, 0),
		},
		{
			file: "question-1of2-down.txt", title: "Pick a color",
			tabs: firstOfTwo, options: colorOptions(true, 1),
		},
		{
			file: "question-1of2-writein.txt", title: "Pick a color",
			tabs: firstOfTwo, options: colorOptions(true, 3),
		},
		{
			file: "question-2of2.txt", title: "Pick a size",
			tabs: secondOfTwo,
			options: []option{
				{"1", "Small", true},
				{"2", "Large", false},
				{"3", "Write-in...", false},
			},
		},
		{
			file: "question-writein-open.txt", title: "Pick a color",
			tabs: firstOfTwo, options: colorOptions(true, 3),
			body: []string{"Your answer:"},
		},
		{
			file: "question-writein-typed.txt", title: "Pick a color",
			tabs: firstOfTwo, options: colorOptions(true, 3),
			body: []string{"Your answer: Purple"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			d := ParseScreen(loadScreen(t, tc.file)).Dialog
			if d == nil {
				t.Fatal("Dialog = nil")
			}
			if d.Kind != "question" {
				t.Errorf("Kind = %q, want question", d.Kind)
			}
			if d.Title != tc.title {
				t.Errorf("Title = %q, want %q", d.Title, tc.title)
			}
			if d.Lines == nil {
				t.Error("Lines = nil, want []")
			}
			if !slices.Equal(d.Tabs, tc.tabs) {
				t.Errorf("Tabs = %+v, want %+v", d.Tabs, tc.tabs)
			}
			if !slices.Equal(d.Body, tc.body) {
				t.Errorf("Body = %q, want %q", d.Body, tc.body)
			}
			if len(d.Options) != len(tc.options) {
				t.Fatalf("Options = %+v, want %d", d.Options, len(tc.options))
			}
			for i, want := range tc.options {
				got := d.Options[i]
				if got.Key != want.key || got.Label != want.label || got.Selected != want.selected {
					t.Errorf("Options[%d] = %+v, want %+v", i, got, want)
				}
			}
		})
	}
}

func TestParseScreenQuestionAnswered(t *testing.T) {
	if d := ParseScreen(loadScreen(t, "question-answered.txt")).Dialog; d != nil {
		t.Errorf("Dialog = %+v, want nil", d)
	}
}

func TestParseScreenQuestionRecommendedOption(t *testing.T) {
	lines := []string{
		strings.Repeat("─", 40),
		"",
		"Question 1/1: Which one?",
		"",
		"> 1. (Recommended) REST API",
		"  2. GraphQL",
		"",
		"  ↑/↓ Navigate · enter Select · esc Skip",
	}
	d := ParseScreen(lines).Dialog
	if d == nil || len(d.Options) != 2 {
		t.Fatalf("Dialog = %+v, want 2 options", d)
	}
	if d.Options[0].Label != "REST API (Recommended)" {
		t.Errorf("Options[0].Label = %q, want %q", d.Options[0].Label, "REST API (Recommended)")
	}
	if d.Options[1].Label != "GraphQL" {
		t.Errorf("Options[1].Label = %q, want %q", d.Options[1].Label, "GraphQL")
	}
}

func TestParseScreenPermissionDialogWrappedOptions(t *testing.T) {
	lines := []string{
		"Command",
		strings.Repeat("─", 80),
		"Reason: Pushing to `origin development` updates the remote `development` branch on GitHub, landing work on a shared/publicly hosted",
		"branch that cannot be guaranteed to be private or unseen by others.",
		"Requesting permission for:",
		"  git -C /Users/ridho/coding/project/self-tool/lana-harness-worktree/development commit -m \"feat(workbench): add Codex chat modes",
		"and direct option shortcuts\" && git -C /Users/ridho/coding/project/self-tool/lana-harness-worktree/development push origin",
		"development && git -C /Users/ridho/coding/project/self-tool/lana-harness-worktree/development log -n 3 --oneline",
		"",
		"Run this command?",
		"> 1. Yes, run command",
		"  2. Yes, and always allow in this conversation for commands that start with 'git -C /Users/ridho/coding/project/self-tool/lana-harness-",
		"worktree/development c...'",
		"  3. Yes, and always allow for commands that start with 'git -C /Users/ridho/coding/project/self-tool/lana-harness-worktree/development",
		"c...' (Persist to settings.json)",
		"  4. No, cancel",
		"",
		"  ↑/↓ Navigate · tab Amend · ctrl+g edit/expand command",
		"esc to cancel                                                                  Gemini 4 Neon · xhigh",
	}

	s := ParseScreen(lines)
	d := s.Dialog
	if d == nil {
		t.Fatal("Dialog = nil")
	}
	if d.Kind != "permission" {
		t.Errorf("Kind = %q, want permission", d.Kind)
	}
	if d.Title != "Run this command?" {
		t.Errorf("Title = %q, want %q", d.Title, "Run this command?")
	}
	wantOptions := []claudechat.DialogOption{
		{Key: "1", Label: "Yes, run command", Selected: true},
		{Key: "2", Label: "Yes, and always allow in this conversation for commands that start with 'git -C /Users/ridho/coding/project/self-tool/lana-harness-worktree/development c...'"},
		{Key: "3", Label: "Yes, and always allow for commands that start with 'git -C /Users/ridho/coding/project/self-tool/lana-harness-worktree/development c...' (Persist to settings.json)"},
		{Key: "4", Label: "No, cancel"},
	}
	if !slices.Equal(d.Options, wantOptions) {
		t.Fatalf("Options =\n%+v\nwant:\n%+v", d.Options, wantOptions)
	}
	for _, line := range d.Lines {
		if strings.Contains(line, "Yes, run command") || strings.Contains(line, "Persist to settings.json") {
			t.Errorf("option leaked into Lines: %q", line)
		}
	}
}

func TestParseScreenWrappedLastOption(t *testing.T) {
	lines := []string{
		strings.Repeat("─", 40),
		"Run this command?",
		"  1. Yes, run command",
		"  2. Yes, and always allow in",
		"     this conversation",
		"> 3. No, cancel and explain what to do",
		"instead on a narrow screen",
		"",
		"  ↑/↓ Navigate · tab Amend",
	}
	d := ParseScreen(lines).Dialog
	if d == nil {
		t.Fatal("Dialog = nil")
	}
	want := []claudechat.DialogOption{
		{Key: "1", Label: "Yes, run command"},
		{Key: "2", Label: "Yes, and always allow in this conversation"},
		{Key: "3", Label: "No, cancel and explain what to do instead on a narrow screen", Selected: true},
	}
	if !slices.Equal(d.Options, want) {
		t.Fatalf("Options = %+v, want %+v", d.Options, want)
	}
}

func TestParseScreenWrappedOptionNumberLikeContinuation(t *testing.T) {
	lines := []string{
		strings.Repeat("─", 40),
		"Run this command?",
		"> 1. Yes, run command",
		"  2. Yes, and always allow for commands that start with 'echo",
		"1. hello'",
		"  3. No, cancel",
		"",
		"  ↑/↓ Navigate",
	}
	d := ParseScreen(lines).Dialog
	if d == nil {
		t.Fatal("Dialog = nil")
	}
	want := []claudechat.DialogOption{
		{Key: "1", Label: "Yes, run command", Selected: true},
		{Key: "2", Label: "Yes, and always allow for commands that start with 'echo 1. hello'"},
		{Key: "3", Label: "No, cancel"},
	}
	if !slices.Equal(d.Options, want) {
		t.Fatalf("Options = %+v, want %+v", d.Options, want)
	}
}

func TestParseScreenNumberedBodyBeforeOptions(t *testing.T) {
	lines := []string{
		strings.Repeat("─", 40),
		"Reason:",
		"  1. Commits changes",
		"  2. Pushes to remote",
		"Run this command?",
		"> 1. Yes, run command",
		"  2. No, cancel",
		"",
		"  ↑/↓ Navigate",
	}
	d := ParseScreen(lines).Dialog
	if d == nil {
		t.Fatal("Dialog = nil")
	}
	if d.Title != "Run this command?" {
		t.Errorf("Title = %q, want %q", d.Title, "Run this command?")
	}
	want := []claudechat.DialogOption{
		{Key: "1", Label: "Yes, run command", Selected: true},
		{Key: "2", Label: "No, cancel"},
	}
	if !slices.Equal(d.Options, want) {
		t.Fatalf("Options = %+v, want %+v", d.Options, want)
	}
}

func TestParseScreenQuestionWrappedOption(t *testing.T) {
	lines := []string{
		strings.Repeat("─", 40),
		"",
		"Question 1/2: Which approach should we take?",
		"",
		"> 1. (Recommended) Keep parsing inside /internal/workbench/",
		"agychat/screen.go",
		"  2. Rewrite every screen parser at once",
		"  3. Write-in...",
		"",
		"  ↑/↓ Navigate · → Next · enter Select · esc Skip",
	}
	d := ParseScreen(lines).Dialog
	if d == nil || d.Kind != "question" {
		t.Fatalf("Dialog = %+v, want question", d)
	}
	want := []claudechat.DialogOption{
		{Key: "1", Label: "Keep parsing inside /internal/workbench/agychat/screen.go (Recommended)", Selected: true},
		{Key: "2", Label: "Rewrite every screen parser at once"},
		{Key: "3", Label: "Write-in..."},
	}
	if !slices.Equal(d.Options, want) {
		t.Fatalf("Options = %+v, want %+v", d.Options, want)
	}
}

func TestParseScreenTrustDialogWrapped(t *testing.T) {
	lines := []string{
		strings.Repeat("─", 40),
		"Do you trust the contents of this project?",
		"",
		"> Yes, I trust this",
		"folder",
		"  No, exit",
		"",
		"  ↑/↓ Navigate · enter Confirm",
	}
	d := ParseScreen(lines).Dialog
	if d == nil {
		t.Fatal("Dialog = nil")
	}
	want := []claudechat.DialogOption{
		{Key: "1", Label: "Yes, I trust this folder", Selected: true},
		{Key: "2", Label: "No, exit"},
	}
	if !slices.Equal(d.Options, want) {
		t.Fatalf("Options = %+v, want %+v", d.Options, want)
	}
}

func TestParseScreenModelPickerNotDialog(t *testing.T) {
	if d := ParseScreen(loadScreen(t, "model-picker-neon.txt")).Dialog; d != nil {
		t.Errorf("Dialog = %+v, want nil while model picker is open", d)
	}
}

// Antigravity 1.6.7 writes its key hints in lower case. Every known screen must
// read the same with the hints in either case.
func TestParseScreenHintCase(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("testdata", "screens", "*.txt"))
	if err != nil || len(files) == 0 {
		t.Fatalf("screens = %v, %v", files, err)
	}
	for _, path := range files {
		name := filepath.Base(path)
		lines := loadScreen(t, name)
		lower := append([]string(nil), lines...)
		for i, line := range lower {
			if strings.Contains(line, " · ") && strings.Contains(line, "enter ") || strings.Contains(line, "Navigate") {
				lower[i] = strings.ToLower(line)
			}
		}
		got, want := ParseScreen(lower), ParseScreen(lines)
		if !reflect.DeepEqual(got.Dialog, want.Dialog) || got.Working != want.Working || got.InputEmpty != want.InputEmpty {
			t.Errorf("%s: lower case hints changed the screen: %+v, want %+v", name, got, want)
		}
		gotPicker, gotOpen := ParseModelPicker(lower)
		wantPicker, wantOpen := ParseModelPicker(lines)
		if gotOpen != wantOpen || !reflect.DeepEqual(gotPicker, wantPicker) {
			t.Errorf("%s: lower case hints changed the model picker", name)
		}
	}
}
