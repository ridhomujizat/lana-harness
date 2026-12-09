package workbench

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// writeTestFile writes content to path, creating its parent directories.
func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// writeClaudeTranscript writes the transcript a claude conversation with one
// message has, under configDir/projects/<dir>/<id>.jsonl.
func writeClaudeTranscript(t *testing.T, configDir, id string) {
	t.Helper()
	writeTestFile(t, filepath.Join(configDir, "projects", "test", id+".jsonl"), "{}\n")
}

// chtimes sets a file's modification time, so session scanning can be ordered.
func chtimes(t *testing.T, path string, mod time.Time) {
	t.Helper()
	if err := os.Chtimes(path, mod, mod); err != nil {
		t.Fatal(err)
	}
}

// writeSession writes an omp session file: a title line then the session header
// carrying id and cwd.
func writeSession(t *testing.T, path, id, cwd string) {
	t.Helper()
	body := "{\"type\":\"title\",\"title\":\"x\"}\n" +
		"{\"type\":\"session\",\"id\":\"" + id + "\",\"cwd\":\"" + cwd + "\"}\n"
	writeTestFile(t, path, body)
}

func TestClaudeAdapterLookup(t *testing.T) {
	home := t.TempDir()
	const uuid = "0123abcd-0000-0000-0000-000000000000"
	writeTestFile(t, filepath.Join(home, ".claude", "sessions", "4242.json"),
		`{"pid":4242,"sessionId":"`+uuid+`","cwd":"/tmp/project"}`)

	found, ok := lookupAgentSession("claude", agentQuery{Home: home, PID: 4242})
	if !ok || found.ID != uuid || found.Dir != "/tmp/project" || found.ConfigDir != "" {
		t.Fatalf("lookup = %+v, %v, want {%q /tmp/project } true", found, ok, uuid)
	}

	// The pid in the file must be the one the core saw.
	if _, ok := lookupAgentSession("claude", agentQuery{Home: home, PID: 4243}); ok {
		t.Fatal("lookup with a different pid returned a session")
	}

	// An empty sessionId is not a conversation.
	writeTestFile(t, filepath.Join(home, ".claude", "sessions", "4243.json"),
		`{"pid":4243,"sessionId":"","cwd":"/tmp/empty"}`)
	if _, ok := lookupAgentSession("claude", agentQuery{Home: home, PID: 4243}); ok {
		t.Fatal("lookup with an empty sessionId returned a session")
	}
}

// Claude rewrites its sessionId on /clear and /resume, and the poll picks the
// new id up for the same pid instead of keeping the first one (spec 82).
func TestClaudeLookupRefreshesChangedSessionID(t *testing.T) {
	home := t.TempDir()
	config := t.TempDir()
	const (
		pid   = 5150
		idOne = "0123abcd-1111-1111-1111-111111111111"
		idTwo = "0123abcd-2222-2222-2222-222222222222"
	)
	sessionFile := filepath.Join(config, "sessions", "5150.json")
	writeTestFile(t, sessionFile, `{"pid":5150,"sessionId":"`+idOne+`","cwd":"/tmp/one"}`)

	s := &session{rAgent: "claude", agentPID: pid}
	a, ok := adapterFor("claude")
	if !ok {
		t.Fatal("no claude adapter")
	}
	poll := func() {
		t.Helper()
		s.mu.Lock()
		due := s.agentLookupDueLocked(time.Now(), a)
		s.mu.Unlock()
		if !due {
			t.Fatal("lookup not due")
		}
		found, ok := lookupAgentSession("claude", agentQuery{
			Home: home, Env: []string{"CLAUDE_CONFIG_DIR=" + config}, PID: pid,
		})
		if !ok {
			t.Fatal("lookup found nothing")
		}
		s.mu.Lock()
		s.applyAgentFoundLocked("claude", pid, found)
		s.mu.Unlock()
	}

	poll()
	if s.agentSession != idOne || s.agentCwd != "/tmp/one" || s.agentConfigDir != config {
		t.Fatalf("first lookup = %+v", s)
	}

	// The same id is kept even when the directory moved.
	writeTestFile(t, sessionFile, `{"pid":5150,"sessionId":"`+idOne+`","cwd":"/tmp/moved"}`)
	s.agentLookupAt = time.Time{}
	poll()
	if s.agentSession != idOne || s.agentCwd != "/tmp/one" {
		t.Fatalf("same id was replaced: %+v", s)
	}

	// /clear rewrote the id: the next poll picks it up.
	writeTestFile(t, sessionFile, `{"pid":5150,"sessionId":"`+idTwo+`","cwd":"/tmp/two"}`)
	s.agentLookupAt = time.Time{}
	poll()
	if s.agentSession != idTwo || s.agentCwd != "/tmp/two" || s.agentConfigDir != config {
		t.Fatalf("refresh lookup = %+v", s)
	}

	// omp keeps its once-per-process lookup.
	omp, ok := adapterFor("omp")
	if !ok {
		t.Fatal("no omp adapter")
	}
	settled := &session{rAgent: "omp", agentPID: pid, agentSession: idOne}
	settled.mu.Lock()
	due := settled.agentLookupDueLocked(time.Now(), omp)
	settled.mu.Unlock()
	if due {
		t.Fatal("omp looked up again with a conversation")
	}
}

