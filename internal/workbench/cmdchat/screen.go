package cmdchat

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

// Permission modes of Command Code's --permission-mode flag. The footer shows
// "accept edits on", "plan mode", "don't-ask on" and "permission bypass on";
// the default mode has no footer word.
const (
	ModeDefault     = "default"
	ModeAcceptEdits = "accept-edits"
	ModePlan        = "plan"
	ModeDontAsk     = "dont-ask"
	ModeYolo        = "yolo"
)

// ModeCycle is the order Shift+Tab cycles the permission modes in.
var ModeCycle = []string{ModeDefault, ModeAcceptEdits, ModePlan, ModeYolo}

// ValidMode reports whether m names a permission mode Command Code knows.
func ValidMode(m string) bool {
	switch m {
	case ModeDefault, ModeAcceptEdits, ModePlan, ModeDontAsk, ModeYolo:
		return true
	}
	return false
}

// CLIMode maps an agent config permission setting ("ask", "accept-edits",
// "plan", "dont-ask", "yolo", or "") onto Command Code's --permission-mode
// flag value.
func CLIMode(permission string) (string, bool) {
	switch strings.TrimSpace(permission) {
	case "", "ask", ModeDefault:
		return ModeDefault, true
	case ModeAcceptEdits:
		return ModeAcceptEdits, true
	case ModePlan:
		return ModePlan, true
	case ModeDontAsk:
		return ModeDontAsk, true
	case ModeYolo:
		return ModeYolo, true
	}
	return "", false
}

// Screen is what a Command Code pane's visible rows say about the conversation:
// whether it is working, its live status line, the permission mode, the model
// named in the header, the input box and any open dialog.
type Screen struct {
	Working    bool               // a status line says "esc to interrupt" (or narrow wave spinner)
	Status     string             // status line text, e.g. "◇ Crafting…"
	Mode       string             // default, accept-edits, plan, dont-ask, yolo, "" when unknown
	Model      string             // model named in the "# models:" header
	Effort     string             // effort named in the "# models:" header
	InputEmpty bool               // the input box holds no typed text
	Command    string             // shell command named by an open permission dialog
	ToolName   string             // file tool named by a permission dialog
	Path       string             // target path of a file permission dialog
	BarePath   string             // bare name a file dialog showed when the full path is unknown
	WorkingDir string             // working directory shown by a shell permission dialog
	CutOff     bool               // the command or path text is cut off on screen
	Dialog     *claudechat.Dialog // open dialog, or nil
	Version    string             // "Command Code v1.100.3" version
}

const (
	// inputPlaceholder is the empty input box's placeholder text.
	inputPlaceholder = "Ask your question..."
	// workingHint marks the live working status line on terminals >= 72 cols.
	workingHint = "esc to interrupt"
	// permissionHint marks a permission or confirmation dialog's footer.
	permissionHint = "navigate · enter select"
	// trustHint marks Command Code's folder trust dialog footer.
	trustHint = "to navigate · enter to select · esc to exit"
	// reviewFooter marks the question tool's review page.
	reviewFooter = "to go back and edit"
	// multiQuestionFooter marks a multi-question dialog's navigation footer.
	multiQuestionFooter = "enter to select | arrow keys to navigate |"
	// maxDialogScan is how many bottom screen lines a dialog scan reads.
	maxDialogScan = 34

	keyUp   = "\x1b[A"
	keyDown = "\x1b[B"
)

var (
	// versionRE matches the version in the header line "# Command Code v1.100.3".
	versionRE = regexp.MustCompile(`Command Code v([0-9][A-Za-z0-9.+~_-]*)`)
	// modelsRE matches "# models: deepseek-v4.1-flash-(latest) with max effort · taste-1".
	modelsRE = regexp.MustCompile(`^# models:\s*(.+?)(?:\s+with\s+(\S+)\s+effort)?(?:\s+·\s+.*)?$`)
	// reviewQuestionRE matches a numbered question in the question tool's review list.
	reviewQuestionRE = regexp.MustCompile(`^(\d+)\.\s+(.+)$`)
	// narrowWorkingRE matches Command Code's status bar below 72 columns, where
	// "esc to interrupt" is hidden and only the wave icon + ellipsis status
	// (with optional token counter) sits above the prompt box.
	narrowWorkingRE = regexp.MustCompile(`^\s*([·○◇☆✧⌘]\s+\S.*…)(?:\s+[0-9][0-9.kKmM]*)?\s*$`)
)

// ParseScreen reads the visible screen rows into the live state the chat shows.
// It never panics: a nil or empty slice is accepted and short or odd lines are
// ignored.
func ParseScreen(lines []string) Screen {
	var s Screen
	s.Version = parseVersion(lines)
	s.Model, s.Effort = parseModelsHeader(lines)
	s.Mode = parseMode(lines)
	s.Working, s.Status = parseWorking(lines)
	s.InputEmpty = parseInputEmpty(lines)
	s.Dialog = parseDialog(lines)
	if s.Dialog != nil {
		s.Command, s.ToolName, s.Path, s.WorkingDir, s.BarePath, s.CutOff = parsePermissionFields(s.Dialog)
	}
	return s
}

// InputReady reports whether Command Code's composer box is on screen and no
// dialog blocks it, the ready sign for sending the initial assignment.
func InputReady(lines []string) bool {
	return inputBoxIndex(lines) >= 0 && parseDialog(lines) == nil
}

