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

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/orchestration"
)

// SessionScopeResolver maps a trusted runtime session ID to its authorized
// orchestration Scope and server-side workspace. Model inputs can never
// override or broaden the returned scope.
type SessionScopeResolver func(ctx context.Context, sessionID string) (scope orchestration.Scope, workspace string, err error)

const orchestrationToolDescription = "Creates, inspects, or updates durable Lana orchestrated tasks and reports step evidence within the current session's authorized project or Workbench scope. " +
	"Use operation 'create' when the owner asks for a Lana task (for example: \"pakai task Lana\", \"pakai Lana task\", \"use a Lana task for this\", or a natural variant or follow-up) or their message starts with \"/task\" (the text after it is the work; when it is empty, take the work from the conversation), use 'status', 'action', or 'settings' for follow-ups on an existing task, and use 'report_evidence' from an orchestration worker step. " +
	"Do NOT call this tool for a question about the feature, a quotation, documentation, a negation (for example: \"jangan pakai task Lana\" or \"don't create a task\"), or ordinary chat. Talk about work is not a request for a task: stay in chat. For complex work you may suggest a Lana task in one sentence, and create it only after the owner agrees. When the owner wants to discuss first, discuss it and create nothing yet. When they want to see the plan first, use autonomy ask_first. " +
	"When passing done_when items, keep the owner's own wording verbatim in text. " +
	"Use operation 'accounts' for local worker account labels. Never read config files to find accounts. To pin one step without changing the board, use action 'edit_plan', edits with op 'edit', node_id and step {profile, model, effort, account}. Use only an account requested by the owner. " +
	"After 'create' the task's lead splits the work into steps, so put the owner's wishes in brief: the split (parallel branches, who does what), the model or effort of a step, who reviews, and which result waits for the owner's approval before the work goes on. " +
	"When the owner wants stages or columns on the board, or an agent, model or effort for a stage, use operation 'board' before 'create': the stages do the split, and every new task goes through them. " +
	"To change the plan of a task, use action 'revise_plan' with steps and remove_steps. " +
	"When the owner wants more from a task that is done, use action 'follow_up' with their wish in reason: it makes a new task that knows the finished one. " +
	"In a project, action 'edit_plan' with edits says it more precisely: add a step before, after or in parallel to another one, change one, give it to another agent, or remove it. Steps that the change does not touch go on. Removing or skipping work, stopping a running step, other files and another agent than the owner chose wait for the owner's approval. The review and the required checks stay. 'restore_plan' with plan_revision goes back to an earlier plan, and 'set_strategy' sets single, auto or swarm and the number of workers, only when the owner asks. " +
	"When the owner wants a task in a project to stop for now, use action 'pause'; 'resume' goes on from there. 'cancel' ends the task. " +
	"Use action 'propose_done_when' to add items to the Done when list or, with the id of an item, to change that item; set replace_list only to propose a whole new list. New items in the owner's exact words of this turn join the list at once; for any other change the owner is asked. " +
	"When a task waits for the owner and the owner answers in chat, use operation 'decide' with the owner's exact words in owner_words; 'status' lists the pending decisions with their choices. Ask naturally about the actual change without prescribing reply keywords. Map a clear conversational answer to the matching response and copy the complete answer including conditions. Only the owner decides: never answer for them, and clarify ambiguous or conditional consent before acting. " +
	"A worker can stop with a question. When the owner says who should answer those, use 'questions': with operation 'settings' for every task here, or with action 'set_questions' for one task, which also gives an open question to the lead."

