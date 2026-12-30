package orchestration

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

func (s *Service) checkItems(ctx context.Context, t *Task, node PlanNode, att Attempt, dir, ref string) bool {
	ready := true
	for i := range t.DoneWhen {
		d := &t.DoneWhen[i]
		if d.Status == "accepted" || d.Status == "met" && d.CandidateRef == ref {
			continue
		}
		switch {
		case d.Check.Kind == "owner":
			d.Status = "needs_owner"
			d.Reason = "Owner confirmation required"
			d.CandidateRef = ref
			continue
		case d.Check.reviewerDecides():
			if d.CandidateRef != ref {
				// A rejection or request for proof is as candidate-specific as a pass.
				d.Status, d.Reason, d.CandidateRef, d.Prior = "open", "", "", ""
			}
			continue
		}
		rec := CheckRecord{ID: newID("chk"), TaskID: t.ID, NodeID: node.ID, AttemptID: att.ID, GateID: d.ID, Kind: "automated_check", Name: d.Text, Reviewer: "runtime", CandidateRef: ref, CreatedAt: s.now().UTC(), Status: "failed"}
		if d.NodeID != "" {
			rec.NodeID = d.NodeID
		}
		d.CandidateRef = ref
		d.Status = "not_met"
		if d.Check.runtimeCommand() {
			res := CheckExecutionResult{ExitCode: -1, Output: "Candidate workspace unavailable"}
			if dir != "" {
				res = s.workspace.RunVerificationCommand(ctx, dir, d.Check.Command, checkTimeout)
			}
			rec.Observed = res.Output
			rec.Details = map[string]any{"exit_code": res.ExitCode}
			d.Reason = fmt.Sprintf("exit %d", res.ExitCode)
			if res.TimedOut {
				d.Reason = fmt.Sprintf("The check did not end in %d minutes, so Lana stopped it.", int(checkTimeout.Minutes()))
			}
			if res.Passed {
				d.Status = "met"
			} else {
				d.Reason += " " + res.Output
				if res.ExitCode < 0 || res.ExitCode == 126 || res.ExitCode == 127 {
					d.Status = "needs_owner"
				}
			}
		} else {
			rec.EvidenceRef = d.Check.RequestID
			d.Reason = "Missing evidence for " + d.Check.RequestID
			if t.evidenceRequestSatisfied(d.Check.RequestID, "", "") {
				d.Status = "met"
				d.Reason = "Evidence verified"
			}
		}
		if d.Status == "met" {
			rec.Status = "passed"
		} else {
			rec.Diagnostic = d.Reason
			ready = false
		}
		t.Checks = append(t.Checks, rec)
	}
	t.syncDoneWhen()
	return ready
}

const checkTimeout = 2 * time.Minute

// Extract the public evidence paths from the task wire format. The authority
// alone decides whether an evidence request is satisfied.
func evidencePaths(t Task, ref string) []string {
	var wire struct {
		Evidence []struct {
			URL          string `json:"url"`
			CandidateRef string `json:"candidate_ref"`
			Status       string `json:"status"`
		} `json:"evidence"`
	}
	raw, _ := json.Marshal(t)
	_ = json.Unmarshal(raw, &wire)
	var paths []string
	for _, e := range wire.Evidence {
		if e.Status == "valid" && e.CandidateRef == ref {
			paths = append(paths, e.URL)
		}
	}
	return paths
}

func (s *Service) sameCandidate(dir, from, to string) bool {
	if from == "" || to == "" {
		return false
	}
	if from == to {
		return true
	}
	if dir == "" {
		return false
	}
	_, err := s.workspace.gitCmd(context.Background(), dir, "diff", "--quiet", from, to, "--")
	return err == nil
}

