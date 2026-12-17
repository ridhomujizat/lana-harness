// Package secretlike detects text that looks like a credential.
//
// It is shared by spec 20 memory capture and spec 30 knowledge
// (REQ-KNW-012): both refuse content that looks like a secret.
package secretlike

import "regexp"

// patterns are the secret-like shapes both specs reject. The last two are
// case-insensitive.
var patterns = []*regexp.Regexp{
	regexp.MustCompile(`sk-(?:ant-|proj-)?[A-Za-z0-9_-]{16,}`),
	regexp.MustCompile(`gh[po]_[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`github_pat_[A-Za-z0-9_]{20,}`),
	regexp.MustCompile(`xox[bp]-`),
	regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
	regexp.MustCompile(`AIza[0-9A-Za-z_-]{30,}`),
	regexp.MustCompile(`-----BEGIN`),
	regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._-]{16,}`),
	regexp.MustCompile(`(?i)(password|passwd|api[_-]?key|access[_-]?token|refresh[_-]?token|auth[_-]?token|client[_-]?secret|private[_-]?key|secret|token)\s*[:=]\s*\S{6,}`),
}

// Match reports whether text holds a secret-like value.
func Match(text string) bool {
	for _, pattern := range patterns {
		if pattern.MatchString(text) {
			return true
		}
	}
	return false
}
