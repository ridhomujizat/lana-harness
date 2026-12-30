package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/orchestration"
)

func TestOrchestrationSQLiteDurability(t *testing.T) {
	ctx := context.Background()
	s, dbPath := openTest(t)

	now := time.Now().UTC().Truncate(time.Millisecond)
	projScope := orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: "proj-sql"}
	wbScope := orchestration.Scope{Kind: orchestration.ScopeWorkbench, SpaceID: "space-sql"}

	// 1. Boards & immutable version snapshots.
	board := orchestration.Board{
		ID:        "brd-1",
		ProjectID: "proj-sql",
		Name:      "Default",
		IsDefault: true,
		Revision:  1,
		Version:   1,
		Stages:    orchestration.DefaultBoardStages(),
		CreatedAt: now,
		UpdatedAt: now,
	}
	ver := orchestration.BoardVersion{
		BoardID:   board.ID,
		ProjectID: board.ProjectID,
		Version:   1,
		Name:      board.Name,
		Stages:    board.Stages,
		Actor:     "owner",
		CreatedAt: now,
	}
	if err := s.SaveBoard(ctx, board, ver, &orchestration.Event{
		ID: "ev-b1", ScopeKey: projScope.Key(), BoardID: board.ID, Type: "board.created", Actor: "owner", Revision: 1, CreatedAt: now,
	}); err != nil {
		t.Fatalf("SaveBoard: %v", err)
	}
	gotBoard, err := s.GetBoard(ctx, "proj-sql", "brd-1")
	if err != nil || gotBoard.Name != "Default" || len(gotBoard.Stages) != 5 {
		t.Fatalf("GetBoard = %+v, err=%v", gotBoard, err)
	}
	gotVer, err := s.GetBoardVersion(ctx, "proj-sql", "brd-1", 1)
	if err != nil || gotVer.Version != 1 {
		t.Fatalf("GetBoardVersion = %+v, err=%v", gotVer, err)
	}

	// 2. Tasks with optimistic revision checks, events, and idempotent commands.
	task := orchestration.Task{
		ID:          "task-1",
		Title:       "Build API",
		Brief:       "Implement SQLite store",
		State:       orchestration.TaskRunning,
		StageID:     orchestration.StageInProgress,
		Revision:    1,
		BoardID:     "brd-1",
		ProjectID:   "proj-sql",
		Scope:       projScope,
		Coordinator: "lana",
		Autonomy:    orchestration.AutonomyAuto,
		Plan: orchestration.Plan{
			Revision: 1,
			Nodes:    []orchestration.PlanNode{{ID: "n1", Title: "Code", State: orchestration.NodeRunning, Assignee: "lana", DependsOn: []string{}}},
			Edges:    []orchestration.PlanEdge{},
		},
		CreatedAt: now,
		UpdatedAt: now,
	}
	respRaw, _ := json.Marshal(task)
	cur, err := s.SaveTask(ctx, task, 0, []orchestration.Event{
		{ID: "ev-t1", ScopeKey: projScope.Key(), TaskID: task.ID, Type: "task.created", Actor: "owner", Revision: 1, CreatedAt: now},
	}, &orchestration.CommandRecord{
		ScopeKey: projScope.Key(), CommandID: "cmd-1", Actor: "owner", PayloadHash: "abc", StatusCode: 201, Response: respRaw, CreatedAt: now,
	})
	if err != nil || cur < 2 {
		t.Fatalf("SaveTask: cur=%d err=%v", cur, err)
	}
	// Stale revision rejected!
	if _, err := s.SaveTask(ctx, task, 99, nil, nil); !errors.Is(err, orchestration.ErrStaleRevision) {
		t.Fatalf("expected ErrStaleRevision, got %v", err)
	}

	// 3. Standalone Workbench task isolated from Project scope.
	wbTask := orchestration.Task{
		ID:              "task-wb-1",
		Title:           "CSV export",
		Brief:           "Add CSV export",
		State:           orchestration.TaskQueued,
		StageID:         orchestration.StageInProgress,
		Revision:        1,
		SpaceID:         "space-sql",
		Scope:           wbScope,
		SourceSessionID: "pane-1",
		Coordinator:     "claude-code",
		Autonomy:        orchestration.AutonomyAuto,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if _, err := s.SaveTask(ctx, wbTask, 0, []orchestration.Event{
		{ID: "ev-wb1", ScopeKey: wbScope.Key(), TaskID: wbTask.ID, Type: "task.created", Actor: "owner", Revision: 1, CreatedAt: now},
	}, nil); err != nil {
		t.Fatalf("SaveTask workbench: %v", err)
	}
	if err := s.SaveSourceAssociation(ctx, orchestration.SourceAssociation{
		ScopeKey: wbScope.Key(), SourceSessionID: "pane-1", OwnerTurnID: "turn-1", TaskID: wbTask.ID, CreatedAt: now,
	}); err != nil {
		t.Fatalf("SaveSourceAssociation: %v", err)
	}

	// 4. Trigger occurrence deduplication & remote receipts.
	ins1, tid1, err := s.RecordTriggerOccurrence(ctx, "cron:t1:100", "task-1", now)
	if err != nil || !ins1 || tid1 != "task-1" {
		t.Fatalf("RecordTriggerOccurrence 1: ins=%v tid=%s err=%v", ins1, tid1, err)
	}
	ins2, tid2, err := s.RecordTriggerOccurrence(ctx, "cron:t1:100", "task-other", now)
	if err != nil || ins2 || tid2 != "task-1" {
		t.Fatalf("RecordTriggerOccurrence 2 should deduplicate: ins=%v tid=%s err=%v", ins2, tid2, err)
	}
	if err := s.SaveRemoteReceipt(ctx, orchestration.RemoteAttemptReceipt{
		AttemptID: "att-r1", TaskID: "task-1", ScopeKey: projScope.Key(), NodeID: "n1",
		AuthorityDevice: "dev-a", DestinationID: "dev-b", DispatchKey: "dk-1", Generation: 1,
		WorkspacePath: "/tmp/ws", State: "running", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveRemoteReceipt: %v", err)
	}

	// 5. Close and reopen DB to verify full durability across daemon restarts!
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	reopened, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer func() { _ = reopened.Close() }()

	reTask, err := reopened.GetTask(ctx, projScope.Key(), "task-1")
	if err != nil || reTask.Title != "Build API" {
		t.Fatalf("reopened GetTask = %+v, err=%v", reTask, err)
	}
	// Cross-scope lookup fails.
	if _, err := reopened.GetTask(ctx, projScope.Key(), "task-wb-1"); !errors.Is(err, orchestration.ErrNotFound) {
		t.Fatalf("cross-scope GetTask should fail ErrNotFound, got %v", err)
	}
	assoc, ok, err := reopened.FindActiveSourceAssociation(ctx, wbScope.Key(), "pane-1")
	if err != nil || !ok || assoc.TaskID != "task-wb-1" {
		t.Fatalf("reopened FindActiveSourceAssociation = %+v ok=%v err=%v", assoc, ok, err)
	}
	rec, ok, err := reopened.GetCommand(ctx, projScope.Key(), "cmd-1")
	if err != nil || !ok || rec.PayloadHash != "abc" {
		t.Fatalf("reopened GetCommand = %+v ok=%v err=%v", rec, ok, err)
	}
	rrec, ok, err := reopened.GetRemoteReceipt(ctx, "att-r1")
	if err != nil || !ok || rrec.Generation != 1 {
		t.Fatalf("reopened GetRemoteReceipt = %+v ok=%v err=%v", rrec, ok, err)
	}
	events, latest, expired, err := reopened.ListEvents(ctx, projScope.Key(), 0, 50)
	if err != nil || expired || latest < 2 || len(events) < 2 {
		t.Fatalf("reopened ListEvents = len:%d latest:%d expired:%v err=%v", len(events), latest, expired, err)
	}
}

// A new default board takes the flag from the old one, also when the old one is
// read again and saved.
func TestOrchestrationOneDefaultBoard(t *testing.T) {
	ctx := context.Background()
	s, _ := openTest(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	for i, id := range []string{"brd-1", "brd-2"} {
		at := now.Add(time.Duration(i) * time.Second)
		board := orchestration.Board{ID: id, ProjectID: "p", Name: id, IsDefault: true, Revision: 1, Version: 1, CreatedAt: at, UpdatedAt: at}
		if err := s.SaveBoard(ctx, board, orchestration.BoardVersion{BoardID: id, ProjectID: "p", Version: 1, CreatedAt: at}, nil); err != nil {
			t.Fatal(err)
		}
	}
	old, err := s.GetBoard(ctx, "p", "brd-1")
	if err != nil || old.IsDefault {
		t.Fatalf("old board default = %v, %v", old.IsDefault, err)
	}
	old.Version++
	if err := s.SaveBoard(ctx, old, orchestration.BoardVersion{BoardID: old.ID, ProjectID: "p", Version: old.Version, CreatedAt: now}, nil); err != nil {
		t.Fatal(err)
	}
	boards, err := s.ListBoards(ctx, "p")
	if err != nil || len(boards) != 2 || boards[0].ID != "brd-2" || !boards[0].IsDefault || boards[1].IsDefault {
		t.Fatalf("boards = %+v, %v", boards, err)
	}
}

func TestOrchestrationChatPeers(t *testing.T) {
	s, _ := openTest(t)
	now := time.Now().UTC()
	task := orchestration.Task{ID: "a", Revision: 1, CreatedAt: now, UpdatedAt: now, Scope: orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: "chat"}, SourceSessionID: "thread", State: orchestration.TaskRunning}
	for _, id := range []string{"a", "b", "another", "old", "c"} {
		peer := task
		peer.ID = id
		if id == "another" {
			peer.SourceSessionID = "elsewhere"
		}
		if id == "old" {
			peer.State = orchestration.TaskDone
			peer.CreatedAt = now.Add(-time.Hour)
			peer.UpdatedAt = now.Add(-time.Minute)
		}
		if _, err := s.SaveTask(t.Context(), peer, 0, nil, nil); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.HasChatPeers(t.Context(), task, 2); err != nil || ok != (id == "c") {
			t.Fatal(id, ok, err)
		}
	}
}

func TestOrchestrationOpenChatPeers(t *testing.T) {
	ctx := context.Background()
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	scope := orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: "chat"}
	otherScope := orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: "other"}
	x := orchestration.Task{
		ID: "x", Key: "X-1", Title: "Main", Revision: 1,
		Scope: scope, ProjectID: "chat", SourceSessionID: "thread",
		State: orchestration.TaskDone, CreatedAt: base.Add(-time.Minute), UpdatedAt: base.Add(10 * time.Minute),
	}
	peer := orchestration.Task{
		ID: "p", Key: "P-1", Title: "Peer", Revision: 1,
		Scope: scope, ProjectID: "chat", SourceSessionID: "thread",
		State: orchestration.TaskRunning, CreatedAt: base.Add(-time.Minute), UpdatedAt: base.Add(5 * time.Minute),
	}
	cases := []struct {
		name string
		peer func() orchestration.Task
		want bool
	}{
		{"running peer", func() orchestration.Task { return peer }, true},
		{"needs_input peer", func() orchestration.Task { p := peer; p.State = orchestration.TaskNeedsInput; return p }, true},
		{"todo peer", func() orchestration.Task { p := peer; p.State = orchestration.TaskTodo; return p }, false},
		{"failed peer ended after X", func() orchestration.Task {
			p := peer
			p.State = orchestration.TaskFailed
			p.UpdatedAt = x.UpdatedAt.Add(time.Second)
			return p
		}, true},
		{"failed peer ended before X", func() orchestration.Task {
			p := peer
			p.State = orchestration.TaskFailed
			p.UpdatedAt = x.UpdatedAt.Add(-time.Second)
			return p
		}, false},
		{"done peer before X", func() orchestration.Task {
			p := peer
			p.State = orchestration.TaskDone
			p.UpdatedAt = x.CreatedAt.Add(-time.Minute)
			return p
		}, false},
		{"peer created after X", func() orchestration.Task { p := peer; p.CreatedAt = x.UpdatedAt.Add(time.Second); return p }, false},
		{"other session", func() orchestration.Task { p := peer; p.SourceSessionID = "elsewhere"; return p }, false},
		{"other scope", func() orchestration.Task { p := peer; p.Scope = otherScope; p.ProjectID = "other"; return p }, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := openTest(t)
			if _, err := s.SaveTask(ctx, x, 0, nil, nil); err != nil {
				t.Fatal(err)
			}
			p := tc.peer()
			if _, err := s.SaveTask(ctx, p, 0, nil, nil); err != nil {
				t.Fatal(err)
			}
			got, err := s.HasOpenChatPeers(ctx, x)
			if err != nil {
				t.Fatal(err)
			}
			want := orchestration.OpenChatPeer(x, p)
			if got != want || got != tc.want {
				t.Fatalf("HasOpenChatPeers = %v, want %v, Go rule %v", got, tc.want, want)
			}
		})
	}
}