// claudeTranscriptExists reads the transcript a conversation keeps under its
// config folder's projects tree, following a projects symlink.
func TestClaudeTranscriptExists(t *testing.T) {
	home := t.TempDir()
	config := t.TempDir()
	const id = "0123abcd-0000-0000-0000-000000000000"

	// No projects dir, an empty folder and no home are all no transcript.
	if claudeTranscriptExists(config, home, nil, id) {
		t.Fatal("found a transcript in an empty config dir")
	}
	if claudeTranscriptExists("", "", nil, id) {
		t.Fatal("found a transcript with no folder at all")
	}
	if claudeTranscriptExists(filepath.Join(t.TempDir(), "missing"), home, nil, id) {
		t.Fatal("found a transcript in a missing folder")
	}

	writeClaudeTranscript(t, config, id)
	if !claudeTranscriptExists(config, home, nil, id) {
		t.Fatal("missed the transcript under the config dir")
	}

	// CLAUDE_CONFIG_DIR from env is used when configDir is empty.
	if !claudeTranscriptExists("", home, []string{"CLAUDE_CONFIG_DIR=" + config}, id) {
		t.Fatal("missed the transcript under CLAUDE_CONFIG_DIR")
	}

	// <home>/.claude is the default folder.
	writeClaudeTranscript(t, filepath.Join(home, ".claude"), id)
	if !claudeTranscriptExists("", home, nil, id) {
		t.Fatal("missed the transcript under <home>/.claude")
	}

	// projects/ is followed through a symlink.
	real := t.TempDir()
	writeClaudeTranscript(t, real, id)
	linked := t.TempDir()
	if err := os.Symlink(filepath.Join(real, "projects"), filepath.Join(linked, "projects")); err != nil {
		t.Fatal(err)
	}
	if !claudeTranscriptExists(linked, home, nil, id) {
		t.Fatal("did not follow a projects symlink")
	}
}

func TestClaudeAdapterConfigDirOverride(t *testing.T) {
	home := t.TempDir()
	config := t.TempDir()
	const uuid = "0123abcd-0000-0000-0000-000000000000"
	writeTestFile(t, filepath.Join(config, "sessions", "77.json"),
		`{"pid":77,"sessionId":"`+uuid+`","cwd":"/tmp/env"}`)
	// A file under Home/.claude must be ignored when the environment points
	// somewhere else.
	writeTestFile(t, filepath.Join(home, ".claude", "sessions", "77.json"),
		`{"pid":77,"sessionId":"deadbeef-0000-0000-0000-000000000000","cwd":"/tmp/home"}`)

	q := agentQuery{Home: home, PID: 77, Env: []string{"CLAUDE_CONFIG_DIR=" + config}}
	found, ok := lookupAgentSession("claude", q)
	if !ok || found.ID != uuid || found.Dir != "/tmp/env" || found.ConfigDir != config {
		t.Fatalf("lookup = %+v, %v, want {%q /tmp/env %q} true", found, ok, uuid, config)
	}
}

