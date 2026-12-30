package orchestration

import (
	"context"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
)

// dropReviewQuestions closes the open questions about earlier reviews of a
// step. A new review, a new question or an answer makes them outdated.
func (t *Task) dropReviewQuestions(nodeID string) {
	for i := range t.Decisions {
		d := &t.Decisions[i]
		if d.Status != "pending" || d.NodeID != nodeID {
			continue
		}
		switch d.Kind {
		case "review_unclear", "review_not_converging", "done_when_owner", ownerTakeover:
			d.Status = "invalidated"
		}
	}
}

func (t *Task) askReviewOwner(n *PlanNode, a *Attempt, stages []Stage, now time.Time, kind, reason string, choices ...string) {
	n.State = NodeNeedsInput
	n.Reason = reason
	t.State = TaskNeedsInput
	t.Reason = reason
	t.ReturnStageID = t.StageID
	t.StageID = findStageByKind(stages, StageNeedYou, StageNeedYou)
	t.CandidateRef = a.CandidateRef
	t.CandidateWorktree = a.WorktreePath
	t.dropReviewQuestions(n.ID)
	d := Decision{ID: newID("dec"), TaskID: t.ID, NodeID: n.ID, AttemptID: a.ID, Kind: kind, Action: kind, Reason: reason, Choices: choices, Status: "pending", CandidateRef: a.CandidateRef, CreatedAt: now}
	for _, item := range t.DoneWhen {
		if kind == "done_when_owner" {
			if item.Status == "needs_owner" {
				d.OpenItemIDs = append(d.OpenItemIDs, item.ID)
			}
			continue
		}
		if item.Status != "met" && item.Status != "accepted" {
			d.OpenItemIDs = append(d.OpenItemIDs, item.ID)
		}
	}
	t.Decisions = append(t.Decisions, d)
}

func (t *Task) queueRepair(n *PlanNode, stages []Stage, now time.Time) bool {
	idx, issues := t.repairTarget(n)
	if idx < 0 {
		return false
	}
	t.beginRepair(n, idx, issues, stages, now)
	return true
}

// Compiler locations are routing hints only. Never execute text in diagnostics.
var failureLocation = regexp.MustCompile(`(?:^|\s)(?:\./)?([a-zA-Z0-9_][a-zA-Z0-9_./-]*\.[a-zA-Z0-9]+):[0-9]+`)

func (t *Task) diagnosticOwner(n *PlanNode, issues []string) string {
	owner := ""
	for _, issue := range issues {
		matches := failureLocation.FindAllStringSubmatch(issue, -1)
		if len(matches) == 0 {
			return ""
		}
		for _, loc := range matches {
			if path.Clean(loc[1]) != loc[1] {
				return ""
			}
			found := ""
			for _, w := range t.Plan.Nodes {
				if w.Kind != "work" || w.State != NodePassed || !slices.Contains(n.DependsOn, w.ID) || len(InspectScope([]string{loc[1]}, w.ScopePaths)) != 0 {
					continue
				}
				if w.SideEffectRisk || len(w.ScopePaths) == 0 || found != "" {
					return ""
				}
				found = w.ID
			}
			if found == "" || owner != "" && owner != found {
				return ""
			}
			owner = found
		}
	}
	return owner
}

func (t *Task) repairTarget(n *PlanNode) (int, []string) {
	target := ""
	var issues []string
	for i := len(t.Attempts) - 1; i >= 0; i-- {
		if t.Attempts[i].NodeID == n.ID {
			issues = failedReviewGates(t, n, t.Attempts[i].ID)
			break
		}
	}
	for _, d := range t.DoneWhen {
		if d.Status == "not_met" {
			issues = append(issues, d.Text+": "+d.Reason)
			if target == "" {
				target = d.NodeID
			}
		}
	}
	var files []string
	for _, f := range t.blockers() {
		issues = append(issues, asPrompt(f))
		if f.File != "" {
			files = append(files, f.File)
		}
	}
	if target == "" && len(files) == 0 && t.project() {
		target = t.diagnosticOwner(n, issues)
	}
	if w := t.reworkTarget(files); target == "" && w != nil && len(files) > len(InspectScope(files, w.ScopePaths)) && slices.Contains(n.DependsOn, w.ID) {
		target = w.ID // One of several parallel steps, whose own files need the repair.
	}
	idx := -1
	for i, w := range t.Plan.Nodes {
		if w.Kind != "work" || w.State == NodeSkipped || t.project() && w.SideEffectRisk {
			continue // Nothing repairs an action that already went out.
		}
		if w.ID == target {
			idx = i
			break
		}
		if idx < 0 || slices.Contains(n.DependsOn, w.ID) {
			idx = i
		}
	}
	return idx, issues
}

