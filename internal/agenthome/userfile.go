package agenthome

import (
	"errors"
	"os"
	"strings"
	"unicode/utf8"
)

// ErrProtectedManualContent is returned when an automated memory operation
// tries to overwrite or delete manually authored Markdown content in USER.md.
var ErrProtectedManualContent = errors.New("cannot automatically modify manually authored profile content; edit About you directly")

// UserUpdateResult describes the outcome of UpdateUserMarkdown.
type UserUpdateResult struct {
	Content string
	Size    int
	Changed bool
}

// HasLegacySeparator reports whether text uses the legacy § entry delimiter.
func HasLegacySeparator(text string) bool {
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == Separator {
			return true
		}
	}
	return false
}

// FormatUserMarkdownForEditor returns USER.md content ready for the natural
// Markdown editor without exposing internal § delimiters. Natural Markdown
// files are returned verbatim; legacy §-delimited files render entries
// separated by blank lines without modifying the file on disk.
func FormatUserMarkdownForEditor(raw string) string {
	if !HasLegacySeparator(raw) {
		return raw
	}
	entries := Parse(raw)
	if len(entries) == 0 {
		return ""
	}
	return strings.Join(entries, "\n\n")
}

// AppendMarkdownEntry appends content as a clean Markdown paragraph without
// introducing § delimiters or reformatting existing Markdown content.
func AppendMarkdownEntry(raw, content string) string {
	content = strings.TrimSpace(content)
	if content == "" {
		return raw
	}
	trimmed := strings.TrimRight(raw, "\r\n")
	if strings.TrimSpace(trimmed) == "" {
		return content
	}
	return trimmed + "\n\n" + content
}

// UpdateUserMarkdown applies one model-generated memory operation (add,
// replace, or remove) to USER.md while preserving natural Markdown formatting
// and backward compatibility with legacy §-delimited files.
//
// Guarantees:
//   - Natural Markdown files never receive § delimiters on add.
//   - Existing headings, lists, paragraphs, and intentional whitespace are
//     preserved verbatim.
//   - Duplicate additions and identical replacements produce no file write.
//   - Replace and remove cannot overwrite or delete an entire manually
//     authored Markdown document or unrelated manual lines.
func UpdateUserMarkdown(path, action, content, oldText string, limit int) (UserUpdateResult, error) {
	content = strings.TrimSpace(content)
	if strings.Contains("\n"+content+"\n", "\n"+Separator+"\n") || len(Parse(content)) > 1 {
		return UserUpdateResult{}, &ApplyError{Kind: ErrInvalid, Field: "content must not contain a " + Separator + " line"}
	}
	switch action {
	case "add":
		if content == "" {
			return UserUpdateResult{}, &ApplyError{Kind: ErrInvalid, Field: "content is required"}
		}
	case "replace":
		if content == "" {
			return UserUpdateResult{}, &ApplyError{Kind: ErrInvalid, Field: "content is required"}
		}
		if strings.TrimSpace(oldText) == "" {
			return UserUpdateResult{}, &ApplyError{Kind: ErrInvalid, Field: "old_text is required"}
		}
	case "remove":
		if strings.TrimSpace(oldText) == "" {
			return UserUpdateResult{}, &ApplyError{Kind: ErrInvalid, Field: "old_text is required"}
		}
	default:
		return UserUpdateResult{}, &ApplyError{Kind: ErrInvalid, Field: "action must be add, replace, or remove"}
	}

	unlock, err := LockEntries(path)
	if err != nil {
		return UserUpdateResult{}, err
	}
	defer unlock()

	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return UserUpdateResult{}, err
	}
	raw := string(data)

	if HasLegacySeparator(raw) {
		return updateLegacyUserLocked(path, raw, action, content, oldText, limit)
	}
	return updateNaturalMarkdownUserLocked(path, raw, action, content, oldText, limit)
}

func updateLegacyUserLocked(path, raw, action, content, oldText string, limit int) (UserUpdateResult, error) {
	entries := Parse(raw)
	oldSize := Size(entries)
	switch action {
	case "add":
		if HasDuplicateInMarkdown(raw, content) {
			return UserUpdateResult{Content: raw, Size: oldSize, Changed: false}, nil
		}
		next, err := Apply(entries, "add", content, "", limit)
		if err != nil {
			return UserUpdateResult{}, err
		}
		joined := Join(next)
		if err := WriteFile(path, joined); err != nil {
			return UserUpdateResult{}, err
		}
		return UserUpdateResult{Content: joined, Size: Size(next), Changed: true}, nil
	case "replace", "remove":
		index, matches := -1, 0
		for i, entry := range entries {
			if strings.Contains(entry, oldText) {
				index = i
				matches++
			}
		}
		if matches == 0 {
			return UserUpdateResult{}, &ApplyError{Kind: ErrNoMatch}
		}
		if matches > 1 {
			return UserUpdateResult{}, &ApplyError{Kind: ErrAmbiguous, Matches: matches}
		}
		if isProtectedLegacyEntry(entries[index]) {
			return UserUpdateResult{}, ErrProtectedManualContent
		}
		next := append([]string(nil), entries...)
		if action == "replace" {
			if next[index] == content {
				return UserUpdateResult{Content: raw, Size: oldSize, Changed: false}, nil
			}
			next[index] = content
		} else {
			next = append(next[:index], next[index+1:]...)
		}
		if size := Size(next); size > limit && size > oldSize {
			return UserUpdateResult{}, &ApplyError{Kind: ErrOverLimit, Size: size, Limit: limit}
		}
		joined := Join(next)
		if err := WriteFile(path, joined); err != nil {
			return UserUpdateResult{}, err
		}
		return UserUpdateResult{Content: joined, Size: Size(next), Changed: true}, nil
	}
	return UserUpdateResult{}, &ApplyError{Kind: ErrInvalid, Field: "action must be add, replace, or remove"}
}

