package agenthook

import "errors"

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
	const key = "lana-memory"
	have, ok := top.get(key)
	if !install {
		if !ok {
			return false, nil
		}
		top.del(key)
	} else {
		want := marshalValue(map[string]any{"PreInvocation": []map[string]any{{"type": "command", "command": command, "timeout": 2}}})
		if ok && sameJSON(have, want) {
			return false, nil
		}
		top.set(key, want)
	}
	if err := writeSettings(path, existed, top); err != nil {
		return false, err
	}
	return true, nil
}
