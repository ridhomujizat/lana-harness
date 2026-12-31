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
	Command    string             // shell command named by an open permission dialog
	ToolName   string             // file tool named by a permission dialog
	Path       string             // target path of a file permission dialog
	CutOff     bool               // the command or path text is cut off on screen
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

// dialogHint is the hint line that marks an open dialog, in lower case:
// Antigravity 1.6.5 writes "↑/↓ Navigate" and 1.6.7 writes "↑/↓ navigate", so
// every hint is compared without case (see hasHint).
const dialogHint = "↑/↓ navigate"

// writeinHint is the hint line of the question tool's write-in input state. It
// replaces the "↑/↓ navigate" hint while the free-text row is open.
const writeinHint = "enter submit · esc back"

// hasHint reports whether a line holds a key hint, given in lower case.
func hasHint(line, hint string) bool {
	return strings.Contains(strings.ToLower(line), hint)
}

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

	var dialogCutOff bool
	s.Dialog, dialogCutOff = parseDialogWithCutOff(lines)
	if s.Dialog != nil {
		s.Command, s.CutOff = parsePermissionCommand(s.Dialog)
		if dialogCutOff {
			s.CutOff = true
		}
	}

	if s.Working {
		limit := len(lines)
		if hasBox {
			limit = top
		}
		s.Status = parseStatus(lines, limit)
	}
	return s
}

// parsePermissionCommand reads the command an Antigravity permission dialog
// shows under its "Requesting permission for:" header. Wrapped or multi-line
// commands stay separate lines. Every row between the dialog rule and the
// options must be explained, or the ask is marked cut off.
func parsePermissionCommand(d *claudechat.Dialog) (string, bool) {
	if d == nil || d.Kind != "permission" {
		return "", false
	}
	lines := append(append([]string{}, d.Lines...), d.Body...)
	for i, line := range lines {
		if strings.TrimSpace(line) != "Requesting permission for:" {
			continue
		}
		var parts []string
		for j := i + 1; j < len(lines); j++ {
			t := strings.TrimSpace(lines[j])
			if t == "" {
				continue
			}
			parts = append(parts, t)
		}
		command := strings.Join(parts, "\n")
		unexplainedBefore := false
		for k := 0; k < i; k++ {
			if strings.TrimSpace(lines[k]) != "" {
				unexplainedBefore = true
				break
			}
		}
		cut := unexplainedBefore || strings.TrimSpace(command) == "" || claudechat.CutOffText(command)
		return command, cut
	}
	if isAgyTrustDialog(d) {
		return "", false
	}
	return "", true
}

func isAgyTrustDialog(d *claudechat.Dialog) bool {
	if d == nil {
		return false
	}
	for _, opt := range d.Options {
		lower := strings.ToLower(strings.TrimSpace(opt.Label))
		if strings.Contains(lower, "i trust this ") {
			return true
		}
	}
	lower := strings.ToLower(strings.TrimSpace(d.Title))
	return strings.Contains(lower, "trust the contents of this project") || strings.Contains(lower, "trust this folder")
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
	working = hasHint(hint, "esc to cancel")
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

// parseDialogWithCutOff finds the dialog above its hint line, if any. A
// numbered dialog hint is "↑/↓ navigate"; the question tool's write-in input
// state has its own hint and a "Your answer:" line above it.
func parseDialogWithCutOff(lines []string) (*claudechat.Dialog, bool) {
	hint := findDialogHint(lines)
	if hint < 0 {
		return nil, false
	}
	if hasHint(lines[hint], pickerBackHint) {
		if _, open := ParseModelPicker(lines); open {
			return nil, false
		}
	}

	answer, typed := -1, ""
	writein := !hasHint(lines[hint], dialogHint)
	if writein {
		answer, typed = findAnswerLine(lines, hint)
		if answer < 0 {
			return nil, false
		}
	}

	end := hint - 1
	if writein {
		end = answer - 1
	}
	for end >= 0 && strings.TrimSpace(lines[end]) == "" {
		end--
	}
	if end < 0 {
		return nil, false
	}

	blockStart := findAgyDialogStart(lines, end)
	if blockStart > end {
		return nil, false
	}
	paraStart := end
	for paraStart > blockStart && strings.TrimSpace(lines[paraStart-1]) != "" {
		paraStart--
	}

	opts, first := parseDialogOptions(lines, paraStart, end)
	if len(opts) == 0 {
		return nil, false
	}

	text := dialogTextFrom(lines, blockStart, first)
	if hasRequestingPermissionHeader(text) {
		// A "Requesting permission for:" dialog is always a command permission
		// prompt, even if the command itself prints "Question 1/2: ..." or "?".
		if !validAgyPermissionOptions(opts) {
			return nil, false
		}
		cutOff := false
		title := "Run this command?"
		body := text
		if len(text) > 1 && strings.EqualFold(strings.TrimSpace(text[len(text)-1]), "Run this command?") {
			title = strings.TrimSpace(text[len(text)-1])
			body = append([]string(nil), text[:len(text)-1]...)
		} else {
			cutOff = true
		}
		if body == nil {
			body = []string{}
		}
		return &claudechat.Dialog{Kind: "permission", Title: title, Lines: body, Options: opts}, cutOff
	}

	if q, ok := findQuestion(text); ok {
		return buildQuestionDialog(text, q, opts, writein, typed), false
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
	return &claudechat.Dialog{Kind: "permission", Title: title, Lines: body, Options: opts}, false
}

// findDialogHint returns the index of the bottom dialog hint line: one of the
// last two non-empty lines on screen (only the status footer may sit below it).
func findDialogHint(lines []string) int {
	nonEmpty := 0
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) == "" {
			continue
		}
		nonEmpty++
		if hasHint(lines[i], dialogHint) || hasHint(lines[i], writeinHint) {
			return i
		}
		if nonEmpty >= 2 {
			break
		}
	}
	return -1
}

