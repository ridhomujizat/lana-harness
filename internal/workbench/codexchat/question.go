package codexchat

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

// QuestionOpenKey opens the question tool's answer picker from the pending
// prompt. Codex binds it to Shift+Left (spec 88 REQ-WCX-005).
const QuestionOpenKey = "\x1b[1;2D"

// writeInLabel is the synthetic label of the question's "Other" row. The web
// card recognizes a write-in row by this label, exactly like agy's (spec 88
// REQ-WCX-005).
const writeInLabel = "Write-in..."

// questionPendingHint is the footer hint shown while a question waits for an
// answer. questionOpenHint and questionOpenSubmit are the footer of the open
// answer picker.
const (
	questionPendingHint = "⇧← to answer"
	questionOpenHint    = "⌃] skip"
	questionOpenSubmit  = "enter submit"
)

// questionCountRE matches the pending footer's "? N question" line.
var questionCountRE = regexp.MustCompile(`^\?\s+\d+\s+question$`)

// QuestionOption is one row of the question tool's answer picker. WriteIn marks
// the "Other" row, which takes a typed answer instead of a choice.
type QuestionOption struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Selected bool   `json:"selected,omitempty"`
	WriteIn  bool   `json:"write_in,omitempty"`
}

// Question is the question tool's prompt as the pane shows it: the title, the
// choice rows (the "Other" row is a write-in) and the row under the "›" cursor
// while the answer picker is open. Cursor is -1 while the question is still
// pending: the picker is not open (spec 88 REQ-WCX-005).
type Question struct {
	Title   string           `json:"title"`
	Options []QuestionOption `json:"options"`
	Cursor  int              `json:"cursor"`
	Open    bool             `json:"open"`
}

// Dialog turns the screen question into the chat dialog the web card renders.
// The options keep agy's write-in convention: the "Other" row is a synthetic
// "Write-in..." row, so the same card offers a custom answer (spec 88
// REQ-WCX-005).
func (q Question) Dialog() *claudechat.Dialog {
	opts := make([]claudechat.DialogOption, 0, len(q.Options))
	for _, o := range q.Options {
		label := o.Label
		if o.WriteIn {
			label = writeInLabel
		}
		opts = append(opts, claudechat.DialogOption{
			Key:      o.Key,
			Label:    label,
			Selected: o.Selected,
		})
	}
	return &claudechat.Dialog{
		Kind:    "question",
		Title:   q.Title,
		Lines:   []string{},
		Options: opts,
	}
}

// parseQuestion reads the question tool's prompt as the screen shows it, either
// pending (the footer offers "⇧← to answer") or with its answer picker open.
func parseQuestion(lines []string) (Question, bool) {
	if q, ok := parseOpenQuestion(lines); ok {
		return q, true
	}
	return parsePendingQuestion(lines)
}

// parsePendingQuestion reads a question that has not opened its picker yet: the
// title is the "? <title>" line and the choices are the "• <label>" lines under
// it. The answer picker rows only exist once it is open.
func parsePendingQuestion(lines []string) (Question, bool) {
	if !containsLine(lines, questionPendingHint) {
		return Question{}, false
	}
	title := ""
	var choices []string
	for i, line := range lines {
		t := strings.TrimSpace(line)
		if !strings.HasPrefix(t, "? ") || questionCountRE.MatchString(t) {
			continue
		}
		opts := questionChoices(lines, i+1)
		if len(opts) == 0 {
			continue
		}
		title = strings.TrimSpace(t[len("? "):])
		choices = opts
	}
	if len(choices) == 0 {
		return Question{}, false
	}
	opts := make([]QuestionOption, 0, len(choices)+1)
	for i, label := range choices {
		opts = append(opts, QuestionOption{Key: strconv.Itoa(i + 1), Label: label})
	}
	opts = append(opts, QuestionOption{
		Key: strconv.Itoa(len(opts) + 1), Label: writeInLabel, WriteIn: true,
	})
	return Question{Title: title, Options: opts, Cursor: -1}, true
}

// parseOpenQuestion reads an open answer picker: the numbered rows above its
// "enter submit   ⌃] skip" footer. The row under the "›" cursor is selected,
// and the last row is the "Other" write-in row.
func parseOpenQuestion(lines []string) (Question, bool) {
	footer := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.Contains(lines[i], questionOpenSubmit) && strings.Contains(lines[i], questionOpenHint) {
			footer = i
			break
		}
	}
	if footer < 0 {
		return Question{}, false
	}

	last := -1
	for i := footer - 1; i >= 0; i-- {
		if _, _, _, ok := parseNumberedRow(lines[i]); ok {
			last = i
			break
		}
	}
	if last < 0 {
		return Question{}, false
	}
	first := last
	for i := last - 1; i >= 0; i-- {
		if _, _, _, ok := parseNumberedRow(lines[i]); ok {
			first = i
			continue
		}
		break
	}

	opts := make([]QuestionOption, 0, last-first+1)
	cursor := -1
	for i := first; i <= last; i++ {
		key, text, selected, ok := parseNumberedRow(lines[i])
		if !ok {
			continue
		}
		if selected {
			cursor = len(opts)
		}
		opts = append(opts, QuestionOption{Key: key, Label: text, Selected: selected})
	}
	if len(opts) == 0 {
		return Question{}, false
	}

	title := ""
	for i := first - 1; i >= 0; i-- {
		if t := strings.TrimSpace(lines[i]); t != "" {
			title = t
			break
		}
	}

	// Codex labels the last row "Other"; once the model typed an answer the row
	// shows that text instead. Either way it is the write-in row.
	opts[len(opts)-1].Label = writeInLabel
	opts[len(opts)-1].WriteIn = true
	return Question{Title: title, Options: opts, Cursor: cursor, Open: true}, true
}

// questionChoices reads the "• <label>" choice rows directly under a title,
// stopping at the blank line that ends the block.
func questionChoices(lines []string, from int) []string {
	var out []string
	for i := from; i < len(lines); i++ {
		t := strings.TrimSpace(lines[i])
		if t == "" {
			if len(out) > 0 {
				break
			}
			continue
		}
		if !strings.HasPrefix(t, "• ") {
			break
		}
		out = append(out, strings.TrimSpace(strings.TrimPrefix(t, "• ")))
	}
	return out
}

// containsLine reports whether any line holds sub.
func containsLine(lines []string, sub string) bool {
	for _, line := range lines {
		if strings.Contains(line, sub) {
			return true
		}
	}
	return false
}
