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
	t.beginRepair(&t.Plan.Nodes[review], idx, issues, stages, now)
	t.Plan.Nodes[idx].Reason = leadReads
	t.ReviewLimit = max(t.ReviewLimit, t.ReviewRound+1)
	*events = append(*events, taskEvent(t.Scope, *t, "question.asked", "system", map[string]any{"node_id": w.ID, "decision_id": d.ID, "action": reviewRepair, "reason": reason}, now))
	return true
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