// cmdShellPrefixes are the ask sentences Command Code renders for a shell
// permission dialog. The command follows the prefix and wraps over as many
// rows as its text needs.
var cmdShellPrefixes = []string{
	"Command Code needs to execute ",
	"Command Code needs to run ",
	"Command Code wants to execute ",
	"Command Code wants to run ",
}

// cmdShellSubtitleRest returns the text after a shell ask prefix.
func cmdShellSubtitleRest(text string) (string, bool) {
	for _, prefix := range cmdShellPrefixes {
		if rest, ok := strings.CutPrefix(text, prefix); ok {
			return rest, true
		}
	}
	return "", false
}

const workingDirLabel = "Working directory:"

// isCmdExplainFooterLine reports whether a single dialog row is Command Code's
// own explanation footer line at the bottom of a shell permission dialog. Only
// exact footer phrases match, so a command row starting with "press " or ending
// with Command Code's sentence period stays part of the command.
func isCmdExplainFooterLine(t string) bool {
	lower := strings.ToLower(strings.TrimSpace(t))
	switch lower {
	case "press [ctrl+e] to explain this command",
		"press [ctrl+e] to hide explanation",
		"explaining this command…",
		"explaining this command...",
		"couldn't generate an explanation",
		"couldn't generate an explanation for this command":
		return true
	}
	return false
}

// isCmdDialogFooterLine reports whether a dialog row is commentary that may sit
// outside the target path of a file or trust dialog.
func isCmdDialogFooterLine(t string) bool {
	trimmed := strings.TrimSpace(t)
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, strings.ToLower(workingDirLabel)) {
		return true
	}
	if isCmdExplainFooterLine(trimmed) {
		return true
	}
	return strings.HasPrefix(trimmed, "⚠")
}

// dialogWorkingDirectory reads the working directory of a Command Code shell
// permission dialog. cut reports that the dialog names a working directory
// whose text is empty, ambiguous or cut off, so the ask is heavy.
func dialogWorkingDirectory(d *claudechat.Dialog) (dir string, cut bool) {
	lines := append(append([]string{}, d.Lines...), d.Body...)
	found := false
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if !strings.HasPrefix(strings.ToLower(t), strings.ToLower(workingDirLabel)) {
			continue
		}
		if found {
			return dir, true
		}
		found = true
		value := strings.TrimSpace(t[len(workingDirLabel):])
		if value == "" || strings.HasSuffix(value, ".") || claudechat.CutOffText(value) {
			return value, true
		}
		dir = value
	}
	return dir, false
}

// parsePermissionFields reads the command or file target of a Command Code
// permission dialog from its title and structured body labels.
func parsePermissionFields(d *claudechat.Dialog) (command, toolName, path, workingDir, barePath string, cutOff bool) {
	if d == nil || d.Kind != "permission" {
		return "", "", "", "", "", false
	}
	title := strings.TrimSpace(d.Title)
	if rest, ok := cmdShellSubtitleRest(title); ok {
		cmd := strings.TrimLeft(strings.TrimSpace(rest), ": ")
		cmd, cut := trimCommandSentence(cmd)
		wd, wdCut := dialogWorkingDirectory(d)
		unexplained := hasUnexplainedShellBody(d)
		return cmd, "", "", wd, "", cut || wdCut || unexplained
	}
	if m := cmdFileTitleRE.FindStringSubmatch(title); m != nil {
		verb := strings.ToLower(m[1])
		tool := "Edit"
		switch verb {
		case "create", "write", "overwrite":
			tool = "Write"
		}
		p := trimDialogPath(m[2])
		unexplained := hasUnexplainedFileBody(d)
		if isBareFileName(p) {
			return "", tool, "", "", p, unexplained
		}
		return "", tool, p, "", "", claudechat.CutOffText(p) || unexplained
	}
	lines := append(append([]string{}, d.Lines...), d.Body...)
	for i, line := range lines {
		label := trimDialogPath(line)
		tool, rest, ok := parseFileHeadingLine(label)
		if !ok {
			continue
		}
		if rest != "" {
			p := trimDialogPath(rest)
			unexplained := hasUnexplainedFileBody(d)
			if isBareFileName(p) {
				return "", tool, "", "", p, unexplained
			}
			return "", tool, p, "", "", claudechat.CutOffText(p) || unexplained
		}
		for j := i + 1; j < len(lines); j++ {
			cand := strings.TrimSpace(lines[j])
			if cand == "" || isRule(cand) || isCmdDialogFooterLine(cand) || strings.HasPrefix(cand, "⚠") {
				continue
			}
			p := trimDialogPath(cand)
			if isBareFileName(p) {
				return "", tool, "", "", p, false
			}
			return "", tool, p, "", "", claudechat.CutOffText(p)
		}
	}
	if isCmdTrustDialog(d) {
		return "", "", "", "", "", false
	}
	return "", "", "", "", "", true
}

func hasUnexplainedShellBody(d *claudechat.Dialog) bool {
	seenHeading := false
	seenWD := false
	seenExplain := false
	for _, line := range append(append([]string{}, d.Lines...), d.Body...) {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		if !seenHeading && strings.EqualFold(t, "Execute Shell Command") {
			seenHeading = true
			continue
		}
		if !seenWD && strings.HasPrefix(strings.ToLower(t), strings.ToLower(workingDirLabel)) {
			seenWD = true
			continue
		}
		if !seenExplain && isCmdExplainFooterLine(t) {
			seenExplain = true
			continue
		}
		if strings.HasPrefix(t, "⚠") {
			continue
		}
		return true
	}
	return false
}

