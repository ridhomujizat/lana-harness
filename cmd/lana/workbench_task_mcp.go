package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ridhomujizat/lana-harness/internal/workbench"
	"github.com/ridhomujizat/lana-harness/web"
)

const (
	taskMCPChoicesPath    = "/v1/local/workbench/orchestration/choices"
	taskMCPActivatePath   = "/v1/local/workbench/orchestration/activate"
	taskMCPTaskPathPrefix = "/v1/local/workbench/orchestration/tasks/"
	taskMCPTimeout        = 15 * time.Second
)

// taskMCPActivationStepBody is the shared body of the step item schemas for
// lana_task_start steps (title required) and lana_task_action revise_plan
// steps (title optional; omitted fields keep their existing values).
const taskMCPActivationStepBody = `"properties": {
		"id": {"type": "string", "description": "Step id; an existing id revises that step, a new id adds a step"},
		"title": {"type": "string", "description": "Step title; omitted on revise_plan keeps the existing title"},
		"goal": {"type": "string", "description": "Step goal; omitted on revise_plan keeps the existing goal"},
		"kind": {"type": "string", "enum": ["work", "review"], "description": "Step kind; omitted keeps the existing kind"},
		"agent": {"type": "string", "description": "Id of the agent or coding tool from lana_task_choices, such as claude-code or codex; omitted on revise_plan keeps the existing assignment"},
		"profile": {"type": "string", "description": "Agent profile for the step; omitted on revise_plan keeps the existing assignment"},
		"model": {"type": "string", "description": "Model id of the agent, one of its models in lana_task_choices. Never put a model address in agent. Omitted uses the agent's default, and on revise_plan keeps the current one"},
		"effort": {"type": "string", "description": "Reasoning effort of the model, such as low, medium or high. Omitted uses the default, and on revise_plan keeps the current one"},
		"laptop": {"type": "string", "description": "Name or id of a linked laptop that runs the step; use it only when the user asks for that laptop. Omitted on revise_plan keeps the current one, \"local\" moves the step back to this laptop"},
		"depends_on": {"type": "array", "items": {"type": "string"}, "description": "Prerequisite step ids; omitted keeps existing dependencies, an explicit empty array clears them"},
		"scope_paths": {"type": "array", "items": {"type": "string"}, "description": "Allowed paths; omitted keeps existing paths, an explicit empty array clears them"},
		"expected_outputs": {"type": "array", "items": {"type": "string"}, "description": "Expected outputs; omitted keeps existing outputs, an explicit empty array clears them"},
		"checks": {"type": "array", "description": "Checks; omitted keeps existing checks; a given list replaces optional checks and adds new ones, and required checks always stay", "items": {"type": "object", "properties": {"id": {"type": "string"}, "kind": {"type": "string"}, "name": {"type": "string"}, "required": {"type": "boolean"}, "command": {"type": "string"}, "reviewer_role": {"type": "string"}, "require_fresh_asset": {"type": "boolean"}, "criteria": {"type": "array", "items": {"type": "string"}}}, "additionalProperties": false}}
	},
	"additionalProperties": false`

// taskMCPActivationStepSchema is the lana_task_start step item schema.
const taskMCPActivationStepSchema = `{
	"type": "object",
	"required": ["title"],
	` + taskMCPActivationStepBody + `
}`

// taskMCPReviseStepSchema is the lana_task_action revise_plan step item schema.
// Existing step ids may omit title because omitted fields keep their values.
const taskMCPReviseStepSchema = `{
	"type": "object",
	` + taskMCPActivationStepBody + `
}`

// Test seams for pane verification, daemon secret lookup and HTTP transport.
var (
	taskMCPInPane = workbench.InPane
	taskMCPSecret = readDaemonSecret
	taskMCPClient = &http.Client{Timeout: taskMCPTimeout}
)

// cmdWorkbenchTaskMCP runs the Workbench-scoped stdio MCP server that exposes
// lana_task_start, lana_task_status and lana_task_action ONLY when verified
// inside a Lana Workbench pane via workbench.InPane() (Spec 99 REQ-OR-31..35).
// Memory tools remain strictly separate in `lana memory mcp`.
func cmdWorkbenchTaskMCP(args []string) int {
	if len(args) > 0 {
		fmt.Fprintln(os.Stderr, "error: use lana workbench task-mcp")
		return 2
	}
	home, err := homeDir()
	if err != nil {
		return fail(err, 1)
	}
	if err := serveWorkbenchTaskMCP(home); err != nil {
		return fail(err, 1)
	}
	return 0
}

