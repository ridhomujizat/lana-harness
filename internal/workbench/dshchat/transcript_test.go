package dshchat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

func fixturePath(t *testing.T, name string) string {
	t.Helper()
	return filepath.Join("testdata", name)
}

func TestTranscriptReadsJournal(t *testing.T) {
	tr := Open(fixturePath(t, "journal.jsonl"), "/fallback")
	items, metaChanged, err := tr.Poll()
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if !metaChanged {
		t.Fatal("metaChanged = false, want true for the session header and usage")
	}
	if len(items) != 6 {
		t.Fatalf("items = %d, want 6: %+v", len(items), items)
	}

	wantKinds := []string{"user", "thinking", "assistant", "tool", "assistant", "turn_end"}
	for i, want := range wantKinds {
		if items[i].Kind != want {
			t.Errorf("items[%d].Kind = %q, want %q", i, items[i].Kind, want)
		}
	}
	if items[0].Text != "fix the import" {
		t.Errorf("user text = %q", items[0].Text)
	}
	if items[1].Text != "Checking the importer." || items[1].Model != "deepseek-v4-flash" {
		t.Errorf("thinking = %+v", items[1])
	}
	if items[2].Text != "Let me run the tests." || items[2].Model != "deepseek-v4-flash" {
		t.Errorf("assistant = %+v", items[2])
	}
	if items[1].ID == items[2].ID {
		t.Errorf("thinking and assistant sharing an ACP message id kept the same item id %q", items[1].ID)
	}
	tool := items[3]
	if tool.Name != "bash" || tool.Status != "done" || tool.ToolUseID != "call_1" {
		t.Errorf("tool = %+v", tool)
	}
	if tool.Summary == nil || tool.Summary.Verb != "bash" || tool.Summary.Target != "go test ./importer/..." {
		t.Errorf("tool summary = %+v", tool.Summary)
	}
	if tool.Result == nil || tool.Result.Text != "ok\nPASS" || tool.Result.Lines != 2 || tool.Result.IsError {
		t.Errorf("tool result = %+v", tool.Result)
	}
	if items[4].Text != "All tests pass." {
		t.Errorf("second assistant = %+v", items[4])
	}
	if items[5].State != "end_turn" {
		t.Errorf("turn_end = %+v", items[5])
	}

	meta := tr.Meta()
	if meta.Model != "deepseek-v4-flash" {
		t.Errorf("meta.Model = %q", meta.Model)
	}
	if meta.Context.Used != 8450 || meta.Context.Window != 1000000 {
		t.Errorf("meta.Context = %+v", meta.Context)
	}
	if meta.UnknownLines != 0 {
		t.Errorf("meta.UnknownLines = %d, want 0", meta.UnknownLines)
	}

	sess := tr.Session()
	if sess.ID != "11111111-2222-3333-4444-555555555555" || sess.Cwd != "/work/repo" || sess.Model != "deepseek-v4-flash" {
		t.Errorf("Session = %+v", sess)
	}
	if sess.At.IsZero() || !sess.Started {
		t.Errorf("Session.At = %v, Started = %v", sess.At, sess.Started)
	}

	asks := tr.Asks()
	if len(asks) != 1 {
		t.Fatalf("Asks = %d, want 1", len(asks))
	}
	a := asks[0]
	if a.AskID != "ask_1" || a.Kind != "permission" || a.Title != "bash" || a.Body != "go run ./cmd" {
		t.Errorf("ask = %+v", a)
	}
	if len(a.Options) != 2 || a.Options[0].Key != "1" || a.Options[0].OptionID != "allow-once" || a.Options[1].Label != "Reject" {
		t.Errorf("ask options = %+v", a.Options)
	}
	if !a.Answered || a.Answer.OptionID != "allow-once" || a.Answer.Key != "1" || a.Answer.Label != "Allow once" {
		t.Errorf("answer = %+v (answered %v)", a.Answer, a.Answered)
	}
	if _, open := tr.OpenAsk(); open {
		t.Error("OpenAsk = true, want none open")
	}

	snap, truncated := tr.Snapshot(3)
	if truncated != true || len(snap) != 3 || snap[2].Kind != "turn_end" {
		t.Errorf("Snapshot(3) = %v, %v", snap, truncated)
	}
	before, more := tr.Before(snap[0].ID, 10)
	if len(before) != 3 || more {
		t.Errorf("Before = %d items, more=%v, want 3, false", len(before), more)
	}
	if _, _, ok := tr.ImageBytes("anything"); ok {
		t.Error("ImageBytes reported an image for a dsh journal")
	}
}

