package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/orchestration"
)

// SessionScopeResolver maps a trusted runtime session ID to its authorized
// orchestration Scope and server-side workspace. Model inputs can never
// override or broaden the returned scope.
type SessionScopeResolver func(ctx context.Context, sessionID string) (scope orchestration.Scope, workspace string, err error)

const orchestrationToolDescription = "Creates, inspects, or updates durable Lana orchestrated tasks and reports step evidence within the current session's authorized project or Workbench scope. " +
	"Use operation 'create' when the owner asks for a Lana task (for example: \"pakai task Lana\", \"pakai Lana task\", \"use a Lana task for this\", or a natural variant or follow-up) or their message starts with \"/task\" (the text after it is the work; when it is empty, take the work from the conversation), use 'status', 'action', or 'settings' for follow-ups on an existing task, and use 'report_evidence' from an orchestration worker step. " +
	"Do NOT call this tool for a question about the feature, a quotation, documentation, a negation (for example: \"jangan pakai task Lana\" or \"don't create a task\"), or ordinary chat. " +
	"When passing done_when items, keep the owner's own wording verbatim in text. " +
	"After 'create' the task's lead splits the work into steps, so put the owner's wishes in brief: the split (parallel branches, who does what), the model or effort of a step, who reviews, and which result waits for the owner's approval before the work goes on. " +
	"When the owner wants stages or columns on the board, or an agent, model or effort for a stage, use operation 'board' before 'create': the stages do the split, and every new task goes through them. " +
	"To change the plan of a task, use action 'revise_plan' with steps and remove_steps. " +
	"Use action 'propose_done_when' to add items to the Done when list or, with the id of an item, to change that item; set replace_list only to propose a whole new list. New items in the owner's exact words of this turn join the list at once; for any other change the owner is asked. " +
	"When a task waits for the owner and the owner answers in chat, use operation 'decide' with the owner's exact words in owner_words; 'status' lists the pending decisions with their choices. Only the owner decides: never answer for them, and ask when their words are not a clear answer."

