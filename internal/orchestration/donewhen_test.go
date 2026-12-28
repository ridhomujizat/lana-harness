package orchestration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func goalItem(id string) DoneWhenItem {
	return DoneWhenItem{ID: id, Text: "Keep " + id, Check: DoneWhenCheck{Kind: "review"}}
}

func TestDoneWhenCreationAndEdits(t *testing.T) {
	ctx := context.Background()
	dir := initTempGitRepo(t)
	s := NewService(ServiceOptions{DisableAutoExec: true})
	defer s.Close()
	scope := Scope{Kind: ScopeWorkbench, SpaceID: "space"}
	items := []DoneWhenItem{goalItem("one"), goalItem("two")}
	items[0].Text = "  Selesai kalau koma aman  "
	create := func(mode AutonomyMode, list []DoneWhenItem) Task {
		task, err := s.CreateTask(ctx, scope, "owner", CreateTaskRequest{Title: "Export CSV", Workspace: dir, Autonomy: mode, DoneWhen: list})
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	for _, mode := range []AutonomyMode{AutonomyAskFirst, AutonomyAuto, AutonomyFullAuto} {
		draft := create(mode, nil)
		if len(draft.DoneWhen) != 1 || draft.DoneWhen[0].Source != "agent" || !slices.Equal(draft.DoneWhen, draft.Plan.DoneWhen) {
			t.Fatal(draft.DoneWhen)
		}
		if mode == AutonomyAskFirst {
			if draft.State != TaskNeedsInput || !slices.Equal(draft.Decisions[0].DoneWhen, draft.DoneWhen) {
				t.Fatal(draft.Decisions)
			}
		} else if draft.State != TaskQueued {
			t.Fatal(draft.State)
		}
	}
	if got := create(AutonomyAuto, []DoneWhenItem{}); len(got.DoneWhen) != 1 || got.DoneWhen[0].Source != "agent" {
		t.Fatal(got.DoneWhen)
	}
	chat, err := s.ActivateFromSession(ctx, ActivationRequest{Scope: scope, Workspace: dir, Goal: "Export comma separated data", OwnerMessage: "Pakai task Lana untuk ini.", SourceSessionID: "chat", DoneWhen: items})
	if err != nil || chat.Task.DoneWhen[0].Text != items[0].Text {
		t.Fatal(err, chat)
	}
	task := create(AutonomyAuto, items)
	if task.DoneWhen[0].Source != "owner" || task.Plan.Nodes[0].AcceptanceCriteria[0] != items[0].Text {
		t.Fatal(task.DoneWhen)
	}
	task.DoneWhen[0].Status = "met"
	task.DoneWhen[1].Status = "met"
	task.Checks = []CheckRecord{{GateID: "one", Status: "passed"}, {GateID: "two", Status: "passed"}}
	task.Revision++
	if _, err = s.store.SaveTask(ctx, task, task.Revision-1, nil, nil); err != nil {
		t.Fatal(err)
	}
	items[1].Text = "changed"
	act := TaskActionRequest{Action: "set_done_when", DoneWhen: items, ExpectedRevision: task.Revision}
	for _, actor := range []string{"worker", "reviewer", "owner:workbench-pane:x"} {
		if _, err := s.PerformTaskAction(ctx, scope, task.ID, actor, act); !errors.Is(err, ErrForbidden) {
			t.Fatal(actor, err)
		}
	}
	act.ExpectedRevision = 0
	if _, err = s.PerformTaskAction(ctx, scope, task.ID, "owner", act); !errors.Is(err, ErrStaleRevision) {
		t.Fatal(err)
	}
	act.ExpectedRevision = task.Revision
	task, err = s.PerformTaskAction(ctx, scope, task.ID, "owner", act)
	if err != nil || task.PlanRevision != 2 || task.DoneWhen[0].Status != "met" || task.DoneWhen[1].Status != "open" || task.Checks[0].Status != "passed" || task.Checks[1].Status != "invalidated" {
		t.Fatal(err, task.DoneWhen, task.Checks)
	}
	act.Action = "propose_done_when"
	act.ExpectedRevision = task.Revision
	items[0].Text = "proposal"
	task, err = s.PerformTaskAction(ctx, scope, task.ID, "worker", act)
	if err != nil || task.DoneWhen[0].Text == "proposal" || task.Decisions[0].Kind != "done_when_change" {
		t.Fatal(err, task.Decisions)
	}
	resolution := ResolveDecisionRequest{DecisionID: task.Decisions[0].ID, Response: "accept"}
	if _, err = s.ResolveDecision(ctx, scope, task.ID, "worker", resolution); !errors.Is(err, ErrForbidden) {
		t.Fatal(err)
	}
	task, err = s.ResolveDecision(ctx, scope, task.ID, "owner", resolution)
	if err != nil || task.DoneWhen[0].Text != "proposal" {
		t.Fatal(err, task.DoneWhen)
	}
	if _, err = s.PatchSettings(ctx, scope, "owner", SettingsPatch{DoneWhen: items}); err != nil {
		t.Fatal(err)
	}
	if got := create(AutonomyAuto, nil); got.DoneWhen[0].Source != "default" {
		t.Fatal(got.DoneWhen)
	}
}

func reviewText(status string, findings ...Finding) string {
	if findings == nil {
		findings = []Finding{}
	}
	return "```lana-review\n" + asPrompt(reviewResult{Results: []reviewItem{{ID: "csv", Status: status, Reason: "checked CSV"}}, Findings: findings}) + "\n```"
}

func fakeStructuredReview(req ExecutionRequest, status, reason string, findings ...Finding) string {
	if findings == nil {
		findings = []Finding{}
	}
	const marker = "for exactly these IDs: "
	var ids []string
	if idx := strings.Index(req.Instructions, marker); idx >= 0 {
		_ = json.NewDecoder(strings.NewReader(req.Instructions[idx+len(marker):])).Decode(&ids)
	}
	if reason == "" {
		reason = "checked"
	}
	results := make([]reviewItem, 0, len(ids))
	for _, id := range ids {
		results = append(results, reviewItem{ID: id, Status: status, Reason: reason})
	}
	return "```lana-review\n" + asPrompt(reviewResult{Results: results, Findings: findings}) + "\n```"
}

func runDoneWhen(t *testing.T, limit int, items []DoneWhenItem, work, review func(ExecutionRequest, int) string) (*Service, Task) {
	t.Helper()
	dir := initTempGitRepo(t)
	reg := NewAdapterRegistry()
	for id, fn := range map[string]func(ExecutionRequest, int) string{"worker": work, "reviewer": review} {
		var count atomic.Int32
		reg.Register(newFakeAdapter(id, fullCaps(false), func(_ context.Context, r ExecutionRequest) (ExecutionStatus, error) {
			return ExecutionStatus{State: "completed", Summary: fn(r, int(count.Add(1))), ChangedFiles: []string{"forged"}}, nil
		}))
	}
	s := NewService(ServiceOptions{Adapters: reg, Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 2}})})
	t.Cleanup(s.Close)
	scope := Scope{Kind: ScopeProject, ProjectID: "csv"}
	task, err := s.CreateTask(context.Background(), scope, "owner", CreateTaskRequest{Title: "Export CSV", Workspace: dir, Autonomy: AutonomyAuto, DoneWhen: items, Plan: &Plan{Nodes: []PlanNode{
		{ID: "w", Kind: "work", Title: "Export", Role: RoleWorker, Assignee: "worker", RetryLimit: limit, StageID: StageInProgress},
		{ID: "r", Kind: "review", Title: "Review", Role: RoleReviewer, Assignee: "reviewer", StageID: StageReview, DependsOn: []string{"w"}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	return s, waitForTaskState(t, s, scope, task.ID, func(x Task) bool { return x.State == TaskDone || x.State == TaskNeedsInput })
}

func writeCandidate(r ExecutionRequest, i int) string {
	if err := os.WriteFile(filepath.Join(r.WorktreePath, "csv"), []byte(fmt.Sprintf("first\n%d\n", i)), 0644); err != nil {
		return err.Error()
	}
	return "plain worker summary"
}

func TestDoneWhenChecksAndMovingReview(t *testing.T) {
	items := []DoneWhenItem{goalItem("csv"), {ID: "test", Text: "CSV test", Check: DoneWhenCheck{Kind: "command", Command: "grep -q '^1$' csv && { echo broken; exit 4; }; test -f csv"}}}
	var calls atomic.Int32
	_, task := runDoneWhen(t, 2, items, func(r ExecutionRequest, i int) string {
		if i == 2 && (!strings.Contains(r.PriorDiagnostic, "broken") || calls.Load() != 0) {
			t.Error("required test did not run first", r.PriorDiagnostic)
		}
		if i == 3 {
			text := r.Instructions + r.PriorDiagnostic
			if !strings.Contains(text, "triggered") || !strings.Contains(text, "checked CSV") || strings.Contains(text, "style") || strings.Contains(text, "no trigger") {
				t.Error(text)
			}
		}
		return writeCandidate(r, i)
	}, func(r ExecutionRequest, i int) string {
		calls.Add(1)
		if strings.Contains(r.Instructions, "VERDICT:") || !strings.Contains(r.Instructions, "plain worker summary") {
			t.Error(r.Instructions)
		}
		if i == 1 {
			return reviewText("not_met", Finding{Kind: "bug", Title: "triggered", File: "csv", Line: 2, Trigger: "export"}, Finding{Kind: "bug", Title: "no trigger", File: "csv"}, Finding{Kind: "note", Title: "style one"}, Finding{Kind: "note", Title: "style two"})
		}
		if !strings.Contains(r.Instructions, "diff_since_previous_candidate") {
			t.Error("missing diff")
		}
		return reviewText("met", Finding{Kind: "bug", File: "csv", Line: 1, Title: fmt.Sprintf("new remark %d", i), Trigger: "open"})
	})
	if task.State != TaskDone || calls.Load() != 2 || task.ReviewRound != 2 || len(task.Findings) != 5 || task.Findings[0].Status != "fixed" || task.Findings[4].Kind != "note" || task.Findings[4].Reason == "" {
		t.Fatal(task.State, task.Reason, task.ReviewRound, task.Findings, task.Checks)
	}
	if slices.Contains(task.Attempts[0].ChangedFiles, "forged") || !slices.Contains(task.Attempts[0].ChangedFiles, "csv") {
		t.Fatal(task.Attempts[0])
	}
}

func TestDoneWhenStops(t *testing.T) {
	for _, mode := range []string{"unchanged", "limit", "returns", "unclear"} {
		t.Run(mode, func(t *testing.T) {
			limit := 4
			if mode == "limit" {
				limit = 1
			}
			var calls atomic.Int32
			s, task := runDoneWhen(t, limit, []DoneWhenItem{goalItem("csv")}, func(r ExecutionRequest, i int) string {
				if mode == "unchanged" {
					i = 1
				}
				return writeCandidate(r, i)
			}, func(r ExecutionRequest, i int) string {
				calls.Add(1)
				if mode == "unclear" {
					return "VERDICT: ACCEPTED"
				}
				if mode == "returns" && i != 2 {
					return reviewText("not_met", Finding{Kind: "bug", Title: "break", File: "csv", Trigger: "run", Line: 2})
				}
				return reviewText("not_met")
			})
			if task.State != TaskNeedsInput || len(task.Decisions) == 0 {
				t.Fatal(task.State)
			}
			d := task.Decisions[len(task.Decisions)-1]
			if mode == "returns" {
				// Two rounds are over. The owner allows one more, and the defect is back.
				if calls.Load() != 2 {
					t.Fatal(calls.Load())
				}
				if _, err := s.ResolveDecision(context.Background(), task.Scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: d.ID, Response: "retry"}); err != nil {
					t.Fatal(err)
				}
				task = waitForTaskState(t, s, task.Scope, task.ID, func(x Task) bool { return x.State == TaskNeedsInput })
				d = task.Decisions[len(task.Decisions)-1]
			}
			if mode == "unclear" {
				if calls.Load() != 2 || d.Kind != "review_unclear" || task.ReviewRound != 0 {
					t.Fatal(d, calls.Load())
				}
				return
			}
			if d.Kind != "review_not_converging" || !slices.Equal(d.Choices, []string{"retry", "accept", "take_over", "cancel"}) {
				t.Fatal(d)
			}
			if mode == "returns" && (calls.Load() != 3 || !strings.Contains(d.Reason, "returned")) || mode == "unchanged" && calls.Load() != 1 {
				t.Fatal(d, calls.Load())
			}
			if mode == "limit" {
				if calls.Load() != 2 {
					t.Fatal(calls.Load())
				}
				if _, err := s.ResolveDecision(context.Background(), task.Scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: d.ID, Response: "retry"}); err != nil {
					t.Fatal(err)
				}
				task = waitForTaskState(t, s, task.Scope, task.ID, func(x Task) bool { return x.State == TaskNeedsInput })
				if calls.Load() != 3 {
					t.Fatal(calls.Load())
				}
				d = task.Decisions[len(task.Decisions)-1]
			}
			restart := NewService(ServiceOptions{Store: s.store, DisableAutoExec: true})
			defer restart.Close()
			a := task.Attempts[len(task.Attempts)-1]
			restart.completeAttempt(task.Scope, task.ID, a.ID, a.NodeID, ExecutionStatus{State: "completed", Summary: reviewText("met")}, "", "")
			got, err := restart.ResolveDecision(context.Background(), task.Scope, task.ID, "owner:alice", ResolveDecisionRequest{DecisionID: d.ID, Response: "accept"})
			if err != nil || got.State != TaskDone || got.ReviewRound != task.ReviewRound || got.DoneWhen[0].Status != "accepted" {
				t.Fatal(err, got.State)
			}
			dec := got.Decisions[len(got.Decisions)-1]
			if dec.ResolvedAt == nil || dec.Actor != "owner:alice" || !slices.Equal(dec.OpenItemIDs, []string{"csv"}) {
				t.Fatal(dec)
			}
		})
	}
}

func TestDoneWhenValidation(t *testing.T) {
	d := goalItem("csv")
	for _, list := range [][]DoneWhenItem{nil, make([]DoneWhenItem, 21), {d, d}, {{Text: "invalid"}}, {{Text: strings.Repeat("é", 501), Check: d.Check}}, {{Text: "invalid", Check: DoneWhenCheck{Kind: "command", Command: "true", RequestID: "proof"}}}} {
		if validateDoneWhen(list, nil) == nil {
			t.Fatal(list)
		}
	}
	valid := reviewText("met")
	for _, msg := range []string{"> " + valid, "````text\n" + valid + "\n````", valid + "\n```lana-review\n{}", reviewText("bogus"), strings.Replace(valid, "csv", "other", 1)} {
		if _, err := parseReview(msg, []DoneWhenItem{d}); err == nil {
			t.Fatal(msg)
		}
	}
	if result, err := parseReview(reviewText("not_met")+"\n"+valid+"\nVERDICT: REJECTED", []DoneWhenItem{d}); err != nil || result.Results[0].Status != "met" {
		t.Fatal(err)
	}
	d.Check = DoneWhenCheck{Kind: "command", Command: "false"}
	if result, err := parseReview(valid, []DoneWhenItem{d}); err != nil || len(result.Results) != 0 {
		t.Fatal("reviewer set command status", err, result.Results)
	}
	s := NewService(ServiceOptions{})
	defer s.Close()
	task := Task{DoneWhen: []DoneWhenItem{{ID: "cmd", Check: DoneWhenCheck{Kind: "command", Command: "missing_binary_xyz"}}, {ID: "proof", Check: DoneWhenCheck{Kind: "evidence", RequestID: "e"}}}}
	if s.checkItems(context.Background(), &task, PlanNode{}, Attempt{}, initTempGitRepo(t), "candidate") || task.DoneWhen[0].Status != "needs_owner" || task.DoneWhen[1].Status != "not_met" {
		t.Fatal(task.DoneWhen)
	}
}

func TestDoneWhenLegacyStoredTask(t *testing.T) {
	ctx := context.Background()
	dir := initTempGitRepo(t)
	scope := Scope{Kind: ScopeProject, ProjectID: "legacy"}
	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, r ExecutionRequest) (ExecutionStatus, error) {
		if !strings.Contains(r.Instructions, "VERDICT: ACCEPTED") {
			t.Error(r.Instructions)
		}
		return ExecutionStatus{State: "completed", Summary: "VERDICT: ACCEPTED"}, nil
	}))
	s := NewService(ServiceOptions{Adapters: reg, Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 2}})})
	defer s.Close()
	board, err := s.EnsureDefaultBoard(ctx, scope.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	task := Task{ID: "legacy", Scope: scope, BoardID: board.ID, ProjectID: scope.ProjectID, Workspace: dir, State: TaskQueued, Revision: 1, PlanRevision: 1, Plan: Plan{Revision: 1, Nodes: []PlanNode{
		{ID: "w", State: NodePassed, Kind: "work", StageID: StageInProgress, CandidateRef: s.workspace.CommitSHA(ctx, dir)},
		{ID: "r", Kind: "review", Role: RoleReviewer, StageID: StageReview, Assignee: "reviewer", State: NodePending, DependsOn: []string{"w"}},
	}}}
	if _, err = s.store.SaveTask(ctx, task, 0, nil, nil); err != nil {
		t.Fatal(err)
	}
	s.DispatchReadyNodes(ctx, scope, task.ID)
	waitForTaskState(t, s, scope, task.ID, func(task Task) bool { return task.State == TaskDone })
}

