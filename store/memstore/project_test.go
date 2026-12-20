package memstore

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
)

// Spec 94: the in-memory store keeps the project and the List filters like SQLite.
func TestMemstoreSessionProject(t *testing.T) {
	ctx := context.Background()
	s := New()
	proj, err := s.Create(ctx, core.NewSession{Agent: "dana", Channel: "web", Address: "owner", Workspace: t.TempDir(), Project: "proj-1"})
	if err != nil {
		t.Fatal(err)
	}
	plain, err := s.Create(ctx, core.NewSession{Agent: "dana", Channel: "web", Address: "owner", Workspace: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if proj.Project != "proj-1" || plain.Project != "" {
		t.Fatalf("created proj=%q plain=%q", proj.Project, plain.Project)
	}
	if got, _ := s.Info(ctx, proj.ID); got.Project != "proj-1" {
		t.Fatalf("Info project=%q, want proj-1", got.Project)
	}
	events, err := s.ChainEvents(ctx, proj.ID)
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

	s.mu.Lock()
	s.sessions[plain.ID].info.UpdatedAt = 1234
	s.mu.Unlock()
	if err := s.SetSessionProject(ctx, plain.ID, "proj-2"); err != nil {
		t.Fatal(err)
	}
	moved, _ := s.Info(ctx, plain.ID)
	if moved.Project != "proj-2" || moved.UpdatedAt != 1234 {
		t.Fatalf("moved=%+v, want project proj-2 and updated_at 1234", moved)
	}
	if err := s.SetSessionProject(ctx, proj.ID, ""); err != nil {
		t.Fatal(err)
	}
	if cleared, _ := s.Info(ctx, proj.ID); cleared.Project != "" {
		t.Fatalf("cleared project=%q, want empty", cleared.Project)
	}
	if err := s.SetSessionProject(ctx, "missing-session-id", "proj-1"); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("unknown session err=%v, want core.ErrNotFound", err)
	}

	if err := s.SetSessionsProject(ctx, []string{proj.ID, "missing-session-id"}, "proj-rollback"); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("batch unknown session err=%v, want core.ErrNotFound", err)
	}
	if unchanged, _ := s.Info(ctx, proj.ID); unchanged.Project != "" {
		t.Fatalf("batch rollback failed: project=%q, want empty", unchanged.Project)
	}
}
