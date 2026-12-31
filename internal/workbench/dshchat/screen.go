package dshchat

import (
	"regexp"
	"strings"

	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

const (
	// statusPrefix starts the live status line the simple terminal keeps at
	// the bottom of the pane. A dsh pane always ends with one.
	statusPrefix = "[dsh]"
	// permissionHeading starts the permission block the simple terminal prints
	// when dsh asks for a permission.
	permissionHeading = "Permission requested:"
	// inputPrefix precedes the tool input shown under a permission heading.
	inputPrefix = "input:"
	// InlineNewline is the marker `lana workbench dsh` prints for a newline
	// inside one terminal row; the permission reader turns it back into a
	// newline so a multi-line command keeps all its lines.
	InlineNewline = " ⏎ "
)

var (
	// numberedOptionRE matches a numbered option row of the permission block.
	numberedOptionRE = regexp.MustCompile(`^(\d+)\.\s+(.+)$`)
)

// Screen is what a dsh pane's visible rows say about the conversation: whether
// dsh is working or idle, the permission dialog it waits on, the chat input
// and whether the pane exited.
type Screen struct {
	Working    bool               // the status line says "[dsh] working"
	Idle       bool               // the status line is the idle input prompt
	Exited     bool               // the status line says "[dsh] exited"
	Status     string             // status text, e.g. "working" or "waiting for permission"
	Model      string             // model named by the pane, "" when not shown
	Input      string             // typed input text ("" when empty)
	InputEmpty bool               // the input holds no typed text
	Command    string             // shell command named by an open permission dialog
	ToolName   string             // tool named by an open permission dialog
	Path       string             // target path of a file permission dialog
	CutOff     bool               // the command or path text is cut off on screen
	Dialog     *claudechat.Dialog // open permission dialog, or nil
}

// ParseScreen reads the visible screen rows of the simple terminal into the
// live state the chat view shows. It never panics: a nil or empty slice is
// accepted and short or odd lines are ignored.
func ParseScreen(lines []string) Screen {
	var s Screen
	last := lastNonEmpty(lines)
	if last == "" {
		return s
	}
	trimmed := strings.TrimSpace(last)
	if !strings.HasPrefix(trimmed, statusPrefix) {
		return s
	}
	rest := strings.TrimSpace(strings.TrimPrefix(trimmed, statusPrefix))
	switch {
	case rest == "permission wait" || strings.HasPrefix(rest, "permission"):
		s.Status = "waiting for permission"
		var unknown bool
		s.Dialog, unknown = parsePermissionDialog(lines)
		if s.Dialog != nil {
			s.Command, s.ToolName, s.Path, s.CutOff = parsePermissionTarget(s.Dialog)
			if unknown {
				s.CutOff = true
			}
		}
	case strings.HasPrefix(rest, "working"):
		s.Working = true
		s.Status = "working"
	case strings.HasPrefix(rest, "exited"):
		s.Exited = true
		s.Status = strings.TrimSpace(strings.TrimPrefix(rest, "exited"))
	case strings.HasPrefix(rest, ">"):
		s.Idle = true
		input := strings.TrimPrefix(rest, ">")
		input = strings.TrimPrefix(input, " ")
		s.Input = input
		s.InputEmpty = strings.TrimSpace(input) == ""
	}
	return s
}

// lastNonEmpty returns the last row with non-space text, or "".
func lastNonEmpty(lines []string) string {
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) != "" {
			return lines[i]
		}
	}
	return ""
}

// parsePermissionDialog reads the open permission block above the bottom
// "[dsh] permission wait" status line: it finds the trailing numbered option
// block by real option labels from the bottom, finds the outer
// "Permission requested: <title>" heading above it, takes every row between the
// heading and the options into the ask, and reports unknown=true whenever any
// row is not a clean "  input: …" line.
func parsePermissionDialog(lines []string) (*claudechat.Dialog, bool) {
	statusIdx := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) != "" {
			statusIdx = i
			break
		}
	}
	if statusIdx <= 0 {
		return nil, false
	}
	opts, optStart := findDshPermissionOptions(lines, statusIdx)
	if len(opts) == 0 || optStart <= 0 {
		return nil, false
	}
	heading := findDshPermissionHeading(lines, optStart)
	if heading < 0 {
		// Options and "[dsh] permission wait" are on screen, so an ask is open
		// whose heading scrolled off the top.
		var body []string
		for i := 0; i < optStart; i++ {
			if t := strings.TrimSpace(lines[i]); t != "" {
				body = append(body, inlineNewlines(t))
			}
		}
		return &claudechat.Dialog{
			Kind:    "permission",
			Title:   "permission",
			Lines:   body,
			Body:    body,
			Options: opts,
		}, true
	}

	headingText := strings.TrimSpace(lines[heading])
	title := strings.TrimSpace(strings.TrimPrefix(headingText, permissionHeading))
	d := &claudechat.Dialog{
		Kind:    "permission",
		Title:   title,
		Lines:   []string{headingText},
		Options: opts,
	}
	var body []string
	unknown := false
	for i := heading + 1; i < optStart; i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "   ") && strings.HasPrefix(trimmed, inputPrefix) {
			text := inlineNewlines(strings.TrimSpace(strings.TrimPrefix(trimmed, inputPrefix)))
			if text != "" {
				body = append(body, text)
			} else {
				unknown = true
			}
			d.Lines = append(d.Lines, inlineNewlines(line))
			continue
		}
		unknown = true
		text := inlineNewlines(trimmed)
		body = append(body, text)
		d.Lines = append(d.Lines, inlineNewlines(line))
	}
	for _, opt := range opts {
		d.Lines = append(d.Lines, opt.Key+". "+opt.Label)
	}
	if len(body) == 0 {
		unknown = true
	}
	d.Body = body
	return d, unknown
}

