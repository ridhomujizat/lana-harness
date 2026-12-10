package agychat

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

// Screen is what an agy pane's visible rows say about the conversation: whether
// agy is working, its live status line, the permission mode and its model, the
// chat input and any open dialog.
type Screen struct {
	Working    bool               // the footer hint is "esc to cancel"
	Status     string             // spinner line, e.g. "Reading file..."
	Mode       string             // default, acceptEdits, plan, auto, "" when no footer is seen
	Model      string             // model named in the footer
	Effort     string             // effort named in the footer
	InputEmpty bool               // the input box holds no typed text
	Input      string             // typed input text ("" when empty or a placeholder)
	Dialog     *claudechat.Dialog // open dialog, or nil
	Version    string             // "Antigravity CLI 1.5.27" version
}

// ModeCycle is the order Shift+Tab cycles the permission modes in.
var ModeCycle = []string{"auto", "plan", "default", "acceptEdits"}

// ValidMode reports whether m names a permission mode.
func ValidMode(m string) bool {
	switch m {
	case "default", "acceptEdits", "plan", "auto":
		return true
	}
	return false
}

var (
	// placeholderRE matches the empty-box placeholder of plan, auto and
	// accept-edits mode.
	placeholderRE = regexp.MustCompile(`^[A-Z][A-Za-z-]* mode: .*\(shift\+tab to cycle\)$`)
	// versionRE matches the version in the header line.
	versionRE = regexp.MustCompile(`Antigravity CLI\s+v?([0-9][A-Za-z0-9.+~_-]*)`)
	// numberedOptionRE matches a numbered dialog option's text after any cursor.
	numberedOptionRE = regexp.MustCompile(`^(\d+)\.\s+(.+)$`)
	// questionRE matches the question tool's step header, such as
	// "Question 1/2: Pick a color".
	questionRE = regexp.MustCompile(`^Question (\d+)/(\d+):\s*(.+)$`)
	// answerRE matches the write-in input's "Your answer:" label and any text
	// shown on the same line.
	answerRE = regexp.MustCompile(`^\s*Your answer:\s*(.*)$`)
)

// dialogHint is the hint line that marks an open dialog.
const dialogHint = "↑/↓ Navigate"

// writeinHint is the hint line of the question tool's write-in input state. It
// replaces the "↑/↓ Navigate" hint while the free-text row is open.
const writeinHint = "enter Submit · esc Back"

// recommendedTag marks an option the question tool suggests.
const recommendedTag = "(Recommended)"

// ParseScreen reads the visible screen rows into the live state the chat shows.
// It never panics: a nil or empty slice is accepted and short or odd lines are
// ignored.
func ParseScreen(lines []string) Screen {
	var s Screen

	s.Version = parseVersion(lines)
	s.Working, s.Mode, s.Model, s.Effort = parseFooter(lines)

	top, mid, hasBox := findInputBox(lines)
	if hasBox {
		s.Input, s.InputEmpty = parseInputLine(lines[mid])
	}

	s.Dialog = parseDialog(lines)

	if s.Working {
		limit := len(lines)
		if hasBox {
			limit = top
		}
		s.Status = parseStatus(lines, limit)
	}
	return s
}

// parseVersion reads the version from the "Antigravity CLI <v>" header line.
func parseVersion(lines []string) string {
	for _, line := range lines {
		if m := versionRE.FindStringSubmatch(line); m != nil {
			return m[1]
		}
	}
	return ""
}

// parseFooter reads the last non-empty line as the footer: a hint, a run of at
// least two spaces, then the mode, model and effort separated by " · ".
func parseFooter(lines []string) (working bool, mode, model, effort string) {
	last := ""
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) != "" {
			last = lines[i]
			break
		}
	}
	if last == "" {
		return false, "", "", ""
	}
	hint, tail, ok := splitFooter(last)
	if !ok {
		hint = strings.TrimSpace(last)
	}
	working = strings.Contains(hint, "esc to cancel")
	if ok {
		mode, model, effort = parseFooterParts(tail)
	}
	return working, mode, model, effort
}

