package ompchat

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

func loadScreen(t *testing.T, name string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "screens", name))
	if err != nil {
		t.Fatal(err)
	}
	text := strings.TrimSuffix(string(b), "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func TestParseScreenIdle(t *testing.T) {
	s := ParseScreen(loadScreen(t, "idle-start.txt"))
	if !s.Idle || s.Working || s.Dialog != nil {
		t.Fatalf("idle screen = %+v", s)
	}
	if !s.InputEmpty || s.Input != "" {
		t.Fatalf("input = %q empty=%v, want empty", s.Input, s.InputEmpty)
	}
	if s.Model != "DeepSeek V4.1 Flash Uncensored" {
		t.Fatalf("model = %q", s.Model)
	}

	typed := ParseScreen(loadScreen(t, "idle-typed.txt"))
	if !typed.Idle || typed.InputEmpty || typed.Input != "hello draft" {
		t.Fatalf("typed screen = %+v", typed)
	}

	done := ParseScreen(loadScreen(t, "approval-done.txt"))
	if !done.Idle || done.Working || done.Dialog != nil || !done.InputEmpty || done.Status != "" {
		t.Fatalf("done screen = %+v", done)
	}
	if done.Model != "DeepSeek V4.1 Flash Uncensored" {
		t.Fatalf("done model = %q", done.Model)
	}

	tools := ParseScreen(loadScreen(t, "tools-done.txt"))
	if !tools.Idle || tools.Dialog != nil {
		t.Fatalf("tools done screen = %+v", tools)
	}
}

func TestParseScreenWorking(t *testing.T) {
	s := ParseScreen(loadScreen(t, "working.txt"))
	if !s.Working || s.Idle || s.Dialog != nil {
		t.Fatalf("working screen = %+v", s)
	}
	if s.Status != "Working…" {
		t.Fatalf("status = %q, want Working…", s.Status)
	}
	if s.Model != "DeepSeek V4.1 Flash Uncensored" || !s.InputEmpty {
		t.Fatalf("working screen model=%q inputEmpty=%v", s.Model, s.InputEmpty)
	}

	running := ParseScreen(loadScreen(t, "approval-after-enter.txt"))
	if !running.Working || running.Dialog != nil {
		t.Fatalf("tool running screen = %+v", running)
	}
	if running.Status != "Writing and reading approval note" {
		t.Fatalf("tool running status = %q", running.Status)
	}
}

func TestParseScreenApproval(t *testing.T) {
	for _, name := range []string{"approval.txt", "approval-80.txt"} {
		t.Run(name, func(t *testing.T) {
			s := ParseScreen(loadScreen(t, name))
			if !s.Working || s.Idle {
				t.Fatalf("screen working=%v idle=%v, want working", s.Working, s.Idle)
			}
			if s.Status != "Writing and reading approval note" {
				t.Fatalf("status = %q", s.Status)
			}
			d := s.Dialog
			if d == nil {
				t.Fatal("dialog = nil, want permission dialog")
			}
			if d.Kind != "permission" || d.Title != "Allow tool: bash" {
				t.Fatalf("dialog kind=%q title=%q", d.Kind, d.Title)
			}
			if len(d.Lines) != 1 || d.Lines[0] != "Command: echo approved-ok > approval-note.txt && cat approval-note.txt" {
				t.Fatalf("dialog lines = %+v", d.Lines)
			}
			want := []claudechat.DialogOption{
				{Key: "1", Label: "Approve", Selected: true},
				{Key: "2", Label: "Approve bash for this session"},
				{Key: "3", Label: "Deny"},
			}
			if len(d.Options) != len(want) {
				t.Fatalf("options = %+v", d.Options)
			}
			for i := range want {
				if d.Options[i] != want[i] {
					t.Errorf("option[%d] = %+v, want %+v", i, d.Options[i], want[i])
				}
			}
			if key, ok := ThisOnceOption(d); !ok || key != "1" {
				t.Fatalf("ThisOnceOption = %q %v, want 1 true", key, ok)
			}
			if !s.InputEmpty {
				t.Fatalf("input = %q, want empty", s.Input)
			}
		})
	}
}

