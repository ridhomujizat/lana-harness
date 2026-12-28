package orchestration

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// A step that acts outside the project, such as publishing or sending, starts
// only after the owner allowed exactly that step. The approval mode never does
// that by itself: Full auto works within what the owner already allowed.

// externalText identifies what the owner allows. Other words need another answer.
func (n PlanNode) externalText() string {
	return textDigest(strings.Join([]string{n.Title, n.Goal, n.Instructions}, "\n"))
}

// allowExternal records that the owner allowed the steps as they are now. Without
// ids it covers the whole plan.
func (t *Task) allowExternal(ids []string) {
	for i := range t.Plan.Nodes {
		if n := &t.Plan.Nodes[i]; t.project() && n.SideEffectRisk && (ids == nil || slices.Contains(ids, n.ID)) {
			n.ExternalAllowed = n.externalText()
		}
	}
}

// ownExternal lists the external steps that an edit of the owner added or worded.
func ownExternal(before, after Plan) []string {
	ids := []string{}
	for _, n := range after.Nodes {
		if old := findPlanNodeByID(before, n.ID); n.SideEffectRisk && (!old.SideEffectRisk || old.externalText() != n.externalText()) {
			ids = append(ids, n.ID)
		}
	}
	return ids
}

func externalGate(n PlanNode) string { return "external:" + n.externalText() }

// externalAllowed reports whether the owner allowed the step, in the plan, with
// the approval right before it or with its own question.
func (t *Task) externalAllowed(n PlanNode) bool {
	return !t.project() || !n.SideEffectRisk || n.ExternalAllowed == n.externalText() || slices.ContainsFunc(t.Decisions, func(d Decision) bool {
		return d.Kind == "publish_approval" && d.NodeID == n.ID && d.GateID == externalGate(n) && d.Status == "resolved" && d.Resolution == "approve"
	})
}

// allowAnswered records what an approval of the owner allows: all steps of an
// approved plan, or the external steps that start right after an approved one. It
// counts for the plan of that moment, so nobody can move a step behind it later.
func (t *Task) allowAnswered(d Decision) {
	switch {
	case d.Kind == "plan_approval":
		t.allowExternal(nil)
	case d.Kind == "gate_approval" && d.NodeID != "":
		ids := []string{}
		for _, n := range t.Plan.Nodes {
			if slices.Contains(n.DependsOn, d.NodeID) || slices.ContainsFunc(t.Plan.Edges, func(e PlanEdge) bool { return e.From == d.NodeID && e.To == n.ID }) {
				ids = append(ids, n.ID)
			}
		}
		t.allowExternal(ids)
	}
}

// asksExternal reports whether the owner has not answered yet.
func (t *Task) asksExternal(nodeID string) bool {
	return slices.ContainsFunc(t.Decisions, func(d Decision) bool {
		return d.Kind == "publish_approval" && d.NodeID == nodeID && d.Status == "pending"
	})
}

// askExternal asks the owner before a step acts outside the project. Only this
// step and the steps behind it wait. It reports whether the step has to wait.
func (t *Task) askExternal(n *PlanNode, events *[]Event, now time.Time) bool {
	if t.externalAllowed(*n) {
		return false
	}
	reason := fmt.Sprintf("%q acts outside the project and starts only after your approval", n.Title)
	if goal := strings.TrimSpace(n.Goal); goal != "" {
		reason += ": " + capRunes(goal, 600)
	}
	d := Decision{
		ID: newID("dec"), TaskID: t.ID, NodeID: n.ID, GateID: externalGate(*n), Kind: "publish_approval", Action: "allow_external", Reason: reason,
		Choices: []string{"approve", "cancel"}, Status: "pending", CreatedAt: now,
	}
	t.Decisions = append(t.Decisions, d)
	n.State, n.Reason, n.QueuedAt = NodePending, waitsForOwner, nil
	*events = append(*events, taskEvent(t.Scope, *t, "decision.requested", "system", map[string]any{"decision_id": d.ID, "node_id": n.ID, "kind": d.Kind, "reason": d.Reason}, now))
	return true
}

const waitsForOwner = "waiting for your approval to act outside the project"

// outcomeUnknown reports whether nobody knows yet if the external action of a
// step happened.
func (t *Task) outcomeUnknown(nodeID string) bool {
	return slices.ContainsFunc(t.Decisions, func(d Decision) bool {
		return d.Kind == "reconcile_uncertain" && d.NodeID == nodeID && d.Status == "pending"
	})
}

// keepsUnknownOutcomes refuses a change that would run an external action again,
// or forget it, before the owner said whether it happened.
func (t *Task) keepsUnknownOutcomes(c planChange) error {
	for _, n := range t.Plan.Nodes {
		touched := slices.Contains(c.changed, n.ID) || slices.Contains(c.removed, n.ID) || slices.Contains(c.redo, n.ID)
		dropped := n.SideEffectRisk && slices.Contains(c.stopped, n.ID) && (slices.Contains(c.removed, n.ID) || slices.Contains(c.skipped, n.ID))
		if touched && t.outcomeUnknown(n.ID) {
			return codedErr(ErrControlConflict, "outcome_unknown", fmt.Sprintf("Nobody knows yet whether %q acted outside the project. The owner answers that first, then the step can change.", n.Title), map[string]any{"node_id": n.ID})
		}
		if dropped {
			return codedErr(ErrControlConflict, "outcome_unknown", fmt.Sprintf("%q is acting outside the project right now. Stop it first, then say whether it happened.", n.Title), map[string]any{"node_id": n.ID})
		}
	}
	return nil
}
