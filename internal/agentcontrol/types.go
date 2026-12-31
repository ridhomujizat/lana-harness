// Package agentcontrol owns the coding agents that a Lana agent starts in the
// Workbench (spec 101): their records, limits, folders, worktrees, asks,
// answers and state. It imports core and internal packages only; the registry,
// the owner's words, the current config and the hardline matcher arrive as the
// small interfaces below.
package agentcontrol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/workbench"
	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
	"github.com/ridhomujizat/lana-harness/internal/workbench/gitinfo"
)

// Coding agent states (API-WBA-004).
const (
	StateStarting      = "starting"
	StateWorking       = "working"
	StateLanaAnswering = "lana_answering"
	StateNeedsOwner    = "needs_owner"
	StateDone          = "done"
	StateFailed        = "failed"
	StateStopped       = "stopped"
)

// Ask kinds and classes.
const (
	AskKindPermission = "permission"
	AskKindQuestion   = "question"

	ClassLight = "light"
	ClassHeavy = "heavy"
)

// Answer actor names (API-WBA-005).
const (
	ByRule     = "rule"
	ByAgent    = "agent"
	ByOwner    = "owner"
	ByTerminal = "terminal"
)

// Refusal codes (API-WBA-003, API-WBA-007).
const (
	CodeWorkbenchOff         = "workbench_off"
	CodeAgentNotAllowed      = "agent_not_allowed"
	CodeFolderNotAllowed     = "folder_not_allowed"
	CodeLimitReached         = "limit_reached"
	CodeNotFound             = "not_found"
	CodeInPlaceRefused       = "in_place_refused"
	CodeFolderBusy           = "folder_busy"
	CodeAskIsHeavy           = "ask_is_heavy"
	CodeQuoteNotFound        = "quote_not_found"
	CodeAskGone              = "ask_gone"
	CodeAskOpen              = "ask_open"
	CodeControlLocked        = "control_locked"
	CodeWorkbenchUnavailable = "workbench_unavailable"
	CodeStartFailed          = "start_failed"
	CodeNotResumable         = "not_resumable"
	CodeFolderMissing        = "folder_missing"
	CodeInvalidRequest       = "invalid_request"
)

// Active reports whether a state counts toward the agent limit (REQ-WBA-012).
func Active(state string) bool {
	switch state {
	case StateStarting, StateWorking, StateLanaAnswering, StateNeedsOwner:
		return true
	}
	return false
}

// Endable reports whether a state is an ended state a record can be pruned
// from (REQ-WBA-004 persistence).
func ended(state string) bool {
	switch state {
	case StateDone, StateFailed, StateStopped:
		return true
	}
	return false
}

// ErrCoreUnavailable reports that the Workbench core is not running.
var ErrCoreUnavailable = errors.New("agentcontrol: workbench core is not running")

// RefusalError is a stated refusal with its contract code.
type RefusalError struct {
	Code    string
	Message string
}

func (e *RefusalError) Error() string { return e.Message }

// Refuse builds a refusal with its contract code.
func Refuse(code, format string, args ...any) *RefusalError {
	return &RefusalError{Code: code, Message: fmt.Sprintf(format, args...)}
}

// RefusalCode returns the contract code of err, or "" when it is not a refusal.
func RefusalCode(err error) string {
	var r *RefusalError
	if errors.As(err, &r) {
		return r.Code
	}
	return ""
}

// Caller identifies who asks for a coding agent action. Owner actions come
// through the web routes; Lana agent actions come through the tool. Agent is
// the Lana agent name, Chat the owning (or current) chat session id, and Turn
// the turn that made the call when there is one.
type Caller struct {
	Agent string
	Chat  string
	Turn  string
	Owner bool
}

// Event is what the service tells the notice layer about (spec 101 notices).
// The notice layer (T-006) decides how to save and send it.
type Event struct {
	Kind    string `json:"kind"` // "ask" or "failed"
	Chat    string `json:"chat"`
	AgentID string `json:"agent_id"`
	Name    string `json:"name,omitempty"`
	AskID   string `json:"ask_id,omitempty"`
	Class   string `json:"class,omitempty"`
	Reason  string `json:"reason,omitempty"`
	State   string `json:"state,omitempty"`
}

// Event ask and failed kinds.
const (
	EventAsk    = "ask"
	EventFailed = "failed"
)

// OwnerMessage is one message the owner wrote in a chat (never a runtime note).
type OwnerMessage struct {
	Text string
	At   time.Time
}

// OwnerMessages reads the owner's messages of one chat in order.
type OwnerMessages interface {
	OwnerMessages(ctx context.Context, chatID string) ([]OwnerMessage, error)
}

// OwnerMessagesFunc adapts a function to OwnerMessages.
type OwnerMessagesFunc func(ctx context.Context, chatID string) ([]OwnerMessage, error)

// OwnerMessages calls f.
func (f OwnerMessagesFunc) OwnerMessages(ctx context.Context, chatID string) ([]OwnerMessage, error) {
	return f(ctx, chatID)
}

