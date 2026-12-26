package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/orchestration"
)

// SessionScopeResolver maps a trusted runtime session ID to its authorized
// orchestration Scope and server-side workspace. Model inputs can never
// override or broaden the returned scope.
type SessionScopeResolver func(ctx context.Context, sessionID string) (scope orchestration.Scope, workspace string, err error)

const orchestrationToolDescription = "Creates, inspects, or updates durable Lana orchestrated tasks and reports step evidence within the current session's authorized project or Workbench scope. " +
	"Use operation 'create' when the owner asks for a Lana task (for example: \"pakai task Lana\", \"pakai Lana task\", \"use a Lana task for this\", or a natural variant or follow-up), use 'status', 'action', or 'settings' for follow-ups on an existing task, and use 'report_evidence' from an orchestration worker step. " +
	"Do NOT call this tool for a question about the feature, a quotation, documentation, a negation (for example: \"jangan pakai task Lana\" or \"don't create a task\"), or ordinary chat. " +
	"When passing done_when items, keep the owner's own wording verbatim in text. " +
	"After 'create' the task's lead splits the work into steps, so put the owner's wishes about the split (parallel branches, who does what) in brief. " +
	"Owner decisions cannot be resolved by this tool."

var orchestrationToolSpec = json.RawMessage(`{
  "type": "object",
  "required": ["operation"],
  "properties": {
    "operation": {"type": "string", "enum": ["create", "status", "action", "settings", "report_evidence"], "description": "Managed orchestration operation to execute inside the current session's authorized scope"},
    "evidence_requests": {"type":"array","items":{"type":"object","required":["kind","description"],"properties":{"id":{"type":"string"},"kind":{"type":"string","enum":["text","image","video","file","link"]},"description":{"type":"string"},"node_id":{"type":"string"},"required":{"type":"boolean"}}}},
    "evidence": {"type":"array","maxItems":20,"items":{"type":"object","properties":{"path":{"type":"string"},"caption":{"type":"string"},"url":{"type":"string"},"kind":{"type":"string"}}}},
    "task_id": {"type": "string"},
    "title": {"type": "string"},
    "brief": {"type": "string"},
    "board_id": {"type": "string"},
    "autonomy": {"type": "string", "enum": ["ask_first", "auto", "full_auto"]},
    "done_when": {
      "type": "array",
      "maxItems": 20,
      "description": "Definition of Done items (1-20). Keep the owner's own wording verbatim in text.",
      "items": {
        "type": "object",
        "required": ["text", "check"],
        "properties": {
          "id": {"type": "string"},
          "text": {"type": "string", "maxLength": 500, "description": "One verifiable outcome; keep the owner's own wording verbatim."},
          "node_id": {"type": "string", "description": "Optional plan node ID; omit for final review."},
          "source": {"type": "string", "enum": ["owner", "agent", "default"]},
          "check": {
            "type": "object",
            "required": ["kind"],
            "properties": {
              "kind": {"type": "string", "enum": ["command", "evidence", "review", "owner"], "description": "How this item is checked: command, evidence, review, or owner."},
              "command": {"type": "string", "description": "Shell command to run when kind is command."},
              "request_id": {"type": "string", "description": "Existing evidence request ID when kind is evidence."},
              "evidence_kind": {"type": "string", "enum": ["text", "image", "video", "file", "link"], "description": "Evidence kind when kind is evidence without request_id (default image)."}
            },
            "additionalProperties": false
          }
        },
        "additionalProperties": false
      }
    },
    "action": {"type": "string"},
    "stage_id": {"type": "string"},
    "node_id": {"type": "string"},
    "reason": {"type": "string"},
    "chat_instruction": {"type": "string"},
    "command_id": {"type": "string", "description": "Optional idempotency key; derived automatically from session and tool call when omitted."},
    "expected_revision": {"type": "integer"}
  },
  "additionalProperties": false
}`)

type orchestrationCreateResult struct {
	TaskID             string `json:"task_id"`
	Key                string `json:"key,omitempty"`
	Title              string `json:"title"`
	State              string `json:"state"`
	WaitingForApproval bool   `json:"waiting_for_approval"`
	Instruction        string `json:"instruction"`
}

