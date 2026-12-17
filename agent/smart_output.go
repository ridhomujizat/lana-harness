package agent

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Smart output thresholds for bash commands.
const (
	// bashSmartMinRunes is the minimum output size before smart condensation is
	// considered. Shorter outputs are kept verbatim.
	bashSmartMinRunes = 3000
	// bashSmartTargetRunes caps condensed bash output inline when the full text
	// is safely stored in the spill store.
	bashSmartTargetRunes = 8000
	// minCondenseSavingsPct requires at least 20% reduction before replacing
	// an under-inlineRunes output with a condensed form.
	minCondenseSavingsPct = 20
)

// shouldCondenseBash reports whether text is a candidate for smart bash
// condensation (either above bashSmartTargetRunes, or above bashSmartMinRunes
// with compressible patterns such as verbose test output, large git diffs, or
// repeated lines).
func shouldCondenseBash(text string) bool {
	runes := utf8.RuneCountInString(text)
	if runes <= bashSmartMinRunes {
		return false
	}
	if runes > bashSmartTargetRunes {
		return true
	}
	return looksLikeVerboseTestOutput(text) || looksLikeLargeGitDiff(text) || hasRepeatedLines(text)
}

// condenseBashOutput reduces noisy bash output (test logs, git diffs, build
// logs, and repeated lines) while always preserving exit codes, build/compile
// errors, panics, test failures, and the tail, and appends the standard spill
// notice pointing to path. It returns ok=false when condensation does not save
// enough to justify replacing an output that already fits within inlineRunes.
func condenseBashOutput(text, path string) (out string, ok bool) {
	origRunes := utf8.RuneCountInString(text)
	exitHeader, body := splitExitCodeHeader(text)
	changed := false

	if collapsed, c := collapseRepeatedLines(body); c {
		body = collapsed
		changed = true
	}
	if looksLikeVerboseTestOutput(body) {
		if condensed, c := condenseTestOutput(body); c {
			body = condensed
			changed = true
		}
	} else if looksLikeLargeGitDiff(body) {
		if condensed, c := condenseGitDiff(body); c {
			body = condensed
			changed = true
		}
	}

	bodyBudget := bashSmartTargetRunes
	if exitHeader != "" {
		bodyBudget -= utf8.RuneCountInString(exitHeader) + 1
	}
	if bodyBudget < 256 {
		bodyBudget = 256
	}
	bodyRunes := utf8.RuneCountInString(body)
	if bodyRunes > bodyBudget {
		body = headTailErrorPreview(body, bodyBudget)
		changed = true
	}
	if exitHeader != "" {
		body = exitHeader + "\n" + body
	}

	if !changed && origRunes <= inlineRunes {
		return "", false
	}

	omitted := len(text) - len(body)
	if omitted < 0 {
		omitted = 0
	}
	notice := fmt.Sprintf("(Omitted %d bytes. Full output stored at: %s. Use read_file with offset/limit, or grep this path.)", omitted, path)
	combined := strings.TrimRight(body, "\n") + "\n" + notice
	finalRunes := utf8.RuneCountInString(combined)

	// If the raw output was already under inlineRunes and we did not save at
	// least minCondenseSavingsPct, keep the raw text intact.
	if origRunes <= inlineRunes && (origRunes-finalRunes)*100 < origRunes*minCondenseSavingsPct {
		return "", false
	}
	if finalRunes > inlineRunes {
		return spillPreview(text, path), true
	}
	return combined, true
}

// splitExitCodeHeader separates a leading "exit code <N>\n" line produced by
// the bash tool so compression strategies never discard it. Only strict
// "^exit code -?\d+$" headers are recognized so arbitrary prose starting with
// "exit code " is never treated as a header.
func splitExitCodeHeader(text string) (header, rest string) {
	const prefix = "exit code "
	if !strings.HasPrefix(text, prefix) {
		return "", text
	}
	nl := strings.IndexByte(text, '\n')
	line := text
	if nl >= 0 {
		line = text[:nl]
	}
	codePart := line[len(prefix):]
	if !isSignedDigits(codePart) {
		return "", text
	}
	if nl < 0 {
		return line, ""
	}
	return line, text[nl+1:]
}

