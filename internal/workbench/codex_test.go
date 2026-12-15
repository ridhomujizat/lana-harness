//go:build darwin || linux

package workbench

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/sqlitex"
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

// TestCodexAdapterRefreshChecksUnchangedRecord verifies the Codex adapter
// refreshes its conversation id while running (so /new or /resume updates the
// chat view) without rewriting an unchanged agent record on disk.
func TestCodexAdapterRefreshChecksUnchangedRecord(t *testing.T) {
	adapter, ok := adapterFor(AgentCodex)
	if !ok || !adapter.refresh {
		t.Fatalf("codex adapter = %+v, ok = %v; want refresh=true", adapter, ok)
	}
	lana := t.TempDir()
	first := agentFound{ID: codexTestID}
	recordCodexFound(lana, "pane1", first)
	rec1, ok := readAgentRecord(lana, "pane1")
	if !ok {
		t.Fatal("first record missing")
	}
	time.Sleep(2 * time.Millisecond)
	recordCodexFound(lana, "pane1", first)
	rec2, ok := readAgentRecord(lana, "pane1")
	if !ok || !rec2.At.Equal(rec1.At) {
		t.Fatalf("unchanged record rewritten: before=%v after=%v", rec1.At, rec2.At)
	}
	second := agentFound{ID: "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5c"}
	recordCodexFound(lana, "pane1", second)
	rec3, ok := readAgentRecord(lana, "pane1")
	if !ok || rec3.ConversationID != second.ID {
		t.Fatalf("updated record = %+v, want %q", rec3, second.ID)
	}
}

func openTestCodexSQLite(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sqlitex.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`PRAGMA journal_mode=WAL`); err != nil {
		t.Fatalf("wal %s: %v", path, err)
	}
	return db
}

func createTestCodexLogsDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db := openTestCodexSQLite(t, path)
	_, err := db.Exec(`
		CREATE TABLE logs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			ts INTEGER NOT NULL,
			ts_nanos INTEGER NOT NULL,
			level TEXT NOT NULL DEFAULT 'INFO',
			target TEXT NOT NULL,
			feedback_log_body TEXT,
			thread_id TEXT,
			process_uuid TEXT
		)
	`)
	if err != nil {
		t.Fatalf("create logs table: %v", err)
	}
	return db
}

func createTestCodexStateDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db := openTestCodexSQLite(t, path)
	_, err := db.Exec(`
		CREATE TABLE threads (
			id TEXT PRIMARY KEY,
			rollout_path TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			created_at_ms INTEGER,
			updated_at INTEGER NOT NULL,
			cwd TEXT NOT NULL,
			archived INTEGER NOT NULL DEFAULT 0
		)
	`)
	if err != nil {
		t.Fatalf("create threads table: %v", err)
	}
	return db
}

func TestCodexHomeForQuery(t *testing.T) {
	owner := t.TempDir()
	named := t.TempDir()
	procNamed := t.TempDir()

	// Open SQLite file under owner home resolves to built-in account (configDir "").
	home, cfg := codexHomeForQuery(
		agentQuery{},
		[]string{"/tmp/other.sqlite", filepath.Join(owner, "state_5.sqlite-wal")},
		owner,
	)
	if !sameDir(home, owner) || cfg != "" {
		t.Fatalf("owner sqlite = %q, %q; want %q, \"\"", home, cfg, owner)
	}

	// Open SQLite file under a named account wins over ProcEnv and sets configDir.
	home, cfg = codexHomeForQuery(
		agentQuery{ProcEnv: []string{"CODEX_HOME=" + procNamed}},
		[]string{filepath.Join(named, "logs_2.sqlite")},
		owner,
	)
	if !sameDir(home, named) || !sameDir(cfg, named) {
		t.Fatalf("named sqlite = %q, %q; want %q, %q", home, cfg, named, named)
	}

	// Without open SQLite files, ProcEnv wins over session Env, which wins over owner.
	home, cfg = codexHomeForQuery(
		agentQuery{
			ProcEnv: []string{"CODEX_HOME=" + procNamed},
			Env:     []string{"CODEX_HOME=" + named},
		},
		[]string{"/tmp/unrelated.sqlite"},
		owner,
	)
	if !sameDir(home, procNamed) || !sameDir(cfg, procNamed) {
		t.Fatalf("proc env = %q, %q; want %q", home, cfg, procNamed)
	}

	home, cfg = codexHomeForQuery(agentQuery{Env: []string{"CODEX_HOME=" + named}}, nil, owner)
	if !sameDir(home, named) || !sameDir(cfg, named) {
		t.Fatalf("session env = %q, %q; want %q", home, cfg, named)
	}

	home, cfg = codexHomeForQuery(agentQuery{}, nil, owner)
	if !sameDir(home, owner) || cfg != "" {
		t.Fatalf("fallback owner = %q, %q; want %q, \"\"", home, cfg, owner)
	}
}