type orchestrationTool struct {
	svc      *orchestration.Service
	resolver SessionScopeResolver
}

// NewOrchestrationTool creates the managed task orchestration tool for Lana
// agents. It strictly binds scope to the caller's verified runtime session via
// resolver, never allows cross-scope access, and never allows an agent to
// resolve owner-only decisions/gates.
func NewOrchestrationTool(svc *orchestration.Service, resolver SessionScopeResolver) core.Tool {
	return &orchestrationTool{svc: svc, resolver: resolver}
}

func (t *orchestrationTool) Spec() core.ToolSpec {
	return core.ToolSpec{
		Name:        "orchestration_task",
		Description: orchestrationToolDescription,
		InputSchema: orchestrationToolSpec,
	}
}

func (t *orchestrationTool) Risk(json.RawMessage) core.Risk { return core.RiskExec }
func (t *orchestrationTool) ParallelSafe() bool             { return true }

func resolveCommandID(given string, tc core.ToolCtx, op string, raw json.RawMessage) string {
	if id := strings.TrimSpace(given); id != "" {
		return id
	}
	sid := strings.TrimSpace(tc.SessionID)
	if callID := strings.TrimSpace(tc.CallID); callID != "" {
		// Some providers reuse call IDs such as call_0 in every turn.
		return fmt.Sprintf("tool:%s:%s:%s", sid, strings.TrimSpace(tc.TurnID), callID)
	}
	if turnID := strings.TrimSpace(tc.TurnID); turnID != "" {
		return fmt.Sprintf("tool:%s:%s:%s", sid, turnID, op)
	}
	sum := sha256.Sum256(append([]byte(op+"\x00"), raw...))
	return fmt.Sprintf("tool:%s:%s:%s", sid, op, hex.EncodeToString(sum[:8]))
}

func taskWaitingForApproval(t orchestration.Task) bool {
	for _, d := range t.Decisions {
		if d.Status == "pending" && d.Kind == "plan_approval" {
			return true
		}
	}
	return t.State == orchestration.TaskNeedsInput
}