func hasUnexplainedFileBody(d *claudechat.Dialog) bool {
	inWarning := false
	for _, line := range append(append([]string{}, d.Lines...), d.Body...) {
		t := strings.TrimSpace(line)
		if t == "" {
			inWarning = false
			continue
		}
		if _, _, ok := parseFileHeadingLine(trimDialogPath(t)); ok {
			inWarning = false
			continue
		}
		if strings.HasPrefix(t, "⚠") {
			inWarning = true
			continue
		}
		if inWarning {
			continue
		}
		return true
	}
	return false
}

func isCmdTrustDialog(d *claudechat.Dialog) bool {
	lower := strings.ToLower(strings.TrimSpace(d.Title))
	return strings.HasPrefix(lower, "do you trust ") || strings.HasPrefix(lower, "trust this ")
}

// parseFileHeadingLine recognises a Command Code file dialog heading such as
// "Edit File src/main.go", "Edit File" or "Create File: /work/x.go".
func parseFileHeadingLine(label string) (tool, rest string, ok bool) {
	lower := strings.ToLower(label)
	for _, h := range []struct {
		prefix string
		tool   string
	}{
		{"edit file", "Edit"},
		{"modify file", "Edit"},
		{"overwrite file", "Edit"},
		{"create file", "Write"},
		{"write file", "Write"},
	} {
		if lower == h.prefix || lower == h.prefix+":" {
			return h.tool, "", true
		}
		if strings.HasPrefix(lower, h.prefix+" ") || strings.HasPrefix(lower, h.prefix+": ") {
			rest := strings.TrimLeft(strings.TrimSpace(label[len(h.prefix):]), ": ")
			if rest != "" {
				return h.tool, rest, true
			}
		}
	}
	return "", "", false
}

// isBareFileName reports whether p is only a base name with no folder part. A
// Command Code file prompt shows only the base name for a path outside the
// working folder and outside home, so a bare name in the prompt is not a
// target the rule can place inside the folder.
func isBareFileName(p string) bool {
	return p == "" || !strings.ContainsAny(p, "/\\")
}

var cmdFileTitleRE = regexp.MustCompile(`(?i)^do you want to (make this edit to|create|write|edit|modify|overwrite)\s+(.+?)\?$`)

func trimCommandSentence(s string) (string, bool) {
	s = strings.TrimSpace(s)
	cutOff := strings.HasSuffix(s, "...") && !strings.HasSuffix(s, "/...") && !strings.HasSuffix(s, "/....")
	switch {
	case strings.HasSuffix(s, "/...."):
		s = strings.TrimSuffix(s, ".")
	case strings.HasSuffix(s, ".") && !strings.HasSuffix(s, "/..."):
		s = strings.TrimSuffix(s, ".")
	}
	if claudechat.CutOffText(s) {
		cutOff = true
	}
	return strings.TrimSpace(s), cutOff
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

// parseVersion reads the Command Code version from the header line.
func parseVersion(lines []string) string {
	for _, line := range lines {
		if m := versionRE.FindStringSubmatch(line); m != nil {
			return m[1]
		}
	}
	return ""
}

// parseModelsHeader reads the model and effort from the "# models:" header.
func parseModelsHeader(lines []string) (model, effort string) {
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if !strings.HasPrefix(t, "# models:") {
			continue
		}
		if m := modelsRE.FindStringSubmatch(t); m != nil {
			return strings.TrimSpace(m[1]), strings.TrimSpace(m[2])
		}
	}
	return "", ""
}

// parseMode reads the permission mode from the footer lines. The mode line
// carries the "[shift+tab]" hint; a plain "? for shortcuts" footer means the
// default mode.
func parseMode(lines []string) string {
	bottom := bottomNonEmpty(lines, 12)
	for i := len(bottom) - 1; i >= 0; i-- {
		line := strings.ToLower(strings.TrimSpace(bottom[i]))
		switch {
		case strings.Contains(line, "accept edits on") && strings.Contains(line, "[shift+tab]"):
			return ModeAcceptEdits
		case strings.Contains(line, "plan mode") && strings.Contains(line, "[shift+tab]"):
			return ModePlan
		case strings.Contains(line, "don't-ask on") && strings.Contains(line, "[shift+tab]"):
			return ModeDontAsk
		case strings.Contains(line, "permission bypass on") && strings.Contains(line, "[shift+tab]"):
			return ModeYolo
		}
	}
	for _, line := range bottom {
		if strings.Contains(line, "? for shortcuts") {
			return ModeDefault
		}
	}
	return ""
}

// parseWorking reads the live status line from the bottom of the screen.
func parseWorking(lines []string) (bool, string) {
	bottom := bottomNonEmpty(lines, 15)
	for i := len(bottom) - 1; i >= 0; i-- {
		line := bottom[i]
		idx := strings.Index(line, workingHint)
		if idx < 0 {
			continue
		}
		status := strings.TrimSpace(line[:idx])
		if status == "" {
			status = strings.TrimSpace(line)
		}
		return true, status
	}
	if box := inputBoxIndex(lines); box > 1 {
		for i := box - 2; i >= 0; i-- {
			t := strings.TrimSpace(lines[i])
			if t == "" {
				continue
			}
			if m := narrowWorkingRE.FindStringSubmatch(t); m != nil {
				return true, strings.TrimSpace(m[1])
			}
			break
		}
	}
	return false, ""
}