func TestTranscriptIncrementalAppendAndPartial(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	tr := Open(path, "/w")
	if _, _, err := tr.Poll(); err != nil {
		t.Fatalf("missing journal Poll: %v", err)
	}

	write := func(s string) {
		t.Helper()
		f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString(s); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}

	write(`{"type":"session","session_id":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee","cwd":"/w","model":"m","at":"2026-12-29T10:00:00Z"}` + "\n")
	write(`{"type":"user","id":"u1","text":"hi","at":"2026-12-29T10:00:01Z"}` + "\n")
	items, metaChanged, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	if !metaChanged || len(items) != 1 || items[0].Kind != "user" {
		t.Fatalf("first Poll: meta=%v items=%+v", metaChanged, items)
	}

	// A partial last line stays unread until its newline arrives.
	write(`{"type":"assistant","id":"m1","text":"part`)
	if items, metaChanged, err = tr.Poll(); err != nil || len(items) != 0 || metaChanged {
		t.Fatalf("partial Poll: items=%+v meta=%v err=%v", items, metaChanged, err)
	}
	write(`ial"}` + "\n")
	items, _, err = tr.Poll()
	if err != nil || len(items) != 1 || items[0].Kind != "assistant" || items[0].Text != "partial" {
		t.Fatalf("completed Poll: items=%+v err=%v", items, err)
	}

	write(`{"type":"tool_call","id":"c1","name":"bash","input":{"command":"ls"},"at":"2026-12-29T10:00:02Z"}` + "\n")
	items, _, err = tr.Poll()
	if err != nil || len(items) != 1 || items[0].Status != "running" {
		t.Fatalf("tool_call Poll: items=%+v err=%v", items, err)
	}
	write(`{"type":"tool_result","id":"c1","status":"failed","text":"boom","at":"2026-12-29T10:00:03Z"}` + "\n")
	items, _, err = tr.Poll()
	if err != nil || len(items) != 1 || items[0].Status != "error" || items[0].Result == nil || !items[0].Result.IsError || items[0].Result.Text != "boom" {
		t.Fatalf("tool_result Poll: items=%+v err=%v", items, err)
	}
}

