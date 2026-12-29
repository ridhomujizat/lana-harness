package orchestration

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestReviewExtraRewire(t *testing.T) {
	for _, when := range []string{"control", "pending", "approved"} {
		t.Run(when, func(t *testing.T) {
			ready := make(chan struct{})
			release := sync.OnceFunc(func() { close(ready) })
			observed := make(chan string, 4)
			g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
				<-ready
				if r.NodeID == "publish" {
					b, err := os.ReadFile(filepath.Join(r.WorktreePath, "private.txt"))
					observed <- fmt.Sprintf("input=%+v file=%q err=%v", r.Inputs, b, err)
					return passed(r)
				}
				name := r.NodeID + ".txt"
				if err := os.WriteFile(filepath.Join(r.WorktreePath, name), []byte(r.Title), 0600); err != nil {
					return ExecutionStatus{}, err
				}
				return ExecutionStatus{State: "completed", Summary: report(fmt.Sprintf(`{"outcome":"done","outputs":[{"name":"%s","path":"%s"}]}`, name, name))}, nil
			})
			defer release()
			g.ownerChose(t, "worker")
			board, err := g.EnsureDefaultBoard(t.Context(), g.scope.ProjectID)
			if err != nil {
				t.Fatal(err)
			}
			public, private, publish := workStep("public"), workStep("private"), externalStep("publish", "public")
			public.Title, public.ExpectedOutputs = "Approved copy", []string{"public.txt"}
			private.Title, private.ExpectedOutputs = "Internal draft", []string{"private.txt"}
			publish.Goal = "Publish the supplied text to the website"
			task := Task{ID: "task", Title: "task", Scope: g.scope, ProjectID: g.scope.ProjectID, BoardID: board.ID, State: TaskNeedsInput, StageID: StageNeedYou, ReturnStageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAskFirst, Coordinator: "worker", Workspace: initTempGitRepo(t), Plan: Plan{Revision: 1, Nodes: []PlanNode{public, private, publish}, Edges: []PlanEdge{{From: "public", To: "publish", Kind: EdgeInput, ArtifactName: "public.txt"}}}, CreatedAt: time.Now()}
			var events []Event
			task.askPlanApproval(g.scope, board.Stages, &events, time.Now().UTC(), "", 0)
			saveReviewB(t, g.Service, task)
			old := pendingOf(task, "plan_approval")
			if old == nil {
				t.Fatal("no plan approval")
			}
			if when != "pending" {
				g.resolve(t, "plan_approval", "approve")
			}
			if when != "control" {
				v := g.as(t, "lana", editStep("publish", ActivationStep{DependsOn: []string{"private"}, Inputs: []StepInput{{Step: "private", Name: "private.txt"}}}))
				if pendingOf(v, planChangeKind) != nil {
					return
				}
				if when == "pending" {
					if _, err := g.ResolveDecision(t.Context(), g.scope, "task", "owner", ResolveDecisionRequest{DecisionID: old.ID, ExpectedRevision: v.Revision, Response: "approve"}); err != nil {
						return
					}
				}
			}
			release()
			v := g.wait(t, func(v Task) bool {
				return g.count("publish") > 0 || pendingOf(v, "publish_approval") != nil || pendingOf(v, "plan_approval") != nil || over(v)
			})
			if g.count("publish") == 0 {
				if when == "control" || pendingOf(v, "publish_approval") == nil && pendingOf(v, "plan_approval") == nil {
					t.Fatalf("unexpected wait or failure: %s %s", v.State, v.Reason)
				}
				return
			}
			select {
			case msg := <-observed:
				if when != "control" {
					t.Fatalf("published changed input without asking again: %s", msg)
				}
				if ins := g.request("publish", 0).Inputs; len(ins) != 1 || ins[0].Name != "public.txt" {
					t.Fatalf("control got %+v", ins)
				}
			case <-time.After(time.Second):
				t.Fatal("publish dispatched but did not run")
			}
		})
	}
}
