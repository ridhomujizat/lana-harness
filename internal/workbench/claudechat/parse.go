package claudechat

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// DialogOption is one choice of a dialog parsed from the screen. Key is the
// digit Claude Code prints in front of the option, Description is the deeper
// indented line under it, and Checked is a multi-select mark (spec 71
// REQ-WC-021).
type DialogOption struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Selected    bool   `json:"selected"`
	Description string `json:"description,omitempty"`
	Checked     bool   `json:"checked,omitempty"`
}

// DialogTab is one chip of a question dialog's tab row. Done marks the chips
// whose step is finished ("✔"/"☒" or a v2.1.339 trailing " ✔"). Active marks the
// chip of the question on screen: its span is drawn with a non-default
// background or in reverse video, so it is read from the screen's marks (spec 71
// REQ-WC-021).
type DialogTab struct {
	Label  string `json:"label"`
	Done   bool   `json:"done"`
	Active bool   `json:"active,omitempty"`
}

// Dialog is an open Claude Code dialog read from the screen: a permission
// prompt, a question, a plan approval or another numbered list. Preview is the
// text of the box Claude Code draws beside a question's options for the option
// under the cursor, and Multi marks a question whose options carry checkbox
// markers (spec 71 REQ-WC-021).
type Dialog struct {
	Kind    string         `json:"kind"`
	Title   string         `json:"title"`
	Lines   []string       `json:"lines"`
	Body    []string       `json:"body,omitempty"`
	Tabs    []DialogTab    `json:"tabs,omitempty"`
	Options []DialogOption `json:"options"`
	Preview string         `json:"preview,omitempty"`
	Multi   bool           `json:"multi,omitempty"`
}

// Screen is what a mirror's visible rows say about the pane: whether Claude is
// working, its live status line, the permission mode, the effort, the chat
// input and any open dialog (spec 71 REQ-WC-021/022).
type Screen struct {
	Working    bool   // footer has "esc to interrupt"
	Status     string // spinner line, e.g. "✶ Flowing…"
	Mode       string // default, acceptEdits, plan, auto, bypassPermissions, "" when no footer seen
	Effort     string // from "◐ medium · /effort" (low|medium|high|xhigh|max), "" if absent
	InputEmpty bool   // the input box holds no typed text
	Input      string // typed input text ("" when empty/placeholder)
	// Command is the shell command named in the Bash command dialog's box.
	Command string
	// WorkingDir is the directory named by the Bash dialog's "Runs in" row.
	WorkingDir string
	// ToolName and Path name a file permission dialog's tool and target.
	ToolName string
	Path     string
	// CutOff reports that the command or path text was truncated on screen.
	CutOff bool
	Dialog *Dialog // open dialog, or nil
}

// footerLines is how many of the last non-empty screen lines the mode and the
// working state are read from; a dialog can cover everything above the footer.
const footerLines = 6

// dialogScope is how many of the bottom screen lines the dialog parser scans.
const dialogScope = 30

// maxDialogLines caps a dialog's "lines" block.
const maxDialogLines = 12

// maxDialogBody caps a dialog's "body" block.
const maxDialogBody = 24

// optionWrapIndent is the indentation at or beyond which a line under an option
// is a wrapped label continuation rather than the option's description.
const optionWrapIndent = 6

// modeWords maps a footer phrase to the permission mode it reports. The manual
// phrase reports the default mode.
var modeWords = []struct {
	phrase string
	mode   string
}{
	{"manual mode on", "default"},
	{"accept edits on", "acceptEdits"},
	{"plan mode on", "plan"},
	{"auto mode on", "auto"},
	{"bypass permissions on", "bypassPermissions"},
}

// effortWords are the effort levels reported next to "/effort".
var effortWords = map[string]bool{
	"low": true, "medium": true, "high": true, "xhigh": true, "max": true,
}

var (
	// optionRE matches a numbered dialog option. The ❯ marker (when present)
	// marks the selected one.
	optionRE = regexp.MustCompile(`^\s*(❯\s*)?([0-9]+)\.\s+(.+)$`)
	// statusRE matches a live spinner line: a leading activity glyph, a space
	// and some text. ⏺ (a tool/message bullet) is deliberately not a match.
	statusRE = regexp.MustCompile(`^[·✢✳✶✻✽*]\s+\S`)
)

// ParseScreen reads the visible screen rows a mirror renders into the live
// state the chat shows. It never panics: a nil or empty slice is accepted and
// short or odd lines are ignored. It is ParseScreenMarked without screen marks.
func ParseScreen(lines []string) Screen {
	return ParseScreenMarked(lines, nil)
}

// ParseScreenMarked is ParseScreen with the per-rune marks a mirror reports:
// marked[row][i] is true when the i-th rune of lines[row] sits in a cell drawn
// with a non-default background or in reverse video. The marks tell which chip
// of a question dialog is active. A nil or short marked leaves every tab
// inactive, which is what ParseScreen does (spec 71 REQ-WC-021).
func ParseScreenMarked(lines []string, marked [][]bool) Screen {
	// A wide terminal draws Claude Code's side panel to the right of the
	// conversation; cut it off before anything reads a line so its text does
	// not leak into labels, titles or descriptions (spec 71 REQ-WC-021).
	lines, marked = cutSidePanel(lines, marked)

	var s Screen

	recent := lastNonEmpty(lines, footerLines)
	s.Mode = parseMode(recent)
	s.Working = containsAny(recent, "esc to interrupt")
	s.Effort = parseEffort(lines)

	boxTop, boxMid, hasBox := findInputBox(lines)
	if hasBox {
		s.Input, s.InputEmpty = parseInput(lines[boxMid])
	} else {
		s.Input, s.InputEmpty = "", false
	}

	// A dialog replaces the input box; while one is open there is no input.
	var firstOpt int
	s.Dialog, firstOpt = parseDialogWithStart(lines, marked)
	if s.Dialog != nil {
		s.Input, s.InputEmpty = "", false
		var hasBashBox bool
		s.Command, s.WorkingDir, s.CutOff, hasBashBox = parseBashCommandBoxAt(lines, firstOpt)
		if !hasBashBox && s.Command == "" {
			tool, path, fileCut := parseFilePermission(s.Dialog)
			s.ToolName, s.Path = tool, path
			s.CutOff = s.CutOff || fileCut
			if s.ToolName == "" && s.Dialog.Kind == "permission" && !isClaudeTrustDialog(s.Dialog) {
				s.CutOff = true
			}
		}
	}

	if s.Working {
		limit := len(lines)
		if hasBox {
			limit = boxTop
		}
		s.Status = parseStatus(lines[:limit])
	}
	return s
}

// parseBashCommandBox reads the full boxed command, joining its lines with
// newlines so separate commands shown on separate rows are never merged into
// one. It reports cutOff when the box's closing rule is missing or the text
// carries a truncation marker.
func parseBashCommandBox(lines []string) (command string, cutOff bool) {
	cmd, _, cut, _ := parseBashCommandBoxAt(lines, len(lines))
	return cmd, cut
}

// claudeRunsInValue reads the directory of a Claude Code "Runs in" row.
func claudeRunsInValue(row string) (string, bool) {
	t := strings.TrimSpace(row)
	if t == "Runs in" {
		return "", true
	}
	if rest, ok := strings.CutPrefix(t, "Runs in "); ok {
		return strings.TrimSpace(rest), true
	}
	return "", false
}

