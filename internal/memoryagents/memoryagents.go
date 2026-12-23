// Package memoryagents installs shared memory into the coding agents of this
// laptop (spec 97 REQ-MSY-050): the prompt hook that recalls notes and the
// lana-memory MCP server that reads and writes them.
package memoryagents

import (
	"encoding/json"
	"errors"
	"os"
	"slices"

	"github.com/ridhomujizat/lana-harness/internal/claudemcp"
	"github.com/ridhomujizat/lana-harness/internal/workbench/agenthook"
)

const serverName = "lana-memory"

// The states of an agent.
const (
	Absent    = "absent"    // the agent is not on this laptop
	None      = "none"      // nothing of Lana is installed
	Outdated  = "outdated"  // a part is missing, or runs another Lana
	Installed = "installed" // the hook and the server run this Lana
)

// Agent is a coding agent and the files that Lana edits for it.
type Agent struct {
	Reader string // claude, codex or agy
	Found  bool
	// Hooks has one file per account. Accounts share the MCP config.
	Hooks []string
	MCP   string
}

func sameFile(a, b string) bool {
	if a == b {
		return true
	}
	ia, errA := os.Stat(a)
	ib, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(ia, ib)
}

func (a Agent) args() []string { return []string{"memory", "mcp", a.Reader} }

// server returns the MCP entry of the agent, or nil.
func (a Agent) server() (map[string]any, error) {
	if a.Reader == "codex" {
		_, doc, err := readTOML(a.MCP)
		return codexServer(doc), err
	}
	raw, err := claudemcp.Server(a.MCP, serverName)
	if err != nil || raw == nil {
		return nil, err
	}
	return decodeEntry(raw), nil
}

// decodeEntry treats an entry that is not an object as an empty one, so that
// an install repairs it.
func decodeEntry(raw json.RawMessage) map[string]any {
	entry := map[string]any{}
	if json.Unmarshal(raw, &entry) != nil || entry == nil {
		return map[string]any{}
	}
	return entry
}

func (a Agent) serverCurrent(entry map[string]any, binary string) bool {
	command, _ := entry["command"].(string)
	var args []string
	list, _ := entry["args"].([]any)
	for _, v := range list {
		s, _ := v.(string)
		args = append(args, s)
	}
	return sameFile(command, binary) && slices.Equal(args, a.args()) && entry["disabled"] != true && entry["enabled"] != false
}

// State compares the files with what Install writes for binary.
func (a Agent) State(binary string) (string, error) {
	if !a.Found {
		return Absent, nil
	}
	entry, err := a.server()
	if err != nil {
		return None, err
	}
	some, all := entry != nil, a.serverCurrent(entry, binary)
	for _, path := range a.Hooks {
		have, exact, err := agenthook.MemoryBinary(path, a.Reader)
		if err != nil {
			return None, err
		}
		some = some || have != ""
		all = all && exact && sameFile(have, binary)
	}
	switch {
	case all:
		return Installed, nil
	case some:
		return Outdated, nil
	}
	return None, nil
}

// Install adds or repairs both parts. A path that already reaches binary is
// kept: Codex asks for trust again when a hook command changes.
func (a Agent) Install(binary string) error {
	if !a.Found {
		return errors.New("the agent is not on this laptop")
	}
	for _, path := range a.Hooks {
		command := binary
		if have, _, err := agenthook.MemoryBinary(path, a.Reader); err != nil {
			return err
		} else if have != "" && sameFile(have, binary) {
			command = have
		}
		if _, err := agenthook.Memory(path, command, a.Reader, true); err != nil {
			return err
		}
	}
	return a.edit(func(entry map[string]any) map[string]any {
		if a.serverCurrent(entry, binary) {
			return entry
		}
		if entry == nil {
			entry = map[string]any{}
			if a.Reader == "claude" {
				entry["type"] = "stdio"
			}
		}
		if have, _ := entry["command"].(string); !sameFile(have, binary) {
			entry["command"] = binary
		}
		entry["args"] = a.args()
		delete(entry, "disabled")
		delete(entry, "enabled")
		return entry
	})
}

// Remove takes both parts out.
func (a Agent) Remove() error {
	for _, path := range a.Hooks {
		if _, err := agenthook.Memory(path, "", a.Reader, false); err != nil {
			return err
		}
	}
	return a.edit(func(map[string]any) map[string]any { return nil })
}

func (a Agent) edit(fn func(map[string]any) map[string]any) error {
	if a.Reader == "codex" {
		return editCodex(a.MCP, fn)
	}
	return claudemcp.EditServer(a.MCP, serverName, func(raw json.RawMessage) (json.RawMessage, error) {
		var entry map[string]any
		if raw != nil {
			entry = decodeEntry(raw)
		}
		next := fn(entry)
		if next == nil {
			return nil, nil
		}
		return json.Marshal(next)
	})
}
