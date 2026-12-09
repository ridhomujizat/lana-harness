package workbench

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestAgentSessionJournalRoundTrip covers REQ-USG-006: an appended line is
// read back as session id -> agent, and the journal is 0600.
func TestAgentSessionJournalRoundTrip(t *testing.T) {
	home := t.TempDir()
	at := time.Now()
	appendAgentSession(home, "claude", "sess-claude", at)
	appendAgentSession(home, "omp", "sess-omp", at)
	appendAgentSession(home, "agy", "sess-agy", at)

	sessions, err := ReadAgentSessions(home)
	if err != nil {
		t.Fatalf("ReadAgentSessions: %v", err)
	}
	want := map[string]string{"sess-claude": "claude", "sess-omp": "omp", "sess-agy": "agy"}
	if len(sessions) != len(want) {
		t.Fatalf("sessions = %+v, want %+v", sessions, want)
	}
	for id, agent := range want {
		if sessions[id] != agent {
			t.Fatalf("sessions[%q] = %q, want %q", id, sessions[id], agent)
		}
	}

	info, err := os.Stat(filepath.Join(Dir(home), agentSessionsName))
	if err != nil {
		t.Fatalf("stat journal: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("journal mode = %o, want 600", perm)
	}
}

// TestAgentSessionJournalMissing covers a home without a journal: an empty map
// and no error.
func TestAgentSessionJournalMissing(t *testing.T) {
	sessions, err := ReadAgentSessions(t.TempDir())
	if err != nil {
		t.Fatalf("ReadAgentSessions: %v", err)
	}
	if len(sessions) != 0 {
		t.Fatalf("sessions = %+v, want empty", sessions)
	}
	if sessions == nil {
		t.Fatal("sessions map is nil")
	}
}

// TestAgentSessionJournalSkipsBadLines covers a journal with a corrupt line and
// a line without an id: both are skipped, the good line is kept.
func TestAgentSessionJournalSkipsBadLines(t *testing.T) {
	home := t.TempDir()
	dir := Dir(home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	body := "not json\n" +
		`{"agent":"claude"}` + "\n" +
		`{"agent":"omp","id":"good","at":1}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, agentSessionsName), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	sessions, err := ReadAgentSessions(home)
	if err != nil {
		t.Fatalf("ReadAgentSessions: %v", err)
	}
	if len(sessions) != 1 || sessions["good"] != "omp" {
		t.Fatalf("sessions = %+v, want only good -> omp", sessions)
	}
}

// TestAgentSessionJournalSkipsEmptyInput covers an empty home or id: nothing is
// written.
func TestAgentSessionJournalSkipsEmptyInput(t *testing.T) {
	home := t.TempDir()
	appendAgentSession(home, "claude", "", time.Now())
	appendAgentSession("", "claude", "sess", time.Now())

	if _, err := os.Stat(filepath.Join(Dir(home), agentSessionsName)); !os.IsNotExist(err) {
		t.Fatalf("journal exists after skipped appends: %v", err)
	}
	sessions, err := ReadAgentSessions("")
	if err != nil {
		t.Fatalf("ReadAgentSessions(\"\"): %v", err)
	}
	if len(sessions) != 0 {
		t.Fatalf("sessions = %+v, want empty", sessions)
	}
}