// findAgyDialogStart locates the first row below the outer dialog rule above
// end, skipping any horizontal rule printed inside the command itself.
func findAgyDialogStart(lines []string, end int) int {
	minIdx := 0
	if _, _, hasBox := findInputBox(lines[:end+1]); hasBox {
		_, mid, _ := findInputBox(lines[:end+1])
		minIdx = mid + 2
	}
	bestRule := -1
	for j := end; j >= minIdx; j-- {
		if !isScreenRule(lines[j]) {
			continue
		}
		if bestRule < 0 {
			bestRule = j
		}
		if hasAgyDialogHeaderBelow(lines, j, end) {
			bestRule = j
		}
	}
	if bestRule >= 0 {
		return bestRule + 1
	}
	return minIdx
}

func hasAgyDialogHeaderBelow(lines []string, ruleIdx, end int) bool {
	if ruleIdx > 0 && strings.TrimSpace(lines[ruleIdx-1]) == "Command" {
		return true
	}
	for i := ruleIdx + 1; i <= end; i++ {
		t := strings.TrimSpace(lines[i])
		if t == "" {
			continue
		}
		if t == "Requesting permission for:" || t == "Accessing workspace:" || questionRE.MatchString(t) {
			return true
		}
		return false
	}
	return false
}

func hasRequestingPermissionHeader(text []string) bool {
	if len(text) == 0 {
		return false
	}
	if questionRE.MatchString(strings.TrimSpace(text[0])) {
		return false
	}
	for _, line := range text {
		if strings.TrimSpace(line) == "Requesting permission for:" {
			return true
		}
	}
	return false
}

