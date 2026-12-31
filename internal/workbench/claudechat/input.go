package claudechat

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ErrInvalidKey is returned by KeyBytes for a key name it does not know
// (spec 71 REQ-WC-032).
var ErrInvalidKey = errors.New("invalid key")

// MaxSayBytes is the largest say body the daemon accepts (REQ-WC-031).
const MaxSayBytes = 64 << 10

// maxTextKeyBytes is the longest text:<...> key KeyBytes accepts (REQ-WC-032).
const maxTextKeyBytes = 200

// namedKeys maps a key name to its terminal escape sequence (REQ-WC-032).
var namedKeys = map[string]string{
	"enter":     "\r",
	"esc":       "\x1b",
	"tab":       "\t",
	"shift+tab": "\x1b[Z",
	"up":        "\x1b[A",
	"down":      "\x1b[B",
	"right":     "\x1b[C",
	"left":      "\x1b[D",
	"backspace": "\x7f",
	"ctrl+c":    "\x03",
	"ctrl+u":    "\x15",
	"space":     " ",
}

// CleanPaneText removes every escape sequence as a whole and every C0 and C1
// control character and DEL, except newline and tab. CR and CRLF become
// newline. Normal text is returned unchanged.
func CleanPaneText(raw string) string {
	if raw == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(raw))
	for i := 0; i < len(raw); {
		c := raw[i]
		if c < 0x80 {
			switch {
			case c == 0x1b:
				i = skipEscapeSequence(raw, i)
			case c == '\r':
				if i+1 < len(raw) && raw[i+1] == '\n' {
					i += 2
				} else {
					i++
				}
				b.WriteByte('\n')
			case c == '\n' || c == '\t':
				b.WriteByte(c)
				i++
			case c < 0x20 || c == 0x7f:
				i++
			default:
				b.WriteByte(c)
				i++
			}
			continue
		}
		r, size := utf8.DecodeRuneInString(raw[i:])
		if r == utf8.RuneError && size == 1 {
			if c >= 0x80 && c <= 0x9f {
				i = skipRawC1(raw, i)
				continue
			}
			i++
			continue
		}
		if r >= 0x80 && r <= 0x9f {
			switch r {
			case 0x9b:
				i = skipCSI(raw, i+size)
			case 0x9d:
				i = skipStringSequence(raw, i+size, true)
			case 0x90, 0x98, 0x9e, 0x9f:
				i = skipStringSequence(raw, i+size, false)
			default:
				i += size
			}
			continue
		}
		b.WriteString(raw[i : i+size])
		i += size
	}
	return b.String()
}

// skipRawC1 skips a raw C1 byte that is not valid UTF-8; the C1 CSI and
// string-introducer bytes consume their sequence as a whole.
func skipRawC1(s string, i int) int {
	switch s[i] {
	case 0x9b:
		return skipCSI(s, i+1)
	case 0x9d:
		return skipStringSequence(s, i+1, true)
	case 0x90, 0x98, 0x9e, 0x9f:
		return skipStringSequence(s, i+1, false)
	}
	return i + 1
}

// skipEscapeSequence consumes an ESC-initiated sequence as a whole. A lone ESC
// at the end consumes only itself.
func skipEscapeSequence(s string, i int) int {
	j := i + 1
	if j >= len(s) {
		return j
	}
	switch s[j] {
	case '[':
		return skipCSI(s, j+1)
	case ']':
		return skipStringSequence(s, j+1, true)
	case 'P', 'X', '^', '_':
		return skipStringSequence(s, j+1, false)
	}
	if s[j] >= 0x20 && s[j] <= 0x2f {
		for j < len(s) && s[j] >= 0x20 && s[j] <= 0x2f {
			j++
		}
		if j < len(s) && s[j] >= 0x30 && s[j] <= 0x7e {
			j++
		}
		return j
	}
	if s[j] >= 0x30 && s[j] <= 0x7e {
		return j + 1
	}
	return j
}