// parseBashCommandBoxAt reads the Bash command box above limit (the first
// option row of the active dialog). It finds the outer "Bash command" header
// and the closing rule directly above the dialog question, so inner rule lines
// or fake dialog text inside the command itself stay part of the command. A
// trailing "Runs in <folder>" row after the command is the working directory;
// when it is shortened or wrapped the box is cut off.
func parseBashCommandBoxAt(lines []string, limit int) (command, workingDir string, cutOff, found bool) {
	if limit <= 0 || limit > len(lines) {
		limit = len(lines)
	}
	header := findBashCommandHeader(lines, limit)
	if header < 0 {
		return "", "", false, false
	}
	first := -1
	for j := header + 1; j < limit; j++ {
		if isRule(lines[j]) {
			first = j
			break
		}
	}
	if first < 0 {
		return "", "", true, true
	}
	closeRule := -1
	for j := limit - 1; j > first; j-- {
		if isRule(lines[j]) {
			closeRule = j
			break
		}
	}
	end := limit
	if closeRule > first {
		end = closeRule
		if limit < len(lines) && !validPostBashBoxLines(lines[closeRule+1:limit]) {
			cutOff = true
		}
	} else {
		cutOff = true
	}
	var rows []string
	for j := first + 1; j < end; j++ {
		if t := strings.TrimSpace(lines[j]); t != "" {
			rows = append(rows, t)
		}
	}
	runsIn := -1
	if len(rows) >= 2 {
		if _, ok := claudeRunsInValue(rows[len(rows)-1]); ok {
			runsIn = len(rows) - 1
		}
	}
	if runsIn < 0 && len(rows) >= 2 {
		for i := 1; i < len(rows); i++ {
			if _, ok := claudeRunsInValue(rows[i]); ok {
				cutOff = true
				break
			}
		}
	}
	if runsIn >= 0 {
		workingDir, _ = claudeRunsInValue(rows[runsIn])
		if workingDir == "" || CutOffText(workingDir) || strings.Contains(workingDir, "...") {
			cutOff = true
		}
	}
	var parts []string
	for i, row := range rows {
		if i == runsIn {
			continue
		}
		parts = append(parts, row)
	}
	command = strings.Join(parts, "\n")
	if strings.TrimSpace(command) == "" || CutOffText(command) {
		cutOff = true
	}
	return command, workingDir, cutOff, true
}

func findBashCommandHeader(lines []string, limit int) int {
	firstNonEmpty := -1
	for i := 0; i < limit; i++ {
		if strings.TrimSpace(lines[i]) != "" {
			firstNonEmpty = i
			break
		}
	}
	fallback := -1
	for i := 0; i < limit; i++ {
		if strings.TrimSpace(lines[i]) != "Bash command" {
			continue
		}
		if fallback < 0 {
			fallback = i
		}
		if i == firstNonEmpty {
			return i
		}
		for k := i - 1; k >= 0; k-- {
			if strings.TrimSpace(lines[k]) == "" {
				continue
			}
			if isInputRule(lines[k]) || isRule(lines[k]) {
				return i
			}
			break
		}
	}
	return fallback
}

// validPostBashBoxLines checks that only the dialog question ("Do you want to
// ...?") and at most one glitched v2.1.330 summary row sit between the closing
// rule of a Bash command box and the bottom options.
func validPostBashBoxLines(rows []string) bool {
	var nonEmpty []string
	for _, r := range rows {
		if t := strings.TrimSpace(r); t != "" {
			nonEmpty = append(nonEmpty, t)
		}
	}
	if len(nonEmpty) == 0 {
		return false
	}
	if !strings.HasPrefix(strings.ToLower(nonEmpty[0]), "do you want") {
		return false
	}
	return len(nonEmpty) <= 2
}

func isClaudeTrustDialog(d *Dialog) bool {
	if d == nil {
		return false
	}
	for _, opt := range d.Options {
		lower := strings.ToLower(strings.TrimSpace(opt.Label))
		if strings.Contains(lower, "i trust this ") || strings.Contains(lower, "trust the files in this folder") {
			return true
		}
	}
	lower := strings.ToLower(strings.TrimSpace(d.Title))
	return strings.Contains(lower, "trust this folder") || strings.Contains(lower, "trust this repository") ||
		strings.Contains(lower, "project you created or one you trust")
}

var (
	// editTitleRE matches Claude Code's file edit permission question.
	editTitleRE = regexp.MustCompile(`(?i)^do you want to (?:make this edit to|apply this edit to|edit)\s+(.+?)\?$`)
	// writeTitleRE matches Claude Code's file create, write and overwrite
	// permission questions.
	writeTitleRE = regexp.MustCompile(`(?i)^do you want to (?:create|write|overwrite)\s+(.+?)\?$`)
)

// parseFilePermission reads the tool and target path of a Claude Code file
// permission dialog from its box header first and falls back to the question
// title. A Claude Code question names only the file's base name while the box
// header carries the path the tool was called with; the header must win, and a
// bare name that appears only in the question is not a known path.
func parseFilePermission(d *Dialog) (toolName, path string, cutOff bool) {
	if d == nil {
		return "", "", false
	}
	lines := append(append([]string{}, d.Lines...), d.Body...)
	if tool, p, cut, ok := parseFilePermissionBox(lines); ok {
		return tool, p, cut
	}
	title := strings.TrimSpace(d.Title)
	if m := editTitleRE.FindStringSubmatch(title); m != nil {
		p := cleanTitlePath(m[1])
		if strings.EqualFold(p, "this notebook") {
			return "NotebookEdit", "", false
		}
		if isBareTitlePath(p) {
			return "Edit", "", false
		}
		return "Edit", p, CutOffText(p)
	}
	if m := writeTitleRE.FindStringSubmatch(title); m != nil {
		p := cleanTitlePath(m[1])
		if isBareTitlePath(p) {
			return "Write", "", false
		}
		return "Write", p, CutOffText(p)
	}
	return "", "", false
}

func isBareTitlePath(p string) bool {
	return p != "" && !strings.ContainsAny(p, "/\\")
}

func parseFilePermissionBox(lines []string) (tool, path string, cutOff, ok bool) {
	for i, line := range lines {
		label := trimDialogPath(line)
		lower := strings.ToLower(label)
		tool = ""
		rest := ""
		switch {
		case lower == "edit file" || lower == "edit file:":
			tool = "Edit"
		case strings.HasPrefix(lower, "edit file: ") || strings.HasPrefix(lower, "edit file "):
			tool, rest = "Edit", strings.TrimSpace(label[len("edit file"):])
		case lower == "write file" || lower == "write file:" || lower == "create file" || lower == "create file:" || lower == "overwrite file" || lower == "overwrite file:":
			tool = "Write"
		case strings.HasPrefix(lower, "write file: ") || strings.HasPrefix(lower, "write file "):
			tool, rest = "Write", strings.TrimSpace(label[len("write file"):])
		case strings.HasPrefix(lower, "create file: ") || strings.HasPrefix(lower, "create file "):
			tool, rest = "Write", strings.TrimSpace(label[len("create file"):])
		case strings.HasPrefix(lower, "overwrite file: ") || strings.HasPrefix(lower, "overwrite file "):
			tool, rest = "Write", strings.TrimSpace(label[len("overwrite file"):])
		case lower == "edit notebook" || lower == "edit notebook:":
			tool = "NotebookEdit"
		case strings.HasPrefix(lower, "edit notebook: ") || strings.HasPrefix(lower, "edit notebook "):
			tool, rest = "NotebookEdit", strings.TrimSpace(label[len("edit notebook"):])
		}
		if tool == "" {
			continue
		}
		if rest = strings.TrimLeft(rest, ": "); rest != "" {
			p := trimDialogPath(rest)
			return tool, p, CutOffText(p), true
		}
		for j := i + 1; j < len(lines); j++ {
			cand := strings.TrimSpace(lines[j])
			if cand == "" || isRule(cand) || strings.HasPrefix(cand, "Tip:") {
				continue
			}
			p := trimDialogPath(cand)
			if p == "" {
				continue
			}
			return tool, p, CutOffText(p), true
		}
		return tool, "", false, true
	}
	return "", "", false, false
}

