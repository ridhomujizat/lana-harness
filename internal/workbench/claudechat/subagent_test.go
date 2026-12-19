package claudechat

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestSubagentExcerpt reads the anonymized excerpt of a real Claude Code
// session that launched a background subagent: the Agent tool row points at
// the subagent, its task follows the notification, and the agent-message and
// task-notification envelopes are task metadata rather than chat items
// (REQ-WC-016, REQ-WC-017).
func TestSubagentExcerpt(t *testing.T) {
	tr := Open("testdata/subagent.jsonl", "/work")
	items, metaChanged, err := tr.Poll()
	if err != nil {
		t.Fatalf("poll: %v", err)
	}
	if !metaChanged {
		t.Error("metaChanged should be true after the agent task is created")
	}
	if got, want := idsOf(items), []string{"u1", "m1:0", "a1:0"}; !equalStrings(got, want) {
		t.Fatalf("items = %v, want %v", got, want)
	}
	tool, ok := itemByID(items, "m1:0")
	if !ok {
		t.Fatalf("agent tool missing: %v", idsOf(items))
	}
	if tool.Kind != "tool" || tool.Name != "Agent" || tool.Status != "done" {
		t.Fatalf("agent tool = %+v", tool)
	}
	if tool.Agent == nil || tool.Agent.AgentID != "a79fa8f47f6426f7d" ||
		tool.Agent.AgentType != "dsh-coder" || !tool.Agent.Background {
		t.Fatalf("agent ref = %+v", tool.Agent)
	}
	if tool.Summary == nil || tool.Summary.Target != "dn-api: API client catch-up" {
		t.Fatalf("agent summary = %+v", tool.Summary)
	}
	if tool.Result == nil || !strings.Contains(tool.Result.Text, "Async agent launched successfully") {
		t.Fatalf("agent launch result = %+v", tool.Result)
	}

	meta := tr.Meta()
	task, ok := taskByID(meta.Tasks, "a79fa8f47f6426f7d")
	if !ok {
		t.Fatalf("agent task missing: %+v", meta.Tasks)
	}
	if task.Kind != "agent" || task.ToolUseID != "toolu_agent_1" ||
		task.Title != "dn-api: API client catch-up" || task.AgentType != "dsh-coder" {
		t.Errorf("agent task = %+v", task)
	}
	if task.Status != "completed" || task.Summary != `Agent "dn-api: API client catch-up" finished` {
		t.Errorf("agent task status = %+v", task)
	}
	if task.Started != "2026-12-18T09:18:17.502Z" || task.Ended != "2026-12-18T10:00:00Z" {
		t.Errorf("agent task times = %q %q", task.Started, task.Ended)
	}
	if meta.UnknownLines != 0 {
		t.Errorf("unknown lines = %d, want 0", meta.UnknownLines)
	}

	// The report envelope and the task notification never become chat items.
	for _, it := range items {
		if strings.Contains(it.Text, "<agent-message") || strings.Contains(it.Text, "<task-notification") {
			t.Errorf("raw envelope leaked as item %s: %q", it.ID, it.Text)
		}
	}
}

// TestSubagentEnvelopesInTextBlocks covers the same envelopes arriving as
// user-turn text blocks: the notification updates the task and the
// agent-message envelope is not shown as raw XML.
func TestSubagentEnvelopesInTextBlocks(t *testing.T) {
	path := writeFile(t,
		`{"type":"user","uuid":"u1","timestamp":"2026-12-18T12:00:00Z","message":{"role":"user","content":"go"}}`,
		`{"type":"user","uuid":"n1","timestamp":"2026-12-18T12:00:01Z","message":{"role":"user","content":[{"type":"text","text":"<task-notification>\n<task-id>ghost</task-id>\n<status>completed</status>\n<summary>Something finished</summary>\n</task-notification>"}]}}`,
		`{"type":"user","uuid":"n2","timestamp":"2026-12-18T12:00:02Z","message":{"role":"user","content":[{"type":"text","text":"Another Claude session sent a message:\n<agent-message from=\"a1\">\n[Subagent hand-back] The report.\n</agent-message>\n"}]}}`,
		`{"type":"user","uuid":"n3","timestamp":"2026-12-18T12:00:03Z","message":{"role":"user","content":[{"type":"text","text":"plain text block"}]}}`,
		`{"type":"user","uuid":"n4","timestamp":"2026-12-18T12:00:04Z","message":{"role":"user","content":"Another Claude session sent a message:\n<agent-message from=\"a1\">\n[Subagent hand-back] The report.\n</agent-message>\n"}}`,
	)
	tr := Open(path, "/work")
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatalf("poll: %v", err)
	}
	if got, want := idsOf(items), []string{"u1", "n3"}; !equalStrings(got, want) {
		t.Fatalf("items = %v, want %v", got, want)
	}
	plain, _ := itemByID(items, "n3")
	if plain.Kind != "user" || plain.Text != "plain text block" {
		t.Errorf("plain text block = %+v", plain)
	}
	task, ok := taskByID(tr.Meta().Tasks, "ghost")
	if !ok || task.Kind != "other" || task.Status != "completed" || task.Summary != "Something finished" {
		t.Errorf("ghost task = %+v ok=%v", task, ok)
	}
}

// TestSubagentTranscriptFixture reads the subagent's own transcript beside
// the main one through SubagentPaths, OpenSubagent and ReadSubagentMeta.
func TestSubagentTranscriptFixture(t *testing.T) {
	jsonl, metaPath := SubagentPaths(filepath.Join("testdata", "subagent.jsonl"), "a79fa8f47f6426f7d")
	wantJSONL := filepath.Join("testdata", "subagent", "subagents", "agent-a79fa8f47f6426f7d.jsonl")
	wantMeta := filepath.Join("testdata", "subagent", "subagents", "agent-a79fa8f47f6426f7d.meta.json")
	if jsonl != wantJSONL || metaPath != wantMeta {
		t.Fatalf("subagent paths = %q %q, want %q %q", jsonl, metaPath, wantJSONL, wantMeta)
	}
	meta, ok := ReadSubagentMeta(metaPath)
	if !ok || meta.AgentType != "dsh-coder" || meta.Description != "dn-api: API client catch-up" ||
		meta.Model != "claude-haiku-5-5" || !meta.Finished {
		t.Fatalf("subagent meta = %+v ok=%v", meta, ok)
	}
	tr := OpenSubagent(jsonl, "/work")
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatalf("poll subagent: %v", err)
	}
	bash, ok := itemByID(items, "s-a1:0")
	if !ok || bash.Kind != "tool" || bash.Name != "Bash" || bash.Status != "done" {
		t.Fatalf("subagent bash step = %+v ok=%v", bash, ok)
	}
	if bash.Summary == nil || bash.Summary.Target != "go test ./..." {
		t.Errorf("bash summary = %+v", bash.Summary)
	}
	handback, ok := itemByID(items, "s-a2:0")
	if !ok || handback.Kind != "tool" || handback.Name != "SubagentHandback" {
		t.Fatalf("handback = %+v ok=%v", handback, ok)
	}
	if !strings.Contains(string(handback.Input), "All done. Changed files") {
		t.Errorf("handback input = %s", handback.Input)
	}
}
