package workbench

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// agentSessionsName is the journal of the agent conversation ids the core has
// seen, one JSON line per id (REQ-USG-006).
const agentSessionsName = "agent-sessions.jsonl"

// agentSessionsMu serializes the journal appends of this process.
var agentSessionsMu sync.Mutex

// agentSessionLine is one line of agent-sessions.jsonl.
type agentSessionLine struct {
	Agent string `json:"agent"`
	ID    string `json:"id"`
	At    int64  `json:"at"`
}

// appendAgentSession appends one line to the core's agent session journal
// (REQ-USG-006). An empty home or id is skipped. A failure is logged and never
// returned: the journal is a side record, not a reason to fail a lookup.
func appendAgentSession(home, agent, id string, at time.Time) {
	if home == "" || id == "" {
		return
	}
	line, err := json.Marshal(agentSessionLine{Agent: agent, ID: id, At: at.UnixMilli()})
	if err != nil {
		slog.Warn("workbench: encode agent session", "agent", agent, "id", id, "error", err)
		return
	}
	dir := Dir(home)
	agentSessionsMu.Lock()
	defer agentSessionsMu.Unlock()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		slog.Warn("workbench: create agent session journal directory", "dir", dir, "error", err)
		return
	}
	file, err := os.OpenFile(filepath.Join(dir, agentSessionsName), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		slog.Warn("workbench: open agent session journal", "dir", dir, "error", err)
		return
	}
	defer func() { _ = file.Close() }()
	if _, err := file.Write(append(line, '\n')); err != nil {
		slog.Warn("workbench: append agent session journal", "dir", dir, "error", err)
	}
}

// ReadAgentSessions returns the session id -> agent journal the core recorded
// in home (REQ-USG-006). A missing journal is an empty map and no error, and a
// line that cannot be decoded is skipped.
func ReadAgentSessions(home string) (map[string]string, error) {
	sessions := map[string]string{}
	if home == "" {
		return sessions, nil
	}
	data, err := os.ReadFile(filepath.Join(Dir(home), agentSessionsName))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return sessions, nil
		}
		return sessions, err
	}
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		if len(line) == 0 {
			continue
		}
		var entry agentSessionLine
		if json.Unmarshal(line, &entry) != nil || entry.ID == "" {
			continue
		}
		sessions[entry.ID] = entry.Agent
	}
	return sessions, nil
}
