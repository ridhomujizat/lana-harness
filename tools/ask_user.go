package tools

import (
	"context"
	"encoding/json"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/question"
)

var askUserSpec = json.RawMessage(`{"type":"object","properties":{"questions":{"type":"array","minItems":1,"maxItems":3,"items":{"type":"object","properties":{"question":{"type":"string","minLength":1,"maxLength":300},"header":{"type":"string","maxLength":30},"multi_select":{"type":"boolean"},"options":{"type":"array","minItems":2,"maxItems":6,"items":{"type":"object","properties":{"label":{"type":"string","minLength":1,"maxLength":80},"description":{"type":"string","maxLength":200}},"required":["label"],"additionalProperties":false}}},"required":["question","options"],"additionalProperties":false}},"block":{"type":"object","description":"Optional declarative UI block (confirm, quick_replies, or form) instead of questions. Secret/password fields are forbidden; use secret_request.","properties":{"kind":{"type":"string","enum":["confirm","quick_replies","form"]},"title":{"type":"string","maxLength":120},"body":{"type":"string","maxLength":8000},"risk":{"type":"string"},"destructive":{"type":"boolean"},"actions":{"type":"array","maxItems":4,"items":{"type":"object","properties":{"id":{"type":"string","minLength":1,"maxLength":64},"label":{"type":"string","minLength":1,"maxLength":80},"style":{"type":"string","enum":["primary","danger","secondary"]},"hold_to_confirm":{"type":"boolean"}},"required":["id","label"],"additionalProperties":false}},"quick_replies":{"type":"array","maxItems":8,"items":{"type":"object","properties":{"id":{"type":"string","minLength":1,"maxLength":64},"label":{"type":"string","minLength":1,"maxLength":80},"value":{"type":"string"}},"required":["id","label"],"additionalProperties":false}},"fields":{"type":"array","maxItems":20,"items":{"type":"object","properties":{"id":{"type":"string","minLength":1,"maxLength":64},"label":{"type":"string","minLength":1,"maxLength":80},"type":{"type":"string","enum":["text","textarea","select","checkbox","number"]},"required":{"type":"boolean"},"placeholder":{"type":"string"},"options":{"type":"array","items":{"type":"string"}},"default":{"type":"string"}},"required":["id","label","type"],"additionalProperties":false}}},"required":["kind"],"additionalProperties":false}},"additionalProperties":false}`)

type askUserInput struct {
	Questions []askUserQuestion   `json:"questions"`
	Block     *core.QuestionBlock `json:"block"`
}

type askUserQuestion struct {
	Question    string          `json:"question"`
	Header      string          `json:"header"`
	MultiSelect bool            `json:"multi_select"`
	Options     []askUserOption `json:"options"`
}

type askUserOption struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}

// askUserOutput keeps the contract key order: status, then answers/block or reason.
type askUserOutput struct {
	Status   string                `json:"status"`
	State    string                `json:"state,omitempty"`
	Answers  []core.QuestionAnswer `json:"answers,omitempty"`
	ActionID string                `json:"action_id,omitempty"`
	Values   map[string]string     `json:"values,omitempty"`
	Reason   string                `json:"reason,omitempty"`
	Note     string                `json:"note,omitempty"`
}

type askUserTool struct{}

// askUserGuidance is the head-prompt note shown when ask_user is offered
// (REQ-ECX-011).
const askUserGuidance = "Ask the owner when a decision belongs to them or the task is blocked on an answer they hold, because those choices are not yours to make. " +
	"Do not ask for something the tools can find out (files, search results, command output); check first."

// NewAskUser creates the ask_user tool.
func NewAskUser() core.Tool { return &askUserTool{} }

func (t *askUserTool) Spec() core.ToolSpec {
	return core.ToolSpec{
		Name:        "ask_user",
		Description: "Asks the owner one to three multiple-choice questions and returns the answers.",
		InputSchema: askUserSpec,
	}
}

func (t *askUserTool) Risk(json.RawMessage) core.Risk { return core.RiskRead }

func (t *askUserTool) PromptGuidance() string { return askUserGuidance }

func (t *askUserTool) Call(ctx context.Context, tc core.ToolCtx, raw json.RawMessage) (core.ToolOutput, error) {
	var in askUserInput
	if err := decodeInput(raw, &in); err != nil {
		return inputErrorOutput(err)
	}
	if in.Block != nil {
		if len(in.Questions) > 0 {
			return inputErrorOutput(errBlockOrQuestions())
		}
		if err := question.ValidateBlock(in.Block); err != nil {
			return inputErrorOutput(err)
		}
		if tc.Questions == nil {
			return questionOutput(core.QuestionOutcome{Status: core.QuestionStatusUnavailable, Reason: core.QuestionReasonNoResponder})
		}
		outcome, err := tc.Questions.Ask(ctx, core.QuestionRequest{
			SessionID: tc.SessionID,
			TurnID:    tc.TurnID,
			CallID:    tc.CallID,
			AgentName: tc.AgentName,
			Block:     in.Block,
		})
		if err != nil {
			return errorOutput(err.Error())
		}
		return questionOutput(outcome)
	}
	questions := make([]core.Question, 0, len(in.Questions))
	for _, item := range in.Questions {
		options := make([]core.QuestionOption, 0, len(item.Options))
		for _, option := range item.Options {
			options = append(options, core.QuestionOption{Label: option.Label, Description: option.Description})
		}
		questions = append(questions, core.Question{
			Text:        item.Question,
			Header:      item.Header,
			MultiSelect: item.MultiSelect,
			Options:     options,
		})
	}
	if err := question.Validate(questions); err != nil {
		return inputErrorOutput(err)
	}
	if tc.Questions == nil {
		return questionOutput(core.QuestionOutcome{Status: core.QuestionStatusUnavailable, Reason: core.QuestionReasonNoResponder})
	}
	outcome, err := tc.Questions.Ask(ctx, core.QuestionRequest{
		SessionID: tc.SessionID,
		TurnID:    tc.TurnID,
		CallID:    tc.CallID,
		AgentName: tc.AgentName,
		Questions: questions,
	})
	if err != nil {
		return errorOutput(err.Error())
	}
	return questionOutput(outcome)
}

func errBlockOrQuestions() error {
	return jsonUnmarshalError("provide either questions or block, not both")
}

type jsonUnmarshalError string

func (e jsonUnmarshalError) Error() string { return string(e) }

func questionOutput(outcome core.QuestionOutcome) (core.ToolOutput, error) {
	status := outcome.Status
	if status != core.QuestionStatusAnswered {
		status = core.QuestionStatusUnavailable
	}
	out := askUserOutput{Status: status, State: outcome.State, Reason: outcome.Reason}
	if status == core.QuestionStatusAnswered {
		out.Answers = outcome.Answers
		out.ActionID = outcome.ActionID
		out.Values = outcome.Values
		out.Reason = ""
	}
	if out.Reason == core.QuestionReasonChatReply {
		out.Note = "The owner wrote a chat message instead of using the card. You get it as the next message. End this turn now without an answer of your own."
	}
	data, err := json.Marshal(out)
	if err != nil {
		return core.ToolOutput{Status: core.ToolStatusError, Output: err.Error()}, nil
	}
	return core.ToolOutput{Status: core.ToolStatusSuccess, Output: string(data)}, nil
}
