// Package livechat holds the chat view of a Workbench pane: the hub that reads
// the session, transcript and screen mirror, the transcript readers, the screen
// dialog state, and the say and answer writes.
//
// Spec 71: the Claude Code chat view of a Workbench pane. The conversation is
// read from the tool's transcript file; the things that only live on the screen
// (the spinner, the permission mode, an open dialog) are read from a headless
// terminal mirror the daemon keeps of the pane. Everything the owner types is
// turned into terminal input written to the same pty.
package livechat

import (
	"errors"
	"os"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/workbench"
	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

// ErrDialogOpen reports a say refused because a dialog is open on the screen.
var ErrDialogOpen = errors.New("dialog open")

// PollInterval is how often a hub re-reads the session, transcript and
// screen (REQ-WC-041). It is a package var so tests can shorten it.
var PollInterval = 300 * time.Millisecond

// IdleStop is how long a hub with no subscriber keeps running before it is
// dropped (REQ-WC-020).
var IdleStop = 30 * time.Second

// WriterIdle is how long a control attachment stays open after the last
// write (REQ-WC-030).
var WriterIdle = 60 * time.Second

// EnterDelay is the pause between the pasted say text and its Enter
// (REQ-WC-031).
var EnterDelay = 80 * time.Millisecond

// KeyGap is the pause between two named keys (REQ-WC-032).
var KeyGap = 30 * time.Millisecond

// LiveInterval is the shortest gap between two live deltas of one hub
// (REQ-WC-041).
var LiveInterval = 250 * time.Millisecond

// CmdGap is the pause between the /model and /effort commands (REQ-WC-034).
var CmdGap = 300 * time.Millisecond

// ModeWait and ModePoll bound one Shift+Tab attempt of the mode setter
// (REQ-WC-033).
var (
	ModeWait = 400 * time.Millisecond
	ModePoll = 50 * time.Millisecond
)

// MirrorWait is how long the mode setter waits for the hub's screen mirror
// to come up.
var MirrorWait = time.Second

// PickerOpenWait, PickerEnterWait, PickerStepWait and
// PickerCloseWait bound the steps of driving an agy model picker
// (REQ-WC-034). They are variables so tests can shorten them.
var (
	PickerOpenWait  = 3 * time.Second
	PickerEnterWait = time.Second
	PickerStepWait  = time.Second
	PickerCloseWait = 2 * time.Second
	PickerLockWait  = time.Second
)

// QuestionOpenWait and QuestionPoll bound how long answering a Codex
// question waits for its answer picker to open (spec 88 REQ-WCX-005).
var (
	QuestionOpenWait = 2 * time.Second
	QuestionPoll     = 50 * time.Millisecond
)

// ResumeHold is how long a hub keeps serving the conversation of a restored
// pane after its agent appeared but before the agent's conversation can be
// located, so the chat does not blink empty in between. It is a variable so
// tests can shorten it.
var ResumeHold = 15 * time.Second

// ModelsTTL is how long the model list probed from an agy pane is reused
// before the picker is walked again. It is a variable so tests can shorten it.
var ModelsTTL = 10 * time.Minute

// viewBackoff is how long a failed view attach waits before it is retried
// (REQ-WC-020).
const viewBackoff = 2 * time.Second

// ViewSwapWait bounds how long a new view attachment opened for a size
// change waits for the core's replay-end marker before it replaces the current
// one (REQ-WC-020). It is a variable so tests can lengthen it, and so tell a
// swap the marker made from one the fallback made.
var ViewSwapWait = 500 * time.Millisecond

const (
	// subBuffer is the per-subscriber event queue; a slower reader is dropped
	// (REQ-WC-041).
	subBuffer = 32
	// snapshotItems is the size of the first transcript window
	// (REQ-WC-015).
	snapshotItems = 400
	// pageItems is the size of a ?before page (REQ-WC-015).
	pageItems = 200
)

// Home returns the home directory the transcript lookup and the command
// scan read. It is a package var so tests can point it at a temp dir.
var Home = os.UserHomeDir

// ChatUpdate is the GET /chat body and the first SSE event of a stream
// (spec 71 api-contract). Reset is true for a full snapshot; a delta omits Meta
// and Live when they did not change.
type ChatUpdate struct {
	Available       bool              `json:"available"`
	Reason          string            `json:"reason,omitempty"`
	Agent           string            `json:"agent"`
	Conversation    *Conversation     `json:"conversation,omitempty"`
	Reset           bool              `json:"reset"`
	TruncatedBefore bool              `json:"truncated_before"`
	Items           []claudechat.Item `json:"items,omitempty"`
	Meta            *claudechat.Meta  `json:"meta,omitempty"`
	Live            *Live             `json:"live"`
}

// chatDelta is an SSE event that carries only what changed.
type chatDelta struct {
	Available       bool              `json:"available"`
	Reason          string            `json:"reason,omitempty"`
	Agent           string            `json:"agent"`
	Conversation    *Conversation     `json:"conversation,omitempty"`
	Reset           bool              `json:"reset"`
	TruncatedBefore bool              `json:"truncated_before,omitempty"`
	Items           []claudechat.Item `json:"items,omitempty"`
	Meta            *claudechat.Meta  `json:"meta,omitempty"`
	Live            *Live             `json:"live,omitempty"`
}

// Conversation names the transcript the chat reads. Path has the home
// directory replaced by "~".
type Conversation struct {
	ID      string    `json:"id"`
	Path    string    `json:"path"`
	Started time.Time `json:"started"`
}

// Live is what only the screen knows (REQ-WC-021/022).
type Live struct {
	State      string             `json:"state"`
	Status     string             `json:"status,omitempty"`
	Mode       string             `json:"mode,omitempty"`
	Model      string             `json:"model,omitempty"`
	Effort     string             `json:"effort,omitempty"`
	InputEmpty bool               `json:"input_empty"`
	Dialog     *claudechat.Dialog `json:"dialog"`
}

// Model is one row of GET …/chat/models: the picker label, whether the model
// is the one in use, its effort levels and the level selected when it was probed.
type Model struct {
	Label   string   `json:"label"`
	Current bool     `json:"current"`
	Efforts []string `json:"efforts"`
	Effort  string   `json:"effort"`
}

// Transcript is the transcript surface the hub and the handlers use.
// claudechat.Transcript, agychat.Transcript and codexReader implement it.
type Transcript interface {
	Poll() ([]claudechat.Item, bool, error)
	Snapshot(int) ([]claudechat.Item, bool)
	Before(string, int) ([]claudechat.Item, bool)
	Meta() claudechat.Meta
	ImageBytes(string) (string, []byte, bool)
}

// HomeDir reads the home directory, or "" when it cannot.
func HomeDir() string {
	home, err := Home()
	if err != nil {
		return ""
	}
	return home
}

// chatDialogKind reports whether a parsed dialog kind is one the chat shows
// (REQ-WC-022).
func chatDialogKind(kind string) bool {
	switch kind {
	case "permission", "plan", "question":
		return true
	}
	return false
}

// chatSize is the mirror size for a session, defaulting like the core.
func chatSize(sess workbench.Session) (cols, rows int) {
	cols, rows = sess.Cols, sess.Rows
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	return cols, rows
}
