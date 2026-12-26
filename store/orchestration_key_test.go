package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/orchestration"
)

// Round 2 Item H: SQLite additive migration v16 allocates unique, immutable
// short display keys per scope (e.g. "NL-1", "NL-2").
func TestOrchestrationTaskDisplayKeySQLitePersistenceAndImmutability(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "orch-key.db")
	st, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	scopeA := orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: "proj_nl"}
	scopeB := orchestration.Scope{Kind: orchestration.ScopeWorkbench, SpaceID: "space_notes"}

	k1, err := st.AllocateTaskKey(ctx, scopeA.Key(), "NL")
	if err != nil || k1 != "NL-1" {
		t.Fatalf("AllocateTaskKey 1 = (%q, %v), want NL-1", k1, err)
	}
	// Changing preferredPrefix on the second call keeps the scope's stable prefix!
	k2, err := st.AllocateTaskKey(ctx, scopeA.Key(), "OTHER")
	if err != nil || k2 != "NL-2" {
		t.Fatalf("AllocateTaskKey 2 = (%q, %v), want NL-2", k2, err)
	}
	kb1, err := st.AllocateTaskKey(ctx, scopeB.Key(), "NOT")
	if err != nil || kb1 != "NOT-1" {
		t.Fatalf("AllocateTaskKey scopeB = (%q, %v), want NOT-1", kb1, err)
	}

	now := time.Now().UTC()
	task := orchestration.Task{
		ID: "task-sql-1", Key: k1, Title: "T1", Brief: "B1",
		State: orchestration.TaskTodo, StageID: orchestration.StageTodo,
		Revision: 1, ProjectID: "proj_nl", Scope: scopeA, Coordinator: "lana",
		Autonomy: orchestration.AutonomyAuto, PlanRevision: 1,
		CreatedAt: now, UpdatedAt: now,
	}
	if _, err := st.SaveTask(ctx, task, 0, nil, nil); err != nil {
		t.Fatalf("SaveTask insert: %v", err)
	}

	// Attempt to mutate Key on update -> store MUST preserve original key "NL-1"!
	task.Key = "TAMPERED-99"
	task.Revision = 2
	if _, err := st.SaveTask(ctx, task, 1, nil, nil); err != nil {
		t.Fatalf("SaveTask update: %v", err)
	}
	loaded, err := st.GetTask(ctx, scopeA.Key(), "task-sql-1")
	if err != nil || loaded.Key != "NL-1" {
		t.Fatalf("loaded task key = %q (err=%v), want immutable NL-1", loaded.Key, err)
	}

	// Inserting a task with empty Key allocates automatically inside SaveTask!
	taskAuto := orchestration.Task{
		ID: "task-sql-auto", Title: "AutoKey", Brief: "B",
		State: orchestration.TaskTodo, StageID: orchestration.StageTodo,
		Revision: 1, ProjectID: "proj_nl", Scope: scopeA, Coordinator: "lana",
		Autonomy: orchestration.AutonomyAuto, PlanRevision: 1,
		CreatedAt: now, UpdatedAt: now,
	}
	if _, err := st.SaveTask(ctx, taskAuto, 0, nil, nil); err != nil {
		t.Fatalf("SaveTask auto key: %v", err)
	}
	loadedAuto, err := st.GetTask(ctx, scopeA.Key(), "task-sql-auto")
	if err != nil || loadedAuto.Key != "NL-3" {
		t.Fatalf("auto-assigned key = %q (err=%v), want NL-3", loadedAuto.Key, err)
	}
}