func isSignedDigits(s string) bool {
	if s == "" {
		return false
	}
	if s[0] == '-' {
		s = s[1:]
		if s == "" {
			return false
		}
	}
	if len(s) > 10 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// hasRepeatedLines reports whether text has at least one run of 5+ identical
// consecutive lines or many duplicate lines overall.
func hasRepeatedLines(text string) bool {
	lines := strings.Split(text, "\n")
	if len(lines) < 10 {
		return false
	}
	run := 1
	for i := 1; i < len(lines); i++ {
		if lines[i] == lines[i-1] && strings.TrimSpace(lines[i]) != "" {
			run++
			if run >= 5 {
				return true
			}
		} else {
			run = 1
		}
	}
	return false
}

// collapseRepeatedLines collapses 4+ consecutive identical non-empty lines into
// a single line plus a repeat counter.
func collapseRepeatedLines(text string) (string, bool) {
	lines := strings.Split(text, "\n")
	if len(lines) < 4 {
		return text, false
	}
	out := make([]string, 0, len(lines))
	changed := false
	for i := 0; i < len(lines); {
		j := i + 1
		if strings.TrimSpace(lines[i]) != "" {
			for j < len(lines) && lines[j] == lines[i] {
				j++
			}
		}
		count := j - i
		if count >= 4 {
			out = append(out, lines[i], fmt.Sprintf("... (repeated %d more times)", count-1))
			changed = true
		} else {
			out = append(out, lines[i:j]...)
		}
		i = j
	}
	if !changed {
		return text, false
	}
	return strings.Join(out, "\n"), true
}

func looksLikeVerboseTestOutput(text string) bool {
	passMarkers := strings.Count(text, "--- PASS:") + strings.Count(text, "=== RUN ")
	if passMarkers >= 8 {
		return true
	}
	if strings.Count(text, "PASSED") >= 10 || strings.Count(text, "✓ ") >= 15 {
		return true
	}
	return false
}

// condenseTestOutput drops verbose passing-test lines while preserving all
// failures, panics, errors, assertions, and final summaries.
func condenseTestOutput(text string) (string, bool) {
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines)/2+16)
	omittedPass := 0
	flushOmitted := func() {
		if omittedPass > 0 {
			out = append(out, fmt.Sprintf("... (%d passing test lines omitted)", omittedPass))
			omittedPass = 0
		}
	}
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		isVerbosePass := strings.HasPrefix(trimmed, "=== RUN ") ||
			strings.HasPrefix(trimmed, "=== PAUSE ") ||
			strings.HasPrefix(trimmed, "=== CONT ") ||
			strings.HasPrefix(trimmed, "--- PASS:") ||
			(strings.HasPrefix(trimmed, "✓ ") && !strings.Contains(strings.ToLower(trimmed), "fail")) ||
			(strings.HasSuffix(trimmed, " PASSED") && !strings.Contains(trimmed, "FAILED"))
		if isVerbosePass {
			omittedPass++
			continue
		}
		flushOmitted()
		out = append(out, line)
	}
	flushOmitted()
	if len(out) >= len(lines)-4 {
		return text, false
	}
	return strings.Join(out, "\n"), true
}

func looksLikeLargeGitDiff(text string) bool {
	return strings.Contains(text, "diff --git ") && strings.Count(text, "\n@@ ") >= 3
}

// condenseGitDiff produces a compact per-file diff summary (file headers,
// hunk headers, and added/removed line counts) while preserving any non-diff
// lines (such as compiler errors, build failures, panics, or test output) that
// appear before or after the diff.
func condenseGitDiff(text string) (string, bool) {
	lines := strings.Split(text, "\n")
	type fileStat struct {
		header string
		hunks  []string
		added  int
		del    int
	}
	var files []fileStat
	var preDiff []string
	var postDiff []string
	cur := -1
	inDiff := false
	for _, line := range lines {
		if strings.HasPrefix(line, "diff --git ") {
			inDiff = true
			files = append(files, fileStat{header: line})
			cur = len(files) - 1
			continue
		}
		if !inDiff {
			if len(files) == 0 {
				if strings.TrimSpace(line) != "" || len(preDiff) > 0 {
					preDiff = append(preDiff, line)
				}
			} else {
				postDiff = append(postDiff, line)
			}
			continue
		}
		if !isNonDiffDiagnosticLine(line) && isDiffBodyLine(line) {
			switch {
			case strings.HasPrefix(line, "@@ "):
				if len(files[cur].hunks) < 6 {
					files[cur].hunks = append(files[cur].hunks, line)
				}
			case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
				files[cur].added++
			case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
				files[cur].del++
			}
			continue
		}
		// Non-diff line or test/diagnostic failure encountered after diff
		// started: leave diff section and preserve the remaining lines verbatim.
		inDiff = false
		postDiff = append(postDiff, line)
	}
	if len(files) == 0 {
		return text, false
	}
	var b strings.Builder
	if pre := strings.TrimSpace(strings.Join(preDiff, "\n")); pre != "" {
		b.WriteString(pre)
		b.WriteString("\n\n")
	}
	fmt.Fprintf(&b, "Git diff summary (%d files):\n", len(files))
	for _, f := range files {
		fmt.Fprintf(&b, "%s (+%d/-%d)\n", f.header, f.added, f.del)
		for _, h := range f.hunks {
			fmt.Fprintf(&b, "  %s\n", h)
		}
	}
	if post := strings.TrimSpace(strings.Join(postDiff, "\n")); post != "" {
		b.WriteString("\n")
		b.WriteString(post)
	}
	summary := strings.TrimRight(b.String(), "\n")
	if len(summary) >= len(text)*80/100 {
		return text, false
	}
	return summary, true
}