func trimDialogPath(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimLeft(s, "│┃▏▎▍▌▋▊▉ ")
	s = strings.TrimRight(s, "│┃ ")
	s = strings.TrimSpace(s)
	if len(s) >= 2 {
		if (s[0] == '`' && s[len(s)-1] == '`') || (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			s = s[1 : len(s)-1]
		}
	}
	return strings.TrimSpace(s)
}

func cleanTitlePath(p string) string {
	p = trimDialogPath(p)
	lower := strings.ToLower(p)
	for _, prefix := range []string{"a new file at ", "new file at ", "the file ", "a new file ", "a file "} {
		if strings.HasPrefix(lower, prefix) {
			return trimDialogPath(p[len(prefix):])
		}
	}
	return p
}

// CutOffText reports whether text read from a screen was cut off. Terminal
// UIs mark truncated text with an ellipsis character or a truncation phrase;
// three ASCII dots count unless they are a path glob such as "./...".
func CutOffText(s string) bool {
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		if strings.Contains(t, "…") {
			return true
		}
		lower := strings.ToLower(t)
		if strings.Contains(lower, "elided") || strings.Contains(lower, "truncated") || strings.Contains(lower, "more segment") {
			return true
		}
		if strings.HasSuffix(t, "...") && !strings.HasSuffix(t, "/...") {
			return true
		}
	}
	return false
}

// lastNonEmpty returns up to n of the last non-empty lines, bottom-first.
func lastNonEmpty(lines []string, n int) []string {
	var out []string
	for i := len(lines) - 1; i >= 0 && len(out) < n; i-- {
		if strings.TrimSpace(lines[i]) != "" {
			out = append(out, lines[i])
		}
	}
	return out
}

func containsAny(lines []string, sub string) bool {
	for _, l := range lines {
		if strings.Contains(l, sub) {
			return true
		}
	}
	return false
}

// parseMode reads the permission mode from the footer, newest line first. No
// known phrase means the footer is hidden, so the mode is unknown ("") rather
// than default.
func parseMode(recent []string) string {
	for _, l := range recent {
		for _, mw := range modeWords {
			if strings.Contains(l, mw.phrase) {
				return mw.mode
			}
		}
	}
	return ""
}

// parseEffort reads the effort word from a "◐ medium · /effort" footer.
func parseEffort(lines []string) string {
	for _, line := range lines {
		i := strings.Index(line, "/effort")
		if i < 0 {
			continue
		}
		pre := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(line[:i]), "·"))
		fields := strings.Fields(pre)
		if len(fields) == 0 {
			continue
		}
		if last := fields[len(fields)-1]; effortWords[last] {
			return last
		}
	}
	return ""
}

// parseStatus returns the last live spinner line at or above the given rows.
func parseStatus(lines []string) string {
	for i := len(lines) - 1; i >= 0; i-- {
		if t := strings.TrimSpace(lines[i]); statusRE.MatchString(t) {
			return t
		}
	}
	return ""
}

// findInputBox locates the chat input box: a "─" rule, a line whose first rune
// is ❯, then another "─" rule. It returns the box's top rule index and the
// input line index. The last match wins.
func findInputBox(lines []string) (top, mid int, ok bool) {
	top, mid = -1, -1
	for i := 0; i+2 < len(lines); i++ {
		if !isInputRule(lines[i]) || !isInputRule(lines[i+2]) {
			continue
		}
		if !startsPrompt(lines[i+1]) {
			continue
		}
		top, mid, ok = i, i+1, true
	}
	return top, mid, ok
}

// parseInput reads the typed text of an input line. The text starts after the
// ❯ marker and its single following space. It is empty when there is nothing
// after the marker, when it holds the "Try …" placeholder, or when it is a dim
// suggestion (the marker is followed by another space).
func parseInput(line string) (text string, empty bool) {
	t := strings.TrimLeftFunc(line, unicode.IsSpace)
	if !strings.HasPrefix(t, "❯") {
		return "", true
	}
	rest := t[len("❯"):]
	if rest != "" {
		if r, size := utf8.DecodeRuneInString(rest); unicode.IsSpace(r) {
			rest = rest[size:]
		}
	}
	if rest == "" || strings.HasPrefix(rest, `Try "`) {
		return "", true
	}
	if r, _ := utf8.DecodeRuneInString(rest); unicode.IsSpace(r) {
		return "", true
	}
	return strings.TrimRightFunc(rest, unicode.IsSpace), false
}

// rawOption is a numbered option line before labels are finalized.
type rawOption struct {
	idx      int
	selected bool
	key      string
	label    string
	indent   int
	labelCol int // column where the label text, after any checkbox marker, starts
}

func matchOption(line string) (rawOption, bool) {
	loc := optionRE.FindStringSubmatchIndex(line)
	if loc == nil {
		return rawOption{}, false
	}
	label := strings.TrimRightFunc(line[loc[6]:loc[7]], unicode.IsSpace)
	stripped, _, _ := parseOptionLabel(label)
	labelCol := utf8.RuneCountInString(line[:loc[6]])
	if len(stripped) <= len(label) {
		labelCol += utf8.RuneCountInString(label) - utf8.RuneCountInString(stripped)
	}
	return rawOption{
		selected: loc[2] >= 0,
		key:      line[loc[4]:loc[5]],
		label:    label,
		indent:   leadingIndent(line),
		labelCol: labelCol,
	}, true
}

// parseDialogWithStart finds the dialog shown near the bottom of the screen, if
// any. It collects every candidate numbered block, drops the ones that sit
// above an input box (a dialog replaces the input box), then prefers the block
// that carries the ❯ cursor. With no marked block it takes the last one, but
// only when a hint line or a permission title marks it as a real dialog;
// otherwise it falls back to an unnumbered list (the trust prompt).
func parseDialogWithStart(lines []string, marked [][]bool) (*Dialog, int) {
	if len(lines) == 0 {
		return nil, -1
	}
	start := len(lines) - dialogScope
	if start < 0 {
		start = 0
	}
	var opts []rawOption
	for i := start; i < len(lines); i++ {
		if o, ok := matchOption(lines[i]); ok {
			o.idx = i
			opts = append(opts, o)
		}
	}
	if len(opts) == 0 {
		return parseUnnumbered(lines, start), -1
	}
	boxTop, _, hasBox := findInputBox(lines)
	blocks := candidateDialogs(groupOptions(lines, opts), boxTop, hasBox)
	if len(blocks) == 0 {
		return parseUnnumbered(lines, start), -1
	}
	last := blocks[len(blocks)-1]
	_, title := findTitle(lines, last[0].idx)
	if blockHasCursor(last) || dialogHint(lines, last) || strings.HasPrefix(title, "Do you want") {
		return buildDialog(lines, last, marked), last[0].idx
	}
	for b := len(blocks) - 2; b >= 0; b-- {
		if blockHasCursor(blocks[b]) && dialogHint(lines, blocks[b]) {
			return buildDialog(lines, blocks[b], marked), blocks[b][0].idx
		}
	}
	return parseUnnumbered(lines, start), -1
}

