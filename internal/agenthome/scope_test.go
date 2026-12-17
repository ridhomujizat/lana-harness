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
		{"Nama saya Ridho", "user"},
		{"Panggil saya Ridho", "user"},
		{"Saya lebih suka bahasa Indonesia", "user"},
		{"Jawab dalam bahasa Indonesia", "user"},
		{"Nama proyek privat adalah NILA-539", "memory"},
		{"Bahasa pemrograman proyek ini Go", "memory"},
		{"Gunakan pnpm untuk proyek ini", "memory"},
		{"Jawab lebih singkat", "memory"},
		{"Workspace menggunakan Nix", "memory"},
		{"KELAPA-741", "memory"},
		{"Informasi ambigu", "memory"},
		{"Nama saya Ridho dan proyek saya NILA-539", "memory"},
		{"Client name: NILA-539", "memory"},
		{"Nama saya Ridho dan klien saya NILA-539", "memory"},
		{"Dokumen kontrak KELAPA-741 ditulis dalam bahasa Indonesia", "memory"},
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

	// Replace with agent-private or ambiguous content must NOT redirect and must be rejected.
	for _, bad := range []string{
		"Nama proyek privat adalah NILA-539",
		"Bahasa pemrograman proyek ini Go",
		"Gunakan pnpm untuk proyek ini",
		"KELAPA-741",
		"Informasi ambigu",
		"Client name: NILA-539",
		"Nama saya Ridho dan klien saya NILA-539",
		"Dokumen kontrak KELAPA-741 ditulis dalam bahasa Indonesia",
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
