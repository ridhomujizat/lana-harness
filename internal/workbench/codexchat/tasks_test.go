package codexchat

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

func writeTaskRollout(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatalf("write rollout: %v", err)
	}
	return path
}

func appendRollout(t *testing.T, path string, lines ...string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("open rollout: %v", err)
	}
	if _, err := f.WriteString(strings.Join(lines, "\n") + "\n"); err != nil {
		_ = f.Close()
		t.Fatalf("append rollout: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close rollout: %v", err)
	}
}

func pollReader(t *testing.T, tr *Transcript) ([]claudechat.Item, bool) {
	t.Helper()
	items, metaChanged, err := tr.Poll()
	if err != nil {
		t.Fatalf("poll: %v", err)
	}
	return items, metaChanged
}

func TestBackgroundTaskRunningThenCompleted(t *testing.T) {
	path := writeTaskRollout(t,
		`{"timestamp":"2026-12-15T02:38:17.000Z","ordinal":0,"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"call_t1","input":"text(await tools.exec_command({cmd:\"go test ./...\", yield_time_ms:1000}))"}}`,
		`{"timestamp":"2026-12-15T02:38:17.100Z","ordinal":1,"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"call_t1","output":[{"type":"input_text","text":"Script completed\nWall time 1.2 seconds\nOutput:\n"},{"type":"input_text","text":"{\"chunk_id\":\"154983\",\"wall_time_seconds\":1.000405625,\"session_id\":13353,\"original_token_count\":0,\"output\":\"\"}"}]}}`,
	)
	tr := Open(path, "")
	_, _ = pollReader(t, tr)

	tasks := tr.Meta().Tasks
	if len(tasks) != 1 {
		t.Fatalf("tasks = %+v, want 1", tasks)
	}
	task := tasks[0]
	if task.ID != "13353" || task.Kind != "shell" || task.Title != "go test ./..." || task.ToolUseID != "call_t1" || task.Status != "running" || task.Started != "2026-12-15T02:38:17.100Z" {
		t.Errorf("task = %+v", task)
	}

	appendRollout(t, path,
		`{"timestamp":"2026-12-15T02:38:19.342Z","ordinal":2,"type":"event_msg","payload":{"type":"item_completed","thread_id":"th","turn_id":"tu","item":{"type":"CommandExecution","id":"exec-t1","process_id":"13353","command":["/bin/zsh","-lc","go test ./..."],"cwd":"file:///w","source":"unified_exec_startup","status":"completed","aggregated_output":"ok","exit_code":0,"duration":{"secs":2,"nanos":885365208}},"started_at_ms":1797302296457,"completed_at_ms":1797302299342}}`,
	)
	_, metaChanged := pollReader(t, tr)
	if !metaChanged {
		t.Error("metaChanged = false, want true")
	}
	tasks = tr.Meta().Tasks
	if len(tasks) != 1 {
		t.Fatalf("tasks = %+v, want 1", tasks)
	}
	task = tasks[0]
	if task.Status != "completed" || task.Summary != "3s · exit code 0" || task.Ended != "2026-12-15T02:38:19.342Z" {
		t.Errorf("task = %+v", task)
	}

	_, metaChanged = pollReader(t, tr)
	if metaChanged {
		t.Error("metaChanged = true on an unchanged poll")
	}

	m := tr.Meta()
	m.Tasks[0].Status = "mutated"
	m.Tasks = append(m.Tasks, claudechat.Task{ID: "extra"})
	got := tr.Meta().Tasks
	if len(got) != 1 || got[0].Status != "completed" {
		t.Errorf("Meta().Tasks mutation leaked: %+v", got)
	}
}

func TestBackgroundTaskMultiCommand(t *testing.T) {
	path := writeTaskRollout(t,
		`{"timestamp":"2026-12-15T02:40:00.000Z","ordinal":0,"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"call_m","input":"text(await tools.exec_command({cmd:\"echo one\", yield_time_ms:1000}));\ntext(await tools.exec_command({cmd:\"sleep 5\", yield_time_ms:1000}))"}}`,
		`{"timestamp":"2026-12-15T02:40:00.100Z","ordinal":1,"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"call_m","output":[{"type":"input_text","text":"Script completed\nWall time 1.2 seconds\nOutput:\n"},{"type":"input_text","text":"{\"chunk_id\":\"c1\",\"session_id\":111}"},{"type":"input_text","text":"{\"chunk_id\":\"c2\",\"session_id\":222,\"exit_code\":0}"}]}}`,
	)
	tr := Open(path, "")
	_, _ = pollReader(t, tr)

	tasks := tr.Meta().Tasks
	if len(tasks) != 1 {
		t.Fatalf("tasks = %+v, want 1", tasks)
	}
	task := tasks[0]
	if task.ID != "111" || task.Title != "echo one" || task.ToolUseID != "" || task.Status != "running" {
		t.Errorf("task = %+v", task)
	}
}