// candidateDialogs keeps the option runs that could be a dialog: two or more
// options with no input box below the run. A numbered run above an input box is
// part of a reply, not a dialog, because a dialog replaces the input box.
func candidateDialogs(groups [][]rawOption, boxTop int, hasBox bool) [][]rawOption {
	blocks := make([][]rawOption, 0, len(groups))
	for _, g := range groups {
		if len(g) < 2 {
			continue
		}
		if hasBox && boxTop > g[len(g)-1].idx {
			continue
		}
		blocks = append(blocks, g)
	}
	return blocks
}

// blockHasCursor reports whether any option of a run carries the ❯ marker.
func blockHasCursor(group []rawOption) bool {
	for _, o := range group {
		if o.selected {
			return true
		}
	}
	return false
}

// dialogHint reports whether a run is followed by a dialog hint: one of the
// four lines after it, or one of the screen's last three rows.
func dialogHint(lines []string, group []rawOption) bool {
	end := group[len(group)-1].idx
	for i := end + 1; i <= end+4 && i < len(lines); i++ {
		if isHintLine(lines[i]) {
			return true
		}
	}
	for i := len(lines) - 3; i < len(lines); i++ {
		if i >= 0 && isHintLine(lines[i]) {
			return true
		}
	}
	return false
}

// isHintLine reports whether a line is a dialog hint that names a key.
func isHintLine(line string) bool {
	return containsHint([]string{line}, "esc to cancel") ||
		containsHint([]string{line}, "enter to select") ||
		containsHint([]string{line}, "enter to confirm")
}

// containsHint reports whether a line holds a key hint, given in lower case.
// Claude Code writes the same hint as "Enter to confirm" in one version and
// "enter to confirm" in another.
func containsHint(lines []string, hint string) bool {
	for _, l := range lines {
		if strings.Contains(strings.ToLower(l), hint) {
			return true
		}
	}
	return false
}

// groupOptions splits option lines into runs. Two options belong to the same
// run when the lines between them are rule lines or are indented deeper than
// the run's shallowest option (wrapped labels and descriptions); a blank or
// shallower line starts a new run.
func groupOptions(lines []string, opts []rawOption) [][]rawOption {
	var groups [][]rawOption
	for i := 0; i < len(opts); {
		g := []rawOption{opts[i]}
		j := i + 1
		for j < len(opts) && optionsConnected(lines, g, opts[j].idx) {
			g = append(g, opts[j])
			j++
		}
		groups = append(groups, g)
		i = j
	}
	return groups
}

func optionsConnected(lines []string, group []rawOption, nextIdx int) bool {
	from := group[len(group)-1].idx
	base := group[0].indent
	for _, o := range group {
		if o.indent < base {
			base = o.indent
		}
	}
	for i := from + 1; i < nextIdx && i < len(lines); i++ {
		if isRule(lines[i]) {
			continue
		}
		t := strings.TrimSpace(lines[i])
		if t == "" {
			return false
		}
		// A keyless "Next"/"Submit" row ends the run: the options after it
		// (across the rule, e.g. "Chat about this") are its tail, not more
		// numbered options.
		if isNextKey(t) {
			return false
		}
		if leadingIndent(lines[i]) <= base {
			return false
		}
	}
	return true
}

// isNextKey reports whether a line is the keyless "Next"/"Submit" row Claude
// Code prints at the end of a multi-select option list.
func isNextKey(t string) bool {
	switch strings.ToLower(t) {
	case "next", "submit":
		return true
	}
	return false
}

func buildDialog(lines []string, group []rawOption, marked [][]bool) *Dialog {
	firstOpt := group[0].idx
	// A question can carry a preview box beside its options. Cut every line
	// that runs into the box at its left edge, and keep the box's inner text.
	var preview string
	if col, inner, ok := findPreviewBox(lines, firstOpt); ok {
		lines = cutDialogColumns(lines, col, firstOpt)
		group = rematchOptions(lines, group)
		firstOpt = group[0].idx
		preview = inner
	}
	titleIdx, title := findTitle(lines, firstOpt)
	var tabs []DialogTab
	tabRow := false
	var summary []string
	if chipsIdx, spans := findChips(lines, firstOpt); chipsIdx >= 0 {
		tabRow = isTabRow(lines[chipsIdx])
		if len(spans) > 0 {
			tabs = chipTabs(spans, markRow(marked, chipsIdx))
		}
		// A chips line names a question dialog: its title is the first line
		// under the chips, not the nearest "?" line.
		if ti, tt := titleBelowChips(lines, chipsIdx, firstOpt); ti >= 0 {
			titleIdx, title = ti, tt
		}
		// The v2.1.339 review page lists the answers instead of a title.
		if tabRow {
			if entries, ok := submitSummary(lines, chipsIdx, firstOpt); ok {
				title, summary = "Review your answers", entries
			}
		}
	}
	question := tabRow || len(tabs) > 0 || questionOptions(lines, group)
	opts := buildOptions(lines, group, title, question)
	if len(opts) < 2 {
		return nil
	}
	kind := dialogKind(lines, title, titleIdx, firstOpt)
	if question {
		kind = "question"
	}
	body := dialogBody(lines, titleIdx, firstOpt)
	if summary != nil {
		body = summary
	}
	return &Dialog{
		Kind:    kind,
		Title:   title,
		Lines:   dialogLines(lines, titleIdx, firstOpt),
		Body:    body,
		Tabs:    tabs,
		Options: opts,
		Preview: preview,
		Multi:   hasCheckboxOption(group),
	}
}

// isTabRow reports whether a line is the v2.1.339 "Ask" tab row (a chip list
// or the single-question "Ask · Header").
func isTabRow(line string) bool {
	_, ok := parseTabRow(line)
	return ok
}

// questionOptions reports whether a run names a question dialog: a checkbox
// option, a "Type something" free-text row, or a "switch"/"toggle" hint.
func questionOptions(lines []string, group []rawOption) bool {
	if hasCheckboxOption(group) {
		return true
	}
	for _, o := range group {
		if strings.HasPrefix(o.label, "Type something") {
			return true
		}
	}
	return containsAny(lines, "←/→ to switch") || containsHint(lines, "space to toggle")
}

// summaryRE matches a v2.1.339 review page's "Header:  value" answer line.
var summaryRE = regexp.MustCompile(`^\s*[^:\s][^:]*:[ ]{2,}\S`)

// submitSummary reads the answered questions below a v2.1.339 review page's tab
// row: consecutive "Header:  value" lines between the row and the first option.
// ok is false unless every such line matches, so a plain title is never taken
// for a summary.
func submitSummary(lines []string, chipsIdx, firstOpt int) ([]string, bool) {
	var out []string
	for i := chipsIdx + 1; i < firstOpt && i < len(lines); i++ {
		t := strings.TrimSpace(lines[i])
		if t == "" || isRule(lines[i]) {
			continue
		}
		if !summaryRE.MatchString(lines[i]) {
			return nil, false
		}
		out = append(out, t)
	}
	if len(out) == 0 {
		return nil, false
	}
	return out, true
}