// Hardline is tools/permission.MatchHardline as an interface, so this package
// obeys the import rules of internal/archtest.
type Hardline interface {
	Match(tool string, input json.RawMessage, workspace, home string) *core.HardlineMatch
}

// HardlineFunc adapts a function to Hardline.
type HardlineFunc func(tool string, input json.RawMessage, workspace, home string) *core.HardlineMatch

// Match calls f.
func (f HardlineFunc) Match(tool string, input json.RawMessage, workspace, home string) *core.HardlineMatch {
	return f(tool, input, workspace, home)
}

// Config is the current Lana agent and provider config. The daemon reads it
// live so settings apply to the next action (REQ-WBA-004).
type Config interface {
	Agent(name string) (core.AgentConfig, bool)
	Provider(name string) (core.ProviderConfig, bool)
}

// PaneScreen is what the service reads from one Workbench pane: whether the
// coding agent's input box is ready, its live screen rows and open dialog.
type PaneScreen struct {
	Ready      bool
	InputEmpty bool
	State      string
	Status     string
	Lines      []string
	Dialog     *claudechat.Dialog
	Command    string
	ToolName   string
	Path       string
	WorkingDir string
	CutOff     bool
	// Draft is the text still in the input box, wrapped rows included.
	Draft string
	// Stale marks a failed or late screen read: an empty Dialog then does
	// not prove that the open ask was answered.
	Stale          bool
	ConversationID string
	// TranscriptMarker identifies the newest transcript item, so a new owner
	// or agent message can be told from a screen repaint.
	TranscriptMarker string
}

// Core is the Workbench port the service needs. A fake implements it in tests.
type Core interface {
	Create(ctx context.Context, opts workbench.CreateOptions) (workbench.Session, error)
	Get(ctx context.Context, id string) (workbench.Session, error)
	List(ctx context.Context) ([]workbench.Session, error)
	Kill(ctx context.Context, id string) error
	Restart(ctx context.Context, id string) (workbench.Session, error)
	Screen(ctx context.Context, sessionID string) (PaneScreen, error)
	Say(ctx context.Context, sessionID, text string) error
	// Submit presses Enter alone, for a text that is still in the input box.
	// It must not press it while a dialog is open.
	Submit(ctx context.Context, sessionID string) error
	// WriteAnswer opens a pending question's answer picker when the tool has
	// one, then writes the key sequences to the pane.
	WriteAnswer(ctx context.Context, sessionID, agent string, seqs [][]byte) error
}

// AskOption is one option of an open ask (API-WBA-004).
type AskOption struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// Ask is the public form of an open ask (API-WBA-004).
type Ask struct {
	AskID   string      `json:"ask_id"`
	Kind    string      `json:"kind"`
	Title   string      `json:"title"`
	Body    string      `json:"body"`
	Options []AskOption `json:"options"`
	Class   string      `json:"class"`
	Reason  string      `json:"reason"`
	AskedAt time.Time   `json:"asked_at"`
}

// openAsk is the stored ask: the public fields plus the fingerprint and the
// classifier's details needed for the stale check and Full auto.
type openAsk struct {
	Ask
	Fingerprint string `json:"fingerprint,omitempty"`
	Command     string `json:"command,omitempty"`
	Outside     bool   `json:"outside,omitempty"`
	CutOff      bool   `json:"cut_off,omitempty"`
}

// view returns the public ask copy.
func (a *openAsk) view() *Ask {
	if a == nil {
		return nil
	}
	v := a.Ask
	if v.Options == nil {
		v.Options = []AskOption{}
	}
	return &v
}

// AnswerEntry is one row of the answer log (API-WBA-005).
type AnswerEntry struct {
	At     time.Time `json:"at"`
	AskID  string    `json:"ask_id"`
	By     string    `json:"by"`
	Who    string    `json:"who"`
	Asked  string    `json:"asked"`
	Answer string    `json:"answer"`
	Class  string    `json:"class"`
	Reason string    `json:"reason"`
	Quote  string    `json:"quote"`
}

// ChatState is the per-chat state kept with the records (design persistence).
// OpenNotices is T-006's data, kept as raw JSON so the notice file owns the
// shape.
type ChatState struct {
	OpenNotices []json.RawMessage `json:"open_notices,omitempty"`
	WakeCounter int               `json:"wake_counter,omitempty"`
	Locked      bool              `json:"locked,omitempty"`
	// OwnerAt is the time of the newest owner message the notice layer has
	// counted, so a new owner message resets the wake counter (T-006).
	OwnerAt time.Time `json:"owner_at,omitempty"`
}