func TestTranscriptAskOpenThenAnswered(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	tr := Open(path, "/w")
	writeFile := func(s string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(`{"type":"ask","ask_id":"ask_1","kind":"permission","title":"bash","body":"ls","options":[{"key":"1","option_id":"allow-once","label":"Allow once"},{"key":"2","option_id":"reject-once","label":"Reject"}],"at":"2026-12-29T10:00:00Z"}` + "\n")
	if _, _, err := tr.Poll(); err != nil {
		t.Fatal(err)
	}
	open, ok := tr.OpenAsk()
	if !ok || open.AskID != "ask_1" {
		t.Fatalf("OpenAsk = %+v, %v", open, ok)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"type":"answer","ask_id":"ask_1","option":"reject-once","key":"2","label":"Reject","at":"2026-12-29T10:00:01Z"}` + "\n")
	_ = f.Close()
	if _, _, err := tr.Poll(); err != nil {
		t.Fatal(err)
	}
	if _, ok := tr.OpenAsk(); ok {
		t.Fatal("OpenAsk = true after the answer")
	}
	asks := tr.Asks()
	if len(asks) != 1 || !asks[0].Answered || asks[0].Answer.OptionID != "reject-once" || asks[0].Answer.Key != "2" {
		t.Fatalf("asks = %+v", asks)
	}
}

func TestTranscriptReplacedFileResets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	tr := Open(path, "/w")
	body, err := os.ReadFile(fixturePath(t, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	if items, _, err := tr.Poll(); err != nil || len(items) != 6 {
		t.Fatalf("first Poll: %d items, err=%v", len(items), err)
	}

	// Replacing the file with a new one resets the reader and returns its
	// items again, without duplicating the old ones.
	replacement := filepath.Join(t.TempDir(), "new.jsonl")
	if err := os.WriteFile(replacement, []byte(`{"type":"session","session_id":"bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb","cwd":"/w","model":"m2","at":"2026-12-29T11:00:00Z"}`+"\n"+`{"type":"user","id":"u2","text":"fresh","at":"2026-12-29T11:00:01Z"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	items, metaChanged, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	if !metaChanged || len(items) != 1 || items[0].Text != "fresh" {
		t.Fatalf("replaced Poll: items=%+v meta=%v", items, metaChanged)
	}
	if got, _ := tr.Snapshot(0); len(got) != 1 {
		t.Fatalf("Snapshot after replace = %d items, want 1", len(got))
	}
	if sess := tr.Session(); sess.ID != "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb" || sess.Model != "m2" {
		t.Fatalf("Session after replace = %+v", sess)
	}
	if len(tr.Asks()) != 0 {
		t.Fatalf("Asks after replace = %+v, want empty", tr.Asks())
	}
}

func TestTranscriptUnknownAndMalformedLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	content := strings.Join([]string{
		`not json`,
		`{"type":"mystery","at":"2026-12-29T10:00:00Z"}`,
		`{"type":"answer","ask_id":"missing","option":"x"}`,
		`{"type":"tool_result","id":"missing","status":"completed","text":"x"}`,
		`{"type":"turn_end","id":"t1","error":"boom"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	tr := Open(path, "/w")
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Kind != "turn_end" || items[0].State != "error" || items[0].Text != "boom" {
		t.Fatalf("items = %+v", items)
	}
	if got := tr.Meta().UnknownLines; got != 4 {
		t.Fatalf("UnknownLines = %d, want 4", got)
	}
}

func TestJournalWriteModeAndReadSession(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "dir", "journal.jsonl")
	j, err := OpenJournal(path)
	if err != nil {
		t.Fatalf("OpenJournal: %v", err)
	}
	at := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC).Format(time.RFC3339Nano)
	if err := j.Write(Record{
		Type: RecordSession, SessionID: "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
		Cwd: "/work", Model: "deepseek-v4-flash", At: at,
	}); err != nil {
		t.Fatal(err)
	}
	if err := j.Write(Record{Type: RecordAsk, AskID: "ask_1", Kind: "permission", Title: "bash", At: at,
		Options: []AskOption{{Key: "1", OptionID: "allow-once", Label: "Allow once"}, {Key: "2", OptionID: "reject-once", Label: "Reject"}}}); err != nil {
		t.Fatal(err)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("journal mode = %o, want 600", perm)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 {
		t.Fatalf("journal lines = %d, want 2", len(lines))
	}
	var rec Record
	if err := json.Unmarshal([]byte(lines[1]), &rec); err != nil || rec.Type != RecordAsk || len(rec.Options) != 2 {
		t.Fatalf("second line = %q (%v)", lines[1], err)
	}

	info2, ok := ReadSession(path)
	if !ok {
		t.Fatal("ReadSession = false")
	}
	if info2.ID != "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee" || info2.Cwd != "/work" || info2.Model != "deepseek-v4-flash" || !info2.At.Equal(time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("ReadSession = %+v", info2)
	}
	if _, ok := ReadSession(filepath.Join(t.TempDir(), "missing.jsonl")); ok {
		t.Fatal("ReadSession found a missing journal")
	}
	if !ValidID("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee") {
		t.Error("ValidID rejected a UUID")
	}
	for _, bad := range []string{"", "not-a-uuid", "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee; rm"} {
		if ValidID(bad) {
			t.Errorf("ValidID(%q) = true", bad)
		}
	}
}

func TestParseScreen(t *testing.T) {
	cases := []struct {
		name  string
		lines []string
		check func(*testing.T, Screen)
	}{
		{
			name:  "idle empty",
			lines: []string{"you> hello", "assistant> hi", "[dsh] > "},
			check: func(t *testing.T, s Screen) {
				if !s.Idle || !s.InputEmpty || s.Input != "" || s.Working || s.Exited || s.Dialog != nil {
					t.Fatalf("screen = %+v", s)
				}
			},
		},
		{
			name:  "idle with typed input",
			lines: []string{"[dsh] > fix the importer"},
			check: func(t *testing.T, s Screen) {
				if !s.Idle || s.InputEmpty || s.Input != "fix the importer" {
					t.Fatalf("screen = %+v", s)
				}
			},
		},
		{
			name:  "working",
			lines: []string{"you> go", "[dsh] working"},
			check: func(t *testing.T, s Screen) {
				if !s.Working || s.Status != "working" || s.Dialog != nil {
					t.Fatalf("screen = %+v", s)
				}
			},
		},
		{
			name:  "exited",
			lines: []string{"assistant> bye", "[dsh] exited 0"},
			check: func(t *testing.T, s Screen) {
				if !s.Exited || s.Status != "0" {
					t.Fatalf("screen = %+v", s)
				}
			},
		},
		{
			name: "permission",
			lines: []string{
				"you> run it",
				"Permission requested: bash",
				"  input: go run ./cmd",
				"  1. Allow once",
				"  2. Reject",
				"[dsh] permission wait",
			},
			check: func(t *testing.T, s Screen) {
				if s.Dialog == nil {
					t.Fatal("Dialog = nil, want a permission dialog")
				}
				d := s.Dialog
				if d.Kind != "permission" || d.Title != "bash" {
					t.Fatalf("dialog = %+v", d)
				}
				if len(d.Body) != 1 || d.Body[0] != "go run ./cmd" {
					t.Fatalf("body = %v", d.Body)
				}
				want := []claudechat.DialogOption{
					{Key: "1", Label: "Allow once", Selected: true},
					{Key: "2", Label: "Reject"},
				}
				if len(d.Options) != len(want) {
					t.Fatalf("options = %+v", d.Options)
				}
				for i := range want {
					if d.Options[i] != want[i] {
						t.Fatalf("options[%d] = %+v, want %+v", i, d.Options[i], want[i])
					}
				}
				if key, ok := ThisOnce(d); !ok || key != "1" {
					t.Fatalf("ThisOnce = %q, %v", key, ok)
				}
			},
		},
		{
			name: "answered block is not a dialog",
			lines: []string{
				"Permission requested: bash",
				"  1. Allow once",
				"  2. Reject",
				"Answered: Allow once",
				"[dsh] > ",
			},
			check: func(t *testing.T, s Screen) {
				if !s.Idle || s.Dialog != nil {
					t.Fatalf("screen = %+v", s)
				}
			},
		},
		{
			name: "permission multiline input",
			lines: []string{
				"you> run it",
				"Permission requested: bash",
				"  input: go test ./... ⏎ rm -rf ../other-repo",
				"  1. Allow once",
				"  2. Reject",
				"[dsh] permission wait",
			},
			check: func(t *testing.T, s Screen) {
				if s.Dialog == nil {
					t.Fatal("Dialog = nil, want a permission dialog")
				}
				want := "go test ./...\nrm -rf ../other-repo"
				if s.Dialog.Body[0] != want {
					t.Fatalf("body = %q, want %q", s.Dialog.Body[0], want)
				}
				if s.Command != want || s.CutOff {
					t.Fatalf("command = %q cut=%v, want %q", s.Command, s.CutOff, want)
				}
			},
		},
		{
			name: "permission cut off input",
			lines: []string{
				"Permission requested: bash",
				"  input: go test ./... ⏎ rm -rf …",
				"  1. Allow once",
				"  2. Reject",
				"[dsh] permission wait",
			},
			check: func(t *testing.T, s Screen) {
				if !s.CutOff {
					t.Fatalf("cut command = %q cut=%v, want cut off", s.Command, s.CutOff)
				}
			},
		},
		{
			name: "permission input lines after a blank row",
			lines: []string{
				"Permission requested: bash",
				"  input: git add .",
				"",
				"  input: git push origin main",
				"  1. Allow once",
				"  2. Reject",
				"[dsh] permission wait",
			},
			check: func(t *testing.T, s Screen) {
				if s.Dialog == nil {
					t.Fatal("Dialog = nil, want a permission dialog")
				}
				want := "git add .\ngit push origin main"
				if s.Command != want {
					t.Fatalf("command = %q, want %q", s.Command, want)
				}
				if len(s.Dialog.Options) != 2 {
					t.Fatalf("options = %+v, want 2", s.Dialog.Options)
				}
			},
		},
		{
			name: "permission unknown text before options",
			lines: []string{
				"Permission requested: bash",
				"  input: go test ./...",
				"git push origin main",
				"  1. Allow once",
				"  2. Reject",
				"[dsh] permission wait",
			},
			check: func(t *testing.T, s Screen) {
				if s.Dialog == nil {
					t.Fatal("Dialog = nil, want a permission dialog")
				}
				if !s.CutOff {
					t.Fatalf("unknown text before options cut=%v command=%q, want cut off", s.CutOff, s.Command)
				}
			},
		},
		{
			name:  "no status line",
			lines: []string{"you> hello", "assistant> hi"},
			check: func(t *testing.T, s Screen) {
				if s.Idle || s.Working || s.Exited || s.Dialog != nil {
					t.Fatalf("screen = %+v, want zero value", s)
				}
			},
		},
		{
			name:  "empty",
			lines: nil,
			check: func(t *testing.T, s Screen) {
				if s.Idle || s.Working || s.Exited || s.Dialog != nil {
					t.Fatalf("screen = %+v", s)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.check(t, ParseScreen(tc.lines))
		})
	}
}

func TestThisOnceNeverAlways(t *testing.T) {
	always := &claudechat.Dialog{Kind: "permission", Options: []claudechat.DialogOption{
		{Key: "1", Label: "Yes, and always allow"},
		{Key: "2", Label: "Yes, switch to auto mode"},
		{Key: "3", Label: "No, cancel"},
	}}
	if key, ok := ThisOnce(always); ok {
		t.Fatalf("ThisOnce = %q, true; want no option", key)
	}
	rejectOnly := &claudechat.Dialog{Kind: "permission", Options: []claudechat.DialogOption{{Key: "1", Label: "Reject"}}}
	if key, ok := ThisOnce(rejectOnly); ok {
		t.Fatalf("ThisOnce = %q, true; want no option", key)
	}
	question := &claudechat.Dialog{Kind: "question", Options: []claudechat.DialogOption{{Key: "1", Label: "Allow once"}}}
	if key, ok := ThisOnce(question); ok {
		t.Fatalf("ThisOnce = %q, true; want no option for a question", key)
	}
	if key, ok := ThisOnce(nil); ok {
		t.Fatalf("ThisOnce(nil) = %q, true", key)
	}
}