func updateNaturalMarkdownUserLocked(path, raw, action, content, oldText string, limit int) (UserUpdateResult, error) {
	trimmedRaw := strings.TrimRight(raw, "\r\n")
	oldSize := utf8.RuneCountInString(trimmedRaw)

	switch action {
	case "add":
		if HasDuplicateInMarkdown(raw, content) {
			return UserUpdateResult{Content: trimmedRaw, Size: oldSize, Changed: false}, nil
		}
		next := AppendMarkdownEntry(raw, content)
		newSize := utf8.RuneCountInString(next)
		if newSize > limit && newSize > oldSize {
			return UserUpdateResult{}, &ApplyError{Kind: ErrOverLimit, Size: newSize, Limit: limit}
		}
		if err := WriteFile(path, next); err != nil {
			return UserUpdateResult{}, err
		}
		return UserUpdateResult{Content: next, Size: newSize, Changed: true}, nil

	case "replace", "remove":
		if strings.TrimSpace(trimmedRaw) == "" {
			return UserUpdateResult{}, &ApplyError{Kind: ErrNoMatch}
		}
		normalized := strings.ReplaceAll(strings.ReplaceAll(trimmedRaw, "\r\n", "\n"), "\r", "\n")
		lines := strings.Split(normalized, "\n")
		nonEmpty := 0
		matchIdx, matches := -1, 0
		for i, line := range lines {
			if strings.TrimSpace(line) != "" {
				nonEmpty++
			}
			if strings.Contains(line, oldText) {
				matchIdx = i
				matches++
			}
		}
		if matches == 0 {
			return UserUpdateResult{}, &ApplyError{Kind: ErrNoMatch}
		}
		if matches > 1 {
			return UserUpdateResult{}, &ApplyError{Kind: ErrAmbiguous, Matches: matches}
		}

		matchedLine := lines[matchIdx]
		if isMarkdownHeading(matchedLine) {
			return UserUpdateResult{}, ErrProtectedManualContent
		}
		prefix, stripped := splitBulletPrefix(matchedLine)
		if nonEmpty > 1 && !IsSharedUserMemory(stripped) {
			return UserUpdateResult{}, ErrProtectedManualContent
		}

		var next string
		if action == "replace" {
			replacementLine := prefix + content
			if matchedLine == replacementLine {
				return UserUpdateResult{Content: trimmedRaw, Size: oldSize, Changed: false}, nil
			}
			lines[matchIdx] = replacementLine
			next = strings.Join(lines, "\n")
		} else {
			remaining := append(append([]string(nil), lines[:matchIdx]...), lines[matchIdx+1:]...)
			next = cleanupRemovedLine(remaining)
		}

		newSize := utf8.RuneCountInString(next)
		if newSize > limit && newSize > oldSize {
			return UserUpdateResult{}, &ApplyError{Kind: ErrOverLimit, Size: newSize, Limit: limit}
		}
		if next == trimmedRaw {
			return UserUpdateResult{Content: trimmedRaw, Size: oldSize, Changed: false}, nil
		}
		if err := WriteFile(path, next); err != nil {
			return UserUpdateResult{}, err
		}
		return UserUpdateResult{Content: next, Size: newSize, Changed: true}, nil
	}
	return UserUpdateResult{}, &ApplyError{Kind: ErrInvalid, Field: "action must be add, replace, or remove"}
}

func isProtectedLegacyEntry(entry string) bool {
	if !strings.Contains(entry, "\n") {
		return isMarkdownHeading(entry)
	}
	for _, line := range strings.Split(entry, "\n") {
		if isMarkdownHeading(line) {
			return true
		}
	}
	return true
}

func isMarkdownHeading(line string) bool {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "#") {
		return false
	}
	rest := strings.TrimLeft(trimmed, "#")
	return len(rest) > 0 && rest[0] == ' '
}

func splitBulletPrefix(line string) (prefix, body string) {
	trimmedLeft := strings.TrimLeft(line, " \t")
	indent := line[:len(line)-len(trimmedLeft)]
	for _, marker := range []string{"- ", "* ", "+ "} {
		if strings.HasPrefix(trimmedLeft, marker) {
			return indent + marker, strings.TrimSpace(trimmedLeft[len(marker):])
		}
	}
	return indent, strings.TrimSpace(trimmedLeft)
}

func cleanupRemovedLine(lines []string) string {
	var out []string
	blankRun := 0
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			blankRun++
			if blankRun <= 1 && len(out) > 0 {
				out = append(out, "")
			}
			continue
		}
		blankRun = 0
		out = append(out, line)
	}
	for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	return strings.Join(out, "\n")
}
