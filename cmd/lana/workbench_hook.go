package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/workbench"
	"github.com/ridhomujizat/lana-harness/web"
)

// hookInputMax caps the hook JSON read from stdin.
const hookInputMax = 1 << 20

// hookGitTimeout bounds the git lookup, so the hook ends quickly (REQ-WA-010).
const hookGitTimeout = time.Second

// hookInput is the part of the Claude Code SessionStart hook JSON the hook
// reads.
type hookInput struct {
	Source string `json:"source"`
	Cwd    string `json:"cwd"`
}

// hookOutput is the SessionStart answer: the added context in the wrapper
// Claude Code expects.
type hookOutput struct {
	HookSpecificOutput hookSpecificOutput `json:"hookSpecificOutput"`
}

// hookSpecificOutput carries the context the hook adds; the event name is
// SessionStart or UserPromptSubmit.
type hookSpecificOutput struct {
	HookEventName     string `json:"hookEventName"`
	AdditionalContext string `json:"additionalContext"`
}

// hookInPane and hookGitRoot are variables so tests can drive the hook without
// a real pane or a repo.
var (
	hookInPane  = workbench.InPane
	hookGitRoot = gitTopLevel
)

// cmdWorkbenchHook runs `lana workbench hook <event>`: session-start tells a
// session it runs in a pane, and pre-edit reports the worktree an edit lands
// in (spec 69).
//
// With `--agent agy` the hooks speak Antigravity's hook protocol (spec 77
// REQ-WRA-009): session-start prints agy's injectSteps answer, and post-edit
// reports the worktree of the file an edit tool wrote. Both always print a
// JSON object agy accepts and exit 0.
//
// With `--agent codex` the hooks speak Codex's hook protocol (spec 90
// REQ-WCH-003, REQ-WCH-004): session-start prints the Claude Code answer
// shape, and post-edit reports the worktree of the file named by the
// apply_patch text or the tool input path.
func cmdWorkbenchHook(args []string) int {
	const usage = "error: use lana workbench hook session-start|pre-edit, session-start|post-edit --agent agy, or session-start|post-edit --agent codex"
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, usage)
		return 2
	}
	agent := ""
	for i := 1; i < len(args); i++ {
		switch {
		case args[i] == "--agent" && i+1 < len(args):
			agent = args[i+1]
			i++
		case strings.HasPrefix(args[i], "--agent="):
			agent = strings.TrimPrefix(args[i], "--agent=")
		default:
			fmt.Fprintln(os.Stderr, usage)
			return 2
		}
	}
	switch agent {
	case "", "claude":
		switch args[0] {
		case "session-start":
			return workbenchSessionStart(os.Stdin, os.Stdout)
		case "pre-edit":
			return workbenchPreEdit(os.Stdin)
		case "user-prompt":
			return workbenchUserPrompt(os.Stdin)
		}
	case "agy":
		switch args[0] {
		case "session-start":
			return workbenchAgySessionStart(os.Stdin, os.Stdout)
		case "post-edit":
			return workbenchAgyPostEdit(os.Stdin, os.Stdout)
		}
	case "codex":
		switch args[0] {
		case "session-start":
			return workbenchCodexSessionStart(os.Stdin, os.Stdout)
		case "post-edit":
			return workbenchCodexPostEdit(os.Stdin, os.Stdout)
		}
	}
	fmt.Fprintln(os.Stderr, usage)
	return 2
}

// workbenchSessionStart is the Claude Code SessionStart hook program: inside a
// Workbench pane it writes the context that tells the agent about the pane,
// and everywhere else it writes nothing. Either way it exits 0 and never talks
// to the daemon (REQ-WA-010).
func workbenchSessionStart(in io.Reader, out io.Writer) int {
	var input hookInput
	// A hook JSON the hook does not understand is ignored: the answer then
	// only uses the working directory.
	_ = json.NewDecoder(io.LimitReader(in, hookInputMax)).Decode(&input)
	id, ok := hookInPane()
	if !ok {
		return 0
	}
	cwd := input.Cwd
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	answer := hookOutput{HookSpecificOutput: hookSpecificOutput{
		HookEventName:     "SessionStart",
		AdditionalContext: workbenchHookText(id, hookGitRoot(cwd)),
	}}
	_ = json.NewEncoder(out).Encode(answer)
	return 0
}

