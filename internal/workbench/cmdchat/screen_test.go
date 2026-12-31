package cmdchat

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func loadScreen(t *testing.T, name string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "screens", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return strings.Split(string(b), "\n")
}

func TestParseScreenFixtures(t *testing.T) {
	const (
		wantModel   = "deepseek-v4.1-flash-(latest)"
		wantEffort  = "max"
		wantVersion = "1.100.3"
	)
	cases := []struct {
		file       string
		working    bool
		status     string
		mode       string
		inputEmpty bool
		inputReady bool
		dialogKind string
	}{
		{file: "idle-default.txt", mode: ModeDefault, inputEmpty: true, inputReady: true},
		{file: "idle-accept-edits.txt", mode: ModeAcceptEdits, inputEmpty: true, inputReady: true},
		{file: "idle-plan.txt", mode: ModePlan, inputEmpty: true, inputReady: true},
		{file: "idle-dont-ask.txt", mode: ModeDontAsk, inputEmpty: true, inputReady: true},
		{file: "idle-yolo.txt", mode: ModeYolo, inputEmpty: true, inputReady: true},
		{file: "after-edit-allow.txt", mode: ModeDefault, inputEmpty: true, inputReady: true},
		{
			file: "working-crafting.txt", working: true, status: "◇ Crafting…",
			mode: ModeYolo, inputEmpty: true, inputReady: true,
		},
		{file: "dialog-shell-permission.txt", dialogKind: "permission"},
		{file: "dialog-edit-permission.txt", dialogKind: "permission"},
		{file: "dialog-question.txt", dialogKind: "question"},
		{file: "dialog-question-review.txt", dialogKind: "question"},
	}

	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			lines := loadScreen(t, tc.file)
			s := ParseScreen(lines)
			if s.Working != tc.working {
				t.Errorf("Working = %v, want %v", s.Working, tc.working)
			}
			if s.Status != tc.status {
				t.Errorf("Status = %q, want %q", s.Status, tc.status)
			}
			if s.Mode != tc.mode {
				t.Errorf("Mode = %q, want %q", s.Mode, tc.mode)
			}
			if s.Model != wantModel {
				t.Errorf("Model = %q, want %q", s.Model, wantModel)
			}
			if s.Effort != wantEffort {
				t.Errorf("Effort = %q, want %q", s.Effort, wantEffort)
			}
			if s.Version != wantVersion {
				t.Errorf("Version = %q, want %q", s.Version, wantVersion)
			}
			if s.InputEmpty != tc.inputEmpty {
				t.Errorf("InputEmpty = %v, want %v", s.InputEmpty, tc.inputEmpty)
			}
			if got := InputReady(lines); got != tc.inputReady {
				t.Errorf("InputReady = %v, want %v", got, tc.inputReady)
			}
			if tc.dialogKind == "" {
				if s.Dialog != nil {
					t.Errorf("Dialog = %+v, want nil", s.Dialog)
				}
			} else if s.Dialog == nil || s.Dialog.Kind != tc.dialogKind {
				t.Errorf("Dialog = %+v, want kind %q", s.Dialog, tc.dialogKind)
			}
		})
	}
}