// parseInputEmpty reports whether the input box holds only the placeholder. A
// screen without an input box (a dialog is open) is not empty.
func parseInputEmpty(lines []string) bool {
	idx := inputBoxIndex(lines)
	if idx < 0 {
		return false
	}
	t := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(lines[idx]), "❯"))
	return t == "" || t == inputPlaceholder
}

// inputBoxIndex returns the index of the chat input line: the line between the
// two horizontal rules of the input box. It returns -1 when no input box is
// visible (a dialog or the startup screen).
func inputBoxIndex(lines []string) int {
	for i := len(lines) - 1; i >= 2; i-- {
		if !isRule(lines[i]) || !isRule(lines[i-2]) {
			continue
		}
		mid := lines[i-1]
		if isRule(mid) {
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(mid), "❯") {
			return i - 1
		}
	}
	return -1
}

// isRule reports whether line is a horizontal rule of the dialog or input box.
func isRule(line string) bool {
	t := strings.TrimSpace(line)
	if utf8.RuneCountInString(t) < 10 {
		return false
	}
	for _, r := range t {
		switch r {
		case '─', '━', '═':
		default:
			return false
		}
	}
	return true
}

// bottomNonEmpty returns the last n non-empty trimmed lines.
func bottomNonEmpty(lines []string, n int) []string {
	out := make([]string, 0, n)
	for i := len(lines) - 1; i >= 0 && len(out) < n; i-- {
		if t := strings.TrimSpace(lines[i]); t != "" {
			out = append(out, t)
		}
	}
	// Put them back in screen order.
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// parseDialog reads an open Command Code dialog from the bottom of the screen.
// A dialog it cannot read is nil, so the owner answers it in the terminal.
func parseDialog(lines []string) *claudechat.Dialog {
	if len(lines) == 0 {
		return nil
	}
	if d := parsePermissionDialog(lines); d != nil {
		return d
	}
	scope := len(lines) - maxDialogScan
	if scope < 0 {
		scope = 0
	}
	return parseQuestionDialog(lines[scope:])
}

// isPermissionFooter reports whether line is the key-hint footer of a Command
// Code permission or folder-trust dialog, excluding interactive pickers such
// as /model ("type to search") and /providers ("esc close"). A shell command
// line that copies the footer inside "Command Code needs to execute …." ends
// with a sentence period and does not match.
func isPermissionFooter(line string) bool {
	trimmed := strings.TrimSpace(line)
	if strings.HasSuffix(trimmed, ".") {
		return false
	}
	lower := strings.ToLower(trimmed)
	if strings.Contains(lower, trustHint) {
		return true
	}
	if !strings.Contains(lower, permissionHint) {
		return false
	}
	if strings.Contains(lower, "type to search") || strings.Contains(lower, "esc close") || strings.Contains(lower, "esc to go back") {
		return false
	}
	return true
}

// isPickerFooter reports whether line belongs to an interactive picker (/model,
// /providers, /effort) rather than an ask dialog.
func isPickerFooter(line string) bool {
	lower := strings.ToLower(strings.TrimSpace(line))
	return strings.Contains(lower, "type to search") ||
		strings.Contains(lower, "esc close") ||
		strings.Contains(lower, "esc to go back")
}

// parsePermissionDialog reads a permission, confirmation or folder-trust
// dialog: a rule, the title and body, a bottom option block with real
// permission labels, and the bottom navigation footer.
func parsePermissionDialog(lines []string) *claudechat.Dialog {
	lastNonEmpty := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) != "" {
			lastNonEmpty = i
			break
		}
	}
	if lastNonEmpty < 0 || !isPermissionFooter(lines[lastNonEmpty]) {
		return nil
	}
	hint := lastNonEmpty
	end := hint
	for end > 0 && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	opts, first := findCmdPermissionOptions(lines, end)
	if len(opts) == 0 || first <= 0 {
		return nil
	}
	rule := findCmdPermissionRule(lines, first)
	if rule < 0 {
		return &claudechat.Dialog{Kind: "permission", Title: "Command Code needs to execute …", Options: opts}
	}
	ruleWidth := utf8.RuneCountInString(strings.TrimSpace(lines[rule]))
	raw := make([]string, 0, first-rule-1)
	for i := rule + 1; i < first; i++ {
		raw = append(raw, lines[i])
	}
	title, body := permissionText(raw, ruleWidth)
	return &claudechat.Dialog{Kind: "permission", Title: title, Lines: body, Options: opts}
}