// repairGroups reopens independent, already approved work steps together
// when each defect has exactly one owner. Unscoped failures stay together.
func (t *Task) repairGroups(review PlanNode, issues []string) map[int][]string {
	blockers := t.blockers()
	if !t.project() || len(blockers) < 2 || len(issues) != len(blockers) || len(review.DependsOn) < 2 {
		return nil
	}
	groups := map[int][]string{}
	for _, f := range blockers {
		owner := -1
		if f.File == "" {
			return nil
		}
		for i, w := range t.Plan.Nodes {
			if w.Kind != "work" || w.State != NodePassed || !slices.Contains(review.DependsOn, w.ID) || len(InspectScope([]string{f.File}, w.ScopePaths)) > 0 {
				continue
			}
			if w.SideEffectRisk || owner >= 0 || len(w.ScopePaths) == 0 {
				return nil
			}
			owner = i
		}
		if owner < 0 {
			return nil
		}
		groups[owner] = append(groups[owner], asPrompt(f))
	}
	for i := range groups {
		before := ancestorNodes(t.Plan, t.Plan.Nodes[i].ID)
		for j := range groups {
			if i != j && before[t.Plan.Nodes[j].ID] {
				return nil
			}
		}
	}
	return groups
}

func (t *Task) beginRepair(n *PlanNode, idx int, issues []string, stages []Stage, now time.Time) {
	groups := t.repairGroups(*n, issues)
	if len(groups) < 2 {
		groups = map[int][]string{idx: issues}
	}
	for i := range t.Plan.Nodes {
		part, ok := groups[i]
		if !ok {
			continue
		}
		w := &t.Plan.Nodes[i]
		if len(groups) == 1 {
			w.ScopePaths = repairScope(t.Plan, *w)
		}
		InvalidateEvidenceForNode(t, w.ID, now)
		w.RetryCount++
		w.State = NodePending
		w.Reason = "Repair unmet items and open findings"
		t.Checks = append(t.Checks, CheckRecord{ID: newID("chk"), TaskID: t.ID, NodeID: w.ID, Kind: "agent_review", Name: "review_feedback", Reviewer: n.Assignee, Status: "failed", CandidateRef: w.CandidateRef, Diagnostic: strings.Join(part, "\n"), CreatedAt: now})
	}
	n.State = NodePending
	n.Reason = "Waiting for repair"
	t.RepairPending = true
	t.RepairCount++
	t.State = TaskQueued
	t.Reason = ""
	t.StageID = findStageByKind(stages, StageInProgress, StageInProgress)
}

// leaveRepairFor ends the repair when the owner writes new work for a step that
// the review builds on. The step then gets that work, not only the open findings,
// and one more repair may follow the next review.
func (t *Task) leaveRepairFor(stepIDs []string) {
	for _, n := range t.Plan.Nodes {
		before := ancestorNodes(t.Plan, n.ID)
		if n.Kind != "review" || !slices.ContainsFunc(stepIDs, func(id string) bool { return before[id] }) {
			continue
		}
		for i := range t.Decisions {
			if d := &t.Decisions[i]; d.Status == "pending" && d.Kind == "review_not_converging" && d.NodeID == n.ID {
				d.Status = "invalidated"
			}
		}
		if t.RepairPending || t.RepairCount > 0 && t.RepairCount >= t.ReviewLimit-1 {
			t.RepairPending = false
			t.ReviewLimit = max(t.ReviewLimit, t.RepairCount+2)
		}
	}
}

// maxAutoReviews is the base allowance before a new finding needs a Lead plan.
const maxAutoReviews = 2

// reviewsUsed reports whether the next review is for the owner to ask. Each
// answer to that question allows one more. A failed check is no review.
func (t *Task) reviewsUsed() bool {
	allowed := maxAutoReviews
	for _, d := range t.Decisions {
		if d.Status != "pending" && (d.Status != "invalidated" || ownerAction(d.Actor)) && (d.Kind == "review_not_converging" || d.Kind == ownerTakeover) {
			allowed++
		}
	}
	return t.project() && t.ReviewRound >= allowed
}

