//go:build darwin || linux

package workbench

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// codexTestID is a canonical UUID of the shape Codex uses for a thread.
const codexTestID = "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"

// AC-WCX-003 / REQ-WCX-003: a thread-writer-locks/<uuid>.lock open file names
// the conversation and its account folder.
func TestCodexFromOpenFiles(t *testing.T) {
	owner := "/home/owner/.codex"
	named := "/home/owner/.lana/codex/work"

	// The owner's CODEX_HOME is the built-in account: home "".
	if id, home, ok := codexFromOpenFiles([]string{
		"/tmp/unrelated",
		owner + "/thread-writer-locks/" + codexTestID + ".lock",
	}, owner); !ok || id != codexTestID || home != "" {
		t.Fatalf("owner = %q, %q, %v", id, home, ok)
	}

	// Another folder above thread-writer-locks is a named account's home.
	if id, home, ok := codexFromOpenFiles([]string{
		named + "/thread-writer-locks/" + codexTestID + ".lock",
	}, owner); !ok || id != codexTestID || home != named {
		t.Fatalf("named = %q, %q, %v", id, home, ok)
	}

	// The first matching lock wins.
	if id, home, ok := codexFromOpenFiles([]string{
		named + "/thread-writer-locks/" + codexTestID + ".lock",
		owner + "/thread-writer-locks/" + codexTestID + ".lock",
	}, owner); !ok || home != named {
		t.Fatalf("first lock = %q, %q, %v", id, home, ok)
	}

	// An upper-case UUID is an id too.
	upper := strings.ToUpper(codexTestID)
	if id, home, ok := codexFromOpenFiles([]string{owner + "/thread-writer-locks/" + upper + ".lock"}, owner); !ok || id != upper || home != "" {
		t.Fatalf("upper = %q, %q, %v", id, home, ok)
	}

	// A lock that is not a UUID, or a path that is not under
	// thread-writer-locks, gives nothing.
	for _, paths := range [][]string{
		{owner + "/thread-writer-locks/not-a-uuid.lock"},
		{owner + "/thread-writer-locks/" + codexTestID + ".txt"},
		{owner + "/sessions/2026/01/01/rollout-" + codexTestID + ".jsonl"},
		{owner + "/thread-writer-locks/" + codexTestID + ".lock/extra"},
		{owner + "/other/" + codexTestID + ".lock"},
		nil,
	} {
		if id, home, ok := codexFromOpenFiles(paths, owner); ok || id != "" || home != "" {
			t.Fatalf("%v = %q, %q, %v; want none", paths, id, home, ok)
		}
	}
}

