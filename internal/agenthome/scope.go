package agenthome

import (
	"errors"
	"strings"
	"unicode"
)

// ErrPrivateContentInSharedUser is returned when a replace operation attempts
// to write agent-private or ambiguous content into the shared USER.md file.
var ErrPrivateContentInSharedUser = errors.New("shared user memory only accepts personal identity, name, how to address the owner, or communication language preferences; use target=memory instead")

// ResolveMemoryScope enforces memory scope isolation consistently across
// automatic memory capture and the memory_write tool (both direct and
// deferred).
//
// Rules:
//   - target=user (USER.md) is reserved strictly for personal user identity,
//     user name, how to address the user, and communication language
//     preferences.
//   - For action=add targeting "user", non-shared or ambiguous content is
//     redirected to target="memory" (redirected=true).
//   - For action=replace targeting "user", the target is never redirected
//     (old_text belongs to USER.md), and non-shared or ambiguous replacement
//     content is rejected with ErrPrivateContentInSharedUser.
//   - For action=remove, the target is never changed.
func ResolveMemoryScope(target, action, content string) (resolvedTarget string, redirected bool, err error) {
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

// projectAndAgentPhrases are multi-word phrases that clearly indicate project,
// business, document, programming, tooling, environment, working-style, or
// agent-correction context, which must stay in agent memory rather than shared
// USER.md.
var projectAndAgentPhrases = []string{
	"bahasa pemrograman", "programming language", "bahasa kode", "coding language",
	"nama proyek", "nama project", "project name", "repo name", "nama repo",
	"nama file", "file name", "nama folder", "nama branch", "branch name",
	"nama server", "server name", "nama database", "nama tabel", "nama modul",
	"client name", "nama klien", "customer name", "nama pelanggan",
	"unit test", "integration test", "instead of", "cara sebelumnya",
	"jangan gunakan", "jangan pakai", "lebih singkat", "jawab singkat",
	"keep replies", "keep answers", "response format", "format jawaban",
	"coding style", "working style", "gaya kerja",
	"ditulis dalam bahasa", "written in ",
}

// projectAndAgentTokens are whole-word tokens indicating project/business/
// document/tooling/environment/agent-work context (matched on word boundaries
// so short tokens like "go" or "nix" do not collide with unrelated words).
var projectAndAgentTokens = map[string]bool{
	"proyek": true, "project": true, "projects": true,
	"repo": true, "repository": true, "codebase": true, "workspace": true,
	"client": true, "clients": true, "klien": true, "customer": true, "pelanggan": true,
	"vendor": true, "partner": true, "kontrak": true, "contract": true,
	"dokumen": true, "document": true, "documents": true, "invoice": true, "faktur": true,
	"ticket": true, "tiket": true, "issue": true, "order": true, "perusahaan": true, "company": true,
	"laporan": true, "report": true, "artikel": true, "article": true, "spec": true,
	"server": true, "database": true, "db": true, "backend": true, "frontend": true,
	"api": true, "endpoint": true, "migration": true, "migrations": true,
	"deploy": true, "deployment": true, "branch": true, "commit": true,
	"file": true, "folder": true, "directory": true, "direktori": true, "config": true,
	"pnpm": true, "npm": true, "yarn": true, "bun": true, "nix": true, "flake": true,
	"docker": true, "kubernetes": true, "kubectl": true, "cargo": true, "uv": true,
	"git": true, "golang": true, "go": true, "python": true, "rust": true,
	"typescript": true, "javascript": true, "java": true, "kotlin": true, "swift": true,
	"postgres": true, "postgresql": true, "sqlite": true, "mysql": true, "redis": true,
	"lint": true, "linter": true, "build": true, "compiler": true, "framework": true,
	"singkat": true, "ringkas": true, "concise": true, "brief": true, "short": true, "verbose": true,
	"verbosity": true, "bullet": true, "bullets": true, "tabel": true, "markdown": true,
	"format": true, "formatting": true, "workflow": true, "workflows": true,
	"koreksi": true, "correction": true, "salah": true, "keliru": true, "mistake": true,
	"daripada": true, "privat": true, "private": true, "rahasia": true, "secret": true,
	"kode": true, "code": true, "token": true, "password": true, "tool": true, "tools": true,
}

// userIdentityPhrases are explicit sentence-level indicators of the owner's
// personal name, identity, or how to address the owner. Generic "name:" is
// intentionally omitted here and only accepted at the very start of an entry.
var userIdentityPhrases = []string{
	"nama saya", "nama aku", "nama user", "nama owner", "nama pemilik", "nama pengguna",
	"nama lengkap saya", "identitas saya", "saya bernama", "aku bernama",
	"panggil saya", "panggil aku", "panggil user", "panggil owner", "sapa saya",
	"dipanggil", "call me", "address me", "address the owner", "address user",
	"addressed as", "preferred name",
	"my name is", "my name:", "owner's name", "owners name", "owner name is", "owner name:",
	"user's name", "users name", "user name is", "user name:",
	"my pronouns", "owner's pronouns", "user's pronouns", "pronouns:",
	"zona waktu saya", "my timezone", "my time zone", "owner's timezone", "user's timezone",
	"saya tinggal di", "owner lives in", "user lives in",
}

// communicationLanguageCues indicate a sentence is specifically about the
// user's preferred communication language (not describing what language a
// document or artifact is written in).
var communicationLanguageCues = []string{
	"preferensi bahasa", "language preference", "preferred language",
	"lebih suka bahasa", "suka bahasa", "pakai bahasa", "gunakan bahasa",
	"jawab dalam bahasa", "jawab pakai bahasa", "jawab dengan bahasa",
	"berbicara dalam bahasa", "komunikasi dalam bahasa", "berkomunikasi dalam bahasa",
	"reply in ", "respond in ", "answer in ",
	"prefers indonesian", "prefers english", "prefers bahasa",
	"prefer indonesian", "prefer english", "prefer bahasa",
	"speaks indonesian", "speaks english", "speak indonesian", "speak english",
	"use indonesian", "use english",
	"bahasa komunikasi", "communication language",
}

// humanLanguages are natural human languages accepted when paired with an
// explicit communication language preference cue.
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
}

