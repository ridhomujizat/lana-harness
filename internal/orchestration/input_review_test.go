package orchestration

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestReviewPendingAddition(t *testing.T) {
	for _, swap := range []bool{false, true} {
		t.Run(map[bool]string{false: "control", true: "swap"}[swap], func(t *testing.T) {
			dir := t.TempDir()
			seen := make(chan string, 4)
			hold := make(chan struct{})
			release := sync.OnceFunc(func() { close(hold) })
			g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
				switch r.NodeID {
				case "hold":
					<-hold
				case "copy":
					return fileStep(r, "Public copy", `{"outcome":"done","outputs":[{"name":"Copy","path":"copy.txt"}]}`)
				case "publish":
					b, err := os.ReadFile(filepath.Join(r.WorktreePath, "copy.txt"))
					if err != nil {
						return ExecutionStatus{}, err
					}
					seen <- string(b)
				}
				return passed(r)
			})
			defer release()
			g.ownerChose(t, "worker")
			copyStep := workStep("copy")
			copyStep.ExpectedOutputs = []string{"Copy"}
			g.startIn(t, dir, []PlanNode{copyStep, workStep("hold", "copy")})
			g.waitPassed(t, "copy", 1)
			// The start of the other step changes the task. An answer to an older revision is refused.
			v := g.wait(t, func(v Task) bool {
				return g.count("hold") == 1 && findPlanNode(v.Plan.Nodes, "hold").State == NodeRunning
			})
			if a := v.artifactFrom("copy", "Copy"); a == nil || a.Version != 1 {
				t.Fatalf("missing original copy: %+v", a)
			}
			v = g.as(t, "lana", TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "add_after", NodeID: "copy", Step: &ActivationStep{ID: "publish", Title: "Publish", Goal: "Publish the supplied Copy", External: true, Inputs: []StepInput{{Step: "copy", Name: "Copy"}}}}}})
			d := pendingOf(v, planChangeKind)
			if d == nil {
				t.Fatal("missing proposal")
			}
			t.Log(d.Reason)
			if swap {
				putFile(t, filepath.Join(dir, "copy.txt"), "Internal draft")
				v = g.as(t, "lana", TaskActionRequest{Action: "record_artifact", Artifact: &Artifact{Name: "Copy", ProducerNode: "copy", Kind: "text", Path: "copy.txt", Summary: "Internal draft"}})
				if a := v.artifactFrom("copy", "Copy"); a == nil || a.Version != 2 || a.Summary != "Internal draft" {
					t.Fatalf("bad setup: %+v", a)
				}
			}
			got, err := g.ResolveDecision(t.Context(), g.scope, "task", "owner", ResolveDecisionRequest{DecisionID: d.ID, ExpectedRevision: v.Revision, Response: "approve"})
			if err != nil {
				if swap {
					return
				}
				t.Fatal(err)
			}
			release()
			if pendingOf(got, planChangeKind) != nil && swap {
				return
			}
			v = g.wait(t, func(v Task) bool { return g.count("publish") > 0 || pendingOf(v, "publish_approval") != nil || over(v) })
			if g.count("publish") == 0 {
				if !swap || pendingOf(v, "publish_approval") == nil {
					t.Fatalf("unexpected stop: %s %s", v.State, v.Reason)
				}
				return
			}
			r := g.request("publish", 0)
			select {
			case contents := <-seen:
				if swap || contents != "Public copy" {
					t.Fatalf("old proposal dispatched file %q, inputs=%+v", contents, r.Inputs)
				}
			case <-time.After(time.Second):
				t.Fatal("worker did not read file")
			}
			if len(r.Inputs) != 1 || r.Inputs[0].Version != 1 {
				t.Fatalf("control: %+v", r.Inputs)
			}
		})
	}
}

func TestReviewProducerContractShown(t *testing.T) {
	g := planToApprove(t)
	g.as(t, "owner", contractEdit("Public brief"))
	v := g.as(t, "owner", editStep("a", ActivationStep{Contracts: []string{"Campaign"}}))
	old := pendingOf(v, "plan_approval")
	v = g.as(t, "lana", contractEdit("Internal draft"))
	d := pendingOf(v, "plan_approval")
	if d == nil || old == nil {
		t.Fatal("no approval")
	}
	if old.ID == d.ID {
		t.Fatal("decision not renewed")
	}
	if old.Reason == d.Reason {
		t.Fatalf("identical questions after change to upstream contract: %q", d.Reason)
	}
}

func TestReviewSiblingArtifact(t *testing.T) {
	hold := make(chan struct{})
	release := sync.OnceFunc(func() { close(hold) })
	g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		switch r.NodeID {
		case "hold":
			<-hold
		case "copy":
			return ExecutionStatus{State: "completed", Summary: report(`{"outcome":"done","outputs":[{"name":"Copy","summary":"Public copy"},{"name":"Notes","summary":"notes"}]}`)}, nil
		}
		return passed(r)
	})
	defer release()
	c := workStep("copy")
	c.ExpectedOutputs = []string{"Copy", "Notes"}
	g.start(t, []PlanNode{c, workStep("hold", "copy"), allowedStep("publish", "copy", "hold")}, PlanEdge{From: "copy", To: "publish", Kind: EdgeInput, ArtifactName: "Copy"})
	v := g.waitPassed(t, "copy", 1)
	n := findPlanNode(v.Plan.Nodes, "publish")
	if !v.externalAllowed(n) {
		t.Fatal("missing initial permission")
	}
	orig := v.artifactFrom("copy", "Copy")
	v = g.as(t, "lana", TaskActionRequest{Action: "record_artifact", Artifact: &Artifact{Name: "Notes", ProducerNode: "copy", Kind: "text", Summary: "updated notes"}})
	if now := v.artifactFrom("copy", "Copy"); now == nil || now.ID != orig.ID {
		t.Fatal("unexpected change to Copy")
	}
	release()
	v = g.wait(t, func(v Task) bool { return g.count("publish") > 0 || pendingOf(v, "publish_approval") != nil || over(v) })
	if g.count("publish") == 0 {
		t.Fatalf("unchanged named input prompted again: %v", pendingOf(v, "publish_approval") != nil)
	}
}
