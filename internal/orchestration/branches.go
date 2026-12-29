package orchestration

import (
	"slices"
	"strings"
	"time"
)

// taskWide tells whether a pending decision holds every step of a task. All
// other decisions are about one step, and the rest of the graph goes on.
func (d Decision) taskWide() bool {
	return d.NodeID == "" && d.Kind != "plan_change" || d.Kind == ownerTakeover || d.Kind == "plan_approval" || d.Kind == "budget_exhausted"
}

// holds reports whether a decision holds the whole task. A missing agent does so
// only before the first step: later it concerns just the steps that need it.
func (t *Task) holds(d Decision) bool {
	return d.taskWide() && (d.Kind != stageAssignment || !t.started())
}

// started reports whether a work or review step has run.
func (t *Task) started() bool {
	return slices.ContainsFunc(t.Attempts, func(a Attempt) bool {
		i := findNodeIndex(t.Plan.Nodes, a.NodeID)
		return i >= 0 && (t.Plan.Nodes[i].Kind == "work" || t.Plan.Nodes[i].Kind == "review")
	})
}

// waitsForAgent reports whether an open question asks who does the step.
func (t *Task) waitsForAgent(nodeID string) bool {
	return slices.ContainsFunc(t.Decisions, func(d Decision) bool {
		return d.Kind == stageAssignment && d.Status == "pending" && slices.ContainsFunc(d.Missing, func(m MissingAssignment) bool { return slices.Contains(m.NodeIDs, nodeID) })
	})
}

// heldByOwner returns a pending decision that holds the whole task.
func (t *Task) heldByOwner() *Decision {
	for i := range t.Decisions {
		if d := &t.Decisions[i]; d.Status == "pending" && t.holds(*d) {
			return d
		}
	}
	return nil
}

// stepAsks returns a pending decision about one step.
func (t *Task) stepAsks() *Decision {
	for i := range t.Decisions {
		if d := &t.Decisions[i]; d.Status == "pending" && !t.holds(*d) && d.Kind != "plan_change" {
			return d
		}
	}
	return nil
}

// running reports whether an attempt of the task still works.
func (t *Task) running() bool {
	return slices.ContainsFunc(t.Attempts, func(a Attempt) bool { return a.State == "running" || a.State == "queued" || a.State == "canceling" })
}

// canGoOn reports whether some step runs or can start without the owner.
func (t *Task) canGoOn() bool {
	own := *t
	own.DependsOnTasks = nil // They were done before the first step.
	for _, n := range t.Plan.Nodes {
		switch n.State {
		case NodeRunning, NodeReviewing:
			return true
		case NodePending, NodeQueued:
			if ready, _ := EvaluateNodeReadiness(own, n.ID, nil); ready {
				return true
			}
		}
	}
	return false
}

// syncBranches keeps a Project task going while only some of its steps wait for
// the owner. The task then shows in Need You and still runs. It stops when
// nothing is left that could go on.
func (t *Task) syncBranches(stages []Stage, now time.Time) {
	if t.State == TaskTodo || t.heldByOwner() != nil {
		return
	}
	needYou := findStageByKind(stages, StageNeedYou, StageNeedYou)
	inProgress := findStageByKind(stages, StageInProgress, StageInProgress)
	if t.ReturnStageID == needYou {
		t.ReturnStageID = inProgress // Two steps asked, one after the other.
	}
	if d := t.stepAsks(); d != nil {
		if t.StageID != needYou {
			t.ReturnStageID, t.StageID = t.StageID, needYou
		}
		switch {
		case !t.canGoOn():
			t.State, t.Reason = TaskNeedsInput, d.Reason
			t.renewWaits()
		case t.State == TaskNeedsInput:
			t.State, t.Reason = TaskQueued, ""
			if t.running() {
				t.State = TaskRunning
			}
		}
		return
	}
	if t.StageID == needYou && (t.State == TaskQueued || t.State == TaskRunning || t.State == TaskReviewing) {
		t.StageID = inProgress
		if t.ReturnStageID != "" && stageExists(stages, t.ReturnStageID) {
			t.StageID = t.ReturnStageID
		}
		t.ReturnStageID = ""
	}
}

// renewWaits says again what the pending steps wait for. Nothing is dispatched
// while the whole task waits, so an old reason would stay.
func (t *Task) renewWaits() {
	own := *t
	own.DependsOnTasks = nil
	for i := range t.Plan.Nodes {
		n := &t.Plan.Nodes[i]
		if n.State != NodePending || !strings.HasPrefix(n.Reason, "waiting for ") {
			continue
		}
		if ready, why := EvaluateNodeReadiness(own, n.ID, nil); !ready {
			n.Reason = why
		}
	}
}

// reviewAsks reports whether an open decision about a review covers the step.
// Nobody repairs reviewed work past the limit before the owner decides.
func (t *Task) reviewAsks(nodeID string) bool {
	if !t.project() {
		return false
	}
	return slices.ContainsFunc(t.Decisions, func(d Decision) bool {
		if d.Status != "pending" || d.NodeID == "" || d.NodeID == nodeID {
			return false
		}
		i := findNodeIndex(t.Plan.Nodes, d.NodeID)
		return i >= 0 && t.Plan.Nodes[i].Kind == "review" && ancestorNodes(t.Plan, d.NodeID)[nodeID]
	})
}
