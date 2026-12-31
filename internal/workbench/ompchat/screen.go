package ompchat

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

// Screen is what an OMP pane's visible rows say about the conversation: the
// composer's prompt state, the model and live status line, the chat input, and
// an open approval or ask dialog.
type Screen struct {
	Working    bool               // the composer prompt is a spinner
	Idle       bool               // the composer prompt is live and no dialog is open
	Status     string             // live status line above the composer, e.g. "Working…"
	Model      string             // model name from the composer status line
	Effort     string             // effort named on screen (not shown by OMP)
	Mode       string             // approval mode named on screen (not shown by OMP)
	InputEmpty bool               // the composer is on screen and holds no typed text
	Input      string             // typed input text ("" when empty)
	Command    string             // shell command named by an open approval dialog
	ToolName   string             // tool named by an open approval dialog
	Path       string             // target path(s) of a file approval dialog
	CutOff     bool               // the command or path text is cut off on screen
	Dialog     *claudechat.Dialog // open approval or ask dialog, or nil
}

const (
	keyDown  = "\x1b[B"
	keyUp    = "\x1b[A"
	keyEnter = "\r"
)

// askBoxTopRE matches the title border of an active ask dialog ("╭─ Ask ─────╮").
// The answered card's heading ("╭─── ? Ask ───╮") does not match.
var askBoxTopRE = regexp.MustCompile(`(?i)^╭─\s*ask\b`)

// ParseScreen reads the visible screen rows into the live state the chat shows.
// It never panics: a nil or empty slice is accepted and short or odd lines are
// ignored.
func ParseScreen(lines []string) Screen {
	var s Screen
	promptIdx, inputIdx := findComposer(lines)
	var glyph string
	if promptIdx >= 0 {
		glyph, s.Model = parsePromptLine(lines[promptIdx])
		if isSpinnerGlyph(glyph) {
			s.Working = true
		}
	}
	if inputIdx >= 0 {
		s.Input, s.InputEmpty = parseInputLine(lines[inputIdx])
	}
	s.Status = parseStatusLine(lines)
	var boxCutOff bool
	s.Dialog, boxCutOff = parseDialog(lines)
	if s.Dialog != nil {
		s.Command, s.ToolName, s.Path, s.CutOff = parseApprovalFields(s.Dialog)
		if boxCutOff {
			s.CutOff = true
		}
	}
	if s.Dialog == nil && promptIdx >= 0 && !s.Working && !strings.HasPrefix(glyph, "❓") {
		s.Idle = true
	}
	return s
}

// findComposer locates the composer prompt line and the input line below it.
// The input line starts "╰─" (or "╰─ <draft>"); box bottom borders start with
// "╰───" and do not match.
func findComposer(lines []string) (promptIdx, inputIdx int) {
	inputIdx = -1
	for i := len(lines) - 1; i >= 0; i-- {
		t := strings.TrimSpace(lines[i])
		if t == "╰─" || strings.HasPrefix(t, "╰─ ") {
			inputIdx = i
			break
		}
	}
	if inputIdx >= 0 {
		for i := inputIdx - 1; i >= 0; i-- {
			if strings.TrimSpace(lines[i]) != "" {
				return i, inputIdx
			}
		}
		return -1, inputIdx
	}
	// A cut-off screen may not hold the input row; fall back to the last prompt
	// line carrying the context bar.
	for i := len(lines) - 1; i >= 0; i-- {
		if !strings.Contains(lines[i], " ▶") && !strings.Contains(lines[i], "┃") {
			continue
		}
		if _, model := parsePromptLine(lines[i]); model != "" {
			return i, -1
		}
	}
	return -1, -1
}

// parsePromptLine reads the composer's prompt row: "<glyph>[ <elapsed>] > <model>
// > 📁 <folder> ▶...". It returns the state glyph and the model display name.
func parsePromptLine(line string) (glyph, model string) {
	t := strings.TrimSpace(line)
	i := strings.Index(t, " > ")
	if i < 0 {
		return "", ""
	}
	head := strings.TrimSpace(t[:i])
	rest := t[i+3:]
	fields := strings.Fields(head)
	if len(fields) == 0 {
		return "", ""
	}
	glyph = fields[0]
	model = modelFromStatus(rest)
	return glyph, model
}