// hasCheckboxOption reports whether any option of a run carries a bracketed
// checkbox marker, which makes the dialog a multi-select question.
func hasCheckboxOption(group []rawOption) bool {
	for _, o := range group {
		if _, _, checkbox := parseOptionLabel(o.label); checkbox {
			return true
		}
	}
	return false
}

// findChips finds the chips line of a question dialog: a line above the first
// option, inside the dialog box (before its top rule), that carries ☐/☒/✔
// chips or a v2.1.339 "Ask" tab row. It returns the line index and the chips it
// holds, or -1.
func findChips(lines []string, firstOpt int) (int, []chipSpan) {
	for i := firstOpt - 1; i >= 0; i-- {
		if isRule(lines[i]) {
			return -1, nil
		}
		if spans, ok := parseTabRow(lines[i]); ok {
			return i, spans
		}
		if spans, ok := parseChipsLine(lines[i]); ok {
			return i, spans
		}
	}
	return -1, nil
}

// parseTabRow reads the v2.1.339 question tab row: "Ask" followed by chips
// separated by two or more spaces, a finished chip carrying a trailing " ✔".
// The single-question header "Ask · Layout" carries no chips and returns an
// empty, non-nil result. Each chip keeps the rune span it occupies in the line.
func parseTabRow(line string) ([]chipSpan, bool) {
	trimmed := strings.TrimLeftFunc(line, unicode.IsSpace)
	if trimmed != "Ask" && !strings.HasPrefix(trimmed, "Ask ") {
		return nil, false
	}
	rest := trimmed[len("Ask"):]
	if strings.HasPrefix(rest, " ·") {
		return nil, true
	}
	runes := []rune(line)
	i := leadingIndent(line) + utf8.RuneCountInString("Ask")
	var spans []chipSpan
	for i < len(runes) {
		for i < len(runes) && unicode.IsSpace(runes[i]) {
			i++
		}
		if i >= len(runes) {
			break
		}
		start := i
		j := start
		for j < len(runes) {
			if !unicode.IsSpace(runes[j]) {
				j++
				continue
			}
			k := j
			for k < len(runes) && unicode.IsSpace(runes[k]) {
				k++
			}
			if k-j >= 2 {
				break
			}
			// A single space stays inside the chip, as in "Toppings ✔".
			j = k
		}
		seg := string(runes[start:j])
		tab := DialogTab{Label: strings.TrimSpace(seg)}
		if strings.HasSuffix(seg, " ✔") {
			tab.Label = strings.TrimSpace(strings.TrimSuffix(seg, " ✔"))
			tab.Done = true
		}
		spans = append(spans, chipSpan{tab: tab, start: start, end: j})
		i = j
	}
	return spans, true
}

// titleBelowChips returns the first non-empty line between a chips line and the
// first option: the title of a question dialog. The index is -1 when there is
// none.
func titleBelowChips(lines []string, chipsIdx, firstOpt int) (int, string) {
	for i := chipsIdx + 1; i < firstOpt && i < len(lines); i++ {
		if isRule(lines[i]) {
			continue
		}
		if t := strings.TrimSpace(lines[i]); t != "" {
			return i, t
		}
	}
	return -1, ""
}

// chipSpan is one chip of a question dialog's tab row together with the rune
// span it occupies in the chips line: start is the index of its ☐/☒/✔ marker
// and end is one past the last rune of its label. The span lets the parser tell
// which chip a background mark falls in (spec 71 REQ-WC-021).
type chipSpan struct {
	tab        DialogTab
	start, end int
}

// parseChipsLine reads a question dialog's chips row into its chips: each chip
// is a ☐/☒/✔ marker followed by its label, and the arrows "←"/"→" that may wrap
// the row are not labels. Each chip keeps the rune span it occupies in the line,
// from its marker through the end of its label. ok is false when the line
// carries no chip.
func parseChipsLine(line string) ([]chipSpan, bool) {
	if !strings.ContainsAny(line, "☐☒✔") {
		return nil, false
	}
	var spans []chipSpan
	base := 0 // rune index in line where rest begins
	rest := line
	for {
		i := strings.IndexAny(rest, "☐☒✔")
		if i < 0 {
			break
		}
		// start is the marker's rune index in line; after begins one rune later.
		start := base + utf8.RuneCountInString(rest[:i])
		marker, size := utf8.DecodeRuneInString(rest[i:])
		after := rest[i+size:]
		afterBase := start + 1
		end := strings.IndexAny(after, "☐☒✔←→")
		seg := after
		if end >= 0 {
			seg = after[:end]
		}
		spans = append(spans, chipSpan{
			tab: DialogTab{
				Label: strings.TrimSpace(seg),
				Done:  marker == '✔' || marker == '☒',
			},
			start: start,
			end:   afterBase + labelRunes(seg),
		})
		if end < 0 {
			break
		}
		base = afterBase + utf8.RuneCountInString(seg)
		rest = after[end:]
	}
	return spans, true
}

// labelRunes is the number of runes a chip's segment contributes to its label:
// its length with the trailing whitespace between it and the next chip removed.
func labelRunes(seg string) int {
	return utf8.RuneCountInString(strings.TrimRightFunc(seg, unicode.IsSpace))
}

// chipTabs turns parsed chips into dialog tabs and marks the first chip whose
// span falls in a marked cell as active. At most one tab is active (spec 71
// REQ-WC-021).
func chipTabs(spans []chipSpan, row []bool) []DialogTab {
	tabs := make([]DialogTab, 0, len(spans))
	active := false
	for _, sp := range spans {
		tab := sp.tab
		if !active && spanMarked(sp, row) {
			tab.Active = true
			active = true
		}
		tabs = append(tabs, tab)
	}
	return tabs
}

// spanMarked reports whether any rune of a chip's span sits in a marked cell.
func spanMarked(sp chipSpan, row []bool) bool {
	for i := sp.start; i < sp.end && i < len(row); i++ {
		if i >= 0 && row[i] {
			return true
		}
	}
	return false
}

// markRow returns the marks of one line, or nil when marked does not cover it.
func markRow(marked [][]bool, idx int) []bool {
	if idx < 0 || idx >= len(marked) {
		return nil
	}
	return marked[idx]
}

// parseOptionLabel strips a leading multi-select marker from an option label.
// checkbox reports whether the marker is one of the bracketed checkboxes
// ("[ ]", "[✔]", "[x]", "[X]") that make an option a checkbox, and checked
// whether the box is ticked. The bare glyph markers ("☒", "☐ ", "✔ ") are
// stripped too but do not mark the dialog as multi-select on their own.
func parseOptionLabel(label string) (text string, checked, checkbox bool) {
	for _, m := range []string{"[✔]", "[x]", "[X]"} {
		if rest, ok := strings.CutPrefix(label, m); ok {
			return strings.TrimSpace(rest), true, true
		}
	}
	if rest, ok := strings.CutPrefix(label, "[ ]"); ok {
		return strings.TrimSpace(rest), false, true
	}
	for _, m := range []string{"☒", "✔ "} {
		if rest, ok := strings.CutPrefix(label, m); ok {
			return strings.TrimSpace(rest), true, false
		}
	}
	if rest, ok := strings.CutPrefix(label, "☐ "); ok {
		return strings.TrimSpace(rest), false, false
	}
	return label, false, false
}

