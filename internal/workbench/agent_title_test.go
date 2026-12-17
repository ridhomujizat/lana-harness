//go:build darwin || linux

package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/sqlitex"
)

const (
	agentTitleCodexID    = "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a00"
	agentTitleCodexIDTwo = "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a01"
	agentTitleAgyID      = "7f3c2a10-1b2c-4d5e-8f90-a1b2c3d4e5f6"
	agentTitleAgyIDTwo   = "8a4d3b21-2c3d-4e5f-9a0b-b1c2d3e4f5a6"
	agentTitleClaudeID   = "0123abcd-0000-0000-0000-000000000000"
)

// createTestAgyTitleDB writes an agy conversation_summaries table with the given
// id -> title rows.
func createTestAgyTitleDB(t *testing.T, path string, titles map[string]string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sqlitex.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS conversation_summaries (
		conversation_id TEXT PRIMARY KEY,
		title TEXT
	)`); err != nil {
		_ = db.Close()
		t.Fatalf("create conversation_summaries: %v", err)
	}
	for id, title := range titles {
		if _, err := db.Exec(
			`INSERT OR REPLACE INTO conversation_summaries (conversation_id, title) VALUES (?, ?)`,
			id, title,
		); err != nil {
			_ = db.Close()
			t.Fatalf("insert %s: %v", id, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close %s: %v", path, err)
	}
}

func TestAgentConversationTitleCodex(t *testing.T) {
	owner := t.TempDir()
	named := t.TempDir()
	home := t.TempDir()
	t.Setenv("CODEX_HOME", owner)

	long := strings.Repeat("é", 205)
	index := filepath.Join(owner, "session_index.jsonl")
	writeTestFile(t, index, strings.Join([]string{
		`{"id":"` + agentTitleCodexID + `","thread_name":"first name"}`,
		`not json`,
		`{"id":"` + agentTitleCodexID + `","thread_name":"  last name  "}`,
		`{"id":"","thread_name":"nameless"}`,
		`{"id":"` + agentTitleCodexIDTwo + `","thread_name":"` + long + `"}`,
	}, "\n")+"\n")

	if got := agentConversationTitle(AgentCodex, agentTitleCodexID, "", home, nil); got != "last name" {
		t.Fatalf("last thread_name = %q, want %q", got, "last name")
	}
	if got := agentConversationTitle(AgentCodex, agentTitleCodexIDTwo, "", home, nil); got != strings.Repeat("é", 200) {
		t.Fatalf("long title = %d runes, want 200", len([]rune(got)))
	}
	if got := agentConversationTitle(AgentCodex, "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4aff", "", home, nil); got != "" {
		t.Fatalf("unknown id = %q, want empty", got)
	}
	if got := agentConversationTitle(AgentCodex, "bad id;", "", home, nil); got != "" {
		t.Fatalf("invalid id = %q, want empty", got)
	}
	if got := agentConversationTitle(AgentCodex, "", "", home, nil); got != "" {
		t.Fatalf("empty id = %q, want empty", got)
	}
	if got := agentConversationTitle("claude", agentTitleCodexID, "", home, nil); got != "" {
		t.Fatalf("claude title = %q, want empty", got)
	}

	// A named account's CODEX_HOME wins over the owner's.
	writeTestFile(t, filepath.Join(named, "session_index.jsonl"),
		`{"id":"`+agentTitleCodexID+`","thread_name":"named name"}`+"\n")
	if got := agentConversationTitle(AgentCodex, agentTitleCodexID, named, home, nil); got != "named name" {
		t.Fatalf("named title = %q, want %q", got, "named name")
	}
	if got := agentConversationTitle(AgentCodex, agentTitleCodexID, "", home, nil); got != "last name" {
		t.Fatalf("owner title = %q, want %q", got, "last name")
	}
	if got := agentConversationTitle(AgentCodex, agentTitleCodexID, t.TempDir(), home, nil); got != "" {
		t.Fatalf("named missing index = %q, want empty", got)
	}

	// A changed file is re-read once its mtime changes.
	writeTestFile(t, index, `{"id":"`+agentTitleCodexID+`","thread_name":"renamed"}`+"\n")
	chtimes(t, index, time.Now().Add(time.Second))
	if got := agentConversationTitle(AgentCodex, agentTitleCodexID, "", home, nil); got != "renamed" {
		t.Fatalf("changed index = %q, want %q", got, "renamed")
	}
}

func TestAgentConversationTitleAgy(t *testing.T) {
	owner := t.TempDir()
	named := t.TempDir()
	dbRel := filepath.Join(".gemini", "antigravity-cli", "conversation_summaries.db")
	ownerDB := filepath.Join(owner, dbRel)
	namedDB := filepath.Join(named, dbRel)
	long := strings.Repeat("é", 205)

	createTestAgyTitleDB(t, ownerDB, map[string]string{
		agentTitleAgyID:    "  agy title  ",
		agentTitleAgyIDTwo: long,
	})
	if got := agentConversationTitle(AgentAgy, agentTitleAgyID, "", owner, nil); got != "agy title" {
		t.Fatalf("agy title = %q, want %q", got, "agy title")
	}
	if got := agentConversationTitle(AgentAgy, agentTitleAgyIDTwo, "", owner, nil); got != strings.Repeat("é", 200) {
		t.Fatalf("long agy title = %d runes, want 200", len([]rune(got)))
	}
	if got := agentConversationTitle(AgentAgy, "missing-id-12345", "", owner, nil); got != "" {
		t.Fatalf("unknown agy id = %q, want empty", got)
	}
	if got := agentConversationTitle(AgentAgy, "bad id;", "", owner, nil); got != "" {
		t.Fatalf("invalid agy id = %q, want empty", got)
	}
	if got := agentConversationTitle(AgentAgy, agentTitleAgyID, "", t.TempDir(), nil); got != "" {
		t.Fatalf("missing agy db = %q, want empty", got)
	}

	// A named account HOME wins over the owner's home.
	createTestAgyTitleDB(t, namedDB, map[string]string{agentTitleAgyID: "named agy title"})
	if got := agentConversationTitle(AgentAgy, agentTitleAgyID, named, owner, nil); got != "named agy title" {
		t.Fatalf("named agy title = %q, want %q", got, "named agy title")
	}
	if got := agentConversationTitle(AgentAgy, agentTitleAgyID, "", owner, nil); got != "agy title" {
		t.Fatalf("owner agy title = %q, want %q", got, "agy title")
	}
	if got := agentConversationTitle(AgentAgy, agentTitleAgyID, t.TempDir(), owner, nil); got != "" {
		t.Fatalf("named missing agy db = %q, want empty", got)
	}

	// An updated database is re-read once its mtime changes.
	createTestAgyTitleDB(t, namedDB, map[string]string{agentTitleAgyID: "renamed agy title"})
	chtimes(t, namedDB, time.Now().Add(time.Second))
	if got := agentConversationTitle(AgentAgy, agentTitleAgyID, named, owner, nil); got != "renamed agy title" {
		t.Fatalf("updated agy title = %q, want %q", got, "renamed agy title")
	}
}

func TestAgyLookupOpenFilesFallback(t *testing.T) {
	owner := t.TempDir()
	account := t.TempDir()
	otherAccount := t.TempDir()
	started := time.Now()
	brain := func(id string, sub ...string) string {
		return filepath.Join(append([]string{owner, ".gemini", "antigravity-cli", "brain", id}, sub...)...)
	}
	stubOpenPaths := func(t *testing.T, paths []string) *bool {
		t.Helper()
		called := false
		old := openPaths
		t.Cleanup(func() { openPaths = old })
		openPaths = func(pid int, dirs bool) []string {
			called = true
			if !dirs {
				t.Error("agy fallback called openPaths with dirs=false")
			}
			if pid != 4242 {
				return nil
			}
			return paths
		}
		return &called
	}
	writeRec := func(t *testing.T, lana string, rec AgentRecord) {
		t.Helper()
		if err := WriteAgentRecord(lana, "pane", rec); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("stale record with matching brain id keeps record home", func(t *testing.T) {
		lana := t.TempDir()
		writeRec(t, lana, AgentRecord{
			Agent: AgentAgy, ConversationID: agentTitleAgyID, Home: account,
			At: started.Add(-time.Second),
		})
		stubOpenPaths(t, []string{
			"/unrelated",
			brain(agentTitleAgyID, "some", "file.json"),
		})
		q := agentQuery{
			Home: owner, PID: 4242, SessionID: "pane", LanaHome: lana,
			Started: started, ProcEnv: []string{"HOME=" + otherAccount},
		}
		found, ok := agyLookup(q)
		if !ok || found.ID != agentTitleAgyID || !sameDir(found.ConfigDir, account) {
			t.Fatalf("lookup = %+v, %v; want ID=%q ConfigDir=%q", found, ok, agentTitleAgyID, account)
		}
	})

	t.Run("stale record with another id uses process HOME", func(t *testing.T) {
		lana := t.TempDir()
		writeRec(t, lana, AgentRecord{
			Agent: AgentAgy, ConversationID: agentTitleAgyIDTwo, Home: account,
			At: started.Add(-time.Second),
		})
		stubOpenPaths(t, []string{brain(agentTitleAgyID, "x")})
		q := agentQuery{
			Home: owner, PID: 4242, SessionID: "pane", LanaHome: lana,
			Started: started, ProcEnv: []string{"HOME=" + otherAccount},
		}
		found, ok := agyLookup(q)
		if !ok || found.ID != agentTitleAgyID || !sameDir(found.ConfigDir, otherAccount) {
			t.Fatalf("lookup = %+v, %v; want ID=%q ConfigDir=%q", found, ok, agentTitleAgyID, otherAccount)
		}
		// A process HOME that is the owner's home, not absolute, or absent is
		// the built-in account.
		for _, env := range [][]string{
			{"HOME=" + owner},
			{"HOME=relative/home"},
			nil,
		} {
			q.ProcEnv = env
			if got, ok := agyLookup(q); !ok || got.ID != agentTitleAgyID || got.ConfigDir != "" {
				t.Fatalf("env %v = %+v, %v; want ConfigDir \"\"", env, got, ok)
			}
		}
	})

	t.Run("no record with brain path and process HOME", func(t *testing.T) {
		lana := t.TempDir()
		stubOpenPaths(t, []string{brain(agentTitleAgyIDTwo, "sub", "f")})
		q := agentQuery{
			Home: owner, PID: 4242, SessionID: "pane", LanaHome: lana,
			Started: started, ProcEnv: []string{"HOME=" + account},
		}
		found, ok := agyLookup(q)
		if !ok || found.ID != agentTitleAgyIDTwo || !sameDir(found.ConfigDir, account) {
			t.Fatalf("lookup = %+v, %v; want ID=%q ConfigDir=%q", found, ok, agentTitleAgyIDTwo, account)
		}
	})

	t.Run("another agent record falls back to open files", func(t *testing.T) {
		lana := t.TempDir()
		writeRec(t, lana, AgentRecord{
			Agent: AgentCodex, ConversationID: agentTitleAgyIDTwo, Home: account,
			At: time.Now(),
		})
		stubOpenPaths(t, []string{brain(agentTitleAgyID, "f")})
		q := agentQuery{
			Home: owner, PID: 4242, SessionID: "pane", LanaHome: lana,
			Started: started, ProcEnv: []string{"HOME=" + account},
		}
		found, ok := agyLookup(q)
		if !ok || found.ID != agentTitleAgyID || !sameDir(found.ConfigDir, account) {
			t.Fatalf("lookup = %+v, %v; want ID=%q ConfigDir=%q", found, ok, agentTitleAgyID, account)
		}
	})

	t.Run("two distinct ids open is not found", func(t *testing.T) {
		lana := t.TempDir()
		stubOpenPaths(t, []string{
			brain(agentTitleAgyID, "a"),
			brain(agentTitleAgyIDTwo, "b"),
		})
		q := agentQuery{
			Home: owner, PID: 4242, SessionID: "pane", LanaHome: lana,
			Started: started,
		}
		if found, ok := agyLookup(q); ok || found.ID != "" {
			t.Fatalf("lookup = %+v, %v; want not found", found, ok)
		}
	})

	t.Run("same id on several open files is found", func(t *testing.T) {
		lana := t.TempDir()
		stubOpenPaths(t, []string{
			brain(agentTitleAgyID, "a"),
			brain(agentTitleAgyID, "b"),
		})
		q := agentQuery{
			Home: owner, PID: 4242, SessionID: "pane", LanaHome: lana,
			Started: started,
		}
		found, ok := agyLookup(q)
		if !ok || found.ID != agentTitleAgyID {
			t.Fatalf("lookup = %+v, %v; want ID=%q", found, ok, agentTitleAgyID)
		}
	})

	t.Run("only brain directories open is found", func(t *testing.T) {
		lana := t.TempDir()
		stubOpenPaths(t, []string{
			brain(agentTitleAgyID),
			brain(agentTitleAgyID, "scratch"),
		})
		q := agentQuery{
			Home: owner, PID: 4242, SessionID: "pane", LanaHome: lana,
			Started: started,
		}
		found, ok := agyLookup(q)
		if !ok || found.ID != agentTitleAgyID {
			t.Fatalf("lookup = %+v, %v; want ID=%q", found, ok, agentTitleAgyID)
		}
	})

	t.Run("fresh record still wins without reading open files", func(t *testing.T) {
		lana := t.TempDir()
		writeRec(t, lana, AgentRecord{
			Agent: AgentAgy, ConversationID: agentTitleAgyIDTwo, Home: account,
			At: time.Now(),
		})
		called := stubOpenPaths(t, []string{brain(agentTitleAgyID, "f")})
		q := agentQuery{
			Home: owner, PID: 4242, SessionID: "pane", LanaHome: lana,
			Started: started, ProcEnv: []string{"HOME=" + otherAccount},
		}
		found, ok := agyLookup(q)
		if !ok || found.ID != agentTitleAgyIDTwo || !sameDir(found.ConfigDir, account) {
			t.Fatalf("lookup = %+v, %v; want ID=%q ConfigDir=%q", found, ok, agentTitleAgyIDTwo, account)
		}
		if *called {
			t.Fatal("openPaths was called for a fresh record")
		}
	})
}

func TestAgyBrainID(t *testing.T) {
	cases := []struct {
		path, want string
	}{
		{"/home/u/.gemini/antigravity-cli/brain/" + agentTitleAgyID, agentTitleAgyID},
		{"/home/u/.gemini/antigravity-cli/brain/" + agentTitleAgyID + "/sub/file", agentTitleAgyID},
		{"/home/u/.gemini/antigravity-cli/brain/bad.id/file", ""},
		{"/home/u/.gemini/other/brain/" + agentTitleAgyID, ""},
		{"/home/u/.gemini/antigravity-cli/conversation_summaries.db", ""},
		{"", ""},
	}
	for _, c := range cases {
		if got := agyBrainID(c.path); got != c.want {
			t.Errorf("agyBrainID(%q) = %q, want %q", c.path, got, c.want)
		}
	}
}

func TestSessionAgentTitle(t *testing.T) {
	t.Run("info omits title without a foreground agent", func(t *testing.T) {
		if got := (&session{}).info(); got.AgentTitle != "" {
			t.Fatalf("empty session AgentTitle = %q, want empty", got.AgentTitle)
		}
		// A title left while no agent is in the foreground is not reported.
		if got := (&session{agentTitle: "orphan"}).info(); got.AgentTitle != "" {
			t.Fatalf("orphan AgentTitle = %q, want empty", got.AgentTitle)
		}
		if got := (&session{agent: AgentCodex, agentTitle: "chat"}).info(); got.AgentTitle != "chat" {
			t.Fatalf("codex AgentTitle = %q, want %q", got.AgentTitle, "chat")
		}
		if got := (&session{agent: AgentCodex, agentTitle: "chat", exited: true}).info(); got.AgentTitle != "" {
			t.Fatalf("exited AgentTitle = %q, want empty", got.AgentTitle)
		}
	})

	t.Run("refresh reads the title and respects the interval", func(t *testing.T) {
		owner := t.TempDir()
		t.Setenv("CODEX_HOME", owner)
		index := filepath.Join(owner, "session_index.jsonl")
		writeTestFile(t, index, `{"id":"`+agentTitleCodexID+`","thread_name":"first chat"}`+"\n")

		ss := &session{agent: AgentCodex, agentPID: 42, agentSession: agentTitleCodexID}
		ss.refreshAgentTitle()
		ss.mu.Lock()
		got := ss.agentTitle
		ss.mu.Unlock()
		if got != "first chat" {
			t.Fatalf("agentTitle = %q, want %q", got, "first chat")
		}

		writeTestFile(t, index, `{"id":"`+agentTitleCodexID+`","thread_name":"second chat"}`+"\n")
		chtimes(t, index, time.Now().Add(time.Second))
		ss.refreshAgentTitle()
		ss.mu.Lock()
		got = ss.agentTitle
		ss.mu.Unlock()
		if got != "first chat" {
			t.Fatalf("agentTitle within interval = %q, want %q", got, "first chat")
		}

		ss.mu.Lock()
		ss.agentTitleAt = time.Now().Add(-agentTitleInterval)
		ss.mu.Unlock()
		ss.refreshAgentTitle()
		ss.mu.Lock()
		got = ss.agentTitle
		ss.mu.Unlock()
		if got != "second chat" {
			t.Fatalf("agentTitle after interval = %q, want %q", got, "second chat")
		}
	})

	t.Run("conversation id change clears the title", func(t *testing.T) {
		ss := &session{
			rAgent: AgentCodex, agentPID: 7, agentSession: agentTitleCodexID,
			agentTitle: "old title", agentTitleAt: time.Now(),
		}
		ss.applyAgentFoundLocked(AgentCodex, 7, agentFound{ID: agentTitleCodexIDTwo})
		if ss.agentSession != agentTitleCodexIDTwo {
			t.Fatalf("agentSession = %q, want %q", ss.agentSession, agentTitleCodexIDTwo)
		}
		if ss.agentTitle != "" || !ss.agentTitleAt.IsZero() {
			t.Fatalf("title kept old value: %q at %v", ss.agentTitle, ss.agentTitleAt)
		}
	})
}

// claudeTitleTranscript returns the path of a claude transcript under folder
// and writes its content.
func claudeTitleTranscript(t *testing.T, folder, id, content string) string {
	t.Helper()
	path := filepath.Join(folder, "projects", "test", id+".jsonl")
	writeTestFile(t, path, content)
	return path
}

func TestClaudeConversationTitle(t *testing.T) {
	t.Run("custom-title beats ai-title even when later", func(t *testing.T) {
		folder := t.TempDir()
		claudeTitleTranscript(t, folder, agentTitleClaudeID, strings.Join([]string{
			`{"type":"custom-title","customTitle":"my name","sessionId":"` + agentTitleClaudeID + `"}`,
			`{"type":"ai-title","aiTitle":"ai name","sessionId":"` + agentTitleClaudeID + `"}`,
		}, "\n")+"\n")
		if got := claudeConversationTitle(agentTitleClaudeID, folder); got != "my name" {
			t.Fatalf("title = %q, want %q", got, "my name")
		}
	})

	t.Run("last ai-title wins", func(t *testing.T) {
		folder := t.TempDir()
		claudeTitleTranscript(t, folder, agentTitleClaudeID, strings.Join([]string{
			`{"type":"ai-title","aiTitle":"first ai","sessionId":"` + agentTitleClaudeID + `"}`,
			`{"type":"ai-title","aiTitle":"second ai","sessionId":"` + agentTitleClaudeID + `"}`,
		}, "\n")+"\n")
		if got := claudeConversationTitle(agentTitleClaudeID, folder); got != "second ai" {
			t.Fatalf("title = %q, want %q", got, "second ai")
		}
	})

	t.Run("missing transcript", func(t *testing.T) {
		folder := t.TempDir()
		if got := claudeConversationTitle(agentTitleClaudeID, folder); got != "" {
			t.Fatalf("title = %q, want empty", got)
		}
	})

	t.Run("title in tail of large transcript", func(t *testing.T) {
		folder := t.TempDir()
		filler := strings.Repeat(`{"type":"user","content":"`+strings.Repeat("x", 1000)+`"}`+"\n", 300)
		claudeTitleTranscript(t, folder, agentTitleClaudeID, filler+
			`{"type":"custom-title","customTitle":"tail title","sessionId":"`+agentTitleClaudeID+`"}`+"\n")
		if got := claudeConversationTitle(agentTitleClaudeID, folder); got != "tail title" {
			t.Fatalf("title = %q, want %q", got, "tail title")
		}
	})

	t.Run("title before the tail window is ignored", func(t *testing.T) {
		folder := t.TempDir()
		filler := strings.Repeat(`{"type":"user","content":"`+strings.Repeat("x", 1000)+`"}`+"\n", 300)
		claudeTitleTranscript(t, folder, agentTitleClaudeID,
			`{"type":"custom-title","customTitle":"old title","sessionId":"`+agentTitleClaudeID+`"}`+"\n"+filler)
		if got := claudeConversationTitle(agentTitleClaudeID, folder); got != "" {
			t.Fatalf("title = %q, want empty", got)
		}
	})

	t.Run("resolved transcript path is cached until it disappears", func(t *testing.T) {
		folder := t.TempDir()
		first := claudeTitleTranscript(t, folder, agentTitleClaudeID,
			`{"type":"custom-title","customTitle":"first path"}`+"\n")
		if got := claudeConversationTitle(agentTitleClaudeID, folder); got != "first path" {
			t.Fatalf("title = %q, want %q", got, "first path")
		}
		second := filepath.Join(folder, "projects", "other", agentTitleClaudeID+".jsonl")
		writeTestFile(t, second, `{"type":"custom-title","customTitle":"second path"}`+"\n")
		if got := claudeConversationTitle(agentTitleClaudeID, folder); got != "first path" {
			t.Fatalf("cached title = %q, want %q", got, "first path")
		}
		if err := os.Remove(first); err != nil {
			t.Fatal(err)
		}
		if got := claudeConversationTitle(agentTitleClaudeID, folder); got != "second path" {
			t.Fatalf("title after removal = %q, want %q", got, "second path")
		}
	})

	t.Run("last custom-title wins", func(t *testing.T) {
		folder := t.TempDir()
		claudeTitleTranscript(t, folder, agentTitleClaudeID, strings.Join([]string{
			`{"type":"custom-title","customTitle":"first name","sessionId":"` + agentTitleClaudeID + `"}`,
			`{"type":"custom-title","customTitle":"second name","sessionId":"` + agentTitleClaudeID + `"}`,
		}, "\n")+"\n")
		if got := claudeConversationTitle(agentTitleClaudeID, folder); got != "second name" {
			t.Fatalf("title = %q, want %q", got, "second name")
		}
	})

	t.Run("agentConversationTitle uses env and configDir wins", func(t *testing.T) {
		envFolder := t.TempDir()
		configFolder := t.TempDir()
		home := t.TempDir()
		claudeTitleTranscript(t, envFolder, agentTitleClaudeID,
			`{"type":"custom-title","customTitle":"env title"}`+"\n")
		claudeTitleTranscript(t, configFolder, agentTitleClaudeID,
			`{"type":"custom-title","customTitle":"config title"}`+"\n")
		env := []string{"CLAUDE_CONFIG_DIR=" + envFolder}
		if got := agentConversationTitle(AgentClaude, agentTitleClaudeID, "", home, env); got != "env title" {
			t.Fatalf("env title = %q, want %q", got, "env title")
		}
		if got := agentConversationTitle(AgentClaude, agentTitleClaudeID, configFolder, home, env); got != "config title" {
			t.Fatalf("config title = %q, want %q", got, "config title")
		}
	})
}

func TestSessionAgentTitleClaude(t *testing.T) {
	t.Run("pending claude session reports the resumed title", func(t *testing.T) {
		folder := t.TempDir()
		claudeTitleTranscript(t, folder, agentTitleClaudeID,
			`{"type":"custom-title","customTitle":"pending chat"}`+"\n")
		ss := &session{
			pendingResume: func() {}, rAgent: AgentClaude,
			agentSession: agentTitleClaudeID, agentConfigDir: folder,
		}
		ss.refreshAgentTitle()
		ss.mu.Lock()
		got := ss.agentTitle
		ss.mu.Unlock()
		if got != "pending chat" {
			t.Fatalf("agentTitle = %q, want %q", got, "pending chat")
		}
		if info := ss.info(); info.AgentTitle != "pending chat" {
			t.Fatalf("info AgentTitle = %q, want %q", info.AgentTitle, "pending chat")
		}
	})

	t.Run("foreground claude transcript is not read", func(t *testing.T) {
		folder := t.TempDir()
		claudeTitleTranscript(t, folder, agentTitleClaudeID,
			`{"type":"custom-title","customTitle":"foreground chat"}`+"\n")
		ss := &session{
			agent: AgentClaude, rAgent: AgentClaude, agentPID: 9,
			agentSession: agentTitleClaudeID, agentConfigDir: folder,
		}
		ss.refreshAgentTitle()
		ss.mu.Lock()
		got := ss.agentTitle
		ss.mu.Unlock()
		if got != "" {
			t.Fatalf("agentTitle = %q, want empty", got)
		}
	})

	t.Run("pending refresh respects the interval", func(t *testing.T) {
		folder := t.TempDir()
		path := claudeTitleTranscript(t, folder, agentTitleClaudeID,
			`{"type":"custom-title","customTitle":"first title"}`+"\n")
		ss := &session{
			pendingResume: func() {}, rAgent: AgentClaude,
			agentSession: agentTitleClaudeID, agentConfigDir: folder,
		}
		ss.refreshAgentTitle()
		ss.mu.Lock()
		got := ss.agentTitle
		ss.mu.Unlock()
		if got != "first title" {
			t.Fatalf("agentTitle = %q, want %q", got, "first title")
		}

		writeTestFile(t, path, `{"type":"custom-title","customTitle":"second title"}`+"\n")
		chtimes(t, path, time.Now().Add(time.Second))
		ss.refreshAgentTitle()
		ss.mu.Lock()
		got = ss.agentTitle
		ss.mu.Unlock()
		if got != "first title" {
			t.Fatalf("agentTitle within interval = %q, want %q", got, "first title")
		}

		ss.mu.Lock()
		ss.agentTitleAt = time.Now().Add(-agentTitleInterval)
		ss.mu.Unlock()
		ss.refreshAgentTitle()
		ss.mu.Lock()
		got = ss.agentTitle
		ss.mu.Unlock()
		if got != "second title" {
			t.Fatalf("agentTitle after interval = %q, want %q", got, "second title")
		}
	})

	t.Run("pending session keeps its title in info", func(t *testing.T) {
		ss := &session{pendingResume: func() {}, agentTitle: "kept title"}
		if got := ss.info().AgentTitle; got != "kept title" {
			t.Fatalf("pending AgentTitle = %q, want %q", got, "kept title")
		}
	})
}