// REQ-WCX-003: the lookup reads the open files of the pane's codex process and
// records the conversation for the pane like the agy record.
func TestCodexLookupOpenFiles(t *testing.T) {
	owner := t.TempDir()
	t.Setenv("CODEX_HOME", owner)
	lana := t.TempDir()
	query := agentQuery{PID: os.Getpid(), LanaHome: lana, SessionID: "abc123"}

	locks := filepath.Join(owner, "thread-writer-locks")
	if err := os.MkdirAll(locks, 0o700); err != nil {
		t.Fatal(err)
	}
	lock, err := os.Create(filepath.Join(locks, codexTestID+".lock"))
	if err != nil {
		t.Fatal(err)
	}
	found, ok := codexLookup(query)
	if !ok || found.ID != codexTestID || found.ConfigDir != "" {
		t.Fatalf("built-in lookup = %+v, %v", found, ok)
	}
	rec, ok := readAgentRecord(lana, "abc123")
	if !ok || rec.Agent != AgentCodex || rec.ConversationID != codexTestID || rec.Home != "" {
		t.Fatalf("record = %+v, %v", rec, ok)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}

	named := t.TempDir()
	locks = filepath.Join(named, "thread-writer-locks")
	if err := os.MkdirAll(locks, 0o700); err != nil {
		t.Fatal(err)
	}
	namedLock, err := os.Create(filepath.Join(locks, codexTestID+".lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = namedLock.Close() }()
	found, ok = codexLookup(query)
	if !ok || found.ID != codexTestID || !sameDir(found.ConfigDir, named) {
		t.Fatalf("named lookup = %+v, %v", found, ok)
	}
}

// AC-WCX-004 / REQ-WCX-004: the restore line of a codex pane.
func TestCodexResumeLine(t *testing.T) {
	home := t.TempDir()
	quoted := filepath.Join(t.TempDir(), "it's")
	if err := os.Mkdir(quoted, 0o700); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		id, dir, want string
	}{
		{codexTestID, home, "env CODEX_HOME='" + home + "' codex resume " + codexTestID},
		{"", home, "env CODEX_HOME='" + home + "' codex resume --last"},
		{codexTestID, "", "codex resume " + codexTestID},
		{"", "", "codex resume --last"},
		{"bad id;", "", "codex resume --last"},
		// A home that is gone or cannot be quoted falls back to the plain form.
		{codexTestID, filepath.Join(home, "gone"), "codex resume " + codexTestID},
		{codexTestID, quoted, "codex resume " + codexTestID},
	}
	for _, c := range cases {
		if got, ok := resumeLine(AgentCodex, c.id, c.dir, "", nil); !ok || got != c.want {
			t.Errorf("resumeLine(codex, %q, %q) = %q, %v; want %q", c.id, c.dir, got, ok, c.want)
		}
	}
}

// fakeCodexBin writes a fake "fakecodex" foreground program that exits on the
// first Ctrl+C, and the "codex" the typed line starts, which only prints what it
// got. Never a real codex.
func fakeCodexBin(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	fake := "#!/bin/sh\ntrap 'echo fake-codex-exit; exit 0' INT\necho fake-codex-\"\"ready\n" +
		"i=0\nwhile [ $i -lt 400 ]; do sleep 0.05; i=$((i+1)); done\n"
	resumed := "#!/bin/sh\necho \"codex-\"\"resumed home=[$CODEX_HOME] args=[$*]\"\n"
	for name, body := range map[string]string{"fakecodex": fake, "codex": resumed} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return bin
}

// codexSwitchSession starts an interactive /bin/sh pane with bin first on its
// PATH and an empty CODEX_HOME, so the built-in account's line is testable.
func codexSwitchSession(t *testing.T, bin string) *session {
	t.Helper()
	ss, err := newSession(newID(), CreateOptions{
		Command: []string{"/bin/sh"},
		Dir:     t.TempDir(),
		// Wide enough that the echo of a typed line never wraps.
		Cols: 1000,
		Env:  []string{"PATH=" + bin + ":/usr/bin:/bin", "PS1=$ ", "ENV=", "CODEX_HOME="},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ss.kill)
	return ss
}

// AC-WCX-004: a codex pane switches to a named account, the line carries the
// CODEX_HOME prefix, the pane's record holds the new home, and a claude switch
// of the codex pane is no_conversation.
func TestSwitchAccountCodex(t *testing.T) {
	t.Setenv("LANA_SHARE_HISTORY", "")
	lana := shortHome(t)
	setCoreHome(lana)
	t.Cleanup(func() { setCoreHome("") })
	bin := fakeCodexBin(t)
	ss := codexSwitchSession(t, bin)
	waitOutput(t, ss, "$ ")
	if _, err := ss.p.write([]byte("fakecodex\r")); err != nil {
		t.Fatal(err)
	}
	waitOutput(t, ss, "fake-codex-ready")
	ss.mu.Lock()
	ss.rAgent, ss.agentSession, ss.agentSeen = AgentCodex, codexTestID, time.Now()
	ss.mu.Unlock()
	if info := ss.info(); info.AccountSwitch != SwitchReady || info.ConversationAgent != AgentCodex || info.ConversationID != codexTestID {
		t.Fatalf("before switch: %+v", info)
	}

	err := ss.switchAccount(SwitchOptions{})
	if !errors.Is(err, ErrNoConversation) || err.Error() != "No Claude conversation in this pane" {
		t.Fatalf("claude switch of a codex pane = %v", err)
	}

	account := t.TempDir()
	if err := ss.switchAccount(SwitchOptions{Agent: AgentCodex, ConfigDir: account}); err != nil {
		t.Fatalf("switch: %v\n%s", err, ss.output())
	}
	waitOutput(t, ss, "codex-resumed home=["+account+"] args=[resume "+codexTestID+"]")
	out := ss.output()
	if !strings.Contains(out, "fake-codex-exit") {
		t.Fatalf("codex did not get Ctrl+C:\n%s", out)
	}
	if info := ss.info(); info.AgentConfigDir != account {
		t.Fatalf("after switch: %+v", info)
	}
	rec, ok := readAgentRecord(lana, ss.id)
	if !ok || rec.Agent != AgentCodex || rec.ConversationID != codexTestID || rec.Home != account {
		t.Fatalf("record after switch = %+v, %v", rec, ok)
	}

	// A codex switch of a non-codex pane is no_conversation too.
	other := codexSwitchSession(t, bin)
	waitOutput(t, other, "$ ")
	other.mu.Lock()
	other.rAgent, other.agentSession = "claude", switchTestID
	other.mu.Unlock()
	if err := other.switchAccount(SwitchOptions{Agent: AgentCodex}); !errors.Is(err, ErrNoConversation) ||
		err.Error() != "No Codex conversation in this pane" {
		t.Fatalf("codex switch of a claude pane = %v", err)
	}
}

// AC-WCX-004: a codex pane at its prompt switches to the built-in account with
// the plain codex form.
func TestSwitchAccountCodexBuiltin(t *testing.T) {
	t.Setenv("LANA_SHARE_HISTORY", "")
	lana := shortHome(t)
	setCoreHome(lana)
	t.Cleanup(func() { setCoreHome("") })
	ss := codexSwitchSession(t, fakeCodexBin(t))
	waitOutput(t, ss, "$ ")
	ss.mu.Lock()
	ss.rAgent, ss.agentSession, ss.agentSeen = AgentCodex, codexTestID, time.Now()
	ss.mu.Unlock()

	if err := ss.switchAccount(SwitchOptions{Agent: AgentCodex}); err != nil {
		t.Fatalf("switch: %v\n%s", err, ss.output())
	}
	waitOutput(t, ss, "codex-resumed home=[] args=[resume "+codexTestID+"]")
	if info := ss.info(); info.AgentConfigDir != "" {
		t.Fatalf("config dir after built-in switch = %q", info.AgentConfigDir)
	}
	if !errors.Is(stillRunningError(AgentCodex), ErrStillRunning) ||
		stillRunningError(AgentCodex).Error() != "Codex did not exit. Exit it in the pane and try again." {
		t.Fatalf("still running = %v", stillRunningError(AgentCodex))
	}
}

// REQ-WCX-002: the share gate keeps a scratch core from linking into the
// owner's ~/.codex; with LANA_SHARE_HISTORY=1 it links a named account.
func TestShareRestoredCodex(t *testing.T) {
	lana, owner, account := t.TempDir(), t.TempDir(), t.TempDir()
	writeTestFile(t, filepath.Join(owner, "config.toml"), "shared\n")
	t.Setenv("CODEX_HOME", owner)
	t.Setenv("LANA_SHARE_HISTORY", "1")
	if !shareRestoredCodex(AgentCodex, account, lana) {
		t.Fatal("shareRestoredCodex did not run for a named codex account")
	}
	got, err := os.Readlink(filepath.Join(account, "config.toml"))
	if err != nil || got != filepath.Join(owner, "config.toml") {
		t.Fatalf("config.toml -> %q, %v", got, err)
	}

	// The built-in account and other agents are left alone.
	if shareRestoredCodex(AgentCodex, "", lana) || shareRestoredCodex(AgentAgy, account, lana) {
		t.Fatal("shareRestoredCodex ran where it should not")
	}
}