func (t *orchestrationTool) Call(ctx context.Context, tc core.ToolCtx, raw json.RawMessage) (core.ToolOutput, error) {
	if t.svc == nil || t.resolver == nil {
		return errorOutput("orchestration service is unavailable")
	}
	if strings.TrimSpace(tc.SessionID) == "" {
		return errorOutput("permission denied: missing trusted session context")
	}
	scope, workspace, err := t.resolver(ctx, tc.SessionID)
	if err != nil {
		return errorOutput("permission denied: " + err.Error())
	}

	var in struct {
		EvidenceRequests []orchestration.EvidenceRequest `json:"evidence_requests"`
		Evidence         []orchestration.EvidenceInput   `json:"evidence"`
		Operation        string                          `json:"operation"`
		TaskID           string                          `json:"task_id"`
		Title            string                          `json:"title"`
		Brief            string                          `json:"brief"`
		BoardID          string                          `json:"board_id"`
		Autonomy         orchestration.AutonomyMode      `json:"autonomy"`
		Action           string                          `json:"action"`
		StageID          string                          `json:"stage_id"`
		NodeID           string                          `json:"node_id"`
		Reason           string                          `json:"reason"`
		ChatInstruction  string                          `json:"chat_instruction"`
		CommandID        string                          `json:"command_id"`
		ExpectedRevision int                             `json:"expected_revision"`
		DoneWhen         []orchestration.DoneWhenItem    `json:"done_when"`
	}
	if err := decodeInput(raw, &in); err != nil {
		return inputErrorOutput(err)
	}

	actor := tc.AgentName
	if actor == "" {
		actor = "agent"
	}

	// Non-owner or nested subagent turns cannot mutate scope settings or bypass
	// owner gates.
	isRootOwnerTurn := tc.OwnerTurn && tc.Depth == 0
	cmdID := resolveCommandID(in.CommandID, tc, in.Operation, raw)

	var result any
	switch in.Operation {
	case "report_evidence":
		err = t.svc.ReportNativeEvidence(scope, tc.SessionID, in.TaskID, in.Evidence)
		result = map[string]int{"reported": len(in.Evidence)}
	case "create":
		if !isRootOwnerTurn {
			return errorOutput("permission denied: creating managed tasks requires an owner turn")
		}
		boardID := in.BoardID
		if scope.Kind == orchestration.ScopeWorkbench {
			boardID = ""
		}
		created, cerr := t.svc.CreateTask(ctx, scope, actor, orchestration.CreateTaskRequest{
			EvidenceRequests: in.EvidenceRequests,
			CommandID:        cmdID,
			Title:            in.Title,
			Brief:            in.Brief,
			BoardID:          boardID,
			SourceSessionID:  tc.SessionID,
			OwnerTurnID:      tc.TurnID,
			Workspace:        workspace,
			Autonomy:         in.Autonomy,
			DoneWhen:         in.DoneWhen,
			DraftPlan:        true,
		})
		if cerr != nil {
			err = cerr
			break
		}
		waiting := taskWaitingForApproval(created)
		instruction := "Tell the owner in one sentence that the Lana task was created, and do not do the work yourself."
		if waiting {
			instruction = "Tell the owner in one sentence that the Lana task was created and is waiting for approval, and do not do the work yourself."
		}
		result = orchestrationCreateResult{
			TaskID:             created.ID,
			Key:                created.Key,
			Title:              created.Title,
			State:              string(created.State),
			WaitingForApproval: waiting,
			Instruction:        instruction,
		}
	case "status":
		if in.TaskID == "" {
			tasks, cursor, lerr := t.svc.ListTasks(ctx, scope, orchestration.ListTasksFilter{})
			err = lerr
			result = map[string]any{"tasks": tasks, "cursor": cursor}
		} else {
			result, err = t.svc.GetTask(ctx, scope, in.TaskID)
		}
	case "action":
		if in.Action == "set_done_when" {
			return errorOutput("Only the owner may change Done when. Use propose_done_when.")
		}
		if in.Action == "request_evidence" && !isRootOwnerTurn {
			return errorOutput("permission denied: requesting evidence requires an owner turn")
		}
		// Workers/agents cannot self-authorize git push/PR or override owner gates.
		if in.Action == "git_commit" || in.Action == "git_integrate" || in.Action == "git_cleanup" {
			if !isRootOwnerTurn {
				return errorOutput("permission denied: git integration actions require an owner turn")
			}
		}
		result, err = t.svc.PerformTaskAction(ctx, scope, in.TaskID, actor, orchestration.TaskActionRequest{
			EvidenceRequests:  in.EvidenceRequests,
			CommandID:         cmdID,
			ExpectedRevision:  in.ExpectedRevision,
			DoneWhen:          in.DoneWhen,
			Action:            in.Action,
			StageID:           in.StageID,
			NodeID:            in.NodeID,
			Reason:            in.Reason,
			ChatInstruction:   in.ChatInstruction,
			CallerPermissions: []string{}, // never grant elevated git.push/git.pr automatically
		})
	case "settings":
		if strings.TrimSpace(in.ChatInstruction) != "" || in.EvidenceRequests != nil {
			if !isRootOwnerTurn {
				return errorOutput("permission denied: changing orchestration settings requires an owner turn")
			}
			result, err = t.svc.PatchSettings(ctx, scope, actor, orchestration.SettingsPatch{
				EvidenceRequests:  in.EvidenceRequests,
				CommandID:         cmdID,
				ExpectedRevision:  in.ExpectedRevision,
				ChatInstruction:   in.ChatInstruction,
				Source:            "chat",
				CallerPermissions: []string{"settings.chat"},
			})
		} else {
			result, err = t.svc.GetSettings(ctx, scope)
		}
	default:
		return inputErrorOutput(fmt.Errorf("unsupported operation %q", in.Operation))
	}
	if err != nil {
		return errorOutput(err.Error())
	}
	b, _ := json.Marshal(result)
	return core.ToolOutput{Status: core.ToolStatusSuccess, Output: string(b)}, nil
}