// splitFooter splits a footer line at the last run of at least two spaces that
// has text on both sides.
func splitFooter(line string) (hint, tail string, ok bool) {
	runes := []rune(strings.TrimRightFunc(line, unicode.IsSpace))
	best := -1
	for i := 0; i < len(runes); {
		if runes[i] != ' ' {
			i++
			continue
		}
		j := i
		for j < len(runes) && runes[j] == ' ' {
			j++
		}
		if j-i >= 2 && i > 0 && hasNonSpace(runes[:i]) && j < len(runes) && hasNonSpace(runes[j:]) {
			best = i
		}
		i = j
	}
	if best < 0 {
		return "", "", false
	}
	hint = strings.TrimRightFunc(string(runes[:best]), unicode.IsSpace)
	tail = strings.TrimSpace(string(runes[best:]))
	return hint, tail, true
}

// hasNonSpace reports whether any rune is not a space.
func hasNonSpace(runes []rune) bool {
	for _, r := range runes {
		if r != ' ' {
			return true
		}
	}
	return false
}

// parseFooterParts splits the footer tail into mode, model and effort.
func parseFooterParts(tail string) (mode, model, effort string) {
	parts := strings.Split(tail, " · ")
	switch len(parts) {
	case 3:
		mode = footerMode(strings.TrimSpace(parts[0]))
		model = strings.TrimSpace(parts[1])
		effort = strings.TrimSpace(parts[2])
	case 2:
		mode = "default"
		model = strings.TrimSpace(parts[0])
		effort = strings.TrimSpace(parts[1])
	}
	return mode, model, effort
}

// footerMode maps a footer mode phrase to the permission mode it reports.
func footerMode(s string) string {
	switch s {
	case "auto":
		return "auto"
	case "plan":
		return "plan"
	case "accept-edits":
		return "acceptEdits"
	case "default":
		return "default"
	}
	return ""
}

// findInputBox locates the chat input box: a rule, a line whose first rune is
// ">", then another rule. It returns the box's top rule index and the input line
// index. The last match wins.
func findInputBox(lines []string) (top, mid int, ok bool) {
	top, mid = -1, -1
	for i := 0; i+2 < len(lines); i++ {
		if !isScreenRule(lines[i]) || !isScreenRule(lines[i+2]) {
			continue
		}
		if !isPromptLine(lines[i+1]) {
			continue
		}
		top, mid, ok = i, i+1, true
	}
	return top, mid, ok
}

// isPromptLine reports whether a line begins with the ">" prompt marker.
func isPromptLine(line string) bool {
	return strings.HasPrefix(strings.TrimLeftFunc(line, unicode.IsSpace), ">")
}

// parseInputLine reads the typed text of the input line. An empty box, or the
// mode placeholder, counts as empty.
func parseInputLine(line string) (string, bool) {
	t := strings.TrimLeftFunc(line, unicode.IsSpace)
	if !strings.HasPrefix(t, ">") {
		return "", true
	}
	rest := t[1:]
	if rest != "" {
		if r, size := utf8.DecodeRuneInString(rest); unicode.IsSpace(r) {
			rest = rest[size:]
		}
	}
	rest = strings.TrimRightFunc(rest, unicode.IsSpace)
	if rest == "" || placeholderRE.MatchString(rest) {
		return "", true
	}
	return rest, false
}

// parseStatus returns the text after the spinner rune of the last spinner line
// above limit.
func parseStatus(lines []string, limit int) string {
	if limit > len(lines) {
		limit = len(lines)
	}
	for i := limit - 1; i >= 0; i-- {
		t := strings.TrimLeftFunc(lines[i], unicode.IsSpace)
		if t == "" {
			continue
		}
		r, size := utf8.DecodeRuneInString(t)
		if r < 0x2801 || r > 0x28FF {
			continue
		}
		if status := strings.TrimSpace(t[size:]); status != "" {
			return status
		}
	}
	return ""
}

