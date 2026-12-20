package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// stubCodexHook stubs the pane check, the git root and the report for the
// codex hook tests.
func stubCodexHook(t *testing.T, inPane bool) *[]string {
	t.Helper()
	oldInPane, oldRoot, oldReport := hookInPane, hookGitRoot, workbenchCodexReport
	t.Cleanup(func() {
		hookInPane, hookGitRoot, workbenchCodexReport = oldInPane, oldRoot, oldReport
	})
	hookInPane = func() (string, bool) {
		if inPane {
			return "ws-7", true
		}
		return "", false
	}
	hookGitRoot = func(dir string) string { return dir + "-root" }
	var calls []string
	workbenchCodexReport = func(id, cwd, target string) int {
		calls = append(calls, id+"|"+cwd+"|"+target)
		return 0
	}
	return &calls
}

func TestCodexSessionStartInPane(t *testing.T) {
	stubCodexHook(t, true)
	var out bytes.Buffer
	in := `{"session_id":"s1","cwd":"/repo/sub","hook_event_name":"SessionStart"}`
	if code := workbenchCodexSessionStart(strings.NewReader(in), &out); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	var got hookOutput
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("stdout %q: %v", out.String(), err)
	}
	if got.HookSpecificOutput.HookEventName != "SessionStart" {
		t.Fatalf("hookEventName = %q", got.HookSpecificOutput.HookEventName)
	}
	if got.HookSpecificOutput.AdditionalContext != workbenchHookText("ws-7", "/repo/sub-root") {
		t.Fatalf("additionalContext = %q", got.HookSpecificOutput.AdditionalContext)
	}
	if !strings.Contains(got.HookSpecificOutput.AdditionalContext, "ws-7") {
		t.Fatalf("pane id missing from %q", got.HookSpecificOutput.AdditionalContext)
	}
	if !strings.Contains(got.HookSpecificOutput.AdditionalContext, "renders fenced ```mermaid code blocks as diagrams") {
		t.Fatalf("mermaid sentence missing from %q", got.HookSpecificOutput.AdditionalContext)
	}
	if !strings.Contains(got.HookSpecificOutput.AdditionalContext, "renders fenced ```chart code blocks") {
		t.Fatalf("chart sentence missing from %q", got.HookSpecificOutput.AdditionalContext)
	}
}

func TestCodexSessionStartOutsidePane(t *testing.T) {
	stubCodexHook(t, false)
	var out bytes.Buffer
	if code := workbenchCodexSessionStart(strings.NewReader(`{"cwd":"/repo"}`), &out); code != 0 || out.Len() != 0 {
		t.Fatalf("outside pane: exit %d stdout %q", code, out.String())
	}
}

func TestCodexPostEditPathExtraction(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"Update File", `{"cwd":"/repo","tool_name":"apply_patch","tool_input":{"command":"*** Begin Patch\n*** Update File: web/app.go\n@@\n-old\n+new\n*** End Patch"}}`, "ws-7|/repo|web/app.go"},
		{"Add File", `{"cwd":"/repo","tool_input":{"command":"*** Begin Patch\n*** Add File: web/new.go\n+x\n*** End Patch"}}`, "ws-7|/repo|web/new.go"},
		{"Update File before Move to", `{"cwd":"/repo","tool_input":{"command":"*** Begin Patch\n*** Update File: web/old.go\n*** Move to: web/moved.go\n*** End Patch"}}`, "ws-7|/repo|web/old.go"},
		{"Delete File", `{"cwd":"/repo","tool_input":{"command":"*** Begin Patch\n*** Delete File: web/gone.go\n*** End Patch"}}`, "ws-7|/repo|web/gone.go"},
		{"relative path with cwd", `{"cwd":"/repo/sub","tool_input":{"command":"*** Begin Patch\n*** Add File: a/b.go\n*** End Patch"}}`, "ws-7|/repo/sub|a/b.go"},
		{"command exec form", `{"cwd":"/repo","tool_input":{"command":["*** Begin Patch","*** Update File: exec.go","*** End Patch"]}}`, "ws-7|/repo|exec.go"},
		{"file_path fallback", `{"cwd":"/repo","tool_input":{"file_path":"/w/a.go"}}`, "ws-7|/repo|/w/a.go"},
		{"path fallback", `{"cwd":"/repo","tool_input":{"path":"/w/b.go"}}`, "ws-7|/repo|/w/b.go"},
		{"no path", `{"cwd":"/repo","tool_input":{"command":"no patch here"}}`, "ws-7|/repo|"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := stubCodexHook(t, true)
			var out bytes.Buffer
			if code := workbenchCodexPostEdit(strings.NewReader(tc.in), &out); code != 0 {
				t.Fatalf("exit = %d", code)
			}
			if out.Len() != 0 {
				t.Fatalf("stdout = %q, want nothing", out.String())
			}
			if len(*calls) != 1 || (*calls)[0] != tc.want {
				t.Fatalf("report = %v, want %q", *calls, tc.want)
			}
		})
	}
}

// TestCodexPostEditInvalidJSON: bad stdin reaches the report with no path,
// which workbenchReportEdit ignores (like the agy post-edit).
func TestCodexPostEditInvalidJSON(t *testing.T) {
	calls := stubCodexHook(t, true)
	var out bytes.Buffer
	if code := workbenchCodexPostEdit(strings.NewReader("{{{"), &out); code != 0 || out.Len() != 0 || len(*calls) != 1 || (*calls)[0] != "ws-7||" {
		t.Fatalf("invalid JSON: exit %d stdout %q calls %v", code, out.String(), *calls)
	}
}

func TestCodexHookAgentFlag(t *testing.T) {
	if code := cmdWorkbenchHook([]string{"bogus", "--agent", "codex"}); code != 2 {
		t.Fatalf("unknown event exit = %d, want 2", code)
	}
}
