package livechat

import (
	"github.com/ridhomujizat/lana-harness/internal/workbench"
	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
	"github.com/ridhomujizat/lana-harness/internal/workbench/cmdchat"
)

// LocateCmd finds the Command Code conversation of a Workbench session. It is
// a package var so tests can stub it.
var LocateCmd = locateCmdChat

var _ Transcript = (*cmdchat.Transcript)(nil)

type cmdAdapter struct{}

func init() { Register(cmdAdapter{}) }

func (cmdAdapter) Agent() string { return "cmd" }

func (cmdAdapter) Locate(sess workbench.Session, home string) (claudechat.Conversation, bool) {
	return LocateCmd(sess, home)
}

func (cmdAdapter) Resuming(sess workbench.Session, home string) (claudechat.Conversation, bool) {
	return LocateCmd(sess, home)
}

func (cmdAdapter) Open(path, cwd string) Transcript {
	return cmdchat.Open(path, cwd)
}

// Screen reads Command Code's live status, permission mode, header model and
// dialogs. While an open dialog hides the footer, the last seen permission mode
// is kept on ScreenContext.PermissionMode.
func (cmdAdapter) Screen(ctx ScreenContext, lines []string) Screen {
	screen := cmdchat.ParseScreen(lines)
	mode := screen.Mode
	perm := ctx.PermissionMode
	if mode != "" {
		perm = mode
	} else if perm != "" {
		mode = perm
	}
	res := Screen{
		Status:         screen.Status,
		Mode:           mode,
		Model:          screen.Model,
		Effort:         screen.Effort,
		Version:        screen.Version,
		InputEmpty:     screen.InputEmpty,
		Draft:          boxDraft(lines, "❯"),
		Command:        screen.Command,
		ToolName:       screen.ToolName,
		Path:           screen.Path,
		BarePath:       screen.BarePath,
		WorkingDir:     screen.WorkingDir,
		CutOff:         screen.CutOff,
		Dialog:         screen.Dialog,
		ShowDialog:     screen.Dialog != nil && chatDialogKind(screen.Dialog.Kind),
		PermissionMode: perm,
	}
	if screen.Working {
		res.State = "working"
	}
	return res
}

// ThisOnce answers a Command Code permission or folder-trust dialog with its
// plain single-action yes ("Yes" or "Yes, proceed"), never "don't ask again"
// or "allow all edits this session".
func (cmdAdapter) ThisOnce(d *claudechat.Dialog) (string, bool) {
	return cmdchat.OptionKey(d)
}

func (cmdAdapter) AnswerKeys(d *claudechat.Dialog, option int) [][]byte {
	return cmdchat.AnswerKeySeqs(d, option)
}

func (cmdAdapter) ScreenModel(lines []string) string {
	return cmdchat.ParseScreen(lines).Model
}

// locateCmdChat finds the Command Code conversation of a Workbench session:
// by known conversation id when the core reports one, else by folder and
// session start time under <home>/.commandcode/projects/<slug>/<id>.jsonl
// (spec 101 design.md, T-007). A known id whose transcript file does not exist
// yet is returned with an empty Path so the caller shows "waiting".
func locateCmdChat(sess workbench.Session, home string) (claudechat.Conversation, bool) {
	cwd := sess.Cwd
	if cwd == "" {
		cwd = sess.Dir
	}
	if (sess.ConversationAgent == "cmd" || sess.ResumedAgent == "cmd") && cmdchat.ValidID(sess.ConversationID) {
		conv := claudechat.Conversation{
			SessionID: sess.ConversationID,
			Cwd:       cwd,
			ConfigDir: home,
		}
		if found, ok := cmdchat.FindByID(home, cwd, sess.ConversationID); ok {
			conv.Path = found.Path
			conv.Started = found.Started
			if found.Cwd != "" {
				conv.Cwd = found.Cwd
			}
		}
		return conv, true
	}

	found, ok := cmdchat.FindTranscript(home, cwd, sess.Created)
	if !ok {
		return claudechat.Conversation{}, false
	}
	convCwd := found.Cwd
	if convCwd == "" {
		convCwd = cwd
	}
	return claudechat.Conversation{
		SessionID: found.ID,
		Path:      found.Path,
		Cwd:       convCwd,
		ConfigDir: home,
		Started:   found.Started,
	}, true
}