// parseDialog finds the dialog above its hint line, if any. A numbered dialog
// hint is "↑/↓ Navigate"; the question tool's write-in input state has its own
// hint and a "Your answer:" line above it.
func parseDialog(lines []string) *claudechat.Dialog {
	hint := findDialogHint(lines)
	if hint < 0 {
		return nil
	}

	answer, typed := -1, ""
	writein := !strings.Contains(lines[hint], dialogHint)
	if writein {
		answer, typed = findAnswerLine(lines, hint)
		if answer < 0 {
			return nil
		}
	}

	i := hint - 1
	if writein {
		i = answer - 1
	}
	for i >= 0 && strings.TrimSpace(lines[i]) == "" {
		i--
	}
	if i < 0 {
		return nil
	}

	numbered := isNumberedOption(lines[i])
	var opts []claudechat.DialogOption
	first := i
	for i >= 0 {
		var (
			opt claudechat.DialogOption
			ok  bool
		)
		if numbered {
			opt, ok = parseNumberedOption(lines[i])
		} else {
			opt, ok = parseUnnumberedOption(lines[i])
		}
		if !ok {
			break
		}
		opts = append(opts, opt)
		first = i
		i--
	}
	if len(opts) == 0 {
		return nil
	}
	for l, r := 0, len(opts)-1; l < r; l, r = l+1, r-1 {
		opts[l], opts[r] = opts[r], opts[l]
	}
	if !numbered {
		for k := range opts {
			opts[k].Key = strconv.Itoa(k + 1)
		}
	}

	text := dialogText(lines, first)
	if q, ok := findQuestion(text); ok {
		return buildQuestionDialog(text, q, opts, writein, typed)
	}

	at := -1
	for j := len(text) - 1; j >= 0; j-- {
		if strings.HasSuffix(strings.TrimSpace(text[j]), "?") {
			at = j
			break
		}
	}
	if at < 0 && len(text) > 0 {
		at = len(text) - 1
	}
	title := ""
	body := text
	if at >= 0 {
		// The title is shown as the card's heading, so it is not repeated in
		// the dialog's lines.
		title = strings.TrimSpace(text[at])
		body = append(append([]string(nil), text[:at]...), text[at+1:]...)
	}

	if body == nil {
		body = []string{} // JSON [] rather than null: the web views read an array
	}
	return &claudechat.Dialog{Kind: "permission", Title: title, Lines: body, Options: opts}
}

// findDialogHint returns the index of the last line that marks a dialog: the
// "↑/↓ Navigate" hint or the question tool's write-in hint.
func findDialogHint(lines []string) int {
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.Contains(lines[i], dialogHint) || strings.Contains(lines[i], writeinHint) {
			return i
		}
	}
	return -1
}

// findAnswerLine returns the index of the "Your answer:" line above a write-in
// hint and the text typed there. Text on the label line wins; otherwise the
// first non-empty line between the label and the hint is the answer.
func findAnswerLine(lines []string, hint int) (int, string) {
	for i := hint - 1; i >= 0; i-- {
		m := answerRE.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		typed := strings.TrimSpace(m[1])
		if typed == "" {
			for j := i + 1; j < hint; j++ {
				if t := strings.TrimSpace(lines[j]); t != "" {
					typed = t
					break
				}
			}
		}
		return i, typed
	}
	return -1, ""
}

// questionInfo is the question tool's step header: the current and total step
// and the question text, plus the header's index in the dialog text.
type questionInfo struct {
	current int
	total   int
	title   string
	line    int
}

// findQuestion reads the question tool's "Question i/n: text" header from the
// dialog text.
func findQuestion(text []string) (questionInfo, bool) {
	for i, line := range text {
		m := questionRE.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		current, _ := strconv.Atoi(m[1])
		total, _ := strconv.Atoi(m[2])
		return questionInfo{current: current, total: total, title: strings.TrimSpace(m[3]), line: i}, true
	}
	return questionInfo{}, false
}

