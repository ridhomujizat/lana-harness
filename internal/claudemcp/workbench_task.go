package claudemcp

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
)

// WorkbenchTaskServerName is the Claude Code user-scope MCP server entry for
// Spec 99 pane-bound Workbench task activation (`lana workbench task-mcp`).
// It is kept strictly separate from `lana-memory`.
const WorkbenchTaskServerName = "lana-workbench-tasks"

func workbenchTaskArgs() []string { return []string{"workbench", "task-mcp"} }

// EnsureWorkbenchTaskServer registers or updates the `lana-workbench-tasks`
// stdio MCP server in claudeJSONPath (typically ~/.claude.json). Because
// claudemcp.Mirror copies user-scope mcpServers into named Claude Code account
// folders on launch, registering it here makes `lana_task_start` available in
// both the built-in account and every named Claude Code account automatically.
func EnsureWorkbenchTaskServer(claudeJSONPath, lanaBinary string) error {
	if strings.TrimSpace(claudeJSONPath) == "" || strings.TrimSpace(lanaBinary) == "" {
		return nil
	}
	return EditServer(claudeJSONPath, WorkbenchTaskServerName, func(raw json.RawMessage) (json.RawMessage, error) {
		entry := map[string]any{}
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &entry)
			if entry == nil {
				entry = map[string]any{}
			}
		}
		if sameWorkbenchTaskEntry(entry, lanaBinary) {
			return raw, nil
		}
		entry["type"] = "stdio"
		entry["command"] = lanaBinary
		entry["args"] = workbenchTaskArgs()
		delete(entry, "disabled")
		delete(entry, "enabled")
		return json.Marshal(entry)
	})
}

// RemoveWorkbenchTaskServer removes `lana-workbench-tasks` from claudeJSONPath.
func RemoveWorkbenchTaskServer(claudeJSONPath string) error {
	if strings.TrimSpace(claudeJSONPath) == "" {
		return nil
	}
	return EditServer(claudeJSONPath, WorkbenchTaskServerName, func(json.RawMessage) (json.RawMessage, error) {
		return nil, nil
	})
}

func sameWorkbenchTaskEntry(entry map[string]any, binary string) bool {
	if entry == nil {
		return false
	}
	cmd, _ := entry["command"].(string)
	if !sameBinaryPath(cmd, binary) {
		return false
	}
	rawArgs, _ := entry["args"].([]any)
	args := make([]string, 0, len(rawArgs))
	for _, a := range rawArgs {
		if s, ok := a.(string); ok {
			args = append(args, s)
		}
	}
	return slices.Equal(args, workbenchTaskArgs()) && entry["disabled"] != true && entry["enabled"] != false
}

func sameBinaryPath(a, b string) bool {
	if a == b {
		return true
	}
	ia, ea := os.Stat(a)
	ib, eb := os.Stat(b)
	return ea == nil && eb == nil && os.SameFile(ia, ib)
}
