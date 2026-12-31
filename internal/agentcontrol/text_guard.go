package agentcontrol

import (
	"unicode"
	"unicode/utf8"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

// cleanAgentText removes escape sequences and control characters from text that
// reaches a coding agent's pane. The same cleaner runs inside
// claudechat.PasteBytes, so the panel and terminal paths are covered too.
func cleanAgentText(raw string) string {
	return claudechat.CleanPaneText(raw)
}

// isLeadingInvisible reports whether r is white space, including invisible
// Unicode spaces and zero-width or format characters.
func isLeadingInvisible(r rune) bool {
	if unicode.IsSpace(r) || unicode.Is(unicode.Cf, r) {
		return true
	}
	switch r {
	case 0x00ad, 0x034f, 0x061c, 0x115f, 0x1160, 0x17b4, 0x17b5, 0x180e,
		0x200b, 0x200c, 0x200d, 0x200e, 0x200f, 0x2060, 0x2061, 0x2062, 0x2063,
		0x2064, 0x2066, 0x2067, 0x2068, 0x2069, 0x3164, 0xfeff, 0xffa0:
		return true
	}
	return false
}

// forbiddenAgentPrefix reports whether the first visible character of cleaned
// text starts a shell mode, slash command or another command/mode prefix of the
// coding agent.
func forbiddenAgentPrefix(agent, cleaned string) (rune, bool) {
	rest := cleaned
	for len(rest) > 0 {
		r, size := utf8.DecodeRuneInString(rest)
		if r == utf8.RuneError && size == 1 {
			rest = rest[size:]
			continue
		}
		if isLeadingInvisible(r) {
			rest = rest[size:]
			continue
		}
		if r == '!' || r == '/' {
			return r, true
		}
		switch agent {
		case core.WorkbenchAgentClaudeCode:
			if r == '#' || r == '@' {
				return r, true
			}
		case core.WorkbenchAgentAntigravity, core.WorkbenchAgentCommandCode:
			if r == '@' {
				return r, true
			}
		case core.WorkbenchAgentOMP:
			if r == '#' || r == '$' || r == '@' {
				return r, true
			}
		}
		return r, false
	}
	return 0, false
}

// checkAgentPaneText refuses text from the Lana agent that would start a shell
// mode or a slash command (or another command/mode prefix of the tool).
func checkAgentPaneText(agent, cleaned, what string) error {
	if r, ok := forbiddenAgentPrefix(agent, cleaned); ok {
		return Refuse(CodeInvalidRequest,
			"%s from the Lana agent may not start with %q: the coding agent treats it as a command or mode. Put words before a path, for example \"please read /path/to/file\", or ask the owner to type it",
			what, string(r))
	}
	return nil
}