// Save the gate results before starting any local or linked reviewer.
// Check commands run outside the scope lock. An intervening edit fences them.
func (s *Service) prepareReview(ctx context.Context, t *Task, n PlanNode, a Attempt, alloc WorktreeAllocation) (string, bool) {
	// Launch snapshots can share a backing array with another ready node.
	*t = cloneJSON(*t)
	dir := alloc.WorktreePath
	ref := s.workspace.HeadSHA(ctx, dir)
	if ref == "" {
		ref = strings.Join(collectInputCandidateRefs(*t, n), "+")
	}
	if !s.reviewInputsAvailable(ctx, *t, n, alloc) {
		s.markRemoteDisconnectedOrFailed(t.Scope, t.ID, a.ID, n.ID, false, "A required candidate is not available in the mapped repository.")
		return ref, false
	}
	unchanged := t.RepairPending && s.sameCandidate(dir, t.PreviousCandidate, ref)
	ready := !unchanged && s.checkItems(ctx, t, n, a, dir, ref) && s.reviewGates(ctx, t, n, a, dir, ref)
	mu := s.scopeMutex(t.Scope.Key())
	mu.Lock()
	cur, err := s.store.GetTask(ctx, t.Scope.Key(), t.ID)
	if err != nil || cur.State.IsTerminal() || cur.State == TaskCanceling {
		mu.Unlock()
		return ref, false
	}
	idx := findTargetAttempt(cur.Attempts, a.ID, n.ID)
	if idx < 0 || cur.Attempts[idx].ID != a.ID || cur.Attempts[idx].State != "running" {
		mu.Unlock()
		return ref, false
	}
	// a is the launch snapshot. A plan change that leaves this step alone moves
	// the stored attempt to the new revision, so compare that one.
	if cur.Attempts[idx].ReviewStale || cur.Attempts[idx].PlanRevision != cur.PlanRevision {
		mu.Unlock()
		s.completeAttempt(t.Scope, t.ID, a.ID, n.ID, ExecutionStatus{State: "completed"}, dir, alloc.BaseRef)
		return ref, false
	}
	cur.Attempts[idx].CandidateRef = ref
	cur.DoneWhen = t.DoneWhen
	cur.syncDoneWhen()
	for _, c := range t.Checks {
		if c.AttemptID == a.ID {
			cur.Checks = append(cur.Checks, c)
		}
	}
	cur.Revision++
	cur.UpdatedAt = s.now().UTC()
	ev := taskEvent(t.Scope, cur, "review.checks", "system", map[string]any{"attempt_id": a.ID, "candidate_ref": ref, "ready": ready}, cur.UpdatedAt)
	_, err = s.store.SaveTask(ctx, cur, cur.Revision-1, []Event{ev}, nil)
	mu.Unlock()
	if err != nil || !ready {
		st := ExecutionStatus{State: "completed", CandidateRef: ref}
		if err != nil {
			st.State = "failed"
			st.Error = err.Error()
		}
		s.completeAttempt(t.Scope, t.ID, a.ID, n.ID, st, dir, alloc.BaseRef)
		return ref, false
	}
	return ref, true
}

func (s *Service) reviewContext(ctx context.Context, t Task, n PlanNode, alloc WorktreeAllocation, ref string) map[string]string {
	refs := s.collectReviewEvidence(ctx, t, n, alloc)
	if t.PreviousCandidate != "" {
		refs["diff_since_previous_candidate"] = s.workspace.UnifiedDiff(ctx, alloc.WorktreePath, t.PreviousCandidate, 12000)
	}
	if paths := evidencePaths(t, ref); len(paths) > 0 {
		refs["evidence_paths"] = strings.Join(paths, ", ")
	}
	return refs
}

// Work that no review covers, such as a step added after the review, still
// needs a final review of the combined candidate.
func (t *Task) scheduleFinalReview(stages []Stage) bool {
	if len(t.DoneWhen) == 0 {
		return false
	}
	covered := map[string]bool{}
	last := PlanNode{Assignee: t.Reviewer}
	for _, n := range t.Plan.Nodes {
		if n.Kind == "review" && n.State != NodeSkipped {
			if n.Assignee != "" {
				last = n
			}
			for id := range ancestorNodes(t.Plan, n.ID) {
				covered[id] = true
			}
			for _, a := range t.Attempts {
				if a.NodeID == n.ID && a.State == "completed" {
					for id := range a.ReviewInputs {
						covered[id] = true
					}
				}
			}
		}
	}
	var deps []string
	open := false
	for _, n := range t.Plan.Nodes {
		if n.Kind == "work" && n.State != NodeSkipped {
			deps = append(deps, n.ID)
			open = open || !covered[n.ID]
		}
	}
	if !open {
		return false
	}
	n := PlanNode{ID: newID("review"), Kind: "review", Title: "Review", Goal: t.Brief, StageID: findStageByKind(stages, StageReview, StageReview), State: NodePending, Role: RoleReviewer, Assignee: last.Assignee, ProfileID: last.ProfileID, ChoiceID: last.ChoiceID, DeviceID: last.DeviceID, ProviderID: last.ProviderID, ModelID: last.ModelID, Effort: last.Effort, DependsOn: deps}
	t.Plan.Nodes = append(t.Plan.Nodes, n)
	for _, id := range deps {
		t.Plan.Edges = append(t.Plan.Edges, PlanEdge{From: id, To: n.ID, Kind: EdgeOrder})
	}
	t.syncDoneWhen()
	return true
}