// findCmdPermissionOptions finds the trailing contiguous numbered permission
// option block (1..N, N >= 2) directly above end, matched by real permission
// labels so numbered rows inside a multi-line command stay in the command.
func findCmdPermissionOptions(lines []string, end int) ([]claudechat.DialogOption, int) {
	if end <= 0 {
		return nil, -1
	}
	type item struct {
		idx int
		num int
		nl  numberedLine
	}
	var rev []item
	var pendingCont []string
	selectedCount := 0
	for i := end - 1; i >= 0; i-- {
		line := lines[i]
		t := strings.TrimSpace(line)
		if t == "" || isRule(line) {
			break
		}
		nl, ok := parseNumberedLine(line)
		if !ok {
			if leadingSpace(line) > 0 {
				pendingCont = append([]string{t}, pendingCont...)
				continue
			}
			break
		}
		num := 0
		for k := 0; k < len(nl.key); k++ {
			num = num*10 + int(nl.key[k]-'0')
		}
		if num < 1 {
			break
		}
		if len(rev) > 0 && num != rev[len(rev)-1].num-1 {
			break
		}
		label := nl.label
		if len(pendingCont) > 0 {
			label = strings.TrimSpace(label + " " + strings.Join(pendingCont, " "))
			pendingCont = nil
		}
		isLast := len(rev) == 0
		if !isCmdPermissionOptionLabel(label, num == 1, isLast) {
			break
		}
		if nl.selected {
			selectedCount++
			if selectedCount > 1 {
				break
			}
		}
		nl.label = label
		rev = append(rev, item{idx: i, num: num, nl: nl})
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
			Key:      it.nl.key,
			Label:    it.nl.label,
			Selected: it.nl.selected,
			Checked:  it.nl.checked,
		})
		anySelected = anySelected || it.nl.selected
	}
	if !anySelected {
		opts[0].Selected = true
	}
	return opts, rev[len(rev)-1].idx
}

func isCmdPermissionOptionLabel(label string, isFirst, isLast bool) bool {
	lower := strings.ToLower(strings.TrimSpace(label))
	if isLast {
		return lower == "no" || strings.HasPrefix(lower, "no,") || strings.HasPrefix(lower, "no ") ||
			lower == "cancel" || lower == "reject" || lower == "deny"
	}
	if isFirst {
		return lower == "yes" || strings.HasPrefix(lower, "yes,") || strings.HasPrefix(lower, "yes ") ||
			strings.HasPrefix(lower, "allow")
	}
	return strings.HasPrefix(lower, "yes,") || strings.HasPrefix(lower, "yes ") ||
		strings.HasPrefix(lower, "allow") || strings.HasPrefix(lower, "always")
}

// findCmdPermissionRule locates the outer top rule of a permission dialog above
// first, skipping any inner horizontal rule printed inside the command itself.
func findCmdPermissionRule(lines []string, first int) int {
	best := -1
	boxIdx := inputBoxIndex(lines[:first])
	minIdx := 0
	if boxIdx >= 0 {
		minIdx = boxIdx + 2
	}
	for i := first - 1; i >= minIdx; i-- {
		if !isRule(lines[i]) {
			continue
		}
		if best < 0 {
			best = i
		}
		if hasCmdDialogHeadingAfter(lines, i+1, first) {
			best = i
		}
	}
	return best
}

func hasCmdDialogHeadingAfter(lines []string, from, limit int) bool {
	for i := from; i < limit; i++ {
		t := strings.TrimSpace(lines[i])
		if t == "" {
			continue
		}
		if strings.EqualFold(t, "Execute Shell Command") {
			return true
		}
		if _, ok := cmdShellSubtitleRest(t); ok {
			return true
		}
		if _, _, ok := parseFileHeadingLine(trimDialogPath(t)); ok {
			return true
		}
		lower := strings.ToLower(t)
		return strings.HasPrefix(lower, "do you trust ") || strings.HasPrefix(lower, "do you want to ")
	}
	return false
}

// permissionRow is one non-empty dialog row between the horizontal rule and
// the options, with the paragraph it belongs to (a blank row separates).
type permissionRow struct {
	text string
	para int
}

// permissionRows splits raw dialog rows into trimmed rows grouped by paragraph.
func permissionRows(raw []string) []permissionRow {
	var rows []permissionRow
	para := -1
	blank := true
	for _, line := range raw {
		t := strings.TrimSpace(line)
		if t == "" {
			blank = true
			continue
		}
		if blank {
			para++
			blank = false
		}
		rows = append(rows, permissionRow{text: t, para: para})
	}
	return rows
}

// endsWithBlank reports whether raw ends with a blank row.
func endsWithBlank(raw []string) bool {
	if len(raw) == 0 {
		return false
	}
	return strings.TrimSpace(raw[len(raw)-1]) == ""
}

// dialogBodyLines builds the dialog's lines from the rows outside the ask
// sentence. A wrapped "Working directory:" path is joined back into one line.
func dialogBodyLines(rows []permissionRow, ruleWidth int) []string {
	body := make([]string, 0, len(rows))
	for i := 0; i < len(rows); i++ {
		t := rows[i].text
		if !strings.HasPrefix(strings.ToLower(t), strings.ToLower(workingDirLabel)) {
			body = append(body, t)
			continue
		}
		colon := strings.Index(t, ":")
		if colon < 0 {
			body = append(body, t)
			continue
		}
		label := t[:colon+1]
		value := strings.TrimSpace(t[colon+1:])
		prevLen := utf8.RuneCountInString(t)
		j := i + 1
		for j < len(rows) && rows[j].para == rows[i].para && !isCmdDialogFooterLine(rows[j].text) {
			part := rows[j].text
			if ruleWidth > 0 && prevLen >= ruleWidth {
				value += part
			} else {
				value += " " + part
			}
			prevLen = utf8.RuneCountInString(part)
			j++
		}
		if value == "" {
			body = append(body, label)
		} else {
			body = append(body, label+" "+value)
		}
		i = j - 1
	}
	return body
}

