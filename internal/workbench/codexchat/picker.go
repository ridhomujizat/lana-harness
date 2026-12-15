package codexchat

import "strings"

// Codex's TUI keys. The arrow keys move a picker's cursor; Enter confirms a
// model, and "s" confirms an effort for the session only (REQ-WCX-005).
const (
	keyDown  = "\x1b[B"
	keyUp    = "\x1b[A"
	keyEnter = "\r"
	keyEsc   = "\x1b"
)

// PickerModel is one row of the "/model" picker's "Select Model and Effort"
// list. Current marks the model codex reports as current.
type PickerModel struct {
	Label       string `json:"label"`
	Current     bool   `json:"current"`
	Description string `json:"description,omitempty"`
}

// ModelPicker is the state of an open Codex model picker: the numbered model
// rows and the row under the "›" cursor.
type ModelPicker struct {
	Models []PickerModel `json:"models"`
	Start  int           `json:"start"`
	Total  int           `json:"total"`
	Cursor int           `json:"cursor"`
}

// EffortLevel is one row of the "Select Reasoning Level" or "Advanced
// Reasoning" list. Current marks the row Codex reports as the session's level.
type EffortLevel struct {
	Label       string `json:"label"`
	Default     bool   `json:"default"`
	Current     bool   `json:"current,omitempty"`
	More        bool   `json:"more,omitempty"`
	Description string `json:"description,omitempty"`
}

// EffortPicker is the state of an open Codex effort picker: the model it
// belongs to, its levels and the row under the "›" cursor. Default is the
// index of the row Codex marks "(default)", or -1 when none is marked.
// Advanced marks the "Advanced Reasoning" submenu that holds Max and Ultra, so
// Model is empty there.
type EffortPicker struct {
	Model    string        `json:"model"`
	Advanced bool          `json:"advanced,omitempty"`
	Levels   []EffortLevel `json:"levels"`
	Start    int           `json:"start"`
	Total    int           `json:"total"`
	Cursor   int           `json:"cursor"`
	Default  int           `json:"default"`
}

// ParseModelPicker reads the "Select Model and Effort" list off the visible
// screen rows. ok is false while the list is closed.
func ParseModelPicker(lines []string) (ModelPicker, bool) {
	start := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == modelPickerTitle {
			start = i
			break
		}
	}
	if start < 0 {
		return ModelPicker{}, false
	}
	models, cursor, ok := parseModelRows(lines, start+1)
	if !ok {
		return ModelPicker{}, false
	}
	return ModelPicker{Models: models, Start: 0, Total: len(models), Cursor: cursor}, true
}

// parseModelRows reads every numbered model row after the title and returns the
// index of the row carrying the cursor.
func parseModelRows(lines []string, from int) ([]PickerModel, int, bool) {
	var models []PickerModel
	cursor := -1
	for i := from; i < len(lines); i++ {
		model, selected, ok := parseModelRow(lines[i])
		if !ok {
			continue
		}
		if selected {
			cursor = len(models)
		}
		models = append(models, model)
	}
	if len(models) == 0 {
		return nil, 0, false
	}
	if cursor < 0 {
		cursor = 0
	}
	return models, cursor, true
}

// parseModelRow reads one model row, such as
// "› 2. GPT-6.2-Astra (current)  Previous generation model for complex work.".
func parseModelRow(line string) (model PickerModel, selected, ok bool) {
	_, text, selected, ok := parseNumberedRow(line)
	if !ok {
		return PickerModel{}, false, false
	}
	name, description := splitNameDescription(text)
	current := strings.HasSuffix(name, " (current)")
	if current {
		name = strings.TrimSpace(strings.TrimSuffix(name, " (current)"))
	}
	if name == "" {
		return PickerModel{}, false, false
	}
	return PickerModel{Label: name, Current: current, Description: description}, selected, true
}

// ParseEffortPicker reads the "Select Reasoning Level for <model>" list or the
// "Advanced Reasoning" submenu off the visible screen rows. ok is false while
// neither is open.
func ParseEffortPicker(lines []string) (EffortPicker, bool) {
	for i, line := range lines {
		t := strings.TrimSpace(line)
		var picker EffortPicker
		switch {
		case strings.HasPrefix(t, effortPickerPrefix):
			picker.Model = strings.TrimSpace(strings.TrimPrefix(t, effortPickerPrefix))
		case t == advancedReasoningTitle:
			picker.Advanced = true
		default:
			continue
		}
		levels, cursor, def, ok := parseEffortRows(lines, i+1)
		if !ok {
			return EffortPicker{}, false
		}
		picker.Levels = levels
		picker.Start = 0
		picker.Total = len(levels)
		picker.Cursor = cursor
		picker.Default = def
		return picker, true
	}
	return EffortPicker{}, false
}

