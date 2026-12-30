package orchestration

import (
	"context"
	"slices"
	"strings"
	"time"
)

const (
	reviewRepair       = "review_repair"
	maxProgressReviews = 5
)

// Extra rounds need new actionable feedback. A renamed note, a repeated
// rejection, or an unchanged candidate cannot grant another repair.
func (t *Task) newReviewBlocker() bool {
	for _, f := range t.Findings {
		if f.blocks() && f.FirstRound == t.ReviewRound {
			return true
		}
	}
	return false
}

// Ask before opening the worker. No Lead, no extension. The Lead gives
// instructions only. The worker stays behind its question until it is answered.
func (s *Service) planReviewRepair(ctx context.Context, t *Task, review int, a *Attempt, settings ScopeSettings, stages []Stage, events *[]Event, now time.Time) bool {
	if !t.project() || !t.leadAnswers(settings) || t.ReviewRound < 2 || t.ReviewRound >= maxProgressReviews || !t.newReviewBlocker() {
		return false
	}
	idx, issues := t.repairTarget(&t.Plan.Nodes[review])
	if idx < 0 {
		return false
	}
	w := t.Plan.Nodes[idx]
	if w.Assignee == t.Coordinator || w.ProfileID != "" && w.ProfileID == t.Coordinator || t.leadHas(w.ID) {
		return false
	}
	reason := "How should " + w.Title + " address the new review findings? Keep working changes. Name the affected files and a regression check. Do not repeat a failed approach or relax permissions.\n" + capRunes(RedactSensitive(strings.Join(issues, "\n")), 3000)
	d := Decision{ID: newID("dec"), TaskID: t.ID, NodeID: w.ID, AttemptID: a.ID, Kind: workerQuestion, Action: reviewRepair, Reason: reason, Status: "pending", Choices: []string{}, CreatedAt: now, CandidateRef: a.CandidateRef}
	t.Decisions = append(t.Decisions, d)
	if !s.askLead(ctx, t, d.ID) {
		t.Decisions = t.Decisions[:len(t.Decisions)-1]
		return false
	}
	rev := &t.Plan.Nodes[review]
	rev.State, rev.Reason = NodePending, "Waiting for the lead's repair plan"
	*events = append(*events, taskEvent(t.Scope, *t, "question.asked", "system", map[string]any{"node_id": w.ID, "decision_id": d.ID, "action": reviewRepair, "reason": reason}, now))
	return true
}

// reviewForRepair finds the review step and its attempt of a repair question.
func (t *Task) reviewForRepair(d Decision) (int, *Attempt) {
	ai := slices.IndexFunc(t.Attempts, func(a Attempt) bool { return a.ID == d.AttemptID })
	idx := -1
	if ai >= 0 {
		idx = findNodeIndex(t.Plan.Nodes, t.Attempts[ai].NodeID)
	}
	if idx < 0 || t.Plan.Nodes[idx].Kind != "review" {
		idx = slices.IndexFunc(t.Plan.Nodes, func(n PlanNode) bool {
			return n.Kind == "review" && slices.Contains(n.DependsOn, d.NodeID)
		})
	}
	if idx < 0 {
		return -1, nil
	}
	if ai < 0 || t.Attempts[ai].NodeID != t.Plan.Nodes[idx].ID {
		ai = slices.IndexFunc(t.Attempts, func(a Attempt) bool { return a.ID == d.AttemptID && a.NodeID == t.Plan.Nodes[idx].ID })
	}
	if ai < 0 {
		return idx, nil
	}
	return idx, &t.Attempts[ai]
}

// startReviewRepair opens the repair only after the lead gave its plan.
func (t *Task) startReviewRepair(d Decision, stages []Stage, now time.Time) bool {
	idx, att := t.reviewForRepair(d)
	if idx < 0 || att == nil {
		return false
	}
	work, issues := t.repairTarget(&t.Plan.Nodes[idx])
	if work < 0 {
		return false
	}
	t.beginRepair(&t.Plan.Nodes[idx], work, issues, stages, now)
	t.ReviewLimit = max(t.ReviewLimit, t.ReviewRound+1)
	return true
}

