package codexchat

import "strings"

// Codex chat modes exposed in the Workbench composer. Plan mode toggles via
// Shift+Tab (or /plan); the permission presets run through /permissions.
const (
	ModeDefault    = "default"
	ModePlan       = "plan"
	ModeAuto       = "auto"
	ModeReadOnly   = "readOnly"
	ModeFullAccess = "bypassPermissions"

	permissionsPickerTitle    = "Update Model Permissions"
	permissionRequestedPrefix = "Permission selection requested:"
)

// ValidMode reports whether mode is a Codex mode accepted by POST …/chat/mode.
func ValidMode(mode string) bool {
	switch mode {
	case ModeDefault, ModePlan, ModeAuto, ModeReadOnly, ModeFullAccess:
		return true
	}
	return false
}

// PermissionOption is one row of Codex's "/permissions" ("Update Model
// Permissions") list.
type PermissionOption struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Mode        string `json:"mode"`
	Current     bool   `json:"current"`
	Description string `json:"description,omitempty"`
}

// PermissionsPicker is the state of an open Codex "/permissions" picker.
type PermissionsPicker struct {
	Options []PermissionOption `json:"options"`
	Cursor  int                `json:"cursor"`
}

// ParsePermissionsPicker reads the "Update Model Permissions" list off the
// visible screen rows. ok is false while the picker is closed.
func ParsePermissionsPicker(lines []string) (PermissionsPicker, bool) {
	start := -1
	for i, line := range lines {
		if strings.EqualFold(strings.TrimSpace(line), permissionsPickerTitle) {
			start = i
			break
		}
	}
	if start < 0 {
		return PermissionsPicker{}, false
	}
	var opts []PermissionOption
	cursor := -1
	for i := start + 1; i < len(lines); i++ {
		key, text, selected, ok := parseNumberedRow(lines[i])
		if !ok {
			continue
		}
		name, desc := splitNameDescription(text)
		current := strings.HasSuffix(name, " (current)")
		if current {
			name = strings.TrimSpace(strings.TrimSuffix(name, " (current)"))
		}
		if name == "" {
			continue
		}
		if selected {
			cursor = len(opts)
		}
		opts = append(opts, PermissionOption{
			Key:         key,
			Label:       name,
			Mode:        permissionModeForLabel(name),
			Current:     current,
			Description: desc,
		})
	}
	if len(opts) == 0 {
		return PermissionsPicker{}, false
	}
	if cursor < 0 {
		cursor = 0
	}
	return PermissionsPicker{Options: opts, Cursor: cursor}, true
}

// PermissionsSelectKeys returns the arrow keys and Enter needed to choose row
// target (0-based) in an open "/permissions" picker.
func PermissionsSelectKeys(p PermissionsPicker, target int) string {
	seqs := PermissionsSelectKeySeqs(p, target)
	if len(seqs) == 0 {
		return ""
	}
	var b strings.Builder
	for _, seq := range seqs {
		b.Write(seq)
	}
	return b.String()
}

// PermissionsSelectKeySeqs returns the individual arrow and Enter key sequences
// for choosing row target (0-based) in an open "/permissions" picker.
func PermissionsSelectKeySeqs(p PermissionsPicker, target int) [][]byte {
	if len(p.Options) == 0 {
		return nil
	}
	if target < 0 {
		target = 0
	}
	if target >= len(p.Options) {
		target = len(p.Options) - 1
	}
	seqs := make([][]byte, 0, absInt(target-p.Cursor)+1)
	for i := p.Cursor; i < target; i++ {
		seqs = append(seqs, []byte(keyDown))
	}
	for i := p.Cursor; i > target; i-- {
		seqs = append(seqs, []byte(keyUp))
	}
	seqs = append(seqs, []byte(keyEnter))
	return seqs
}

// ParseFullAccessConfirm reports whether the screen shows Codex's confirmation
// modal after choosing "Full Access" in /permissions.
func ParseFullAccessConfirm(lines []string) bool {
	hasContinue := false
	hasFullAccess := false
	for _, line := range lines {
		lower := strings.ToLower(line)
		if strings.Contains(lower, "yes, continue anyway") {
			hasContinue = true
		}
		if strings.Contains(lower, "full access") {
			hasFullAccess = true
		}
	}
	return hasContinue && hasFullAccess
}

// parseScreenMode reads Codex's active mode off the screen: "plan" when the
// footer below the input prompt shows Plan mode (even when wrapped across lines
// in a narrow split pane), else the newest "Permission selection requested: …"
// preset printed on screen, else "".
func parseScreenMode(lines []string) string {
	footer := codexFooterText(lines)
	if strings.Contains(footer, "plan mode") &&
		(strings.Contains(footer, "cycle") || strings.Contains(footer, "tab") || strings.Contains(footer, "shortcuts")) {
		return ModePlan
	}
	for i := len(lines) - 1; i >= 0; i-- {
		t := strings.TrimSpace(lines[i])
		idx := strings.Index(t, permissionRequestedPrefix)
		if idx < 0 {
			continue
		}
		label := strings.TrimSpace(t[idx+len(permissionRequestedPrefix):])
		if mode := permissionModeForLabel(label); mode != "" {
			return mode
		}
	}
	return ""
}

// codexFooterText returns the lowercased, space-joined non-empty lines below
// the chat prompt (or the last 4 non-empty lines when no prompt is visible).
func codexFooterText(lines []string) string {
	promptIdx := -1
	for i := len(lines) - 1; i >= 0; i-- {
		lt := strings.TrimLeft(lines[i], " \t")
		if !strings.HasPrefix(lt, promptMarker) {
			continue
		}
		rest := strings.TrimLeft(lt[len(promptMarker):], " \t")
		if numberedRowRE.MatchString(rest) {
			continue
		}
		promptIdx = i
		break
	}
	var parts []string
	if promptIdx >= 0 {
		for i := promptIdx + 1; i < len(lines); i++ {
			if t := strings.TrimSpace(lines[i]); t != "" {
				parts = append(parts, t)
			}
		}
	} else {
		for i := len(lines) - 1; i >= 0 && len(parts) < 4; i-- {
			if t := strings.TrimSpace(lines[i]); t != "" {
				parts = append(parts, t)
			}
		}
	}
	return strings.ToLower(strings.Join(parts, " "))
}

// permissionModeForLabel maps a Codex /permissions row label to a ChatMode id.
func permissionModeForLabel(label string) string {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "ask for approval", "default":
		return ModeDefault
	case "approve for me", "auto":
		return ModeAuto
	case "full access":
		return ModeFullAccess
	case "read only", "read-only":
		return ModeReadOnly
	default:
		return ""
	}
}