// buildQuestionDialog turns the question tool's dialog into a question: the
// step header becomes the title and the tab row, and the other dialog text
// lines stay in Lines. A write-in input state adds the typed answer to Body.
func buildQuestionDialog(text []string, q questionInfo, opts []claudechat.DialogOption, writein bool, typed string) *claudechat.Dialog {
	lines := []string{}
	for i, line := range text {
		if i == q.line || strings.TrimSpace(line) == "" {
			continue
		}
		lines = append(lines, line)
	}
	tabs := make([]claudechat.DialogTab, 0, q.total)
	for n := 1; n <= q.total; n++ {
		tabs = append(tabs, claudechat.DialogTab{
			Label:  "Q" + strconv.Itoa(n),
			Active: n == q.current,
			Done:   n < q.current,
		})
	}
	for i := range opts {
		opts[i].Label = recommendedLabel(opts[i].Label)
	}
	var body []string
	if writein {
		answer := "Your answer:"
		if typed != "" {
			answer += " " + typed
		}
		body = []string{answer}
	}
	return &claudechat.Dialog{
		Kind:    "question",
		Title:   q.title,
		Lines:   lines,
		Body:    body,
		Tabs:    tabs,
		Options: opts,
	}
}

// recommendedLabel moves a leading "(Recommended)" marker behind the option
// text, so the web card can tag it by suffix.
func recommendedLabel(label string) string {
	rest, ok := strings.CutPrefix(label, recommendedTag+" ")
	if !ok {
		return label
	}
	return strings.TrimSpace(rest) + " " + recommendedTag
}

// dialogText returns the non-empty, right-trimmed lines between the rule above
// the first option and that option.
func dialogText(lines []string, firstOpt int) []string {
	start := 0
	for j := firstOpt - 1; j >= 0; j-- {
		if isScreenRule(lines[j]) {
			start = j + 1
			break
		}
	}
	var out []string
	for j := start; j < firstOpt && j < len(lines); j++ {
		if strings.TrimSpace(lines[j]) == "" {
			continue
		}
		out = append(out, strings.TrimRightFunc(lines[j], unicode.IsSpace))
	}
	return out
}

// isNumberedOption reports whether a line is a numbered dialog option.
func isNumberedOption(line string) bool {
	_, ok := parseNumberedOption(line)
	return ok
}

// parseNumberedOption reads a numbered option line, such as "> 1. Yes, run
// command", and its cursor.
func parseNumberedOption(line string) (claudechat.DialogOption, bool) {
	body, cursor, ok := optionBody(line)
	if !ok {
		return claudechat.DialogOption{}, false
	}
	m := numberedOptionRE.FindStringSubmatch(body)
	if m == nil {
		return claudechat.DialogOption{}, false
	}
	return claudechat.DialogOption{Key: m[1], Label: strings.TrimSpace(m[2]), Selected: cursor}, true
}

// parseUnnumberedOption reads an unnumbered option line that carries the cursor
// or is indented under the dialog text, such as "> Yes, I trust this folder".
func parseUnnumberedOption(line string) (claudechat.DialogOption, bool) {
	body, cursor, ok := optionBody(line)
	if !ok || isScreenRule(line) {
		return claudechat.DialogOption{}, false
	}
	if !cursor && leadingIndent(line) == 0 {
		return claudechat.DialogOption{}, false
	}
	return claudechat.DialogOption{Label: strings.TrimSpace(body), Selected: cursor}, true
}

// optionBody returns a line's option text and whether it carries the cursor.
func optionBody(line string) (body string, cursor bool, ok bool) {
	lt := strings.TrimLeftFunc(strings.TrimRightFunc(line, unicode.IsSpace), unicode.IsSpace)
	if lt == "" {
		return "", false, false
	}
	if strings.HasPrefix(lt, ">") {
		cursor = true
		lt = strings.TrimLeftFunc(lt[1:], unicode.IsSpace)
	}
	return lt, cursor, true
}

// leadingIndent counts the leading whitespace runes of a line.
func leadingIndent(s string) int {
	return utf8.RuneCountInString(s) - utf8.RuneCountInString(strings.TrimLeftFunc(s, unicode.IsSpace))
}

// isScreenRule reports whether a line is a horizontal rule of at least 20 "─"
// characters.
func isScreenRule(line string) bool {
	t := strings.TrimSpace(line)
	if utf8.RuneCountInString(t) < 20 {
		return false
	}
	for _, r := range t {
		if r != '─' {
			return false
		}
	}
	return true
}
