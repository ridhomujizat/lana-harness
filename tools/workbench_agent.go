package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/agentcontrol"
)

// workbenchAgentDescription is the text for the model of API-WBA-003
// (REQ-WBA-014).
const workbenchAgentDescription = "Run coding agents (Claude Code, Codex and others) live in the Workbench and steer them yourself. " +
	"Use this when the owner wants a coding agent to do something now. For planned work with steps, checks and review use " +
	"`orchestration_task`. Do not poll: you are woken when one finishes, needs an answer or fails. You reach only the coding agents you started."

var workbenchAgentSpec = json.RawMessage(`{
  "type": "object",
  "required": ["action"],
  "properties": {
    "action": {
      "type": "string",
      "enum": ["start", "list", "read", "send", "answer", "stop"],
      "description": "The action to take on your coding agents in the Workbench."
    },
    "id": {
      "type": "string",
      "description": "The coding agent, for example ca_7k2m. Required for every action except start and list."
    },
    "agent": {
      "type": "string",
      "description": "For start: an allowed coding agent id such as claude-code, codex, antigravity, command-code, omp or dsh."
    },
    "name": {
      "type": "string",
      "maxLength": 40,
      "description": "For start: a short name shown in the owner's list, at most 40 characters."
    },
    "folder": {
      "type": "string",
      "description": "For start: an allowed folder, or a folder inside one."
    },
    "assignment": {
      "type": "string",
      "maxLength": 32768,
      "description": "For start: the first message the coding agent receives, at most 32 KiB."
    },
    "branch": {
      "type": "string",
      "description": "For start: optional branch name; the default is made from name."
    },
    "in_place_quote": {
      "type": "string",
      "description": "For start: the owner's words from this chat that ask for work in the original folder."
    },
    "full_auto_quote": {
      "type": "string",
      "description": "For start or send: the owner's words from this chat that ask for full auto."
    },
    "text": {
      "type": "string",
      "description": "For send or answer: the message, or a free answer."
    },
    "ask_id": {
      "type": "string",
      "description": "For answer: the ask that is answered."
    },
    "option": {
      "type": "string",
      "description": "For answer: the key of the option to choose."
    },
    "owner_quote": {
      "type": "string",
      "description": "For answer: the owner's words from this chat that settle a question, or that answer a heavy ask."
    },
    "to_owner": {
      "type": "string",
      "description": "For answer: instead of an answer, why this ask belongs to the owner."
    },
    "lines": {
      "type": "integer",
      "minimum": 1,
      "maximum": 100,
      "description": "For read: how many of the last screen lines to read; default 20, at most 100."
    }
  },
  "additionalProperties": false
}`)

// WorkbenchAgentService is the part of agentcontrol.Service the tool uses. A
// fake implements it in tool tests.
type WorkbenchAgentService interface {
	List(ctx context.Context, call agentcontrol.Caller) (agentcontrol.ListResult, error)
	Read(ctx context.Context, call agentcontrol.Caller, id string, lines int) (agentcontrol.Detail, error)
	Start(ctx context.Context, call agentcontrol.Caller, in agentcontrol.StartInput) (agentcontrol.Result, error)
	Send(ctx context.Context, call agentcontrol.Caller, id string, in agentcontrol.SendInput) (agentcontrol.Result, error)
	Answer(ctx context.Context, call agentcontrol.Caller, id string, in agentcontrol.AnswerInput) (agentcontrol.Result, error)
	Stop(ctx context.Context, call agentcontrol.Caller, id string) (agentcontrol.Result, error)
}

// WorkbenchAgentChatGate reports whether the calling turn is a chat with the
// owner that may use the tool. The runtime installs it so a worker, subagent
// or scheduled run cannot use the tool even when the agent's tab is on.
type WorkbenchAgentChatGate func(ctx context.Context, tc core.ToolCtx) bool

type workbenchAgentTool struct {
	svc  WorkbenchAgentService
	gate WorkbenchAgentChatGate
}

// NewWorkbenchAgent creates the workbench_agent tool (spec 101, API-WBA-003).
// The optional gate checks the chat kind; the service enforces the agent's
// Workbench settings and every limit in Go.
func NewWorkbenchAgent(svc WorkbenchAgentService, gate ...WorkbenchAgentChatGate) core.Tool {
	t := &workbenchAgentTool{svc: svc}
	if len(gate) > 0 {
		t.gate = gate[0]
	}
	return t
}

func (t *workbenchAgentTool) Spec() core.ToolSpec {
	return core.ToolSpec{
		Name:        core.WorkbenchAgentTool,
		Description: workbenchAgentDescription,
		InputSchema: workbenchAgentSpec,
	}
}