func TestDoneWhenSelectiveCommandRecheck(t *testing.T) {
	ctx := context.Background()
	dir := initTempGitRepo(t)
	s := NewService(ServiceOptions{DisableAutoExec: true})
	defer s.Close()
	ref := s.workspace.CommitSHA(ctx, dir)
	items := []DoneWhenItem{goalItem("a"), goalItem("b")}
	for i := range items {
		items[i].Check = DoneWhenCheck{Kind: "command", Command: "echo token=secret; test -f README.md"}
	}
	task := Task{Revision: 1, PlanRevision: 1, State: TaskRunning}
	if err := task.replaceDoneWhen(items, "owner", s.now()); err != nil {
		t.Fatal(err)
	}
	if !s.checkItems(ctx, &task, PlanNode{}, Attempt{ID: "first"}, dir, ref) {
		t.Fatal(task.Checks)
	}
	items[1].Check.Command = "test -s README.md"
	if err := task.editDoneWhen(TaskActionRequest{Action: "set_done_when", ExpectedRevision: 1, DoneWhen: items}, "owner", s.now()); err != nil {
		t.Fatal(err)
	}
	if !s.checkItems(ctx, &task, PlanNode{}, Attempt{ID: "second"}, dir, ref) || len(task.Checks) != 3 || task.Checks[2].GateID != "b" || task.Checks[0].Observed != "token=[REDACTED]" || task.Checks[1].Status != "invalidated" {
		t.Fatal(task.Checks)
	}
}

