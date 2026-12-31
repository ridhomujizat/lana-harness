package livechat

import (
	"github.com/ridhomujizat/lana-harness/internal/workbench"
	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
	"github.com/ridhomujizat/lana-harness/internal/workbench/ompchat"
	"path/filepath"
	"strings"
	"time"
)

// OMPProfileLabel names the OMP profile of a Workbench session started by the
// agent control service, so its chat view reads only that profile's folder.
const OMPProfileLabel = "lana.omp_profile"

// LocateOmp finds the OMP conversation of a Workbench session. It is a package
// var so tests can stub it.
var LocateOmp = locateOmpChat

var _ Transcript = (*ompchat.Transcript)(nil)

type ompAdapter struct{}

func init() { Register(ompAdapter{}) }

func (ompAdapter) Agent() string { return "omp" }

func (ompAdapter) Locate(sess workbench.Session, home string) (claudechat.Conversation, bool) {
	return LocateOmp(sess, home)
}

func (ompAdapter) Resuming(sess workbench.Session, home string) (claudechat.Conversation, bool) {
	return LocateOmp(sess, home)
}

func (ompAdapter) Open(path, cwd string) Transcript {
	return ompchat.Open(path, cwd)
}

// Screen reads OMP's composer state, status line and open approval or ask
// dialog. A dialog leaves State to the core's agent state (blocked via the omp
// agentdetect manifest), matching the Codex adapter.
func (ompAdapter) Screen(ctx ScreenContext, lines []string) Screen {
	screen := ompchat.ParseScreen(lines)
	res := Screen{
		Status:         screen.Status,
		Mode:           screen.Mode,
		Model:          screen.Model,
		Effort:         screen.Effort,
		InputEmpty:     screen.InputEmpty,
		Draft:          composerDraft(lines),
		Command:        screen.Command,
		ToolName:       screen.ToolName,
		Path:           screen.Path,
		CutOff:         screen.CutOff,
		Dialog:         screen.Dialog,
		ShowDialog:     screen.Dialog != nil && chatDialogKind(screen.Dialog.Kind),
		PermissionMode: ctx.PermissionMode,
	}
	if screen.Dialog == nil {
		switch {
		case screen.Working:
			res.State = "working"
		case screen.Idle:
			res.State = "idle"
		}
	}
	return res
}

func (ompAdapter) ThisOnce(d *claudechat.Dialog) (string, bool) {
	return ompchat.ThisOnceOption(d)
}

func (ompAdapter) AnswerKeys(d *claudechat.Dialog, option int) [][]byte {
	return ompchat.AnswerKeySeqs(d, option)
}

// ScreenModel returns the model named by the OMP composer footer.
func (ompAdapter) ScreenModel(lines []string) string {
	return ompchat.ParseScreen(lines).Model
}

// locateOmpChat finds the OMP conversation of a Workbench session: the id the
// session names when the core knows it, else the newest session file under the
// account whose header cwd is the pane's folder and started after the pane was
// made. OMP is not in the core's account-switch table, so a running pane
// usually has no ConversationID and is found by folder and start time.
func locateOmpChat(sess workbench.Session, home string) (claudechat.Conversation, bool) {
	cwd := sess.Cwd
	if cwd == "" {
		cwd = sess.Dir
	}
	configDir := sess.AgentConfigDir
	if configDir == "" && sess.Labels != nil {
		profile := strings.TrimSpace(sess.Labels[OMPProfileLabel])
		if profile != "" && !strings.ContainsAny(profile, "/\\") && profile != "." && profile != ".." && home != "" {
			configDir = filepath.Join(filepath.Clean(home), ".omp", "profiles", profile, "agent")
		}
	}
	if ompchat.ValidID(sess.ConversationID) {
		conv := claudechat.Conversation{
			SessionID: sess.ConversationID,
			Cwd:       cwd,
			ConfigDir: ompAgentDir(configDir, home),
		}
		if loc, found := locateOmpID(configDir, home, sess.ConversationID); found {
			if conv.Cwd == "" {
				conv.Cwd = loc.Cwd
			}
			conv.Path = loc.Path
			conv.Started = loc.Started
			conv.ConfigDir = loc.AgentDir
		}
		return conv, true
	}
	loc, ok := locateOmpFolder(configDir, home, cwd, sess.Created)
	if !ok {
		return claudechat.Conversation{}, false
	}
	return claudechat.Conversation{
		SessionID: loc.ID,
		Cwd:       cwd,
		ConfigDir: loc.AgentDir,
		Path:      loc.Path,
		Started:   loc.Started,
	}, true
}

// ompSearchConfigDirs returns the account directories to search. A named
// config dir is searched alone; otherwise the default account and every named
// profile under ~/.omp/profiles are searched, because an OMP profile launch
// does not carry its profile name on the Workbench session.
func ompSearchConfigDirs(configDir, home string) []string {
	if strings.TrimSpace(configDir) != "" {
		return []string{configDir}
	}
	dirs := []string{""}
	dirs = append(dirs, ompchat.ProfileAgentDirs(home)...)
	return dirs
}

func locateOmpID(configDir, home, id string) (ompchat.Location, bool) {
	var best ompchat.Location
	found := false
	for _, dir := range ompSearchConfigDirs(configDir, home) {
		loc, ok := ompchat.LocateByID(dir, home, id)
		if !ok {
			continue
		}
		if !found || loc.Started.After(best.Started) {
			best, found = loc, true
		}
	}
	return best, found
}

func locateOmpFolder(configDir, home, cwd string, since time.Time) (ompchat.Location, bool) {
	var best ompchat.Location
	found := false
	for _, dir := range ompSearchConfigDirs(configDir, home) {
		loc, ok := ompchat.LocateInFolder(dir, home, cwd, since)
		if !ok {
			continue
		}
		if !found || loc.Started.After(best.Started) {
			best, found = loc, true
		}
	}
	return best, found
}

// ompAgentDir is the agent directory of an OMP account: the profile's agent
// dir when the core names one, else ~/.omp/agent.
func ompAgentDir(configDir, home string) string {
	dirs := ompchat.SessionDirs(configDir, home)
	if len(dirs) > 0 {
		return dirs[0].AgentDir
	}
	return ""
}