func TestCodexLatestSQLite(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{
		"state_4.sqlite",
		"state_5.sqlite",
		"state_10.sqlite",
		"state_10.sqlite-wal",
		"state_10.sqlite-shm",
		"state_backup.sqlite",
		"logs_2.sqlite",
	} {
		writeTestFile(t, filepath.Join(dir, name), "")
	}
	if got := codexLatestSQLite(dir, "state_"); got != filepath.Join(dir, "state_10.sqlite") {
		t.Fatalf("state latest = %q, want state_10.sqlite", got)
	}
	if got := codexLatestSQLite(dir, "logs_"); got != filepath.Join(dir, "logs_2.sqlite") {
		t.Fatalf("logs latest = %q, want logs_2.sqlite", got)
	}
	if got := codexLatestSQLite(dir, "missing_"); got != "" {
		t.Fatalf("missing latest = %q, want empty", got)
	}
}

func TestCodexThreadFromLogsDaemon(t *testing.T) {
	home := t.TempDir()
	cwd := t.TempDir()
	otherCwd := t.TempDir()

	logsDB := createTestCodexLogsDB(t, filepath.Join(home, "logs_2.sqlite"))
	stateDB := createTestCodexStateDB(t, filepath.Join(home, "state_5.sqlite"))

	const (
		staleID = "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a00"
		idA     = "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a01"
		idB     = "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a02"
		idNewA  = "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a03"
		titleID = "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a04"
		otherID = "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a05"
	)

	insertLog := func(ts, nanos int64, target, body string, threadID any, procUUID string) {
		t.Helper()
		_, err := logsDB.Exec(
			`INSERT INTO logs (ts, ts_nanos, target, feedback_log_body, thread_id, process_uuid)
			 VALUES (?, ?, ?, ?, ?, ?)`,
			ts, nanos, target, body, threadID, procUUID,
		)
		if err != nil {
			t.Fatalf("insert log: %v", err)
		}
	}

	// Stale recycled-PID run from 2 hours earlier (must be ignored by minTime).
	insertLog(1797200000, 100_000_000, "rmcp::handler::server", "serve_inner: client initialized", nil, "pid:1001:old")
	insertLog(1797200000, 140_000_000, "codex_core::shell_snapshot", `rpc.method="thread/start"`, staleID, "pid:9999:daemon")

	// Two daemon-mode TUI PIDs starting in the same cwd within 1 second.
	insertLog(1797294948, 831_000_000, "rmcp::handler::server", "serve_inner: client initialized", nil, "pid:1001:aaa")
	insertLog(1797294948, 882_000_000, "codex_core::shell_snapshot", `app_server.request{rpc.method="thread/start"}`, idA, "pid:9999:daemon")
	// Internal title-gen sub-thread (no rpc.method="thread/*") must be ignored.
	insertLog(1797294948, 840_000_000, "codex_core::session::handlers", `otel.name="op.dispatch.turn_input"`, titleID, "pid:9999:daemon")

	insertLog(1797294949, 600_000_000, "rmcp::handler::server", "serve_inner: client initialized", nil, "pid:2002:bbb")
	insertLog(1797294949, 625_000_000, "codex_core::shell_snapshot", `app_server.request{rpc.method="thread/start"}`, idB, "pid:9999:daemon")

	// A third PID whose only nearby thread in logs belongs to another cwd.
	insertLog(1797294960, 100_000_000, "rmcp::handler::server", "serve_inner: client initialized", nil, "pid:3003:ccc")
	insertLog(1797294960, 120_000_000, "codex_core::shell_snapshot", `app_server.request{rpc.method="thread/start"}`, otherID, "pid:9999:daemon")
	if _, err := stateDB.Exec(
		`INSERT INTO threads (id, created_at, created_at_ms, updated_at, cwd, archived) VALUES (?, ?, ?, ?, ?, 0)`,
		otherID, 1797294960, 1797294960110, 1797294960, otherCwd,
	); err != nil {
		t.Fatalf("insert state thread: %v", err)
	}

	minTime := time.Unix(1797294940, 0)
	if got, _ := codexThreadFromLogs(home, 1001, minTime, cwd); got != idA {
		t.Fatalf("pid 1001 = %q, want %q", got, idA)
	}
	if got, _ := codexThreadFromLogs(home, 2002, minTime, cwd); got != idB {
		t.Fatalf("pid 2002 = %q, want %q", got, idB)
	}
	if got, _ := codexThreadFromLogs(home, 3003, minTime, cwd); got != "" {
		t.Fatalf("pid 3003 cross-cwd = %q, want empty", got)
	}
	// Recycled PID with minTime after the stale entry and no newer logs returns empty.
	if got, _ := codexThreadFromLogs(home, 1001, time.Unix(1797295000, 0), cwd); got != "" {
		t.Fatalf("pid 1001 after minTime = %q, want empty", got)
	}

	// After /new or /resume in pid 1001, the newer handshake wins.
	insertLog(1797295100, 200_000_000, "rmcp::handler::server", "serve_inner: client initialized", nil, "pid:1001:aaa")
	insertLog(1797295100, 240_000_000, "codex_core::shell_snapshot", `app_server.request{rpc.method="thread/resume"}`, idNewA, "pid:9999:daemon")
	if got, _ := codexThreadFromLogs(home, 1001, minTime, cwd); got != idNewA {
		t.Fatalf("pid 1001 after /resume = %q, want %q", got, idNewA)
	}
}