// skipCSI consumes CSI parameter and intermediate bytes through the final byte.
func skipCSI(s string, j int) int {
	for j < len(s) {
		b := s[j]
		if b >= 0x20 && b <= 0x3f {
			j++
			continue
		}
		if b >= 0x40 && b <= 0x7e {
			return j + 1
		}
		return j
	}
	return j
}

// skipStringSequence consumes an OSC/DCS/SOS/PM/APC payload through BEL (OSC
// only) or ST, or to the end when unterminated.
func skipStringSequence(s string, j int, allowBEL bool) int {
	for j < len(s) {
		b := s[j]
		if allowBEL && b == 0x07 {
			return j + 1
		}
		if b == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
			return j + 2
		}
		if b == 0x9c {
			return j + 1
		}
		if b == 0xc2 && j+1 < len(s) && s[j+1] == 0x9c {
			return j + 2
		}
		j++
	}
	return j
}

// KeyBytes turns a named key into the bytes written to the pane's pty. A single
// digit types itself and text:<s> types s as-is (1–200 bytes, no control
// characters). Anything else is ErrInvalidKey.
func KeyBytes(name string) ([]byte, error) {
	if seq, ok := namedKeys[name]; ok {
		return []byte(seq), nil
	}
	if len(name) == 1 && name[0] >= '0' && name[0] <= '9' {
		return []byte(name), nil
	}
	if rest, ok := strings.CutPrefix(name, "text:"); ok {
		if len(rest) < 1 || len(rest) > maxTextKeyBytes {
			return nil, ErrInvalidKey
		}
		for _, r := range rest {
			if unicode.IsControl(r) {
				return nil, ErrInvalidKey
			}
		}
		return []byte(rest), nil
	}
	return nil, ErrInvalidKey
}

// PasteBytes builds a bracketed paste of text followed by the attachment paths,
// space-separated, each shell-quoted when it holds a space or a shell
// metacharacter (REQ-WC-031). All text is cleaned first, so it can never close
// the paste early or press a key.
func PasteBytes(text string, paths []string) []byte {
	body := CleanPaneText(text)
	for _, p := range paths {
		p = CleanPaneText(p)
		if p == "" {
			continue
		}
		if body == "" {
			body = shellQuote(p)
			continue
		}
		body += " " + shellQuote(p)
	}
	return []byte("\x1b[200~" + body + "\x1b[201~")
}

// shellSpecials are the characters that make a path need single-quoting.
const shellSpecials = " \t\n\r\"'`$&|;<>()*?[]{}!#~\\"

// shellQuote returns p unchanged when it is safe to type, else single-quoted
// with any embedded single quote escaped.
func shellQuote(p string) string {
	if !strings.ContainsAny(p, shellSpecials) {
		return p
	}
	return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
}

// ValidMode reports whether m is one of the permission modes the chat can set
// (REQ-WC-033).
func ValidMode(m string) bool {
	switch m {
	case "default", "acceptEdits", "plan", "auto", "bypassPermissions":
		return true
	}
	return false
}

// modelPattern is a full model id: lowercase letters, digits, dots, dashes and
// square brackets, up to 64 characters (REQ-WC-034).
var modelPattern = regexp.MustCompile(`^[a-z0-9.\-\[\]]{1,64}$`)

// ModelArg validates a model argument: an alias or a full model id. It returns
// the model to type and whether it is valid (REQ-WC-034).
func ModelArg(m string) (string, bool) {
	switch m {
	case "opus", "sonnet", "haiku", "fable":
		return m, true
	}
	if modelPattern.MatchString(m) {
		return m, true
	}
	return "", false
}

// EffortArg reports whether e is a valid effort level (REQ-WC-034).
func EffortArg(e string) bool {
	switch e {
	case "low", "medium", "high", "xhigh", "max":
		return true
	}
	return false
}
