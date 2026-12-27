package agychat

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

const (
	testCwd  = "/private/tmp/claude-501/s/989861264183/scratchpad/agytest"
	testUUID = "11111111-1111-1111-1111-111111111111"
)

// writeLines writes the lines as a JSONL transcript and returns its path.
func writeLines(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "transcript.jsonl")
	writeTranscript(t, path, lines...)
	return path
}

// writeFullLines writes the lines as an uncut transcript_full.jsonl and returns
// its path.
func writeFullLines(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "transcript_full.jsonl")
	writeTranscript(t, path, lines...)
	return path
}

func writeTranscript(t *testing.T, path string, lines ...string) {
	t.Helper()
	var b strings.Builder
	for _, line := range lines {
		b.WriteString(line)
		b.WriteString("\n")
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatalf("write transcript: %v", err)
	}
}

func inputMap(t *testing.T, it claudechat.Item) map[string]any {
	t.Helper()
	var in map[string]any
	if err := json.Unmarshal(it.Input, &in); err != nil {
		t.Fatalf("input %s: %v", it.Input, err)
	}
	return in
}

func itemByID(items []claudechat.Item, id string) (claudechat.Item, bool) {
	for _, it := range items {
		if it.ID == id {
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

func inputField(t *testing.T, it claudechat.Item, key string) string {
	t.Helper()
	var in map[string]any
	if err := json.Unmarshal(it.Input, &in); err != nil {
		t.Fatalf("input %s: %v", it.Input, err)
	}
	s, _ := in[key].(string)
	return s
}

func TestToolsFixture(t *testing.T) {
	tr := Open("testdata/transcripts/tools.jsonl", testCwd)
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatalf("poll: %v", err)
	}
	want := []string{"s0", "s1-t0", "s3-t0", "s5"}
	if got := idsOf(items); !equalStrings(got, want) {
		t.Fatalf("items = %v, want %v", got, want)
	}

	user, _ := itemByID(items, "s0")
	if user.Kind != "user" || user.Text != "Run the shell command 'ls' here, then read a.txt, then tell me what you found in one sentence." || user.At == "" {
		t.Errorf("user = %+v", user)
	}

	bash, _ := itemByID(items, "s1-t0")
	if bash.Kind != "tool" || bash.Name != "Bash" || bash.Status != "done" {
		t.Errorf("bash = %+v", bash)
	}
	if bash.Summary == nil || bash.Summary.Verb != "Bash" || bash.Summary.Target != "ls" {
		t.Errorf("bash summary = %+v", bash.Summary)
	}
	if bash.Result == nil || bash.Result.Text != "a.txt" || bash.Result.Lines != 1 || bash.Result.IsError || bash.Result.Truncated {
		t.Errorf("bash result = %+v", bash.Result)
	}

	read, _ := itemByID(items, "s3-t0")
	if read.Name != "Read" || read.Status != "done" {
		t.Errorf("read = %+v", read)
	}
	if read.Summary == nil || read.Summary.Verb != "Read" || read.Summary.Target != "a.txt" {
		t.Errorf("read summary = %+v", read.Summary)
	}
	if read.Result == nil || read.Result.Text != "1: a" {
		t.Errorf("read result = %+v", read.Result)
	}
	if got := inputField(t, read, "file_path"); got != filepath.Join(testCwd, "a.txt") {
		t.Errorf("read file_path = %q", got)
	}

	assistant, _ := itemByID(items, "s5")
	if assistant.Kind != "assistant" || assistant.Model != "gemini-4-neon-xhigh" || !strings.HasPrefix(assistant.Text, "The directory contains only") {
		t.Errorf("assistant = %+v", assistant)
	}

	meta := tr.Meta()
	if meta.Model != "gemini-4-neon-xhigh" || meta.Mode != "" || meta.Effort != "" || meta.Version != "" || meta.UnknownLines != 0 {
		t.Errorf("meta = %+v", meta)
	}
	if meta.Context.Used != 2182+9341 || meta.Context.Input != 2182 || meta.Context.CacheRead != 9341 || meta.Context.Output != 163 || meta.Context.Window != 0 {
		t.Errorf("context = %+v", meta.Context)
	}
}

func TestPongFixture(t *testing.T) {
	tr := Open("testdata/transcripts/pong.jsonl", testCwd)
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatalf("poll: %v", err)
	}
	if got := idsOf(items); !equalStrings(got, []string{"s0", "s1"}) {
		t.Fatalf("items = %v", got)
	}
	user, _ := itemByID(items, "s0")
	if user.Text != "reply with just the word pong" {
		t.Errorf("user text = %q", user.Text)
	}
	assistant, _ := itemByID(items, "s1")
	if assistant.Kind != "assistant" || assistant.Text != "pong" {
		t.Errorf("assistant = %+v", assistant)
	}
	meta := tr.Meta()
	if meta.Context.Used != 11168 || meta.Context.Output != 24 {
		t.Errorf("context = %+v", meta.Context)
	}
}

func TestPermissionFixture(t *testing.T) {
	tr := Open("testdata/transcripts/permission.jsonl", testCwd)
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatalf("poll: %v", err)
	}
	if got := idsOf(items); !equalStrings(got, []string{"s0", "s1-think", "s1-t0", "s3"}) {
		t.Fatalf("items = %v", got)
	}
	thinking, _ := itemByID(items, "s1-think")
	if thinking.Kind != "thinking" || !strings.Contains(thinking.Text, "User requested deleting") {
		t.Errorf("thinking = %+v", thinking)
	}
	bash, _ := itemByID(items, "s1-t0")
	if bash.Name != "Bash" || bash.Summary == nil || bash.Summary.Target != "rm a.txt" {
		t.Errorf("bash = %+v", bash)
	}
	if bash.Result == nil || bash.Result.Text != "No output from the command." {
		t.Errorf("bash result = %+v", bash.Result)
	}
	assistant, _ := itemByID(items, "s3")
	if assistant.Kind != "assistant" || !strings.Contains(assistant.Text, "Deleted [a.txt]") {
		t.Errorf("assistant = %+v", assistant)
	}
	meta := tr.Meta()
	if meta.Context.Used != 2480+8377 || meta.Context.Output != 198 {
		t.Errorf("context = %+v", meta.Context)
	}
}

