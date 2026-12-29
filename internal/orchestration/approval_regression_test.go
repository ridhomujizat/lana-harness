package orchestration

import (
	"strings"
	"testing"
)

func TestAuditContractViaArtifact(t *testing.T) {
	for _, op := range []string{"record_artifact", "restore_artifact"} {
		t.Run(op, func(t *testing.T) {
			g := planToApprove(t)
			v := g.as(t, "owner", contractEdit("destination B"))
			old := v.contract("Campaign").ID
			v = g.as(t, "owner", contractEdit("destination A"))
			p := cloneJSON(v.Plan)
			p.Nodes[findNodeIndex(p.Nodes, "publish")].Contracts = []string{"Campaign"}
			v = g.as(t, "owner", TaskActionRequest{Action: "revise_plan", Plan: &p})
			asked := pendingOf(v, "plan_approval")
			if asked == nil || !strings.Contains(asked.Reason, "destination A") {
				t.Fatal("setup")
			}
			art := Artifact{ID: old}
			if op == "record_artifact" {
				art = Artifact{Name: "Campaign", Kind: KindContract, Summary: "destination B"}
			}
			v = g.as(t, "owner", TaskActionRequest{Action: op, Artifact: &art})
			if v.contract("Campaign").Summary != "destination B" {
				t.Fatal("unexpected contract")
			}
			d := pendingOf(v, "plan_approval")
			if d == nil || d.ID != asked.ID || !strings.Contains(d.Reason, "destination A") {
				return
			}
			_, err := g.ResolveDecision(t.Context(), g.scope, "task", "owner", ResolveDecisionRequest{DecisionID: d.ID, ExpectedRevision: v.Revision, Response: "approve"})
			if err != nil {
				t.Log(err)
				return
			}
			g.wait(t, func(v Task) bool { return over(v) || g.count("publish") > 0 || pendingOf(v, "publish_approval") != nil })
			if g.count("publish") != 0 {
				t.Errorf("approval showed destination A, dispatched B=%t", strings.Contains(g.request("publish", 0).Instructions, "destination B"))
			}
		})
	}
}
func TestAuditPublishPending(t *testing.T) {
	for _, actor := range []string{"owner", "lana"} {
		t.Run(actor, func(t *testing.T) {
			draft := map[string]any{"contracts": []any{map[string]any{"name": "Campaign", "text": "destination A"}}, "steps": []any{draftStep("publish", map[string]any{"contracts": []string{"Campaign"}, "external": true})}}
			sc := startScenario(t, t.TempDir(), "Prepare the launch", draft, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
				return fileStep(r, r.NodeID, done(r.NodeID))
			})
			v := sc.until(t, func(v Task) bool { return pendingOf(v, "publish_approval") != nil })
			d := pendingOf(v, "publish_approval")
			if !strings.Contains(d.Reason, "destination A") {
				t.Fatal("bad setup")
			}
			v, err := sc.PerformTaskAction(t.Context(), sc.scope, sc.id, actor, contractEdit("destination B"))
			if err != nil {
				t.Log(err)
				return
			}
			if v.contract("Campaign").Summary != "destination B" {
				t.Log("no change")
				return
			}
			q := pendingOf(v, "publish_approval")
			if q == nil || q.ID != d.ID || !strings.Contains(q.Reason, "destination A") {
				t.Log("old approval invalidated")
				return
			}
			_, err = sc.ResolveDecision(t.Context(), sc.scope, sc.id, "owner", ResolveDecisionRequest{DecisionID: d.ID, ExpectedRevision: v.Revision, Response: "approve"})
			if err != nil {
				t.Log(err)
				return
			}
			sc.until(t, func(v Task) bool {
				return over(v) || sc.count("publish") > 0 || pendingOf(v, "publish_approval") != nil
			})
			if sc.count("publish") != 0 {
				t.Errorf("approval showed A while worker got B=%t", strings.Contains(sc.request("publish", 0).Instructions, "destination B"))
			}
		})
	}
}
func TestAuditTermsVisible(t *testing.T) {
	n := externalStep("mail")
	n.Contracts = []string{"Campaign"}
	v := Task{Scope: Scope{Kind: ScopeProject}, Plan: Plan{Nodes: []PlanNode{n}}}
	text := strings.Repeat("Campaign. ", 210) + "Destination B"
	if err := (PlanContract{Name: "Campaign", Text: text}).check(); err != nil {
		t.Fatal(err)
	}
	v.writeContract("Campaign", text, v.CreatedAt)
	if !strings.Contains(v.externalAction(n), "Destination B") {
		t.Error("last term not shown in authorization prompt")
	}
}