func validAgyPermissionOptions(opts []claudechat.DialogOption) bool {
	if len(opts) < 2 {
		return false
	}
	first := strings.ToLower(strings.TrimSpace(opts[0].Label))
	last := strings.ToLower(strings.TrimSpace(opts[len(opts)-1].Label))
	if !strings.HasPrefix(first, "yes") && !strings.HasPrefix(first, "allow") {
		return false
	}
	return strings.HasPrefix(last, "no") || strings.HasPrefix(last, "cancel") || strings.HasPrefix(last, "deny")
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

// dialogTextFrom returns the non-empty, right-trimmed lines in lines[start..firstOpt).
func dialogTextFrom(lines []string, start, firstOpt int) []string {
	if start < 0 {
		start = 0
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

// parsedOption is a numbered option start row found inside a dialog paragraph
// before any wrapped continuation lines are joined into its label.
type parsedOption struct {
	idx    int
	num    int
	cursor bool
	indent int
	opt    claudechat.DialogOption
}

// parseDialogOptions extracts the dialog's options from lines[start..end],
// joining any wrapped continuation lines onto the option above them.
func parseDialogOptions(lines []string, start, end int) ([]claudechat.DialogOption, int) {
	if opts, first := parseNumberedOptions(lines, start, end); len(opts) > 0 {
		return opts, first
	}
	return parseUnnumberedOptions(lines, start, end)
}

// parseNumberedOptions reads a numbered option list from lines[start..end].
// Antigravity reserves a two-column cursor gutter ("> " or "  ") before each
// option, while long option labels wrap to column 0; scanning forward and
// joining non-option lines between consecutive option numbers preserves options
// that wrap across multiple terminal rows.
func parseNumberedOptions(lines []string, start, end int) ([]claudechat.DialogOption, int) {
	cands := collectNumberedCandidates(lines, start, end, true)
	if len(cands) == 0 {
		cands = collectNumberedCandidates(lines, start, end, false)
	}
	if len(cands) == 0 {
		return nil, -1
	}

	// Keep the trailing sequential run (..., k-1, k) ending at the last
	// candidate, stopping at option 1 so any numbered list in dialog text above
	// the options stays in the body.
	run := []parsedOption{cands[len(cands)-1]}
	want := run[0].num - 1
	for k := len(cands) - 2; k >= 0 && want >= 1; k-- {
		if cands[k].num == want {
			run = append(run, cands[k])
			want--
		}
	}
	for l, r := 0, len(run)-1; l < r; l, r = l+1, r-1 {
		run[l], run[r] = run[r], run[l]
	}

	hasCursor := false
	for _, item := range run {
		if item.cursor {
			hasCursor = true
			break
		}
	}
	if !hasCursor {
		for j := run[0].idx + 1; j <= end; j++ {
			if _, cursor, ok := optionBody(lines[j]); ok && cursor {
				return nil, -1
			}
		}
	}
	if len(run) == 1 {
		if run[0].num != 1 && !run[0].cursor {
			return nil, -1
		}
		for j := run[0].idx + 1; j <= end; j++ {
			if _, ok := parseUnnumberedOption(lines[j]); ok {
				return nil, -1
			}
		}
	}

	opts := make([]claudechat.DialogOption, 0, len(run))
	for rIdx, item := range run {
		nextLine := end + 1
		if rIdx+1 < len(run) {
			nextLine = run[rIdx+1].idx
		}
		opt := item.opt
		for j := item.idx + 1; j < nextLine; j++ {
			opt.Label = joinOptionLine(opt.Label, lines[j])
		}
		opts = append(opts, opt)
	}
	return opts, run[0].idx
}

// collectNumberedCandidates returns the numbered option start rows in
// lines[start..end]. When requireGutter is true, unindented column-0 rows
// without a cursor are ignored so wrapped text that happens to begin with
// "<n>. " is treated as a continuation line rather than a new option.
func collectNumberedCandidates(lines []string, start, end int, requireGutter bool) []parsedOption {
	var cands []parsedOption
	for i := start; i <= end; i++ {
		opt, cursor, indent, num, ok := parseNumberedOptionRow(lines[i])
		if !ok {
			continue
		}
		if requireGutter && !cursor && indent == 0 {
			continue
		}
		cands = append(cands, parsedOption{
			idx:    i,
			num:    num,
			cursor: cursor,
			indent: indent,
			opt:    opt,
		})
	}
	return cands
}

// parseUnnumberedOptions reads an unnumbered option list (such as the folder
// trust prompt) from lines[start..end], joining any column-0 wrapped lines onto
// the option above them.
func parseUnnumberedOptions(lines []string, start, end int) ([]claudechat.DialogOption, int) {
	optStart := start
	for i := end; i >= start; i-- {
		if _, ok := parseUnnumberedOption(lines[i]); !ok && strings.HasSuffix(strings.TrimSpace(lines[i]), "?") {
			optStart = i + 1
			break
		}
	}
	var (
		opts        []claudechat.DialogOption
		first       = -1
		anySelected bool
		hadWrap     bool
	)
	for i := optStart; i <= end; i++ {
		if opt, ok := parseUnnumberedOption(lines[i]); ok {
			if first < 0 {
				first = i
			}
			if opt.Selected {
				anySelected = true
			}
			opts = append(opts, opt)
			continue
		}
		if len(opts) > 0 {
			opts[len(opts)-1].Label = joinOptionLine(opts[len(opts)-1].Label, lines[i])
			hadWrap = true
		}
	}
	if len(opts) == 0 || (hadWrap && !anySelected) {
		return nil, -1
	}
	for k := range opts {
		opts[k].Key = strconv.Itoa(k + 1)
	}
	return opts, first
}

// joinOptionLine appends a wrapped continuation line to base. Hard-wrapped path
// breaks right after "/" or a non-spaced "-" join without adding a space;
// word-wrapped lines join with a single space.
func joinOptionLine(base, cont string) string {
	cont = strings.TrimSpace(cont)
	if cont == "" {
		return base
	}
	if base == "" {
		return cont
	}
	if strings.HasSuffix(base, "/") || (strings.HasSuffix(base, "-") && !strings.HasSuffix(base, " -")) {
		return base + cont
	}
	return base + " " + cont
}

// parseNumberedOptionRow reads a numbered option line, such as "> 1. Yes, run
// command", along with whether it carries the cursor, its leading indent and
// its 1-based number.
func parseNumberedOptionRow(line string) (opt claudechat.DialogOption, cursor bool, indent int, num int, ok bool) {
	body, cursor, ok := optionBody(line)
	if !ok {
		return claudechat.DialogOption{}, false, 0, 0, false
	}
	m := numberedOptionRE.FindStringSubmatch(body)
	if m == nil {
		return claudechat.DialogOption{}, false, 0, 0, false
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n < 1 {
		return claudechat.DialogOption{}, false, 0, 0, false
	}
	return claudechat.DialogOption{Key: m[1], Label: strings.TrimSpace(m[2]), Selected: cursor}, cursor, leadingIndent(line), n, true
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
