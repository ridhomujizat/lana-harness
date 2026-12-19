package codexchat

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

// spawnCall is a collaboration.spawn_agent call, remembered so the child's
// sub_agent_activity event attaches its thread id to the tool row.
type spawnCall struct {
	callID  string
	itemID  string
	title   string
	path    string
	agentID string
}

// spawnAgentArgs are the spawn_agent arguments the row title reads.
type spawnAgentArgs struct {
	TaskName string `json:"task_name"`
	Message  string `json:"message"`
}

// isSpawnAgentTool reports whether a tool call spawns a sub-agent.
func isSpawnAgentTool(name, namespace string) bool {
	if name == "spawn_agent" || strings.HasSuffix(name, ".spawn_agent") {
		return true
	}
	return namespace == "collaboration" && name == "spawn_agent"
}

// spawnAgentTitle is the row title of a spawn_agent call: its task name, else
// the first line of its task message.
func spawnAgentTitle(input string) string {
	var args spawnAgentArgs
	if json.Unmarshal([]byte(strings.TrimSpace(input)), &args) == nil {
		if name := strings.TrimSpace(args.TaskName); name != "" {
			return firstLine(name, maxTaskTitle)
		}
		if msg := strings.TrimSpace(args.Message); msg != "" {
			return firstLine(msg, maxTaskTitle)
		}
	}
	return "Subagent"
}

// rememberSpawnCall records a spawn_agent tool call by its call id.
func (t *Transcript) rememberSpawnCall(callID, itemID, name, namespace, input string) {
	if callID == "" || itemID == "" || !isSpawnAgentTool(name, namespace) {
		return
	}
	if _, ok := t.spawnCalls[callID]; ok {
		return
	}
	t.spawnCalls[callID] = &spawnCall{
		callID: callID,
		itemID: itemID,
		title:  spawnAgentTitle(input),
	}
	t.spawnOrder = append(t.spawnOrder, callID)
}

// recordSpawnOutput reads the canonical task name a spawn_agent output names,
// so a sub_agent_activity event can match the call before the child id.
func (t *Transcript) recordSpawnOutput(callID, text string) {
	call := t.spawnCalls[callID]
	if call == nil {
		return
	}
	var out struct {
		TaskName string `json:"task_name"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(text)), &out) != nil {
		return
	}
	if name := strings.TrimSpace(out.TaskName); name != "" {
		call.path = name
	}
}

// applySubAgentActivity applies a sub_agent_activity event to the child task
// and its spawn_agent row.
func (t *Transcript) applySubAgentActivity(ln rawLine, p eventPayload) {
	id := strings.TrimSpace(p.AgentThreadID)
	if id == "" {
		return
	}
	switch strings.ToLower(strings.TrimSpace(p.Kind)) {
	case "started":
		t.startSubAgent(ln, p, id)
	case "interacted":
		t.setTaskStatus(id, "running", "", "")
	case "completed":
		t.setTaskStatus(id, "completed", "", ln.Timestamp)
	case "interrupted":
		t.setTaskStatus(id, "killed", "interrupted", ln.Timestamp)
	}
}

// startSubAgent creates a running agent task for a spawned thread and points
// the matching spawn_agent row at it.
func (t *Transcript) startSubAgent(ln rawLine, p eventPayload, id string) {
	call := t.findSpawnCall(p.AgentPath)
	callID, itemID := "", ""
	title := subAgentTitle(p.AgentPath)
	if call != nil {
		call.agentID = id
		callID = call.callID
		itemID = call.itemID
		if call.title != "" && call.title != "Subagent" {
			title = call.title
		}
	}
	t.addTask(claudechat.Task{
		ID:        id,
		Kind:      "agent",
		ToolUseID: callID,
		Title:     firstLine(title, maxTaskTitle),
		AgentType: "agent",
		Status:    "running",
		Started:   ln.Timestamp,
	})
	if itemID == "" {
		return
	}
	idx, ok := t.index[itemID]
	if !ok {
		return
	}
	it := &t.items[idx]
	ref := &claudechat.AgentRef{AgentID: id, AgentType: "agent", Background: true}
	if it.Agent == nil || *it.Agent != *ref {
		it.Agent = ref
		t.changed[idx] = true
	}
}

// findSpawnCall finds the spawn_agent call an activity event belongs to: the
// canonical path, else the task name at the end of the path, else the newest
// call still waiting for its child thread.
func (t *Transcript) findSpawnCall(path string) *spawnCall {
	for _, id := range t.spawnOrder {
		call := t.spawnCalls[id]
		if call.agentID != "" {
			continue
		}
		if call.path != "" && call.path == path {
			return call
		}
	}
	if path != "" {
		for _, id := range t.spawnOrder {
			call := t.spawnCalls[id]
			if call.agentID != "" || call.title == "" || call.title == "Subagent" {
				continue
			}
			if strings.HasSuffix(path, "/"+strings.TrimPrefix(call.title, "/")) {
				return call
			}
		}
	}
	for i := len(t.spawnOrder) - 1; i >= 0; i-- {
		call := t.spawnCalls[t.spawnOrder[i]]
		if call.agentID == "" {
			return call
		}
	}
	return nil
}

// subAgentTitle is the fallback title of a sub-agent whose spawn call is not
// in the rollout: the last segment of its task path.
func subAgentTitle(path string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(path), "/")
	if i := strings.LastIndexByte(trimmed, '/'); i >= 0 {
		trimmed = trimmed[i+1:]
	}
	if trimmed == "" {
		return "Subagent"
	}
	return trimmed
}

// applyCollabItem applies the agents_states map of a CollabAgentToolCall item
// completion, so a sub-agent that ended during a wait or close updates its task.
func (t *Transcript) applyCollabItem(ln rawLine, item *eventItem) {
	for id, raw := range item.AgentsStates {
		status, summary := agentStatusValue(raw)
		if status == "" {
			continue
		}
		t.setTaskStatus(id, status, summary, ln.Timestamp)
	}
}

// agentStatusValue reads one agents_states value: a unit status string or an
// object carrying the final message or error of a finished agent.
func agentStatusValue(raw json.RawMessage) (status, summary string) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "", ""
	}
	var s string
	if json.Unmarshal(trimmed, &s) == nil {
		switch s {
		case "pending_init", "running":
			return "running", ""
		case "interrupted":
			return "killed", "interrupted"
		case "completed":
			return "completed", ""
		case "errored":
			return "failed", ""
		case "shutdown", "not_found":
			return "killed", s
		}
		return "", ""
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(trimmed, &obj) != nil {
		return "", ""
	}
	for kind, value := range obj {
		switch kind {
		case "completed":
			var msg *string
			if json.Unmarshal(value, &msg) == nil && msg != nil {
				return "completed", firstLine(strings.TrimSpace(*msg), maxSummaryRune)
			}
			return "completed", ""
		case "errored":
			var msg string
			if json.Unmarshal(value, &msg) == nil {
				return "failed", firstLine(strings.TrimSpace(msg), maxSummaryRune)
			}
			return "failed", ""
		case "interrupted":
			return "killed", "interrupted"
		case "shutdown", "not_found":
			return "killed", kind
		}
	}
	return "", ""
}