func TestFullTranscriptNativeArgs(t *testing.T) {
	longContent := strings.Repeat("0123456789", 850)
	if len(longContent) <= 8000 {
		t.Fatalf("long content length = %d, want > 8000", len(longContent))
	}
	path := writeFullLines(t,
		jsonObj(t, map[string]any{
			"step_index": 0,
			"source":     "MODEL",
			"type":       "PLANNER_RESPONSE",
			"status":     "DONE",
			"created_at": "2026-12-10T00:00:00Z",
			"model":      "m",
			"tool_calls": []map[string]any{
				{
					"name": "read_file",
					"args": map[string]any{"Path": "src/a.txt", "StartLine": 10, "EndLine": 20},
				},
				{
					"name": "write_file",
					"args": map[string]any{"Path": "src/b.json", "Content": `{"a":1}`, "Overwrite": "true", "Count": "123"},
				},
				{
					"name": "edit_file",
					"args": map[string]any{
						"Path": "src/c.go",
						"Edits": []map[string]any{
							{"Target": "old1", "Replacement": "new1"},
							{"Target": "old2", "Replacement": "new2"},
						},
					},
				},
			},
		}),
		jsonObj(t, map[string]any{
			"step_index": 1,
			"source":     "MODEL",
			"type":       "PLANNER_RESPONSE",
			"status":     "DONE",
			"created_at": "2026-12-10T00:00:01Z",
			"model":      "m",
			"content":    longContent,
		}),
	)
	tr := Open(path, "/work")
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}

	read, ok := itemByID(items, "s0-t0")
	if !ok {
		t.Fatalf("read tool missing: %v", idsOf(items))
	}
	if read.Name != "Read" || read.Summary == nil || read.Summary.Target != "src/a.txt" || read.Summary.Meta != "lines 10–20" {
		t.Errorf("read = %+v summary = %+v", read, read.Summary)
	}
	readInput := inputMap(t, read)
	if got := readInput["StartLine"]; got != float64(10) {
		t.Errorf("read StartLine = %#v, want 10", got)
	}
	if got := readInput["EndLine"]; got != float64(20) {
		t.Errorf("read EndLine = %#v, want 20", got)
	}
	if got := readInput["file_path"]; got != "/work/src/a.txt" {
		t.Errorf("read file_path = %#v", got)
	}

	write, ok := itemByID(items, "s0-t1")
	if !ok {
		t.Fatalf("write tool missing: %v", idsOf(items))
	}
	if write.Name != "Write" || write.Summary == nil || write.Summary.Target != "src/b.json" || write.Diff == nil || write.Diff.New != `{"a":1}` {
		t.Errorf("write = %+v summary = %+v diff = %+v", write, write.Summary, write.Diff)
	}
	writeInput := inputMap(t, write)
	if got := writeInput["Content"]; got != `{"a":1}` {
		t.Errorf("write Content = %#v, want literal JSON text", got)
	}
	if got := writeInput["Overwrite"]; got != "true" {
		t.Errorf("write Overwrite = %#v, want string \"true\"", got)
	}
	if got := writeInput["Count"]; got != "123" {
		t.Errorf("write Count = %#v, want string \"123\"", got)
	}

	edit, ok := itemByID(items, "s0-t2")
	if !ok {
		t.Fatalf("edit tool missing: %v", idsOf(items))
	}
	if edit.Name != "Edit" || edit.Summary == nil || edit.Summary.Target != "src/c.go" || edit.Summary.Meta != "+3 −3" {
		t.Errorf("edit = %+v summary = %+v", edit, edit.Summary)
	}
	if edit.Diff == nil || edit.Diff.Old != "old1\n…\nold2" || edit.Diff.New != "new1\n…\nnew2" {
		t.Errorf("edit diff = %+v", edit.Diff)
	}

	assistant, ok := itemByID(items, "s1")
	if !ok {
		t.Fatalf("assistant missing: %v", idsOf(items))
	}
	if assistant.Kind != "assistant" || assistant.Text != longContent {
		t.Errorf("assistant text len = %d, want %d", len(assistant.Text), len(longContent))
	}
}

func TestFullTranscriptLongReply(t *testing.T) {
	long := strings.Repeat("abcdefghij", 900) + "middle-marker" + strings.Repeat("klmnopqrst", 900)
	if len(long) <= 8000 {
		t.Fatalf("long reply length = %d, want > 8000", len(long))
	}
	path := writeFullLines(t, jsonObj(t, map[string]any{
		"step_index": 0,
		"source":     "MODEL",
		"type":       "PLANNER_RESPONSE",
		"status":     "DONE",
		"created_at": "2026-12-10T00:00:00Z",
		"model":      "m",
		"content":    long,
	}))
	tr := Open(path, "/work")
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	it, ok := itemByID(items, "s0")
	if !ok {
		t.Fatalf("assistant missing: %v", idsOf(items))
	}
	if it.Text != long || !strings.Contains(it.Text, "middle-marker") {
		t.Errorf("reply text len = %d, want %d with its middle", len(it.Text), len(long))
	}
}

func TestFullTranscriptLongWriteContent(t *testing.T) {
	long := strings.Repeat("abcdefghij", 900) + "middle-marker" + strings.Repeat("klmnopqrst", 900)
	if len(long) <= 8000 {
		t.Fatalf("long content length = %d, want > 8000", len(long))
	}
	path := writeFullLines(t, jsonObj(t, map[string]any{
		"step_index": 0,
		"source":     "MODEL",
		"type":       "PLANNER_RESPONSE",
		"status":     "DONE",
		"created_at": "2026-12-10T00:00:00Z",
		"model":      "m",
		"tool_calls": []map[string]any{
			{"name": "write_file", "args": map[string]any{"Path": "src/long.txt", "Content": long}},
		},
	}))
	tr := Open(path, "/work")
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	it, ok := itemByID(items, "s0-t0")
	if !ok {
		t.Fatalf("write tool missing: %v", idsOf(items))
	}
	if it.Diff == nil || it.Diff.New != long || !strings.Contains(it.Diff.New, "middle-marker") {
		t.Errorf("write diff len = %d, want %d with its middle", len(it.Diff.New), len(long))
	}
}

func TestEditFileTargetReplacement(t *testing.T) {
	path := writeLines(t,
		`{"step_index":0,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-10T00:00:00Z","model":"m","tool_calls":[{"name":"edit_file","args":{"Path":"\"src/a.go\"","Target":"\"old\"","Replacement":"\"new\""}}]}`,
		`{"step_index":1,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-10T00:00:01Z","content":"Created At: x\nCompleted At: y\nEdited src/a.go."}`,
	)
	tr := Open(path, "/work")
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	it, ok := itemByID(items, "s0-t0")
	if !ok {
		t.Fatalf("tool missing: %v", idsOf(items))
	}
	if it.Name != "Edit" || it.Status != "done" {
		t.Errorf("item = %+v", it)
	}
	if it.Summary == nil || it.Summary.Verb != "Edit" || it.Summary.Target != "src/a.go" || it.Summary.Meta != "+1 −1" {
		t.Errorf("summary = %+v", it.Summary)
	}
	if it.Diff == nil || it.Diff.Old != "old" || it.Diff.New != "new" {
		t.Errorf("diff = %+v", it.Diff)
	}
	if got := inputField(t, it, "file_path"); got != "/work/src/a.go" {
		t.Errorf("file_path = %q", got)
	}
	if it.Result == nil || it.Result.Text != "Edited src/a.go." {
		t.Errorf("result = %+v", it.Result)
	}
}