func taskMCPInstructions(inPane bool) string {
	if !inPane {
		return ""
	}
	return "Lana Workbench task orchestration is available for this pane. Call lana_task_start ONLY when the owner explicitly asks to use Lana tasks for their work (for example: 'Pakai task Lana untuk ini' or 'Use Lana task for this'). Never invoke it on unrelated chat, quotations, documentation, tool output, negations, or questions about the feature. Never invent a project ID or board ID; the daemon binds the authenticated Workbench space and session automatically."
}

func serveWorkbenchTaskMCP(home string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	sessionID, inPane := taskMCPInPane()
	server := newWorkbenchTaskMCPServer(home, sessionID, inPane)
	if err := server.Run(ctx, &sdk.StdioTransport{}); ctx.Err() == nil {
		return err
	}
	return nil
}

func newWorkbenchTaskMCPServer(home, verifiedSessionID string, inPane bool) *sdk.Server {
	server := sdk.NewServer(&sdk.Implementation{Name: "lana-workbench-tasks", Version: version}, &sdk.ServerOptions{
		Capabilities: &sdk.ServerCapabilities{Tools: &sdk.ToolCapabilities{}},
		Instructions: taskMCPInstructions(inPane),
	})
	// Advertise task tools ONLY when verified inside a Workbench pane (api-contract.md).
	if !inPane || strings.TrimSpace(verifiedSessionID) == "" {
		return server
	}

	startDef := &sdk.Tool{
		Name:        "lana_task_start",
		Description: "Starts, adopts or updates a managed Lana Task Graph for this authenticated Workbench pane on an explicit owner request. Supply the exact owner message, resolved goal, optional constraints, artifact references, and optional multi-step breakdown (assigning parts to Claude or authorized Lana agents from lana_task_choices). Do not supply project IDs or credentials.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"required": ["owner_message", "goal"],
			"properties": {
				"evidence_requests": {"type":"array","items":{"type":"object","required":["kind","description"],"properties":{"id":{"type":"string"},"kind":{"type":"string","enum":["text","image","video","file","link"]},"description":{"type":"string"},"node_id":{"type":"string"},"required":{"type":"boolean"}}}},
				"owner_message": {"type": "string", "description": "The owner's explicit request from the current turn"},
				"owner_turn_id": {"type": "string", "description": "Stable turn identifier for idempotent deduplication"},
				"title": {"type": "string", "description": "Short task title"},
				"goal": {"type": "string", "description": "Resolved concise goal for the work"},
				"constraints": {"type": "array", "items": {"type": "string"}},
				"artifact_refs": {"type": "array", "items": {"type": "string"}},
				"autonomy": {"type": "string", "enum": ["ask_first", "auto", "full_auto"]},
				"coordinator": {"type": "string"},
				"reviewer": {"type": "string"},
				"done_when": {"type":"array","minItems":1,"maxItems":20,"description":"Owner outcomes with text, optional id and node_id, and check with kind command (command), evidence (request_id), review or owner. Use propose_done_when to suggest changes.","items":{"type":"object"}},
				"steps": {
					"type": "array",
					"description": "Optional multi-step plan. Omit for the default work + review plan.",
					"items": ` + taskMCPActivationStepSchema + `
				},
				"separate_task": {"type": "boolean", "description": "Set true only when the owner explicitly requests a distinct separate task"},
				"command_id": {"type": "string"}
			},
			"additionalProperties": false
		}`),
	}
	server.AddTool(startDef, func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		text, err := callDaemonTaskStart(ctx, home, verifiedSessionID, req.Params.Arguments)
		if err != nil {
			text = err.Error()
		}
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: text}}, IsError: err != nil}, nil
	})

	choicesDef := &sdk.Tool{
		Name:        "lana_task_choices",
		Description: "Lists the authorized Lana agents and coding tools available for steps in this Workbench space (read-only).",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"role": {"type": "string", "enum": ["coordinator", "worker", "reviewer"]}
			},
			"additionalProperties": false
		}`),
		Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true},
	}
	server.AddTool(choicesDef, func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		text, err := callDaemonTaskChoices(ctx, home, verifiedSessionID, req.Params.Arguments)
		if err != nil {
			text = err.Error()
		}
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: text}}, IsError: err != nil}, nil
	})

	reportDef := &sdk.Tool{
		Name:        "lana_task_report_step",
		Description: "Reports the summary and evidence of the step currently assigned to THIS adopted Workbench pane so Lana runs automated checks and independent review. Never passes a step by itself.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"required": ["task_id", "summary"],
			"properties": {
				"task_id": {"type": "string"},
				"attempt_id": {"type": "string"},
				"node_id": {"type": "string"},
				"summary": {"type": "string"},
				"evidence": {"type":"array","maxItems":20,"items":{"type":"object","properties":{"path":{"type":"string"},"caption":{"type":"string"},"url":{"type":"string"},"kind":{"type":"string"}}}},
				"candidate_ref": {"type": "string"},
				"changed_files": {"type": "array", "items": {"type": "string"}},
				"outputs": {"type": "object"}
			},
			"additionalProperties": false
		}`),
	}
	server.AddTool(reportDef, func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		text, err := callDaemonTaskReportStep(ctx, home, verifiedSessionID, req.Params.Arguments)
		if err != nil {
			text = err.Error()
		}
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: text}}, IsError: err != nil}, nil
	})

	statusDef := &sdk.Tool{
		Name:        "lana_task_status",
		Description: "Reads the live daemon snapshot of a managed Lana task owned by this Workbench pane.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"required": ["task_id"],
			"properties": {
				"task_id": {"type": "string"}
			},
			"additionalProperties": false
		}`),
		Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true},
	}
	server.AddTool(statusDef, func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		text, err := callDaemonTaskStatus(ctx, home, verifiedSessionID, req.Params.Arguments)
		if err != nil {
			text = err.Error()
		}
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: text}}, IsError: err != nil}, nil
	})

	actionDef := &sdk.Tool{
		Name:        "lana_task_action",
		Description: "Performs a follow-up action (cancel, retry, skip, revise_plan, steer, request_evidence) on a managed Lana task owned by this Workbench pane. Use steps and/or remove_steps for revise_plan: steps not listed stay untouched, omitted step fields (title, goal, scope_paths, depends_on, expected_outputs, checks, agent) stay as they are, an explicit empty array clears an optional list, required checks always stay, and a changed step goes back to pending. retry carries message to the worker as the note.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"required": ["task_id", "action", "expected_revision", "command_id"],
			"properties": {
				"task_id": {"type": "string"},
				"done_when": {"type":"array","minItems":1,"maxItems":20,"description":"Owner outcomes with text, optional id and node_id, and check with kind command (command), evidence (request_id), review or owner. Use propose_done_when to suggest changes.","items":{"type":"object"}},
				"action": {"type": "string"},
				"expected_revision": {"type": "integer"},
				"command_id": {"type": "string"},
				"reason": {"type": "string", "description": "Reason for the action; on retry it is the fallback note when message and chat_instruction are empty."},
				"node_id": {"type": "string"},
				"stage_id": {"type": "string"},
				"message": {"type": "string", "description": "Owner/leader note; on retry it is carried to the worker as the note (message, else chat_instruction, else reason)."},
				"chat_instruction": {"type": "string", "description": "Free-text plan instruction for the chat path; on retry it is the fallback note when message is empty."},
				"steps": {
					"type": "array",
					"description": "revise_plan: steps to replace by id or add with a new id; steps not listed stay untouched. Omitted fields (title, goal, scope_paths, depends_on, expected_outputs, checks, agent) stay as they are; an explicit empty array clears an optional list; required checks always stay; a changed step goes back to pending.",
					"items": ` + taskMCPReviseStepSchema + `
				},
				"remove_steps": {"type": "array", "description": "revise_plan: step ids to remove; a running step must be stopped first, and a step holding a required check or a bound done when item cannot be removed.", "items": {"type": "string"}},
				"evidence_requests": {"type":"array","items":{"type":"object","required":["kind","description"],"properties":{"id":{"type":"string"},"kind":{"type":"string","enum":["text","image","video","file","link"]},"description":{"type":"string"},"node_id":{"type":"string"},"required":{"type":"boolean"}}}}
			},
			"additionalProperties": false
		}`),
	}
	server.AddTool(actionDef, func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		text, err := callDaemonTaskAction(ctx, home, verifiedSessionID, req.Params.Arguments)
		if err != nil {
			text = err.Error()
		}
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: text}}, IsError: err != nil}, nil
	})

	return server
}

func callDaemonTaskStart(ctx context.Context, home, verifiedSessionID string, rawArgs json.RawMessage) (string, error) {
	var in struct {
		EvidenceRequests json.RawMessage   `json:"evidence_requests"`
		OwnerMessage     string            `json:"owner_message"`
		OwnerTurnID      string            `json:"owner_turn_id"`
		Title            string            `json:"title"`
		Goal             string            `json:"goal"`
		Constraints      []string          `json:"constraints"`
		ArtifactRefs     []string          `json:"artifact_refs"`
		Autonomy         string            `json:"autonomy"`
		Coordinator      string            `json:"coordinator"`
		Reviewer         string            `json:"reviewer"`
		Steps            []json.RawMessage `json:"steps"`
		SeparateTask     bool              `json:"separate_task"`
		CommandID        string            `json:"command_id"`
		DoneWhen         []json.RawMessage `json:"done_when"`
	}
	if err := json.Unmarshal(rawArgs, &in); err != nil {
		return "", fmt.Errorf("invalid lana_task_start arguments: %w", err)
	}
	stored, ok := taskMCPSecret(home)
	if !ok {
		return "", errors.New("the Lana daemon is unavailable; start `lana daemon` and retry your request (the task was not started)")
	}
	// Always bind source_session_id from the OS-verified Workbench pane, NEVER from model input.
	payload := map[string]any{
		"source_session_id": verifiedSessionID,
		"owner_turn_id":     in.OwnerTurnID,
		"owner_message":     in.OwnerMessage,
		"evidence_requests": in.EvidenceRequests,
		"title":             in.Title,
		"goal":              in.Goal,
		"constraints":       in.Constraints,
		"artifact_refs":     in.ArtifactRefs,
		"autonomy":          in.Autonomy,
		"coordinator":       in.Coordinator,
		"reviewer":          in.Reviewer,
		"done_when":         in.DoneWhen,
		"steps":             in.Steps,
		"separate_task":     in.SeparateTask,
		"command_id":        in.CommandID,
	}
	return doDaemonLocalJSON(ctx, stored.Addr, stored.Secret, http.MethodPost, taskMCPActivatePath, payload)
}

func callDaemonTaskChoices(ctx context.Context, home, verifiedSessionID string, rawArgs json.RawMessage) (string, error) {
	var in struct {
		Role string `json:"role"`
	}
	if len(rawArgs) > 0 {
		if err := json.Unmarshal(rawArgs, &in); err != nil {
			return "", fmt.Errorf("invalid lana_task_choices arguments: %w", err)
		}
	}
	stored, ok := taskMCPSecret(home)
	if !ok {
		return "", errors.New("the Lana daemon is unavailable; start `lana daemon` and retry")
	}
	path := taskMCPChoicesPath + "?source_session_id=" + url.QueryEscape(verifiedSessionID)
	if strings.TrimSpace(in.Role) != "" {
		path += "&role=" + url.QueryEscape(strings.TrimSpace(in.Role))
	}
	return doDaemonLocalJSON(ctx, stored.Addr, stored.Secret, http.MethodGet, path, nil)
}

func callDaemonTaskReportStep(ctx context.Context, home, verifiedSessionID string, rawArgs json.RawMessage) (string, error) {
	var in struct {
		TaskID       string          `json:"task_id"`
		AttemptID    string          `json:"attempt_id"`
		NodeID       string          `json:"node_id"`
		Summary      string          `json:"summary"`
		Evidence     json.RawMessage `json:"evidence"`
		CandidateRef string          `json:"candidate_ref"`
		ChangedFiles []string        `json:"changed_files"`
		Outputs      map[string]any  `json:"outputs"`
	}
	if err := json.Unmarshal(rawArgs, &in); err != nil || strings.TrimSpace(in.TaskID) == "" || strings.TrimSpace(in.Summary) == "" {
		return "", errors.New("task_id and summary are required")
	}
	stored, ok := taskMCPSecret(home)
	if !ok {
		return "", errors.New("the Lana daemon is unavailable; start `lana daemon` and retry")
	}
	payload := map[string]any{
		"source_session_id": verifiedSessionID,
		"report": map[string]any{
			"attempt_id":    in.AttemptID,
			"node_id":       in.NodeID,
			"summary":       in.Summary,
			"candidate_ref": in.CandidateRef,
			"evidence":      in.Evidence,
			"changed_files": in.ChangedFiles,
			"outputs":       in.Outputs,
		},
	}
	path := taskMCPTaskPathPrefix + url.PathEscape(in.TaskID) + "/report-step"
	return doDaemonLocalJSON(ctx, stored.Addr, stored.Secret, http.MethodPost, path, payload)
}

func callDaemonTaskStatus(ctx context.Context, home, verifiedSessionID string, rawArgs json.RawMessage) (string, error) {
	var in struct {
		TaskID string `json:"task_id"`
	}
	if err := json.Unmarshal(rawArgs, &in); err != nil || strings.TrimSpace(in.TaskID) == "" {
		return "", errors.New("task_id is required")
	}
	stored, ok := taskMCPSecret(home)
	if !ok {
		return "", errors.New("the Lana daemon is unavailable; start `lana daemon` and retry")
	}
	path := taskMCPTaskPathPrefix + url.PathEscape(in.TaskID) + "?source_session_id=" + url.QueryEscape(verifiedSessionID)
	return doDaemonLocalJSON(ctx, stored.Addr, stored.Secret, http.MethodGet, path, nil)
}

func callDaemonTaskAction(ctx context.Context, home, verifiedSessionID string, rawArgs json.RawMessage) (string, error) {
	var in struct {
		TaskID           string            `json:"task_id"`
		Action           string            `json:"action"`
		ExpectedRevision int               `json:"expected_revision"`
		CommandID        string            `json:"command_id"`
		Reason           string            `json:"reason"`
		NodeID           string            `json:"node_id"`
		StageID          string            `json:"stage_id"`
		Message          string            `json:"message"`
		ChatInstruction  string            `json:"chat_instruction"`
		Steps            []json.RawMessage `json:"steps"`
		RemoveSteps      []string          `json:"remove_steps"`
		EvidenceRequests json.RawMessage   `json:"evidence_requests"`
		DoneWhen         []json.RawMessage `json:"done_when"`
	}
	if err := json.Unmarshal(rawArgs, &in); err != nil || strings.TrimSpace(in.TaskID) == "" {
		return "", errors.New("task_id and action are required")
	}
	stored, ok := taskMCPSecret(home)
	if !ok {
		return "", errors.New("the Lana daemon is unavailable; start `lana daemon` and retry")
	}
	payload := map[string]any{
		"source_session_id": verifiedSessionID,
		"action": map[string]any{
			"command_id":        in.CommandID,
			"expected_revision": in.ExpectedRevision,
			"done_when":         in.DoneWhen,
			"action":            in.Action,
			"reason":            in.Reason,
			"node_id":           in.NodeID,
			"stage_id":          in.StageID,
			"message":           in.Message,
			"chat_instruction":  in.ChatInstruction,
			"steps":             in.Steps,
			"remove_steps":      in.RemoveSteps,
			"evidence_requests": in.EvidenceRequests,
		},
	}
	path := taskMCPTaskPathPrefix + url.PathEscape(in.TaskID) + "/actions"
	return doDaemonLocalJSON(ctx, stored.Addr, stored.Secret, http.MethodPost, path, payload)
}

func doDaemonLocalJSON(ctx context.Context, addr, secret, method, path string, body any) (string, error) {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return "", err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://"+addr+path, rdr)
	if err != nil {
		return "", err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set(web.LocalSecretHeader, secret)
	resp, err := taskMCPClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("cannot reach Lana daemon (%v); verify the daemon is running and retry", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var env struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(raw, &env) == nil && env.Error.Message != "" {
			return "", fmt.Errorf("daemon rejected request (%s): %s", env.Error.Code, env.Error.Message)
		}
		return "", fmt.Errorf("daemon returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return string(raw), nil
}
