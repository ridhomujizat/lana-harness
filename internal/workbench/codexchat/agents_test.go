package codexchat

import (
	"strings"
	"testing"
)

// TestBackgroundSubagentFixture reads the anonymized rollout excerpt with two
// background shells and a spawned sub-agent: the shell tasks reach meta.Tasks
// with running and failed states, the sub-agent task completes through the
// collaboration item, and the spawn_agent row points at the child thread.
func TestBackgroundSubagentFixture(t *testing.T) {
	tr, items := pollFixture(t, "background-subagent.jsonl")

	if got := tr.Meta().UnknownLines; got != 0 {
		t.Errorf("unknown lines = %d, want 0", got)
	}
	tasks := tr.Meta().Tasks
	if len(tasks) != 3 {
		t.Fatalf("tasks = %+v, want 3", tasks)
	}
	var running, failed, agentFound bool
	for _, task := range tasks {
		switch task.ID {
		case "4242":
			running = true
			if task.Kind != "shell" || task.ToolUseID != "call_bg1" || task.Title != "npm run dev" ||
				task.Status != "running" || task.Started != "2026-12-18T09:59:02.100Z" || task.Ended != "" {
				t.Errorf("running task = %+v", task)
			}
		case "4243":
			failed = true
			if task.Kind != "shell" || task.ToolUseID != "call_bg2" || task.Title != "go test ./..." ||
				task.Status != "failed" || task.Summary != "2s · exit code 1" ||
				task.Ended != "2026-12-18T09:59:05.000Z" {
				t.Errorf("failed task = %+v", task)
			}
		case "66666666-6666-6666-6666-666666666666":
			agentFound = true
			if task.Kind != "agent" || task.ToolUseID != "call_spawn" || task.Title != "docs" ||
				task.AgentType != "agent" || task.Status != "completed" ||
				task.Summary != "Docs look consistent. Two endpoints documented." {
				t.Errorf("agent task = %+v", task)
			}
			if task.Started != "2026-12-18T09:59:07.000Z" || task.Ended != "2026-12-18T10:00:05.000Z" {
				t.Errorf("agent task times = %q %q", task.Started, task.Ended)
			}
		}
	}
	if !running || !failed || !agentFound {
		t.Fatalf("tasks = %+v, want a running shell, a failed shell and the agent", tasks)
	}

	var bg1Item, bg2Item, spawnItem bool
	for _, it := range items {
		if it.Kind != "tool" {
			continue
		}
		switch it.ToolUseID {
		case "call_bg1":
			bg1Item = true
			if it.Name != "exec" || it.Summary == nil || it.Summary.Target != "npm run dev" ||
				it.Result == nil || !strings.Contains(it.Result.Text, `"chunk_id":"c1"`) {
				t.Errorf("background shell 1 item = %+v", it)
			}
		case "call_bg2":
			bg2Item = true
			if it.Name != "exec" || it.Summary == nil || it.Summary.Target != "go test ./..." ||
				it.Result == nil || !strings.Contains(it.Result.Text, `"chunk_id":"c2"`) {
				t.Errorf("background shell 2 item = %+v", it)
			}
		case "call_spawn":
			spawnItem = true
			if it.Name != "spawn_agent" || it.Status != "done" {
				t.Errorf("spawn item = %+v", it)
			}
			if it.Summary == nil || it.Summary.Verb != "Subagent" || it.Summary.Target != "docs" {
				t.Errorf("spawn summary = %+v", it.Summary)
			}
			if it.Agent == nil || it.Agent.AgentID != "66666666-6666-6666-6666-666666666666" ||
				it.Agent.AgentType != "agent" || !it.Agent.Background {
				t.Errorf("spawn agent ref = %+v", it.Agent)
			}
			if it.Result == nil || !strings.Contains(it.Result.Text, `"task_name":"/root/docs"`) {
				t.Errorf("spawn result = %+v", it.Result)
			}
		}
	}
	if !bg1Item || !bg2Item || !spawnItem {
		t.Fatalf("tools missing: bg1=%v bg2=%v spawn=%v", bg1Item, bg2Item, spawnItem)
	}
}

// TestSubagentChildFixture reads the child thread's own rollout: its model,
// step and final answer.
func TestSubagentChildFixture(t *testing.T) {
	tr, items := pollFixture(t, "subagent-child.jsonl")
	if meta := tr.Meta(); meta.Model != "gpt-6.2-astra" {
		t.Fatalf("child model = %q", meta.Model)
	}
	tool, ok := toolByTarget(items, "cat docs/api.md")
	if !ok || tool.Kind != "tool" || tool.Status != "done" || tool.Result == nil ||
		!strings.Contains(tool.Result.Text, "/v1/workbench/sessions") {
		t.Fatalf("child tool = %+v ok=%v", tool, ok)
	}
	assistant, ok := firstOfKind(items, "assistant")
	if !ok || assistant.Text != "Docs match the API. Two endpoints documented." {
		t.Fatalf("child assistant = %+v ok=%v", assistant, ok)
	}
}

// TestSubAgentActivityCompleted covers the activity event ending a spawned
// sub-agent without a collaboration state item.
func TestSubAgentActivityCompleted(t *testing.T) {
	path := writeTaskRollout(t,
		`{"timestamp":"2026-12-18T09:59:06.000Z","ordinal":0,"type":"response_item","payload":{"type":"function_call","namespace":"collaboration","name":"spawn_agent","call_id":"call_s","arguments":"{\"task_name\":\"docs\",\"message\":\"Check\"}"}}`,
		`{"timestamp":"2026-12-18T09:59:07.000Z","ordinal":1,"type":"event_msg","payload":{"type":"sub_agent_activity","event_id":"evt-1","agent_thread_id":"77777777-7777-7777-7777-777777777777","agent_path":"/root/docs","kind":"started"}}`,
		`{"timestamp":"2026-12-18T09:59:08.000Z","ordinal":2,"type":"event_msg","payload":{"type":"sub_agent_activity","event_id":"evt-2","agent_thread_id":"77777777-7777-7777-7777-777777777777","agent_path":"/root/docs","kind":"completed"}}`,
	)
	tr := Open(path, "")
	items, _ := pollReader(t, tr)
	tasks := tr.Meta().Tasks
	if len(tasks) != 1 || tasks[0].ID != "77777777-7777-7777-7777-777777777777" ||
		tasks[0].Status != "completed" || tasks[0].Ended != "2026-12-18T09:59:08.000Z" {
		t.Fatalf("tasks = %+v", tasks)
	}
	if tool, ok := toolByTarget(items, "docs"); !ok || tool.Agent == nil ||
		tool.Agent.AgentID != "77777777-7777-7777-7777-777777777777" {
		t.Fatalf("spawn tool = %+v ok=%v", tool, ok)
	}
}
