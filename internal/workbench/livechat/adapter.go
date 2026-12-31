package livechat

import (
	"strings"
	"sync"

	"github.com/ridhomujizat/lana-harness/internal/workbench"
	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

// Adapter describes how the chat view talks to one coding tool. Each tool
// registers one from an init in its own file in this package, with Register;
// adding a tool needs a new file and no change to a shared one.
type Adapter interface {
	// Agent is the session's Agent value ("claude", "agy", "codex", ...).
	Agent() string
	// Locate finds the conversation of a pane.
	Locate(sess workbench.Session, home string) (claudechat.Conversation, bool)
	// Resuming finds the conversation of a restored pane before its agent runs.
	Resuming(sess workbench.Session, home string) (claudechat.Conversation, bool)
	// Open opens the transcript at path.
	Open(path, cwd string) Transcript
	// Screen reads the live state and open dialog from the pane's screen rows.
	Screen(ctx ScreenContext, lines []string) Screen
	// ThisOnce returns the key of the "yes, this once" option of an ask. It
	// must never return an option that always allows or changes the mode; an
	// ask whose adapter finds none is heavy.
	ThisOnce(d *claudechat.Dialog) (key string, ok bool)
}

// ScreenContext is the screen input of Adapter.Screen: the mirror's cell marks,
// the permission mode the hub remembers, and the transcript's mode.
type ScreenContext struct {
	Marked         [][]bool
	PermissionMode string
	TranscriptMode string
}

// Screen is the normalized screen state a tool's dialog reader produces.
type Screen struct {
	// State is the state the screen itself shows ("exited", "working",
	// "idle"), or "" when the session's AgentState stands.
	State      string
	Status     string
	Mode       string
	Model      string
	Effort     string
	Version    string
	InputEmpty bool
	// Draft is the text in the input box with all its wrapped rows, or the
	// marker a tool shows in place of a long paste. It may be a placeholder; it
	// is only compared with a text that was typed (see DraftHolds).
	Draft string
	// Command is the shell command named by an open approval dialog.
	Command string
	// ToolName and Path name a file tool approval dialog's tool and target.
	ToolName string
	Path     string
	// BarePath is the bare file name the dialog showed when the full path is
	// not known; the hub resolves it from the transcript when it can.
	BarePath string
	// WorkingDir is the working directory a shell approval dialog names.
	WorkingDir string
	// CutOff reports that the command or path text is cut off on screen.
	CutOff          bool
	Dialog          *claudechat.Dialog
	ShowDialog      bool
	QuestionPending bool
	PermissionMode  string
}

// AnswerKeyer is an optional adapter capability: the key sequence that answers
// a dialog option by index.
type AnswerKeyer interface {
	AnswerKeys(d *claudechat.Dialog, option int) [][]byte
}

// QuestionOpener is an optional adapter capability: it opens the tool's answer
// picker when a pending question still waits for it.
type QuestionOpener interface {
	OpenQuestion(h *Hub)
}

// Commander is an optional adapter capability: the slash commands the tool's
// chat answers.
type Commander interface {
	Commands(cwd, home string) []claudechat.Command
}

// ScreenModeler is an optional adapter capability: the model named by the
// screen footer that the model routes cache against.
type ScreenModeler interface {
	ScreenModel(lines []string) string
}

// SubagentReader is an optional adapter capability: a tool whose subagents have
// their own transcripts.
type SubagentReader interface {
	OpenSubagent(conv claudechat.Conversation, agentID, home string) (Subagent, bool)
}

// Subagent is one subagent transcript opened from its parent conversation.
// FromTask marks a tool that records the subagent's title and type on the
// parent conversation's task rather than in its own meta file.
type Subagent struct {
	Transcript Transcript
	Meta       claudechat.SubagentMeta
	FromTask   bool
}

var (
	adaptersMu sync.RWMutex
	adapters   = map[string]Adapter{}
)

// Register adds a tool's chat adapter to the registry. A tool's adapter file
// calls Register from init(). It panics on an empty agent or a duplicate, so a
// broken registration fails at start, not on the first chat.
func Register(a Adapter) {
	if a == nil {
		panic("livechat: nil adapter")
	}
	name := strings.TrimSpace(a.Agent())
	if name == "" {
		panic("livechat: adapter with empty agent")
	}
	adaptersMu.Lock()
	defer adaptersMu.Unlock()
	if _, exists := adapters[name]; exists {
		panic("livechat: duplicate adapter " + name)
	}
	adapters[name] = a
}

func lookupAdapter(agent string) (Adapter, bool) {
	adaptersMu.RLock()
	defer adaptersMu.RUnlock()
	a, ok := adapters[agent]
	return a, ok
}

// adapterFor returns the adapter of agent, falling back to claude's for an
// agent the chat does not serve, as the chat always did.
func adapterFor(agent string) Adapter {
	if a, ok := lookupAdapter(agent); ok {
		return a
	}
	a, _ := lookupAdapter("claude")
	return a
}

// Supported reports whether the chat view serves an agent.
func Supported(agent string) bool {
	_, ok := lookupAdapter(agent)
	return ok
}

// AdapterFor returns the registered adapter of agent, or false when the chat
// view does not serve it.
func AdapterFor(agent string) (Adapter, bool) {
	return lookupAdapter(agent)
}

// Locate finds the conversation of a session's agent.
func Locate(agent string, sess workbench.Session, home string) (claudechat.Conversation, bool) {
	return adapterFor(agent).Locate(sess, home)
}

// OpenTranscript opens the transcript of a session's agent.
func OpenTranscript(agent, path, cwd string) Transcript {
	return adapterFor(agent).Open(path, cwd)
}

// ThisOnce returns the key of the ask's "yes, this once" option.
func ThisOnce(agent string, d *claudechat.Dialog) (string, bool) {
	return adapterFor(agent).ThisOnce(d)
}

// AnswerKeys returns the key sequences that answer an option of d, or false
// when the agent has no option answers.
func AnswerKeys(agent string, d *claudechat.Dialog, option int) ([][]byte, bool) {
	a, ok := adapterFor(agent).(AnswerKeyer)
	if !ok {
		return nil, false
	}
	return a.AnswerKeys(d, option), true
}

// HasOptionAnswers reports whether the agent's adapter answers dialog options by
// index.
func HasOptionAnswers(agent string) bool {
	_, ok := adapterFor(agent).(AnswerKeyer)
	return ok
}

// OpenQuestion opens a pending question's answer picker when the agent's
// adapter has one.
func OpenQuestion(agent string, h *Hub) {
	if a, ok := adapterFor(agent).(QuestionOpener); ok {
		a.OpenQuestion(h)
	}
}

// Commands returns the tool's chat slash commands; nil when the tool has none.
// The folder is the located conversation's cwd, else the session's cwd, else
// its dir, as the chat command scan always used.
func Commands(agent string, sess workbench.Session, home string) []claudechat.Command {
	commander, ok := adapterFor(agent).(Commander)
	if !ok {
		return nil
	}
	cwd := sess.Cwd
	if cwd == "" {
		cwd = sess.Dir
	}
	if conv, found := Locate(agent, sess, home); found && conv.Cwd != "" {
		cwd = conv.Cwd
	}
	return commander.Commands(cwd, home)
}

// ScreenModel returns the model named by a screen footer for the agent.
func ScreenModel(agent string, lines []string) string {
	if a, ok := adapterFor(agent).(ScreenModeler); ok {
		return a.ScreenModel(lines)
	}
	return agyScreenModel(lines)
}

// thisOnceOption picks the first option whose label is a plain "yes" answer,
// never one that always allows or changes the mode. It only answers the dialog
// kinds passed in.
func thisOnceOption(d *claudechat.Dialog, kinds ...string) (string, bool) {
	if d == nil {
		return "", false
	}
	kindShown := false
	for _, kind := range kinds {
		if d.Kind == kind {
			kindShown = true
			break
		}
	}
	if !kindShown {
		return "", false
	}
	for _, opt := range d.Options {
		label := strings.ToLower(strings.TrimSpace(opt.Label))
		if !strings.HasPrefix(label, "yes") {
			continue
		}
		if strings.Contains(label, "always") || strings.Contains(label, "don't ask") ||
			strings.Contains(label, "switch to") || strings.Contains(label, "auto mode") ||
			strings.Contains(label, "persist") || strings.Contains(label, "manually") {
			continue
		}
		if opt.Key != "" {
			return opt.Key, true
		}
	}
	return "", false
}