var orchestrationToolSpec = json.RawMessage(`{
  "type": "object",
  "required": ["operation"],
  "properties": {
    "operation": {"type": "string", "enum": ["create", "status", "accounts", "action", "settings", "report_evidence", "decide", "board"], "description": "Managed orchestration operation to execute inside the current session's authorized scope"},
    "evidence_requests": {"type":"array","items":{"type":"object","required":["kind","description"],"properties":{"id":{"type":"string"},"kind":{"type":"string","enum":["text","image","video","file","link"]},"description":{"type":"string"},"node_id":{"type":"string"},"required":{"type":"boolean"}}}},
    "evidence": {"type":"array","maxItems":20,"items":{"type":"object","properties":{"path":{"type":"string"},"caption":{"type":"string"},"url":{"type":"string"},"kind":{"type":"string"}}}},
    "task_id": {"type": "string"},
    "title": {"type": "string", "description": "For create: the name of the task. For actions edit_plan and revise_plan: its new name, only when the change makes the old one wrong."},
    "brief": {"type": "string", "description": "For create: what the whole task is about. Every worker reads it. For actions edit_plan and revise_plan: the whole new text, when the change makes the old one wrong."},
    "separate_task": {"type": "boolean", "description": "For create, when this chat already has an open task: true only when the owner asks for another task next to it."},
    "board_id": {"type": "string"},
    "autonomy": {"type": "string", "enum": ["ask_first", "auto", "full_auto"], "description": "For create: this task. For settings: every new task here."},
    "questions": {"type": "string", "enum": ["auto", "lead", "owner"], "description": "Who answers a worker that stops with a question. lead: the task's lead, which passes on what only the owner can decide. owner: always the owner. auto: the lead in auto and full_auto, the owner in ask_first. For create and action set_questions: this task. For settings: every task here without its own choice."},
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
    "response": {"type": "string", "description": "For decide: one of the choices of the decision. For a question of a worker also the owner's own answer, complete and clear enough to work with."},
    "owner_words": {"type": "string", "description": "For decide: the owner's answer, copied word for word from the owner's message of this turn."},
    "priority": {"type": "string", "enum": ["high", "normal", "low"], "description": "For create and action set_priority, in a project: who gets the next free slots. Only when the owner asks for it."},
    "assignments": {
      "type": "array",
      "description": "For decide on a stage_assignment decision with response assign: the agent that the owner names for each entry of its missing list.",
      "items": {
        "type": "object",
        "required": ["stage_id", "role", "choice_id"],
        "properties": {
          "stage_id": {"type": "string"},
          "role": {"type": "string"},
          "choice_id": {"type": "string", "description": "Agent, such as claude-code, codex or lana-name"},
          "persist": {"type": "boolean", "description": "True only when the owner wants this agent for later tasks too"},
          "paid": {"type": "boolean", "description": "True only when the owner agreed that each call of this agent costs money. Lana says when it is needed."}
        },
        "additionalProperties": false
      }
    },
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
          "account": {"type":"string","description":"Local subscription account label from accounts for this step only, or auto to remove its account pin"},
          "laptop": {"type": "string", "description": "Only when the owner asks for a linked laptop"},
          "depends_on": {"type": "array", "items": {"type": "string"}, "description": "All steps that end before this one. To put a new step before the review, also list the review with its new depends_on."},
          "scope_paths": {"type": "array", "items": {"type": "string"}},
          "approval": {"type": "string", "description": "Only when the owner wants to approve this result before the next steps start: a short question for the owner"},
          "proof": {"type": "array", "items": {"type": "string"}, "description": "Ids of the evidence_requests that this step now records instead of another step"},
          "group": {"type": "string", "description": "Phase, domain or deliverable, only to sort a large plan"},
          "expected_outputs": {"type": "array", "items": {"type": "string"}, "description": "Names of the outputs that other steps need"},
          "inputs": {"type": "array", "description": "Named outputs of earlier steps that this step needs", "items": {"type": "object", "required": ["step", "name"], "properties": {"step": {"type": "string"}, "name": {"type": "string"}}, "additionalProperties": false}},
          "contracts": {"type": "array", "items": {"type": "string"}, "description": "Names of shared contracts of the task that this step works from"},
          "stage": {"type": "string", "description": "Id or name of the work stage of the board, when it has several"},
          "external": {"type": "boolean", "description": "The step acts outside the project, such as publishing"}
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
    "edits": {
      "type": "array",
      "maxItems": 100,
      "description": "For action edit_plan: one proposal, applied in order",
      "items": {
        "type": "object",
        "required": ["op"],
        "properties": {
          "op": {"type": "string", "enum": ["add_before", "add_after", "add_parallel", "edit", "reassign", "set_dependencies", "remove", "skip", "contract"]},
          "node_id": {"type": "string", "description": "Id of the step that the change is about. add_after without it adds the step at the end of the work"},
          "step": {"type": "object", "description": "For add_* and edit: the same fields as an item of steps, only those that change"},
          "depends_on": {"type": "array", "items": {"type": "string"}, "description": "For set_dependencies: all steps that end before this one"},
          "choice_id": {"type": "string", "description": "For reassign: the agent"},
          "contract": {"type": "object", "required": ["name", "text"], "properties": {"name": {"type": "string"}, "text": {"type": "string"}}, "additionalProperties": false, "description": "For contract: a short agreement that several steps work from. Another text becomes its next version"}
        },
        "additionalProperties": false
      }
    },
    "plan_revision": {"type": "integer", "description": "For action restore_plan"},
    "strategy": {"type": "string", "enum": ["auto", "single", "swarm"], "description": "For create and action set_strategy in a project, only when the owner asks: single is one worker at a time, swarm looks for parallel work"},
    "workers": {"type": "integer", "minimum": 0, "description": "Most workers at the same time, only when the owner names a number. 0 for no limit"},
    "workers_exact": {"type": "boolean", "description": "Only when the owner wants exactly that many"},
    "keep": {"type": "boolean", "description": "For action keep_workspace: true keeps the work folders of a task after seven days, false lets Lana clean them up again"},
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

// orchestrationDecideResult is the task after an answer, and what that answer
// did not allow.
type orchestrationDecideResult struct {
	Note string `json:"note,omitempty"`
	orchestration.Task
}

// OwnerWords is one thing that the owner wrote or chose in a turn.
type OwnerWords = orchestration.OwnerWords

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
		Questions        string          `json:"questions"`
		Autonomy         string          `json:"autonomy"`
		EvidenceRequests json.RawMessage `json:"evidence_requests"`
		Action           string          `json:"action"`
		TaskID           string          `json:"task_id"`
	}
	if json.Unmarshal(raw, &in) == nil && (in.Operation == "status" || in.Operation == "accounts" || in.Operation == "settings" && strings.TrimSpace(in.ChatInstruction) == "" && in.EvidenceRequests == nil && in.Questions == "" && in.Autonomy == "") {
		return core.RiskRead
	}
	// Nothing runs before the owner approves the plan, and that approval shows
	// the plan as it is then. A second question for every draft helps nobody.
	if in.Operation == "action" && slices.Contains([]string{"edit_plan", "revise_plan", "propose_done_when"}, in.Action) &&
		t.svc != nil && t.svc.PlanIsDraft(context.Background(), in.TaskID) {
		return core.RiskRead
	}
	return core.RiskExec
}

// decide gives the owner's chat answer to a pending decision.
func (t *orchestrationTool) decide(ctx context.Context, scope orchestration.Scope, tc core.ToolCtx, taskID string, answer orchestration.ChatAnswer) (orchestration.Task, error) {
	if t.said == nil {
		return orchestration.Task{}, errors.New("the owner must answer this on the task card")
	}
	said, err := t.said(ctx, tc.SessionID, tc.TurnID)
	if err != nil {
		return orchestration.Task{}, err
	}
	return t.svc.DecideInChat(ctx, scope, taskID, answer, said)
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
		text := orchestration.PlainWords(item.Text)
		return item.ID != "" || strings.TrimSpace(text) == "" ||
			slices.ContainsFunc(list, func(d orchestration.DoneWhenItem) bool { return d.Text == item.Text }) ||
			!slices.ContainsFunc(said, func(w OwnerWords) bool { return strings.Contains(orchestration.PlainWords(w.Text), text) })
	})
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
		SeparateTask     bool                            `json:"separate_task"`
		Brief            string                          `json:"brief"`
		BoardID          string                          `json:"board_id"`
		Autonomy         orchestration.AutonomyMode      `json:"autonomy"`
		Questions        string                          `json:"questions"`
		Action           string                          `json:"action"`
		Priority         string                          `json:"priority"`
		Assignments      []orchestration.StageAssignment `json:"assignments"`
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
		Edits            []orchestration.PlanEdit        `json:"edits"`
		PlanRevision     int                             `json:"plan_revision"`
		Strategy         string                          `json:"strategy"`
		Workers          int                             `json:"workers"`
		WorkersExact     bool                            `json:"workers_exact"`
		Keep             *bool                           `json:"keep"`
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
	if in.Operation != "report_evidence" && t.svc.WorksOnStep(tc.SessionID) {
		return errorOutput("permission denied: you work on one step of a task, so you only do that step and report it. Lana gives the work to the others")
	}
	cmdID := resolveCommandID(in.CommandID, tc, in.Operation, raw)

	var result any
	switch in.Operation {
	case "accounts":
		if !isRootOwnerTurn || scope.Kind != orchestration.ScopeProject {
			return errorOutput("listing project accounts requires an owner turn")
		}
		items, e := t.svc.ListChoices(ctx, scope, "", "")
		if e != nil {
			return errorOutput("could not list project accounts")
		}
		labels := map[string][]string{}
		for _, item := range items {
			for _, a := range item.Accounts {
				if a.Label != "" && !a.Paid && a.InPool && (a.DeviceID == "" || a.DeviceID == t.svc.LocalDeviceID()) && (a.Available || a.ResetAt != nil) {
					labels[item.ProfileID] = append(labels[item.ProfileID], a.Label)
				}
			}
		}
		result = labels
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
			Priority:         in.Priority,
			Title:            in.Title,
			Brief:            in.Brief,
			BoardID:          boardID,
			SourceSessionID:  tc.SessionID,
			OwnerTurnID:      tc.TurnID,
			Workspace:        workspace,
			Autonomy:         in.Autonomy,
			Questions:        in.Questions,
			DoneWhen:         in.DoneWhen,
			DraftPlan:        true,
			Strategy:         in.Strategy,
			Workers:          in.Workers,
			WorkersExact:     in.WorkersExact,
			SeparateTask:     in.SeparateTask,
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
		if created.Existing {
			instruction = fmt.Sprintf("No new task was created: this chat already has the open task %s, and your request changed nothing in it. When the owner wants to change that task, use action. When the owner asks for another task next to it, call create again with separate_task true.", created.Key)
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
		if (in.Action == "pause" || in.Action == "resume") && !isRootOwnerTurn {
			return errorOutput("permission denied: pausing or resuming a task requires an owner turn")
		}
		if in.Action == "set_priority" && !isRootOwnerTurn {
			return errorOutput("permission denied: changing the priority requires an owner turn")
		}
		if (in.Action == "edit_plan" || in.Action == "restore_plan" || in.Action == "set_strategy") && !isRootOwnerTurn {
			return errorOutput("permission denied: changing the plan requires an owner turn")
		}
		if in.Action == "set_strategy" {
			actor = "owner:chat" // The owner's own choice, given in this turn.
		}
		if in.Action == "set_questions" && !isRootOwnerTurn {
			return errorOutput("permission denied: choosing who answers the workers requires an owner turn")
		}
		if in.Action == "request_evidence" && !isRootOwnerTurn {
			return errorOutput("permission denied: requesting evidence requires an owner turn")
		}
		if (in.Action == "follow_up" || in.Action == "keep_workspace") && !isRootOwnerTurn {
			return errorOutput("permission denied: only the owner continues a finished task or keeps its files")
		}
		if in.Action == "keep_workspace" {
			actor = "owner:chat" // The owner asked for it in this turn.
		}
		if in.Action == "reopen" && scope.Kind == orchestration.ScopeProject && !isRootOwnerTurn {
			task, gerr := t.svc.GetTask(ctx, scope, in.TaskID)
			if gerr != nil {
				err = gerr
				break
			}
			if task.State == orchestration.TaskDone {
				return errorOutput("permission denied: more work on a finished task requires an owner turn")
			}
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
			Title:             in.Title,
			Brief:             in.Brief,
			ExpectedRevision:  in.ExpectedRevision,
			DoneWhen:          in.DoneWhen,
			Steps:             in.Steps,
			RemoveSteps:       in.RemoveSteps,
			Edits:             in.Edits,
			PlanRevision:      in.PlanRevision,
			Strategy:          in.Strategy,
			Workers:           in.Workers,
			WorkersExact:      in.WorkersExact,
			Action:            in.Action,
			StageID:           in.StageID,
			NodeID:            in.NodeID,
			Reason:            in.Reason,
			ChatInstruction:   in.ChatInstruction,
			Questions:         in.Questions,
			Priority:          in.Priority,
			Keep:              in.Keep,
			CallerPermissions: []string{}, // never grant elevated git.push/git.pr automatically
		})
	case "decide":
		if !isRootOwnerTurn {
			return errorOutput("permission denied: only the owner answers a decision")
		}
		var task orchestration.Task
		task, err = t.decide(ctx, scope, tc, in.TaskID, orchestration.ChatAnswer{DecisionID: in.DecisionID, Response: in.Response, OwnerWords: in.OwnerWords, Comment: in.Comment, CommandID: cmdID, Assignments: in.Assignments})
		answered := orchestrationDecideResult{Task: task}
		if steps := task.StepsToAllow(); len(steps) > 0 {
			answered.Note = fmt.Sprintf("Not allowed yet, because it acts outside the project: %q. Lana asks the owner for it on the task card when it is its turn. Tell the owner that, and do not say that it runs by itself.", steps)
		}
		result = answered
	case "settings":
		if strings.TrimSpace(in.ChatInstruction) != "" || in.EvidenceRequests != nil || in.Questions != "" || in.Autonomy != "" {
			if !isRootOwnerTurn {
				return errorOutput("permission denied: changing orchestration settings requires an owner turn")
			}
			patch := orchestration.SettingsPatch{
				EvidenceRequests:  in.EvidenceRequests,
				CommandID:         cmdID,
				ExpectedRevision:  in.ExpectedRevision,
				ChatInstruction:   in.ChatInstruction,
				Source:            "chat",
				CallerPermissions: []string{"settings.chat"},
			}
			if in.Questions != "" {
				patch.Questions = &in.Questions
			}
			if in.Autonomy != "" {
				patch.Autonomy = &in.Autonomy
			}
			result, err = t.svc.PatchSettings(ctx, scope, actor, patch)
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