// isNonDiffDiagnosticLine detects test runner and runtime diagnostic lines
// (such as Go's "--- FAIL:" or "=== RUN") that start with characters like '-'
// or '=' and would otherwise be mistaken for unified diff lines.
func isNonDiffDiagnosticLine(line string) bool {
	for _, prefix := range []string{
		"--- FAIL:", "--- PASS:", "--- SKIP:",
		"=== RUN ", "=== PAUSE ", "=== CONT ", "=== NAME ",
		"FAIL\t", "FAIL ", "ok  \t", "panic:", "fatal error:", "goroutine ",
		"Traceback (most recent call last):", "FAILED ", "AssertionError",
	} {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return line == "FAIL"
}

func isDiffBodyLine(line string) bool {
	if line == "" {
		return true
	}
	switch line[0] {
	case '+', '-', ' ', '@', '\\':
		return true
	}
	for _, prefix := range []string{
		"index ", "old mode ", "new mode ", "deleted file mode ", "new file mode ",
		"copy from ", "copy to ", "rename from ", "rename to ",
		"similarity index ", "dissimilarity index ", "Binary files ", "GIT binary patch",
	} {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}

// headTailErrorPreview keeps a short head (25%), up to 20 high-signal error or
// warning lines from the middle, and a generous tail (65%) since build and
// test failures appear near the end of command output.
func headTailErrorPreview(text string, budget int) string {
	if budget <= 0 {
		return ""
	}
	if utf8.RuneCountInString(text) <= budget {
		return text
	}
	headBudget := budget * 25 / 100
	tailBudget := budget * 65 / 100
	head, tail := cutRunes(text, headBudget, tailBudget)

	// Extract high-signal error lines from the omitted middle region if room allows.
	middle := ""
	if len(head) < len(text)-len(tail) {
		midText := text[len(head) : len(text)-len(tail)]
		errLines := extractSignalLines(midText, 12, budget-headBudget-tailBudget-80)
		if len(errLines) > 0 {
			middle = "\n...[key lines from middle]...\n" + strings.Join(errLines, "\n") + "\n"
		}
	}
	if middle == "" {
		middle = "\n...[middle omitted]...\n"
	}
	return strings.TrimRight(head, "\n") + middle + strings.TrimLeft(tail, "\n")
}

func extractSignalLines(s string, maxLines, maxRunes int) []string {
	if maxRunes <= 0 || maxLines <= 0 {
		return nil
	}
	var out []string
	used := 0
	for _, line := range strings.Split(s, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		lower := strings.ToLower(trimmed)
		if !strings.Contains(lower, "error") &&
			!strings.Contains(lower, "fail") &&
			!strings.Contains(lower, "panic") &&
			!strings.Contains(lower, "exception") &&
			!strings.Contains(lower, "fatal") &&
			!strings.Contains(lower, "undefined:") &&
			!strings.Contains(lower, "exit code") {
			continue
		}
		r := utf8.RuneCountInString(trimmed)
		if r > 200 {
			trimmed = string([]rune(trimmed)[:200]) + "…"
			r = 201
		}
		if used+r+1 > maxRunes {
			break
		}
		out = append(out, trimmed)
		used += r + 1
		if len(out) >= maxLines {
			break
		}
	}
	return out
}