// workbenchHookText is the context the SessionStart hook adds inside a pane
// (REQ-WA-011).
func workbenchHookText(id, root string) string {
	return "You are running inside a Lana Workbench pane (session " + id + "). The Workbench\n" +
		"shows the files and git changes of the worktree you work in. Your edits in\n" +
		"other worktrees of this repo are reported automatically. To show a worktree\n" +
		"you only read (no edits), run `lana workbench use <worktree path>`; to go back\n" +
		"to " + root + ", run `lana workbench use .`. To create a new worktree, run\n" +
		"`lana workbench use --new <branch>`; it creates it in the repo's worktree\n" +
		"folder and reports it. Subagents do not need to report.\n" +
		"The Workbench chat view renders fenced ```mermaid code blocks as diagrams.\n" +
		"When a diagram explains something better than text (a flow, a sequence,\n" +
		"states, an architecture), draw it in a ```mermaid block. Keep labels\n" +
		"short; quote labels that hold punctuation.\n" +
		"The Workbench chat view also renders fenced ```chart code blocks that hold\n" +
		"JSON as charts. When numbers compare or change over time, show them in a\n" +
		"```chart block. Types: area, line, bar (stacked, points), hbar, donut, pie,\n" +
		"gauge, scatter, radar, heatmap, funnel. area/line/bar/hbar/radar take\n" +
		"{type,title,unit,labels,series:[{name,values,color}]}; donut/pie/funnel take\n" +
		"{type,title,unit,items:[{label,value,color}]}; gauge takes\n" +
		"{type,title,unit,value,min,max,target,label}; scatter takes\n" +
		"{type,title,x_label,y_label,series:[{name,points:[{x,y,r,label}]}]}; heatmap\n" +
		"takes {type,title,rows,cols,values:[[...]]}. Keep a chart under 400 points.\n" +
		"When the owner explicitly asks to use Lana tasks for their work (for example,\n" +
		"\"Pakai task Lana untuk ini\", \"Use Lana task for this\" or /lana-task), call `lana_task_choices`\n" +
		"to see available Lana agents and invoke `lana_task_start` with the resolved goal,\n" +
		"constraints, references and optional multi-step breakdown. When you complete the\n" +
		"step assigned to this session, report your summary and evidence via\n" +
		"`lana_task_report_step` so Lana runs verification checks and independent review.\n" +
		"After a start, wait for the task with `lana workbench task-wait <task id>` in the\n" +
		"background: it ends when the task needs the owner or is over. Give the owner's\n" +
		"typed answer to Lana with `lana_task_answer`. `lana_task_settings` changes who\n" +
		"answers the questions of workers, the lead or the owner.\n" +
		"Do not invoke task tools on unrelated chat, quotations, documentation, negations or questions.\n"
}

// gitTopLevel returns the root of the git worktree that holds dir, or dir
// itself when the lookup fails. The command runs without a shell, with a short
// timeout (REQ-WA-011).
func gitTopLevel(dir string) string {
	ctx, cancel := context.WithTimeout(context.Background(), hookGitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--show-toplevel")
	cmd.Stderr = io.Discard
	out, err := cmd.Output()
	if err != nil {
		return dir
	}
	root := strings.TrimSpace(string(out))
	if root == "" {
		return dir
	}
	return root
}

// workbenchUserPrompt is the Claude Code UserPromptSubmit hook of Spec 99:
// inside a verified Workbench pane, it records the real owner prompt with the
// local daemon using X-Lana-Local-Secret so lana_task_start can independently
// verify owner intent and reject spoofed activations. Always exits 0.
func workbenchUserPrompt(in io.Reader) int {
	paneID, ok := hookInPane()
	if !ok || paneID == "" {
		return 0
	}
	var payload struct {
		Prompt    string `json:"prompt"`
		SessionID string `json:"session_id"`
	}
	if err := json.NewDecoder(io.LimitReader(in, hookInputMax)).Decode(&payload); err != nil {
		return 0
	}
	prompt := strings.TrimSpace(payload.Prompt)
	if prompt == "" {
		return 0
	}
	home, err := homeDir()
	if err != nil {
		return 0
	}
	stored, ok := taskMCPSecret(home)
	if !ok {
		return 0
	}
	body, err := json.Marshal(map[string]any{
		"source_session_id":   paneID,
		"provider_session_id": payload.SessionID,
		"prompt":              prompt,
	})
	if err != nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+stored.Addr+"/v1/local/workbench/orchestration/prompt", bytes.NewReader(body))
	if err != nil {
		return 0
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(web.LocalSecretHeader, stored.Secret)
	resp, err := taskMCPClient.Do(req)
	if err == nil && resp != nil {
		_ = resp.Body.Close()
	}
	return 0
}
