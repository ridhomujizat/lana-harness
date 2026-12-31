package codexchat

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

// pollFixture opens a rollout fixture and returns the reader and its first poll.
func pollFixture(t *testing.T, name string) (*Transcript, []claudechat.Item) {
	t.Helper()
	tr := Open(filepath.Join("testdata", "rollouts", name), "")
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatalf("poll %s: %v", name, err)
	}
	return tr, items
}

func firstOfKind(items []claudechat.Item, kind string) (claudechat.Item, bool) {
	for _, it := range items {
		if it.Kind == kind {
			return it, true
		}
	}
	return claudechat.Item{}, false
}

func itemsOfKind(items []claudechat.Item, kind string) []claudechat.Item {
	var out []claudechat.Item
	for _, it := range items {
		if it.Kind == kind {
			out = append(out, it)
		}
	}
	return out
}

// toolByTarget finds a tool item whose summary target contains sub.
func toolByTarget(items []claudechat.Item, sub string) (claudechat.Item, bool) {
	for _, it := range items {
		if it.Kind == "tool" && it.Summary != nil && strings.Contains(it.Summary.Target, sub) {
			return it, true
		}
	}
	return claudechat.Item{}, false
}

func idsOf(items []claudechat.Item) []string {
	ids := make([]string, len(items))
	for i, it := range items {
		ids[i] = it.ID
	}
	return ids
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// assertHiddenAbsent checks that harness-only lines never became chat items.
func assertHiddenAbsent(t *testing.T, items []claudechat.Item) {
	t.Helper()
	for _, it := range items {
		if strings.Contains(it.Text, "environment_context") {
			t.Errorf("item %s leaked the environment context", it.ID)
		}
		if strings.Contains(it.Text, "developer instructions trimmed") {
			t.Errorf("item %s leaked a developer message", it.ID)
		}
	}
}

func TestRolloutToolsEdit(t *testing.T) {
	tr, items := pollFixture(t, "tools-edit.jsonl")

	user, ok := firstOfKind(items, "user")
	if !ok {
		t.Fatal("no user item")
	}
	if !strings.HasPrefix(user.Text, "Create notes.md with a heading 'Notes'") {
		t.Errorf("user text = %q", user.Text)
	}
	if user.At == "" {
		t.Error("user item has no timestamp")
	}

	commentary, ok := firstOfKind(items, "commentary")
	if !ok {
		t.Fatal("no commentary item")
	}
	if !strings.Contains(commentary.Text, "caveman") {
		t.Errorf("commentary text = %q", commentary.Text)
	}

	assistant, ok := firstOfKind(items, "assistant")
	if !ok {
		t.Fatal("no assistant item")
	}
	if !strings.HasPrefix(assistant.Text, "Created [notes.md]") {
		t.Errorf("assistant text = %q", assistant.Text)
	}

	tools := itemsOfKind(items, "tool")
	if len(tools) != 2 {
		t.Fatalf("tools = %d, want 2", len(tools))
	}

	first, ok := toolByTarget(items, "ls -ld notes.md")
	if !ok {
		t.Fatal("the multi-command exec call is missing")
	}
	if first.Name != "exec" || first.Summary.Verb != "Bash" {
		t.Errorf("first tool = %q verb = %q", first.Name, first.Summary.Verb)
	}
	if !strings.Contains(first.Summary.Target, "caveman/SKILL.md") {
		t.Errorf("first target = %q, want both commands", first.Summary.Target)
	}
	if first.Status != "done" || first.Result == nil {
		t.Fatalf("first tool status = %q result = %+v", first.Status, first.Result)
	}
	if !strings.HasPrefix(first.Result.Text, "Script completed") {
		t.Errorf("first result = %q", first.Result.Text)
	}

	second, ok := toolByTarget(items, "printf")
	if !ok {
		t.Fatal("the notes.md exec call is missing")
	}
	if !strings.Contains(second.Summary.Target, "notes.md") {
		t.Errorf("second target = %q", second.Summary.Target)
	}
	if second.Status != "done" || second.Result == nil || !strings.Contains(second.Result.Text, "notes.md") {
		t.Errorf("second tool status = %q result = %+v", second.Status, second.Result)
	}

	end, ok := firstOfKind(items, "turn_end")
	if !ok {
		t.Fatal("no turn_end item")
	}
	if end.State != "completed" {
		t.Errorf("turn_end state = %q, want completed", end.State)
	}

	ctx := tr.Meta().Context
	if ctx.Used != 20290 || ctx.Input != 134 || ctx.CacheRead != 20096 || ctx.Output != 60 || ctx.Window != 258400 {
		t.Errorf("context = %+v", ctx)
	}

	session := tr.Session()
	if session.ID != "01a27528-3c40-7690-b179-e996ec4cbdbb" {
		t.Errorf("session id = %q", session.ID)
	}
	if session.CLIVersion != "0.172.0" {
		t.Errorf("cli version = %q", session.CLIVersion)
	}
	if session.Model != "gpt-6.2-astra" {
		t.Errorf("session model = %q", session.Model)
	}
	if session.CWD == "" {
		t.Error("session cwd is empty")
	}

	limits := tr.Limits()
	if limits.Primary == nil || limits.Primary.UsedPercent != 6.0 || limits.Primary.WindowMinutes != 300 || limits.Primary.ResetsAt == 0 {
		t.Errorf("primary limit = %+v", limits.Primary)
	}
	if limits.Secondary == nil || limits.Secondary.UsedPercent != 1.0 || limits.Secondary.WindowMinutes != 10080 {
		t.Errorf("secondary limit = %+v", limits.Secondary)
	}

	assertHiddenAbsent(t, items)
}

func TestRolloutApprovalCancelled(t *testing.T) {
	tr, items := pollFixture(t, "approval-cancelled.jsonl")

	user, ok := firstOfKind(items, "user")
	if !ok {
		t.Fatal("no user item")
	}
	if user.Text != "Run this shell command to create a file: echo hi > hello.txt" {
		t.Errorf("user text = %q", user.Text)
	}

	tool, ok := toolByTarget(items, "echo hi > hello.txt")
	if !ok {
		t.Fatal("the exec call is missing")
	}
	if tool.Summary.Target != "echo hi > hello.txt" {
		t.Errorf("target = %q, want the command", tool.Summary.Target)
	}
	if tool.Result == nil || tool.Result.Text != "aborted by user after 3.7s" {
		t.Errorf("result = %+v", tool.Result)
	}
	if tool.Status != "error" || !tool.Result.IsError {
		t.Errorf("status = %q is_error = %v, want an error", tool.Status, tool.Result.IsError)
	}

	end, ok := firstOfKind(items, "turn_end")
	if !ok {
		t.Fatal("no turn_end item")
	}
	if end.State != "aborted" || end.Text != "interrupted" {
		t.Errorf("turn_end = state %q text %q, want aborted/interrupted", end.State, end.Text)
	}

	ctx := tr.Meta().Context
	if ctx.Used != 18692 || ctx.Input != 5055 || ctx.CacheRead != 13568 || ctx.Output != 69 || ctx.Window != 258400 {
		t.Errorf("context = %+v", ctx)
	}
	if limits := tr.Limits(); limits.Primary == nil || limits.Primary.UsedPercent != 4.0 {
		t.Errorf("primary limit = %+v", limits.Primary)
	}

	assertHiddenAbsent(t, items)
}

func TestTranscriptIncrementalPartialLine(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rollout.jsonl")

	l1 := `{"timestamp":"2026-12-14T00:00:00Z","ordinal":0,"type":"session_meta","payload":{"id":"01a27527-72a1-7c42-a542-f5c0a8e961e5","cwd":"/w","cli_version":"0.172.0"}}`
	l2 := `{"timestamp":"2026-12-14T00:00:01Z","ordinal":1,"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"one"}]}}`
	l3 := `{"timestamp":"2026-12-14T00:00:02Z","ordinal":2,"type":"response_item","payload":{"type":"message","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"two"}]}}`

	first := l1 + "\n" + l2 + "\n" + l3[:30]
	if err := os.WriteFile(path, []byte(first), 0o644); err != nil {
		t.Fatalf("write first half: %v", err)
	}

	tr := Open(path, "")
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatalf("first poll: %v", err)
	}
	if got := idsOf(items); !equalStrings(got, []string{"o1"}) {
		t.Fatalf("first poll = %v, want [o1]", got)
	}

	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("open for append: %v", err)
	}
	if _, err := f.WriteString(l3[30:] + "\n"); err != nil {
		t.Fatalf("append second half: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	items, _, err = tr.Poll()
	if err != nil {
		t.Fatalf("second poll: %v", err)
	}
	if got := idsOf(items); !equalStrings(got, []string{"o2"}) {
		t.Fatalf("second poll = %v, want [o2]", got)
	}
	assistant, ok := firstOfKind(items, "assistant")
	if !ok || assistant.Text != "two" {
		t.Fatalf("assistant = %+v", assistant)
	}

	if session := tr.Session(); session.ID != "01a27527-72a1-7c42-a542-f5c0a8e961e5" || session.CLIVersion != "0.172.0" {
		t.Errorf("session = %+v", session)
	}

	items, metaChanged, err := tr.Poll()
	if err != nil {
		t.Fatalf("third poll: %v", err)
	}
	if len(items) != 0 || metaChanged {
		t.Fatalf("third poll = %v metaChanged = %v, want none", idsOf(items), metaChanged)
	}
}

func TestTranscriptMissingFileIsNotError(t *testing.T) {
	tr := Open(filepath.Join(t.TempDir(), "nope.jsonl"), "")
	items, metaChanged, err := tr.Poll()
	if err != nil || items != nil || metaChanged {
		t.Fatalf("items = %v metaChanged = %v err = %v", items, metaChanged, err)
	}
}

func TestApplyPatchIsEdit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	patch := "*** Begin Patch\\n*** Update File: src/a.go\\n@@\\n-old\\n+new\\n*** Add File: b.txt\\n+hi\\n*** End Patch"
	line := `{"timestamp":"2026-12-14T00:00:00Z","ordinal":0,"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c1","input":"text(await tools.apply_patch(\"` + patch + `\"))"}}`
	if err := os.WriteFile(path, []byte(line+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	tr := Open(path, "")
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	it, ok := firstOfKind(items, "tool")
	if !ok {
		t.Fatalf("tool missing: %v", idsOf(items))
	}
	if it.Summary == nil || it.Summary.Verb != "Edit" {
		t.Fatalf("summary = %+v", it.Summary)
	}
	if !strings.Contains(it.Summary.Target, "src/a.go") || !strings.Contains(it.Summary.Target, "b.txt") {
		t.Errorf("target = %q, want the patch paths", it.Summary.Target)
	}
}

func TestExecCommandEscapedQuotes(t *testing.T) {
	got := execCommands(`text(await tools.exec_command({cmd:"echo \"hi\" > hello.txt"}))`)
	if len(got) != 1 || got[0] != `echo "hi" > hello.txt` {
		t.Fatalf("execCommands = %q", got)
	}
}

func TestReasoningSummary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	line := `{"timestamp":"2026-12-14T00:00:00Z","ordinal":0,"type":"response_item","payload":{"type":"reasoning","summary":[{"type":"summary_text","text":"check the file first"}]}}`
	if err := os.WriteFile(path, []byte(line+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	tr := Open(path, "")
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	thinking, ok := firstOfKind(items, "thinking")
	if !ok || thinking.Text != "check the file first" {
		t.Fatalf("thinking = %+v", thinking)
	}
}

func TestFunctionCallAndOutput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	call := `{"timestamp":"2026-12-14T00:00:00Z","ordinal":0,"type":"response_item","payload":{"type":"function_call","name":"shell","call_id":"c1","arguments":"{\"cmd\":\"ls\"}"}}`
	out := `{"timestamp":"2026-12-14T00:00:01Z","ordinal":1,"type":"response_item","payload":{"type":"function_call_output","call_id":"c1","output":"a.txt"}}`
	if err := os.WriteFile(path, []byte(call+"\n"+out+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	tr := Open(path, "")
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	tool, ok := firstOfKind(items, "tool")
	if !ok {
		t.Fatalf("tool missing: %v", idsOf(items))
	}
	if tool.Name != "shell" || tool.ToolUseID != "c1" || tool.Summary == nil || tool.Summary.Verb != "shell" {
		t.Errorf("tool = %+v summary = %+v", tool, tool.Summary)
	}
	if tool.Result == nil || tool.Result.Text != "a.txt" || tool.Status != "done" {
		t.Errorf("result = %+v status = %q", tool.Result, tool.Status)
	}
}

// TestRolloutQuestion covers the real codex 0.172 question tool: the function
// call becomes one question item, the reply message answers it, and the
// clock.sleep wait leaves no tool row (spec 88 REQ-WCX-005).
func TestRolloutQuestion(t *testing.T) {
	tr, items := pollFixture(t, "question-other.jsonl")

	questions := itemsOfKind(items, "question")
	if len(questions) != 1 {
		t.Fatalf("questions = %d, want 1 (%v)", len(questions), idsOf(items))
	}
	q := questions[0]
	if len(q.Questions) != 1 {
		t.Fatalf("Questions = %+v, want one", q.Questions)
	}
	if q.Questions[0].Question != "Which color do you choose?" {
		t.Errorf("title = %q", q.Questions[0].Question)
	}
	labels := make([]string, len(q.Questions[0].Options))
	for i, opt := range q.Questions[0].Options {
		labels[i] = opt.Label
	}
	if !equalStrings(labels, []string{"Red", "Green", "Blue"}) {
		t.Errorf("options = %q, want Red, Green, Blue", labels)
	}
	if q.ToolUseID != "call_9d97cb0651d34b03a016ea33c283e1d9" {
		t.Errorf("tool_use_id = %q", q.ToolUseID)
	}
	if !q.Answered || q.Answer != "Purple" {
		t.Errorf("answered = %v answer = %q, want Purple", q.Answered, q.Answer)
	}

	for _, it := range items {
		if it.Kind == "tool" && it.Name == "sleep" {
			t.Errorf("item %s kept the clock.sleep tool row", it.ID)
		}
		if strings.Contains(it.Text, "send_user_message_question_reply") {
			t.Errorf("item %s leaked the question reply wrapper", it.ID)
		}
	}
	if n := tr.Meta().UnknownLines; n != 0 {
		t.Errorf("unknown lines = %d, want 0", n)
	}
}

// Codex 0.172 writes world_state lines and configuration_update items in live
// rollouts, and 0.178-0.180 adds raw_response_completed events and compaction
// response items; they are bookkeeping, not unknown lines (REQ-WCX-005).
func TestTranscriptBookkeepingLinesAreKnown(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	lines := `{"timestamp":"2026-12-14T00:00:00Z","type":"session_meta","payload":{"id":"01a27527-72a1-7c42-a542-f5c0a8e961e5","cwd":"/w","cli_version":"0.180.0"}}
{"timestamp":"2026-12-14T00:00:01Z","type":"world_state","payload":{"cwd":"/w"}}
{"timestamp":"2026-12-14T00:00:02Z","type":"response_item","payload":{"type":"configuration_update","settings":{}}}
{"timestamp":"2026-12-14T00:00:03Z","type":"event_msg","payload":{"type":"raw_response_completed","response_id":"resp_1","token_usage":{"total_tokens":1},"usage_metadata":{},"guardian":{}}}
{"timestamp":"2026-12-14T00:00:04Z","type":"response_item","payload":{"type":"compaction","id":"cmp_1","encrypted_content":"synthetic-encrypted-blob"}}
{"timestamp":"2026-12-14T00:00:05Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}}
`
	if err := os.WriteFile(path, []byte(lines), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	tr := Open(path, "")
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatalf("poll: %v", err)
	}
	if got := tr.Meta().UnknownLines; got != 0 {
		t.Fatalf("unknown lines = %d, want 0", got)
	}
	if len(items) != 1 || items[0].Kind != "user" {
		t.Fatalf("items = %v, want only the user item", idsOf(items))
	}
	for _, it := range items {
		if strings.Contains(it.Text, "synthetic-encrypted-blob") {
			t.Errorf("item %s leaked the compaction payload", it.ID)
		}
	}
}

// A top-level compacted line marks the conversation as compacted with one
// divider item and hides its replacement_history (REQ-WCX-005).
func TestTranscriptCompactedDivider(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	const marker = "SYNTHETIC-REPLACEMENT-HISTORY-MARKER"
	lines := `{"timestamp":"2026-12-14T00:00:00Z","ordinal":0,"type":"compacted","payload":{"message":"compacted","replacement_history":[{"type":"message","role":"user","content":[{"type":"input_text","text":"` + marker + `"}]}]}}
`
	if err := os.WriteFile(path, []byte(lines), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	tr := Open(path, "")
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatalf("poll: %v", err)
	}
	if got := tr.Meta().UnknownLines; got != 0 {
		t.Fatalf("unknown lines = %d, want 0", got)
	}
	if len(items) != 1 {
		t.Fatalf("items = %d, want 1 (%v)", len(items), idsOf(items))
	}
	div := items[0]
	if div.Kind != "divider" || div.Text != "Conversation compacted" {
		t.Errorf("item = kind %q text %q, want divider / Conversation compacted", div.Kind, div.Text)
	}
	for _, it := range items {
		if strings.Contains(it.Text, marker) {
			t.Errorf("item %s leaked the replacement history", it.ID)
		}
	}
}

// A top-level line type the reader has never seen is still counted as unknown.
func TestTranscriptUnknownLineTypeCounts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	lines := `{"timestamp":"2026-12-14T00:00:00Z","type":"made_up_line","payload":{"x":1}}
`
	if err := os.WriteFile(path, []byte(lines), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	tr := Open(path, "")
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatalf("poll: %v", err)
	}
	if got := tr.Meta().UnknownLines; got != 1 {
		t.Fatalf("unknown lines = %d, want 1", got)
	}
	if len(items) != 0 {
		t.Errorf("items = %v, want none", idsOf(items))
	}
}

// Codex 0.177+ writes its harness context as one user message with several
// content parts. Each part is judged on its own: the AGENTS.md instruction
// block and <..._context>/<..._instructions> wrappers are dropped, and a mixed
// message keeps only the real user text (spec 88 REQ-WCX-005).
func TestTranscriptMultiPartHarnessContext(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	agents := `{"type":"input_text","text":"# AGENTS.md instructions for /w\n\n<INSTRUCTIONS>\nFollow the repo rules.\n</INSTRUCTIONS>"}`
	env := `{"type":"input_text","text":"<environment_context>\n  <cwd>/w</cwd>\n</environment_context>"}`
	userInstr := `{"type":"input_text","text":"<user_instructions>\nBe concise.\n</user_instructions>"}`
	real := `{"type":"input_text","text":"Create notes.md"}`
	msg := func(ordinal int, parts ...string) string {
		content := strings.Join(parts, ",")
		return `{"timestamp":"2026-12-15T00:00:00Z","ordinal":` + string(rune('0'+ordinal)) +
			`,"type":"response_item","payload":{"type":"message","role":"user","content":[` + content + `]}}`
	}
	lines := strings.Join([]string{
		msg(0, agents, env),
		msg(1, env, real, userInstr),
		msg(2, agents, env),
	}, "\n") + "\n"
	if err := os.WriteFile(path, []byte(lines), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	tr := Open(path, "")
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatalf("poll: %v", err)
	}

	users := itemsOfKind(items, "user")
	if len(users) != 1 {
		t.Fatalf("user items = %d, want 1 (%v)", len(users), idsOf(items))
	}
	if users[0].Text != "Create notes.md" {
		t.Errorf("user text = %q, want only the real user text", users[0].Text)
	}
}

func TestTranscriptTurnContextMode(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		want    string
	}{
		{"default", `{"cwd":"/w","model":"gpt-6.2-sol","approval_policy":"on-request","approvals_reviewer":"user","sandbox_policy":{"type":"workspace-write"}}`, ModeDefault},
		{"plan", `{"cwd":"/w","collaboration_mode":{"mode":"plan"},"approval_policy":"on-request","sandbox_policy":{"type":"workspace-write"}}`, ModePlan},
		{"auto_reviewer", `{"cwd":"/w","approval_policy":"on-request","approvals_reviewer":"guardian_subagent","sandbox_policy":{"type":"workspace-write"}}`, ModeAuto},
		{"auto_never", `{"cwd":"/w","approval_policy":"never","sandbox_policy":{"type":"workspace-write"}}`, ModeAuto},
		{"read_only", `{"cwd":"/w","approval_policy":"on-request","sandbox_policy":{"type":"read-only"}}`, ModeReadOnly},
		{"full_access", `{"cwd":"/w","approval_policy":"never","sandbox_policy":{"type":"danger-full-access"}}`, ModeFullAccess},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "rollout.jsonl")
			line := `{"timestamp":"2026-12-15T00:00:00Z","type":"turn_context","payload":` + tc.payload + "}\n"
			if err := os.WriteFile(path, []byte(line), 0o644); err != nil {
				t.Fatal(err)
			}
			tr := Open(path, "")
			if _, _, err := tr.Poll(); err != nil {
				t.Fatal(err)
			}
			if got := tr.Meta().Mode; got != tc.want {
				t.Fatalf("Meta().Mode = %q, want %q", got, tc.want)
			}
		})
	}
}

func BenchmarkIdleTranscriptPoll(b *testing.B) {
	path := filepath.Join(b.TempDir(), "idle.jsonl")
	if err := os.WriteFile(path, []byte("{}\n"), 0600); err != nil {
		b.Fatal(err)
	}
	tr := Open(path, "")
	if _, _, err := tr.Poll(); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := tr.Poll(); err != nil {
			b.Fatal(err)
		}
	}
}