func TestEditFileEdits(t *testing.T) {
	path := writeLines(t,
		`{"step_index":0,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-10T00:00:00Z","model":"m","tool_calls":[{"name":"edit_file","args":{"Path":"\"a.txt\"","Edits":"[{\"Target\":\"x\",\"Replacement\":\"y\"},{\"Target\":\"p\",\"Replacement\":\"q\"}]"}}]}`,
	)
	tr := Open(path, "/work")
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	it, ok := itemByID(items, "s0-t0")
	if !ok {
		t.Fatalf("tool missing: %v", idsOf(items))
	}
	if it.Summary == nil || it.Summary.Target != "a.txt" || it.Summary.Meta != "+3 −3" {
		t.Errorf("summary = %+v", it.Summary)
	}
	if it.Diff == nil || it.Diff.Old != "x\n…\np" || it.Diff.New != "y\n…\nq" {
		t.Errorf("diff = %+v", it.Diff)
	}
	if it.Status != "running" {
		t.Errorf("status = %q, want running (no result yet)", it.Status)
	}
}

func TestWriteFile(t *testing.T) {
	path := writeLines(t,
		`{"step_index":0,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-10T00:00:00Z","model":"m","tool_calls":[{"name":"write_file","args":{"Path":"\"b.txt\"","Content":"\"line1\\nline2\"","Overwrite":"true"}}]}`,
	)
	tr := Open(path, "/work")
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	it, ok := itemByID(items, "s0-t0")
	if !ok {
		t.Fatalf("tool missing: %v", idsOf(items))
	}
	if it.Name != "Write" || it.Summary == nil || it.Summary.Verb != "Write" || it.Summary.Target != "b.txt" || it.Summary.Meta != "+2" {
		t.Errorf("item = %+v summary = %+v", it, it.Summary)
	}
	if it.Diff == nil || it.Diff.Old != "" || it.Diff.New != "line1\nline2" {
		t.Errorf("diff = %+v", it.Diff)
	}
	if got := inputField(t, it, "file_path"); got != "/work/b.txt" {
		t.Errorf("file_path = %q", got)
	}
}

func TestBackgroundResult(t *testing.T) {
	path := writeLines(t,
		`{"step_index":0,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-10T00:00:00Z","model":"m","tool_calls":[{"name":"run_command","args":{"CommandLine":"\"sleep 5\""}}]}`,
		`{"step_index":1,"source":"MODEL","type":"GENERIC","status":"RUNNING","created_at":"2026-12-10T00:00:01Z","content":"Created At: x\nTool is running as a background task with task id: t1"}`,
	)
	tr := Open(path, "/work")
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	it, ok := itemByID(items, "s0-t0")
	if !ok {
		t.Fatalf("tool missing: %v", idsOf(items))
	}
	if it.Status != "done" {
		t.Errorf("status = %q, want done", it.Status)
	}
	if it.Summary == nil || it.Summary.Meta != "background" {
		t.Errorf("summary = %+v", it.Summary)
	}
	if it.Result == nil || it.Result.Text != "Tool is running as a background task with task id: t1" {
		t.Errorf("result = %+v", it.Result)
	}
}

func TestErrorResult(t *testing.T) {
	path := writeLines(t,
		`{"step_index":0,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-10T00:00:00Z","model":"m","tool_calls":[{"name":"run_command","args":{"CommandLine":"\"false\""}}]}`,
		`{"step_index":1,"source":"MODEL","type":"GENERIC","status":"ERROR","created_at":"2026-12-10T00:00:01Z","content":"Created At: x\nBoom"}`,
	)
	tr := Open(path, "/work")
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	it, _ := itemByID(items, "s0-t0")
	if it.Status != "error" || it.Result == nil || !it.Result.IsError || it.Result.Text != "Boom" {
		t.Errorf("item = %+v result = %+v", it, it.Result)
	}
}

func TestCleanResultKeepsBodyHeaderLikeLine(t *testing.T) {
	path := writeLines(t,
		`{"step_index":0,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-10T00:00:00Z","model":"m","tool_calls":[{"name":"read_file","args":{"Path":"\"a.txt\""}}]}`,
		`{"step_index":1,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-10T00:00:01Z","content":"Created At: 2026-12-10T08:55:56+07:00\nCompleted At: 2026-12-10T08:55:57+07:00\nShowing lines 1-2 of 2\nCreated At: x\n2: b"}`,
	)
	tr := Open(path, "/work")
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	it, ok := itemByID(items, "s0-t0")
	if !ok {
		t.Fatalf("tool missing: %v", idsOf(items))
	}
	if it.Status != "done" || it.Result == nil {
		t.Fatalf("item = %+v result = %+v", it, it.Result)
	}
	if want := "Created At: x\n2: b"; it.Result.Text != want {
		t.Errorf("result text = %q, want %q", it.Result.Text, want)
	}
}

func TestBashExitCodeError(t *testing.T) {
	path := writeLines(t,
		`{"step_index":0,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-10T00:00:00Z","model":"m","tool_calls":[{"name":"run_command","args":{"CommandLine":"\"false\""}}]}`,
		`{"step_index":1,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-10T00:00:01Z","content":"Created At: x\nCompleted At: y\nCommand exited with code 2.\n\nCommand output:\nboom"}`,
	)
	tr := Open(path, "/work")
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	it, ok := itemByID(items, "s0-t0")
	if !ok {
		t.Fatalf("tool missing: %v", idsOf(items))
	}
	if it.Status != "error" || it.Result == nil || !it.Result.IsError {
		t.Fatalf("item = %+v result = %+v, want error", it, it.Result)
	}
	if it.Result.Text != "boom" {
		t.Errorf("result text = %q, want boom", it.Result.Text)
	}
}

func TestBashExitCodeZeroOk(t *testing.T) {
	path := writeLines(t,
		`{"step_index":0,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-10T00:00:00Z","model":"m","tool_calls":[{"name":"run_command","args":{"CommandLine":"\"true\""}}]}`,
		`{"step_index":1,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-10T00:00:01Z","content":"Created At: x\nCompleted At: y\nCommand exited with code 0.\n\nCommand output:\nok"}`,
	)
	tr := Open(path, "/work")
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	it, _ := itemByID(items, "s0-t0")
	if it.Status != "done" || it.Result == nil || it.Result.IsError || it.Result.Text != "ok" {
		t.Errorf("item = %+v result = %+v, want done", it, it.Result)
	}
}

func TestErrorMessageFallback(t *testing.T) {
	path := writeLines(t,
		`{"step_index":0,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-10T00:00:00Z","model":"m","tool_calls":[{"name":"read_file","args":{"Path":"\"a.txt\""}}]}`,
		`{"step_index":1,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-10T00:00:01Z","error":"permission denied"}`,
	)
	tr := Open(path, "/work")
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	it, _ := itemByID(items, "s0-t0")
	if it.Status != "error" || it.Result == nil || !it.Result.IsError || it.Result.Text != "permission denied" {
		t.Errorf("item = %+v result = %+v", it, it.Result)
	}
}

