package orchestration

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// unapproved returns the owner approval that a finished step still needs.
func (t Task) unapproved(n PlanNode) (StageGate, bool) {
	if n.State != NodePassed {
		return StageGate{}, false
	}
	for _, g := range n.Checks {
		if g.Kind == "human_approval" && g.Required && !gateSatisfied(t, n.ID, n.CandidateRef, g) {
			return g, true
		}
	}
	return StageGate{}, false
}

// askStepApproval holds the task when a finished step needs the owner before
// the steps after it may start. It reports whether the task waits.
func (t *Task) askStepApproval(stages []Stage, events *[]Event, now time.Time) bool {
	waits := false
	for _, n := range t.Plan.Nodes {
		g, ok := t.unapproved(n)
		if !ok {
			continue
		}
		reason := fmt.Sprintf("%s is finished. The next step starts after your approval: %s", n.Title, g.Name)
		asked := false
		for _, d := range t.Decisions {
			asked = asked || d.Status == "pending" && d.Kind == "gate_approval" && d.NodeID == n.ID
		}
		if !asked {
			dec := Decision{
				ID: newID("dec"), TaskID: t.ID, NodeID: n.ID, GateID: g.ID, Kind: "gate_approval", Action: "approve_gate", Reason: reason,
				CandidateRef: n.CandidateRef, Choices: []string{"approve", "reject", "cancel"}, Status: "pending", CreatedAt: now,
			}
			t.Decisions = append(t.Decisions, dec)
			*events = append(*events, taskEvent(t.Scope, *t, "decision.requested", "system", map[string]any{"decision_id": dec.ID, "kind": dec.Kind, "reason": reason}, now))
		}
		waits = true
		if t.project() && t.canGoOn() {
			continue // Only the steps after it wait.
		}
		if t.State != TaskNeedsInput {
			t.ReturnStageID = t.StageID
		}
		t.State = TaskNeedsInput
		t.StageID = findStageByKind(stages, StageNeedYou, StageNeedYou)
		t.Reason = reason
		if !t.project() {
			return true
		}
	}
	return waits && (!t.project() || !t.canGoOn())
}

// stepStopped asks how a stopped step goes on.
const stepStopped = "step_stopped"

func (t *Task) askStoppedStep(a Attempt, byOwner bool, now time.Time) {
	who := "The agent"
	if byOwner {
		who = "You"
	}
	title := a.NodeID
	if i := findNodeIndex(t.Plan.Nodes, a.NodeID); i >= 0 && t.Plan.Nodes[i].Title != "" {
		title = t.Plan.Nodes[i].Title
	}
	t.Decisions = append(t.Decisions, Decision{
		ID: newID("dec"), TaskID: t.ID, NodeID: a.NodeID, AttemptID: a.ID, Kind: stepStopped, Action: stepStopped,
		Reason:  who + " stopped this step: " + title + ". Nothing runs until you choose.",
		Choices: []string{"retry", "reject", "cancel"}, Status: "pending", CreatedAt: now,
	})
}

// dropStepQuestions ends the open questions about steps that start again, go
// on without the answer or are gone. A takeover ends only when it is given back.
func (t *Task) dropStepQuestions(about func(nodeID string) bool) {
	for i := range t.Decisions {
		if d := &t.Decisions[i]; d.open() && d.NodeID != "" && d.Kind != ownerTakeover && about(d.NodeID) {
			d.Status = "invalidated"
		}
	}
}

// ownerQuestionAbout returns the open question to the owner about a step.
func (t *Task) ownerQuestionAbout(nodeID string) *Decision {
	for i := range t.Decisions {
		if d := &t.Decisions[i]; d.Status == "pending" && d.NodeID == nodeID {
			return d
		}
	}
	return nil
}

// reworkStep sends a finished step back with the owner's note.
func (t *Task) reworkStep(n *PlanNode, note string, now time.Time) {
	InvalidateEvidenceForNode(t, n.ID, now)
	if note = strings.TrimSpace(note); note == "" {
		note = "The owner asked for changes to this result."
	}
	n.RetryNote = capRunes(RedactSensitive(note), 8000)
	if n.CandidateRef != "" {
		n.ResumeRef = n.CandidateRef
	}
	n.State = NodePending
	n.Reason = ""
	t.State = TaskQueued
	t.StageID = n.StageID
	t.ReturnStageID = ""
	t.Reason = ""
}

// reassign gives the step to another agent and forgets the tool, model and
// account of the earlier one. The step stays on its laptop.
func (n *PlanNode) reassign(choice string, stages []Stage) {
	n.ChoiceID, n.Pinned, n.Recheck = choice, true, false
	n.ProfileID, n.ProviderID, n.ModelID, n.Effort = choice, "", "", ""
	n.AccountRef, n.AccountLabel, n.AssignmentReason = "", "", ""
	for _, st := range stages {
		if rp := st.RolePolicies[executionRole(*n)]; st.ID == n.StageID && rp != nil && slices.ContainsFunc(rp.Choices, func(c StageChoice) bool { return c.ID == choice }) {
			n.ProfileID = "" // The stage knows the profile and model of this choice.
		}
	}
}
