package core

import "context"

// Question statuses are the values of QuestionOutcome.Status.
const (
	// QuestionStatusAnswered means the owner answered or skipped every question.
	QuestionStatusAnswered = "answered"
	// QuestionStatusUnavailable means the request ended without answers.
	QuestionStatusUnavailable = "unavailable"
)

// Question reasons are the values of QuestionOutcome.Reason.
const (
	// QuestionReasonNoResponder means the session channel has no responder.
	QuestionReasonNoResponder = "no_responder"
	// QuestionReasonTimeout means the request expired before an answer.
	QuestionReasonTimeout = "timeout"
	// QuestionReasonCancelled means the turn or the daemon was cancelled.
	QuestionReasonCancelled = "cancelled"
	// QuestionReasonInterrupted means the session resumed with an open request.
	QuestionReasonInterrupted = "interrupted"
	// QuestionReasonChatReply means the owner wrote a chat message instead. The
	// message starts the next turn.
	QuestionReasonChatReply = "chat_reply"
)

// Question block lifecycle states recorded on question events.
const (
	QuestionStatePending  = "pending"
	QuestionStateAnswered = "answered"
	QuestionStateExpired  = "expired"
	QuestionStateClosed   = "closed"
)

// Question block kinds (Phase 3 UI blocks).
const (
	QuestionBlockChoice       = "choice"
	QuestionBlockConfirm      = "confirm"
	QuestionBlockQuickReplies = "quick_replies"
	QuestionBlockForm         = "form"
)

// BlockAction is one action button on a confirm or form UI block.
type BlockAction struct {
	ID            string `json:"id"`
	Label         string `json:"label"`
	Style         string `json:"style,omitempty"` // "primary", "danger", "secondary", "quiet"
	HoldToConfirm bool   `json:"hold_to_confirm,omitempty"`
}

// QuickReply is one quick-reply chip in a quick_replies UI block.
type QuickReply struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Value string `json:"value,omitempty"`
}

// FormField is one input field in a form UI block.
// Secret or password fields are forbidden here; use secret_request instead.
type FormField struct {
	ID          string   `json:"id"`
	Label       string   `json:"label"`
	Type        string   `json:"type"` // "text", "textarea", "select", "checkbox", "number"
	Required    bool     `json:"required,omitempty"`
	Placeholder string   `json:"placeholder,omitempty"`
	Options     []string `json:"options,omitempty"`
	Default     string   `json:"default,omitempty"`
}

// QuestionBlock is a declarative UI block attached to an ask_user request.
type QuestionBlock struct {
	Kind         string        `json:"kind"` // "confirm", "quick_replies", "form"
	Title        string        `json:"title,omitempty"`
	Body         string        `json:"body,omitempty"`
	Risk         string        `json:"risk,omitempty"` // e.g. "bash", "write", "workflow", "owner"
	Destructive  bool          `json:"destructive,omitempty"`
	Actions      []BlockAction `json:"actions,omitempty"`
	QuickReplies []QuickReply  `json:"quick_replies,omitempty"`
	Fields       []FormField   `json:"fields,omitempty"`
	// Rows and Text show outside content as plain text, never as Markdown.
	// Source says where the request comes from, such as "Gmail · personal".
	Rows   []BlockRow `json:"rows,omitempty"`
	Text   string     `json:"text,omitempty"`
	Source string     `json:"source,omitempty"`
}

// BlockRow is one labelled value of a UI block, such as To or Subject.
type BlockRow struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// IsDestructive reports whether the block represents a destructive action
// requiring hold-to-confirm and single-open-request locking per session.
func (b *QuestionBlock) IsDestructive() bool {
	if b == nil {
		return false
	}
	if b.Destructive {
		return true
	}
	switch b.Risk {
	case "bash", "write", "workflow", "owner", "exec", "admin":
		return true
	}
	for _, a := range b.Actions {
		if a.HoldToConfirm || a.Style == "danger" {
			return true
		}
	}
	return false
}

// QuestionOption is one answer option of a question.
type QuestionOption struct {
	Label       string
	Description string
}

// Question is one question in a request.
type Question struct {
	Text        string
	Header      string
	MultiSelect bool
	Options     []QuestionOption
}

// QuestionRequest is a request for the owner to answer one or more questions
// or respond to a declarative UI block.
type QuestionRequest struct {
	SessionID string
	TurnID    string
	CallID    string
	RequestID string
	AgentName string
	Questions []Question
	Block     *QuestionBlock
	ExpiresAt int64 // Unix ms
}

// QuestionAnswer is the answer to one question.
type QuestionAnswer struct {
	Question string   `json:"question"`           // Question.Text
	Selected []string `json:"selected,omitempty"` // option labels, in option order
	Other    string   `json:"other,omitempty"`    // empty unless typed
	Skipped  bool     `json:"skipped,omitempty"`
}

// QuestionOutcome is the result of a request.
type QuestionOutcome struct {
	Status   string            `json:"status"`              // QuestionStatusAnswered or QuestionStatusUnavailable
	State    string            `json:"state,omitempty"`     // pending, answered, expired, closed
	Reason   string            `json:"reason,omitempty"`    // when unavailable
	Answers  []QuestionAnswer  `json:"answers,omitempty"`   // when choice answered, one per question
	ActionID string            `json:"action_id,omitempty"` // when block answered
	Values   map[string]string `json:"values,omitempty"`    // when form block answered
}

// QuestionService asks the session's channel responder and waits for the answer.
type QuestionService interface {
	Ask(ctx context.Context, req QuestionRequest) (QuestionOutcome, error)
}