func TestBackgroundTaskFailedAndFallbackTitle(t *testing.T) {
	path := writeTaskRollout(t,
		`{"timestamp":"2026-12-15T02:41:00.000Z","ordinal":0,"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"call_f","input":"text(await tools.exec_command({cmd:\"make build\", yield_time_ms:1000}));\ntext(await tools.exec_command({cmd:\"make test\", yield_time_ms:1000}))"}}`,
		`{"timestamp":"2026-12-15T02:41:00.100Z","ordinal":1,"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"call_f","output":[{"type":"input_text","text":"Script completed\nWall time 1.2 seconds\nOutput:\n"},{"type":"input_text","text":"{\"chunk_id\":\"c1\",\"session_id\":500}"}]}}`,
		`{"timestamp":"2026-12-15T02:42:00.000Z","ordinal":2,"type":"event_msg","payload":{"type":"item_completed","thread_id":"th","turn_id":"tu","item":{"type":"CommandExecution","id":"exec-f","process_id":"500","command":["/bin/zsh","-lc","make test"],"status":"failed","exit_code":1,"duration":{"secs":0,"nanos":120000000}}}}`,
	)
	tr := Open(path, "")
	_, _ = pollReader(t, tr)

	tasks := tr.Meta().Tasks
	if len(tasks) != 1 {
		t.Fatalf("tasks = %+v, want 1", tasks)
	}
	task := tasks[0]
	if task.Title != "make test" {
		t.Errorf("title = %q, want make test", task.Title)
	}
	if task.Status != "failed" || task.Summary != "120ms · exit code 1" || task.Ended != "2026-12-15T02:42:00.000Z" {
		t.Errorf("task = %+v", task)
	}
}

func TestBackgroundTaskCellYield(t *testing.T) {
	path := writeTaskRollout(t,
		`{"timestamp":"2026-12-15T02:43:00.000Z","ordinal":0,"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"call_cell","input":"text(await tools.exec_command({cmd:\"npm run dev\", yield_time_ms:1000}))"}}`,
		`{"timestamp":"2026-12-15T02:43:00.100Z","ordinal":1,"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"call_cell","output":"Script running with cell ID 10\nWall time 1.0 seconds\nOutput:\n"}}`,
		`{"timestamp":"2026-12-15T02:43:00.200Z","ordinal":2,"type":"response_item","payload":{"type":"function_call","name":"wait","call_id":"call_wait","arguments":"{\"cell_id\":\"10\",\"yield_time_ms\":1000}"}}`,
		`{"timestamp":"2026-12-15T02:43:00.300Z","ordinal":3,"type":"response_item","payload":{"type":"function_call_output","call_id":"call_wait","output":[{"type":"input_text","text":"{\"chunk_id\":\"c1\",\"session_id\":777}"}]}}`,
	)
	tr := Open(path, "")
	_, _ = pollReader(t, tr)

	tasks := tr.Meta().Tasks
	if len(tasks) != 1 {
		t.Fatalf("tasks = %+v, want 1", tasks)
	}
	task := tasks[0]
	if task.ID != "777" || task.Title != "npm run dev" || task.ToolUseID != "call_cell" || task.Status != "running" {
		t.Errorf("task = %+v", task)
	}
}

func TestBackgroundTaskCompletedBeforeRunning(t *testing.T) {
	path := writeTaskRollout(t,
		`{"timestamp":"2026-12-15T02:44:00.000Z","ordinal":0,"type":"event_msg","payload":{"type":"item_completed","thread_id":"th","turn_id":"tu","item":{"type":"CommandExecution","id":"exec-u","process_id":"900","command":["/bin/zsh","-lc","true"],"status":"completed","exit_code":0,"duration":{"secs":1,"nanos":0}}}}`,
	)
	tr := Open(path, "")
	_, _ = pollReader(t, tr)
	if tasks := tr.Meta().Tasks; len(tasks) != 0 {
		t.Fatalf("tasks = %+v, want none", tasks)
	}

	appendRollout(t, path,
		`{"timestamp":"2026-12-15T02:44:01.000Z","ordinal":1,"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"call_u","input":"text(await tools.exec_command({cmd:\"true\", yield_time_ms:1000}))"}}`,
		`{"timestamp":"2026-12-15T02:44:01.100Z","ordinal":2,"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"call_u","output":[{"type":"input_text","text":"{\"chunk_id\":\"c1\",\"session_id\":900}"}]}}`,
	)
	_, _ = pollReader(t, tr)
	if tasks := tr.Meta().Tasks; len(tasks) != 0 {
		t.Fatalf("tasks after running chunk = %+v, want none", tasks)
	}
}

func TestItemCompletedNonCommandExecutionIsKnown(t *testing.T) {
	path := writeTaskRollout(t,
		`{"timestamp":"2026-12-15T02:45:00.000Z","ordinal":0,"type":"event_msg","payload":{"type":"item_completed","thread_id":"th","turn_id":"tu","item":{"type":"AgentMessage","id":"msg_1","content":[{"type":"Text","text":"hi"}]}}}`,
	)
	tr := Open(path, "")
	_, _ = pollReader(t, tr)
	if got := tr.Meta().UnknownLines; got != 0 {
		t.Errorf("unknown lines = %d, want 0", got)
	}
}
