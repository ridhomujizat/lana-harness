package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/claudeshare"
)

// Spec 88: Codex in the Workbench. Codex hooks need a trust hash the owner has
// to review, so a hook lana installs would not run; the core learns a pane's
// conversation from the files its codex process has open instead (REQ-WCX-003).

// AgentCodex is the agent label of Codex panes.
const AgentCodex = "codex"

// codexLockDir is the folder a running codex keeps its thread-writer locks in,
// under its CODEX_HOME.
const codexLockDir = "thread-writer-locks"

// isCodexID reports whether id can be a Codex thread id: a canonical UUID,
// 8-4-4-4-12 hex digits, lower or upper case (spec 88 REQ-WCX-003).
func isCodexID(id string) bool { return claudeIDPattern.MatchString(id) }

// codexFromOpenFiles returns the conversation a codex process has open from the
// paths of its open files (spec 88 REQ-WCX-003). The first path of the shape
// <dir>/thread-writer-locks/<uuid>.lock names the thread id and the account
// folder <dir>. home is "" when <dir> is the owner's CODEX_HOME, else <dir> is
// the named account whose home it is.
func codexFromOpenFiles(paths []string, ownerHome string) (id, home string, ok bool) {
	for _, path := range paths {
		dir, thread, found := codexThreadLock(path)
		if !found {
			continue
		}
		if sameDir(dir, ownerHome) {
			return thread, "", true
		}
		return thread, dir, true
	}
	return "", "", false
}

// codexThreadLock splits a <dir>/thread-writer-locks/<uuid>.lock path into the
// account folder and the thread id. Any other path gives false.
func codexThreadLock(path string) (dir, id string, ok bool) {
	path = filepath.Clean(path)
	thread, found := strings.CutSuffix(filepath.Base(path), ".lock")
	if !found || !isCodexID(thread) {
		return "", "", false
	}
	locks := filepath.Dir(path)
	if filepath.Base(locks) != codexLockDir {
		return "", "", false
	}
	dir = filepath.Dir(locks)
	if dir == "." {
		return "", "", false
	}
	return dir, thread, true
}

// codexLookup finds a Codex pane's conversation from the open files of the
// pane's foreground codex process (spec 88 REQ-WCX-003). The account folder
// above thread-writer-locks goes into ConfigDir, "" for the owner's CODEX_HOME.
// What it finds is recorded for the pane like the agy record (REQ-WAG-001).
func codexLookup(q agentQuery) (agentFound, bool) {
	if q.PID <= 0 {
		return agentFound{}, false
	}
	owner := claudeshare.CodexOwnerHome()
	id, home, ok := codexFromOpenFiles(openFiles(q.PID), owner)
	if !ok {
		return agentFound{}, false
	}
	found := agentFound{ID: id, ConfigDir: home}
	recordCodexFound(q.LanaHome, q.SessionID, found)
	return found, true
}

// recordCodexFound stores what the codex lookup found in the pane's agent
// record (spec 88 REQ-WCX-003), like the agy record of spec 83 REQ-WAG-001. A
// failure is logged and never fails the lookup.
func recordCodexFound(lanaHome, pane string, found agentFound) {
	if lanaHome == "" || found.ID == "" {
		return
	}
	rec := AgentRecord{
		Agent:          AgentCodex,
		ConversationID: found.ID,
		Home:           found.ConfigDir,
		At:             time.Now(),
	}
	if err := WriteAgentRecord(lanaHome, pane, rec); err != nil {
		logf("record codex conversation: %v", err)
	}
}

// codexResumeLine is the Codex line for a CODEX_HOME, like agyResumeLine: a
// named account runs `env CODEX_HOME='<home>' codex <tail>`; home "" is the
// built-in account, `codex <tail>` (spec 88 REQ-WCX-004). A home that does not
// exist or cannot be single-quoted gives false, so the caller types the plain
// form.
func codexResumeLine(home, tail string) (string, bool) {
	if home == "" {
		return joinTail("codex", tail), true
	}
	if !safeConfigDir(home) || !isDir(home) {
		return "", false
	}
	return "env CODEX_HOME='" + home + "' codex " + tail, true
}

// shareCodexHome is the spec 88 REQ-WCX-002 link of a named account's shared
// items; tests may replace it.
var shareCodexHome = claudeshare.ShareCodexHome

// codexShareAllowed mirrors the agy share gate (spec 77 REQ-WRA-010): the main
// daemon on the owner's default Lana home, or LANA_SHARE_HISTORY=1. The core
// inherits the daemon's environment and LANA_HOME, so the gate holds here too.
func codexShareAllowed(lanaHome string) bool {
	if strings.TrimSpace(os.Getenv("LANA_SHARE_HISTORY")) == "1" {
		return true
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" || lanaHome == "" {
		return false
	}
	return filepath.Clean(lanaHome) == filepath.Join(home, ".lana")
}

// shareCodexAccount links a named Codex account's shared items to the owner's
// ~/.codex before a pane launches codex on it (spec 88 REQ-WCX-002), when the
// share gate allows. Fail-open: a failure is only logged and the launch goes
// on.
func shareCodexAccount(lanaHome, home string) {
	if home == "" || !codexShareAllowed(lanaHome) {
		return
	}
	owner := claudeshare.CodexOwnerHome()
	if owner == "" {
		return
	}
	if err := shareCodexHome(owner, home); err != nil {
		logf("share codex home: %v", err)
	}
}

// shareRestoredCodex links a restored codex pane's named account before its
// resume line is typed (spec 88 REQ-WCX-002). It reports whether the share ran;
// a failure never stops the resume.
func shareRestoredCodex(agent, home, lanaHome string) bool {
	if agent != AgentCodex || home == "" {
		return false
	}
	shareCodexAccount(lanaHome, home)
	return true
}