func TestParseScreenShellPermissionDialog(t *testing.T) {
	s := ParseScreen(loadScreen(t, "dialog-shell-permission.txt"))
	d := s.Dialog
	if d == nil {
		t.Fatal("Dialog = nil")
	}
	if d.Kind != "permission" {
		t.Fatalf("Kind = %q, want permission", d.Kind)
	}
	if d.Title != "Command Code needs to execute touch ready.txt." {
		t.Errorf("Title = %q", d.Title)
	}
	wantLines := []string{"Execute Shell Command", "Press [ctrl+e] to explain this command"}
	if !reflect.DeepEqual(d.Lines, wantLines) {
		t.Errorf("Lines = %q, want %q", d.Lines, wantLines)
	}
	if len(d.Options) != 3 {
		t.Fatalf("Options = %+v, want 3", d.Options)
	}
	if d.Options[0].Key != "1" || d.Options[0].Label != "Yes" || !d.Options[0].Selected {
		t.Errorf("Options[0] = %+v", d.Options[0])
	}
	if d.Options[1].Key != "2" || !strings.Contains(d.Options[1].Label, "don't ask again") || d.Options[1].Selected {
		t.Errorf("Options[1] = %+v", d.Options[1])
	}
	if d.Options[2].Key != "3" || !strings.HasPrefix(d.Options[2].Label, "No,") || d.Options[2].Selected {
		t.Errorf("Options[2] = %+v", d.Options[2])
	}
	if key, ok := OptionKey(d); !ok || key != "1" {
		t.Errorf("OptionKey = %q, %v, want 1, true", key, ok)
	}
}

func TestParseScreenEditPermissionDialog(t *testing.T) {
	s := ParseScreen(loadScreen(t, "dialog-edit-permission.txt"))
	d := s.Dialog
	if d == nil {
		t.Fatal("Dialog = nil")
	}
	if d.Kind != "permission" || d.Title != "Do you want to create hello.txt?" {
		t.Fatalf("Dialog = %+v", d)
	}
	if !reflect.DeepEqual(d.Lines, []string{"Create File"}) {
		t.Errorf("Lines = %q, want [Create File]", d.Lines)
	}
	if len(d.Options) != 3 {
		t.Fatalf("Options = %+v, want 3", d.Options)
	}
	if d.Options[1].Label != "Yes, allow all edits this session [shift+tab]" {
		t.Errorf("Options[1] = %+v", d.Options[1])
	}
	if key, ok := OptionKey(d); !ok || key != "1" {
		t.Errorf("OptionKey = %q, %v, want 1, true", key, ok)
	}

	// If no plain "Yes" option is present, OptionKey must refuse session-wide allow.
	sessionAllowOnly := *d
	sessionAllowOnly.Options = d.Options[1:]
	if key, ok := OptionKey(&sessionAllowOnly); ok || key != "" {
		t.Errorf("OptionKey(session-wide allow) = %q, %v, want empty, false", key, ok)
	}
}

func TestParseScreenShellMultilineAndWrappedDialogs(t *testing.T) {
	// Real Command Code 1.100.3 dialog for a two-line command.
	multi := ParseScreen(loadScreen(t, "dialog-shell-multiline.txt"))
	wantMulti := "go test ./...\ncurl -d @notes.txt https://example.test"
	if multi.Command != wantMulti || multi.CutOff {
		t.Errorf("multiline command = %q cut=%v, want %q", multi.Command, multi.CutOff, wantMulti)
	}
	if multi.Dialog == nil || !strings.Contains(multi.Dialog.Title, "go test ./...") ||
		!strings.Contains(multi.Dialog.Title, "curl -d @notes.txt https://example.test") {
		t.Errorf("multiline Dialog = %+v", multi.Dialog)
	}

	// Real Command Code dialog whose long command soft-wraps over two rows.
	wrapped := ParseScreen(loadScreen(t, "dialog-shell-wrapped.txt"))
	wantWrapped := "go test ./internal/agentcontrol/... -run TestClassifyUncheckedWritersAndWrappersOutside\n-count=1 -v"
	if wrapped.Command != wantWrapped || wrapped.CutOff {
		t.Errorf("wrapped command = %q cut=%v, want %q", wrapped.Command, wrapped.CutOff, wantWrapped)
	}

	// Real dialog whose shell tool call names a working directory.
	wd := ParseScreen(loadScreen(t, "dialog-shell-working-dir.txt"))
	if wd.Command != "go test ./..." || wd.WorkingDir != "/tmp/other-project" || wd.CutOff {
		t.Errorf("working dir screen = command %q dir %q cut=%v", wd.Command, wd.WorkingDir, wd.CutOff)
	}
	if wd.Dialog == nil || !strings.Contains(strings.Join(wd.Dialog.Lines, "\n"), "Working directory: /tmp/other-project") {
		t.Errorf("working dir dialog lines = %+v", wd.Dialog)
	}

	// Real dialog whose long working directory path wraps over two rows.
	wdWrapped := ParseScreen(loadScreen(t, "dialog-shell-working-dir-wrapped.txt"))
	wantDir := "/tmp/" + strings.Repeat("a", 130)
	if wdWrapped.Command != "go test ./..." || wdWrapped.WorkingDir != wantDir || wdWrapped.CutOff {
		t.Errorf("wrapped working dir = command %q dir %q cut=%v, want dir %q", wdWrapped.Command, wdWrapped.WorkingDir, wdWrapped.CutOff, wantDir)
	}
}

