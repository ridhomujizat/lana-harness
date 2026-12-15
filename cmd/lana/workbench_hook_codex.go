package main

import (
	"encoding/json"
	"io"
	"strings"
)

// Codex hooks of spec 90 (REQ-WCH-003, REQ-WCH-004): `lana workbench hook
// session-start --agent codex` and `lana workbench hook post-edit --agent
// codex`. Codex sends one JSON object on stdin; the SessionStart answer is the
// Claude Code shape, and the post-edit hook prints nothing.

// codexHookInput is the part of the Codex hook JSON the hooks read.
type codexHookInput struct {
	Cwd       string          `json:"cwd"`
	SessionID string          `json:"session_id"`
	ToolName  string          `json:"tool_name"`
	ToolInput json.RawMessage `json:"tool_input"`
}

// codexPatchPrefixes are the apply_patch lines that name a file, in the order
// they are checked (spec 90 REQ-WCH-004).
var codexPatchPrefixes = []string{
	"*** Add File: ",
	"*** Update File: ",
	"*** Delete File: ",
	"*** Move to: ",
}

// workbenchCodexSessionStart is the Codex SessionStart hook (REQ-WCH-003):
// Codex accepts the Claude Code answer shape, so it shares the Claude hook.
// Outside a pane it prints nothing; it always exits 0.
func workbenchCodexSessionStart(in io.Reader, out io.Writer) int {
	return workbenchSessionStart(in, out)
}

// codexEditedPath returns the file a Codex edit tool call wrote, "" when none
// is found. tool_input is the apply_patch text in command (a string or an exec
// form array), else file_path or path.
func codexEditedPath(toolInput json.RawMessage) string {
	var args map[string]json.RawMessage
	if json.Unmarshal(toolInput, &args) != nil {
		return ""
	}
	if raw := args["command"]; len(raw) > 0 {
		var text string
		if json.Unmarshal(raw, &text) == nil {
			if path := codexPatchPath(text); path != "" {
				return path
			}
		} else {
			var parts []string
			if json.Unmarshal(raw, &parts) == nil {
				if path := codexPatchPath(strings.Join(parts, "\n")); path != "" {
					return path
				}
			}
		}
	}
	for _, key := range []string{"file_path", "path"} {
		var value string
		if json.Unmarshal(args[key], &value) == nil && value != "" {
			return value
		}
	}
	return ""
}

// codexPatchPath scans apply_patch text for the first line naming a file.
func codexPatchPath(text string) string {
	for _, line := range strings.Split(text, "\n") {
		for _, prefix := range codexPatchPrefixes {
			if rest, ok := strings.CutPrefix(line, prefix); ok {
				return strings.TrimSpace(rest)
			}
		}
	}
	return ""
}

// workbenchCodexPostEdit is the Codex PostToolUse hook for the edit tools
// (REQ-WCH-004): it reports the worktree of the edited file like the agy
// post-edit. It prints nothing and exits 0, a panic included, so it never
// blocks Codex.
func workbenchCodexPostEdit(in io.Reader, out io.Writer) int {
	defer func() { _ = recover() }()
	var input codexHookInput
	_ = json.NewDecoder(io.LimitReader(in, hookInputMax)).Decode(&input)
	id, ok := hookInPane()
	if !ok {
		return 0
	}
	_ = workbenchCodexReport(id, input.Cwd, codexEditedPath(input.ToolInput))
	return 0
}

// workbenchCodexReport reports an edit; a variable so tests can see what the
// post-edit hook passes on without a daemon or a repo.
var workbenchCodexReport = workbenchReportEdit