func TestCodexResumeArgID(t *testing.T) {
	cases := []struct {
		argv     []string
		wantID   string
		wantLast bool
	}{
		{[]string{"codex", "resume", codexTestID}, codexTestID, false},
		{[]string{"codex", "resume", "--model", "gpt-5", codexTestID}, codexTestID, false},
		{[]string{"codex", "--profile", "work", "resume", "--full-auto", codexTestID}, codexTestID, false},
		{[]string{"codex", "resume", "--", codexTestID}, codexTestID, false},
		{[]string{"codex", "resume", "--last"}, "", true},
		{[]string{"codex", "resume", "-m", "gpt-5", "--last"}, "", true},
		{[]string{"codex", "resume", "not-a-uuid"}, "", false},
		{[]string{"codex"}, "", false},
	}
	for _, c := range cases {
		if got := codexResumeArgID(c.argv); got != c.wantID {
			t.Errorf("codexResumeArgID(%v) = %q, want %q", c.argv, got, c.wantID)
		}
		if got := codexHasResumeLastArg(c.argv); got != c.wantLast {
			t.Errorf("codexHasResumeLastArg(%v) = %v, want %v", c.argv, got, c.wantLast)
		}
	}
}

func TestCodexThreadFromState(t *testing.T) {
	home := t.TempDir()
	realCwd := t.TempDir()
	symlinkDir := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(realCwd, symlinkDir); err != nil {
		t.Fatal(err)
	}
	otherCwd := t.TempDir()

	db := createTestCodexStateDB(t, filepath.Join(home, "state_5.sqlite"))
	const (
		idOlder    = "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4b01"
		idNewer    = "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4b02"
		idArchived = "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4b03"
		idOther    = "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4b04"
	)
	insertThread := func(id string, createdSec, createdMs, updatedSec int64, cwd string, archived int) {
		t.Helper()
		_, err := db.Exec(
			`INSERT INTO threads (id, created_at, created_at_ms, updated_at, cwd, archived)
			 VALUES (?, ?, ?, ?, ?, ?)`,
			id, createdSec, createdMs, updatedSec, cwd, archived,
		)
		if err != nil {
			t.Fatalf("insert thread: %v", err)
		}
	}

	insertThread(idOlder, 1797291668, 1797291668735, 1797293075, realCwd, 0)
	insertThread(idNewer, 1797294948, 1797294948774, 1797294961, realCwd, 0)
	insertThread(idArchived, 1797294948, 1797294948800, 1797295000, realCwd, 1)
	insertThread(idOther, 1797294948, 1797294948805, 1797295010, otherCwd, 0)

	// Matches closest non-archived thread via symlink cwd.
	if got := codexThreadFromState(home, symlinkDir, time.Unix(1797294948, 831_000_000), false); got != idNewer {
		t.Fatalf("state match newer = %q, want %q", got, idNewer)
	}
	if got := codexThreadFromState(home, symlinkDir, time.Unix(1797291668, 777_000_000), false); got != idOlder {
		t.Fatalf("state match older = %q, want %q", got, idOlder)
	}
	// Brand-new refTime far from any created_at must not misattribute old threads.
	if got := codexThreadFromState(home, symlinkDir, time.Unix(1797300000, 0), false); got != "" {
		t.Fatalf("state far refTime = %q, want empty", got)
	}
	// resumeLast picks the most recently updated non-archived thread in cwd.
	if got := codexThreadFromState(home, symlinkDir, time.Unix(1797300000, 0), true); got != idNewer {
		t.Fatalf("state resumeLast = %q, want %q", got, idNewer)
	}
}