// repairScope adds the files of the steps that w builds on. The review covers
// their work too, and w holds it.
func repairScope(plan Plan, w PlanNode) []string {
	scope := slices.Clone(w.ScopePaths)
	if len(scope) == 0 {
		return nil // It may change every file already.
	}
	before := ancestorNodes(plan, w.ID)
	for _, n := range plan.Nodes {
		if n.Kind != "work" || n.State == NodeSkipped || n.ID == w.ID || !before[n.ID] {
			continue
		}
		if len(n.ScopePaths) == 0 {
			return nil
		}
		for _, p := range n.ScopePaths {
			if !slices.Contains(scope, p) {
				scope = append(scope, p)
			}
		}
	}
	return scope
}

func rejectedEvidenceReason(t *Task) string {
	var parts []string
	for _, d := range t.DoneWhen {
		if d.Status == "not_met" && strings.TrimSpace(d.Reason) != "" {
			parts = append(parts, d.Reason)
		}
	}
	for _, f := range t.blockers() {
		if strings.TrimSpace(f.Title) != "" {
			parts = append(parts, f.Title)
		}
		if strings.TrimSpace(f.Trigger) != "" {
			parts = append(parts, f.Trigger)
		}
	}
	return strings.Join(parts, "\n")
}

// Called under the same attempt fence and transaction as normal completion.
// A passing result continues through the existing gate and Git finalization.
func (s *Service) finishReview(ctx context.Context, t *Task, nIdx int, a *Attempt, settings ScopeSettings, stages []Stage, now time.Time, events *[]Event) (passed, dispatch bool) {
	n := &t.Plan.Nodes[nIdx]
	rawSummary, failure := a.Summary, a.Error
	a.State = "failed"
	a.ReconciliationStatus = "reconciled"
	if a.ReviewStale {
		a.Summary = "Review superseded by newer changes."
		a.State = "superseded"
		n.State = NodePending
		t.State = TaskQueued
		return false, true
	}
	stop := func(reason string) (bool, bool) {
		t.askReviewOwner(n, a, stages, now, "review_not_converging", reason, "retry", "accept", "take_over", "cancel")
		return false, false
	}
	if t.RepairPending && s.sameCandidate(t.Workspace, t.PreviousCandidate, a.CandidateRef) {
		a.Summary = "The repair left the candidate unchanged."
		t.RepairPending = false
		return stop("The repair left the candidate unchanged.")
	}
	failed := len(failedReviewGates(t, n, a.ID)) > 0
	for i := range t.DoneWhen {
		d := &t.DoneWhen[i]
		if !d.Check.runtimeCommand() && d.Check.Kind != "evidence" {
			continue
		}
		if d.Status == "needs_owner" || d.Status == "open" || d.CandidateRef != a.CandidateRef {
			d.Status = "needs_owner"
			a.Summary = RedactSensitive(reviewOutcomeSummary(t))
			t.askReviewOwner(n, a, stages, now, "done_when_owner", d.Text+": "+d.Reason, "retry", "cancel")
			return false, false
		}
		failed = failed || d.Status == "not_met"
	}
	var verification []string
	reviewed := false
	returned := false
	if !failed {
		result, err := parseReview(rawSummary, t.DoneWhen)
		if err != nil {
			summary := RedactSensitive(unreadableReviewSummary(err))
			if failure != "" {
				summary = "The review could not be read. " + ensureSentence(failure)
			}
			a.Summary = summary
			a.Error = summary
			t.Checks = append(t.Checks, CheckRecord{ID: newID("chk"), TaskID: t.ID, NodeID: n.ID, AttemptID: a.ID, GateID: "independent_review", Kind: "agent_review", Name: n.Title, Reviewer: n.Assignee, Status: "failed", CandidateRef: a.CandidateRef, Observed: summary, Diagnostic: summary, CreatedAt: now})
			if n.RetryCount == 0 {
				if failure == "" && a.CandidateRef != "" && len(rawSummary) <= 24000 {
					id := a.ID
					s.reviewDrafts.Store(id, RedactSensitive(strings.TrimSpace(rawSummary)))
					time.AfterFunc(10*time.Minute, func() { s.reviewDrafts.Delete(id) })
				}
				n.RetryCount++
				n.State = NodePending
				n.Reason = summary
				t.State = TaskQueued
				return false, true
			}
			t.askReviewOwner(n, a, stages, now, "review_unclear", unreadableReviewQuestion(rawSummary, failure, err), "retry", "accept", "cancel")
			return false, false
		}
		n.RetryCount = 0
		reviewed = true
		t.ReviewRound++
		for _, r := range result.Results {
			for i := range t.DoneWhen {
				d := &t.DoneWhen[i]
				if d.ID == r.ID {
					if r.Status == "needs_verification" {
						verification = append(verification, d.Text+" — "+r.Reason)
						r.Status = "open" // Only another review can mark this item met.
					}
					d.Status = r.Status
					d.Reason = r.Reason
					d.CandidateRef = a.CandidateRef
				}
			}
		}
		t.syncDoneWhen()
		returned = s.mergeFindings(t, result.Findings, t.Workspace, a.CandidateRef)
	}
	a.Summary = RedactSensitive(reviewOutcomeSummary(t))
	t.RepairPending = false
	t.PreviousCandidate = a.CandidateRef
	needsOwner := false
	for _, d := range t.DoneWhen {
		failed = failed || d.Status == "not_met"
		needsOwner = needsOwner || d.Status == "needs_owner"
	}
	if failed || len(t.blockers()) > 0 {
		if t.project() && t.ReviewRound >= maxProgressReviews && t.reviewsUsed() {
			return stop("The repair limit was reached.")
		}
		if reason := rejectedEvidenceReason(t); reason != "" && t.rejectEvidence(nIdx, a, reason, settings, stages, now, events) {
			if t.State != TaskNeedsInput {
				t.RepairCount++
			}
			return false, t.State != TaskNeedsInput
		}
		if returned {
			return stop("A fixed finding returned.")
		}
		if reviewed && t.reviewsUsed() && s.planReviewRepair(ctx, t, nIdx, a, settings, stages, events, now) {
			return false, true
		}
		if t.RepairCount >= t.ReviewLimit-1 || t.reviewsUsed() || !t.queueRepair(n, stages, now) {
			return stop("The repair limit was reached.")
		}
		return false, true
	}
	if len(verification) > 0 {
		reason := RedactSensitive("What evidence can confirm the following?\n" + strings.Join(verification, "\n"))
		canAskLead := !needsOwner && t.project() && t.leadAnswers(settings) && t.ReviewRound < maxProgressReviews
		if canAskLead && s.askVerificationLead(ctx, t, n, a, reason, events, now) {
			t.ReviewLimit = max(t.ReviewLimit, t.ReviewRound+1)
			return false, true
		}
		t.askReviewOwner(n, a, stages, now, "done_when_owner", reason, "retry", "cancel")
		return false, false
	}
	if needsOwner {
		t.askReviewOwner(n, a, stages, now, "done_when_owner", "Confirm the remaining items.", "approve", "retry", "cancel")
		return false, false
	}
	return true, false
}