// modelFromStatus reads the model segment of the composer status line.
func modelFromStatus(rest string) string {
	first := rest
	if i := strings.Index(rest, " > "); i >= 0 {
		first = rest[:i]
	}
	fields := strings.Fields(first)
	if len(fields) == 0 {
		return ""
	}
	if len(fields) > 1 && isSymbolToken(fields[0]) {
		fields = fields[1:]
	}
	return strings.Join(fields, " ")
}

// isSymbolToken reports whether s is a single symbol glyph (such as the model
// provider icon "◒") rather than a word.
func isSymbolToken(s string) bool {
	r := []rune(s)
	if len(r) != 1 {
		return false
	}
	return !unicode.IsLetter(r[0]) && !unicode.IsDigit(r[0])
}

func isSpinnerGlyph(glyph string) bool {
	if glyph == "" {
		return false
	}
	r, _ := utf8.DecodeRuneInString(glyph)
	return r >= 0x2800 && r <= 0x28FF
}

// parseInputLine reads the draft text of the composer's input row.
func parseInputLine(line string) (string, bool) {
	t := strings.TrimSpace(line)
	t = strings.TrimPrefix(t, "╰─")
	t = strings.TrimSpace(t)
	if t == "" {
		return "", true
	}
	return t, false
}

// parseStatusLine returns the text of the live status line above the composer,
// such as "Working…" or "Writing approval note". A right-aligned widget on the
// same row, separated by two or more spaces, is not part of the status.
func parseStatusLine(lines []string) string {
	for i := len(lines) - 1; i >= 0; i-- {
		t := strings.TrimSpace(lines[i])
		if strings.Contains(t, "↑/↓ choose") || strings.HasPrefix(t, "│") {
			continue
		}
		if t == "⎋" {
			return ""
		}
		if rest, ok := strings.CutPrefix(t, "⎋ "); ok {
			rest = strings.TrimSpace(rest)
			if j := strings.Index(rest, "  "); j >= 0 {
				rest = strings.TrimSpace(rest[:j])
			}
			return rest
		}
	}
	return ""
}

// parseApprovalFields reads OMP's structured approval details: a shell
// command after "Command:" for bash, and "Path:"/"File:" lines for file tools.
// Every row between the box heading and the option block must be explained or
// cutOff is true.
func parseApprovalFields(d *claudechat.Dialog) (command, toolName, path string, cutOff bool) {
	if d == nil || d.Kind != "permission" || !strings.HasPrefix(d.Title, "Allow tool: ") {
		return "", "", "", false
	}
	tool := strings.TrimSpace(strings.TrimPrefix(d.Title, "Allow tool: "))
	lower := strings.ToLower(tool)
	lines := append(append([]string{}, d.Lines...), d.Body...)
	if lower == "bash" || lower == "shell" || lower == "sh" {
		if len(lines) == 0 {
			return "", "", "", true
		}
		idx := -1
		for i, line := range lines {
			if strings.HasPrefix(strings.TrimSpace(line), "Command:") {
				idx = i
				break
			}
		}
		if idx != 0 {
			var rawParts []string
			for _, line := range lines {
				if t := strings.TrimSpace(line); t != "" {
					rawParts = append(rawParts, t)
				}
			}
			return strings.Join(rawParts, "\n"), "", "", true
		}
		first := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(lines[0]), "Command:"))
		var parts []string
		if first != "" {
			parts = append(parts, first)
		}
		for _, line := range lines[1:] {
			if t := strings.TrimSpace(line); t != "" {
				parts = append(parts, t)
			}
		}
		cmd := strings.Join(parts, "\n")
		if strings.TrimSpace(cmd) == "" || strings.TrimSpace(cmd) == "(missing)" {
			return "", "", "", true
		}
		return cmd, "", "", claudechat.CutOffText(cmd)
	}
	mapped := ""
	switch lower {
	case "read":
		mapped = "Read"
	case "write":
		mapped = "Write"
	case "edit":
		mapped = "Edit"
	case "grep":
		mapped = "Grep"
	case "glob":
		mapped = "Glob"
	default:
		mapped = tool
	}
	var paths []string
	unexplained := false
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		switch {
		case strings.HasPrefix(t, "Path:"):
			p := strings.TrimSpace(strings.TrimPrefix(t, "Path:"))
			if p == "" || p == "(missing)" {
				unexplained = true
			} else {
				paths = append(paths, p)
			}
		case strings.HasPrefix(t, "Paths:"):
			got := false
			for _, p := range strings.Split(strings.TrimSpace(strings.TrimPrefix(t, "Paths:")), ",") {
				if p = strings.TrimSpace(p); p != "" && p != "(missing)" {
					paths = append(paths, p)
					got = true
				}
			}
			if !got {
				unexplained = true
			}
		case strings.HasPrefix(t, "File:"):
			p := strings.TrimSpace(strings.TrimPrefix(t, "File:"))
			if p == "" || p == "(unknown)" {
				unexplained = true
			} else {
				paths = append(paths, p)
			}
		case strings.HasPrefix(t, "Move:"):
			rest := strings.TrimSpace(strings.TrimPrefix(t, "Move:"))
			parts := strings.SplitN(rest, "→", 2)
			got := 0
			for _, p := range parts {
				if p = strings.TrimSpace(p); p != "" {
					paths = append(paths, p)
					got++
				}
			}
			if got < 2 {
				unexplained = true
			}
		default:
			unexplained = true
		}
	}
	if len(paths) == 0 {
		unexplained = true
	}
	joined := strings.Join(paths, "\n")
	return "", mapped, joined, unexplained || claudechat.CutOffText(joined)
}

