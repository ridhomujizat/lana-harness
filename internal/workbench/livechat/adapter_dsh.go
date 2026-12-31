package livechat

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/ridhomujizat/lana-harness/internal/workbench"
	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
	"github.com/ridhomujizat/lana-harness/internal/workbench/dshchat"
)

// DshJournalLabel is the Workbench session label that names the dsh journal
// file `lana workbench dsh --journal` writes. The service that starts a dsh
// pane sets it on the session, so the chat view can find the journal without
// reading the pane's screen or command line.
const DshJournalLabel = "lana.dsh_journal"

// LocateDsh finds the dsh journal of a Workbench session. It is a package var
// so tests can stub it.
var LocateDsh = locateDshChat

var _ Transcript = (*dshchat.Transcript)(nil)

type dshAdapter struct{}

func init() { Register(dshAdapter{}) }

func (dshAdapter) Agent() string { return dshchat.Agent }

func (dshAdapter) Locate(sess workbench.Session, home string) (claudechat.Conversation, bool) {
	return LocateDsh(sess, home)
}

func (dshAdapter) Resuming(sess workbench.Session, home string) (claudechat.Conversation, bool) {
	return LocateDsh(sess, home)
}

func (dshAdapter) Open(path, cwd string) Transcript {
	return dshchat.Open(path, cwd)
}

// Screen reads the simple terminal `lana workbench dsh` draws: its live status
// line, chat input and open permission dialog.
func (dshAdapter) Screen(ctx ScreenContext, lines []string) Screen {
	screen := dshchat.ParseScreen(lines)
	return Screen{
		Status:         screen.Status,
		Model:          screen.Model,
		InputEmpty:     screen.InputEmpty,
		Draft:          screen.Input,
		Command:        screen.Command,
		ToolName:       screen.ToolName,
		Path:           screen.Path,
		CutOff:         screen.CutOff,
		Dialog:         screen.Dialog,
		ShowDialog:     screen.Dialog != nil && chatDialogKind(screen.Dialog.Kind),
		PermissionMode: ctx.PermissionMode,
		State:          dshScreenState(screen),
	}
}

// dshScreenState maps the simple terminal's screen state to the state the chat
// reports, or "" when the screen does not say.
func dshScreenState(screen dshchat.Screen) string {
	switch {
	case screen.Exited:
		return "exited"
	case screen.Working:
		return "working"
	case screen.Idle:
		return "idle"
	}
	return ""
}

// ThisOnce answers a dsh permission ask with its "Allow once" option, never
// "Reject" and never a choice that always allows.
func (dshAdapter) ThisOnce(d *claudechat.Dialog) (string, bool) {
	return dshchat.ThisOnce(d)
}

// locateDshChat finds the journal of a Workbench session running dsh. The
// journal path comes from the session's lana.dsh_journal label, else from a
// --journal argument in the session's command, else from the conventional
// <LANA_HOME>/workbench/dsh/<session id>.jsonl. Until the journal has its
// session header the chat waits (Path stays empty).
func locateDshChat(sess workbench.Session, home string) (claudechat.Conversation, bool) {
	path := dshJournalPath(sess, home)
	if path == "" {
		return claudechat.Conversation{}, false
	}
	cwd := sess.Cwd
	if cwd == "" {
		cwd = sess.Dir
	}
	conv := claudechat.Conversation{SessionID: sess.ConversationID, Cwd: cwd}
	info, ok := dshchat.ReadSession(path)
	if !ok {
		return conv, true
	}
	if info.ID != "" {
		conv.SessionID = info.ID
	}
	if info.Cwd != "" {
		conv.Cwd = info.Cwd
	}
	conv.Started = info.At
	st, err := os.Stat(path)
	if err != nil || st.IsDir() {
		return conv, true
	}
	conv.Path = path
	if conv.Started.IsZero() {
		conv.Started = st.ModTime()
	}
	return conv, true
}

// dshJournalPath returns the journal file path a Workbench session's dsh pane
// writes, or "" when none is known.
func dshJournalPath(sess workbench.Session, home string) string {
	if sess.Labels != nil {
		for _, key := range []string{DshJournalLabel, "dsh_journal"} {
			if v := strings.TrimSpace(sess.Labels[key]); v != "" {
				return resolveJournalPath(v, sess, home)
			}
		}
	}
	if p := journalFromCommand(sess.Command); p != "" {
		return resolveJournalPath(p, sess, home)
	}
	base := strings.TrimSpace(os.Getenv("LANA_HOME"))
	if base == "" && home != "" {
		base = filepath.Join(home, ".lana")
	}
	if base == "" || sess.ID == "" {
		return ""
	}
	return filepath.Join(base, "workbench", "dsh", sess.ID+".jsonl")
}

// resolveJournalPath expands ~/ and anchors a relative path at the session's
// folder.
func resolveJournalPath(path string, sess workbench.Session, home string) string {
	path = expandJournalHome(path, home)
	if filepath.IsAbs(path) {
		return path
	}
	dir := sess.Cwd
	if dir == "" {
		dir = sess.Dir
	}
	if dir == "" {
		return path
	}
	return filepath.Join(dir, path)
}

// journalFromCommand reads --journal <file> or --journal=<file> from argv.
func journalFromCommand(argv []string) string {
	for i := 0; i < len(argv); i++ {
		arg := argv[i]
		if arg == "--journal" {
			if i+1 < len(argv) {
				return strings.TrimSpace(argv[i+1])
			}
			return ""
		}
		if v, ok := strings.CutPrefix(arg, "--journal="); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// expandJournalHome expands a leading ~/ in a journal path.
func expandJournalHome(path, home string) string {
	if home == "" {
		return path
	}
	if path == "~" {
		return home
	}
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(home, path[2:])
	}
	return path
}