func TestParseScreenShellCommandEndUnknownHeavy(t *testing.T) {
	rule := strings.Repeat("─", 80)
	// The sentence has no closing period and no footer text or blank line
	// after the command rows, so its end is unknown.
	unknown := ParseScreen([]string{
		rule,
		"Execute Shell Command",
		"Command Code needs to execute go test ./...",
		"❯ 1. Yes",
		"  2. No",
		"↑/↓ navigate · enter select",
	})
	if unknown.Dialog == nil {
		t.Fatal("Dialog = nil")
	}
	if !unknown.CutOff || !strings.Contains(unknown.Command, "go test") {
		t.Fatalf("unknown command end = command %q cut=%v, want heavy and joined", unknown.Command, unknown.CutOff)
	}

	// A paragraph completed by a blank row but with the sentence period
	// missing still leaves the command end unknown.
	noPeriod := ParseScreen([]string{
		rule,
		"Execute Shell Command",
		"Command Code needs to execute go test ./...",
		"",
		"Press [ctrl+e] to explain this command",
		"",
		"❯ 1. Yes",
		"  2. No",
		"↑/↓ navigate · enter select",
	})
	if noPeriod.Dialog == nil || !noPeriod.CutOff {
		t.Fatalf("missing period CutOff = %v dialog = %+v", noPeriod.CutOff, noPeriod.Dialog)
	}

	// A blank row earlier in the dialog does not prove the command ended:
	// the command paragraph runs right into the options.
	earlierBlank := ParseScreen([]string{
		rule,
		"Execute Shell Command",
		"",
		"Command Code needs to execute go test ./....",
		"❯ 1. Yes",
		"  2. No",
		"↑/↓ navigate · enter select",
	})
	if earlierBlank.Dialog == nil || !earlierBlank.CutOff {
		t.Fatalf("command before options CutOff = %v dialog = %+v", earlierBlank.CutOff, earlierBlank.Dialog)
	}
}

func TestParseScreenCreateBareNameIsUnknownPath(t *testing.T) {
	// Real Command Code dialog for /tmp/run.sh: getDisplayPath shortens an
	// outside path to its base name, so the prompt alone holds no folder.
	bare := ParseScreen(loadScreen(t, "dialog-create-bare.txt"))
	if bare.Dialog == nil || bare.Dialog.Title != "Do you want to create run.sh?" {
		t.Fatalf("bare Dialog = %+v", bare.Dialog)
	}
	if bare.ToolName != "Write" || bare.Path != "" || bare.CutOff {
		t.Errorf("bare write = tool %q path %q cut=%v, want Write with an unknown path", bare.ToolName, bare.Path, bare.CutOff)
	}

	// The real outside-workspace warning dialog names only "hosts" in the
	// question; the warning path is not the tool's target path field.
	outside := ParseScreen(loadScreen(t, "dialog-create-outside-warning.txt"))
	if outside.Dialog == nil || outside.Dialog.Title != "Do you want to create hosts?" {
		t.Fatalf("outside Dialog = %+v", outside.Dialog)
	}
	if outside.ToolName != "Write" || outside.Path != "" {
		t.Errorf("outside write = tool %q path %q, want Write with an unknown path", outside.ToolName, outside.Path)
	}

	// A relative path with a folder part is still a known path.
	known := ParseScreen([]string{
		strings.Repeat("─", 80),
		"Create File",
		"",
		"Do you want to create src/main.go?",
		"",
		"❯ 1. Yes",
		"  2. No",
		"↑/↓ navigate · enter select",
	})
	if known.ToolName != "Write" || known.Path != "src/main.go" {
		t.Errorf("known write = tool %q path %q, want Write src/main.go", known.ToolName, known.Path)
	}
}