func (s *Service) linkedAssignment(ctx context.Context, t Task, n *PlanNode, a *Attempt) bool {
	if n.Kind != "review" || len(t.DoneWhen) == 0 {
		return true
	}
	alloc, err := s.workspace.PrepareWorkspaceWithInputs(ctx, t.Workspace, t.ID, n.ID, true, collectInputCandidateRefs(t, *n))
	if err != nil {
		s.completeAttempt(t.Scope, t.ID, a.ID, n.ID, ExecutionStatus{State: "failed", Error: err.Error()}, "", "")
		return false
	}
	ref, ok := s.prepareReview(ctx, &t, *n, *a, alloc)
	if !ok {
		return false
	}
	a.BaseRef = ref
	n.Instructions += "\n" + formatReviewEvidence(s.reviewContext(ctx, t, *n, alloc, ref)) + t.reviewPrompt()
	return true
}

// A mapped workspace can be behind the authority. Never check a substitute
// HEAD when an input commit has not reached the repository yet.
func (s *Service) reviewInputsAvailable(ctx context.Context, t Task, n PlanNode, alloc WorktreeAllocation) bool {
	if !alloc.IsGit {
		return true
	}
	for _, ref := range collectInputCandidateRefs(t, n) {
		if ref == s.workspace.HeadSHA(ctx, alloc.WorktreePath) {
			continue
		}
		if _, err := s.workspace.gitCmd(ctx, alloc.WorktreePath, "merge-base", "--is-ancestor", ref, "HEAD"); err != nil {
			return false
		}
	}
	return true
}

func (s *Service) reviewGates(ctx context.Context, t *Task, n PlanNode, a Attempt, dir, ref string) bool {
	ready := true
	for _, g := range n.Checks {
		if g.Kind != "automated_check" || strings.TrimSpace(g.Command) == "" {
			continue
		}
		res := CheckExecutionResult{ExitCode: -1, Output: "Candidate workspace unavailable"}
		if dir != "" {
			res = s.workspace.RunVerificationCommand(ctx, dir, g.Command, 2*time.Minute)
		}
		c := CheckRecord{ID: newID("chk"), TaskID: t.ID, NodeID: n.ID, AttemptID: a.ID, GateID: g.ID, Kind: g.Kind, Name: g.Name, Reviewer: "runtime", Status: "passed", CandidateRef: ref, Observed: res.Output, Details: map[string]any{"exit_code": res.ExitCode}, CreatedAt: s.now().UTC()}
		if !res.Passed {
			c.Status = "failed"
			c.Diagnostic = fmt.Sprintf("%s (exit %d): %s", g.Name, res.ExitCode, res.Output)
			if g.Required {
				ready = false
			}
		}
		t.Checks = append(t.Checks, c)
	}
	return ready
}

func failedReviewGates(t *Task, n *PlanNode, attempt string) []string {
	var failures []string
	for _, c := range t.Checks {
		if c.AttemptID != attempt || c.Status != "failed" {
			continue
		}
		for _, g := range n.Checks {
			if g.Kind == "automated_check" && g.Required && g.ID == c.GateID {
				failures = append(failures, c.Diagnostic)
			}
		}
	}
	return failures
}

// reviewHolds reports whether a finished review still judges exactly the current
// work. Any changed or unknown candidate, input or requirement needs a new one.
func (t *Task) reviewHolds(n PlanNode) bool {
	att := t.lastCompleted(n.ID)
	if att == nil || att.ReviewStale || len(att.ReviewInputs) == 0 || att.InputKey == "" || att.InputKey != inputKey(n, t.consumedInputs(n)) {
		return false
	}
	judged := 0
	for _, w := range t.Plan.Nodes {
		if w.Kind != "work" || w.State == NodeSkipped {
			continue
		}
		// The requirements are about the whole task, so all of its work must be judged.
		if ref := att.ReviewInputs[w.ID]; ref == "" || ref != w.CandidateRef || w.State != NodePassed {
			return false
		}
		judged++
	}
	return judged > 0 && !slices.ContainsFunc(t.DoneWhen, func(d DoneWhenItem) bool {
		was := d.Status
		if was == "open" {
			was = d.Prior
		}
		return was != "met" && was != "accepted"
	})
}

// keepReview gives the requirements the status back that a review left.
func (t *Task) keepReview(att Attempt) {
	for i := range t.DoneWhen {
		if d := &t.DoneWhen[i]; d.Status == "open" && d.Prior != "" {
			d.Status, d.Prior, d.CandidateRef = d.Prior, "", att.CandidateRef
		}
	}
	t.syncDoneWhen()
}
