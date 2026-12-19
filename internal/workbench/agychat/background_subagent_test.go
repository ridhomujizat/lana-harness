package agychat

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestBackgroundSubagentFixture reads the anonymized excerpt of an agy
// session with a background shell and a spawned sub-agent: both tasks reach
// meta.Tasks and the invoke_subagent row carries the sub-agent ref.
func TestBackgroundSubagentFixture(t *testing.T) {
	tr := Open(filepath.Join("testdata", "transcripts", "background-subagent.jsonl"), "/work")
	items, metaChanged, err := tr.Poll()
	if err != nil {
		t.Fatalf("poll: %v", err)
	}
	if !metaChanged {
		t.Error("metaChanged should be true after the tasks are created")
	}

	tool, ok := itemByID(items, "s1-t0")
	if !ok {
		t.Fatalf("background shell item missing: %v", idsOf(items))
	}
	if tool.Kind != "tool" || tool.Name != "Bash" || tool.ToolUseID != "s1-t0" {
		t.Fatalf("background shell tool = %+v", tool)
	}
	if tool.Summary == nil || tool.Summary.Meta != "background" {
		t.Fatalf("background shell summary = %+v", tool.Summary)
	}
	if tool.Result == nil || !strings.Contains(tool.Result.Text, "Tool is running as a background task") {
		t.Fatalf("background shell result = %+v", tool.Result)
	}

	subagentTool, ok := itemByID(items, "s1-t1")
	if !ok {
		t.Fatalf("subagent item missing: %v", idsOf(items))
	}
	if subagentTool.Kind != "tool" || subagentTool.Name != "invoke_subagent" || subagentTool.ToolUseID != "s1-t1" {
		t.Fatalf("subagent tool = %+v", subagentTool)
	}
	if subagentTool.Agent == nil || subagentTool.Agent.AgentID != "33333333-3333-3333-3333-333333333333" ||
		subagentTool.Agent.AgentType != "research" || !subagentTool.Agent.Background {
		t.Fatalf("subagent ref = %+v", subagentTool.Agent)
	}
	if subagentTool.Summary == nil || subagentTool.Summary.Target != "researcher" {
		t.Fatalf("subagent summary = %+v", subagentTool.Summary)
	}
	if subagentTool.Result == nil || !strings.Contains(subagentTool.Result.Text, "Created the following subagent") {
		t.Fatalf("subagent result = %+v", subagentTool.Result)
	}

	meta := tr.Meta()
	if meta.UnknownLines != 0 {
		t.Errorf("unknown lines = %d, want 0", meta.UnknownLines)
	}
	if len(meta.Tasks) != 2 {
		t.Fatalf("tasks = %+v, want 2", meta.Tasks)
	}
	var shell, agentFound bool
	for _, task := range meta.Tasks {
		switch task.ID {
		case "task-bg-1":
			shell = true
			if task.Kind != "shell" || task.ToolUseID != "s1-t0" || task.Title != "run the tests" ||
				task.Status != "failed" || task.Summary != "5s · exit code 1" {
				t.Errorf("shell task = %+v", task)
			}
			if task.Started != "2026-12-15T00:00:01Z" || task.Ended != "2026-12-15T00:00:08Z" {
				t.Errorf("shell task times = %q %q", task.Started, task.Ended)
			}
		case "33333333-3333-3333-3333-333333333333":
			agentFound = true
			if task.Kind != "agent" || task.ToolUseID != "s1-t1" || task.Title != "researcher" ||
				task.AgentType != "research" || task.Status != "completed" ||
				task.Summary != "Docs match the API. Two endpoints documented." {
				t.Errorf("agent task = %+v", task)
			}
			if task.Started != "2026-12-15T00:00:02Z" || task.Ended != "2026-12-15T00:00:09Z" {
				t.Errorf("agent task times = %q %q", task.Started, task.Ended)
			}
		}
	}
	if !shell || !agentFound {
		t.Fatalf("tasks = %+v, want the shell and the sub-agent task", meta.Tasks)
	}
}

// TestSubagentChildFixture reads the sub-agent's own transcript: its model,
// step and final report.
func TestSubagentChildFixture(t *testing.T) {
	tr := Open(filepath.Join("testdata", "transcripts", "subagent-child.jsonl"), "/work")
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatalf("poll child: %v", err)
	}
	if meta := tr.Meta(); meta.Model != "gemini-4-neon-xhigh" {
		t.Fatalf("child model = %q", meta.Model)
	}
	step, ok := itemByID(items, "s0-t0")
	if !ok || step.Kind != "tool" || step.Name != "Read" || step.Status != "done" {
		t.Fatalf("child step = %+v ok=%v", step, ok)
	}
	if step.Summary == nil || step.Summary.Target != "docs/api.md" {
		t.Errorf("child step summary = %+v", step.Summary)
	}
	report := ""
	for _, it := range items {
		if it.Kind == "assistant" && it.Text != "" {
			report = it.Text
		}
	}
	if report != "Docs match the API. Two endpoints documented." {
		t.Errorf("child report = %q", report)
	}
}
