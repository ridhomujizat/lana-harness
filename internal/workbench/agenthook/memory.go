package agenthook

import (
	"encoding/json"
	"errors"
	"strings"
)

const agyMemoryName = "lana-memory"

func agyMemoryEntry(command string) json.RawMessage {
	return marshalValue(map[string]any{"PreInvocation": []map[string]any{{"type": "command", "command": command, "timeout": 2}}})
}

// Memory installs or removes the standalone prompt hook independently of
// Workbench's pane hooks. Reuse the ordered merge and one-time backup.
func Memory(path, binary, reader string, install bool) (bool, error) {
	needle := "memory hook " + reader
	command := quoteBinary(binary) + " " + needle
	if reader == "codex" || reader == "claude" {
		entries := []hookTarget{{event: "UserPromptSubmit", needle: needle, command: command}}
		if install {
			return installTargets(path, entries)
		}
		return removeTargets(path, entries)
	}
	if reader != "agy" {
		return false, errors.New("unknown memory hook")
	}
	path = resolveLink(path)
	top, existed, err := loadAgy(path)
	if err != nil {
		return false, err
	}
	have, ok := top.get(agyMemoryName)
	if !install {
		if !ok {
			return false, nil
		}
		top.del(agyMemoryName)
	} else {
		want := agyMemoryEntry(command)
		if ok && sameJSON(have, want) {
			return false, nil
		}
		top.set(agyMemoryName, want)
	}
	if err := writeSettings(path, existed, top); err != nil {
		return false, err
	}
	return true, nil
}

// MemoryBinary returns the lana binary that the installed prompt hook of reader
// runs, or "" without one. exact is false when the entry is not the one that
// Memory writes for that binary.
func MemoryBinary(path, reader string) (binary string, exact bool, err error) {
	needle := "memory hook " + reader
	var command string
	shape := true
	if reader == "agy" {
		top, _, err := loadAgy(path)
		if err != nil {
			return "", false, err
		}
		raw, ok := top.get(agyMemoryName)
		if !ok {
			return "", false, nil
		}
		var have struct {
			PreInvocation []struct {
				Command string `json:"command"`
			}
		}
		if json.Unmarshal(raw, &have) != nil || len(have.PreInvocation) == 0 {
			return "", false, nil
		}
		command = have.PreInvocation[0].Command
		shape = sameJSON(raw, agyMemoryEntry(command))
	} else {
		top, _, err := load(path)
		if err != nil {
			return "", false, err
		}
		if command, err = findCommand(top, "UserPromptSubmit", needle); err != nil {
			return "", false, err
		}
	}
	quoted, ok := strings.CutSuffix(command, " "+needle)
	if !ok {
		return "", false, nil
	}
	binary = strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(quoted, "'"), "'"), `'\''`, "'")
	return binary, shape && quoteBinary(binary) == quoted, nil
}

// findCommand returns the first command of the event that holds needle.
func findCommand(top *orderedObject, event, needle string) (string, error) {
	raw, ok := top.get("hooks")
	if !ok {
		return "", nil
	}
	hooks, ok := decodeObject(raw)
	if !ok {
		return "", ErrInvalidSettings
	}
	raw, ok = hooks.get(event)
	if !ok {
		return "", nil
	}
	var entries []struct {
		Hooks []struct {
			Command string `json:"command"`
		} `json:"hooks"`
	}
	if json.Unmarshal(raw, &entries) != nil {
		return "", ErrInvalidSettings
	}
	for _, e := range entries {
		for _, h := range e.Hooks {
			if strings.Contains(h.Command, needle) {
				return h.Command, nil
			}
		}
	}
	return "", nil
}
