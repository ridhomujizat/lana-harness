// Package agyenv builds the environment of an Antigravity (agy) process.
package agyenv

import "strings"

// scrubbedEnv lists the variables lana never passes to agy, so agy always
// uses the account's own Google login and never an API key, Agent Platform
// (Vertex) credentials, or a cloud project (ADR 0022, API-AGY-010).
var scrubbedEnv = []string{
	"GEMINI_API_KEY",
	"GOOGLE_API_KEY",
	"GOOGLE_APPLICATION_CREDENTIALS",
	"GOOGLE_GENAI_USE_VERTEXAI",
	"GOOGLE_CLOUD_PROJECT",
	"GOOGLE_CLOUD_LOCATION",
}

// autoUpdateEnv is pinned on every child so agy never updates itself mid-turn
// (REQ-AGY-002).
const autoUpdateEnv = "AGY_CLI_DISABLE_AUTO_UPDATE=true"

// File-based token storage for added accounts (spec 77 REQ-WRA-013, pending
// the owner's live check: sign an added account out and in again on the
// scratch daemon; no "Keychain Not Found" dialog means it works).
//
// An added account runs agy with its own HOME, which has no macOS login
// Keychain, so a keychain write (sign-in, token refresh) pops "Keychain Not
// Found — A keychain cannot be found to store “antigravity.”". agy 1.5.17's
// changelog: "Fixed the macOS "Keychain Not Found" dialog reappearing about
// once an hour: after a keychain write fails, the CLI now saves your sign-in
// token to its file-based storage for the rest of the session" and "Fixed
// running `agy` over SSH on macOS always bypassing your existing macOS Keychain
// sign-in …; when your login Keychain is unlocked, `agy` now reuses it and
// falls back to file-based token storage when locked." The binary logs "Using
// file-based token storage because %s detected" and reads SSH_CONNECTION,
// SSH_CLIENT and SSH_TTY. Setting SSH_CONNECTION makes agy treat the HOME's
// missing login Keychain as unavailable and use its file-based storage
// without trying a keychain write. The built-in account (the owner's real
// HOME and login Keychain) never gets it.
const (
	// FileTokenStorageName is the variable set for added accounts.
	FileTokenStorageName = "SSH_CONNECTION"
	// FileTokenStorageValue is its value: a loopback SSH connection.
	FileTokenStorageValue = "127.0.0.1 0 127.0.0.1 0"
)

// Build returns the child environment: the daemon environment minus the
// Google API-key and Agent Platform variables, with AGY_CLI_DISABLE_AUTO_UPDATE
// pinned. A given home replaces HOME and USERPROFILE (each exactly once),
// so an account's agy finds only its own login, and sets SSH_CONNECTION when
// the daemon environment has none (REQ-WRA-013), so agy keeps that login in
// its file-based storage instead of a Keychain the HOME does not have.
func Build(base []string, home string) []string {
	env := make([]string, 0, len(base)+4)
	hasFileStorageEnv := false
	for _, kv := range base {
		name, _, _ := strings.Cut(kv, "=")
		if name == FileTokenStorageName {
			hasFileStorageEnv = true
		}
		drop := false
		for _, s := range scrubbedEnv {
			if name == s {
				drop = true
				break
			}
		}
		if home != "" && (name == "HOME" || name == "USERPROFILE") {
			drop = true
		}
		if !drop {
			env = append(env, kv)
		}
	}
	env = append(env, autoUpdateEnv)
	if home != "" {
		env = append(env, "HOME="+home, "USERPROFILE="+home)
		if !hasFileStorageEnv {
			env = append(env, FileTokenStorageName+"="+FileTokenStorageValue)
		}
	}
	return env
}
