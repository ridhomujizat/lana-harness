package agenthome

import (
	"strings"
)

// NormalizeForDedup produces a lightweight deterministic comparison key for
// exact and near-exact duplicate detection without mutating stored text.
// It collapses horizontal whitespace, normalizes line endings, lowercases,
// strips an optional leading Markdown bullet on single-line items, and trims
// trailing sentence punctuation ('.', '!').
func NormalizeForDedup(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	lines := strings.Split(s, "\n")
	normLines := make([]string, 0, len(lines))
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		joined := strings.Join(fields, " ")
		normLines = append(normLines, joined)
	}
	if len(normLines) == 0 {
		return ""
	}
	if len(normLines) == 1 {
		line := normLines[0]
		if strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") {
			line = strings.TrimSpace(line[2:])
		}
		line = strings.TrimRight(line, ".!")
		line = strings.TrimSpace(line)
		return strings.ToLower(line)
	}
	out := strings.Join(normLines, "\n")
	out = strings.TrimRight(out, ".!")
	return strings.ToLower(strings.TrimSpace(out))
}

// IsDuplicateEntry reports whether candidate is an exact or near-exact
// duplicate of existing using lightweight deterministic normalization.
func IsDuplicateEntry(existing, candidate string) bool {
	a := NormalizeForDedup(existing)
	b := NormalizeForDedup(candidate)
	if a == "" || b == "" {
		return false
	}
	return a == b
}

// HasDuplicateEntry reports whether entries already contain an exact or
// near-exact equivalent of candidate.
func HasDuplicateEntry(entries []string, candidate string) bool {
	key := NormalizeForDedup(candidate)
	if key == "" {
		return false
	}
	for _, entry := range entries {
		if NormalizeForDedup(entry) == key {
			return true
		}
	}
	return false
}

// HasDuplicateInMarkdown reports whether a natural Markdown document (or
// legacy §-delimited file) already contains an entry, paragraph, or line
// equivalent to candidate.
func HasDuplicateInMarkdown(doc, candidate string) bool {
	key := NormalizeForDedup(candidate)
	if key == "" {
		return false
	}
	if NormalizeForDedup(doc) == key {
		return true
	}
	for _, entry := range Parse(doc) {
		if NormalizeForDedup(entry) == key {
			return true
		}
	}
	// Check individual paragraphs and lines (including bullet items) in
	// natural Markdown documents.
	normalized := strings.ReplaceAll(strings.ReplaceAll(doc, "\r\n", "\n"), "\r", "\n")
	for _, para := range strings.Split(normalized, "\n\n") {
		if NormalizeForDedup(para) == key {
			return true
		}
	}
	for _, line := range strings.Split(normalized, "\n") {
		if NormalizeForDedup(line) == key {
			return true
		}
	}
	return false
}
