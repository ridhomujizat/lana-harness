package agenthome

import (
	"errors"
	"testing"
)

func TestResolveMemoryScopeMandatoryRegression(t *testing.T) {
	cases := []struct {
		input      string
		wantTarget string
	}{
		// Eligible personal profile facts (name, form of address, explicit communication language).
		{"Nama saya Ridho", "user"},
		{"Nama saya Ridho.", "user"},
		{"Panggil saya Ridho", "user"},
		{"Panggil saya Ridho.", "user"},
		{"My name is Ridho.", "user"},
		{"Please call me Ridho.", "user"},
		{"Saya lebih suka bahasa Indonesia", "user"},
		{"Jawab dalam bahasa Indonesia", "user"},
		{"Jawab dalam bahasa Indonesia.", "user"},
		{"Please reply in English.", "user"},
		{"Name: Ridho", "user"},
		{"Language: Indonesian", "user"},
		{"Bahasa: Indonesia", "user"},
		{"Dipanggil \"boss\"", "user"},

		// Mandatory non-shared cases: must NEVER enter global USER.md automatically.
		{"Use pnpm instead of npm.", "memory"},
		{"Always delegate coding tasks to Claude Code CLI.", "memory"},
		{"Run claude -p for redesign tasks.", "memory"},
		{"Act as an orchestrator for coding tasks.", "memory"},
		{"Project name: NILA-539.", "memory"},
		{"Nama proyek privat adalah NILA-539.", "memory"},
		{"Nama proyek privat adalah NILA-539", "memory"},
		{"Client name: NILA-539.", "memory"},
		{"Client name: NILA-539", "memory"},
		{"Nama saya Ridho dan proyek saya NILA-539.", "memory"},
		{"Nama saya Ridho dan proyek saya NILA-539", "memory"},
		{"Nama saya Ridho dan klien saya NILA-539.", "memory"},
		{"Nama saya Ridho dan klien saya NILA-539", "memory"},
		{"Nama saya Ridho. Anggaran akuisisi Rp 500 juta.", "memory"},
		{"Bahasa pemrograman proyek ini Go.", "memory"},
		{"Bahasa pemrograman proyek ini Go", "memory"},
		{"Language: SQL.", "memory"},
		{"Language: Go.", "memory"},
		{"Dokumen kontrak KELAPA-741 ditulis dalam bahasa Indonesia.", "memory"},
		{"Dokumen kontrak KELAPA-741 ditulis dalam bahasa Indonesia", "memory"},
		{"Send a daily GitHub report at 07:00.", "memory"},
		{"Use the environment token to access the internal API.", "memory"},
		{"Jawab lebih singkat untuk laporan proyek ini.", "memory"},
		{"Gunakan pnpm untuk proyek ini", "memory"},
		{"Jawab lebih singkat", "memory"},
		{"Workspace menggunakan Nix", "memory"},
		{"KELAPA-741", "memory"},
		{"X9-442", "memory"},
		{"proj_alpha_77", "memory"},
		{"Informasi ambigu", "memory"},
		{"My name is Ridho. Always delegate coding tasks to Claude Code CLI.", "memory"},
		{"Please call me Ridho, and always use bun.", "memory"},
		{"My name is Ridho\nAlways summarize PRs in 3 bullets", "memory"},
		{"Nama saya Ridho\nGunakan pnpm untuk semua repo", "memory"},
	}
	for _, tc := range cases {
		t.Run(tc.input, func(t *testing.T) {
			got, redirected, err := ResolveMemoryScope("user", "add", tc.input)
			if err != nil {
				t.Fatalf("unexpected err for add: %v", err)
			}
			if got != tc.wantTarget {
				t.Fatalf("ResolveMemoryScope(user, add, %q) = %q, want %q", tc.input, got, tc.wantTarget)
			}
			if redirected != (tc.wantTarget == "memory") {
				t.Fatalf("redirected = %v, want %v", redirected, tc.wantTarget == "memory")
			}
		})
	}
}

func TestResolveMemoryScopeReplaceAndRemove(t *testing.T) {
	// Replace with valid personal identity stays on target=user.
	got, redirected, err := ResolveMemoryScope("user", "replace", "Panggil saya Bos Ridho")
	if err != nil || got != "user" || redirected {
		t.Fatalf("valid user replace = (%q, %v, %v), want (user, false, nil)", got, redirected, err)
	}

	// Replace with agent-private, mixed, multi-line, or ambiguous content must
	// NOT redirect and must be rejected.
	for _, bad := range []string{
		"Use pnpm instead of npm.",
		"Always delegate coding tasks to Claude Code CLI.",
		"Run claude -p for redesign tasks.",
		"Act as an orchestrator for coding tasks.",
		"Project name: NILA-539.",
		"Nama proyek privat adalah NILA-539.",
		"Client name: NILA-539.",
		"Nama saya Ridho dan proyek saya NILA-539.",
		"Nama saya Ridho dan klien saya NILA-539.",
		"Nama saya Ridho. Anggaran akuisisi Rp 500 juta.",
		"Bahasa pemrograman proyek ini Go.",
		"Language: SQL.",
		"Language: Go.",
		"Dokumen kontrak KELAPA-741 ditulis dalam bahasa Indonesia.",
		"Send a daily GitHub report at 07:00.",
		"Use the environment token to access the internal API.",
		"Jawab lebih singkat untuk laporan proyek ini.",
		"KELAPA-741",
		"Informasi ambigu",
		"My name is Ridho\nAlways use Claude Code",
	} {
		got, redirected, err := ResolveMemoryScope("user", "replace", bad)
		if !errors.Is(err, ErrPrivateContentInSharedUser) {
			t.Fatalf("replace(%q) err = %v, want ErrPrivateContentInSharedUser", bad, err)
		}
		if got != "user" || redirected {
			t.Fatalf("replace(%q) must keep original target without redirecting, got (%q, %v)", bad, got, redirected)
		}
	}

	// Remove never redirects and is always allowed on target=user.
	got, redirected, err = ResolveMemoryScope("user", "remove", "")
	if err != nil || got != "user" || redirected {
		t.Fatalf("remove = (%q, %v, %v), want (user, false, nil)", got, redirected, err)
	}
}

func TestResolveMemoryScopeRejectsSecretsWithoutRedirect(t *testing.T) {
	secrets := []string{
		"api_key: sk-1234567890abcdef1234",
		"My token is ghp_1234567890abcdef1234567890",
		"password=supersecretpass",
		"Authorization: Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9",
		"-----BEGIN OPENSSH PRIVATE KEY-----",
	}
	for _, target := range []string{"user", "memory"} {
		for _, action := range []string{"add", "replace"} {
			for _, secret := range secrets {
				got, redirected, err := ResolveMemoryScope(target, action, secret)
				if !errors.Is(err, ErrSecretInMemory) {
					t.Fatalf("ResolveMemoryScope(%q, %q, <secret>) err = %v, want ErrSecretInMemory", target, action, err)
				}
				if redirected || got != target {
					t.Fatalf("secret must be rejected, not redirected: got (%q, %v)", got, redirected)
				}
			}
		}
	}
}