// findTitle returns the nearest line above the first option that ends with "?",
// else the nearest non-empty line, joined with the lines its text wraps onto.
// The index is -1 when there is none.
func findTitle(lines []string, firstOpt int) (int, string) {
	idx := -1
	for i := firstOpt - 1; i >= 0; i-- {
		if t := strings.TrimSpace(lines[i]); strings.HasSuffix(t, "?") {
			idx = i
			break
		}
	}
	if idx < 0 {
		for i := firstOpt - 1; i >= 0; i-- {
			if t := strings.TrimSpace(lines[i]); t != "" {
				idx = i
				break
			}
		}
	}
	if idx < 0 {
		return -1, ""
	}
	return joinWrappedTitle(lines, idx)
}

// joinWrappedTitle joins the lines a wrapped title spans. Starting at the title
// line it takes up to three lines directly above that share the title's
// indentation, are non-empty, are not rule lines and do not end a sentence, and
// prepends them with a space.
func joinWrappedTitle(lines []string, idx int) (int, string) {
	title := strings.TrimSpace(lines[idx])
	indent := leadingIndent(lines[idx])
	top := idx
	for n := 0; n < 3 && top-1 >= 0; n++ {
		prev := lines[top-1]
		t := strings.TrimSpace(prev)
		if t == "" || isRule(prev) || leadingIndent(prev) != indent {
			break
		}
		if strings.HasSuffix(t, ".") || strings.HasSuffix(t, "?") ||
			strings.HasSuffix(t, ":") || strings.HasSuffix(t, "!") {
			break
		}
		title = t + " " + title
		top--
	}
	return top, title
}

// buildOptions finalizes a run's options: it strips any multi-select marker,
// joins wrapped label continuations, keeps a question option's description,
// marks a selection, and repairs the permission prompt whose "1. Yes" was
// overwritten by a render glitch.
func buildOptions(lines []string, group []rawOption, title string, question bool) []DialogOption {
	extra, extraIdx := unnumberedOptions(lines, group)
	opts := make([]DialogOption, 0, len(group))
	for gi, o := range group {
		label, checked, checkbox := parseOptionLabel(o.label)
		opt := DialogOption{Key: o.key, Label: label, Selected: o.selected, Checked: checked}
		hasNext := gi+1 < len(group)
		end := len(lines)
		if hasNext {
			end = group[gi+1].idx
		}
		labelDone := false
		for i := o.idx + 1; i < end && i < len(lines); i++ {
			if extraIdx[i] {
				break
			}
			if isRule(lines[i]) {
				continue
			}
			t := strings.TrimSpace(lines[i])
			if t == "" {
				continue
			}
			indent := leadingIndent(lines[i])
			// A description sits at the option's label column. A question's
			// plain option and a checkbox option both align it under the label
			// text, so it must go to Description and never be joined into the
			// label. A wrapped permission/plan label starts there too, hence the
			// question-only test.
			if !labelDone && hasNext && (checkbox || question) && indent == o.labelCol {
				opt.Description = strings.TrimSpace(opt.Description + " " + t)
				continue
			}
			if !labelDone && hasNext && indent >= optionWrapIndent {
				opt.Label = strings.TrimSpace(opt.Label + " " + t)
				continue
			}
			if !labelDone && indent > o.indent {
				opt.Description = strings.TrimSpace(opt.Description + " " + t)
				continue
			}
			labelDone = true
		}
		opts = append(opts, opt)
	}
	if len(opts) == 0 {
		return opts
	}
	anySelected := false
	for _, o := range opts {
		if o.Selected {
			anySelected = true
			break
		}
	}
	// A keyless row can carry the selection, as when the ❯ cursor sits on the
	// "Next" row.
	for _, o := range extra {
		anySelected = anySelected || o.Selected
	}
	// A glitch in the permission prompt can overwrite the "1. Yes" line and
	// leave only options 2, 3, 4. Put the missing option back; it is selected
	// when the visible options are not.
	if opts[0].Key == "2" && strings.HasPrefix(title, "Do you want") {
		opts = append([]DialogOption{{Key: "1", Label: "Yes", Selected: !anySelected}}, opts...)
		anySelected = anySelected || opts[0].Selected
	}
	// With no marker anywhere, the first option is the selection.
	if !anySelected {
		opts[0].Selected = true
	}
	opts = append(opts, extra...)
	return opts
}

// unnumberedOptions returns the keyless option lines that follow the last
// numbered option of a dialog: either the "Next"/"Submit" row printed right
// under the last option before the rule, or a line at the option text column
// after the rule, such as "Chat about this". The set of their line indices is
// returned so the description scan can stop there.
func unnumberedOptions(lines []string, group []rawOption) ([]DialogOption, map[int]bool) {
	if len(group) == 0 {
		return nil, nil
	}
	col := optionContentColumn(group)
	lastIndent := group[len(group)-1].indent
	sawRule := false
	var out []DialogOption
	idx := make(map[int]bool)
	for i := group[len(group)-1].idx + 1; i < len(lines); i++ {
		if isHintLine(lines[i]) {
			break
		}
		t := strings.TrimSpace(lines[i])
		if t == "" {
			continue
		}
		if isRule(lines[i]) {
			sawRule = true
			continue
		}
		indent := leadingIndent(lines[i])
		label, labelCol, atCursor := keylessOption(lines[i], indent)
		if !sawRule {
			// Before the rule, only the keyless "Next"/"Submit" row, indented
			// under the last option, is an option. The row can carry the ❯
			// cursor; its label then starts past the cursor, at the column a
			// bare row's text occupies.
			if !isNextKey(label) || labelCol <= lastIndent {
				continue
			}
			out = append(out, DialogOption{Key: "", Label: label, Selected: atCursor})
			idx[i] = true
			continue
		}
		if labelCol != col {
			continue
		}
		text := optionText(lines[i])
		if atCursor {
			text = strings.TrimSpace(strings.TrimPrefix(text, "❯"))
		}
		out = append(out, DialogOption{Key: "", Label: text, Selected: atCursor})
		idx[i] = true
	}
	return out, idx
}

// keylessOption reads a keyless option row and the column its label starts at.
// A row can carry the ❯ cursor; the cursor and the spaces after it are dropped
// from the label, and the label column counts every cell before the label, so a
// cursor row lands at the same column as the bare row it replaces.
func keylessOption(line string, indent int) (label string, labelCol int, atCursor bool) {
	t := strings.TrimLeftFunc(line, unicode.IsSpace)
	if !strings.HasPrefix(t, "❯") {
		return strings.TrimSpace(line), indent, false
	}
	rest := t[len("❯"):]
	return strings.TrimSpace(rest), indent + 1 + leadingIndent(rest), true
}

// optionText is the label of a trailing option line: a numbered line is read as
// its numbered option (the key is dropped, the line stays keyless), anything
// else as its trimmed text.
func optionText(line string) string {
	if o, ok := matchOption(line); ok {
		label, _, _ := parseOptionLabel(o.label)
		return label
	}
	return strings.TrimSpace(line)
}

// optionContentColumn is the column an option's text starts at, counting the ❯
// cursor as the two spaces it replaces.
func optionContentColumn(group []rawOption) int {
	col := -1
	for _, o := range group {
		c := o.indent
		if o.selected {
			c += 2
		}
		if col < 0 || c < col {
			col = c
		}
	}
	return col
}

