package codexchat

import (
	"os"
	"path/filepath"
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

// screenWant is the expected classification of one screen fixture.
type screenWant struct {
	kind          string
	mode          string
	model         string
	effort        string
	input         string
	inputEmpty    bool
	command       string
	options       int
	selected      int // 1-based option row carrying the cursor, 0 for none
	modelRows     int
	current       string
	selectedRow   int // 1-based model row carrying the cursor
	effortModel   string
	effortRows    int
	effortDefault int
	exitID        string
	// questionOpen marks the answer picker; questionTitle and questionOptions
	// are the parsed prompt, and selected is the row under the "›" cursor.
	questionOpen    bool
	questionTitle   string
	questionOptions []string
}

func TestParseScreenFixtures(t *testing.T) {
	cases := map[string]screenWant{
		"after-cancel.txt": {
			kind: "idle", model: "GPT-6.2-Astra", effort: "low", inputEmpty: true,
		},
		"approval-down.txt": {
			kind: "approval", command: "echo hi > hello.txt", options: 3, selected: 2,
		},
		"approval.txt": {
			kind: "approval", command: "echo hi > hello.txt", options: 3, selected: 1,
		},
		"ctrlc-once.txt": {
			kind: "idle", model: "GPT-6.2-Astra", effort: "low", inputEmpty: true,
		},
		"effort-picker.txt": {
			kind: "effort", effortModel: "GPT-6.1 Terra", effortRows: 5, effortDefault: 0,
		},
		"v177-effort-advanced-down.txt": {
			kind: "effort", effortRows: 2, effortDefault: -1,
		},
		"v177-effort-advanced.txt": {
			kind: "effort", effortRows: 2, effortDefault: -1,
		},
		"v177-effort-more-selected.txt": {
			kind: "effort", effortModel: "GPT-6.2-Sol", effortRows: 5, effortDefault: 0,
		},
		"v177-effort-picker.txt": {
			kind: "effort", effortModel: "GPT-6.2-Sol", effortRows: 5, effortDefault: 0,
		},
		"v177-idle.txt": {
			kind: "idle", model: "GPT-6.2-Sol", effort: "low", inputEmpty: true,
		},
		"v177-idle-home.txt": {
			kind: "idle", model: "GPT-6.2-Sol", effort: "low", inputEmpty: true,
		},
		"v177-model-picker.txt": {
			kind: "model", modelRows: 8, current: "GPT-6.2-Sol", selectedRow: 2,
		},
		"v177-plan-mode.txt": {
			kind: "idle", mode: ModePlan, model: "GPT-6.3-Astra", effort: "medium", inputEmpty: true,
		},
		"v177-permissions-picker.txt": {
			kind: "permissions", options: 4, current: "Approve for me", selected: 2,
		},
		"v177-full-access-confirm.txt": {
			kind: "full-access-confirm",
		},
		"exited.txt": {
			kind: "exited", exitID: "01a27527-72a1-7c42-a542-f5c0a8e961e5",
		},
		"idle-after-tools.txt": {
			kind: "idle", model: "GPT-6.2-Astra", effort: "medium", inputEmpty: true,
		},
		"idle-after-turn.txt": {
			kind: "idle", model: "GPT-6.2-Astra", effort: "low", inputEmpty: true,
		},
		"idle-start.txt": {
			kind: "idle", model: "GPT-6.2-Astra", effort: "low", inputEmpty: true,
		},
		"model-command-typed.txt": {
			kind: "idle", model: "GPT-6.2-Astra", effort: "low", input: "/model",
		},
		"model-picker-down.txt": {
			kind: "model", modelRows: 8, current: "GPT-6.2-Astra", selectedRow: 3,
		},
		"model-picker.txt": {
			kind: "model", modelRows: 8, current: "GPT-6.2-Astra", selectedRow: 2,
		},
		"question-answered.txt": {
			kind: "idle", model: "GPT-6.2-Sol", effort: "low", inputEmpty: true,
		},
		"question-open.txt": {
			kind: "question", questionOpen: true, questionTitle: "Which color do you choose?",
			questionOptions: []string{"Red", "Green", "Blue", "Write-in..."}, selected: 1,
		},
		"question-open-down.txt": {
			kind: "question", questionOpen: true, questionTitle: "Which color do you choose?",
			questionOptions: []string{"Red", "Green", "Blue", "Write-in..."}, selected: 2,
		},
		"question-other.txt": {
			kind: "question", questionOpen: true, questionTitle: "Which color do you choose?",
			questionOptions: []string{"Red", "Green", "Blue", "Write-in..."}, selected: 4,
		},
		"question-other-typed.txt": {
			kind: "question", questionOpen: true, questionTitle: "Which color do you choose?",
			questionOptions: []string{"Red", "Green", "Blue", "Write-in..."}, selected: 4,
		},
		"question-pending.txt": {
			kind: "question", questionTitle: "Which color do you choose?",
			questionOptions: []string{"Red", "Green", "Blue", "Write-in..."},
		},
		"working-tools.txt": {
			kind: "working", model: "GPT-6.2-Astra", effort: "medium",
		},
		"working.txt": {
			kind: "working", model: "GPT-6.2-Astra", effort: "low",
		},
	}

	for file, want := range cases {
		t.Run(file, func(t *testing.T) {
			s := ParseScreen(loadScreen(t, file))
			switch want.kind {
			case "working":
				assertWorking(t, s)
				if s.Model != want.model || s.Effort != want.effort {
					t.Errorf("footer = %q %q, want %q %q", s.Model, s.Effort, want.model, want.effort)
				}
			case "idle":
				if !s.Idle || s.Working || s.Exited {
					t.Errorf("Working = %v Idle = %v Exited = %v, want idle", s.Working, s.Idle, s.Exited)
				}
				if s.Dialog != nil || s.Picker != nil || s.EffortPicker != nil {
					t.Errorf("Dialog = %+v Picker = %+v EffortPicker = %+v, want none", s.Dialog, s.Picker, s.EffortPicker)
				}
				if s.Model != want.model || s.Effort != want.effort {
					t.Errorf("footer = %q %q, want %q %q", s.Model, s.Effort, want.model, want.effort)
				}
				if s.Input != want.input || s.InputEmpty != want.inputEmpty {
					t.Errorf("Input = %q empty = %v, want %q empty = %v", s.Input, s.InputEmpty, want.input, want.inputEmpty)
				}
				if s.Mode != want.mode {
					t.Errorf("Mode = %q, want %q", s.Mode, want.mode)
				}
			case "permissions":
				if s.PermissionsPicker == nil {
					t.Fatal("PermissionsPicker = nil")
				}
				if s.Working || s.Idle || s.Exited || s.Dialog != nil {
					t.Errorf("permissions picker also classified as working=%v idle=%v exited=%v dialog=%+v", s.Working, s.Idle, s.Exited, s.Dialog)
				}
				if len(s.PermissionsPicker.Options) != want.options {
					t.Fatalf("Options = %d, want %d", len(s.PermissionsPicker.Options), want.options)
				}
				if got := s.PermissionsPicker.Cursor + 1; got != want.selected {
					t.Errorf("Cursor = %d, want %d", got, want.selected)
				}
				cur := ""
				for _, opt := range s.PermissionsPicker.Options {
					if opt.Current {
						cur = opt.Label
					}
				}
				if cur != want.current {
					t.Errorf("current = %q, want %q", cur, want.current)
				}
			case "full-access-confirm":
				if !s.FullAccessConfirm {
					t.Fatal("FullAccessConfirm = false")
				}
				if s.Working || s.Idle || s.Exited || s.Dialog != nil {
					t.Errorf("full-access-confirm also classified as working=%v idle=%v exited=%v dialog=%+v", s.Working, s.Idle, s.Exited, s.Dialog)
				}
			case "approval":
				if s.Dialog == nil {
					t.Fatal("Dialog = nil, want an approval")
				}
				if s.Dialog.Kind != "permission" {
					t.Errorf("Kind = %q, want permission", s.Dialog.Kind)
				}
				if s.Command != want.command {
					t.Errorf("Command = %q, want %q", s.Command, want.command)
				}
				if s.Working || s.Idle || s.Exited || s.Picker != nil || s.EffortPicker != nil {
					t.Errorf("approval screen also classified as working=%v idle=%v exited=%v picker=%+v effort=%+v",
						s.Working, s.Idle, s.Exited, s.Picker, s.EffortPicker)
				}
				if len(s.Dialog.Options) != want.options {
					t.Fatalf("Options = %d, want %d", len(s.Dialog.Options), want.options)
				}
				if got := selectedOption(s.Dialog); got != want.selected {
					t.Errorf("selected option = %d, want %d", got, want.selected)
				}
				if s.Dialog.Title != "Would you like to run the following command?" {
					t.Errorf("Title = %q", s.Dialog.Title)
				}
				if !strings.Contains(strings.Join(s.Dialog.Lines, "\n"), want.command) {
					t.Errorf("Lines = %q, want the command %q", s.Dialog.Lines, want.command)
				}
			case "model":
				if s.Picker == nil {
					t.Fatal("Picker = nil, want a model picker")
				}
				if s.Working || s.Idle || s.Exited || s.Dialog != nil || s.EffortPicker != nil {
					t.Errorf("model picker screen also classified as working=%v idle=%v exited=%v dialog=%+v effort=%+v",
						s.Working, s.Idle, s.Exited, s.Dialog, s.EffortPicker)
				}
				if len(s.Picker.Models) != want.modelRows || s.Picker.Total != want.modelRows {
					t.Errorf("models = %d total = %d, want %d", len(s.Picker.Models), s.Picker.Total, want.modelRows)
				}
				if s.Picker.Start != 0 {
					t.Errorf("Start = %d, want 0", s.Picker.Start)
				}
				if got := currentModel(s.Picker); got != want.current {
					t.Errorf("current = %q, want %q", got, want.current)
				}
				if got := s.Picker.Cursor + 1; got != want.selectedRow {
					t.Errorf("selected row = %d, want %d (Cursor %d)", got, want.selectedRow, s.Picker.Cursor)
				}
			case "effort":
				if s.EffortPicker == nil {
					t.Fatal("EffortPicker = nil, want an effort picker")
				}
				if s.Working || s.Idle || s.Exited || s.Dialog != nil || s.Picker != nil {
					t.Errorf("effort picker screen also classified as working=%v idle=%v exited=%v dialog=%+v picker=%+v",
						s.Working, s.Idle, s.Exited, s.Dialog, s.Picker)
				}
				if s.EffortPicker.Model != want.effortModel {
					t.Errorf("Model = %q, want %q", s.EffortPicker.Model, want.effortModel)
				}
				if len(s.EffortPicker.Levels) != want.effortRows || s.EffortPicker.Total != want.effortRows {
					t.Errorf("levels = %d total = %d, want %d",
						len(s.EffortPicker.Levels), s.EffortPicker.Total, want.effortRows)
				}
				if s.EffortPicker.Default != want.effortDefault {
					t.Errorf("Default = %d, want %d", s.EffortPicker.Default, want.effortDefault)
				}
			case "question":
				if s.Dialog == nil || s.Dialog.Kind != "question" {
					t.Fatalf("Dialog = %+v, want a question", s.Dialog)
				}
				if s.Question == nil || s.Question.Open != want.questionOpen {
					t.Errorf("Question = %+v, want Open = %v", s.Question, want.questionOpen)
				}
				if s.Dialog.Title != want.questionTitle {
					t.Errorf("Title = %q, want %q", s.Dialog.Title, want.questionTitle)
				}
				labels := make([]string, len(s.Dialog.Options))
				for i, opt := range s.Dialog.Options {
					labels[i] = opt.Label
				}
				if !equalStrings(labels, want.questionOptions) {
					t.Errorf("Options = %q, want %q", labels, want.questionOptions)
				}
				if got := selectedOption(s.Dialog); got != want.selected {
					t.Errorf("selected option = %d, want %d", got, want.selected)
				}
				if s.Picker != nil || s.EffortPicker != nil {
					t.Errorf("Picker = %+v EffortPicker = %+v, want none", s.Picker, s.EffortPicker)
				}
			case "exited":
				if !s.Exited {
					t.Fatal("Exited = false")
				}
				if s.ExitID != want.exitID {
					t.Errorf("ExitID = %q, want %q", s.ExitID, want.exitID)
				}
				if s.Working || s.Idle || s.Dialog != nil || s.Picker != nil || s.EffortPicker != nil {
					t.Errorf("exited screen also classified as working=%v idle=%v dialog=%+v picker=%+v effort=%+v",
						s.Working, s.Idle, s.Dialog, s.Picker, s.EffortPicker)
				}
			default:
				t.Fatalf("unknown kind %q", want.kind)
			}
		})
	}

	entries, err := os.ReadDir(filepath.Join("testdata", "screens"))
	if err != nil {
		t.Fatalf("read screens: %v", err)
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".txt") {
			continue
		}
		if _, ok := cases[entry.Name()]; !ok {
			t.Errorf("fixture %s is not covered by the table", entry.Name())
		}
	}
}