// findDshPermissionOptions walks up from statusIdx to locate the trailing
// contiguous numbered permission options (1..N, N >= 2) by real dsh permission
// labels.
func findDshPermissionOptions(lines []string, statusIdx int) ([]claudechat.DialogOption, int) {
	end := statusIdx
	for end > 0 && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	if end <= 0 {
		return nil, -1
	}
	type item struct {
		idx   int
		num   int
		key   string
		label string
	}
	var rev []item
	for i := end - 1; i >= 0; i-- {
		line := lines[i]
		if !strings.HasPrefix(line, "  ") || strings.HasPrefix(line, "   ") {
			break
		}
		trimmed := strings.TrimSpace(line)
		m := numberedOptionRE.FindStringSubmatch(trimmed)
		if m == nil {
			break
		}
		num := 0
		for k := 0; k < len(m[1]); k++ {
			num = num*10 + int(m[1][k]-'0')
		}
		if num < 1 {
			break
		}
		if len(rev) > 0 && num != rev[len(rev)-1].num-1 {
			break
		}
		label := strings.TrimSpace(m[2])
		if !isDshPermissionOptionLabel(label) {
			break
		}
		rev = append(rev, item{idx: i, num: num, key: m[1], label: label})
		if num == 1 {
			break
		}
	}
	if len(rev) < 2 || rev[len(rev)-1].num != 1 {
		return nil, -1
	}
	opts := make([]claudechat.DialogOption, 0, len(rev))
	for i := len(rev) - 1; i >= 0; i-- {
		opts = append(opts, claudechat.DialogOption{
			Key:      rev[i].key,
			Label:    rev[i].label,
			Selected: len(opts) == 0,
		})
	}
	return opts, rev[len(rev)-1].idx
}

func isDshPermissionOptionLabel(label string) bool {
	lower := strings.ToLower(strings.TrimSpace(label))
	switch lower {
	case "allow once", "allow always", "always allow", "allow",
		"reject", "reject once", "reject always", "deny", "cancel", "no", "yes":
		return true
	}
	return strings.HasPrefix(lower, "allow ") || strings.HasPrefix(lower, "reject ") ||
		strings.HasPrefix(lower, "yes,") || strings.HasPrefix(lower, "yes ") ||
		strings.HasPrefix(lower, "no,") || strings.HasPrefix(lower, "no ")
}

// findDshPermissionHeading finds the outer "Permission requested: …" row of the
// current ask above optStart, stopping at any prior turn/answer log row so an
// inner line copying "Permission requested:" stays part of the ask body.
func findDshPermissionHeading(lines []string, optStart int) int {
	heading := -1
	for i := optStart - 1; i >= 0; i-- {
		line := lines[i]
		if !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") {
			for _, boundary := range []string{"Answered: ", "you> ", "assistant> ", "tool> ", "tool done>", "tool failed>", "error: "} {
				if strings.HasPrefix(line, boundary) {
					return heading
				}
			}
			if strings.HasPrefix(line, permissionHeading) {
				heading = i
			}
		}
	}
	return heading
}

// inlineNewlines turns the simple terminal's inline newline marker back into
// a real newline.
func inlineNewlines(s string) string {
	return strings.ReplaceAll(s, InlineNewline, "\n")
}

// parsePermissionTarget reads the tool input dsh shows under its permission
// heading: a shell command for bash, or a file path for file tools.
func parsePermissionTarget(d *claudechat.Dialog) (command, toolName, path string, cutOff bool) {
	if d == nil || d.Kind != "permission" {
		return "", "", "", false
	}
	var body []string
	for _, line := range d.Body {
		if t := strings.TrimSpace(line); t != "" {
			body = append(body, t)
		}
	}
	text := inlineNewlines(strings.Join(body, "\n"))
	title := strings.ToLower(strings.TrimSpace(d.Title))
	switch title {
	case "bash", "shell", "sh", "exec", "run":
		return text, "", "", claudechat.CutOffText(text)
	case "read":
		return "", "Read", text, claudechat.CutOffText(text)
	case "write":
		return "", "Write", text, claudechat.CutOffText(text)
	case "edit", "multiedit":
		return "", "Edit", text, claudechat.CutOffText(text)
	case "grep":
		return "", "Grep", text, claudechat.CutOffText(text)
	case "glob":
		return "", "Glob", text, claudechat.CutOffText(text)
	}
	return "", "", "", false
}

// ThisOnce returns the key of a permission dialog's "Allow once" option. It
// never returns an option that always allows or switches mode; a dialog
// without a plain allow-once choice is heavy.
func ThisOnce(d *claudechat.Dialog) (string, bool) {
	if d == nil || d.Kind != "permission" {
		return "", false
	}
	for _, opt := range d.Options {
		label := strings.ToLower(strings.TrimSpace(opt.Label))
		plain := label == "allow once" ||
			(strings.HasPrefix(label, "yes") &&
				!strings.Contains(label, "always") &&
				!strings.Contains(label, "don't ask") &&
				!strings.Contains(label, "switch to") &&
				!strings.Contains(label, "auto mode") &&
				!strings.Contains(label, "persist"))
		if plain && opt.Key != "" {
			return opt.Key, true
		}
	}
	return "", false
}