// parseEffortRows reads every numbered effort row after the title and returns
// the cursor row and the index of the row marked "(default)".
func parseEffortRows(lines []string, from int) ([]EffortLevel, int, int, bool) {
	var levels []EffortLevel
	cursor, def := -1, -1
	for i := from; i < len(lines); i++ {
		level, selected, ok := parseEffortRow(lines[i])
		if !ok {
			continue
		}
		if selected {
			cursor = len(levels)
		}
		if level.Default {
			def = len(levels)
		}
		levels = append(levels, level)
	}
	if len(levels) == 0 {
		return nil, 0, -1, false
	}
	if cursor < 0 {
		cursor = 0
	}
	return levels, cursor, def, true
}

// parseEffortRow reads one effort row, such as
// "› 1. Low (default) (current)  Fast responses with lighter reasoning".
func parseEffortRow(line string) (EffortLevel, bool, bool) {
	_, text, selected, ok := parseNumberedRow(line)
	if !ok {
		return EffortLevel{}, false, false
	}
	name, description := splitNameDescription(text)
	var current, def bool
markers:
	for {
		switch {
		case strings.HasSuffix(name, " (current)"):
			current = true
			name = strings.TrimSpace(strings.TrimSuffix(name, " (current)"))
		case strings.HasSuffix(name, " (default)"):
			def = true
			name = strings.TrimSpace(strings.TrimSuffix(name, " (default)"))
		default:
			break markers
		}
	}
	if name == "" {
		return EffortLevel{}, false, false
	}
	return EffortLevel{
		Label:       name,
		Default:     def,
		Current:     current,
		More:        strings.HasPrefix(name, "More reasoning"),
		Description: description,
	}, selected, true
}

// parseNumberedRow reads a numbered list row, strips the "›" cursor and returns
// the row number, the text after "N. ", and whether the row carries the cursor.
func parseNumberedRow(line string) (key, text string, selected, ok bool) {
	lt := strings.TrimLeft(line, " \t")
	if strings.HasPrefix(lt, promptMarker) {
		selected = true
		lt = strings.TrimLeft(lt[len(promptMarker):], " \t")
	} else if strings.HasPrefix(lt, ">") {
		selected = true
		lt = strings.TrimLeft(lt[1:], " \t")
	}
	m := numberedRowRE.FindStringSubmatch(lt)
	if m == nil {
		return "", "", false, false
	}
	return m[1], strings.TrimSpace(m[2]), selected, true
}

// splitNameDescription splits a picker row at the run of two or more spaces
// that separates the display name from its description.
func splitNameDescription(text string) (name, description string) {
	parts := twoSpaceRE.Split(text, 2)
	name = strings.TrimSpace(parts[0])
	if len(parts) > 1 {
		description = strings.TrimSpace(parts[1])
	}
	return name, description
}

// ModelKeys parses the model picker on screen and returns the keys that move
// the cursor to row target and confirm it. ok is false while no picker is open.
func ModelKeys(lines []string, target int) (string, bool) {
	p, ok := ParseModelPicker(lines)
	if !ok {
		return "", false
	}
	return ModelSelectKeys(p, target), true
}

// ModelSelectKeys returns the keys that move the model picker's cursor to row
// target and confirm it with Enter.
func ModelSelectKeys(p ModelPicker, target int) string {
	if len(p.Models) == 0 {
		return ""
	}
	cur := clamp(p.Cursor, 0, len(p.Models)-1)
	target = clamp(target, 0, len(p.Models)-1)
	var b strings.Builder
	for cur < target {
		b.WriteString(keyDown)
		cur++
	}
	for cur > target {
		b.WriteString(keyUp)
		cur--
	}
	b.WriteString(keyEnter)
	return b.String()
}

// EffortKeys parses the effort picker on screen and returns the keys that move
// the cursor to level target and press "s". ok is false while no picker is
// open.
func EffortKeys(lines []string, target int) (string, bool) {
	p, ok := ParseEffortPicker(lines)
	if !ok {
		return "", false
	}
	return EffortSelectKeys(p, target), true
}

// EffortSelectKeys returns the keys that move the effort picker's cursor to
// level target and press "s". It never presses Enter: Enter changes Codex's
// global default, while "s" applies the level to this session only
// (spec 88 REQ-WCX-005).
func EffortSelectKeys(p EffortPicker, target int) string {
	if len(p.Levels) == 0 {
		return ""
	}
	return effortMoveKeys(p.Cursor, target, len(p.Levels)) + "s"
}

// EffortMoreKeys returns the keys that move the effort picker's cursor to the
// "More reasoning…" row target and open the "Advanced Reasoning" submenu with
// Enter (spec 88 REQ-WCX-005).
func EffortMoreKeys(p EffortPicker, target int) string {
	if len(p.Levels) == 0 || target < 0 {
		return ""
	}
	return effortMoveKeys(p.Cursor, target, len(p.Levels)) + keyEnter
}

// effortMoveKeys returns the arrow keys that move an effort picker's cursor
// from its current row to target.
func effortMoveKeys(cursor, target, total int) string {
	cur := clamp(cursor, 0, total-1)
	target = clamp(target, 0, total-1)
	var b strings.Builder
	for cur < target {
		b.WriteString(keyDown)
		cur++
	}
	for cur > target {
		b.WriteString(keyUp)
		cur--
	}
	return b.String()
}

// clamp limits v to the inclusive range [lo, hi].
func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