func (t *workbenchAgentTool) Risk(raw json.RawMessage) core.Risk {
	var in struct {
		Action string `json:"action"`
	}
	if json.Unmarshal(raw, &in) == nil && (in.Action == "list" || in.Action == "read") {
		return core.RiskRead
	}
	return core.RiskExec
}

type workbenchAgentInput struct {
	Action        string `json:"action"`
	ID            string `json:"id"`
	Agent         string `json:"agent"`
	Name          string `json:"name"`
	Folder        string `json:"folder"`
	Assignment    string `json:"assignment"`
	Branch        string `json:"branch"`
	InPlaceQuote  string `json:"in_place_quote"`
	FullAutoQuote string `json:"full_auto_quote"`
	Text          string `json:"text"`
	AskID         string `json:"ask_id"`
	Option        string `json:"option"`
	OwnerQuote    string `json:"owner_quote"`
	ToOwner       string `json:"to_owner"`
	Lines         int    `json:"lines"`
}

func workbenchRefusalOutput(err error) core.ToolOutput {
	var refusal *agentcontrol.RefusalError
	if errors.As(err, &refusal) && refusal.Code != "" {
		return core.ToolOutput{Status: core.ToolStatusError, Output: refusal.Code + ": " + refusal.Message}
	}
	return core.ToolOutput{Status: core.ToolStatusError, Output: err.Error()}
}

func (t *workbenchAgentTool) Call(ctx context.Context, tc core.ToolCtx, raw json.RawMessage) (core.ToolOutput, error) {
	var in workbenchAgentInput
	if err := decodeInput(raw, &in); err != nil {
		return inputErrorOutput(err)
	}
	in.Action = strings.TrimSpace(in.Action)
	switch in.Action {
	case "start", "list", "read", "send", "answer", "stop":
	default:
		return inputErrorOutput(errors.New("action must be one of start, list, read, send, answer, stop"))
	}
	if t.svc == nil {
		return workbenchRefusalOutput(agentcontrol.Refuse(agentcontrol.CodeWorkbenchOff, "the Workbench feature is off")), nil
	}
	// The caller comes from the tool context, never from the input.
	if strings.TrimSpace(tc.AgentName) == "" || strings.TrimSpace(tc.SessionID) == "" || tc.Depth > 0 || (t.gate != nil && !t.gate(ctx, tc)) {
		return workbenchRefusalOutput(agentcontrol.Refuse(agentcontrol.CodeWorkbenchOff, "this chat may not use the Workbench feature")), nil
	}
	call := agentcontrol.Caller{Agent: tc.AgentName, Chat: tc.SessionID, Turn: tc.TurnID}

	var result any
	var err error
	switch in.Action {
	case "list":
		result, err = t.svc.List(ctx, call)
	case "read":
		if strings.TrimSpace(in.ID) == "" {
			return inputErrorOutput(errors.New("id is required for read"))
		}
		lines := in.Lines
		if lines <= 0 {
			lines = 20
		}
		if lines > 100 {
			lines = 100
		}
		result, err = t.svc.Read(ctx, call, in.ID, lines)
	case "start":
		if strings.TrimSpace(in.ID) != "" {
			return inputErrorOutput(errors.New("id is not used by start"))
		}
		result, err = t.svc.Start(ctx, call, agentcontrol.StartInput{
			Agent: in.Agent, Name: in.Name, Folder: in.Folder, Assignment: in.Assignment,
			Branch: in.Branch, InPlaceQuote: in.InPlaceQuote, FullAutoQuote: in.FullAutoQuote,
		})
	case "send":
		if strings.TrimSpace(in.ID) == "" {
			return inputErrorOutput(errors.New("id is required for send"))
		}
		result, err = t.svc.Send(ctx, call, in.ID, agentcontrol.SendInput{
			Text: in.Text, FullAutoQuote: in.FullAutoQuote,
		})
	case "answer":
		if strings.TrimSpace(in.ID) == "" {
			return inputErrorOutput(errors.New("id is required for answer"))
		}
		result, err = t.svc.Answer(ctx, call, in.ID, agentcontrol.AnswerInput{
			AskID: in.AskID, Option: in.Option, Text: in.Text,
			OwnerQuote: in.OwnerQuote, ToOwner: in.ToOwner,
		})
	case "stop":
		if strings.TrimSpace(in.ID) == "" {
			return inputErrorOutput(errors.New("id is required for stop"))
		}
		result, err = t.svc.Stop(ctx, call, in.ID)
	}
	if err != nil {
		return workbenchRefusalOutput(err), nil
	}
	b, err := json.Marshal(result)
	if err != nil {
		return core.ToolOutput{Status: core.ToolStatusError, Output: err.Error()}, nil
	}
	return core.ToolOutput{Status: core.ToolStatusSuccess, Output: string(b)}, nil
}