func TestParseScreenQuestionAndReviewDialogs(t *testing.T) {
	q := ParseScreen(loadScreen(t, "dialog-question.txt")).Dialog
	if q == nil {
		t.Fatal("question Dialog = nil")
	}
	if q.Kind != "question" || q.Title != "Which color do you want to pick?" {
		t.Fatalf("question = %+v", q)
	}
	if len(q.Tabs) != 2 || q.Tabs[0].Label != "Color choice" || !q.Tabs[0].Active || q.Tabs[1].Label != "Review" || q.Tabs[1].Active {
		t.Errorf("question Tabs = %+v", q.Tabs)
	}
	if len(q.Options) != 3 {
		t.Fatalf("question Options = %+v, want 3", q.Options)
	}
	if q.Options[0].Key != "1" || q.Options[0].Label != "Red" || q.Options[0].Description != "Pick red." || !q.Options[0].Selected {
		t.Errorf("Options[0] = %+v", q.Options[0])
	}
	if q.Options[1].Key != "2" || q.Options[1].Label != "Blue" || q.Options[1].Description != "Pick blue." || q.Options[1].Selected {
		t.Errorf("Options[1] = %+v", q.Options[1])
	}
	if q.Options[2].Key != "3" || q.Options[2].Label != "Type something..." {
		t.Errorf("Options[2] = %+v", q.Options[2])
	}
	if key, ok := OptionKey(q); ok || key != "" {
		t.Errorf("OptionKey(question) = %q, %v, want false", key, ok)
	}

	rev := ParseScreen(loadScreen(t, "dialog-question-review.txt")).Dialog
	if rev == nil {
		t.Fatal("review Dialog = nil")
	}
	if rev.Kind != "question" || rev.Title != "Review your answers" {
		t.Fatalf("review = %+v", rev)
	}
	if len(rev.Tabs) != 2 || !rev.Tabs[0].Done || !rev.Tabs[1].Active {
		t.Errorf("review Tabs = %+v", rev.Tabs)
	}
	wantBody := []string{"Which color do you want to pick?", "→ Red"}
	if !reflect.DeepEqual(rev.Body, wantBody) {
		t.Errorf("review Body = %q, want %q", rev.Body, wantBody)
	}
	if len(rev.Options) != 2 || rev.Options[0].Label != "Submit" || !rev.Options[0].Selected || rev.Options[1].Label != "Cancel" {
		t.Errorf("review Options = %+v", rev.Options)
	}
}

