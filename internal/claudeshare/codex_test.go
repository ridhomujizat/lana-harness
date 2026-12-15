package claudeshare

import (
	"os"
	"path/filepath"
	"testing"
)

// codexBackup returns the one <path>.before-share-* file or folder.
func codexBackup(t *testing.T, path string) string {
	t.Helper()
	matches, err := filepath.Glob(path + ".before-share-*")
	if err != nil || len(matches) != 1 {
		t.Fatalf("backup of %s = %v, %v", path, matches, err)
	}
	return matches[0]
}

// AC-WCX-002 / REQ-WCX-002: a named Codex account links every shared item to
// the owner's CODEX_HOME, and a second run keeps the links and adds no backups.
func TestShareCodexHomeLinks(t *testing.T) {
	owner, account := t.TempDir(), t.TempDir()
	write(t, filepath.Join(owner, "sessions", "2026", "01", "rollout.jsonl"), "{}\n")
	write(t, filepath.Join(owner, "session_index.jsonl"), "index\n")
	write(t, filepath.Join(owner, "history.jsonl"), "history\n")
	write(t, filepath.Join(owner, "config.toml"), "model = \"x\"\n")
	write(t, filepath.Join(owner, "AGENTS.md"), "# agents\n")
	write(t, filepath.Join(owner, "skills", "a", "SKILL.md"), "skill\n")
	write(t, filepath.Join(owner, "plugins", "p", "plugin.json"), "{}\n")

	if err := ShareCodexHome(owner, account); err != nil {
		t.Fatal(err)
	}
	for _, name := range codexSharedNames {
		if got := linkTarget(t, filepath.Join(account, name)); got != filepath.Join(owner, name) {
			t.Errorf("%s -> %s, want %s", name, got, filepath.Join(owner, name))
		}
	}
	if backups, _ := filepath.Glob(filepath.Join(account, "*.before-share-*")); len(backups) != 0 {
		t.Fatalf("first run left backups: %v", backups)
	}

	if err := ShareCodexHome(owner, account); err != nil {
		t.Fatal(err)
	}
	if backups, _ := filepath.Glob(filepath.Join(account, "*.before-share-*")); len(backups) != 0 {
		t.Fatalf("second run left backups: %v", backups)
	}
}

// REQ-WCX-002: a real account file or folder is renamed <name>.before-share-<unix>
// and linked, exactly as spec 77 shares agy and Claude Code items.
func TestShareCodexHomeRenamesRealItems(t *testing.T) {
	owner, account := t.TempDir(), t.TempDir()
	write(t, filepath.Join(owner, "config.toml"), "shared\n")
	write(t, filepath.Join(owner, "sessions", "a.jsonl"), "owner-session\n")
	write(t, filepath.Join(account, "config.toml"), "account\n")
	write(t, filepath.Join(account, "sessions", "b.jsonl"), "account-session\n")

	if err := ShareCodexHome(owner, account); err != nil {
		t.Fatal(err)
	}
	if got := linkTarget(t, filepath.Join(account, "config.toml")); got != filepath.Join(owner, "config.toml") {
		t.Fatalf("config.toml -> %s", got)
	}
	linkTarget(t, filepath.Join(account, "sessions"))
	if got := read(t, codexBackup(t, filepath.Join(account, "config.toml"))); got != "account\n" {
		t.Fatalf("config backup = %q", got)
	}
	if got := read(t, filepath.Join(codexBackup(t, filepath.Join(account, "sessions")), "b.jsonl")); got != "account-session\n" {
		t.Fatalf("sessions backup = %q", got)
	}
}