func TestCodexLookupDaemonEndToEnd(t *testing.T) {
	owner := t.TempDir()
	named := t.TempDir()
	lana := t.TempDir()
	cwd := t.TempDir()
	t.Setenv("CODEX_HOME", owner)

	// Open a real SQLite file under the named CODEX_HOME so openFiles(os.Getpid())
	// sees it (mirroring a Codex v0.177.4 TUI without thread-writer-locks).
	logsPath := filepath.Join(named, "logs_2.sqlite")
	logsDB := createTestCodexLogsDB(t, logsPath)
	now := time.Now()
	pid := os.Getpid()
	if _, err := logsDB.Exec(
		`INSERT INTO logs (ts, ts_nanos, target, feedback_log_body, thread_id, process_uuid)
		 VALUES (?, ?, 'rmcp::handler::server', 'serve_inner: client initialized', NULL, ?)`,
		now.Unix(), int64(now.Nanosecond()), "pid:"+strings.TrimSpace(strconv.Itoa(pid))+":test-uuid",
	); err != nil {
		t.Fatal(err)
	}
	later := now.Add(40 * time.Millisecond)
	if _, err := logsDB.Exec(
		`INSERT INTO logs (ts, ts_nanos, target, feedback_log_body, thread_id, process_uuid)
		 VALUES (?, ?, 'codex_core::shell_snapshot', 'app_server.request{rpc.method="thread/start"}', ?, 'pid:999999:daemon')`,
		later.Unix(), int64(later.Nanosecond()), codexTestID,
	); err != nil {
		t.Fatal(err)
	}

	// Keep a file descriptor on logs_2.sqlite open so openFiles(pid) sees named.
	f, err := os.Open(logsPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()

	query := agentQuery{
		PID:       pid,
		Cwd:       cwd,
		Started:   now.Add(-time.Second),
		LanaHome:  lana,
		SessionID: "pane-daemon",
	}
	found, ok := codexLookup(query)
	if !ok || found.ID != codexTestID || !sameDir(found.ConfigDir, named) {
		t.Fatalf("daemon codexLookup = %+v, %v; want ID=%q ConfigDir=%q", found, ok, codexTestID, named)
	}
	rec, ok := readAgentRecord(lana, "pane-daemon")
	if !ok || rec.Agent != AgentCodex || rec.ConversationID != codexTestID || !sameDir(rec.Home, named) {
		t.Fatalf("record = %+v, %v", rec, ok)
	}
}

func TestCodexLookupDaemonSimultaneousRestore(t *testing.T) {
	home := t.TempDir()
	cwd := t.TempDir()
	logsDB := createTestCodexLogsDB(t, filepath.Join(home, "logs_2.sqlite"))
	stateDB := createTestCodexStateDB(t, filepath.Join(home, "state_5.sqlite"))

	const (
		idLast    = "01a27720-81a3-7de2-b417-fa1eb38bd337"
		idResumeA = "01a2759f-472c-76c1-b9fc-14dc04405679"
		idResumeB = "01a27585-e29c-7b10-9cce-8f64afac133d"
		idAfter   = "01a27999-81a3-7de2-b417-fa1eb38bd999"
	)

	insertLog := func(ts, nanos int64, target, body string, threadID any, procUUID string) {
		t.Helper()
		_, err := logsDB.Exec(
			`INSERT INTO logs (ts, ts_nanos, target, feedback_log_body, thread_id, process_uuid)
			 VALUES (?, ?, ?, ?, ?, ?)`,
			ts, nanos, target, body, threadID, procUUID,
		)
		if err != nil {
			t.Fatalf("insert log: %v", err)
		}
	}

	if _, err := stateDB.Exec(
		`INSERT INTO threads (id, created_at, created_at_ms, updated_at, cwd, archived)
		 VALUES (?, 1797294948, 1797294948774, 1797294961, ?, 0),
		        (?, 1797269702, 1797269702446, 1797269752, ?, 0),
		        (?, 1797268038, 1797268038378, 1797268045, ?, 0)`,
		idLast, cwd, idResumeA, cwd, idResumeB, cwd,
	); err != nil {
		t.Fatal(err)
	}

	// Reproduces 4 panes restoring within 20ms in the same cwd:
	// - pid 66150 (resume --last, conn 33 -> idLast)
	// - pid 66152 (resume idResumeB, conn 34 -> idResumeB)
	// - pid 66151 (resume idResumeA, conn 32 -> idResumeA; note conn 33's
	//   shell_snapshot lands closer to pid 66151's rmcp than conn 32's own!)
	// - pid 66149 (resume --last, attaches to already-loaded idLast, no rmcp)
	insertLog(1797296145, 168_957_000, "rmcp::service", `app_server.request{rpc.method="thread/resume" app_server.connection_id=34 }:start_server_task{server_name=codex_tui}:serve_inner: Service initialized as client`, nil, "pid:69468:daemon")
	insertLog(1797296145, 168_964_000, "rmcp::service", `app_server.request{rpc.method="thread/resume" app_server.connection_id=33 }:start_server_task{server_name=codex_tui}:serve_inner: Service initialized as client`, nil, "pid:69468:daemon")
	insertLog(1797296145, 168_986_000, "rmcp::handler::server", "serve_inner: client initialized", nil, "pid:66150:tui")
	insertLog(1797296145, 169_010_000, "rmcp::handler::server", "serve_inner: client initialized", nil, "pid:66152:tui")
	insertLog(1797296145, 181_563_000, "rmcp::handler::server", "serve_inner: client initialized", nil, "pid:66151:tui")
	insertLog(1797296145, 181_694_000, "rmcp::service", `app_server.request{rpc.method="thread/resume" app_server.connection_id=32 }:start_server_task{server_name=codex_tui}:serve_inner: Service initialized as client`, nil, "pid:69468:daemon")
	insertLog(1797296145, 205_381_000, "codex_core::shell_snapshot", `app_server.request{rpc.method="thread/resume" app_server.connection_id=33 }`, idLast, "pid:69468:daemon")
	insertLog(1797296145, 206_137_000, "codex_core::shell_snapshot", `app_server.request{rpc.method="thread/resume" app_server.connection_id=34 }`, idResumeB, "pid:69468:daemon")
	insertLog(1797296145, 207_254_000, "codex_tui::app::startup", "tui startup initial frame scheduled", nil, "pid:66149:tui")
	insertLog(1797296145, 226_297_000, "codex_core::shell_snapshot", `app_server.request{rpc.method="thread/resume" app_server.connection_id=32 }`, idResumeA, "pid:69468:daemon")

	start := time.Unix(1797296144, 800_000_000)

	// Two-hop connection_id resolves pid 66151 even without resume arg.
	if got := codexLookupDaemon(home, 66151, cwd, []string{"codex"}, start, start); got != idResumeA {
		t.Fatalf("two-hop conn_id pid 66151 = %q, want %q", got, idResumeA)
	}
	// Explicit resume <uuid> wins at startup.
	if got := codexLookupDaemon(home, 66151, cwd, []string{"codex", "resume", idResumeA}, start, start); got != idResumeA {
		t.Fatalf("resume arg pid 66151 = %q, want %q", got, idResumeA)
	}
	if got := codexLookupDaemon(home, 66152, cwd, []string{"codex", "resume", idResumeB}, start, start); got != idResumeB {
		t.Fatalf("resume arg pid 66152 = %q, want %q", got, idResumeB)
	}
	// resume --last with rmcp resolves idLast.
	if got := codexLookupDaemon(home, 66150, cwd, []string{"codex", "resume", "--last"}, start, start); got != idLast {
		t.Fatalf("resume --last pid 66150 = %q, want %q", got, idLast)
	}
	// resume --last attaching to an already-loaded thread (no rmcp) does not
	// steal sibling shell_snapshot idResumeB and falls back to state_5.sqlite.
	if got := codexLookupDaemon(home, 66149, cwd, []string{"codex", "resume", "--last"}, start, start); got != idLast {
		t.Fatalf("resume --last already-loaded pid 66149 = %q, want %q", got, idLast)
	}

	// Post-startup /new (>5s after start) overrides the initial resume <uuid>.
	insertLog(1797296200, 100_000_000, "rmcp::handler::server", "serve_inner: client initialized", nil, "pid:66151:tui")
	insertLog(1797296200, 100_100_000, "rmcp::service", `app_server.request{rpc.method="thread/start" app_server.connection_id=32 }:start_server_task{server_name=codex_tui}:serve_inner: Service initialized as client`, nil, "pid:69468:daemon")
	insertLog(1797296200, 150_000_000, "codex_core::shell_snapshot", `app_server.request{rpc.method="thread/start" app_server.connection_id=32 }`, idAfter, "pid:69468:daemon")
	if got := codexLookupDaemon(home, 66151, cwd, []string{"codex", "resume", idResumeA}, start, start); got != idAfter {
		t.Fatalf("post-startup /new pid 66151 = %q, want %q", got, idAfter)
	}
}
