package memcapture

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/agenthome"
)

// trivialMessages are pure greetings, acknowledgements, or bare continuations
// that carry no durable preference, correction, or fact when no tool ran.
var trivialMessages = map[string]bool{
	"halo": true, "hai": true, "hi": true, "hello": true, "hey": true,
	"helo": true, "hallo": true, "p": true, "ping": true, "tes": true, "test": true,
	"pagi": true, "siang": true, "sore": true, "malam": true,
	"selamat pagi": true, "selamat siang": true, "selamat sore": true, "selamat malam": true,
	"good morning": true, "good afternoon": true, "good evening": true,
	"ok": true, "oke": true, "okay": true, "okey": true, "sip": true, "siap": true,
	"mantap": true, "bagus": true, "nice": true, "cool": true, "great": true,
	"thanks": true, "thank you": true, "thx": true, "ty": true,
	"makasih": true, "terima kasih": true, "terimakasih": true, "trims": true,
	"oke makasih": true, "ok makasih": true, "oke terima kasih": true, "ok terima kasih": true,
	"ok thanks": true, "oke thanks": true, "ok thank you": true,
	"noted": true, "got it": true, "understood": true, "paham": true, "mengerti": true,
	"baik": true, "baiklah": true, "iya": true, "ya": true, "yes": true, "yep": true, "yup": true,
	"no": true, "tidak": true, "nggak": true, "gak": true, "nope": true,
	"lanjut": true, "lanjutkan": true, "teruskan": true, "continue": true,
	"go on": true, "go ahead": true, "next": true,
}

// signalPhrases indicate user preferences, corrections, rules, or durable facts
// that should always proceed to memory capture.
var signalPhrases = []string{
	"mulai sekarang", "jangan ", "selalu ", "gunakan ", "pakai ", "ganti ke",
	"lebih suka", "ingat ", "catat ", "salah", "keliru", "seharusnya", "harusnya",
	"harus begini", "daripada", "jawab singkat", "singkat saja", "singkat aja",
	"nama saya", "saya kerja", "proyek", "deadline",
	"from now on", "prefer ", "always ", "never ", "don't ", "do not ",
	"instead of", "remember ", "wrong", "should be", "use ", "stop ",
	"be brief", "concise", "my name", "i work", "project",
}

// shouldCaptureTurn reports whether a turn's derived messages are worth an LLM
// memory-capture pass. Turns with tool activity always qualify; pure-chat turns
// skip short greetings, acknowledgements, and bare continuations that carry no
// preference, correction, or new information.
func shouldCaptureTurn(history []core.Message) bool {
	if len(history) == 0 {
		return false
	}
	var userTexts []string
	hasToolActivity := false
	for _, msg := range history {
		for _, block := range msg.Content {
			switch block.Kind {
			case core.BlockToolUse, core.BlockToolResult:
				hasToolActivity = true
			case core.BlockText:
				if msg.Role != core.RoleUser {
					continue
				}
				cleaned := stripInjectedTags(block.Text)
				if cleaned != "" {
					userTexts = append(userTexts, cleaned)
				}
			}
		}
	}
	if hasToolActivity {
		return true
	}
	joined := strings.TrimSpace(strings.Join(userTexts, "\n"))
	if joined == "" {
		return false
	}
	lower := strings.ToLower(joined)
	for _, phrase := range signalPhrases {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	norm := normalizeTrivial(lower)
	if norm == "" {
		return false
	}
	if utf8.RuneCountInString(norm) <= 40 && trivialMessages[norm] {
		return false
	}
	return true
}

// stripInjectedTags removes leading <context>...</context> and
// <system-update>...</system-update> blocks so the filter inspects only the
// owner's actual text.
func stripInjectedTags(s string) string {
	s = strings.TrimSpace(s)
	for _, tag := range []string{"context", "system-update"} {
		openTag := "<" + tag + ">"
		closeTag := "</" + tag + ">"
		for strings.HasPrefix(s, openTag) {
			end := strings.Index(s, closeTag)
			if end < 0 {
				return ""
			}
			s = strings.TrimSpace(s[end+len(closeTag):])
		}
	}
	return s
}

// normalizeTrivial lowercases, collapses whitespace, and trims punctuation so
// variants like "Oke, makasih!" match "oke makasih".
func normalizeTrivial(s string) string {
	var b strings.Builder
	lastSpace := true
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToLower(r))
			lastSpace = false
		} else if !lastSpace {
			b.WriteByte(' ')
			lastSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

// normalizeOpScope enforces the shared memory scope guard and secret filter
// from internal/agenthome so automatic memory capture and direct/deferred
// memory_write follow the exact same isolation rules. It returns (op, false)
// when an operation is rejected (e.g., private content in a shared user
// replace or secret-like content).
func normalizeOpScope(op core.MemoryOp) (core.MemoryOp, bool) {
	resolved, err := normalizeOpScopeErr(op)
	return resolved, err == nil
}

func normalizeOpScopeErr(op core.MemoryOp) (core.MemoryOp, error) {
	resolved, _, err := agenthome.ResolveMemoryScope(op.Target, op.Action, op.Content)
	if err != nil {
		return op, err
	}
	op.Target = resolved
	return op, nil
}
