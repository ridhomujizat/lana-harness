package agychat

import (
	"fmt"
	"strings"
)

// PickerModel is one row of the "/model" picker an agy pane opens.
type PickerModel struct {
	Label   string `json:"label"`
	Current bool   `json:"current"`
}

// ModelPicker is the state of an open agy "/model" picker: the visible model
// rows, the row under the cursor, and the effort levels the slider shows for
// that row. In a short pane the list scrolls, so Models holds only the window of
// rows on screen while Start and Total describe where that window lies in the
// full list. Cursor is always the absolute list index.
//
// Efforts is nil and Effort is empty for a model without an effort slider, such
// as Orchestrator.
type ModelPicker struct {
	Models  []PickerModel
	Start   int
	Total   int
	Cursor  int
	Efforts []string
	Effort  string
}

// Row returns the model at absolute index abs when it is inside the visible
// window, and false otherwise.
func (p ModelPicker) Row(abs int) (PickerModel, bool) {
	i := abs - p.Start
	if i < 0 || i >= len(p.Models) {
		return PickerModel{}, false
	}
	return p.Models[i], true
}

const (
	pickerTitle      = "Switch Model"
	pickerBackHint   = "esc go back" // compared without case, see hasHint
	pickerSearch     = "Search:"
	pickerEffort     = "Effort"
	pickerCurrent    = "(current)"
	pickerCursorRune = '>'
)

// pickerMarkerRunes are the runes of the effort slider's markers: a level the
// cursor is not on (●), the selected level (◉) and a level not reachable from
// the current model (○).
var pickerMarkerRunes = map[rune]bool{'●': true, '◉': true, '○': true}

// ParseModelPicker reads an agy model picker off the visible screen rows. ok is
// true only while the picker is open: it requires both the "Switch Model" title
// and the "esc Go Back" hint, so a closed picker or the "/model" autocomplete
// list is reported as not open.
func ParseModelPicker(lines []string) (ModelPicker, bool) {
	start := pickerTitleLine(lines)
	if start < 0 || !pickerHasBackHint(lines[start:]) {
		return ModelPicker{}, false
	}
	rule := pickerSearchRule(lines, start)
	if rule < 0 {
		return ModelPicker{}, false
	}
	models, cursor, end := pickerModelRows(lines, rule+1)
	if len(models) == 0 {
		return ModelPicker{}, false
	}
	efforts, effort := pickerLevels(lines, end)
	start, total, windowed := pickerWindow(lines)
	if !windowed {
		total = len(models)
	}
	return ModelPicker{
		Models:  models,
		Start:   start,
		Total:   total,
		Cursor:  start + cursor,
		Efforts: efforts,
		Effort:  effort,
	}, true
}

// pickerWindow reads the scrolled list's "[a-b of N items]" line. It returns
// the 0-based index of the first visible row (a-1) and the total row count N.
func pickerWindow(lines []string) (start, total int, ok bool) {
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "[") || !strings.HasSuffix(trimmed, "items]") {
			continue
		}
		var first, last, count int
		if n, _ := fmt.Sscanf(trimmed, "[%d-%d of %d items]", &first, &last, &count); n == 3 {
			return first - 1, count, true
		}
	}
	return 0, 0, false
}

// pickerTitleLine returns the index of the picker's title line, or -1.
func pickerTitleLine(lines []string) int {
	for i, line := range lines {
		if strings.TrimSpace(line) == pickerTitle {
			return i
		}
	}
	return -1
}

// pickerHasBackHint reports whether the rows hold the picker's "esc Go Back"
// hint, which a closed picker does not show.
func pickerHasBackHint(lines []string) bool {
	for _, line := range lines {
		if hasHint(line, pickerBackHint) {
			return true
		}
	}
	return false
}

// pickerSearchRule returns the index of the rule under the picker's "Search:"
// line, or -1.
func pickerSearchRule(lines []string, start int) int {
	for i := start; i < len(lines); i++ {
		if !strings.Contains(lines[i], pickerSearch) {
			continue
		}
		for j := i + 1; j < len(lines); j++ {
			if isPickerRule(lines[j]) {
				return j
			}
			if strings.TrimSpace(lines[j]) != "" {
				break
			}
		}
		return -1
	}
	return -1
}

// pickerModelRows reads the model rows between the search rule and the blank
// line that ends them. It returns the row under the cursor and the index of the
// line after the rows.
func pickerModelRows(lines []string, from int) (models []PickerModel, cursor, end int) {
	i := from
	for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
		i++
	}
	for ; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "" {
			return models, cursor, i
		}
		model, selected, ok := parsePickerModelRow(lines[i])
		if !ok {
			return models, cursor, i
		}
		if selected {
			cursor = len(models)
		}
		models = append(models, model)
	}
	return models, cursor, len(lines)
}

// parsePickerModelRow reads one model row, such as "> Gemini 4 Neon (current)".
// selected reports whether the row carries the cursor in column 0.
func parsePickerModelRow(line string) (model PickerModel, selected, ok bool) {
	if len(line) > 0 && line[0] == byte(pickerCursorRune) {
		selected = true
		line = line[1:]
	}
	label := strings.TrimSpace(line)
	if label == "" {
		return PickerModel{}, false, false
	}
	current := strings.HasSuffix(label, pickerCurrent)
	if current {
		label = strings.TrimSpace(strings.TrimSuffix(label, pickerCurrent))
	}
	if label == "" {
		return PickerModel{}, false, false
	}
	return PickerModel{Label: label, Current: current}, selected, true
}

// pickerLevels reads the effort slider and its labels that follow the model
// rows. It returns nil and "" when the cursor is on a model without a slider.
func pickerLevels(lines []string, from int) ([]string, string) {
	i := from
	for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
		i++
	}
	if i >= len(lines) || !isEffortSlider(lines[i]) {
		return nil, ""
	}
	slider := lines[i]
	i++
	for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
		i++
	}
	if i >= len(lines) || isEffortSlider(lines[i]) || hasHint(lines[i], pickerBackHint) {
		return nil, ""
	}
	levels := strings.Fields(lines[i])
	if len(levels) == 0 || strings.Contains(levels[0], ":") {
		return nil, ""
	}
	index := selectedEffortIndex(slider)
	if index < 0 || index >= len(levels) {
		return levels, ""
	}
	return levels, levels[index]
}

// isEffortSlider reports whether a line is the picker's effort slider. The
// planner lines of the Orchestrator picker mention "Effort" too, but they do not
// start with it, so they are not mistaken for the slider.
func isEffortSlider(line string) bool {
	trimmed := strings.TrimSpace(line)
	return strings.HasPrefix(trimmed, pickerEffort) && strings.ContainsRune(trimmed, '◂')
}

// selectedEffortIndex returns the index of the ◉ marker among the slider's
// markers, or -1 when the slider holds none.
func selectedEffortIndex(line string) int {
	index := 0
	for _, r := range line {
		if r == '◉' {
			return index
		}
		if pickerMarkerRunes[r] {
			index++
		}
	}
	return -1
}

// isPickerRule reports whether a line is the short rule under "Search:".
func isPickerRule(line string) bool {
	trimmed := strings.TrimSpace(line)
	if len(trimmed) < 8 {
		return false
	}
	for _, r := range trimmed {
		if r != '─' {
			return false
		}
	}
	return true
}