// rematchOptions re-reads option lines after they were cut at the preview
// column, so the labels no longer carry the box characters.
func rematchOptions(lines []string, group []rawOption) []rawOption {
	out := make([]rawOption, 0, len(group))
	for _, o := range group {
		if o.idx >= 0 && o.idx < len(lines) {
			if m, ok := matchOption(lines[o.idx]); ok {
				m.idx = o.idx
				out = append(out, m)
				continue
			}
		}
		out = append(out, o)
	}
	return out
}

// findPreviewBox locates the preview column of a question dialog: a box whose
// top-left "┌" and bottom-left "└" sit in the same column C (C > 10) with "│"
// at C on the lines between. It returns C and the box's inner text, or ok=false.
func findPreviewBox(lines []string, start int) (int, string, bool) {
	if start < 0 {
		start = 0
	}
	for t := start; t < len(lines); t++ {
		for c, ch := range []rune(lines[t]) {
			if ch != '┌' || c <= 10 {
				continue
			}
			bottom, right, ok := boxFrame(lines, t, c)
			if !ok {
				continue
			}
			return c, boxInner(lines, t, bottom, c, right), true
		}
	}
	return 0, "", false
}

// boxFrame finds the bottom-left "└" line of a box whose top-left "┌" sits at
// (top, col), and the column of the top border's "┐". Every line between must
// carry "│" at col.
func boxFrame(lines []string, top, col int) (bottom, right int, ok bool) {
	topRunes := []rune(lines[top])
	right = -1
	for c := col + 1; c < len(topRunes); c++ {
		if topRunes[c] == '┐' {
			right = c
			break
		}
	}
	if right < 0 {
		return 0, 0, false
	}
	for i := top + 1; i < len(lines); i++ {
		r := []rune(lines[i])
		if col >= len(r) {
			return 0, 0, false
		}
		switch r[col] {
		case '│':
		case '└':
			return i, right, true
		default:
			return 0, 0, false
		}
	}
	return 0, 0, false
}

// boxInner reads the lines between a box's top and bottom borders, dropping the
// outer "│" at col and at the box's right edge, right-trimming, and removing the
// indentation the rows share.
func boxInner(lines []string, top, bottom, col, right int) string {
	rows := make([]string, 0, bottom-top-1)
	for i := top + 1; i < bottom; i++ {
		r := []rune(lines[i])
		if col >= len(r) {
			rows = append(rows, "")
			continue
		}
		rest := r[col+1:]
		if cut := right - col - 1; cut >= 0 && cut <= len(rest) {
			rest = rest[:cut]
		}
		rows = append(rows, strings.TrimRightFunc(string(rest), unicode.IsSpace))
	}
	return trimCommonIndent(rows)
}

// trimCommonIndent removes the leading whitespace every row shares and joins the
// rows with "\n".
func trimCommonIndent(rows []string) string {
	common := -1
	for _, row := range rows {
		n := 0
		for _, ch := range row {
			if ch != ' ' && ch != '\t' {
				break
			}
			n++
		}
		if common < 0 || n < common {
			common = n
		}
	}
	if common > 0 {
		for i, row := range rows {
			r := []rune(row)
			if len(r) >= common {
				rows[i] = string(r[common:])
			} else {
				rows[i] = ""
			}
		}
	}
	return strings.Join(rows, "\n")
}

// cutDialogColumns returns the lines with every dialog line at or below start
// truncated at the preview column col (a no-op for shorter lines). It stops at
// the hint line so the footer is left whole.
func cutDialogColumns(lines []string, col, start int) []string {
	out := make([]string, len(lines))
	copy(out, lines)
	if col <= 0 {
		return out
	}
	for i := start; i < len(lines); i++ {
		if isHintLine(lines[i]) {
			break
		}
		r := []rune(out[i])
		if len(r) > col {
			r = r[:col]
		}
		out[i] = strings.TrimRightFunc(string(r), unicode.IsSpace)
	}
	return out
}

// cutSidePanel removes Claude Code's right-hand side panel: a vertical "│"
// border at a fixed column with the panel's own text to its right (file names,
// rules, git hints). Every row that carries the border is truncated at the
// border column and right-trimmed, and the matching mark rows are cut the same
// way so the marks stay aligned. Rows without the border (full-width rules) are
// left alone, and with no qualifying column the input is returned unchanged
// (spec 71 REQ-WC-021).
func cutSidePanel(lines []string, marked [][]bool) ([]string, [][]bool) {
	end := sidePanelEnd(lines)
	col, ok := sidePanelColumn(lines, end)
	if !ok {
		return lines, marked
	}
	out := make([]string, len(lines))
	copy(out, lines)
	var outMarked [][]bool
	if marked != nil {
		outMarked = make([][]bool, len(marked))
		copy(outMarked, marked)
	}
	for i := 0; i < end && i < len(out); i++ {
		r := []rune(out[i])
		if col >= len(r) || r[col] != '│' {
			continue
		}
		out[i] = strings.TrimRightFunc(string(r[:col]), unicode.IsSpace)
		if outMarked != nil && i < len(outMarked) && len(outMarked[i]) > col {
			outMarked[i] = outMarked[i][:col]
		}
	}
	return out, outMarked
}

// sidePanelEnd is the first row the side panel cannot reach: the input box's
// top rule when one is present, else the row of the dialog hint line, else the
// rows above the last footerLines non-empty lines. The panel stops above the
// input box and footer, which span the full width and carry no "│".
func sidePanelEnd(lines []string) int {
	if top, _, ok := findInputBox(lines); ok {
		return top
	}
	for i := len(lines) - 1; i >= 0; i-- {
		if isHintLine(lines[i]) {
			return i
		}
	}
	n := 0
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) == "" {
			continue
		}
		n++
		if n == footerLines {
			return i
		}
	}
	return 0
}

// sidePanelColumn finds the leftmost column of the side panel's "│" border
// within the first end rows: a column past the conversation's left margin
// (index > 20) that carries "│" in at least 8 rows and in at least 60% of the
// range's non-empty rows, those rows forming one run whose gaps are at most 3
// rows. A question's preview box is excluded by the row count, and a column is
// only accepted when its border starts at least 4 rows above the dialog's first
// option. ok is false when no column qualifies.
func sidePanelColumn(lines []string, end int) (int, bool) {
	if end > len(lines) {
		end = len(lines)
	}
	nonEmpty, maxCol := 0, 0
	runes := make([][]rune, end)
	for i := 0; i < end; i++ {
		runes[i] = []rune(lines[i])
		if strings.TrimSpace(lines[i]) != "" {
			nonEmpty++
		}
		if n := len(runes[i]); n > maxCol {
			maxCol = n
		}
	}
	if nonEmpty == 0 {
		return 0, false
	}
	firstOpt := firstOptionIndex(lines, end)
	for c := 21; c < maxCol; c++ {
		var rows []int
		for i := 0; i < end; i++ {
			if c < len(runes[i]) && runes[i][c] == '│' {
				rows = append(rows, i)
			}
		}
		if len(rows) < 8 || len(rows)*100 < nonEmpty*60 {
			continue
		}
		if !oneRun(rows, 3) {
			continue
		}
		if firstOpt >= 0 && rows[0] > firstOpt-4 {
			continue
		}
		return c, true
	}
	return 0, false
}

// oneRun reports whether row indices form a single run: consecutive indices are
// at most gap+1 apart, so at most gap rows may be missing between them.
func oneRun(rows []int, gap int) bool {
	for i := 1; i < len(rows); i++ {
		if rows[i]-rows[i-1] > gap+1 {
			return false
		}
	}
	return true
}

