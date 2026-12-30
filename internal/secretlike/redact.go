package secretlike

import "regexp"

// The value ends where a quote does, so that JSON around it stays readable.
var (
	secretValue = regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_-]{16,}|gh[opsur]_[A-Za-z0-9]{10,}|github_pat_[A-Za-z0-9_]{20,}|xox[a-z]-[A-Za-z0-9-]{8,}|AKIA[0-9A-Z]{16}|AIza[0-9A-Za-z_-]{30,})`)
	secretField = regexp.MustCompile(`(?i)((?:api[_-]?key|secret|token|password|passwd|authorization)\b(?:\\?["'][ \t]*:[ \t]*\\?["']|\\?["']?[ \t]*=[ \t]*\\?["']?|[ \t]*:[ \t]*\\?["']?)(?:(?:basic|bearer|lana-peer)[ \t]+)?)(?:\[REDACTED\]|[^\s"'\\,;&}\]]+)`)
	bearerValue = regexp.MustCompile(`(?i)(\bbearer[ \t]+)[a-z0-9._~+/=-]{12,}`)
)

// Redact replaces credentials in diagnostics and logs (REQ-OR-14,
// REQ-OR-20, REQ-OR-34). Only the credential goes: a plan or a review is one
// long line, and must survive a word such as "task-list".
func Redact(text string) string {
	text = bearerValue.ReplaceAllString(text, "${1}[REDACTED]")
	return secretValue.ReplaceAllString(secretField.ReplaceAllString(text, "${1}[REDACTED]"), "[REDACTED]")
}

// Credential reports a known credential format without matching field names in source code.
func Credential(line []byte) bool { return secretValue.Match(line) }