// parseDialog reads the bottom-most open dialog box: OMP's tool approval
// ("╭─ Allow tool: <name> ─…") or its ask tool ("╭─ Ask ─…").
func parseDialog(lines []string) (*claudechat.Dialog, bool) {
	for i := len(lines) - 1; i >= 0; i-- {
		t := strings.TrimSpace(lines[i])
		if strings.HasPrefix(t, "╭─ Allow tool: ") {
			if d, cut := parseApprovalBox(lines, i); d != nil {
				return d, cut
			}
			continue
		}
		if askBoxTopRE.MatchString(t) {
			if d := parseAskBox(lines, i); d != nil {
				return d, false
			}
		}
	}
	return nil, false
}

// boxRows returns the trimmed content rows of the box whose top border is at
// top. It stops at the first separator row ("├──") or the box's bottom border.
// nonBoxRow reports that an unframed non-empty line appeared inside the box.
func boxRows(lines []string, top int) (rows []string, closed, nonBoxRow bool) {
	for i := top + 1; i < len(lines); i++ {
		t := strings.TrimSpace(lines[i])
		if strings.HasPrefix(t, "├") {
			return rows, true, nonBoxRow
		}
		if strings.HasPrefix(t, "╰") {
			return rows, true, nonBoxRow
		}
		if !strings.HasPrefix(t, "│") {
			if t != "" {
				nonBoxRow = true
				rows = append(rows, t)
			}
			continue
		}
		body := strings.TrimPrefix(t, "│")
		body = strings.TrimSuffix(body, "│")
		rows = append(rows, strings.TrimRightFunc(body, unicode.IsSpace))
	}
	return rows, false, nonBoxRow
}

// parseApprovalBox reads OMP's "Allow tool: <name>" permission dialog. It
// locates the option block strictly from the bottom by OMP's real option labels
// and gutter/cursor layout so command rows starting with '[', '>' or 'approve '
// stay part of the command.
func parseApprovalBox(lines []string, top int) (*claudechat.Dialog, bool) {
	rows, closed, nonBoxRow := boxRows(lines, top)
	if !closed {
		return nil, false
	}
	title := approvalTitle(strings.TrimSpace(lines[top]))
	tool := strings.TrimSpace(strings.TrimPrefix(title, "Allow tool: "))
	end := len(rows) - 1
	for end >= 0 && strings.TrimSpace(rows[end]) == "" {
		end--
	}
	if end < 0 {
		return nil, false
	}
	start, opts, ok := findOMPApprovalOptions(rows, end, tool)
	if !ok {
		return nil, false
	}
	var body []string
	for _, row := range rows[:start] {
		t := strings.TrimSpace(row)
		if t == "" {
			continue
		}
		body = append(body, t)
	}
	if body == nil {
		body = []string{}
	}
	return &claudechat.Dialog{
		Kind:    "permission",
		Title:   title,
		Lines:   body,
		Options: opts,
	}, nonBoxRow
}