// IsSharedUserMemory reports whether content clearly belongs in shared user
// memory (USER.md): personal user identity, user name, how to address the
// user, or communication language preference. Project/client/document facts,
// identifiers, tooling, environment, working style, corrections, and ambiguous
// statements return false so they stay isolated in agent memory (MEMORY.md).
func IsSharedUserMemory(content string) bool {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return false
	}
	// Structured internal identifiers / codenames like NILA-539 or KELAPA-741
	// never belong in shared USER.md.
	if containsCodeIdentifier(trimmed) {
		return false
	}
	lower := strings.ToLower(trimmed)
	tokens := scopeWordTokens(lower)
	tokenSet := make(map[string]bool, len(tokens))
	for _, tok := range tokens {
		tokenSet[tok] = true
	}

	// 1. Project, client, document, programming, tooling, environment,
	// working-style, and correction context always belongs in agent memory.
	for _, phrase := range projectAndAgentPhrases {
		if containsPhrase(lower, phrase) {
			return false
		}
	}
	for tok := range tokenSet {
		if projectAndAgentTokens[tok] {
			return false
		}
	}

	// 2. Explicit user identity / name / how to address the user.
	if strings.HasPrefix(lower, "name:") || strings.HasPrefix(lower, "language:") || strings.HasPrefix(lower, "bahasa:") {
		return true
	}
	for _, phrase := range userIdentityPhrases {
		if containsPhrase(lower, phrase) {
			return true
		}
	}

	// 3. Explicit communication language preference (must pair a preference
	// or reply cue with a human language, never bare mention of a language).
	for _, cue := range communicationLanguageCues {
		if containsPhrase(lower, cue) {
			if cue == "reply in " || cue == "respond in " || cue == "answer in " {
				for lang := range humanLanguages {
					if tokenSet[lang] {
						return true
					}
				}
				continue
			}
			return true
		}
	}

	// 4. Ambiguous or uncategorized statements default to agent memory.
	return false
}

// containsCodeIdentifier reports whether s contains an uppercase codename or
// ticket/project identifier such as "NILA-539" or "KELAPA-741" (at least two
// uppercase ASCII letters, a hyphen, and at least one digit).
func containsCodeIdentifier(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] != '-' || i < 2 || i+1 >= len(s) {
			continue
		}
		if s[i+1] < '0' || s[i+1] > '9' {
			continue
		}
		left := i - 1
		upperCount := 0
		for left >= 0 && s[left] >= 'A' && s[left] <= 'Z' {
			upperCount++
			left--
		}
		if upperCount < 2 {
			continue
		}
		if left >= 0 && isWordChar(rune(s[left])) {
			continue
		}
		return true
	}
	return false
}

// scopeWordTokens splits lowercased text into alphanumeric word tokens.
func scopeWordTokens(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

// containsPhrase reports whether phrase appears in s on word boundaries (for
// alphanumeric ends of phrase).
func containsPhrase(s, phrase string) bool {
	if phrase == "" {
		return false
	}
	offset := 0
	for {
		idx := strings.Index(s[offset:], phrase)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(phrase)
		leftOK := start == 0 || !isWordChar(rune(s[start-1])) || !isWordChar(rune(phrase[0]))
		rightOK := end == len(s) || !isWordChar(rune(s[end])) || !isWordChar(rune(phrase[len(phrase)-1]))
		if leftOK && rightOK {
			return true
		}
		offset = start + 1
	}
}

func isWordChar(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}