func TestParseScreenTrustMultiSelectPlanAndEdges(t *testing.T) {
	rule := strings.Repeat("─", 80)

	// Folder trust dialog.
	trust := ParseScreen([]string{
		rule,
		"Do you trust the files in this folder?",
		"/work/project",
		"",
		"Command Code may read files in this folder.",
		"",
		"❯ 1. Yes, proceed",
		"  2. No, exit",
		"",
		"↑/↓ to navigate · enter to select · esc to exit",
	})
	if trust.Dialog == nil || trust.Dialog.Kind != "permission" || trust.Dialog.Title != "Do you trust the files in this folder?" {
		t.Fatalf("trust Dialog = %+v", trust.Dialog)
	}
	if key, ok := OptionKey(trust.Dialog); !ok || key != "1" {
		t.Errorf("OptionKey(trust) = %q, %v, want 1, true", key, ok)
	}

	// Multi-select question with checkboxes and keyless Submit row.
	multi := ParseScreen([]string{
		rule,
		"● Checks | ◯ Goal | ◯ Review",
		"",
		"Which checks should run?",
		"",
		"  1. [✔] Lint",
		"        Run golangci-lint.",
		"❯ 2. [ ] Tests",
		"        Run go test.",
		"  3. [ ] Type something...",
		"  Next",
		"",
		"Enter to select | Arrow keys to navigate | 1-9 quick select | n notes | c chat | Esc to cancel",
	})
	if multi.Dialog == nil || !multi.Dialog.Multi || len(multi.Dialog.Options) != 4 {
		t.Fatalf("multi Dialog = %+v", multi.Dialog)
	}
	if !multi.Dialog.Options[0].Checked || multi.Dialog.Options[0].Label != "Lint" || multi.Dialog.Options[0].Description != "Run golangci-lint." {
		t.Errorf("multi Options[0] = %+v", multi.Dialog.Options[0])
	}
	if !multi.Dialog.Options[1].Selected || multi.Dialog.Options[1].Checked || multi.Dialog.Options[1].Label != "Tests" {
		t.Errorf("multi Options[1] = %+v", multi.Dialog.Options[1])
	}
	if multi.Dialog.Options[3].Key != "" || multi.Dialog.Options[3].Label != "Next" {
		t.Errorf("multi Options[3] = %+v, want keyless Next", multi.Dialog.Options[3])
	}

	// AnswerKeySeqs moves from selected index 1 down to index 2 and presses Enter.
	seqs := AnswerKeySeqs(multi.Dialog, 2)
	if len(seqs) != 2 || string(seqs[0]) != keyDown || string(seqs[1]) != "\r" {
		t.Errorf("AnswerKeySeqs = %q", seqs)
	}

	// Exit plan mode dialog (no tabs, no Type something...).
	plan := ParseScreen([]string{
		rule,
		"Exit plan mode and begin implementation?",
		"",
		"❯ 1. Yes, auto-accept edits",
		"     Exit plan mode and implement with accept edits (no permission prompts)",
		"  2. Cancel",
		"     Stay in plan mode — run /plans to annotate or edit the plan anytime",
	})
	if plan.Dialog == nil || plan.Dialog.Kind != "question" || len(plan.Dialog.Options) != 2 {
		t.Fatalf("plan Dialog = %+v", plan.Dialog)
	}
	if key, ok := OptionKey(plan.Dialog); ok || key != "" {
		t.Errorf("OptionKey(plan) = %q, %v, want false", key, ok)
	}

	// Narrow screen (< 72 cols) working spinner + model header without effort.
	narrow := ParseScreen([]string{
		"# Command Code v1.100.3",
		"# models: deepseek-v4.1-flash-(latest) · taste-1",
		" ◇ Crafting…  42",
		strings.Repeat("─", 44),
		"❯ Ask your question...",
		strings.Repeat("─", 44),
		"  ? for shortcuts · taste on",
	})
	if !narrow.Working || narrow.Status != "◇ Crafting…" || narrow.Model != "deepseek-v4.1-flash-(latest)" || narrow.Effort != "" {
		t.Errorf("narrow = %+v", narrow)
	}

	// Interactive /model picker must not parse as an ask dialog.
	picker := ParseScreen([]string{
		rule,
		"Select model",
		"❯ 1. deepseek-v4.1-flash",
		"  2. claude-sonnet-4-5",
		"",
		"type to search · ↑/↓ navigate · enter select",
	})
	if picker.Dialog != nil {
		t.Errorf("picker Dialog = %+v, want nil", picker.Dialog)
	}
}

