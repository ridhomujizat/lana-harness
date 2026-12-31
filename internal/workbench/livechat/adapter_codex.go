package livechat

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/workbench"
	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
	"github.com/ridhomujizat/lana-harness/internal/workbench/codexchat"
)

// LocateCodex finds the Codex conversation of a Workbench session. It is a
// package var so tests can stub it.
var LocateCodex = locateCodexChat

// codexReader adapts a codexchat.Transcript to Transcript. A Codex rollout
// carries no images, so ImageBytes reports none (spec 88 REQ-WCX-005).
type codexReader struct{ *codexchat.Transcript }

// ImageBytes reports that a Codex rollout holds no images.
func (codexReader) ImageBytes(string) (string, []byte, bool) { return "", nil, false }

var _ Transcript = (*codexReader)(nil)

type codexAdapter struct{}

func init() { Register(codexAdapter{}) }

func (codexAdapter) Agent() string { return "codex" }

func (codexAdapter) Locate(sess workbench.Session, home string) (claudechat.Conversation, bool) {
	return LocateCodex(sess, home)
}

func (codexAdapter) Resuming(sess workbench.Session, home string) (claudechat.Conversation, bool) {
	return LocateCodex(sess, home)
}

func (codexAdapter) Open(path, cwd string) Transcript {
	return codexReader{codexchat.Open(path, cwd)}
}

// Screen reads Codex's footer, state and dialogs; the permission preset is
// remembered across screens whose footer does not name one.
func (codexAdapter) Screen(ctx ScreenContext, lines []string) Screen {
	screen := codexchat.ParseScreen(lines)
	res := Screen{
		Status:          screen.Status,
		Effort:          screen.Effort,
		Model:           screen.Model,
		InputEmpty:      screen.InputEmpty,
		Draft:           screen.Input,
		Command:         screen.Command,
		ToolName:        screen.ToolName,
		Path:            screen.Path,
		CutOff:          screen.CutOff,
		Dialog:          screen.Dialog,
		ShowDialog:      screen.Dialog != nil && (chatDialogKind(screen.Dialog.Kind) || screen.Dialog.Kind == "dialog"),
		QuestionPending: screen.Question != nil && !screen.Question.Open,
		PermissionMode:  ctx.PermissionMode,
	}
	if screen.Mode == codexchat.ModePlan {
		res.Mode = codexchat.ModePlan
	} else {
		perm := ctx.PermissionMode
		if screen.Mode != "" {
			perm = screen.Mode
		}
		res.PermissionMode = perm
		switch {
		case perm != "":
			res.Mode = perm
		case ctx.TranscriptMode != "" && ctx.TranscriptMode != codexchat.ModePlan:
			res.Mode = ctx.TranscriptMode
		default:
			res.Mode = codexchat.ModeDefault
		}
	}
	switch {
	case screen.Exited:
		res.State = "exited"
	case screen.Working:
		res.State = "working"
	case screen.Idle:
		res.State = "idle"
	}
	return res
}

func (codexAdapter) ThisOnce(d *claudechat.Dialog) (string, bool) {
	if d != nil && d.Kind == "dialog" {
		// Codex asks "Trust this folder?" with a "Trust and continue" option
		// for the worktree Lana just made; it is the one safe choice.
		for _, opt := range d.Options {
			label := strings.ToLower(strings.TrimSpace(opt.Label))
			if strings.HasPrefix(label, "trust and continue") && opt.Key != "" {
				return opt.Key, true
			}
		}
	}
	return thisOnceOption(d, "permission")
}

func (codexAdapter) AnswerKeys(d *claudechat.Dialog, option int) [][]byte {
	return codexchat.AnswerKeySeqs(d, option)
}

// OpenQuestion opens Codex's question answer picker when the question is still
// pending on screen, then waits for it, so the answer keys that follow land on
// the picker instead of the main prompt. It is a no-op while the picker is
// already open or no question is pending (spec 88 REQ-WCX-005).
func (codexAdapter) OpenQuestion(h *Hub) {
	h.mu.Lock()
	live, agent := h.live, h.agent
	h.mu.Unlock()
	if agent != "codex" || live == nil || live.Dialog == nil || live.Dialog.Kind != "question" {
		return
	}

	h.AddView()
	defer h.RemoveView()
	mirror := h.WaitMirror(MirrorWait)
	if mirror == nil {
		return
	}
	if q := codexchat.ParseScreen(mirror.Lines()).Question; q == nil || q.Open {
		return
	}
	if err := h.Write([]byte(codexchat.QuestionOpenKey)); err != nil {
		return
	}
	deadline := time.Now().Add(QuestionOpenWait)
	for {
		if q := codexchat.ParseScreen(mirror.Lines()).Question; q != nil && q.Open {
			return
		}
		if !time.Now().Before(deadline) {
			return
		}
		time.Sleep(QuestionPoll)
	}
}

func (codexAdapter) OpenSubagent(conv claudechat.Conversation, agentID, home string) (Subagent, bool) {
	codexHome := conv.ConfigDir
	if codexHome == "" {
		codexHome = CodexOwnerHome(home)
	}
	path, found := codexchat.Locate(codexHome, agentID)
	if !found {
		return Subagent{}, false
	}
	return Subagent{Transcript: codexReader{codexchat.Open(path, conv.Cwd)}, FromTask: true}, true
}

// locateCodexChat finds the Codex conversation of a Workbench session (spec 88
// REQ-WCX-005): the id and CODEX_HOME the core recorded for the pane. An empty
// home is the owner's CODEX_HOME, else ~/.codex. A known id whose rollout does
// not exist yet is reported with an empty Path, which the caller shows as
// waiting.
func locateCodexChat(sess workbench.Session, home string) (claudechat.Conversation, bool) {
	if sess.ConversationAgent != "codex" || !codexchat.ValidID(sess.ConversationID) {
		return claudechat.Conversation{}, false
	}
	cwd := sess.Cwd
	if cwd == "" {
		cwd = sess.Dir
	}
	codexHome := sess.AgentConfigDir
	if codexHome == "" {
		codexHome = CodexOwnerHome(home)
	}
	conv := claudechat.Conversation{
		SessionID: sess.ConversationID,
		Cwd:       cwd,
		ConfigDir: codexHome,
	}
	if path, found := codexchat.Locate(codexHome, sess.ConversationID); found {
		conv.Path = path
		conv.Started = codexRolloutStarted(path)
	}
	return conv, true
}

// codexRolloutStarted reads the timestamp of the first line of a Codex rollout
// JSONL file (session_meta.payload.timestamp or line timestamp).
func codexRolloutStarted(path string) time.Time {
	f, err := os.Open(path)
	if err != nil {
		return time.Time{}
	}
	defer func() { _ = f.Close() }()
	line, err := bufio.NewReader(f).ReadString('\n')
	if err != nil && line == "" {
		return time.Time{}
	}
	var head struct {
		Timestamp string `json:"timestamp"`
		Payload   struct {
			Timestamp string `json:"timestamp"`
		} `json:"payload"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(line)), &head) != nil {
		return time.Time{}
	}
	raw := head.Payload.Timestamp
	if raw == "" {
		raw = head.Timestamp
	}
	if raw == "" {
		return time.Time{}
	}
	at, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}
	}
	return at
}

// CodexOwnerHome is the built-in Codex account's home: $CODEX_HOME when set,
// else the owner's ~/.codex (spec 88 REQ-WCX-005).
func CodexOwnerHome(home string) string {
	if dir := strings.TrimSpace(os.Getenv("CODEX_HOME")); dir != "" {
		return filepath.Clean(dir)
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".codex")
}
