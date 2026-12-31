package codexchat

import (
	"regexp"
	"strings"

	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

const (
	// promptMarker starts Codex's chat input line and marks the selected row of
	// a dialog or picker.
	promptMarker = "›"
	// inputPlaceholder is the empty chat input's placeholder.
	inputPlaceholder = "Ask Codex to do anything"
	// approvalHeadingPrefix starts the command approval dialog's heading.
	approvalHeadingPrefix = "Would you like to"
	// approvalFooter ends the command approval dialog.
	approvalFooter = "Press enter to confirm or esc to cancel"
	// exitHint is printed above the resume command when Codex exits.
	exitHint = "To continue this session, run:"
	// modelPickerTitle heads the model picker.
	modelPickerTitle = "Select Model and Effort"
	// effortPickerPrefix heads the effort picker, followed by the model name.
	effortPickerPrefix = "Select Reasoning Level for "
	// advancedReasoningTitle heads the submenu that holds Max and Ultra.
	advancedReasoningTitle = "Advanced Reasoning"
	// shortcutHint appears in the footer while the chat input is live.
	shortcutHint = "? for shortcuts"
)

var (
	// numberedRowRE matches a numbered list row after the cursor.
	numberedRowRE = regexp.MustCompile(`^(\d+)\.\s+(.*)$`)
	// twoSpaceRE splits a picker row into its name and its description.
	twoSpaceRE = regexp.MustCompile(`\s{2,}`)
	// resumeIDRE matches the "codex resume <uuid>" line an exited pane prints.
	resumeIDRE = regexp.MustCompile(`codex resume\s+([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})`)
)

// effortNames are the effort labels the footer shows, longest first so
// "extra high" wins over "high".
var effortNames = []string{"extra high", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"}

// Screen is what a Codex pane's visible rows say about the conversation:
// whether Codex is working or idle, its live status line, the footer's model,
// effort, folder and title, the chat input, an open dialog or picker, and
// whether the pane exited (spec 88 REQ-WCX-005).
type Screen struct {
	Working           bool               // the screen shows "… esc to interrupt"
	Idle              bool               // the chat input is live and no dialog is open
	Status            string             // working line, e.g. "Working (2s • esc to interrupt)"
	Mode              string             // active mode from footer ("plan") or permission confirmation
	Model             string             // model display name from the footer
	Effort            string             // effort named in the footer
	CWD               string             // conversation folder from the footer
	Title             string             // thread title from the footer, when shown
	InputEmpty        bool               // the chat input holds no typed text
	Input             string             // typed input text ("" when empty or a placeholder)
	Command           string             // command of an open approval dialog, after "$ "
	ToolName          string             // file tool named by a file permission dialog
	Path              string             // target path of a file permission dialog
	CutOff            bool               // the command or path text is cut off on screen
	Dialog            *claudechat.Dialog // open approval or numbered dialog, or nil
	Question          *Question          // question tool prompt (pending or open), or nil
	Picker            *ModelPicker       // open "/model" model picker, or nil
	EffortPicker      *EffortPicker      // open "/model" effort picker, or nil
	PermissionsPicker *PermissionsPicker // open "/permissions" picker, or nil
	FullAccessConfirm bool               // open Full Access confirmation modal
	Exited            bool               // the pane printed its resume command
	ExitID            string             // conversation id from "codex resume <id>"
}

// ParseScreen reads the visible screen rows into the live state the chat shows.
// It never panics: a nil or empty slice is accepted and short or odd lines are
// ignored.
func ParseScreen(lines []string) Screen {
	var s Screen

	if id, ok := parseExited(lines); ok {
		s.Exited = true
		s.ExitID = id
		return s
	}

	var footerOK bool
	s.Model, s.Effort, s.CWD, s.Title, footerOK = parseStatusFooter(lines)
	s.Mode = parseScreenMode(lines)
	s.Working, s.Status = parseWorking(lines)

	if d, cmd, cut, ok := parseApprovalDialogAsk(lines); ok {
		s.Dialog, s.Command, s.CutOff = d, cmd, cut
	} else if p, ok := ParseModelPicker(lines); ok {
		s.Picker = &p
	} else if p, ok := ParseEffortPicker(lines); ok {
		s.EffortPicker = &p
	} else if p, ok := ParsePermissionsPicker(lines); ok {
		s.PermissionsPicker = &p
	} else if ParseFullAccessConfirm(lines) {
		s.FullAccessConfirm = true
	} else if q, ok := parseQuestion(lines); ok {
		s.Question = &q
		s.Dialog = q.Dialog()
	} else {
		s.Dialog = parseNumberedDialog(lines)
	}

	if !s.Working && s.Dialog == nil && s.Picker == nil && s.EffortPicker == nil && s.PermissionsPicker == nil && !s.FullAccessConfirm {
		input, empty, found := parseTextInput(lines)
		s.Input, s.InputEmpty = input, empty
		s.Idle = found && (footerOK || hasShortcutHint(lines))
	}
	return s
}

// parseExited reads the "To continue this session, run: codex resume <id>"
// block an exited Codex pane prints.
func parseExited(lines []string) (string, bool) {
	hint := false
	id := ""
	for _, line := range lines {
		if strings.Contains(line, exitHint) {
			hint = true
		}
		if id == "" {
			if m := resumeIDRE.FindStringSubmatch(line); m != nil {
				id = m[1]
			}
		}
	}
	if hint && id != "" {
		return id, true
	}
	return "", false
}

// parseWorking reports whether the screen shows Codex working and returns its
// status line.
func parseWorking(lines []string) (bool, string) {
	for _, line := range lines {
		if !strings.Contains(line, "esc to interrupt") {
			continue
		}
		status := strings.TrimSpace(line)
		status = strings.TrimSpace(strings.TrimLeft(status, "• "))
		return true, status
	}
	return false, ""
}

// parseStatusFooter reads the footer status line "<Model display> <effort> ·
// <cwd>[ · <title>]". The title may wrap onto the next line; only the first line
// is read.
func parseStatusFooter(lines []string) (model, effort, cwd, title string, ok bool) {
	for _, line := range lines {
		t := strings.TrimSpace(line)
		parts := strings.Split(t, " · ")
		// Codex shows a cwd under the home directory as "~/…".
		if len(parts) < 2 || (!strings.HasPrefix(parts[1], "/") && !strings.HasPrefix(parts[1], "~")) {
			continue
		}
		m, e := splitModelEffort(parts[0])
		if m == "" {
			continue
		}
		model, effort, cwd = m, e, parts[1]
		if len(parts) >= 3 {
			title = strings.TrimSpace(strings.Join(parts[2:], " · "))
		}
		return model, effort, cwd, title, true
	}
	return "", "", "", "", false
}

// splitModelEffort splits "GPT-6.2-Astra low" into the display name and the
// effort suffix.
func splitModelEffort(s string) (string, string) {
	s = strings.TrimSpace(s)
	for _, effort := range effortNames {
		if strings.HasSuffix(s, " "+effort) {
			return strings.TrimSpace(strings.TrimSuffix(s, " "+effort)), effort
		}
	}
	return s, ""
}

// hasShortcutHint reports whether the footer shows the "? for shortcuts" hint.
func hasShortcutHint(lines []string) bool {
	for _, line := range lines {
		if strings.Contains(line, shortcutHint) {
			return true
		}
	}
	return false
}

// parseTextInput reads the last chat input line: a "›" prompt that is not a
// numbered dialog or picker row. An empty box or the placeholder counts as
// empty; found reports that an input line exists at all.
func parseTextInput(lines []string) (text string, empty bool, found bool) {
	for i := len(lines) - 1; i >= 0; i-- {
		lt := strings.TrimLeft(lines[i], " \t")
		if !strings.HasPrefix(lt, promptMarker) {
			continue
		}
		rest := strings.TrimLeft(lt[len(promptMarker):], " \t")
		if numberedRowRE.MatchString(rest) {
			continue // a dialog or picker row, not the input
		}
		text = strings.TrimRight(rest, " \t")
		if text == "" || text == inputPlaceholder {
			return "", true, true
		}
		return text, false, true
	}
	return "", true, false
}

// parseApprovalDialogAsk reads Codex's "Would you like to …?" command approval:
// the bottom footer and option block (matched by real approval option labels
// from the bottom), the outer heading above the command, the Environment/Reason
// metadata, and every row from "$ " to the first option. Any unexplained or
// scrolled-off row marks the ask cut off.
func parseApprovalDialogAsk(lines []string) (*claudechat.Dialog, string, bool, bool) {
	footer := -1
	for i := len(lines) - 1; i >= 0; i-- {
		t := strings.TrimSpace(lines[i])
		if t == "" {
			continue
		}
		if strings.Contains(lines[i], approvalFooter) {
			footer = i
		}
		break
	}
	limit := len(lines)
	if footer >= 0 {
		limit = footer
	}

	opts, first := findCodexApprovalOptions(lines, limit)
	if len(opts) == 0 {
		return nil, "", false, false
	}

	// Locate the outer approval heading above the bottom option block, after any
	// earlier chat prompt in scrollback so a "$ " command that echoes another
	// "Would you like to …?" question never moves the heading down.
	minIdx := 0
	for i := first - 1; i >= 0; i-- {
		lt := strings.TrimLeft(lines[i], " \t")
		if !strings.HasPrefix(lt, promptMarker) {
			continue
		}
		rest := strings.TrimLeft(lt[len(promptMarker):], " \t")
		if numberedRowRE.MatchString(rest) {
			continue
		}
		minIdx = i + 1
		break
	}
	heading := -1
	for i := minIdx; i < first; i++ {
		t := strings.TrimSpace(lines[i])
		if strings.HasPrefix(t, approvalHeadingPrefix) && strings.HasSuffix(t, "?") {
			heading = i
			break
		}
	}
	if heading < 0 {
		if footer < 0 {
			return nil, "", false, false
		}
		// The bottom footer and approval options are visible, so an approval ask
		// is open whose heading scrolled off the top of the screen.
		var body []string
		for i := minIdx; i < first; i++ {
			if t := strings.TrimSpace(lines[i]); t != "" {
				body = append(body, t)
			}
		}
		if body == nil {
			body = []string{}
		}
		return &claudechat.Dialog{
			Kind:    "permission",
			Title:   "Would you like to run the following command?",
			Lines:   body,
			Options: opts,
		}, strings.Join(body, "\n"), true, true
	}

	var body []string
	var cmdParts []string
	collecting := false
	inReason := false
	unexplained := footer < 0
	for i := heading + 1; i < first; i++ {
		t := strings.TrimSpace(lines[i])
		if t == "" {
			inReason = false
			continue
		}
		body = append(body, t)
		if !collecting && (t == "$" || strings.HasPrefix(t, "$ ")) {
			collecting = true
			inReason = false
			part := strings.TrimSpace(strings.TrimPrefix(t, "$"))
			if part != "" {
				cmdParts = append(cmdParts, part)
			}
			continue
		}
		if collecting {
			cmdParts = append(cmdParts, t)
			continue
		}
		switch {
		case strings.HasPrefix(t, "Environment:"):
			inReason = false
		case strings.HasPrefix(t, "Reason:"):
			inReason = true
		case inReason:
			// Wrapped continuation of the Reason paragraph.
		default:
			unexplained = true
		}
	}
	command := strings.Join(cmdParts, "\n")
	cutOff := unexplained || !collecting || strings.TrimSpace(command) == "" || claudechat.CutOffText(command)
	if body == nil {
		body = []string{} // JSON [] rather than null: the web views read an array
	}
	return &claudechat.Dialog{
		Kind:    "permission",
		Title:   strings.TrimSpace(lines[heading]),
		Lines:   body,
		Options: opts,
	}, command, cutOff, true
}

// findCodexApprovalOptions finds Codex's trailing numbered approval option
// block (1..N, N >= 2) directly above limit, matched by real approval labels so
// numbered lines inside the command stay part of the command.
func findCodexApprovalOptions(lines []string, limit int) ([]claudechat.DialogOption, int) {
	end := limit
	for end > 0 && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	if end <= 0 {
		return nil, -1
	}
	type item struct {
		idx      int
		num      int
		key      string
		label    string
		selected bool
	}
	var rev []item
	var pendingCont []string
	selectedCount := 0
	for i := end - 1; i >= 0; i-- {
		line := lines[i]
		t := strings.TrimSpace(line)
		if t == "" {
			break
		}
		key, text, selected, ok := parseNumberedRow(line)
		if !ok {
			if len(line) > 0 && (line[0] == ' ' || line[0] == '\t') {
				pendingCont = append([]string{t}, pendingCont...)
				continue
			}
			break
		}
		num := 0
		for k := 0; k < len(key); k++ {
			num = num*10 + int(key[k]-'0')
		}
		if num < 1 {
			break
		}
		if len(rev) > 0 && num != rev[len(rev)-1].num-1 {
			break
		}
		if len(pendingCont) > 0 {
			text = strings.TrimSpace(text + " " + strings.Join(pendingCont, " "))
			pendingCont = nil
		}
		isLast := len(rev) == 0
		if !isCodexApprovalOptionLabel(text, num == 1, isLast) {
			break
		}
		if selected {
			selectedCount++
			if selectedCount > 1 {
				break
			}
		}
		rev = append(rev, item{idx: i, num: num, key: key, label: text, selected: selected})
		if num == 1 {
			break
		}
	}
	if len(rev) < 2 || rev[len(rev)-1].num != 1 {
		return nil, -1
	}
	opts := make([]claudechat.DialogOption, 0, len(rev))
	anySelected := false
	for i := len(rev) - 1; i >= 0; i-- {
		it := rev[i]
		opts = append(opts, claudechat.DialogOption{
			Key:      it.key,
			Label:    it.label,
			Selected: it.selected,
		})
		anySelected = anySelected || it.selected
	}
	if !anySelected {
		opts[0].Selected = true
	}
	return opts, rev[len(rev)-1].idx
}

func isCodexApprovalOptionLabel(label string, isFirst, isLast bool) bool {
	lower := strings.ToLower(strings.TrimSpace(label))
	if isLast {
		return strings.HasPrefix(lower, "no") || strings.HasPrefix(lower, "deny") ||
			strings.HasPrefix(lower, "reject") || strings.HasPrefix(lower, "cancel")
	}
	if isFirst {
		return strings.HasPrefix(lower, "yes") || strings.HasPrefix(lower, "allow") || strings.HasPrefix(lower, "approve")
	}
	return strings.HasPrefix(lower, "yes") || strings.HasPrefix(lower, "always") ||
		strings.HasPrefix(lower, "allow") || strings.HasPrefix(lower, "approve")
}

// parseNumberedDialog reads any other numbered list whose footer names both
// "enter" and "esc", and shows its text and options.
func parseNumberedDialog(lines []string) *claudechat.Dialog {
	footer := -1
	for i := len(lines) - 1; i >= 0; i-- {
		lower := strings.ToLower(lines[i])
		if strings.Contains(lower, "enter") && strings.Contains(lower, "esc") {
			footer = i
			break
		}
	}
	if footer < 0 {
		return nil
	}

	opts, first := collectOptions(lines, 0, footer)
	if len(opts) == 0 {
		return nil
	}

	// The dialog's text is the block of non-empty lines directly above its
	// options, past the blank line that separates them. Text above the block's
	// own blank-line boundary is conversation scrollback, not dialog copy.
	i := first - 1
	for i >= 0 && strings.TrimSpace(lines[i]) == "" {
		i--
	}
	end := i + 1
	for i >= 0 {
		t := strings.TrimSpace(lines[i])
		if t == "" || isDecorative(t) {
			break
		}
		i--
	}
	start := i + 1

	var text []string
	for j := start; j < end; j++ {
		t := strings.TrimSpace(lines[j])
		if t == "" {
			continue
		}
		text = append(text, t)
	}
	title := ""
	if len(text) > 0 {
		title = text[0]
		text = text[1:]
	}
	if text == nil {
		text = []string{}
	}
	return &claudechat.Dialog{Kind: "dialog", Title: title, Lines: text, Options: opts}
}

// collectOptions reads the numbered rows between from and to and returns the
// line index of the first one.
func collectOptions(lines []string, from, to int) ([]claudechat.DialogOption, int) {
	if to > len(lines) {
		to = len(lines)
	}
	var opts []claudechat.DialogOption
	first := -1
	for i := from; i < to; i++ {
		key, text, selected, ok := parseNumberedRow(lines[i])
		if !ok {
			continue
		}
		if first < 0 {
			first = i
		}
		opts = append(opts, claudechat.DialogOption{Key: key, Label: text, Selected: selected})
	}
	return opts, first
}

// isDecorative reports whether a line is only box-drawing or rule characters.
func isDecorative(s string) bool {
	for _, r := range s {
		if r == ' ' || r == '\t' {
			continue
		}
		if !isBoxRune(r) {
			return false
		}
	}
	return true
}

// isBoxRune reports whether r draws a box or rule.
func isBoxRune(r rune) bool {
	if r >= 0x2500 && r <= 0x257F {
		return true
	}
	switch r {
	case '=', '-', '_':
		return true
	}
	return false
}

// AnswerKeys returns the keys that answer the open dialog by choosing option
// target (0-based). Codex accepts the letter shortcut in the option label;
// without one it moves the cursor with the arrow keys and presses Enter.
func AnswerKeys(d *claudechat.Dialog, target int) string {
	seqs := AnswerKeySeqs(d, target)
	if len(seqs) == 0 {
		return ""
	}
	var b strings.Builder
	for _, seq := range seqs {
		b.Write(seq)
	}
	return b.String()
}

// AnswerKeySeqs returns the individual key sequences that answer the open
// dialog by choosing option target (0-based), so callers can pace multi-key
// arrow movements with a short gap while keeping single-key shortcuts atomic.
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
	if key, ok := optionShortcut(d.Options[target].Label); ok {
		return [][]byte{[]byte(key)}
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

// optionShortcut reads the answer key in an option label: "(y)" is y, "(p)" is
// p and "(esc)" is Escape.
func optionShortcut(label string) (string, bool) {
	t := strings.TrimSpace(label)
	switch {
	case strings.HasSuffix(t, "(y)"):
		return "y", true
	case strings.HasSuffix(t, "(p)"):
		return "p", true
	case strings.HasSuffix(t, "(esc)"):
		return keyEsc, true
	}
	return "", false
}