func TestParseScreenQuestion(t *testing.T) {
	cases := []struct {
		name       string
		wantStatus string
	}{
		{"question.txt", "Asking user to choose a color"},
		{"question-80.txt", "Asking color choice"},
		{"question-down.txt", "Asking user to choose a color"},
	}
	for _, tc := range cases {
		name := tc.name
		t.Run(name, func(t *testing.T) {
			s := ParseScreen(loadScreen(t, name))
			if s.Working || s.Idle {
				t.Fatalf("screen working=%v idle=%v, want neither", s.Working, s.Idle)
			}
			if s.Status != tc.wantStatus {
				t.Fatalf("status = %q, want %q", s.Status, tc.wantStatus)
			}
			d := s.Dialog
			if d == nil {
				t.Fatal("dialog = nil, want question dialog")
			}
			if d.Kind != "question" || d.Title != "Which color do you choose?" {
				t.Fatalf("dialog kind=%q title=%q", d.Kind, d.Title)
			}
			wantLabels := []string{"Red", "Green", "Blue", "Other: type your own"}
			if len(d.Options) != len(wantLabels) {
				t.Fatalf("options = %+v", d.Options)
			}
			selected := 1
			if name == "question.txt" || name == "question-80.txt" {
				selected = 0
			}
			for i, want := range wantLabels {
				got := d.Options[i]
				if got.Label != want || got.Key != string(rune('1'+i)) {
					t.Errorf("option[%d] = %+v, want label %q key %q", i, got, want, string(rune('1'+i)))
				}
				if got.Selected != (i == selected) {
					t.Errorf("option[%d] selected=%v, want %v", i, got.Selected, i == selected)
				}
			}
			if _, ok := ThisOnceOption(d); ok {
				t.Fatal("ThisOnceOption on question = true, want false")
			}
		})
	}
}

func TestParseScreenAnsweredQuestionIsNotDialog(t *testing.T) {
	answered := ParseScreen(loadScreen(t, "question-answered.txt"))
	if answered.Dialog != nil {
		t.Fatalf("answered ask parsed as dialog: %+v", answered.Dialog)
	}
	if !answered.Working || answered.Idle {
		t.Fatalf("answered screen working=%v idle=%v, want working", answered.Working, answered.Idle)
	}
	if answered.Status != "Asking user to choose a color" {
		t.Fatalf("answered status = %q", answered.Status)
	}

	done := ParseScreen(loadScreen(t, "question-done.txt"))
	if done.Dialog != nil || !done.Idle || done.Working {
		t.Fatalf("question done screen = %+v", done)
	}
	if done.Model != "DeepSeek V4.1 Flash Uncensored" {
		t.Fatalf("done model = %q", done.Model)
	}
}

func TestThisOnceOption(t *testing.T) {
	if _, ok := ThisOnceOption(nil); ok {
		t.Fatal("nil dialog = true")
	}
	d := &claudechat.Dialog{
		Kind: "permission",
		Options: []claudechat.DialogOption{
			{Key: "1", Label: "Approve bash for this session", Selected: true},
			{Key: "2", Label: "Always allow bash"},
			{Key: "3", Label: "Deny"},
		},
	}
	if key, ok := ThisOnceOption(d); ok {
		t.Fatalf("session-scoped dialog = %q true, want false", key)
	}
	d.Options = append(d.Options[:1], append([]claudechat.DialogOption{{Key: "4", Label: "Approve Once"}}, d.Options[1:]...)...)
	if key, ok := ThisOnceOption(d); !ok || key != "4" {
		t.Fatalf("Approve Once = %q %v, want 4 true", key, ok)
	}
}

func TestAnswerKeySeqs(t *testing.T) {
	if got := AnswerKeySeqs(nil, 0); got != nil {
		t.Fatalf("nil dialog keys = %q", got)
	}
	approval := ParseScreen(loadScreen(t, "approval.txt")).Dialog
	down := ParseScreen(loadScreen(t, "question-down.txt")).Dialog
	cases := []struct {
		name   string
		d      *claudechat.Dialog
		target int
		want   [][]byte
	}{
		{"selected", approval, 0, [][]byte{[]byte(keyEnter)}},
		{"down once", approval, 1, [][]byte{[]byte(keyDown), []byte(keyEnter)}},
		{"down twice", approval, 2, [][]byte{[]byte(keyDown), []byte(keyDown), []byte(keyEnter)}},
		{"clamp high", approval, 99, [][]byte{[]byte(keyDown), []byte(keyDown), []byte(keyEnter)}},
		{"clamp low", approval, -5, [][]byte{[]byte(keyEnter)}},
		{"up from second", down, 0, [][]byte{[]byte(keyUp), []byte(keyEnter)}},
		{"down from second", down, 2, [][]byte{[]byte(keyDown), []byte(keyEnter)}},
		{"other row", down, 3, [][]byte{[]byte(keyDown), []byte(keyDown), []byte(keyEnter)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := AnswerKeySeqs(tc.d, tc.target)
			if len(got) != len(tc.want) {
				t.Fatalf("keys = %q, want %q", got, tc.want)
			}
			for i := range got {
				if string(got[i]) != string(tc.want[i]) {
					t.Fatalf("key[%d] = %q, want %q", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestParseScreenEmpty(t *testing.T) {
	s := ParseScreen(nil)
	if s.Working || s.Idle || s.Dialog != nil || s.Model != "" {
		t.Fatalf("empty screen = %+v", s)
	}
}
