package lana

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
)

// writeFakeCodex puts a fake `codex` shell script first on PATH. No test runs
// the real codex, and every CODEX_HOME is a temporary folder.
func writeFakeCodex(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "codex")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

// sandboxCodexHome keeps the owner CODEX_HOME inside a temporary folder.
func sandboxCodexHome(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", filepath.Join(t.TempDir(), "owner"))
}

// waitCodexSignIn waits until the account's sign-in reaches one of states.
func waitCodexSignIn(t *testing.T, rt *Runtime, name string, states ...string) CodexSignIn {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		state := rt.CodexSignInState(name)
		for _, want := range states {
			if state.State == want {
				return state
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the sign-in of %s is %+v, want one of %v", name, rt.CodexSignInState(name), states)
	return CodexSignIn{}
}

// REQ-CDX-008, AC-CDX-006: a device sign-in runs `codex login --device-auth`
// with CODEX_HOME set, strips the ANSI colours, and reports the real link and
// one-time code; the sign-in ends done once auth.json holds a login.
func TestCodexSignInDeviceAuth(t *testing.T) {
	sandboxCodexHome(t)
	writeFakeCodex(t, `printf 'Welcome to Codex [v\033[90m0.172.0\033[0m]\n'
printf '1. Open this link in your browser and sign in to your account\n'
printf '   \033[94mhttps://auth.openai.com/codex/device\033[0m\n'
printf '2. Enter this one-time code \033[90m(expires in 15 minutes)\033[0m\n'
printf '   \033[94mABCD-EFGH1\033[0m\n'
printf '%s\n' "$@" > "$CODEX_HOME/args.txt"
sleep 0.3
cat > "$CODEX_HOME/auth.json" <<'JSON'
{"auth_mode":"chatgpt","tokens":{"access_token":"eyJfake.access.token","refresh_token":"refresh-secret","id_token":"eyJfake.id.token"}}
JSON
exit 0`)

	home := t.TempDir()
	rt := &Runtime{home: home}
	state, err := rt.StartCodexSignIn(core.RuntimeAccount{Name: "codex-2"})
	if err != nil || state.State != CodexSignInRunning {
		t.Fatalf("start = %+v %v", state, err)
	}
	if _, err := rt.StartCodexSignIn(core.RuntimeAccount{Name: "codex-2"}); !errors.Is(err, ErrCodexSignInRunning) {
		t.Fatalf("second start = %v", err)
	}

	accountHome := filepath.Join(home, "codex", "codex-2")
	deadline := time.Now().Add(10 * time.Second)
	for {
		state = rt.CodexSignInState("codex-2")
		if state.URL != "" && state.Code != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the sign-in printed no link and code: %+v", state)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if state.State != CodexSignInRunning || state.URL != "https://auth.openai.com/codex/device" || state.Code != "ABCD-EFGH1" {
		t.Fatalf("running = %+v", state)
	}

	done := waitCodexSignIn(t, rt, "codex-2", CodexSignInDone, CodexSignInFailed)
	if done.State != CodexSignInDone || done.Error != "" {
		t.Fatalf("done = %+v", done)
	}
	if done.URL != "https://auth.openai.com/codex/device" || done.Code != "ABCD-EFGH1" {
		t.Fatalf("done link/code = %+v", done)
	}
	args, err := os.ReadFile(filepath.Join(accountHome, "args.txt"))
	if err != nil {
		t.Fatalf("args: %v", err)
	}
	if string(args) != "login\n--device-auth\n" {
		t.Fatalf("args = %q", args)
	}
	if _, err := os.Stat(filepath.Join(accountHome, "auth.json")); err != nil {
		t.Fatalf("auth.json: %v", err)
	}
}

// REQ-CDX-008: cancel kills the sign-in's process group and returns idle.
func TestCodexSignInCancelKillsProcess(t *testing.T) {
	sandboxCodexHome(t)
	writeFakeCodex(t, `printf '   \033[94mhttps://auth.openai.com/codex/device\033[0m\n'
printf '2. Enter this one-time code\n'
printf '   \033[94mABCD-EFGH1\033[0m\n'
echo $$ > "$CODEX_HOME/pid"
sleep 100`)

	home := t.TempDir()
	rt := &Runtime{home: home}
	if _, err := rt.StartCodexSignIn(core.RuntimeAccount{Name: "codex-2"}); err != nil {
		t.Fatal(err)
	}
	accountHome := filepath.Join(home, "codex", "codex-2")
	pidPath := filepath.Join(accountHome, "pid")
	var pid int
	deadline := time.Now().Add(10 * time.Second)
	for pid == 0 {
		data, err := os.ReadFile(pidPath)
		if err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(data)))
		}
		if time.Now().After(deadline) {
			t.Fatalf("no pid file: %v", err)
		}
		if pid == 0 {
			time.Sleep(10 * time.Millisecond)
		}
	}

	state := rt.CancelCodexSignIn("codex-2")
	if state.State != CodexSignInIdle || state.URL != "" || state.Code != "" {
		t.Fatalf("cancelled = %+v", state)
	}
	deadline = time.Now().Add(10 * time.Second)
	for {
		if err := syscall.Kill(pid, 0); err != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("process %d is still alive", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// REQ-CDX-008: a failed sign-in reports the last output line, with any token
// shape redacted.
func TestCodexSignInFailureLine(t *testing.T) {
	sandboxCodexHome(t)
	writeFakeCodex(t, `printf 'starting\n'
printf 'login failed for eyJabcdefgh.abcdefgh.abcdefgh\n'
exit 1`)

	rt := &Runtime{home: t.TempDir()}
	if _, err := rt.StartCodexSignIn(core.RuntimeAccount{Name: "codex-2"}); err != nil {
		t.Fatal(err)
	}
	state := waitCodexSignIn(t, rt, "codex-2", CodexSignInDone, CodexSignInFailed)
	if state.State != CodexSignInFailed || !strings.Contains(state.Error, "login failed") {
		t.Fatalf("failed = %+v", state)
	}
	if strings.Contains(state.Error, "eyJabcdefgh") {
		t.Fatalf("an error line holds a token: %q", state.Error)
	}
}
