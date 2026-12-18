package agenthome

import (
	"errors"
	"regexp"
	"strings"
	"unicode"

	"github.com/ridhomujizat/lana-harness/internal/secretlike"
)

// ErrPrivateContentInSharedUser is returned when a replace operation attempts
// to write agent-private or ambiguous content into the shared USER.md file.
var ErrPrivateContentInSharedUser = errors.New("shared user memory only accepts personal identity, name, how to address the owner, or communication language preferences; use target=memory instead")

// ErrSecretInMemory is returned when a model-generated memory write attempts
// to store credentials, secrets, or access tokens in either shared or agent
// memory. Secrets are rejected outright instead of redirected.
var ErrSecretInMemory = errors.New("memory must not store credentials, secrets, or access tokens")

// ResolveMemoryScope enforces memory scope isolation and secret filtering
// consistently across automatic memory capture and the memory_write tool (both
// direct and deferred). Manual user edits bypass this model-write guard.
//
// Rules:
//   - Credentials, secrets, and access tokens are rejected outright for both
//     target=user and target=memory (never redirected).
//   - target=user (USER.md) is reserved strictly for narrowly validated
//     personal profile facts: preferred name, preferred form of address, and
//     explicit human communication language preference.
//   - For action=add targeting "user", non-shared or ambiguous content is
//     redirected to target="memory" (redirected=true).
//   - For action=replace targeting "user", the target is never redirected
//     (old_text belongs to USER.md), and non-shared or ambiguous replacement
//     content is rejected with ErrPrivateContentInSharedUser.
//   - For action=remove, the target is never changed.
func ResolveMemoryScope(target, action, content string) (resolvedTarget string, redirected bool, err error) {
	if (action == "add" || action == "replace") && secretlike.Match(content) {
		return target, false, ErrSecretInMemory
	}
	if target != "user" {
		return target, false, nil
	}
	switch action {
	case "add":
		if strings.TrimSpace(content) == "" {
			return target, false, nil
		}
		if IsSharedUserMemory(content) {
			return "user", false, nil
		}
		return "memory", true, nil
	case "replace":
		if strings.TrimSpace(content) == "" {
			return target, false, nil
		}
		if IsSharedUserMemory(content) {
			return "user", false, nil
		}
		return "user", false, ErrPrivateContentInSharedUser
	default:
		return target, false, nil
	}
}

// humanLanguages are natural human languages accepted when paired with an
// explicit communication language preference grammar.
var humanLanguages = map[string]bool{
	"indonesia": true, "indonesian": true,
	"inggris": true, "english": true,
	"jawa": true, "javanese": true,
	"sunda": true, "sundanese": true,
	"melayu": true, "malay": true,
	"jepang": true, "japanese": true,
	"mandarin": true, "chinese": true,
	"arab": true, "arabic": true,
	"spanyol": true, "spanish": true,
	"prancis": true, "french": true,
	"jerman": true, "german": true,
	"korea": true, "korean": true,
	"belanda": true, "dutch": true,
	"portugis": true, "portuguese": true,
	"italia": true, "italian": true,
	"rusia": true, "russian": true,
	"hindi":   true,
	"thai":    true,
	"vietnam": true, "vietnamese": true,
}

// forbiddenNameTokens are clause connectors, operational keywords, and
// non-name words that must never appear inside a validated name or form of
// address.
var forbiddenNameTokens = map[string]bool{
	"dan": true, "and": true, "atau": true, "or": true, "tapi": true, "tetapi": true, "but": true,
	"untuk": true, "for": true, "dengan": true, "with": true, "karena": true, "because": true,
	"yang": true, "that": true, "which": true, "who": true, "when": true, "if": true, "jika": true, "kalau": true,
	"proyek": true, "project": true, "klien": true, "client": true, "customer": true, "pelanggan": true,
	"repo": true, "repository": true, "workspace": true, "codebase": true, "branch": true,
	"api": true, "cli": true, "token": true, "secret": true, "password": true, "credential": true,
	"claude": true, "codex": true, "pnpm": true, "npm": true, "yarn": true, "bun": true, "nix": true,
	"delegate": true, "orchestrator": true, "coding": true, "code": true, "kode": true,
	"report": true, "laporan": true, "daily": true, "schedule": true, "cron": true,
	"budget": true, "anggaran": true, "kontrak": true, "contract": true, "dokumen": true, "document": true,
	"task": true, "tasks": true, "tugas": true, "redesign": true, "deploy": true,
	"use": true, "gunakan": true, "pakai": true, "always": true, "selalu": true, "never": true, "jangan": true,
}