// REQ-WCX-002: an existing link is kept, whatever it points at.
func TestShareCodexHomeKeepsExistingLink(t *testing.T) {
	owner, account := t.TempDir(), t.TempDir()
	elsewhere := t.TempDir()
	write(t, filepath.Join(owner, "sessions", "a.jsonl"), "owner\n")
	write(t, filepath.Join(owner, "history.jsonl"), "history\n")
	if err := os.Symlink(elsewhere, filepath.Join(account, "sessions")); err != nil {
		t.Fatal(err)
	}

	if err := ShareCodexHome(owner, account); err != nil {
		t.Fatal(err)
	}
	if got := linkTarget(t, filepath.Join(account, "sessions")); got != elsewhere {
		t.Fatalf("sessions -> %s, want kept %s", got, elsewhere)
	}
	linkTarget(t, filepath.Join(account, "history.jsonl"))
}

// REQ-WCX-002: an owner item that does not exist is skipped, and the account's
// own item of that name stays as it is.
func TestShareCodexHomeSkipsMissingOwnerItems(t *testing.T) {
	owner, account := t.TempDir(), t.TempDir()
	write(t, filepath.Join(owner, "sessions", "a.jsonl"), "owner\n")
	write(t, filepath.Join(account, "AGENTS.md"), "own\n")
	write(t, filepath.Join(account, "plugins", "p", "x"), "own\n")

	if err := ShareCodexHome(owner, account); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"session_index.jsonl", "history.jsonl", "config.toml"} {
		notExists(t, filepath.Join(account, name))
	}
	if info, err := os.Lstat(filepath.Join(account, "AGENTS.md")); err != nil || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("AGENTS.md replaced: %v %v", info, err)
	}
	if got := read(t, filepath.Join(account, "AGENTS.md")); got != "own\n" {
		t.Fatalf("AGENTS.md = %q", got)
	}
	if got := read(t, filepath.Join(account, "plugins", "p", "x")); got != "own\n" {
		t.Fatalf("plugins content = %q", got)
	}
	linkTarget(t, filepath.Join(account, "sessions"))
}

// REQ-WCX-002: the login and SQLite state stay per account and are never read,
// linked or moved.
func TestShareCodexHomeLeavesLoginAndState(t *testing.T) {
	owner, account := t.TempDir(), t.TempDir()
	write(t, filepath.Join(owner, "config.toml"), "shared\n")
	state := map[string]string{
		"auth.json":                `{"tokens":{}}`,
		"auth.lock":                "",
		"auth.json.lock":           "",
		"installation_id":          "installation",
		"models_cache.json":        "{}",
		"state_5.sqlite":           "sqlite-state",
		"thread_history_12.sqlite": "sqlite-thread",
	}
	for name, body := range state {
		write(t, filepath.Join(account, name), body)
	}

	if err := ShareCodexHome(owner, account); err != nil {
		t.Fatal(err)
	}
	for name, body := range state {
		path := filepath.Join(account, name)
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatalf("lstat %s: %v", name, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			t.Fatalf("%s became a link", name)
		}
		if got := read(t, path); got != body {
			t.Fatalf("%s = %q, want unchanged", name, got)
		}
		notExists(t, filepath.Join(owner, name))
	}
	// The shared item was linked, so the run did something.
	linkTarget(t, filepath.Join(account, "config.toml"))
}

// REQ-WCX-002: the built-in account and a missing account folder are a no-op.
func TestShareCodexHomeNoOp(t *testing.T) {
	owner := t.TempDir()
	for _, account := range []string{"", owner, filepath.Join(owner, "..", filepath.Base(owner))} {
		if err := ShareCodexHome(owner, account); err != nil {
			t.Fatalf("account %q: %v", account, err)
		}
	}
	missing := filepath.Join(t.TempDir(), "gone")
	if err := ShareCodexHome(owner, missing); err != nil {
		t.Fatalf("missing account: %v", err)
	}
	notExists(t, missing)
	if err := ShareCodexHome("", t.TempDir()); err != nil {
		t.Fatalf("empty owner: %v", err)
	}
	if entries, _ := os.ReadDir(owner); len(entries) != 0 {
		t.Fatalf("owner CODEX_HOME touched: %v", entries)
	}
}
