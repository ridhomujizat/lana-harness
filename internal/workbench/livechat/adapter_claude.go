package livechat

import (
	"os"
	"path/filepath"

	"github.com/ridhomujizat/lana-harness/internal/workbench"
	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

// LocateClaude finds the Claude Code conversation of a Workbench session. It is
// a package var so tests can stub it.
var LocateClaude = claudechat.Locate

var _ Transcript = (*claudechat.Transcript)(nil)

type claudeAdapter struct{}

func init() { Register(claudeAdapter{}) }

func (claudeAdapter) Agent() string { return "claude" }

func (claudeAdapter) Locate(sess workbench.Session, home string) (claudechat.Conversation, bool) {
	return LocateClaude(sess.PID, home)
}

// Resuming finds the conversation a restored Claude pane is about to resume.
// Locate needs a running process, so the transcript is found by id.
func (claudeAdapter) Resuming(sess workbench.Session, home string) (claudechat.Conversation, bool) {
	conv := claudechat.Conversation{SessionID: sess.ConversationID, Cwd: sess.Cwd, ConfigDir: sess.AgentConfigDir}
	if conv.Cwd == "" {
		conv.Cwd = sess.Dir
	}
	if conv.ConfigDir == "" {
		conv.ConfigDir = filepath.Join(home, ".claude")
	}
	conv.Path = claudechat.TranscriptPath(conv.ConfigDir, conv.SessionID)
	return conv, conv.Path != ""
}

func (claudeAdapter) Open(path, cwd string) Transcript {
	return claudechat.Open(path, cwd)
}

func (claudeAdapter) Screen(ctx ScreenContext, lines []string) Screen {
	screen := claudechat.ParseScreenMarked(lines, ctx.Marked)
	return Screen{
		Status:         screen.Status,
		Mode:           screen.Mode,
		Effort:         screen.Effort,
		InputEmpty:     screen.InputEmpty,
		Draft:          boxDraft(lines, "❯"),
		Command:        screen.Command,
		WorkingDir:     screen.WorkingDir,
		ToolName:       screen.ToolName,
		Path:           screen.Path,
		CutOff:         screen.CutOff,
		Dialog:         screen.Dialog,
		ShowDialog:     screen.Dialog != nil && chatDialogKind(screen.Dialog.Kind),
		PermissionMode: ctx.PermissionMode,
	}
}

// ThisOnce answers a Claude Code permission or folder trust prompt with its
// plain yes, never "always allow", "don't ask again" or the auto mode switch.
func (claudeAdapter) ThisOnce(d *claudechat.Dialog) (string, bool) {
	return thisOnceOption(d, "permission", "other")
}

func (claudeAdapter) Commands(cwd, home string) []claudechat.Command {
	return claudechat.Commands(cwd, home)
}

func (claudeAdapter) OpenSubagent(conv claudechat.Conversation, agentID, home string) (Subagent, bool) {
	jsonl, metaPath := claudechat.SubagentPaths(conv.Path, agentID)
	if _, err := os.Stat(jsonl); err != nil {
		return Subagent{}, false
	}
	meta, _ := claudechat.ReadSubagentMeta(metaPath)
	return Subagent{Transcript: claudechat.OpenSubagent(jsonl, conv.Cwd), Meta: meta}, true
}