func TestTruncatedResult(t *testing.T) {
	path := writeLines(t,
		`{"step_index":0,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-10T00:00:00Z","model":"m","tool_calls":[{"name":"run_command","args":{"CommandLine":"\"x\""}}]}`,
		`{"step_index":1,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-10T00:00:01Z","content":"Created At: x\nshort","truncated_fields":["content"]}`,
	)
	tr := Open(path, "/work")
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	it, _ := itemByID(items, "s0-t0")
	if it.Result == nil || !it.Result.Truncated {
		t.Errorf("result = %+v, want truncated", it.Result)
	}
}

func TestImageMedia(t *testing.T) {
	home := t.TempDir()
	path := TranscriptPath(home, testUUID)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(conversationDir(path), "shot.png")
	if err := os.WriteFile(inside, []byte("png-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(home, "outside.jpg")
	if err := os.WriteFile(outside, []byte("jpg-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	line := fmt.Sprintf(
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-10T00:00:00Z","content":"<USER_REQUEST>\nlook at these\n</USER_REQUEST>","media":[{"mime_type":"image/png","uri":"file://%s"},{"mime_type":"image/jpeg","uri":"%s"}]}`,
		inside, outside)
	if err := os.WriteFile(path, []byte(line+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	tr := Open(path, home)
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	user, ok := itemByID(items, "s0")
	if !ok {
		t.Fatalf("user missing: %v", idsOf(items))
	}
	if user.Text != "look at these" {
		t.Errorf("text = %q", user.Text)
	}
	if len(user.Images) != 2 || user.Images[0].Ref != "s0:0" || user.Images[0].MediaType != "image/png" {
		t.Fatalf("images = %+v", user.Images)
	}

	mediaType, data, ok := tr.ImageBytes("s0:0")
	if !ok || mediaType != "image/png" || string(data) != "png-bytes" {
		t.Errorf("ImageBytes(s0:0) = %q %q %v", mediaType, data, ok)
	}
	if _, _, ok := tr.ImageBytes("s0:1"); ok {
		t.Errorf("ImageBytes served a file outside the conversation folder")
	}
	if _, _, ok := tr.ImageBytes("s0:2"); ok {
		t.Errorf("ImageBytes served an out-of-range index")
	}
	if _, _, ok := tr.ImageBytes("bad"); ok {
		t.Errorf("ImageBytes served a malformed ref")
	}
}

func TestMalformedAndUnknownLines(t *testing.T) {
	path := writeLines(t,
		`not json`,
		`{"step_index":0,"source":"MODEL","type":"MYSTERY","status":"DONE","created_at":"2026-12-10T00:00:00Z"}`,
		`{"step_index":1,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-10T00:00:01Z","content":"orphan"}`,
		`{"step_index":2,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-10T00:00:02Z","content":"hi"}`,
	)
	tr := Open(path, "/work")
	items, metaChanged, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	if !metaChanged {
		t.Errorf("metaChanged should be true")
	}
	if n := tr.Meta().UnknownLines; n != 3 {
		t.Errorf("unknown = %d, want 3", n)
	}
	if got := idsOf(items); !equalStrings(got, []string{"s2"}) {
		t.Errorf("items = %v", got)
	}
}

func TestPartialLastLine(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "t.jsonl")
	l1 := `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-10T00:00:00Z","content":"one"}`
	l2 := `{"step_index":1,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-10T00:00:01Z","content":"two"}`
	if err := os.WriteFile(path, []byte(l1+"\n"+l2[:20]), 0o644); err != nil {
		t.Fatal(err)
	}

	tr := Open(path, "/work")
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	if got := idsOf(items); !equalStrings(got, []string{"s0"}) {
		t.Fatalf("first poll items = %v, want [s0]", got)
	}

	if err := os.WriteFile(path, []byte(l1+"\n"+l2+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	items, _, err = tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	if got := idsOf(items); !equalStrings(got, []string{"s1"}) {
		t.Fatalf("second poll items = %v, want [s1]", got)
	}

	items, metaChanged, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 || metaChanged {
		t.Fatalf("third poll items = %v metaChanged = %v, want none", idsOf(items), metaChanged)
	}
}

func TestShrunkFileRereads(t *testing.T) {
	path := writeLines(t,
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-10T00:00:00Z","content":"one"}`,
		`{"step_index":1,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-10T00:00:01Z","content":"two"}`,
	)
	tr := Open(path, "/work")
	if _, _, err := tr.Poll(); err != nil {
		t.Fatal(err)
	}

	shorter := `{"step_index":2,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-10T00:00:02Z","content":"three"}` + "\n"
	if err := os.WriteFile(path, []byte(shorter), 0o644); err != nil {
		t.Fatal(err)
	}
	items, metaChanged, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	if !metaChanged {
		t.Errorf("metaChanged should be true after a rewrite")
	}
	if got := idsOf(items); !equalStrings(got, []string{"s2"}) {
		t.Errorf("items = %v, want [s2]", got)
	}
	if _, ok := tr.Before("s0", 1); ok {
		t.Errorf("old item s0 survived the reread")
	}
}

func TestReplacedFileRereads(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "transcript.jsonl")
	first := `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-10T00:00:00Z","content":"one"}` + "\n"
	if err := os.WriteFile(path, []byte(first), 0o644); err != nil {
		t.Fatal(err)
	}
	tr := Open(path, "/work")
	if _, _, err := tr.Poll(); err != nil {
		t.Fatal(err)
	}

	replacement := filepath.Join(dir, "new.jsonl")
	second := `{"step_index":1,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-10T00:00:01Z","content":"two"}` + "\n"
	if err := os.WriteFile(replacement, []byte(second), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}

	items, metaChanged, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	if !metaChanged {
		t.Errorf("metaChanged should be true after a replacement")
	}
	if got := idsOf(items); !equalStrings(got, []string{"s1"}) {
		t.Errorf("items = %v, want [s1]", got)
	}
}

func TestSnapshotAndBefore(t *testing.T) {
	var lines []string
	for i := 0; i < 5; i++ {
		lines = append(lines, fmt.Sprintf(
			`{"step_index":%d,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-10T00:00:0%dZ","content":"m%d"}`, i, i, i))
	}
	tr := Open(writeLines(t, lines...), "/work")
	if _, _, err := tr.Poll(); err != nil {
		t.Fatal(err)
	}

	snap, truncated := tr.Snapshot(3)
	if got := idsOf(snap); !equalStrings(got, []string{"s2", "s3", "s4"}) || !truncated {
		t.Errorf("snapshot = %v truncated = %v", got, truncated)
	}
	snap, truncated = tr.Snapshot(10)
	if len(snap) != 5 || truncated {
		t.Errorf("snapshot all = %v truncated = %v", idsOf(snap), truncated)
	}

	page, more := tr.Before("s4", 2)
	if got := idsOf(page); !equalStrings(got, []string{"s2", "s3"}) || !more {
		t.Errorf("before s4 = %v more = %v", got, more)
	}
	page, more = tr.Before("s1", 5)
	if got := idsOf(page); !equalStrings(got, []string{"s0"}) || more {
		t.Errorf("before s1 = %v more = %v", got, more)
	}
	page, more = tr.Before("s0", 3)
	if len(page) != 0 || more {
		t.Errorf("before s0 = %v more = %v", idsOf(page), more)
	}
	if page, more := tr.Before("missing", 3); page != nil || more {
		t.Errorf("before missing = %v more = %v", page, more)
	}
}

func TestMissingFileIsNotError(t *testing.T) {
	tr := Open(filepath.Join(t.TempDir(), "nope.jsonl"), "/work")
	items, metaChanged, err := tr.Poll()
	if err != nil || items != nil || metaChanged {
		t.Fatalf("items = %v metaChanged = %v err = %v", items, metaChanged, err)
	}
}

func appendLines(t *testing.T, path string, lines ...string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("open transcript: %v", err)
	}
	defer func() { _ = f.Close() }()
	for _, line := range lines {
		if _, err := f.WriteString(line + "\n"); err != nil {
			t.Fatalf("append transcript: %v", err)
		}
	}
}

func jsonObj(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(b)
}

func toolCallLine(t *testing.T, step int, createdAt, name string, args map[string]any) string {
	t.Helper()
	encoded := make(map[string]string, len(args))
	for k, v := range args {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		encoded[k] = string(b)
	}
	return jsonObj(t, map[string]any{
		"step_index": step,
		"source":     "MODEL",
		"type":       "PLANNER_RESPONSE",
		"status":     "DONE",
		"created_at": createdAt,
		"model":      "m",
		"tool_calls": []map[string]any{{"name": name, "args": encoded}},
	})
}

func genericLine(t *testing.T, step int, createdAt, status, content string) string {
	t.Helper()
	return jsonObj(t, map[string]any{
		"step_index": step,
		"source":     "MODEL",
		"type":       "GENERIC",
		"status":     status,
		"created_at": createdAt,
		"content":    content,
	})
}

func systemMessageLine(t *testing.T, step int, createdAt, ts, sender, body string) string {
	t.Helper()
	content := fmt.Sprintf(
		"The following is a <SYSTEM_MESSAGE> not actually sent by the user. It is provided by the system as important information to pay attention to.\n\n<SYSTEM_MESSAGE>\n[Message] timestamp=%s sender=%s priority=MESSAGE_PRIORITY_HIGH content=%s\n</SYSTEM_MESSAGE>",
		ts, sender, body)
	return jsonObj(t, map[string]any{
		"step_index": step,
		"source":     "SYSTEM",
		"type":       "SYSTEM_MESSAGE",
		"status":     "DONE",
		"created_at": createdAt,
		"content":    content,
	})
}

func backgroundStartContent(taskID, description string) string {
	return fmt.Sprintf(
		"Created At: 2026-12-15T07:25:08+07:00\nTool is running as a background task with task id: %s\nTask Description: %s\nTask logs are available at: file:///tmp/task.log",
		taskID, description)
}

func subagentStartContent(conversationID string) string {
	return fmt.Sprintf(
		"Created At: x\nCompleted At: y\nCreated the following subagent:\n{\n  \"conversationId\":  %q,\n  \"logAbsoluteUri\":  \"file:///x\",\n  \"workspaceUris\":  []\n}\nThe subagent will send you a message when it has completed its task or requires guidance.",
		conversationID)
}

func TestBackgroundShellTask(t *testing.T) {
	path := writeLines(t,
		toolCallLine(t, 0, "2026-12-15T00:25:00Z", "run_command", map[string]any{
			"CommandLine": `grep -rn "codexModelEfforts" web/`,
			"toolSummary": "grep codexModelEfforts",
		}),
		genericLine(t, 1, "2026-12-15T00:25:08Z", "RUNNING",
			backgroundStartContent("84cae33e/task-106", `grep -rn "codexModelEfforts" web/`)),
	)
	tr := Open(path, "/work")
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	tool, ok := itemByID(items, "s0-t0")
	if !ok {
		t.Fatalf("tool missing: %v", idsOf(items))
	}
	if tool.ToolUseID != "s0-t0" {
		t.Errorf("tool ToolUseID = %q, want s0-t0", tool.ToolUseID)
	}
	if tool.Status != "done" || tool.Summary == nil || tool.Summary.Meta != "background" {
		t.Errorf("tool = %+v", tool)
	}

	meta := tr.Meta()
	if len(meta.Tasks) != 1 {
		t.Fatalf("tasks = %+v", meta.Tasks)
	}
	task := meta.Tasks[0]
	if task.ID != "84cae33e/task-106" || task.Kind != "shell" || task.ToolUseID != "s0-t0" {
		t.Errorf("task = %+v", task)
	}
	if task.Title != "grep codexModelEfforts" || task.Status != "running" || task.Started != "2026-12-15T00:25:08Z" || task.Ended != "" {
		t.Errorf("task = %+v", task)
	}

	appendLines(t, path, systemMessageLine(t, 2, "2026-12-15T00:25:15Z", "2026-12-15T00:25:15Z", "84cae33e/task-106",
		"Task id \"84cae33e/task-106\" finished with result:\nDuration: 5s\nCommand exited with code 0.\n\nCommand output:\nweb/x.go:1: foo\n\nLog: file:///tmp/task.log"))
	items, metaChanged, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Errorf("system message produced items: %v", idsOf(items))
	}
	if !metaChanged {
		t.Errorf("metaChanged = false, want true")
	}
	task = tr.Meta().Tasks[0]
	if task.Status != "completed" || task.Summary != "5s · exit code 0" || task.Ended != "2026-12-15T00:25:15Z" {
		t.Errorf("task = %+v", task)
	}
}

func TestBackgroundTaskFailed(t *testing.T) {
	path := writeLines(t,
		toolCallLine(t, 0, "2026-12-15T00:00:00Z", "run_command", map[string]any{"CommandLine": "false"}),
		genericLine(t, 1, "2026-12-15T00:00:01Z", "RUNNING", backgroundStartContent("t-fail", "false")),
	)
	tr := Open(path, "/work")
	if _, _, err := tr.Poll(); err != nil {
		t.Fatal(err)
	}
	appendLines(t, path, systemMessageLine(t, 2, "2026-12-15T00:00:05Z", "2026-12-15T00:00:05Z", "t-fail",
		"Task id \"t-fail\" finished with result:\nDuration: 4m8s\nCommand exited with code 1.\n\nCommand output:\nboom\n\nLog: file:///tmp/task.log"))
	if _, _, err := tr.Poll(); err != nil {
		t.Fatal(err)
	}
	task := tr.Meta().Tasks[0]
	if task.Status != "failed" || task.Summary != "4m8s · exit code 1" {
		t.Errorf("task = %+v", task)
	}
}

func TestBackgroundTaskCanceled(t *testing.T) {
	path := writeLines(t,
		toolCallLine(t, 0, "2026-12-15T00:00:00Z", "run_command", map[string]any{"CommandLine": "sleep 100"}),
		genericLine(t, 1, "2026-12-15T00:00:01Z", "RUNNING", backgroundStartContent("t-cancel", "sleep 100")),
	)
	tr := Open(path, "/work")
	if _, _, err := tr.Poll(); err != nil {
		t.Fatal(err)
	}
	appendLines(t, path, systemMessageLine(t, 2, "2026-12-15T00:00:05Z", "2026-12-15T00:00:05Z", "t-cancel",
		"Task id \"t-cancel\" was canceled with result:\nTool execution was canceled\nLog: file:///tmp/task.log"))
	if _, _, err := tr.Poll(); err != nil {
		t.Fatal(err)
	}
	task := tr.Meta().Tasks[0]
	if task.Status != "killed" || task.Summary != "canceled" || task.Ended != "2026-12-15T00:00:05Z" {
		t.Errorf("task = %+v", task)
	}
}

func TestBackgroundTaskStillRunning(t *testing.T) {
	path := writeLines(t,
		toolCallLine(t, 0, "2026-12-15T00:00:00Z", "run_command", map[string]any{"CommandLine": "sleep 100"}),
		genericLine(t, 1, "2026-12-15T00:00:01Z", "RUNNING", backgroundStartContent("t-run", "sleep 100")),
	)
	tr := Open(path, "/work")
	if _, _, err := tr.Poll(); err != nil {
		t.Fatal(err)
	}
	appendLines(t, path, systemMessageLine(t, 2, "2026-12-15T00:01:01Z", "2026-12-15T00:01:01Z", "t-run",
		"Background command is still running after 60s: sleep 100"))
	_, metaChanged, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	if metaChanged {
		t.Errorf("metaChanged = true, want false")
	}
	task := tr.Meta().Tasks[0]
	if task.Status != "running" || task.Summary != "" || task.Ended != "" {
		t.Errorf("task = %+v", task)
	}
}

func TestBackgroundTasksServerRestart(t *testing.T) {
	path := writeLines(t,
		toolCallLine(t, 0, "2026-12-15T00:00:00Z", "run_command", map[string]any{"CommandLine": "sleep 100", "toolSummary": "sleep"}),
		genericLine(t, 1, "2026-12-15T00:00:01Z", "RUNNING", backgroundStartContent("t-shell", "sleep 100")),
		toolCallLine(t, 2, "2026-12-15T00:00:02Z", "schedule", map[string]any{"DurationSeconds": 12, "Prompt": "check sessions"}),
		genericLine(t, 3, "2026-12-15T00:00:03Z", "RUNNING", backgroundStartContent("t-timer", "Timer: 12s, Prompt: check sessions")),
	)
	tr := Open(path, "/work")
	if _, _, err := tr.Poll(); err != nil {
		t.Fatal(err)
	}
	appendLines(t, path,
		systemMessageLine(t, 4, "2026-12-15T00:00:10Z", "2026-12-15T00:00:10Z", "t-shell",
			"Task id \"t-shell\" finished with result:\nDuration: 5s\nCommand exited with code 0.\n\nLog: file:///tmp/task.log"),
		systemMessageLine(t, 5, "2026-12-15T00:00:20Z", "2026-12-15T00:00:20Z", "system",
			"[Notice] All your subagents and background tasks have been stopped due to server restart. Please re-run them."),
	)
	if _, _, err := tr.Poll(); err != nil {
		t.Fatal(err)
	}
	tasks := tr.Meta().Tasks
	if len(tasks) != 2 {
		t.Fatalf("tasks = %+v", tasks)
	}
	if tasks[0].ID != "t-shell" || tasks[0].Status != "completed" || tasks[0].Summary != "5s · exit code 0" || tasks[0].Ended != "2026-12-15T00:00:10Z" {
		t.Errorf("finished task = %+v", tasks[0])
	}
	if tasks[1].ID != "t-timer" || tasks[1].Status != "killed" || tasks[1].Summary != "stopped by server restart" || tasks[1].Ended != "2026-12-15T00:00:20Z" {
		t.Errorf("running task = %+v", tasks[1])
	}
}

func TestScheduleTimerTask(t *testing.T) {
	path := writeLines(t,
		toolCallLine(t, 0, "2026-12-15T00:00:00Z", "schedule", map[string]any{
			"DurationSeconds": 12,
			"Prompt":          "Check sessions.json after restore",
		}),
		genericLine(t, 1, "2026-12-15T00:00:01Z", "RUNNING",
			backgroundStartContent("timer-1", "Timer: 12s, Prompt: Check sessions.json after restore")),
	)
	tr := Open(path, "/work")
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	tool, ok := itemByID(items, "s0-t0")
	if !ok {
		t.Fatalf("tool missing: %v", idsOf(items))
	}
	if tool.ToolUseID != "s0-t0" || tool.Name != "schedule" {
		t.Errorf("tool = %+v", tool)
	}
	task := tr.Meta().Tasks[0]
	if task.ID != "timer-1" || task.Kind != "other" || task.Title != "Timer: 12s, Prompt: Check sessions.json after restore" ||
		task.ToolUseID != "s0-t0" || task.Status != "running" {
		t.Errorf("task = %+v", task)
	}

	appendLines(t, path, systemMessageLine(t, 2, "2026-12-15T00:00:13Z", "2026-12-15T00:00:13Z", "timer-1",
		"Check sessions.json after restore"))
	if _, _, err := tr.Poll(); err != nil {
		t.Fatal(err)
	}
	task = tr.Meta().Tasks[0]
	if task.Status != "completed" || task.Summary != "Check sessions.json after restore" || task.Ended != "2026-12-15T00:00:13Z" {
		t.Errorf("task = %+v", task)
	}
}

func TestInvokeSubagentTask(t *testing.T) {
	subagentResult := "Created At: x\nCompleted At: y\nCreated the following subagent:\n{\n  \"conversationId\":  \"373682ee-ee36-4179-bef1-289679aa741a\",\n  \"logAbsoluteUri\":  \"file:///x\",\n  \"workspaceUris\":  [\n    \"file:///Users/x/sxored\"\n  ]\n}\nThe subagent will send you a message when it has completed its task or requires guidance."
	path := writeLines(t,
		toolCallLine(t, 0, "2026-12-15T00:00:00Z", "invoke_subagent", map[string]any{
			"Prompt":   "research something",
			"Role":     "researcher",
			"TypeName": "research",
		}),
		genericLine(t, 1, "2026-12-15T00:00:01Z", "DONE", subagentResult),
	)
	tr := Open(path, "/work")
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	tool, ok := itemByID(items, "s0-t0")
	if !ok {
		t.Fatalf("tool missing: %v", idsOf(items))
	}
	if tool.ToolUseID != "s0-t0" || tool.Name != "invoke_subagent" {
		t.Errorf("tool = %+v", tool)
	}
	task := tr.Meta().Tasks[0]
	if task.ID != "373682ee-ee36-4179-bef1-289679aa741a" || task.Kind != "agent" ||
		task.Title != "researcher" || task.AgentType != "research" ||
		task.ToolUseID != "s0-t0" || task.Status != "running" {
		t.Errorf("task = %+v", task)
	}

	appendLines(t, path, systemMessageLine(t, 2, "2026-12-15T00:00:10Z", "2026-12-15T00:00:10Z",
		"373682ee-ee36-4179-bef1-289679aa741a", "First line of report\n\nSecond line"))
	if _, _, err := tr.Poll(); err != nil {
		t.Fatal(err)
	}
	task = tr.Meta().Tasks[0]
	if task.Status != "completed" || task.Summary != "First line of report" || task.Ended != "2026-12-15T00:00:10Z" {
		t.Errorf("task = %+v", task)
	}
}

func TestMetaTasksDoesNotAliasReader(t *testing.T) {
	path := writeLines(t,
		toolCallLine(t, 0, "2026-12-15T00:00:00Z", "run_command", map[string]any{"CommandLine": "sleep 100"}),
		genericLine(t, 1, "2026-12-15T00:00:01Z", "RUNNING", backgroundStartContent("t-copy", "sleep 100")),
	)
	tr := Open(path, "/work")
	if _, _, err := tr.Poll(); err != nil {
		t.Fatal(err)
	}
	meta := tr.Meta()
	meta.Tasks[0].Status = "mutated"
	meta.Tasks[0].Title = "mutated"
	again := tr.Meta()
	if again.Tasks[0].Status != "running" || again.Tasks[0].Title != "sleep 100" {
		t.Errorf("reader state was mutated through Meta: %+v", again.Tasks[0])
	}
}

func TestSystemMessageIgnoredWithoutHeaders(t *testing.T) {
	path := writeLines(t,
		jsonObj(t, map[string]any{
			"step_index": 0,
			"source":     "SYSTEM",
			"type":       "SYSTEM_MESSAGE",
			"status":     "DONE",
			"created_at": "2026-12-15T00:00:00Z",
			"content":    "The following system message was injected by a SessionStart hook.",
		}),
	)
	tr := Open(path, "/work")
	items, metaChanged, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 || metaChanged || tr.Meta().UnknownLines != 0 {
		t.Errorf("items = %v metaChanged = %v unknown = %d", idsOf(items), metaChanged, tr.Meta().UnknownLines)
	}
}

func TestUserTextWithoutRequestTag(t *testing.T) {
	path := writeLines(t,
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-10T00:00:00Z","content":"hello\n<ADDITIONAL_METADATA>\nmeta\n</ADDITIONAL_METADATA>"}`,
	)
	tr := Open(path, "/work")
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	user, _ := itemByID(items, "s0")
	if user.Text != "hello" {
		t.Errorf("text = %q, want %q", user.Text, "hello")
	}
}

func TestBackgroundTaskFinishedWithError(t *testing.T) {
	path := writeLines(t,
		toolCallLine(t, 0, "2026-12-15T00:00:00Z", "run_command", map[string]any{"CommandLine": "boom"}),
		genericLine(t, 1, "2026-12-15T00:00:01Z", "RUNNING", backgroundStartContent("t-err", "boom")),
	)
	tr := Open(path, "/work")
	if _, _, err := tr.Poll(); err != nil {
		t.Fatal(err)
	}
	appendLines(t, path, systemMessageLine(t, 2, "2026-12-15T00:00:05Z", "2026-12-15T00:00:05Z", "t-err",
		"Task id \"t-err\" finished with error: command failed\nDetails: more"))
	if _, _, err := tr.Poll(); err != nil {
		t.Fatal(err)
	}
	task := tr.Meta().Tasks[0]
	if task.Status != "failed" || task.Summary != "command failed" || task.Ended != "2026-12-15T00:00:05Z" {
		t.Errorf("task = %+v", task)
	}
}

func TestBackgroundTaskCancelledDoubleL(t *testing.T) {
	path := writeLines(t,
		toolCallLine(t, 0, "2026-12-15T00:00:00Z", "run_command", map[string]any{"CommandLine": "sleep 100"}),
		genericLine(t, 1, "2026-12-15T00:00:01Z", "RUNNING", backgroundStartContent("t-cancel2", "sleep 100")),
	)
	tr := Open(path, "/work")
	if _, _, err := tr.Poll(); err != nil {
		t.Fatal(err)
	}
	appendLines(t, path, systemMessageLine(t, 2, "2026-12-15T00:00:05Z", "2026-12-15T00:00:05Z", "t-cancel2",
		"Task id \"t-cancel2\" was cancelled with result:\nTool execution was cancelled\nLog: file:///tmp/task.log"))
	if _, _, err := tr.Poll(); err != nil {
		t.Fatal(err)
	}
	task := tr.Meta().Tasks[0]
	if task.Status != "killed" || task.Summary != "canceled" || task.Ended != "2026-12-15T00:00:05Z" {
		t.Errorf("task = %+v", task)
	}
}

func TestBackgroundTaskUnknownAction(t *testing.T) {
	path := writeLines(t,
		toolCallLine(t, 0, "2026-12-15T00:00:00Z", "run_command", map[string]any{"CommandLine": "sleep 100"}),
		genericLine(t, 1, "2026-12-15T00:00:01Z", "RUNNING", backgroundStartContent("t-timeout", "sleep 100")),
	)
	tr := Open(path, "/work")
	if _, _, err := tr.Poll(); err != nil {
		t.Fatal(err)
	}
	appendLines(t, path, systemMessageLine(t, 2, "2026-12-15T00:00:05Z", "2026-12-15T00:00:05Z", "t-timeout",
		"Task id \"t-timeout\" timed out\nmore detail"))
	if _, _, err := tr.Poll(); err != nil {
		t.Fatal(err)
	}
	task := tr.Meta().Tasks[0]
	if task.Status != "failed" || task.Summary != "timed out" || task.Ended != "2026-12-15T00:00:05Z" {
		t.Errorf("task = %+v", task)
	}
}

func TestManageSubagentsKill(t *testing.T) {
	const killedID = "373682ee-ee36-4179-bef1-289679aa741a"
	path := writeLines(t,
		toolCallLine(t, 0, "2026-12-15T00:00:00Z", "invoke_subagent", map[string]any{
			"Prompt":   "research something",
			"Role":     "researcher",
			"TypeName": "research",
		}),
		genericLine(t, 1, "2026-12-15T00:00:01Z", "DONE", subagentStartContent(killedID)),
		toolCallLine(t, 2, "2026-12-15T00:00:02Z", "run_command", map[string]any{"CommandLine": "sleep 100"}),
		genericLine(t, 3, "2026-12-15T00:00:03Z", "RUNNING", backgroundStartContent("t-shell", "sleep 100")),
		toolCallLine(t, 4, "2026-12-15T00:00:04Z", "manage_subagents", map[string]any{
			"Action":          "kill",
			"ConversationIds": []string{killedID},
		}),
		genericLine(t, 5, "2026-12-15T00:00:07Z", "DONE", "Created At: x\nCompleted At: y\nKilled subagent."),
	)
	tr := Open(path, "/work")
	if _, _, err := tr.Poll(); err != nil {
		t.Fatal(err)
	}
	tasks := tr.Meta().Tasks
	if len(tasks) != 2 {
		t.Fatalf("tasks = %+v", tasks)
	}
	if tasks[0].ID != killedID || tasks[0].Status != "killed" || tasks[0].Summary != "killed" || tasks[0].Ended != "2026-12-15T00:00:07Z" {
		t.Errorf("killed task = %+v", tasks[0])
	}
	if tasks[1].ID != "t-shell" || tasks[1].Status != "running" || tasks[1].Summary != "" || tasks[1].Ended != "" {
		t.Errorf("other task = %+v", tasks[1])
	}
}

func TestManageSubagentsKillAll(t *testing.T) {
	const (
		runningID   = "373682ee-ee36-4179-bef1-289679aa741a"
		completedID = "44444444-4444-4444-4444-444444444444"
	)
	path := writeLines(t,
		toolCallLine(t, 0, "2026-12-15T00:00:00Z", "invoke_subagent", map[string]any{"Role": "running"}),
		genericLine(t, 1, "2026-12-15T00:00:01Z", "DONE", subagentStartContent(runningID)),
		toolCallLine(t, 2, "2026-12-15T00:00:02Z", "invoke_subagent", map[string]any{"Role": "finished"}),
		genericLine(t, 3, "2026-12-15T00:00:03Z", "DONE", subagentStartContent(completedID)),
		systemMessageLine(t, 4, "2026-12-15T00:00:04Z", "2026-12-15T00:00:04Z", completedID, "done report"),
		toolCallLine(t, 5, "2026-12-15T00:00:05Z", "run_command", map[string]any{"CommandLine": "sleep 100"}),
		genericLine(t, 6, "2026-12-15T00:00:06Z", "RUNNING", backgroundStartContent("t-shell", "sleep 100")),
		toolCallLine(t, 7, "2026-12-15T00:00:07Z", "manage_subagents", map[string]any{"Action": "kill_all"}),
		genericLine(t, 8, "2026-12-15T00:00:10Z", "DONE", "Created At: x\nCompleted At: y\nKilled all subagents."),
	)
	tr := Open(path, "/work")
	if _, _, err := tr.Poll(); err != nil {
		t.Fatal(err)
	}
	tasks := tr.Meta().Tasks
	if len(tasks) != 3 {
		t.Fatalf("tasks = %+v", tasks)
	}
	if tasks[0].ID != runningID || tasks[0].Status != "killed" || tasks[0].Summary != "killed" || tasks[0].Ended != "2026-12-15T00:00:10Z" {
		t.Errorf("running agent = %+v", tasks[0])
	}
	if tasks[1].ID != completedID || tasks[1].Status != "completed" || tasks[1].Summary != "done report" {
		t.Errorf("completed agent = %+v", tasks[1])
	}
	if tasks[2].ID != "t-shell" || tasks[2].Status != "running" || tasks[2].Summary != "" || tasks[2].Ended != "" {
		t.Errorf("shell task = %+v", tasks[2])
	}
}

func TestSendMessageRevivesCompletedSubagent(t *testing.T) {
	const subagentID = "373682ee-ee36-4179-bef1-289679aa741a"
	path := writeLines(t,
		toolCallLine(t, 0, "2026-12-15T00:00:00Z", "invoke_subagent", map[string]any{"Role": "researcher"}),
		genericLine(t, 1, "2026-12-15T00:00:01Z", "DONE", subagentStartContent(subagentID)),
		systemMessageLine(t, 2, "2026-12-15T00:00:10Z", "2026-12-15T00:00:10Z", subagentID, "First line of report"),
		toolCallLine(t, 3, "2026-12-15T00:00:11Z", "send_message", map[string]any{
			"Message":   "keep going",
			"Recipient": subagentID,
		}),
		genericLine(t, 4, "2026-12-15T00:00:12Z", "DONE", "Created At: x\nCompleted At: y\nMessage sent."),
	)
	tr := Open(path, "/work")
	if _, _, err := tr.Poll(); err != nil {
		t.Fatal(err)
	}
	task := tr.Meta().Tasks[0]
	if task.ID != subagentID || task.Status != "running" || task.Ended != "" || task.Summary != "" {
		t.Errorf("task = %+v", task)
	}
}

func TestSendMessageKilledSubagentUnchanged(t *testing.T) {
	const subagentID = "373682ee-ee36-4179-bef1-289679aa741a"
	path := writeLines(t,
		toolCallLine(t, 0, "2026-12-15T00:00:00Z", "invoke_subagent", map[string]any{"Role": "researcher"}),
		genericLine(t, 1, "2026-12-15T00:00:01Z", "DONE", subagentStartContent(subagentID)),
		systemMessageLine(t, 2, "2026-12-15T00:00:10Z", "2026-12-15T00:00:10Z", subagentID,
			fmt.Sprintf("Task id %q was cancelled with result:\nTool execution was cancelled\nLog: file:///tmp/task.log", subagentID)),
		toolCallLine(t, 3, "2026-12-15T00:00:11Z", "send_message", map[string]any{
			"Message":   "wake up",
			"Recipient": subagentID,
		}),
		genericLine(t, 4, "2026-12-15T00:00:12Z", "DONE", "Created At: x\nCompleted At: y\nFailed to send."),
	)
	tr := Open(path, "/work")
	if _, _, err := tr.Poll(); err != nil {
		t.Fatal(err)
	}
	task := tr.Meta().Tasks[0]
	if task.ID != subagentID || task.Status != "killed" || task.Summary != "canceled" || task.Ended != "2026-12-15T00:00:10Z" {
		t.Errorf("task = %+v", task)
	}
}

func TestTrimKeepsOlderRunningTask(t *testing.T) {
	tr := Open("", "/work")
	tr.addTask(claudechat.Task{
		ID:      "old-running",
		Kind:    "shell",
		Status:  "running",
		Started: "2026-12-15T00:00:00Z",
	})
	for i := 0; i < maxTasks+5; i++ {
		tr.addTask(claudechat.Task{
			ID:      fmt.Sprintf("done-%d", i),
			Kind:    "shell",
			Status:  "completed",
			Started: fmt.Sprintf("2026-12-15T00:%02d:00Z", i+1),
		})
	}
	tasks := tr.Meta().Tasks
	if len(tasks) != maxTasks {
		t.Fatalf("len(tasks) = %d, want %d", len(tasks), maxTasks)
	}
	found := false
	for _, task := range tasks {
		if task.ID == "old-running" {
			found = true
		}
		if task.ID == "done-0" {
			t.Errorf("oldest finished task survived: %+v", tasks)
		}
	}
	if !found {
		t.Errorf("old-running task was dropped: %+v", tasks)
	}
}