// permissionText picks the sentence that states the ask as the title and keeps
// the rest as the dialog's lines. A Command Code shell ask wraps over as many
// rows as it needs: every row between the ask sentence and the trailing dialog
// footer joins the title with a newline, and trailing chrome (the exact
// explain hint and an optional blank-separated Working directory paragraph) is
// matched only from the bottom. Any unexplained row or missing closing period
// marks the title cut off so the classifier classes the ask heavy and outside.
func permissionText(raw []string, ruleWidth int) (string, []string) {
	rows := permissionRows(raw)
	shellIdx := -1
	for i, r := range rows {
		if _, ok := cmdShellSubtitleRest(r.text); ok {
			shellIdx = i
			break
		}
	}
	if shellIdx >= 0 {
		cmdEnd := len(rows)
		hasFooter := false

		// 1. Optional single-row explain footer at the very bottom, in its own paragraph.
		if cmdEnd > shellIdx+1 &&
			rows[cmdEnd-1].para > rows[cmdEnd-2].para &&
			isCmdExplainFooterLine(rows[cmdEnd-1].text) {
			cmdEnd--
			hasFooter = true
		}

		// 2. Optional blank-separated "Working directory:" paragraph directly
		// above the explain footer (or above a trailing blank before options),
		// only when the command paragraph above it already ended with "." and
		// every continuation row in the paragraph was hard-wrapped at ruleWidth.
		if cmdEnd > shellIdx+1 && (hasFooter || endsWithBlank(raw)) {
			p := rows[cmdEnd-1].para
			wdStart := cmdEnd - 1
			for wdStart > shellIdx+1 && rows[wdStart-1].para == p {
				wdStart--
			}
			if rows[wdStart].para > rows[wdStart-1].para &&
				strings.HasPrefix(strings.ToLower(rows[wdStart].text), strings.ToLower(workingDirLabel)) &&
				strings.HasSuffix(rows[wdStart-1].text, ".") {
				wrappedOK := true
				for k := wdStart + 1; k < cmdEnd; k++ {
					if ruleWidth <= 0 || utf8.RuneCountInString(rows[k-1].text) < ruleWidth {
						wrappedOK = false
						break
					}
				}
				if wrappedOK {
					cmdEnd = wdStart
					hasFooter = true
				}
			}
		}

		boundaryKnown := hasFooter || endsWithBlank(raw)
		parts := make([]string, 0, cmdEnd-shellIdx)
		for k := shellIdx; k < cmdEnd; k++ {
			parts = append(parts, rows[k].text)
		}
		title := strings.TrimSpace(strings.Join(parts, "\n"))
		unknownEnd := !strings.HasSuffix(title, ".") || strings.HasSuffix(title, "/...")
		if !boundaryKnown || unknownEnd {
			title += "…"
		}
		rest := make([]permissionRow, 0, len(rows)-(cmdEnd-shellIdx))
		for i, r := range rows {
			if i >= shellIdx && i < cmdEnd {
				continue
			}
			rest = append(rest, r)
		}
		return title, dialogBodyLines(rest, ruleWidth)
	}
	idx := -1
	for i, r := range rows {
		if strings.HasSuffix(r.text, "?") {
			idx = i
		}
	}
	if idx < 0 {
		for i, r := range rows {
			if strings.Contains(r.text, " needs to ") {
				idx = i
				break
			}
		}
	}
	if idx < 0 && len(rows) > 0 {
		idx = len(rows) - 1
	}
	if idx < 0 {
		return "", []string{}
	}
	rest := make([]permissionRow, 0, len(rows)-1)
	for i, r := range rows {
		if i != idx {
			rest = append(rest, r)
		}
	}
	return rows[idx].text, dialogBodyLines(rest, ruleWidth)
}

// parseQuestionDialog reads an ask_user_question or plan confirmation dialog
// from the screen: the question with its options and descriptions, or its
// review page.
func parseQuestionDialog(lines []string) *claudechat.Dialog {
	rule := lastRule(lines)
	if rule < 0 {
		return nil
	}
	block := lines[rule+1:]
	start := 0
	for start < len(block) && strings.TrimSpace(block[start]) == "" {
		start++
	}
	if start >= len(block) {
		return nil
	}
	for i := start; i < len(block); i++ {
		if isPickerFooter(block[i]) {
			return nil
		}
	}
	var tabs []claudechat.DialogTab
	chipsIdx := -1
	if parsed, ok := parseChipsLine(block[start]); ok {
		tabs = parsed
		chipsIdx = start
	}
	reviewFooterIdx := -1
	multiFooterIdx := -1
	for i := len(block) - 1; i > start; i-- {
		lower := strings.ToLower(block[i])
		if reviewFooterIdx < 0 && strings.Contains(lower, reviewFooter) {
			reviewFooterIdx = i
		}
		if multiFooterIdx < 0 && strings.Contains(lower, multiQuestionFooter) {
			multiFooterIdx = i
		}
	}
	isReview := reviewFooterIdx >= 0 || activeChipIsReview(tabs)

	limit := len(block)
	if reviewFooterIdx >= 0 && reviewFooterIdx < limit {
		limit = reviewFooterIdx
	}
	if multiFooterIdx >= 0 && multiFooterIdx < limit {
		limit = multiFooterIdx
	}

	textStart := start
	if chipsIdx >= 0 {
		textStart = chipsIdx + 1
	}

	// On the review page, answered questions are also numbered ("1. Which color
	// do you want to pick?"), so the action menu ("1. Submit", "2. Cancel") is
	// the last "1." option block before the footer.
	first := -1
	if isReview {
		for i := limit - 1; i >= textStart; i-- {
			if nl, ok := parseNumberedLine(block[i]); ok && nl.key == "1" {
				first = i
				break
			}
		}
	} else {
		for i := textStart; i < limit; i++ {
			if _, ok := parseNumberedLine(block[i]); ok {
				first = i
				break
			}
		}
	}
	if first < 0 {
		return nil
	}
	end := limit
	for end > first && strings.TrimSpace(block[end-1]) == "" {
		end--
	}
	opts, multi := parseDialogOptions(block, first, end, "question")
	if len(opts) == 0 {
		return nil
	}
	looksQuestion := chipsIdx >= 0 || isReview || multiFooterIdx >= 0 ||
		hasWriteIn(opts) || multi || isPlanQuestion(block[textStart:first])
	if !looksQuestion {
		return nil
	}
	if isReview {
		return &claudechat.Dialog{
			Kind:    "question",
			Title:   "Review your answers",
			Body:    reviewBody(block[textStart:first]),
			Lines:   []string{},
			Tabs:    tabs,
			Options: opts,
		}
	}
	var titleLines []string
	for i := textStart; i < first; i++ {
		if t := strings.TrimSpace(block[i]); t != "" {
			titleLines = append(titleLines, t)
		}
	}
	title := strings.Join(titleLines, " ")
	if title == "" {
		title = "Question"
	}
	return &claudechat.Dialog{
		Kind:    "question",
		Title:   title,
		Lines:   []string{},
		Tabs:    tabs,
		Options: opts,
		Multi:   multi,
	}
}