// assertWorking checks that a screen is classified as working and nothing else.
func assertWorking(t *testing.T, s Screen) {
	t.Helper()
	if !s.Working {
		t.Errorf("Working = false, want true")
	}
	if s.Status == "" {
		t.Errorf("Status is empty")
	}
	if s.Idle || s.Exited || s.Dialog != nil || s.Picker != nil || s.EffortPicker != nil {
		t.Errorf("working screen also classified as idle=%v exited=%v dialog=%+v picker=%+v effort=%+v",
			s.Idle, s.Exited, s.Dialog, s.Picker, s.EffortPicker)
	}
}

// selectedOption returns the 1-based row number of the selected option, or 0.
func selectedOption(d *claudechat.Dialog) int {
	if d == nil {
		return 0
	}
	for i, opt := range d.Options {
		if opt.Selected {
			return i + 1
		}
	}
	return 0
}

func currentModel(p *ModelPicker) string {
	for _, m := range p.Models {
		if m.Current {
			return m.Label
		}
	}
	return ""
}

func TestParseScreenApprovalKeys(t *testing.T) {
	s := ParseScreen(loadScreen(t, "approval.txt"))
	if s.Dialog == nil {
		t.Fatal("Dialog = nil")
	}
	cases := []struct {
		target int
		want   string
	}{
		{0, "y"},
		{1, "p"},
		{2, keyEsc},
	}
	for _, tc := range cases {
		if got := AnswerKeys(s.Dialog, tc.target); got != tc.want {
			t.Errorf("AnswerKeys(%d) = %q, want %q", tc.target, got, tc.want)
		}
		seqs := AnswerKeySeqs(s.Dialog, tc.target)
		if len(seqs) != 1 || string(seqs[0]) != tc.want {
			t.Errorf("AnswerKeySeqs(%d) = %q, want [%q]", tc.target, seqs, tc.want)
		}
	}

	down := ParseScreen(loadScreen(t, "approval-down.txt"))
	if got := AnswerKeys(down.Dialog, 1); got != "p" {
		t.Errorf("AnswerKeys(selected p) = %q, want p", got)
	}
}

