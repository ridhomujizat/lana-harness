package livechat

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/workbench"
	"github.com/ridhomujizat/lana-harness/internal/workbench/agychat"
	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

// LocateAgy finds the Antigravity conversation of a Workbench session. It
// is a package var so tests can stub it.
var LocateAgy = locateAgyChat

var _ Transcript = (*agychat.Transcript)(nil)

type agyAdapter struct{}

func init() { Register(agyAdapter{}) }

func (agyAdapter) Agent() string { return "agy" }

func (agyAdapter) Locate(sess workbench.Session, home string) (claudechat.Conversation, bool) {
	return LocateAgy(sess, home)
}

func (agyAdapter) Resuming(sess workbench.Session, home string) (claudechat.Conversation, bool) {
	return LocateAgy(sess, home)
}

func (agyAdapter) Open(path, cwd string) Transcript {
	return agychat.Open(path, cwd)
}

func (agyAdapter) Screen(ctx ScreenContext, lines []string) Screen {
	screen := agychat.ParseScreen(lines)
	return Screen{
		Status:         screen.Status,
		Mode:           screen.Mode,
		Model:          screen.Model,
		Effort:         screen.Effort,
		Version:        screen.Version,
		InputEmpty:     screen.InputEmpty,
		Draft:          boxDraft(lines, ">"),
		Command:        screen.Command,
		ToolName:       screen.ToolName,
		Path:           screen.Path,
		CutOff:         screen.CutOff,
		Dialog:         screen.Dialog,
		ShowDialog:     screen.Dialog != nil && chatDialogKind(screen.Dialog.Kind),
		PermissionMode: ctx.PermissionMode,
	}
}

func (agyAdapter) ThisOnce(d *claudechat.Dialog) (string, bool) {
	return thisOnceOption(d, "permission")
}

func (agyAdapter) ScreenModel(lines []string) string {
	return agyScreenModel(lines)
}

func (agyAdapter) OpenSubagent(conv claudechat.Conversation, agentID, home string) (Subagent, bool) {
	agyHome := conv.ConfigDir
	if agyHome == "" {
		agyHome = home
	}
	path := agychat.TranscriptPath(agyHome, agentID)
	if path == "" {
		return Subagent{}, false
	}
	if _, err := os.Stat(path); err != nil {
		return Subagent{}, false
	}
	return Subagent{Transcript: agychat.Open(path, conv.Cwd), FromTask: true}, true
}

// locateAgyChat finds the Antigravity conversation of a Workbench session: the
// conversation the core reports for the pane, else the newest one its history
// names for the session's folder. A known id whose transcript does not exist
// yet is reported with an empty Path, which the caller shows as "waiting".
func locateAgyChat(sess workbench.Session, home string) (claudechat.Conversation, bool) {
	cwd := sess.Cwd
	if cwd == "" {
		cwd = sess.Dir
	}
	if sess.ConversationAgent == "agy" && agychat.ValidID(sess.ConversationID) {
		agyHome := sess.AgentConfigDir
		if agyHome == "" {
			agyHome = home
		}
		conv := claudechat.Conversation{
			SessionID: sess.ConversationID,
			Cwd:       cwd,
			ConfigDir: agyHome,
		}
		if path := agychat.TranscriptPath(agyHome, sess.ConversationID); path != "" {
			if _, err := os.Stat(path); err == nil {
				conv.Path = path
				conv.Started = agyTranscriptStarted(path)
			}
		}
		return conv, true
	}

	path, found := agychat.LocateFromHistory(home, cwd, sess.Created)
	if !found {
		return claudechat.Conversation{}, false
	}
	conv := claudechat.Conversation{
		SessionID: agyConversationID(path),
		Cwd:       cwd,
		ConfigDir: home,
	}
	if _, err := os.Stat(path); err == nil {
		conv.Path = path
		conv.Started = agyTranscriptStarted(path)
	}
	return conv, true
}

// agyConversationID reads the conversation id from a transcript path laid out
// as <home>/.gemini/antigravity-cli/brain/<id>/.system_generated/logs/....
func agyConversationID(path string) string {
	return filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(path))))
}

// agyTranscriptStarted reads the created_at of the transcript's first line.
func agyTranscriptStarted(path string) time.Time {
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
		CreatedAt string `json:"created_at"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(line)), &head) != nil || head.CreatedAt == "" {
		return time.Time{}
	}
	at, err := time.Parse(time.RFC3339, head.CreatedAt)
	if err != nil {
		return time.Time{}
	}
	return at
}

// agyScreenModel reads the model named by an Antigravity screen's footer. The
// model picker hides the footer's hint, so ParseScreen cannot split that footer
// into its parts; the "·" parts still name the model.
func agyScreenModel(lines []string) string {
	if model := agychat.ParseScreen(lines).Model; model != "" {
		return model
	}
	last := ""
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) != "" {
			last = lines[i]
			break
		}
	}
	parts := strings.Split(strings.TrimSpace(last), " · ")
	switch len(parts) {
	case 2:
		return strings.TrimSpace(parts[0])
	case 3:
		return strings.TrimSpace(parts[1])
	}
	return ""
}