// Anchored positive grammars for narrow, unambiguous global profile facts.
// Every pattern validates the ENTIRE sentence rather than matching a keyword.
var (
	sentenceSplitRE = regexp.MustCompile(`[.!?]+\s+`)

	// Name & form of address (Indonesian & English).
	namePatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)^(?:nama(?:\s+lengkap|\s+panggilan)?\s+(?:saya|aku|user|owner|pemilik|pengguna)(?:\s+adalah)?|saya\s+bernama|aku\s+bernama)\s*(?:[:=]\s*|\s+)(.+)$`),
		regexp.MustCompile(`(?i)^(?:(?:tolong\s+)?(?:panggil|sapa)\s+(?:saya|aku|user|owner|pemilik|pengguna)(?:\s+dengan)?|(?:user|owner|pemilik|pengguna)\s+dipanggil|dipanggil)\s*(?:[:=]\s*|\s+)(.+)$`),
		regexp.MustCompile(`(?i)^(?:(?:the\s+)?(?:my|owner'?s?|user'?s?)\s+(?:preferred\s+|full\s+)?name(?:\s+is|\s*[:=])|name\s*[:=]|preferred\s+name\s*[:=])\s*(.+)$`),
		regexp.MustCompile(`(?i)^(?:(?:please\s+)?(?:call|address)\s+(?:me|the\s+owner|owner|the\s+user|user)(?:\s+as)?|(?:the\s+)?(?:owner|user)\s+(?:is\s+addressed|prefers\s+to\s+be\s+(?:called|addressed))(?:\s+as)?|(?:you\s+can\s+)?call\s+me|addressed\s+as)\s*(?:[:=]\s*|\s+)(.+)$`),
	}

	// Explicit communication language preference (Indonesian & English).
	languagePatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)^(?:(?:saya|aku|user|owner|pemilik|pengguna)\s+)?(?:lebih\s+suka|suka|menggunakan|gunakan|pakai|berkomunikasi\s+(?:dalam|dengan|pakai)|berbicara\s+(?:dalam|dengan|pakai))\s+(?:bahasa\s+)?([a-z]+)(?:\s+(?:dan|atau|and|or|/)\s+(?:bahasa\s+)?([a-z]+))?$`),
		regexp.MustCompile(`(?i)^(?:(?:tolong\s+)?(?:jawab|balas|respon|komunikasi|berkomunikasi)\s+(?:dalam|pakai|dengan)\s+)(?:bahasa\s+)?([a-z]+)(?:\s+(?:dan|atau|and|or|/)\s+(?:bahasa\s+)?([a-z]+))?$`),
		regexp.MustCompile(`(?i)^(?:preferensi\s+bahasa|bahasa\s+komunikasi|bahasa)\s*[:=]\s*(?:bahasa\s+)?([a-z]+)(?:\s+(?:dan|atau|and|or|/)\s+(?:bahasa\s+)?([a-z]+))?$`),
		regexp.MustCompile(`(?i)^(?:(?:the\s+)?(?:i|owner|user)\s+)?(?:prefer|prefers|speak|speaks|use|uses|communicate\s+in|communicates\s+in)\s+(?:bahasa\s+)?([a-z]+)(?:\s+(?:and|or|dan|atau|/)\s+(?:bahasa\s+)?([a-z]+))?$`),
		regexp.MustCompile(`(?i)^(?:(?:please\s+)?(?:reply|respond|answer|write|talk|chat)\s+in\s+)(?:bahasa\s+)?([a-z]+)(?:\s+(?:and|or|dan|atau|/)\s+(?:bahasa\s+)?([a-z]+))?$`),
		regexp.MustCompile(`(?i)^(?:language\s+preference|preferred\s+language|communication\s+language|language)\s*[:=]\s*(?:bahasa\s+)?([a-z]+)(?:\s+(?:and|or|dan|atau|/)\s+(?:bahasa\s+)?([a-z]+))?$`),
	}
)