func TestParseScreenShellCommandRowsAfterBlankAndUnknownText(t *testing.T) {
	rule := strings.Repeat("─", 80)
	// A blank row inside the command must not end the ask: the command lines
	// before and after the blank row are both read up to the known footer.
	lines := []string{
		rule,
		"Execute Shell Command",
		"Command Code needs to execute git add .",
		"",
		"git push origin main.",
		"",
		"Press [ctrl+e] to explain this command",
		"",
		"❯ 1. Yes",
		"  2. No, or tell Command Code what to do instead…",
		"↑/↓ navigate · enter select",
	}
	s := ParseScreen(lines)
	if s.Dialog == nil {
		t.Fatal("Dialog = nil")
	}
	want := "git add .\ngit push origin main"
	if s.Command != want || s.CutOff {
		t.Fatalf("command = %q cut=%v, want %q", s.Command, s.CutOff, want)
	}
	if !strings.Contains(s.Dialog.Title, "git push origin main") {
		t.Fatalf("title = %q, want both command lines", s.Dialog.Title)
	}

	// Unknown text between the known footer and the options leaves the command
	// end unknown, so the ask is cut off and heavy.
	unknown := []string{
		rule,
		"Execute Shell Command",
		"Command Code needs to execute git add .",
		"",
		"Press [ctrl+e] to explain this command",
		"",
		"git push origin main",
		"",
		"❯ 1. Yes",
		"  2. No, or tell Command Code what to do instead…",
		"↑/↓ navigate · enter select",
	}
	u := ParseScreen(unknown)
	if u.Dialog == nil {
		t.Fatal("unknown Dialog = nil")
	}
	if !u.CutOff {
		t.Fatalf("unknown text before options = command %q cut=%v, want cut off", u.Command, u.CutOff)
	}
}

func TestParseScreenMakeThisEditDialogs(t *testing.T) {
	rule := strings.Repeat("─", 80)
	// "Do you want to make this edit to <path>?" with the Edit File heading.
	makeEdit := []string{
		rule,
		"Edit File src/main.go",
		"",
		"Do you want to make this edit to src/main.go?",
		"",
		"❯ 1. Yes",
		"  2. No, or tell Command Code what to do instead…",
		"↑/↓ navigate · enter select",
	}
	s := ParseScreen(makeEdit)
	if s.Dialog == nil {
		t.Fatal("Dialog = nil")
	}
	if s.ToolName != "Edit" || s.Path != "src/main.go" || s.CutOff {
		t.Fatalf("edit = tool %q path %q cut=%v, want Edit src/main.go", s.ToolName, s.Path, s.CutOff)
	}

	// The heading itself carries the path when the question is generic.
	heading := []string{
		rule,
		"Edit File src/other.go",
		"",
		"Do you want to proceed?",
		"",
		"❯ 1. Yes",
		"  2. No, or tell Command Code what to do instead…",
		"↑/↓ navigate · enter select",
	}
	h := ParseScreen(heading)
	if h.Dialog == nil {
		t.Fatal("heading Dialog = nil")
	}
	if h.ToolName != "Edit" || h.Path != "src/other.go" || h.CutOff {
		t.Fatalf("heading edit = tool %q path %q cut=%v, want Edit src/other.go", h.ToolName, h.Path, h.CutOff)
	}

	// A bare name in the edit dialog is not a known path.
	bare := []string{
		rule,
		"Edit File notes.txt",
		"",
		"Do you want to make this edit to notes.txt?",
		"",
		"❯ 1. Yes",
		"  2. No, or tell Command Code what to do instead…",
		"↑/↓ navigate · enter select",
	}
	b := ParseScreen(bare)
	if b.ToolName != "Edit" || b.Path != "" || b.CutOff {
		t.Fatalf("bare edit = tool %q path %q cut=%v, want Edit unknown path", b.ToolName, b.Path, b.CutOff)
	}
}
