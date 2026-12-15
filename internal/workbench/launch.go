package workbench

import (
	"path/filepath"
	"strings"
)

// launchesCodex reports whether a pane starts Codex: its command is codex, or
// the line typed into the shell runs codex.
func launchesCodex(command []string, input string) bool {
	if len(command) > 0 && filepath.Base(command[0]) == "codex" {
		return true
	}
	word := inputCommandWord(input)
	return word != "" && filepath.Base(word) == "codex"
}

// inputCommandWord returns the command word of a line typed into a shell,
// skipping a leading env and its NAME=value assignments.
func inputCommandWord(input string) string {
	words := splitCommandWords(input)
	i := 0
	if i < len(words) && words[i] == "env" {
		i++
	}
	for i < len(words) && isEnvAssignment(words[i]) {
		i++
	}
	if i < len(words) {
		return words[i]
	}
	return ""
}

// isEnvAssignment reports whether tok is a NAME=value assignment.
func isEnvAssignment(tok string) bool {
	name, _, ok := strings.Cut(tok, "=")
	return ok && isEnvName(name)
}

// isEnvName reports whether name is a shell variable name.
func isEnvName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c == '_', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
		case c >= '0' && c <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}

// splitCommandWords splits a shell line on whitespace, respecting single and
// double quotes so a quoted value with spaces stays in one word.
func splitCommandWords(line string) []string {
	var words []string
	var b strings.Builder
	var quote byte
	inWord := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			} else {
				b.WriteByte(c)
			}
			inWord = true
		case c == '\'' || c == '"':
			quote = c
			inWord = true
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			if inWord {
				words = append(words, b.String())
				b.Reset()
				inWord = false
			}
		default:
			b.WriteByte(c)
			inWord = true
		}
	}
	if inWord {
		words = append(words, b.String())
	}
	return words
}