func TestClaudeAdapterProcEnvConfigDir(t *testing.T) {
	home := t.TempDir()
	profile := filepath.Join(t.TempDir(), "3-owner_example.com")
	const uuid = "0123abcd-0000-0000-0000-000000000000"
	writeTestFile(t, filepath.Join(profile, "sessions", "99.json"),
		`{"pid":99,"sessionId":"`+uuid+`","cwd":"/tmp/swap"}`)
	// A decoy under Home/.claude must be ignored: the agent process's own
	// CLAUDE_CONFIG_DIR wins, which is how a cswap pane is found.
	writeTestFile(t, filepath.Join(home, ".claude", "sessions", "99.json"),
		`{"pid":99,"sessionId":"deadbeef-0000-0000-0000-000000000000","cwd":"/tmp/home"}`)

	q := agentQuery{Home: home, PID: 99, ProcEnv: []string{"CLAUDE_CONFIG_DIR=" + profile}}
	found, ok := lookupAgentSession("claude", q)
	if !ok || found.ID != uuid || found.Dir != "/tmp/swap" || found.ConfigDir != profile {
		t.Fatalf("lookup = %+v, %v, want {%q /tmp/swap %q} true", found, ok, uuid, profile)
	}
}

func TestClaudeConfigDirPrecedence(t *testing.T) {
	home := t.TempDir()
	procDir := filepath.Join(t.TempDir(), "proc")
	envDir := filepath.Join(t.TempDir(), "env")
	const uuid = "0123abcd-0000-0000-0000-000000000000"
	writeTestFile(t, filepath.Join(procDir, "sessions", "1.json"),
		`{"pid":1,"sessionId":"`+uuid+`","cwd":"/p"}`)
	writeTestFile(t, filepath.Join(envDir, "sessions", "1.json"),
		`{"pid":1,"sessionId":"deadbeef-0000-0000-0000-000000000000","cwd":"/e"}`)

	// The process environment wins over the session environment.
	q := agentQuery{Home: home, PID: 1,
		ProcEnv: []string{"CLAUDE_CONFIG_DIR=" + procDir},
		Env:     []string{"CLAUDE_CONFIG_DIR=" + envDir}}
	found, ok := lookupAgentSession("claude", q)
	if !ok || found.ID != uuid || found.ConfigDir != procDir {
		t.Fatalf("proc env did not win: %+v, %v", found, ok)
	}

	// With only the session environment set, it is used.
	q = agentQuery{Home: home, PID: 1, Env: []string{"CLAUDE_CONFIG_DIR=" + envDir}}
	if found, ok := lookupAgentSession("claude", q); !ok || found.ConfigDir != envDir {
		t.Fatalf("session env not used: %+v, %v", found, ok)
	}

	// Neither set: <home>/.claude, and no explicit config dir.
	writeTestFile(t, filepath.Join(home, ".claude", "sessions", "1.json"),
		`{"pid":1,"sessionId":"`+uuid+`","cwd":"/h"}`)
	found, ok = lookupAgentSession("claude", agentQuery{Home: home, PID: 1})
	if !ok || found.ID != uuid || found.ConfigDir != "" {
		t.Fatalf("default config dir = %+v, %v, want ConfigDir \"\"", found, ok)
	}
}