func (s *Service) resolveDoneWhen(ctx context.Context, t *Task, d *Decision, actor string, stages []Stage, events *[]Event, now time.Time) (handled, dispatch bool, err error) {
	switch d.Kind {
	case "done_when_change", "review_not_converging", "done_when_owner", ownerTakeover:
	case "review_unclear":
		if len(t.DoneWhen) == 0 {
			return false, false, nil
		}
	default:
		return false, false, nil
	}
	if t.State.IsTerminal() {
		return true, false, ErrControlConflict
	}
	if !ownerAction(actor) {
		return true, false, ErrForbidden
	}
	if d.Kind == "done_when_change" {
		if d.Resolution == "accept" {
			err = t.replaceDoneWhen(d.DoneWhen, "agent", now)
		}
		return true, t.State == TaskQueued, err
	}
	if d.Resolution == "cancel" {
		return false, false, nil
	}
	idx := findNodeIndex(t.Plan.Nodes, d.NodeID)
	if idx < 0 {
		return true, false, ErrNotFound
	}
	n := &t.Plan.Nodes[idx]
	switch d.Resolution {
	case "retry":
		n.RetryCount = 0
		n.resetStrategy()
		if d.Kind == "review_not_converging" {
			t.ReviewLimit = max(t.ReviewRound+1, t.RepairCount+2)
			before := ancestorNodes(t.Plan, n.ID)
			if slices.ContainsFunc(t.Plan.Nodes, func(w PlanNode) bool { return w.Kind == "work" && w.State == NodePending && before[w.ID] }) {
				// The plan changed since the question. The changed step runs as it is now written.
				n.State, n.Reason = NodePending, ""
				t.RepairPending = false
				t.State, t.Reason = TaskQueued, ""
				t.StageID = findStageByKind(stages, StageInProgress, StageInProgress)
				return true, true, nil
			}
			if !t.queueRepair(n, stages, now) {
				return true, false, ErrControlConflict
			}
			return true, true, nil
		}
		return false, false, nil
	case "take_over":
		return true, false, s.takeOverCandidate(ctx, t, n, *d, stages, now)
	case "give_back":
		dispatch, err = s.giveBackCandidate(ctx, t, n, *d, stages, now)
		return true, dispatch, err
	case "accept", "approve":
		for i := range t.DoneWhen {
			item := &t.DoneWhen[i]
			if slices.Contains(d.OpenItemIDs, item.ID) {
				item.Status = "accepted"
			}
		}
		t.syncDoneWhen()
		for i := range t.Findings {
			if t.Findings[i].blocks() {
				t.Findings[i].Status = "dismissed"
			}
		}
		n.State = NodePassed
		n.CandidateRef = d.CandidateRef
		n.RetryNote = ""
		n.Reason = ""
		recordedGate := map[string]bool{}
		recordOwnerReview := func(gateID, name string) {
			if recordedGate[gateID] {
				return
			}
			recordedGate[gateID] = true
			if name == "" {
				name = n.Title
			}
			t.Checks = append(t.Checks, CheckRecord{
				ID:           newID("chk"),
				TaskID:       t.ID,
				NodeID:       n.ID,
				AttemptID:    d.AttemptID,
				GateID:       gateID,
				Kind:         "agent_review",
				Name:         name,
				Reviewer:     actor,
				Status:       "passed",
				CandidateRef: d.CandidateRef,
				Observed:     "Accepted by owner",
				CreatedAt:    now,
			})
		}
		for _, g := range n.Checks {
			if g.Kind == "agent_review" {
				recordOwnerReview(g.ID, g.Name)
			}
		}
		for _, st := range stages {
			if st.ID != n.StageID {
				continue
			}
			for _, g := range st.Gates {
				if g.Kind == "agent_review" {
					recordOwnerReview(g.ID, g.Name)
				}
			}
		}
		if len(recordedGate) == 0 {
			recordOwnerReview("independent_review", n.Title)
		}
		t.Outcome = "accepted"
		dispatch, err = s.finishTask(ctx, t, n.ID, d.CandidateRef, stages, events, now)
		return true, dispatch, err
	}
	return true, false, nil
}