// findOMPApprovalOptions walks up from end to read OMP's trailing approval menu
// (Approve / optional session grant / Deny). Each row must carry either the
// list cursor ("❯" or "›") or OMP's two-space cursor gutter, match a real
// option label for tool, end with a deny option, include an approve option, and
// carry exactly one cursor.
func findOMPApprovalOptions(rows []string, end int, tool string) (int, []claudechat.DialogOption, bool) {
	lowerTool := strings.ToLower(strings.TrimSpace(tool))
	type parsed struct {
		label    string
		selected bool
	}
	var rev []parsed
	selectedCount := 0
	sawApproveOnce := false
	for i := end; i >= 0; i-- {
		row := rows[i]
		if strings.TrimSpace(row) == "" {
			break
		}
		label, selected, hasGutter := parseOMPChoiceRow(row)
		if !selected && !hasGutter {
			break
		}
		kind := classifyOMPChoiceLabel(label, lowerTool)
		if kind == "" {
			break
		}
		if i == end && kind != "deny" {
			return -1, nil, false
		}
		if i < end && kind == "deny" {
			break
		}
		if sawApproveOnce {
			break
		}
		if selected {
			selectedCount++
			if selectedCount > 1 {
				break
			}
		}
		if kind == "once" {
			sawApproveOnce = true
		}
		rev = append(rev, parsed{label: label, selected: selected})
	}
	if len(rev) < 2 || !sawApproveOnce || selectedCount != 1 {
		return -1, nil, false
	}
	start := end - len(rev) + 1
	opts := make([]claudechat.DialogOption, 0, len(rev))
	for i := len(rev) - 1; i >= 0; i-- {
		opts = append(opts, claudechat.DialogOption{
			Key:      strconv.Itoa(len(opts) + 1),
			Label:    rev[i].label,
			Selected: rev[i].selected,
		})
	}
	return start, opts, true
}

func parseOMPChoiceRow(row string) (label string, selected, hasGutter bool) {
	spaces := 0
	for spaces < len(row) && row[spaces] == ' ' {
		spaces++
	}
	t := strings.TrimSpace(row)
	if stripped, sel := stripCursor(t); sel {
		return strings.TrimSpace(stripped), true, true
	}
	// Inside "│ ... │", OMP prints 1 space of box padding plus 2 spaces for the
	// unselected cursor gutter ("   Approve ..."). Accept >= 2 leading spaces.
	return t, false, spaces >= 2
}

func classifyOMPChoiceLabel(label, lowerTool string) string {
	lower := strings.ToLower(strings.TrimSpace(label))
	switch lower {
	case "approve", "approve once", "allow once", "approve this call", "yes", "yes, this once":
		return "once"
	case "deny", "deny this call", "reject":
		return "deny"
	case "always approve", "always allow", "always for this session", "remember across sessions":
		return "standing"
	}
	if lowerTool != "" {
		switch lower {
		case "approve " + lowerTool + " for this session",
			"always approve " + lowerTool,
			"always allow " + lowerTool:
			return "standing"
		}
	}
	return ""
}

// approvalTitle reads "Allow tool: bash" from the box top border.
func approvalTitle(top string) string {
	t := strings.TrimPrefix(strings.TrimSpace(top), "╭─ ")
	t = strings.TrimSuffix(t, "╮")
	t = strings.TrimRightFunc(t, func(r rune) bool { return r == '─' || unicode.IsSpace(r) })
	return strings.TrimSpace(t)
}