// dropReviewRepairFor ends the planning of a repair when a step that its review
// builds on starts again. The findings are about the earlier result, so the held
// step compares its inputs and the review looks at the new one.
func (t *Task) dropReviewRepairFor(stepIDs []string) {
	for i := range t.Decisions {
		d := &t.Decisions[i]
		if d.Action != reviewRepair || !d.open() {
			continue
		}
		review, _ := t.reviewForRepair(*d)
		if review < 0 {
			continue
		}
		before := ancestorNodes(t.Plan, t.Plan.Nodes[review].ID)
		if !slices.ContainsFunc(stepIDs, func(id string) bool { return before[id] }) {
			continue
		}
		d.Status = "invalidated"
		if w := findNodeIndex(t.Plan.Nodes, d.NodeID); w >= 0 && t.Plan.Nodes[w].State == NodePending {
			t.Plan.Nodes[w].Reason, t.Plan.Nodes[w].Recheck = "", true
		}
	}
}

// handOffReviewRepair gives a review repair to the owner when the lead cannot
// plan it. The work step goes back to its passed state; no repair ran.
func (t *Task) handOffReviewRepair(d *Decision, why string, stages []Stage, now time.Time) {
	reason := "The repair limit was reached."
	if why = strings.TrimSpace(why); why != "" {
		reason += " " + why
	}
	d.Status = "invalidated"
	if j := findNodeIndex(t.Plan.Nodes, answerNodeID(d.ID)); j >= 0 && !t.Plan.Nodes[j].State.IsTerminal() {
		t.Plan.Nodes[j].State, t.Plan.Nodes[j].Reason = NodeSkipped, "The question is closed"
		t.dropStepQuestions(func(id string) bool { return id == t.Plan.Nodes[j].ID })
	}
	if i := findNodeIndex(t.Plan.Nodes, d.NodeID); i >= 0 {
		w := &t.Plan.Nodes[i]
		if w.State == NodePending || w.State == NodeNeedsInput {
			w.State, w.Reason = NodePassed, ""
		}
	}
	idx, att := t.reviewForRepair(*d)
	if idx < 0 {
		t.State, t.Reason = TaskQueued, ""
		t.StageID = findStageByKind(stages, StageInProgress, StageInProgress)
		return
	}
	if att == nil {
		att = &Attempt{ID: d.AttemptID, CandidateRef: d.CandidateRef}
	}
	t.askReviewOwner(&t.Plan.Nodes[idx], att, stages, now, "review_not_converging", reason, "retry", "accept", "take_over", "cancel")
}

// Recovery breaks ties within the owner's priority. Aging also promotes
// ordinary work past new interventions so a busy project cannot starve it.
func (t Task) queueUrgency(since, now time.Time) int {
	level := t.urgency(since, now) * 6
	if !since.IsZero() && now.Sub(since) >= agingStep {
		return level + 5
	}
	return level + t.interventionRank()
}

func (t Task) interventionRank() int {
	if t.Scope.Kind != ScopeProject {
		return 0
	}
	rank := 0
	if t.RepairPending {
		rank = 3
	}
	for _, d := range t.Decisions {
		if d.Status != withLead {
			continue
		}
		i := findNodeIndex(t.Plan.Nodes, answerNodeID(d.ID))
		if i < 0 || (t.Plan.Nodes[i].State != NodeQueued && t.Plan.Nodes[i].State != NodePending) {
			continue
		}
		rank = max(rank, t.questionRank(d))
	}
	if rank > 0 && t.riskyFinding() {
		return 5
	}
	return rank
}

func (t Task) riskyFinding() bool {
	return slices.ContainsFunc(t.Findings, func(f Finding) bool { return f.blocks() && (f.Category == "security" || f.Category == "data_loss") })
}

func (t Task) questionRank(d Decision) int {
	if d.Action == verifyCandidate {
		return 1
	}
	if d.Action == reviewRepair && t.riskyFinding() {
		return 5
	}
	children := map[string]bool{}
	for _, n := range t.Plan.Nodes {
		if !n.State.IsTerminal() && slices.Contains(n.DependsOn, d.NodeID) {
			children[n.ID] = true
		}
	}
	for _, e := range t.Plan.Edges {
		if e.From == d.NodeID {
			if i := findNodeIndex(t.Plan.Nodes, e.To); i >= 0 && !t.Plan.Nodes[i].State.IsTerminal() {
				children[e.To] = true
			}
		}
	}
	if len(children) > 1 {
		return 4
	}
	if d.Action == reviewRepair {
		return 3
	}
	return 2
}