// firstOptionIndex is the row of the first numbered dialog option within the
// dialog scope above end, or -1 when the screen has none.
func firstOptionIndex(lines []string, end int) int {
	start := end - dialogScope
	if start < 0 {
		start = 0
	}
	for i := start; i < end && i < len(lines); i++ {
		if _, ok := matchOption(lines[i]); ok {
			return i
		}
	}
	return -1
}

// dialogLines returns the non-empty, non-rule, non-Tip text between the block's
// top rule and the title, in screen order, capped at maxDialogLines.
func dialogLines(lines []string, titleIdx, firstOpt int) []string {
	out := []string{}
	if titleIdx <= 0 {
		return out
	}
	start := 0
	if top := topRuleAbove(lines, titleIdx); top >= 0 {
		start = top + 1
	}
	end := titleIdx
	if end > firstOpt {
		end = firstOpt
	}
	for i := start; i < end && i < len(lines); i++ {
		t := strings.TrimSpace(lines[i])
		if t == "" || isRule(lines[i]) || strings.HasPrefix(t, "Tip:") {
			continue
		}
		out = append(out, t)
		if len(out) >= maxDialogLines {
			break
		}
	}
	return out
}

// dialogBody returns the non-empty, non-rule lines strictly between the title
// line and the first option, in screen order, each trimmed and capped at
// maxDialogBody. A question's review screen puts the answered questions here,
// under the "Review your answers" title (spec 71 REQ-WC-021).
func dialogBody(lines []string, titleIdx, firstOpt int) []string {
	out := []string{}
	if titleIdx < 0 || titleIdx >= firstOpt {
		return out
	}
	for i := titleIdx + 1; i < firstOpt && i < len(lines); i++ {
		t := strings.TrimSpace(lines[i])
		if t == "" || isRule(lines[i]) {
			continue
		}
		out = append(out, t)
		if len(out) >= maxDialogBody {
			break
		}
	}
	return out
}

// topRuleAbove finds the top border of the box the title sits in: the topmost
// rule of the run of non-blank lines directly above the title. When the title
// is separated from its box by a blank, the nearest solid outer border above is
// used, skipping inner dashed separators such as a diff box's rules.
func topRuleAbove(lines []string, titleIdx int) int {
	if titleIdx <= 0 {
		return -1
	}
	blockTop := titleIdx
	for i := titleIdx - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) == "" {
			break
		}
		blockTop = i
	}
	for i := blockTop; i < titleIdx; i++ {
		if isRule(lines[i]) {
			return i
		}
	}
	for i := titleIdx - 1; i >= 0; i-- {
		if isInputRule(lines[i]) {
			return i
		}
	}
	for i := titleIdx - 1; i >= 0; i-- {
		if isRule(lines[i]) {
			return i
		}
	}
	return -1
}

// dialogKind classifies a dialog from its title and surroundings (spec 71
// REQ-WC-021).
func dialogKind(lines []string, title string, titleIdx, firstOpt int) string {
	if strings.HasPrefix(title, "Do you want") {
		return "permission"
	}
	if strings.Contains(title, "Would you like to proceed") {
		return "plan"
	}
	for i := 0; i < firstOpt && i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "Ready to code?" {
			return "plan"
		}
	}
	for i := titleIdx - 1; i >= 0; i-- {
		t := strings.TrimSpace(lines[i])
		if t == "" {
			continue
		}
		if strings.ContainsAny(t, "☐☒✔") {
			return "question"
		}
		break
	}
	if containsHint(lines, "enter to select") {
		return "question"
	}
	return "other"
}

// parseUnnumbered handles a dialog with no numbered options, such as the trust
// prompt: a hint "Enter to confirm"/"Enter to select" and a ❯-marked line whose
// siblings are the other options.
func parseUnnumbered(lines []string, start int) *Dialog {
	end := len(lines)
	for end > 0 && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	if end == 0 {
		return nil
	}
	if start > end {
		start = end
	}
	if scoped := end - dialogScope; scoped < start {
		if scoped < 0 {
			scoped = 0
		}
		start = scoped
	}
	window := lines[start:end]
	hasHint := containsHint(window, "enter to confirm") ||
		containsHint(window, "enter to select") ||
		(containsHint(window, "esc to cancel") && (containsAny(window, "trust this folder") || containsAny(window, "trust this repository") || containsAny(window, "No, exit")))
	if !hasHint {
		return nil
	}
	_, boxMid, hasBox := findInputBox(lines)
	// The dialog is the last thing on the screen; a ❯ further up can be the
	// shell prompt the agent was started from.
	marker := -1
	for i := end - 1; i >= start; i-- {
		if hasBox && i == boxMid {
			continue
		}
		if startsPrompt(lines[i]) {
			marker = i
			break
		}
	}
	if marker < 0 {
		return nil
	}
	mi := leadingIndent(lines[marker])
	group := []int{marker}
	for i := marker - 1; i >= start; i-- {
		if !siblingOption(lines[i], mi) {
			break
		}
		group = append([]int{i}, group...)
	}
	for i := marker + 1; i < end; i++ {
		if !siblingOption(lines[i], mi) {
			break
		}
		group = append(group, i)
	}
	if len(group) < 2 {
		return nil
	}
	opts := make([]DialogOption, 0, len(group))
	for n, i := range group {
		label := strings.TrimSpace(strings.TrimPrefix(strings.TrimLeftFunc(lines[i], unicode.IsSpace), "❯"))
		opts = append(opts, DialogOption{Key: strconv.Itoa(n + 1), Label: label, Selected: i == marker})
	}
	titleIdx, title := findTitle(lines, group[0])
	return &Dialog{
		Kind:    dialogKind(lines, title, titleIdx, group[0]),
		Title:   title,
		Lines:   dialogLines(lines, titleIdx, group[0]),
		Body:    dialogBody(lines, titleIdx, group[0]),
		Options: opts,
	}
}

// siblingOption reports whether a line is a sibling option of an unnumbered
// list: a non-blank, non-rule line indented to the label column of a ❯ marker.
func siblingOption(line string, markerIndent int) bool {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || isRule(line) {
		return false
	}
	if lower := strings.ToLower(trimmed); strings.HasPrefix(lower, "enter to ") || strings.HasPrefix(lower, "esc to ") || trimmed == "Security guide" {
		return false
	}
	d := leadingIndent(line)
	return d >= markerIndent+1 && d <= markerIndent+4
}

// isRule reports whether a line is made only of horizontal rule characters.
func isRule(s string) bool {
	t := strings.TrimSpace(s)
	if t == "" {
		return false
	}
	for _, r := range t {
		switch r {
		case '─', '╌', '▔', '━':
		default:
			return false
		}
	}
	return true
}

// isInputRule reports whether a line is an input-box border (only "─").
func isInputRule(s string) bool {
	t := strings.TrimSpace(s)
	if t == "" {
		return false
	}
	for _, r := range t {
		if r != '─' {
			return false
		}
	}
	return true
}

// startsPrompt reports whether a line begins with the ❯ prompt marker.
func startsPrompt(line string) bool {
	return strings.HasPrefix(strings.TrimLeftFunc(line, unicode.IsSpace), "❯")
}

// leadingIndent counts the leading whitespace runes of a line.
func leadingIndent(s string) int {
	return utf8.RuneCountInString(s) - utf8.RuneCountInString(strings.TrimLeftFunc(s, unicode.IsSpace))
}