// isPlanQuestion recognizes Command Code's single-question plan prompts, which
// omit the tab row and the free-text write-in option.
func isPlanQuestion(headerLines []string) bool {
	joined := strings.ToLower(strings.TrimSpace(strings.Join(headerLines, " ")))
	return strings.Contains(joined, "enter plan mode for read-only exploration and planning?") ||
		strings.Contains(joined, "exit plan mode and begin implementation?") ||
		strings.Contains(joined, "plan ready for review. begin implementation?")
}

// lastRule returns the index of the last horizontal rule line, or -1.
func lastRule(lines []string) int {
	for i := len(lines) - 1; i >= 0; i-- {
		if isRule(lines[i]) {
			return i
		}
	}
	return -1
}

// parseChipsLine reads a question progress line such as
// "● Color choice | ◯ Review": each chip starts with a status glyph followed by
// its label. It returns false when any chip is malformed.
func parseChipsLine(line string) ([]claudechat.DialogTab, bool) {
	if !strings.Contains(line, "|") {
		return nil, false
	}
	parts := strings.Split(line, "|")
	if len(parts) < 2 {
		return nil, false
	}
	tabs := make([]claudechat.DialogTab, 0, len(parts))
	for _, part := range parts {
		tab, ok := parseChip(part)
		if !ok {
			return nil, false
		}
		tabs = append(tabs, tab)
	}
	return tabs, true
}

// parseChip reads one status chip: a glyph (●, ◯, ✔, …) and its label.
func parseChip(part string) (claudechat.DialogTab, bool) {
	part = strings.TrimSpace(part)
	runes := []rune(part)
	if len(runes) < 2 {
		return claudechat.DialogTab{}, false
	}
	glyph := runes[0]
	done, active := false, false
	switch glyph {
	case '●', '◉', '◐', '◑':
		active = true
	case '✔', '✓', '☑', '☒':
		done = true
	case '◯', '○', '•', '·':
	default:
		return claudechat.DialogTab{}, false
	}
	label := strings.TrimSpace(string(runes[1:]))
	if label == "" {
		return claudechat.DialogTab{}, false
	}
	return claudechat.DialogTab{Label: label, Done: done, Active: active}, true
}

// activeChipIsReview reports whether the Review chip is the current step.
func activeChipIsReview(tabs []claudechat.DialogTab) bool {
	for _, tab := range tabs {
		if tab.Active && strings.EqualFold(strings.TrimSpace(tab.Label), "Review") {
			return true
		}
	}
	return false
}

// hasWriteIn reports whether the dialog offers the question tool's free-text
// option.
func hasWriteIn(opts []claudechat.DialogOption) bool {
	for _, opt := range opts {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(opt.Label)), "type something") {
			return true
		}
	}
	return false
}

// reviewBody turns the review page's numbered questions and their indented
// answers into the body lines the chat card renders: the question, then
// "→ answer".
func reviewBody(lines []string) []string {
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "⚠") {
			continue
		}
		if m := reviewQuestionRE.FindStringSubmatch(t); m != nil {
			out = append(out, m[2])
			continue
		}
		if len(out) == 0 {
			out = append(out, t)
			continue
		}
		if strings.HasPrefix(out[len(out)-1], "→ ") {
			out[len(out)-1] += ", " + t
		} else {
			out = append(out, "→ "+t)
		}
	}
	return out
}

// numberedLine is one parsed option line of a dialog.
type numberedLine struct {
	key      string
	label    string
	selected bool
	checked  bool
	hasCheck bool
	labelCol int
}

