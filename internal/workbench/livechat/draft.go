package livechat

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// minDraftRule is the shortest run of "─" that frames an input box.
const minDraftRule = 10

// minDraftMatch is the shortest part of a typed text that identifies it in the
// input box. A shorter draft counts only when it is the whole text.
const minDraftMatch = 12

// longPaste is the length from which a tool may show a marker in place of the
// pasted text; a text with more than one line may get one at any length.
const longPaste = 200

// maxCountText is how much of a text CountText looks for.
const maxCountText = 40

// pasteMarkerRE matches what a tool shows in its input box in place of a long
// paste, with the white space removed: Claude Code "[Pasted text #1 +13 lines]",
// Command Code "[First line… +14L]", OMP "📄 #1", Codex
// "[Pasted Content 1234 chars]".
var pasteMarkerRE = regexp.MustCompile(`\[Pastedtext#\d+|📄#\d+|\+\d+L\]|\[PastedContent\d+chars\]`)

// boxDraft returns the text between the last two horizontal rules, which is the
// input box of Claude Code, Antigravity and Command Code, without its prompt
// glyph. A box taller than the screen starts at the first row.
func boxDraft(lines []string, prompt string) string {
	bottom := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if isDraftRule(lines[i]) {
			bottom = i
			break
		}
	}
	if bottom < 0 {
		return ""
	}
	top := bottom - 1
	for top >= 0 && !isDraftRule(lines[top]) {
		top--
	}
	return joinDraft(lines[top+1:bottom], prompt)
}

// composerDraft returns the text of OMP's composer: the "╰─" row and the
// wrapped rows below it.
func composerDraft(lines []string) string {
	for i := len(lines) - 1; i >= 0; i-- {
		t := strings.TrimSpace(lines[i])
		if t == "╰─" || strings.HasPrefix(t, "╰─ ") {
			return joinDraft(lines[i:], "╰─")
		}
	}
	return ""
}

func joinDraft(rows []string, prompt string) string {
	var parts []string
	for i, row := range rows {
		t := strings.TrimSpace(row)
		if i == 0 {
			t = strings.TrimSpace(strings.TrimPrefix(t, prompt))
		}
		if t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, "\n")
}

func isDraftRule(line string) bool {
	t := strings.TrimSpace(line)
	return strings.HasPrefix(t, strings.Repeat("─", minDraftRule))
}

// DraftHolds reports whether the input box still holds text, a message that was
// typed into it. The box may wrap the message, show only a part of it or show a
// paste marker. Another draft, such as one the owner writes, does not match.
func DraftHolds(draft, text string) bool {
	// dsh shows the end of a long input as "…end of the text".
	d, t := strings.Trim(squeeze(draft), "…"), squeeze(text)
	if d == "" || t == "" {
		return false
	}
	if d == t || strings.HasPrefix(d, t) && utf8.RuneCountInString(t) >= minDraftMatch {
		return true
	}
	if pasteMarkerRE.MatchString(d) {
		return strings.Contains(strings.TrimSpace(text), "\n") || utf8.RuneCountInString(text) >= longPaste
	}
	return utf8.RuneCountInString(d) >= minDraftMatch && strings.Contains(t, d)
}

// CountText counts how often the start of text shows on screen rows, wrapped or
// not. It is 0 for a text too short to tell from other output.
func CountText(lines []string, text string) int {
	head := []rune(squeeze(text))
	if len(head) < minDraftMatch {
		return 0
	}
	if len(head) > maxCountText {
		head = head[:maxCountText]
	}
	return strings.Count(squeeze(strings.Join(lines, "")), string(head))
}

// squeeze removes all white space, so wrapping does not matter.
func squeeze(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}
