package store

import (
	"context"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/orchestration"
)

func TestDoneWhenSQLiteRestart(t *testing.T) {
	ctx := context.Background()
	db, path := openTest(t)
	scope := orchestration.Scope{Kind: orchestration.ScopeWorkbench, SpaceID: "csv"}
	task := orchestration.Task{ID: "csv", Key: "CSV-1", Scope: scope, SpaceID: scope.SpaceID, State: orchestration.TaskNeedsInput, Revision: 1, PlanRevision: 1, CreatedAt: time.Now(), UpdatedAt: time.Now(),
		DoneWhen:    []orchestration.DoneWhenItem{{ID: "csv", Text: "Quote commas", Source: "owner", Check: orchestration.DoneWhenCheck{Kind: "review"}, Status: "not_met", CandidateRef: "abc"}},
		Findings:    []orchestration.Finding{{ID: "fnd_1", Title: "Split", Kind: "bug", Status: "open", File: "csv", Trigger: "export", FirstRound: 1, LastRound: 2}},
		ReviewRound: 2, ReviewLimit: 2, RepairCount: 1, PreviousCandidate: "abc",
		Decisions: []orchestration.Decision{{ID: "dec", Kind: "review_not_converging", NodeID: "r", Status: "pending", OpenItemIDs: []string{"csv"}, Choices: []string{"retry", "accept", "take_over", "cancel"}}},
	}
	task.Plan = orchestration.Plan{Revision: 1, DoneWhen: task.DoneWhen, Nodes: []orchestration.PlanNode{{ID: "r", Kind: "review", State: orchestration.NodeNeedsInput}}}
	if _, err := db.SaveTask(ctx, task, 0, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	svc := orchestration.NewService(orchestration.ServiceOptions{Store: db, DisableAutoExec: true})
	defer svc.Close()
	if err := svc.ReconcileOnStartup(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := svc.GetTask(ctx, scope, task.ID)
	if err != nil || got.ReviewRound != 2 || got.RepairCount != 1 || got.PreviousCandidate != "abc" || got.Plan.DoneWhen[0].Status != "not_met" || got.Findings[0] != task.Findings[0] {
		t.Fatal(err, got)
	}
	got, err = svc.ResolveDecision(ctx, scope, task.ID, "owner", orchestration.ResolveDecisionRequest{DecisionID: "dec", Response: "accept"})
	if err != nil || got.State != orchestration.TaskDone || got.DoneWhen[0].Status != "accepted" || got.Decisions[0].ResolvedAt == nil {
		t.Fatal(err, got)
	}
}