func TestParseScreenGenericDialog(t *testing.T) {
	lines := []string{
		"• Earlier conversation",
		"",
		"Pick one?",
		"",
		"› 1. Alpha",
		"  2. Beta",
		"  3. Gamma",
		"",
		"enter select · esc back",
	}
	s := ParseScreen(lines)
	if s.Dialog == nil {
		t.Fatal("Dialog = nil")
	}
	if s.Dialog.Kind != "dialog" {
		t.Errorf("Kind = %q, want dialog", s.Dialog.Kind)
	}
	if s.Dialog.Title != "Pick one?" {
		t.Errorf("Title = %q, want %q", s.Dialog.Title, "Pick one?")
	}
	if len(s.Dialog.Lines) != 0 {
		t.Errorf("Lines = %q, want only the dialog block", s.Dialog.Lines)
	}
	if len(s.Dialog.Options) != 3 {
		t.Fatalf("Options = %d, want 3", len(s.Dialog.Options))
	}
	if s.Idle {
		t.Error("Idle = true, want false with a dialog open")
	}
	if got, want := AnswerKeys(s.Dialog, 2), keyDown+keyDown+keyEnter; got != want {
		t.Errorf("AnswerKeys(2) = %q, want %q", got, want)
	}
	seqs := AnswerKeySeqs(s.Dialog, 2)
	if len(seqs) != 3 || string(seqs[0]) != keyDown || string(seqs[1]) != keyDown || string(seqs[2]) != keyEnter {
		t.Errorf("AnswerKeySeqs(2) = %q, want [down down enter]", seqs)
	}
	if got, want := AnswerKeys(s.Dialog, 0), keyEnter; got != want {
		t.Errorf("AnswerKeys(0) = %q, want %q", got, want)
	}
}