var orchestrationToolSpec = json.RawMessage(`{
  "type": "object",
  "required": ["operation"],
  "properties": {
    "operation": {"type": "string", "enum": ["create", "status", "action", "settings", "report_evidence", "decide", "board"], "description": "Managed orchestration operation to execute inside the current session's authorized scope"},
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
    "replace_list": {"type": "boolean", "description": "For propose_done_when: done_when is the whole new list, and items that it leaves out go away."},
    "decision_id": {"type": "string", "description": "For decide. Omit when the task has one pending decision."},
    "response": {"type": "string", "description": "For decide: one of the choices of the decision."},
    "owner_words": {"type": "string", "description": "For decide: the owner's answer, copied word for word from the owner's message of this turn."},
    "comment": {"type": "string", "description": "For decide: what the owner wants changed, when the response is reject or retry."},
    "steps": {
      "type": "array",
      "maxItems": 12,
      "description": "For action revise_plan: each step to change, by its id, or to add, with a new id. Steps not listed stay as they are, and so do omitted fields. A changed step starts again, also when it is running.",
      "items": {
        "type": "object",
        "required": ["id"],
        "properties": {
          "id": {"type": "string"},
          "title": {"type": "string"},
          "goal": {"type": "string", "description": "The complete assignment of this step. Write the whole new goal, not only the change. The worker also sees the brief and the reports of the steps it waits for, so do not repeat those."},
          "profile": {"type": "string", "description": "Worker, such as claude-code, codex or antigravity"},
          "model": {"type": "string"},
          "effort": {"type": "string"},
          "laptop": {"type": "string", "description": "Only when the owner asks for a linked laptop"},
          "depends_on": {"type": "array", "items": {"type": "string"}, "description": "All steps that end before this one. To put a new step before the review, also list the review with its new depends_on."},
          "scope_paths": {"type": "array", "items": {"type": "string"}},
          "approval": {"type": "string", "description": "Only when the owner wants to approve this result before the next steps start: a short question for the owner"},
          "proof": {"type": "array", "items": {"type": "string"}, "description": "Ids of the evidence_requests that this step now records instead of another step"}
        },
        "additionalProperties": false
      }
    },
    "stages": {
      "type": "array",
      "maxItems": 10,
      "description": "For operation board: the stages in which work is done, in order, and Review when the owner names a reviewer. Lana adds Todo, Need You and Done, and a Review when there is none. Pass title as the name of the board. Without board_id this creates a board that new tasks use. With board_id it changes that board: list every stage it keeps, and leave out the fields that stay the same. Leave out stages to see the boards.",
      "items": {
        "type": "object",
        "required": ["name"],
        "properties": {
          "name": {"type": "string", "maxLength": 60},
          "profile": {"type": "string", "description": "Agent that always does this stage, such as claude-code, codex or antigravity. Only when the owner names one."},
          "model": {"type": "string", "description": "Such as opus, sonnet or haiku"},
          "effort": {"type": "string"},
          "instructions": {"type": "string", "description": "What this stage makes for every task, and the files that it leaves for the next stage. Say what it must not do, such as: design only, do not build the app."},
          "approval": {"type": "string", "description": "Only when the owner wants to approve the result of this stage before the next one starts: a short question for the owner. Empty text removes it."}
        },
        "additionalProperties": false
      }
    },
    "remove_steps": {"type": "array", "items": {"type": "string"}, "description": "For action revise_plan: ids of steps to remove"},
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

// OwnerWords is one thing that the owner wrote or chose in a turn.
type OwnerWords struct {
	Text string
	At   time.Time
}

// OwnerWordsReader returns what the owner said in one turn of a session. It
// reads the log, so a model cannot make up the owner's words.
type OwnerWordsReader func(ctx context.Context, sessionID, turnID string) ([]OwnerWords, error)

type orchestrationTool struct {
	svc      *orchestration.Service
	resolver SessionScopeResolver
	said     OwnerWordsReader
}

// NewOrchestrationTool creates the managed task orchestration tool for Lana
// agents. It strictly binds scope to the caller's verified runtime session via
// resolver, never allows cross-scope access, and never allows an agent to
// resolve owner-only decisions/gates on its own word: said proves the answer.
func NewOrchestrationTool(svc *orchestration.Service, resolver SessionScopeResolver, said OwnerWordsReader) core.Tool {
	return &orchestrationTool{svc: svc, resolver: resolver, said: said}
}

func (t *orchestrationTool) Spec() core.ToolSpec {
	return core.ToolSpec{
		Name:        "orchestration_task",
		Description: orchestrationToolDescription,
		InputSchema: orchestrationToolSpec,
	}
}

func (t *orchestrationTool) Risk(raw json.RawMessage) core.Risk {
	var in struct {
		Operation        string          `json:"operation"`
		ChatInstruction  string          `json:"chat_instruction"`
		EvidenceRequests json.RawMessage `json:"evidence_requests"`
	}
	if json.Unmarshal(raw, &in) == nil && (in.Operation == "status" || in.Operation == "settings" && strings.TrimSpace(in.ChatInstruction) == "" && in.EvidenceRequests == nil) {
		return core.RiskRead
	}
	return core.RiskExec
}

// decide gives the owner's chat answer to a pending decision.
func (t *orchestrationTool) decide(ctx context.Context, scope orchestration.Scope, tc core.ToolCtx, taskID, decisionID, response, words, comment, cmdID string) (orchestration.Task, error) {
	task, err := t.svc.GetTask(ctx, scope, taskID)
	if err != nil {
		return orchestration.Task{}, err
	}
	var open []orchestration.Decision
	for _, d := range task.Decisions {
		if d.Status == "pending" && (decisionID == "" || d.ID == decisionID) {
			open = append(open, d)
		}
	}
	if len(open) == 0 {
		return orchestration.Task{}, errors.New("this task has no such pending decision; use status")
	}
	if len(open) > 1 {
		list, _ := json.Marshal(open)
		return orchestration.Task{}, fmt.Errorf("this task has more than one pending decision; give decision_id: %s", list)
	}
	d := open[0]
	if d.Kind == "publish_approval" || d.Kind == "push_approval" {
		return orchestration.Task{}, errors.New("the owner must approve publishing on the task card, not in chat")
	}
	if t.said == nil {
		return orchestration.Task{}, errors.New("the owner must answer this on the task card")
	}
	said, err := t.said(ctx, tc.SessionID, tc.TurnID)
	if err != nil {
		return orchestration.Task{}, err
	}
	quote := plainWords(words)
	if strings.TrimSpace(quote) == "" {
		return orchestration.Task{}, errors.New("owner_words is required: copy the owner's answer word for word")
	}
	for _, w := range said {
		if !strings.Contains(plainWords(w.Text), quote) {
			continue
		}
		if w.At.Before(d.CreatedAt) {
			return orchestration.Task{}, fmt.Errorf("the owner wrote that before this question came up. Tell the owner what is asked and wait for the answer: %s", d.Reason)
		}
		note := "In chat: \"" + strings.TrimSpace(words) + "\""
		if comment = strings.TrimSpace(comment); comment != "" {
			note = comment
		}
		return t.svc.ResolveDecision(ctx, scope, taskID, "owner", orchestration.ResolveDecisionRequest{CommandID: cmdID, DecisionID: d.ID, Response: strings.TrimSpace(response), Comment: note})
	}
	return orchestration.Task{}, errors.New("the owner did not say that in this turn; copy the owner's own words, or ask the owner")
}

// addDoneWhen puts items into a list: one with a known id takes its place, any
// other one goes to the end.
func addDoneWhen(list, items []orchestration.DoneWhenItem) []orchestration.DoneWhenItem {
	out := slices.Clone(list)
	for _, item := range items {
		i := slices.IndexFunc(out, func(d orchestration.DoneWhenItem) bool {
			return d.ID != "" && d.ID == item.ID || d.Text == item.Text
		})
		if i >= 0 {
			out[i] = item
		} else {
			out = append(out, item)
		}
	}
	return out
}

// ownerAdds reports whether every item is new and in the words that the owner
// wrote in this turn. A change of an item, or other words, stay a proposal.
func (t *orchestrationTool) ownerAdds(ctx context.Context, tc core.ToolCtx, list, items []orchestration.DoneWhenItem) bool {
	if t.said == nil || len(items) == 0 {
		return false
	}
	said, err := t.said(ctx, tc.SessionID, tc.TurnID)
	if err != nil {
		return false
	}
	return !slices.ContainsFunc(items, func(item orchestration.DoneWhenItem) bool {
		text := plainWords(item.Text)
		return item.ID != "" || strings.TrimSpace(text) == "" ||
			slices.ContainsFunc(list, func(d orchestration.DoneWhenItem) bool { return d.Text == item.Text }) ||
			!slices.ContainsFunc(said, func(w OwnerWords) bool { return strings.Contains(plainWords(w.Text), text) })
	})
}

// plainWords lowers a text to its words, each with a space around it.
func plainWords(s string) string {
	return " " + strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) }), " ") + " "
}
func (t *orchestrationTool) ParallelSafe() bool { return true }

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
		DecisionID       string                          `json:"decision_id"`
		Response         string                          `json:"response"`
		OwnerWords       string                          `json:"owner_words"`
		ReplaceList      bool                            `json:"replace_list"`
		Comment          string                          `json:"comment"`
		StageID          string                          `json:"stage_id"`
		NodeID           string                          `json:"node_id"`
		Reason           string                          `json:"reason"`
		ChatInstruction  string                          `json:"chat_instruction"`
		CommandID        string                          `json:"command_id"`
		ExpectedRevision int                             `json:"expected_revision"`
		DoneWhen         []orchestration.DoneWhenItem    `json:"done_when"`
		Steps            []orchestration.ActivationStep  `json:"steps"`
		RemoveSteps      []string                        `json:"remove_steps"`
		Stages           []orchestration.BoardStep       `json:"stages"`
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
		if created.Autonomy == orchestration.AutonomyAskFirst && !waiting {
			instruction = "Tell the owner in one sentence that the Lana task was created and that no work has started: a plan is being written, and the owner approves it first, on the task card or here in chat. Do not do the work yourself."
		}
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
	case "board":
		if scope.Kind != orchestration.ScopeProject {
			return errorOutput("only a project has boards. Open a chat in a project")
		}
		if len(in.Stages) == 0 {
			result, err = t.svc.ListBoards(ctx, scope.ProjectID)
			break
		}
		if !isRootOwnerTurn {
			return errorOutput("permission denied: changing a board requires an owner turn")
		}
		result, err = t.svc.SetBoardStages(ctx, scope.ProjectID, actor, cmdID, in.BoardID, in.Title, in.Stages)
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
		if in.Action == "propose_done_when" && !in.ReplaceList {
			task, gerr := t.svc.GetTask(ctx, scope, in.TaskID)
			if gerr != nil {
				err = gerr
				break
			}
			if isRootOwnerTurn && t.ownerAdds(ctx, tc, task.DoneWhen, in.DoneWhen) {
				// The owner just asked for these, so there is nothing to ask back.
				in.Action, in.ExpectedRevision, actor = "set_done_when", task.Revision, "owner"
			}
			in.DoneWhen = addDoneWhen(task.DoneWhen, in.DoneWhen)
		}
		if in.Action == "revise_plan" || in.Action == "chat_revise" {
			if !isRootOwnerTurn {
				return errorOutput("permission denied: changing the plan requires an owner turn")
			}
			if len(in.Steps)+len(in.RemoveSteps) == 0 {
				return errorOutput("name the changes in steps and remove_steps. Use operation 'status' to see the steps with their ids and goals")
			}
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
			Steps:             in.Steps,
			RemoveSteps:       in.RemoveSteps,
			Action:            in.Action,
			StageID:           in.StageID,
			NodeID:            in.NodeID,
			Reason:            in.Reason,
			ChatInstruction:   in.ChatInstruction,
			CallerPermissions: []string{}, // never grant elevated git.push/git.pr automatically
		})
	case "decide":
		if !isRootOwnerTurn {
			return errorOutput("permission denied: only the owner answers a decision")
		}
		result, err = t.decide(ctx, scope, tc, in.TaskID, in.DecisionID, in.Response, in.OwnerWords, in.Comment, cmdID)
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