// parseNumberedLine parses a numbered dialog option such as
// "❯ 1. Yes", "  1. [✔] Red", or "  2. No, or tell Command Code what to do instead…".
func parseNumberedLine(line string) (numberedLine, bool) {
	pos := 0
	for pos < len(line) && (line[pos] == ' ' || line[pos] == '\t') {
		pos++
	}
	indent := pos
	selected := false
	rest := line[pos:]
	for _, cursor := range []string{"❯", "›", ">"} {
		if strings.HasPrefix(rest, cursor) {
			selected = true
			pos += len(cursor)
			rest = line[pos:]
			j := 0
			for j < len(rest) && rest[j] == ' ' {
				j++
			}
			pos += j
			break
		}
	}
	start := pos
	for pos < len(line) && line[pos] >= '0' && line[pos] <= '9' {
		pos++
	}
	if pos == start || pos >= len(line) || line[pos] != '.' {
		return numberedLine{}, false
	}
	key := line[start:pos]
	pos++
	for pos < len(line) && line[pos] == ' ' {
		pos++
	}
	label := strings.TrimRightFunc(line[pos:], unicode.IsSpace)
	if label == "" {
		return numberedLine{}, false
	}
	labelCol := indent + utf8.RuneCountInString(line[indent:pos])
	checked, hasCheck := false, false
	if stripped, c, ok := cutCheckbox(label); ok {
		label = stripped
		checked = c
		hasCheck = true
	}
	if label == "" {
		return numberedLine{}, false
	}
	return numberedLine{
		key:      key,
		label:    label,
		selected: selected,
		checked:  checked,
		hasCheck: hasCheck,
		labelCol: labelCol,
	}, true
}

// cutCheckbox strips a leading "[ ] " or "[✔] " multi-select checkbox from s.
func cutCheckbox(s string) (rest string, checked, ok bool) {
	for _, prefix := range []struct {
		mark    string
		checked bool
	}{
		{"[ ] ", false},
		{"[✔] ", true},
		{"[✓] ", true},
		{"[x] ", true},
		{"[X] ", true},
	} {
		if after, found := strings.CutPrefix(s, prefix.mark); found {
			return strings.TrimSpace(after), prefix.checked, true
		}
	}
	return s, false, false
}

// parseKeylessSubmit parses the unnumbered "Submit" or "Next" button row that
// Command Code renders at the bottom of a multi-select question.
func parseKeylessSubmit(line string) (label string, selected, ok bool) {
	t := strings.TrimSpace(line)
	for _, cursor := range []string{"❯", "›", ">"} {
		if after, found := strings.CutPrefix(t, cursor); found {
			selected = true
			t = strings.TrimSpace(after)
			break
		}
	}
	if strings.EqualFold(t, "Submit") || strings.EqualFold(t, "Next") {
		return t, selected, true
	}
	return "", false, false
}

// parseDialogOptions reads the numbered option list from lines[start..end].
// kind is "permission" (labels only; wrapped lines continue the label) or
// "question" (lines at the label column are an option's description).
func parseDialogOptions(lines []string, start, end int, kind string) ([]claudechat.DialogOption, bool) {
	opts := []claudechat.DialogOption{}
	var current *claudechat.DialogOption
	var labelCol int
	anySelected := false
	multi := false
	for i := start; i < end; i++ {
		line := lines[i]
		if nl, ok := parseNumberedLine(line); ok {
			if kind == "question" && nl.hasCheck {
				multi = true
			}
			opts = append(opts, claudechat.DialogOption{
				Key:      nl.key,
				Label:    nl.label,
				Selected: nl.selected,
				Checked:  nl.checked,
			})
			current = &opts[len(opts)-1]
			labelCol = nl.labelCol
			anySelected = anySelected || nl.selected
			continue
		}
		if kind == "question" && multi {
			if submitLabel, sel, ok := parseKeylessSubmit(line); ok {
				opts = append(opts, claudechat.DialogOption{
					Label:    submitLabel,
					Selected: sel,
				})
				current = nil
				anySelected = anySelected || sel
				continue
			}
		}
		if current == nil {
			continue
		}
		t := strings.TrimSpace(line)
		if t == "" || isRule(line) {
			continue
		}
		indent := utf8.RuneCountInString(line[:leadingSpace(line)])
		if kind == "question" && indent >= labelCol {
			if current.Description == "" {
				current.Description = t
			} else {
				current.Description += " " + t
			}
			continue
		}
		if indent > 0 {
			current.Label = strings.TrimSpace(current.Label + " " + t)
			continue
		}
	}
	if len(opts) > 0 && !anySelected {
		opts[0].Selected = true
	}
	return opts, multi
}

// leadingSpace returns the number of leading whitespace bytes of line.
func leadingSpace(line string) int {
	i := 0
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	return i
}

// OptionKey returns the numbered key of Command Code's "yes, this once" option
// on a permission or folder-trust dialog ("Yes" or "Yes, proceed"). It never
// picks an option that allows the action for the session or project ("Yes,
// don't ask again..." or "Yes, allow all edits this session") or changes mode.
func OptionKey(d *claudechat.Dialog) (string, bool) {
	if d == nil || d.Kind != "permission" {
		return "", false
	}
	for _, opt := range d.Options {
		if opt.Key == "" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(opt.Label)) {
		case "yes", "yes, proceed":
			return opt.Key, true
		}
	}
	return "", false
}

// AnswerKeySeqs returns the key sequences that select option target (0-based)
// in an open Command Code dialog: arrow movements from the currently selected
// row followed by Enter.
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
	diff := target - selected
	if diff < 0 {
		diff = -diff
	}
	seqs := make([][]byte, 0, diff+1)
	for selected < target {
		seqs = append(seqs, []byte(keyDown))
		selected++
	}
	for selected > target {
		seqs = append(seqs, []byte(keyUp))
		selected--
	}
	seqs = append(seqs, []byte("\r"))
	return seqs
}