func TestParseScreenEmpty(t *testing.T) {
	for _, lines := range [][]string{nil, {}} {
		s := ParseScreen(lines)
		if s.Working || s.Idle || s.Exited || s.Dialog != nil || s.Picker != nil || s.EffortPicker != nil {
			t.Errorf("ParseScreen(%v) = %+v", lines, s)
		}
	}
}

func TestParsePermissionsPickerAndMode(t *testing.T) {
	picker, ok := ParsePermissionsPicker(loadScreen(t, "v177-permissions-picker.txt"))
	if !ok {
		t.Fatal("ParsePermissionsPicker = false")
	}
	wantModes := []string{ModeDefault, ModeAuto, ModeFullAccess, ModeReadOnly}
	for i, want := range wantModes {
		if picker.Options[i].Mode != want {
			t.Errorf("option %d mode = %q, want %q", i, picker.Options[i].Mode, want)
		}
	}
	// Cursor is on index 1 (Approve for me); selecting index 2 (Full Access) sends Down + Enter.
	if got, want := PermissionsSelectKeys(picker, 2), keyDown+keyEnter; got != want {
		t.Errorf("PermissionsSelectKeys(2) = %q, want %q", got, want)
	}
	// Selecting index 0 (Ask for approval) sends Up + Enter.
	if got, want := PermissionsSelectKeys(picker, 0), keyUp+keyEnter; got != want {
		t.Errorf("PermissionsSelectKeys(0) = %q, want %q", got, want)
	}
	seqs := PermissionsSelectKeySeqs(picker, 3)
	if len(seqs) != 3 || string(seqs[0]) != keyDown || string(seqs[1]) != keyDown || string(seqs[2]) != keyEnter {
		t.Errorf("PermissionsSelectKeySeqs(3) = %q, want [down down enter]", seqs)
	}

	// Screen mode reads the newest permission confirmation when not in Plan mode.
	lines := []string{
		"• Permission selection requested: Approve for me",
		"• Permission selection requested: Full Access",
		"› Ask Codex to do anything",
		"  GPT-6.3-Astra high · ~/repo",
		"  ← for agents · ? for shortcuts",
	}
	if got := ParseScreen(lines).Mode; got != ModeFullAccess {
		t.Errorf("Mode = %q, want %q", got, ModeFullAccess)
	}
	// Plan mode in the footer overrides an earlier permission confirmation,
	// including when the footer wraps onto a second line in a narrow pane.
	lines[4] = "  ← for agents · ? for shortcuts"
	lines = append(lines, "  Plan mode (⇧tab to cycle)")
	if got := ParseScreen(lines).Mode; got != ModePlan {
		t.Errorf("Plan wrapped footer Mode = %q, want %q", got, ModePlan)
	}
}
