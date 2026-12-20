package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
)

// Spec 94: a session stores its project, List filters by Project and NoProject,
// SetSessionProject moves it without changing updated_at, and an unknown
// session returns the session-not-found error.
func TestSessionProjectRoundTrip(t *testing.T) {
	ctx := context.Background()
	s, _ := openTest(t)
	proj, err := s.Create(ctx, core.NewSession{Agent: "dana", Channel: "web", Address: "owner", Workspace: t.TempDir(), Project: "proj-1"})
	if err != nil {
		t.Fatal(err)
	}
	if proj.Project != "proj-1" {
		t.Fatalf("created project=%q, want proj-1", proj.Project)
	}
	other, err := s.Create(ctx, core.NewSession{Agent: "dana", Channel: "web", Address: "owner", Workspace: t.TempDir(), Project: "proj-10"})
	if err != nil {
		t.Fatal(err)
	}
	plain, err := s.Create(ctx, core.NewSession{Agent: "dana", Channel: "web", Address: "owner", Workspace: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}

	got, err := s.Info(ctx, proj.ID)
	if err != nil || got.Project != "proj-1" {
		t.Fatalf("Info project=%q err=%v, want proj-1", got.Project, err)
	}
	if got, _ := s.Info(ctx, plain.ID); got.Project != "" {
		t.Fatalf("plain project=%q, want empty", got.Project)
	}
	events, err := s.loadEvents(ctx, proj.ID)
	if err != nil {
		t.Fatal(err)
	}
	var created core.SessionCreated
	if err := json.Unmarshal(events[0].Payload, &created); err != nil {
		t.Fatal(err)
	}
	if created.Project != "proj-1" {
		t.Fatalf("session/created project=%q, want proj-1", created.Project)
	}

	byProject, err := s.List(ctx, core.SessionFilter{Project: "proj-1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(byProject) != 1 || byProject[0].ID != proj.ID {
		t.Fatalf("byProject=%+v, want only %s", byProject, proj.ID)
	}
	noProject, err := s.List(ctx, core.SessionFilter{NoProject: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(noProject) != 1 || noProject[0].ID != plain.ID {
		t.Fatalf("noProject=%+v, want only %s", noProject, plain.ID)
	}

	if _, err := s.db.Exec("UPDATE sessions SET updated_at = 1234 WHERE id = ?", plain.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSessionProject(ctx, plain.ID, "proj-2"); err != nil {
		t.Fatal(err)
	}
	moved, err := s.Info(ctx, plain.ID)
	if err != nil || moved.Project != "proj-2" || moved.UpdatedAt != 1234 {
		t.Fatalf("moved=%+v err=%v, want project proj-2 and updated_at 1234", moved, err)
	}
	if err := s.SetSessionProject(ctx, other.ID, ""); err != nil {
		t.Fatal(err)
	}
	if cleared, _ := s.Info(ctx, other.ID); cleared.Project != "" {
		t.Fatalf("cleared project=%q, want empty", cleared.Project)
	}

	if err := s.SetSessionProject(ctx, "missing-session-id", "proj-1"); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("unknown session err=%v, want ErrSessionNotFound", err)
	}

	// Batch update rolls back when any session ID is unknown.
	if err := s.SetSessionsProject(ctx, []string{other.ID, "missing-session-id"}, "proj-rollback"); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("batch unknown session err=%v, want ErrSessionNotFound", err)
	}
	if unchanged, _ := s.Info(ctx, other.ID); unchanged.Project != "" {
		t.Fatalf("batch rollback failed: project=%q, want empty", unchanged.Project)
	}
}

// v13Database builds a schema-version-13 database the way the previous binary
// left it: migrations 0001-0013 applied and user_version set to 13.
func v13Database(t *testing.T) (*sql.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "lana.db")
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA foreign_keys = OFF"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"migrations/0001_session_log.sql", "migrations/0002_session_leases.sql",
		"migrations/0003_session_status_waiting_input.sql", "migrations/0004_session_text.sql",
		"migrations/0005_room_reads.sql", "migrations/0006_workflows.sql",
		"migrations/0007_calendar.sql", "migrations/0008_router.sql",
		"migrations/0009_session_title.sql", "migrations/0010_workflow_node_via.sql",
		"migrations/0011_workflow_candidates.sql", "migrations/0012_router_call_key.sql",
		"migrations/0013_room_state.sql",
	} {
		data, err := migrationFS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(data)); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
	}
	if _, err := db.Exec("PRAGMA foreign_keys = ON"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("PRAGMA user_version = 13"); err != nil {
		t.Fatal(err)
	}
	return db, path
}

// Spec 94: a version-13 database migrates to version 14, keeps its rows with
// project "", and gets the project column and its partial index.
func TestMigrateV13ToV14AddsSessionProject(t *testing.T) {
	ctx := context.Background()
	db, path := v13Database(t)
	if _, err := db.Exec("INSERT INTO sessions (id, agent, channel, address, workspace, title, status, last_seq, created_at, updated_at) VALUES ('s-old', 'lana', 'web', 'owner', '/tmp', '', 'idle', 1, 100, 100)"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()

	var version int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != schemaVersion || schemaVersion != 14 {
		t.Fatalf("version=%d schemaVersion=%d, want 14", version, schemaVersion)
	}
	if n := countRows(t, s, "SELECT COUNT(*) FROM pragma_table_info('sessions') WHERE name = 'project' AND \"notnull\" = 1"); n != 1 {
		t.Fatalf("project column=%d, want 1", n)
	}
	if n := countRows(t, s, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'sessions_project'"); n != 1 {
		t.Fatalf("sessions_project index=%d, want 1", n)
	}
	old, err := s.Info(ctx, "s-old")
	if err != nil || old.Project != "" {
		t.Fatalf("old session=%+v err=%v, want project empty", old, err)
	}
	if err := s.SetSessionProject(ctx, "s-old", "proj-1"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Info(ctx, "s-old"); got.Project != "proj-1" {
		t.Fatalf("project after set=%q, want proj-1", got.Project)
	}
}