// Record is one coding agent as the store keeps it.
type Record struct {
	ID               string        `json:"id"`
	LanaAgent        string        `json:"lana_agent"`
	Chat             string        `json:"chat"`
	WorkbenchSession string        `json:"workbench_session,omitempty"`
	Agent            string        `json:"agent"`
	Account          string        `json:"account"`
	Model            string        `json:"model"`
	Permission       string        `json:"permission"`
	Name             string        `json:"name"`
	Assignment       string        `json:"assignment"`
	Repo             string        `json:"repo"`
	Folder           string        `json:"folder"`
	Branch           string        `json:"branch,omitempty"`
	Worktree         bool          `json:"worktree"`
	FullAuto         bool          `json:"full_auto"`
	FullAutoQuote    string        `json:"full_auto_quote,omitempty"`
	ConversationID   string        `json:"conversation_id,omitempty"`
	State            string        `json:"state"`
	Now              string        `json:"now,omitempty"`
	Ask              *openAsk      `json:"ask,omitempty"`
	Answers          []AnswerEntry `json:"answers,omitempty"`
	Error            string        `json:"error,omitempty"`
	StartedAt        time.Time     `json:"started_at"`
	EndedAt          *time.Time    `json:"ended_at,omitempty"`
	AutoAnsweredFP   string        `json:"auto_answered_fp,omitempty"`
	AutoAnsweredAt   time.Time     `json:"auto_answered_at,omitempty"`
	// DoneMarker is the transcript marker at the moment the agent became Done.
	DoneMarker string `json:"done_marker,omitempty"`
	// Turn is the message typed last, until its turn was seen to start.
	Turn *typedTurn `json:"turn,omitempty"`
}

// Item is one coding agent in the list (API-WBA-004).
type Item struct {
	ID               string     `json:"id"`
	Name             string     `json:"name"`
	Agent            string     `json:"agent"`
	WorkbenchSession string     `json:"workbench_session"`
	Chat             string     `json:"chat"`
	Repo             string     `json:"repo"`
	Folder           string     `json:"folder"`
	Worktree         bool       `json:"worktree"`
	Branch           string     `json:"branch"`
	State            string     `json:"state"`
	Now              string     `json:"now"`
	FullAuto         bool       `json:"full_auto"`
	Answers          int        `json:"answers"`
	Ask              *Ask       `json:"ask"`
	Error            string     `json:"error"`
	CanResume        bool       `json:"can_resume"`
	StartedAt        time.Time  `json:"started_at"`
	EndedAt          *time.Time `json:"ended_at"`
}

// Item returns the public list item of the record. The caller holds the
// service lock or owns the record.
func (r *Record) Item() Item {
	it := Item{
		ID: r.ID, Name: r.Name, Agent: r.Agent, WorkbenchSession: r.WorkbenchSession,
		Chat: r.Chat, Repo: r.Repo, Folder: r.Folder, Worktree: r.Worktree, Branch: r.Branch,
		State: r.State, Now: r.Now, FullAuto: r.FullAuto, Answers: len(r.Answers),
		Ask: r.Ask.view(), Error: r.Error, CanResume: r.State == StateFailed || r.State == StateStopped,
		StartedAt: r.StartedAt, EndedAt: r.EndedAt,
	}
	return it
}

// ListResult is the answer of API-WBA-004.
type ListResult struct {
	Core       string `json:"core"`
	MaxAgents  int    `json:"max_agents"`
	Active     int    `json:"active"`
	CanControl bool   `json:"can_control"`
	Items      []Item `json:"items"`
}

// Detail is the answer of API-WBA-005 and what read returns.
type Detail struct {
	Item
	Assignment string        `json:"assignment"`
	Log        []AnswerEntry `json:"log"`
	Messages   []string      `json:"messages,omitempty"`
}

// Result is the answer of start, send, answer and stop: the item and notes.
type Result struct {
	Item
	Notes []string `json:"notes,omitempty"`
}

// ReconcileResult is what the daemon-start compare changed.
type ReconcileResult struct {
	Core    string   `json:"core"`
	Failed  []string `json:"failed,omitempty"`
	Removed []string `json:"removed,omitempty"`
}

// Options configures a Service.
type Options struct {
	// Home is LANA_HOME; the store is <Home>/workbench/coding-agents.json.
	Home string
	// OwnerHome is the owner's home folder for ~ expansion. Empty uses
	// os.UserHomeDir.
	OwnerHome string
	Core      Core
	Config    Config
	// OwnerMessages reads the owner's words in a chat.
	OwnerMessages OwnerMessages
	// Hardline is tools/permission.MatchHardline; nil means no external floor.
	Hardline Hardline
	// Git is the gitinfo runner; nil builds one allowing the owner's home,
	// os.TempDir and LANA_HOME.
	Git *gitinfo.Runner
	// Now is the clock; nil uses time.Now.
	Now func() time.Time
	// Log receives observability lines; nil uses slog.Default.
	Log *slog.Logger
	// Notify receives an event for the notice layer (T-006). Optional.
	Notify func(Event)
	// ReadyTimeout bounds the wait for the coding agent's input box. Default
	// 60 seconds.
	ReadyTimeout time.Duration
	// ReadyPoll is the gap between ready checks. Default 100ms.
	ReadyPoll time.Duration
}