func TestDoneWhenOwnerConfirmation(t *testing.T) {
	d := goalItem("csv")
	d.Check.Kind = "owner"
	s, task := runDoneWhen(t, 1, []DoneWhenItem{d}, writeCandidate, func(ExecutionRequest, int) string { return "```lana-review\n{\"results\":[],\"findings\":[]}\n```" })
	if task.State != TaskNeedsInput || task.DoneWhen[0].Status != "needs_owner" {
		t.Fatal(task.State, task.DoneWhen)
	}
	got, err := s.ResolveDecision(context.Background(), task.Scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: task.Decisions[0].ID, Response: "approve"})
	if err != nil || got.State != TaskDone || got.DoneWhen[0].Status != "accepted" {
		t.Fatal(err, got.State)
	}
}

func TestStructuredReviewPlainSummaryAndDiffStat(t *testing.T) {
	t.Run("passed_1_of_1_with_diff_stat", func(t *testing.T) {
		_, task := runDoneWhen(t, 1, []DoneWhenItem{goalItem("csv")}, writeCandidate, func(ExecutionRequest, int) string {
			return reviewText("met")
		})
		if task.State != TaskDone {
			t.Fatalf("expected TaskDone, got %s (%s)", task.State, task.Reason)
		}
		var revAtt *Attempt
		for i := range task.Attempts {
			if task.Attempts[i].NodeID != "" {
				nIdx := findNodeIndex(task.Plan.Nodes, task.Attempts[i].NodeID)
				if nIdx >= 0 && task.Plan.Nodes[nIdx].Kind == "review" {
					revAtt = &task.Attempts[i]
				}
			}
		}
		if revAtt == nil || revAtt.Summary != "1 of 1 met." {
			t.Fatalf("expected review attempt summary '1 of 1 met.', got %+v", revAtt)
		}
		var revCheck *CheckRecord
		for i := range task.Checks {
			if task.Checks[i].GateID == "independent_review" {
				revCheck = &task.Checks[i]
			}
		}
		if revCheck == nil || revCheck.Observed != "1 of 1 met." {
			t.Fatalf("expected independent_review check Observed '1 of 1 met.', got %+v", revCheck)
		}
		var revNode *PlanNode
		for i := range task.Plan.Nodes {
			if task.Plan.Nodes[i].Kind == "review" {
				revNode = &task.Plan.Nodes[i]
			}
		}
		if revNode == nil || revNode.Reason != "1 of 1 met." {
			t.Fatalf("expected review node Reason '1 of 1 met.', got %+v", revNode)
		}
		raw, _ := json.Marshal(task)
		if strings.Contains(string(raw), "lana-review") {
			t.Fatalf("raw lana-review leaked into task snapshot: %s", raw)
		}
		if len(task.ChangedFiles) == 0 || task.ChangedAdded <= 0 {
			t.Fatalf("expected changed files and positive ChangedAdded, got files=%v +%d -%d", task.ChangedFiles, task.ChangedAdded, task.ChangedDeleted)
		}
	})

	t.Run("partial_met_2_of_3", func(t *testing.T) {
		items := []DoneWhenItem{goalItem("a"), goalItem("b"), goalItem("c")}
		_, task := runDoneWhen(t, 1, items, writeCandidate, func(ExecutionRequest, int) string {
			return "```lana-review\n" + asPrompt(reviewResult{
				Results: []reviewItem{
					{ID: "a", Status: "met", Reason: "ok"},
					{ID: "b", Status: "met", Reason: "ok"},
					{ID: "c", Status: "not_met", Reason: "Titles with commas are split"},
				},
				Findings: []Finding{},
			}) + "\n```"
		})
		var revAtt *Attempt
		for i := range task.Attempts {
			nIdx := findNodeIndex(task.Plan.Nodes, task.Attempts[i].NodeID)
			if nIdx >= 0 && task.Plan.Nodes[nIdx].Kind == "review" {
				revAtt = &task.Attempts[i]
			}
		}
		if revAtt == nil || revAtt.Summary != "2 of 3 met. Titles with commas are split." {
			t.Fatalf("expected '2 of 3 met. Titles with commas are split.', got %+v", revAtt)
		}
		raw, _ := json.Marshal(task)
		if strings.Contains(string(raw), "lana-review") {
			t.Fatalf("raw lana-review leaked into task snapshot: %s", raw)
		}
	})

	t.Run("unparseable_review", func(t *testing.T) {
		svc, task := runDoneWhen(t, 1, []DoneWhenItem{goalItem("csv")}, writeCandidate, func(ExecutionRequest, int) string {
			return "```lana-review\n{\"broken\":true}\n```"
		})
		if task.State != TaskNeedsInput || len(task.Decisions) == 0 {
			t.Fatalf("expected review_unclear decision, got state=%s decisions=%+v", task.State, task.Decisions)
		}
		dec := task.Decisions[len(task.Decisions)-1]
		if !strings.HasPrefix(dec.Reason, "The result of the reviewer is not complete: Supply a results array") || !slices.Equal(dec.Choices, []string{"retry", "accept", "cancel"}) {
			t.Fatalf("question %+v", dec)
		}
		var revAtt *Attempt
		for i := range task.Attempts {
			nIdx := findNodeIndex(task.Plan.Nodes, task.Attempts[i].NodeID)
			if nIdx >= 0 && task.Plan.Nodes[nIdx].Kind == "review" {
				revAtt = &task.Attempts[i]
			}
		}
		if revAtt == nil || !strings.HasPrefix(revAtt.Summary, "The review could not be read.") {
			t.Fatalf("expected review attempt summary prefix 'The review could not be read.', got %+v", revAtt)
		}
		var revCheck *CheckRecord
		for i := range task.Checks {
			if task.Checks[i].GateID == "independent_review" {
				revCheck = &task.Checks[i]
			}
		}
		if revCheck == nil || !strings.HasPrefix(revCheck.Observed, "The review could not be read.") || !strings.HasPrefix(revCheck.Diagnostic, "The review could not be read.") {
			t.Fatalf("expected check Observed/Diagnostic prefix 'The review could not be read.', got %+v", revCheck)
		}
		raw, _ := json.Marshal(task)
		if strings.Contains(string(raw), "lana-review") {
			t.Fatalf("raw lana-review leaked into unparseable task snapshot: %s", raw)
		}
		task, err := svc.ResolveDecision(t.Context(), task.Scope, task.ID, "owner", ResolveDecisionRequest{CommandID: "accept", ExpectedRevision: task.Revision, DecisionID: dec.ID, Response: "accept"})
		if err != nil {
			t.Fatal(err)
		}
		task = waitForTaskState(t, svc, task.Scope, task.ID, func(v Task) bool { return v.State == TaskDone })
		if task.DoneWhen[0].Status != "accepted" {
			t.Fatalf("accepted without a review: %+v", task.DoneWhen)
		}
	})
}