// A missing observation is not a request to edit the candidate. The lead
// can locate proof once. Only the independent reviewer can mark an item met.
const verifyCandidate = "verify_candidate"

func (s *Service) askVerificationLead(ctx context.Context, t *Task, n *PlanNode, a *Attempt, reason string, events *[]Event, now time.Time) bool {
	if a.CandidateRef == "" || slices.ContainsFunc(t.Decisions, func(d Decision) bool {
		return d.Action == verifyCandidate && d.NodeID == n.ID && d.CandidateRef == a.CandidateRef
	}) {
		return false
	}
	d := Decision{ID: newID("dec"), TaskID: t.ID, NodeID: n.ID, AttemptID: a.ID, Kind: workerQuestion,
		Action: verifyCandidate, Reason: reason, CandidateRef: a.CandidateRef, Status: "pending", Choices: []string{}, CreatedAt: now}
	t.Decisions = append(t.Decisions, d)
	if !s.askLead(ctx, t, d.ID) {
		t.Decisions = t.Decisions[:len(t.Decisions)-1]
		return false
	}
	a.InputKey = ""
	t.State, t.Reason = TaskQueued, ""
	*events = append(*events, taskEvent(t.Scope, *t, "question.asked", n.Assignee, map[string]any{
		"decision_id": d.ID, "node_id": d.NodeID, "attempt_id": a.ID, "reason": reason, "action": verifyCandidate,
	}, now))
	return true
}