func TestOmpAdapterLookup(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".omp", "agent", "sessions")
	const (
		idA = "0123abcd-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
		idB = "0123abcd-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
		idC = "0123abcd-cccc-cccc-cccc-cccccccccccc"
	)
	fileA := filepath.Join(root, "a", "100_"+idA+".jsonl")
	fileB := filepath.Join(root, "b", "200_"+idB+".jsonl")
	fileC := filepath.Join(root, "c", "300_"+idC+".jsonl")
	writeSession(t, fileA, idA, "/tmp/one")
	writeSession(t, fileB, idB, "/tmp/two")
	writeSession(t, fileC, idC, "/tmp/one")

	base := time.Now().Add(-time.Hour)
	chtimes(t, fileA, base)
	chtimes(t, fileB, base.Add(time.Minute))
	chtimes(t, fileC, base.Add(2*time.Minute))

	// The newest file whose header cwd matches the agent's directory wins.
	found, ok := lookupAgentSession("omp", agentQuery{Home: home, PID: 999999, Cwd: "/tmp/one"})
	if !ok || found.ID != idC || found.Dir != "/tmp/one" || found.ConfigDir != "" {
		t.Fatalf("lookup = %+v, %v, want {%q /tmp/one } true", found, ok, idC)
	}

	// Only the other directory matches here.
	found, ok = lookupAgentSession("omp", agentQuery{Home: home, PID: 999999, Cwd: "/tmp/two"})
	if !ok || found.ID != idB || found.Dir != "/tmp/two" {
		t.Fatalf("lookup = %+v, %v, want {%q /tmp/two } true", found, ok, idB)
	}

	// With no known directory nothing matches.
	if _, ok := lookupAgentSession("omp", agentQuery{Home: home, PID: 999999}); ok {
		t.Fatal("lookup with no cwd returned a session")
	}

	// A start time after every file leaves nothing fresh enough.
	if _, ok := lookupAgentSession("omp", agentQuery{
		Home: home, PID: 999999, Cwd: "/tmp/one", Started: base.Add(3 * time.Minute),
	}); ok {
		t.Fatal("lookup with a late start returned a session")
	}
}

func TestResumeLine(t *testing.T) {
	const uuid = "0123abcd-0000-0000-0000-000000000000"
	home := t.TempDir()
	// A valid id resumes only while its transcript exists.
	writeClaudeTranscript(t, filepath.Join(home, ".claude"), uuid)
	cases := []struct {
		label string
		id    string
		want  string
		ok    bool
	}{
		{"claude", uuid, "claude --resume " + uuid, true},
		{"claude", "x; rm -rf ~", "claude --continue", true},
		{"claude", "", "claude --continue", true},
		{"omp", "", "omp --continue", true},
		{"omp", uuid, "omp --resume " + uuid, true},
		{"cursor-agent", uuid, "", false},
	}
	for _, c := range cases {
		got, ok := resumeLine(c.label, c.id, "", home, nil)
		if got != c.want || ok != c.ok {
			t.Errorf("resumeLine(%q, %q) = (%q, %v), want (%q, %v)", c.label, c.id, got, ok, c.want, c.ok)
		}
	}
}

