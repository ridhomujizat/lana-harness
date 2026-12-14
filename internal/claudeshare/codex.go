package claudeshare

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Codex (the ChatGPT subscription CLI) history and settings shared across
// accounts (spec 88 REQ-WCX-002). A Codex account is a CODEX_HOME folder; a
// named account links the owner's conversation and settings items, so
// `codex resume` lists every conversation under every account and MCP servers,
// skills and instructions stay the same. The account's login and SQLite state
// are never read, listed, linked or moved.

// codexSharedNames are the Codex items a named CODEX_HOME links to the owner's.
// They follow spec 77's rules: an existing link is kept, a real item is renamed
// <name>.before-share-<unix> and linked, and an owner item that does not exist
// is skipped.
//
// auth.json, auth.lock, auth.json.lock, installation_id, models_cache.json and
// every *.sqlite file are deliberately absent: they stay per account.
var codexSharedNames = []string{
	"sessions",
	"session_index.jsonl",
	"history.jsonl",
	"config.toml",
	"AGENTS.md",
	"skills",
	"plugins",
}

// CodexOwnerHome returns the built-in Codex account's CODEX_HOME: $CODEX_HOME
// when set, else ~/.codex (spec 87 REQ-CDX-001).
func CodexOwnerHome() string {
	if dir := strings.TrimSpace(os.Getenv("CODEX_HOME")); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".codex")
}

// ShareCodexHome links the shared items of a named Codex account's CODEX_HOME
// (codexSharedNames) to the owner's own (spec 88 REQ-WCX-002):
//
//   - an account item that is already a link is kept;
//   - a real account file or folder is renamed <name>.before-share-<unix> and
//     linked to the owner's;
//   - an owner item that does not exist is skipped, and an account item of the
//     same name (if any) stays as it is.
//
// The built-in account (accountHome "" or the owner's own CODEX_HOME) and an
// account folder that does not exist are a no-op. No other name is touched;
// auth.json, its lock files, installation_id, models_cache.json and the
// *.sqlite files stay per account. Each item is done on its own; the errors of
// the failed items are joined, and a caller treats a failure as fail-open.
func ShareCodexHome(ownerHome, accountHome string) error {
	if ownerHome == "" || accountHome == "" {
		return nil
	}
	owner, err := filepath.Abs(ownerHome)
	if err != nil {
		return err
	}
	account, err := filepath.Abs(accountHome)
	if err != nil {
		return err
	}
	if sameDir(owner, account) {
		return nil
	}
	info, err := os.Stat(account)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	} else if !info.IsDir() {
		return fmt.Errorf("claudeshare: codex account home %s is not a folder", account)
	}

	mu.Lock()
	defer mu.Unlock()

	stamp := strconv.FormatInt(time.Now().Unix(), 10)
	var errs []error
	for _, name := range codexSharedNames {
		if _, err := linkReplace(account, owner, name, stamp); err != nil {
			errs = append(errs, fmt.Errorf("claudeshare: codex %s: %w", name, err))
		}
	}
	return errors.Join(errs...)
}