// IsSharedUserMemory reports whether a model-generated entry clearly and
// completely represents an unambiguous personal profile fact eligible for
// automatic global sharing in USER.md:
//   - User's preferred name
//   - User's preferred form of address
//   - Explicit human communication language preference
//
// Validation is conservative and positive: the entire entry (single line, no
// extra private/operational clauses, no identifiers, no secrets) must satisfy
// one of the allowed personal profile grammars. Anything ambiguous, mixed,
// multi-line, operational, project-specific, or containing unknown identifiers
// returns false so it stays isolated in agent-local MEMORY.md.
func IsSharedUserMemory(content string) bool {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return false
	}
	// Multi-line content, legacy separators, and secret-like strings are never
	// automatically eligible for shared global memory.
	if strings.ContainsAny(trimmed, "\r\n") || strings.Contains(trimmed, Separator) {
		return false
	}
	if secretlike.Match(trimmed) || containsCodeIdentifier(trimmed) {
		return false
	}

	// Validate every sentence in the entry (at most 2 short sentences, e.g.
	// "My name is Ridho. Call me Ridho."). If any sentence fails positive
	// validation, reject the entire entry.
	parts := sentenceSplitRE.Split(trimmed, -1)
	if len(parts) == 0 || len(parts) > 2 {
		return false
	}
	for _, part := range parts {
		sentence := strings.TrimSpace(part)
		sentence = strings.TrimRight(sentence, ".!")
		sentence = strings.TrimSpace(sentence)
		if sentence == "" {
			return false
		}
		if !isSharedProfileSentence(sentence) {
			return false
		}
	}
	return true
}

func isSharedProfileSentence(sentence string) bool {
	// Reject internal clause delimiters that often smuggle secondary
	// instructions into a single line.
	if strings.ContainsAny(sentence, ";,()[]{}`<>|/\t") {
		return false
	}
	for _, re := range namePatterns {
		if m := re.FindStringSubmatch(sentence); len(m) == 2 {
			if isValidPersonName(m[1]) {
				return true
			}
		}
	}
	for _, re := range languagePatterns {
		if m := re.FindStringSubmatch(sentence); len(m) >= 2 {
			lang1 := strings.ToLower(m[1])
			if !humanLanguages[lang1] {
				continue
			}
			if len(m) >= 3 && m[2] != "" {
				lang2 := strings.ToLower(m[2])
				if !humanLanguages[lang2] {
					continue
				}
			}
			return true
		}
	}
	return false
}

// isValidPersonName checks that raw is a clean 1-4 word name or form of
// address (with optional surrounding quotes), containing only letters,
// hyphens, or apostrophes, and no digits, symbols, or clause connectors.
func isValidPersonName(raw string) bool {
	s := strings.TrimSpace(raw)
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			s = strings.TrimSpace(s[1 : len(s)-1])
		}
	}
	if s == "" {
		return false
	}
	words := strings.Fields(s)
	if len(words) == 0 || len(words) > 4 {
		return false
	}
	for _, w := range words {
		clean := strings.TrimSuffix(w, ".")
		if clean == "" {
			return false
		}
		lower := strings.ToLower(clean)
		if forbiddenNameTokens[lower] {
			return false
		}
		hasLetter := false
		for _, r := range clean {
			if unicode.IsLetter(r) {
				hasLetter = true
				continue
			}
			if r == '-' || r == '\'' || r == '’' {
				continue
			}
			return false
		}
		if !hasLetter {
			return false
		}
	}
	return true
}

// containsCodeIdentifier reports whether s contains an uppercase codename,
// ticket/project identifier, or structured identifier such as "NILA-539",
// "KELAPA-741", "X9-442", or "proj_alpha_1".
func containsCodeIdentifier(s string) bool {
	for _, field := range strings.Fields(s) {
		token := strings.Trim(field, ".,!?;:\"'()[]{}")
		if token == "" {
			continue
		}
		// Any token with an underscore is a code/env/project identifier.
		if strings.ContainsRune(token, '_') {
			return true
		}
		// Any token containing both a letter and a digit (e.g. NILA-539,
		// X9-442, PRJ123, v2, 07:00) is not a plain personal name/language.
		hasLetter := false
		hasDigit := false
		for _, r := range token {
			if unicode.IsLetter(r) {
				hasLetter = true
			} else if unicode.IsDigit(r) {
				hasDigit = true
			}
		}
		if hasLetter && hasDigit {
			return true
		}
	}
	return false
}