func TestResumeLineClaudeConfigDir(t *testing.T) {
	home := t.TempDir()
	const uuid = "0123abcd-0000-0000-0000-000000000000"

	// A claude-swap profile whose account email can be read.
	profile := filepath.Join(home, ".claude-swap-backup", "sessions", "3-owner_example.com")
	writeTestFile(t, filepath.Join(profile, ".claude.json"),
		`{"oauthAccount":{"emailAddress":"a@b.c"}}`)
	writeClaudeTranscript(t, profile, uuid)

	// A profile with no .claude.json, and one with a bad email.
	noEmail := filepath.Join(home, ".claude-swap-backup", "sessions", "4-owner_example.com")
	writeTestFile(t, filepath.Join(noEmail, "sessions", "keep"), "")
	writeClaudeTranscript(t, noEmail, uuid)
	badEmail := filepath.Join(home, ".claude-swap-backup", "sessions", "5-owner_example.com")
	writeTestFile(t, filepath.Join(badEmail, ".claude.json"),
		`{"oauthAccount":{"emailAddress":"not an email"}}`)
	writeClaudeTranscript(t, badEmail, uuid)

	// A non-cswap custom config dir that exists, and one with a quote.
	custom := t.TempDir()
	writeClaudeTranscript(t, custom, uuid)
	quoted := filepath.Join(t.TempDir(), "we'ird")
	writeTestFile(t, filepath.Join(quoted, "x"), "")
	writeClaudeTranscript(t, quoted, uuid)

	// The default folder for the built-in account.
	writeClaudeTranscript(t, filepath.Join(home, ".claude"), uuid)

	orig := cswapInstalled
	t.Cleanup(func() { cswapInstalled = orig })
	install := func(v bool) { cswapInstalled = func([]string, string) bool { return v } }

	cases := []struct {
		name      string
		id        string
		configDir string
		installed bool
		want      string
	}{
		{"no config dir", uuid, "", true, "claude --resume " + uuid},
		{"no config dir, no id", "", "", true, "claude --continue"},
		{"cswap profile", uuid, profile, true, "cswap run a@b.c -- --resume " + uuid},
		{"cswap profile, no id", "", profile, true, "cswap run a@b.c -- --continue"},
		{"cswap profile not installed", uuid, profile, false, "CLAUDE_CONFIG_DIR='" + profile + "' CLAUDE_SECURESTORAGE_CONFIG_DIR='" + profile + "' claude --resume " + uuid},
		{"profile without email", uuid, noEmail, true, "CLAUDE_CONFIG_DIR='" + noEmail + "' CLAUDE_SECURESTORAGE_CONFIG_DIR='" + noEmail + "' claude --resume " + uuid},
		{"profile with bad email", uuid, badEmail, true, "CLAUDE_CONFIG_DIR='" + badEmail + "' CLAUDE_SECURESTORAGE_CONFIG_DIR='" + badEmail + "' claude --resume " + uuid},
		{"custom config dir", uuid, custom, true, "CLAUDE_CONFIG_DIR='" + custom + "' CLAUDE_SECURESTORAGE_CONFIG_DIR='" + custom + "' claude --resume " + uuid},
		{"custom config dir, no id", "", custom, true, "CLAUDE_CONFIG_DIR='" + custom + "' CLAUDE_SECURESTORAGE_CONFIG_DIR='" + custom + "' claude --continue"},
		{"config dir with a quote", uuid, quoted, true, "claude --resume " + uuid},
		// A gone config dir has no transcript, so the account starts plain.
		{"config dir gone", uuid, filepath.Join(home, "gone"), true, "claude"},
	}
	for _, c := range cases {
		install(c.installed)
		got, ok := resumeLine("claude", c.id, c.configDir, home, nil)
		if !ok || got != c.want {
			t.Errorf("%s: resumeLine = (%q, %v), want (%q, true)", c.name, got, ok, c.want)
		}
	}

	// The omp resume line is unchanged even when a config dir is passed.
	cswapInstalled = func([]string, string) bool { return true }
	if got, ok := resumeLine("omp", uuid, profile, home, nil); !ok || got != "omp --resume "+uuid {
		t.Errorf("omp resumeLine = (%q, %v), want unchanged", got, ok)
	}
}

func TestCswapInstalled(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	// Nothing installed yet.
	if cswapInstalled(nil, home) {
		t.Fatal("cswapInstalled found cswap in an empty home")
	}
	// A non-executable file does not count.
	if err := os.WriteFile(filepath.Join(bin, "cswap"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if cswapInstalled(nil, home) {
		t.Fatal("cswapInstalled accepted a non-executable file")
	}
	// An executable in <home>/.local/bin counts.
	if err := os.Chmod(filepath.Join(bin, "cswap"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !cswapInstalled(nil, home) {
		t.Fatal("cswapInstalled missed <home>/.local/bin/cswap")
	}
	// An executable on the PATH counts too.
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "cswap"), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + other}
	if !cswapInstalled(env, t.TempDir()) {
		t.Fatal("cswapInstalled missed cswap on the PATH")
	}
}

func TestProcessEnv(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("processEnv is only available on macOS and Linux")
	}
	cmd := exec.Command("sleep", "5")
	cmd.Env = append(os.Environ(), "LANA_TEST_ENV=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}()
	// Right after Start the child may not have exec'd yet, and on Linux its
	// /proc/<pid>/environ is still the parent's; wait for the exec.
	var env []string
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if env = processEnv(cmd.Process.Pid); envValue(env, "LANA_TEST_ENV") == "1" {
			break
		}
	}
	if got := envValue(env, "LANA_TEST_ENV"); got != "1" {
		t.Fatalf("processEnv did not report LANA_TEST_ENV=1 (got %q)", got)
	}
}