// parseAskBox reads OMP's "Ask" question dialog.
func parseAskBox(lines []string, top int) *claudechat.Dialog {
	rows, closed, _ := boxRows(lines, top)
	if !closed {
		return nil
	}
	first := -1
	for i, row := range rows {
		if _, _, ok := parseAskOptionRow(row); ok {
			first = i
			break
		}
	}
	if first < 0 {
		return nil
	}
	var question []string
	for _, row := range rows[:first] {
		if t := strings.TrimSpace(row); t != "" {
			question = append(question, t)
		}
	}
	if len(question) == 0 {
		return nil
	}
	var opts []claudechat.DialogOption
	for _, row := range rows[first:] {
		t := strings.TrimSpace(row)
		if t == "" || strings.EqualFold(t, "Submit") {
			break
		}
		label, selected, ok := parseAskOptionRow(row)
		if !ok {
			if len(opts) > 0 {
				last := &opts[len(opts)-1]
				if last.Description != "" {
					last.Description += " " + t
				} else {
					last.Description = t
				}
			}
			continue
		}
		opts = append(opts, claudechat.DialogOption{
			Key:      strconv.Itoa(len(opts) + 1),
			Label:    label,
			Selected: selected,
		})
	}
	if len(opts) == 0 {
		return nil
	}
	return &claudechat.Dialog{
		Kind:    "question",
		Title:   strings.Join(question, " "),
		Lines:   []string{},
		Options: opts,
	}
}

// stripCursor removes OMP's list cursor ("❯" or "›") from an option row and
// reports whether one was present. ASCII ">" is never an OMP cursor, so shell
// redirections in a command row are never taken as selected options.
func stripCursor(row string) (string, bool) {
	t := strings.TrimSpace(row)
	for _, marker := range []string{"❯", "›"} {
		if rest, ok := strings.CutPrefix(t, marker); ok {
			return strings.TrimSpace(rest), true
		}
	}
	return t, false
}

// isAskMarker reports whether r is an ask option's bullet or checkbox glyph.
func isAskMarker(r rune) bool {
	switch r {
	case '○', '●', '◉', '✓', '✔', '☐', '☑', '□', '■', '◻', '◼', '▢', '☒':
		return true
	}
	return false
}

// parseAskOptionRow reads one ask option row, such as "❯ ○ Red" or
// "  ○ Other: type your own".
func parseAskOptionRow(row string) (label string, selected bool, ok bool) {
	t, selected := stripCursor(row)
	if t == "" {
		return "", false, false
	}
	r, size := utf8.DecodeRuneInString(t)
	if !isAskMarker(r) {
		return "", false, false
	}
	rest := strings.TrimSpace(t[size:])
	if rest == "" {
		return "", false, false
	}
	return rest, selected, true
}

// ThisOnceOption returns the key of the dialog option that approves this one
// request, never an option that allows the tool for the session or always.
func ThisOnceOption(d *claudechat.Dialog) (string, bool) {
	if d == nil || d.Kind != "permission" {
		return "", false
	}
	for _, opt := range d.Options {
		switch strings.ToLower(strings.TrimSpace(opt.Label)) {
		case "approve", "approve once", "allow once", "yes", "yes, this once":
			if opt.Key != "" {
				return opt.Key, true
			}
		}
	}
	return "", false
}

// AnswerKeySeqs returns the arrow keys and Enter that pick option target
// (0-based) in an open dialog. OMP arms its approval dialog for Enter only
// after 500 ms (APPROVE_ARM_MS), so callers should not type an approval answer
// sooner than that after the dialog appeared.
func AnswerKeySeqs(d *claudechat.Dialog, target int) [][]byte {
	if d == nil || len(d.Options) == 0 {
		return nil
	}
	if target < 0 {
		target = 0
	}
	if target >= len(d.Options) {
		target = len(d.Options) - 1
	}
	selected := 0
	for i, opt := range d.Options {
		if opt.Selected {
			selected = i
			break
		}
	}
	seqs := make([][]byte, 0, absInt(target-selected)+1)
	for selected < target {
		seqs = append(seqs, []byte(keyDown))
		selected++
	}
	for selected > target {
		seqs = append(seqs, []byte(keyUp))
		selected--
	}
	seqs = append(seqs, []byte(keyEnter))
	return seqs
}

func absInt(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
