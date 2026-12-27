package orchestration

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type EvidenceRequest struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Description string `json:"description"`
	NodeID      string `json:"node_id,omitempty"`
	Required    bool   `json:"required"`
	Source      string `json:"source"`
}

// Omitted required means the owner wants the item. Preserve explicit false.
func (r *EvidenceRequest) UnmarshalJSON(b []byte) error {
	type wire EvidenceRequest
	*r = EvidenceRequest{Required: true}
	return json.Unmarshal(b, (*wire)(r))
}

type Evidence struct {
	ID           string    `json:"id"`
	RequestID    string    `json:"request_id,omitempty"`
	Kind         string    `json:"kind"`
	Title        string    `json:"title"`
	NodeID       string    `json:"node_id"`
	AttemptID    string    `json:"attempt_id"`
	CandidateRef string    `json:"candidate_ref"`
	MediaType    string    `json:"media_type"`
	Size         int64     `json:"size"`
	SHA256       string    `json:"sha256"`
	Origin       string    `json:"origin"`
	Producer     string    `json:"producer"`
	Status       string    `json:"status"`
	CreatedAt    time.Time `json:"created_at"`
	URL          string    `json:"url"`
	Excerpt      string    `json:"excerpt,omitempty"`
}

type EvidenceInput struct {
	Path    string `json:"path,omitempty"`
	Caption string `json:"caption,omitempty"`
	URL     string `json:"url,omitempty"`
	Kind    string `json:"kind,omitempty"`
}

func evidenceError(msg string) error { return codedErr(ErrInvalidInput, "invalid_request", msg, nil) }
func validateEvidenceRequests(rs []EvidenceRequest) error {
	seen := map[string]bool{}
	for _, r := range rs {
		switch r.Kind {
		case "image", "video", "file", "text", "link":
		default:
			return evidenceError("Unknown evidence kind")
		}
		if strings.TrimSpace(r.Description) == "" {
			return evidenceError("Describe the requested evidence")
		}
		if r.ID != "" && seen[r.ID] {
			return evidenceError("Duplicate evidence request ID")
		}
		seen[r.ID] = true
	}
	return nil
}

func activationEvidence(req ActivationRequest) []EvidenceRequest {
	if req.EvidenceRequests != nil {
		return req.EvidenceRequests
	}
	msg := strings.ToLower(req.OwnerMessage)
	if !strings.Contains(msg, "bukti") && !strings.Contains(msg, "evidence") && !strings.Contains(msg, "proof") {
		return nil
	}
	var out []EvidenceRequest
	for _, p := range [][2]string{{"screenshot", "image"}, {"video", "video"}, {"test output", "text"}, {"link", "link"}, {"pdf", "file"}} {
		if strings.Contains(msg, p[0]) {
			out = append(out, EvidenceRequest{Kind: p[1], Description: p[0], Required: true})
		}
	}
	return out
}

func (t *Task) initEvidence(rs []EvidenceRequest, stages []Stage, b Board, settings ScopeSettings) error {
	if !safeComponent(t.ID) {
		return evidenceError("Invalid task ID")
	}
	t.Evidence = []Evidence{}
	t.EvidenceRequests = []EvidenceRequest{}
	if rs != nil {
		return t.addRequests(rs, "owner")
	}
	// Stage defaults apply to each applicable step. Fall back to board or space defaults.
	for _, n := range t.Plan.Nodes {
		if n.State == NodeSkipped || n.Kind == "review" {
			continue
		}
		for _, st := range stages {
			if st.ID != n.StageID {
				continue
			}
			for _, r := range st.EvidenceRequests {
				if r.NodeID != "" && r.NodeID != n.ID {
					continue
				}
				r.NodeID = n.ID
				if err := t.addRequests([]EvidenceRequest{r}, "default"); err != nil {
					return err
				}
			}
		}
	}
	if len(t.EvidenceRequests) > 0 {
		return nil
	}
	if t.Scope.Kind == ScopeProject {
		return t.addRequests(b.EvidenceRequests, "default")
	}
	return t.addRequests(settings.EvidenceRequests, "default")
}

func safeComponent(id string) bool {
	return filepath.IsLocal(id) && id != "." && filepath.Base(id) == id && !strings.ContainsAny(id, "/\\\x00")
}
func (t *Task) addRequests(rs []EvidenceRequest, source string) error {
	for _, r := range rs {
		if r.NodeID != "" && findNodeIndex(t.Plan.Nodes, r.NodeID) < 0 {
			return evidenceError("Unknown evidence step")
		}
		if r.ID == "" {
			r.ID = newID("evr")
		}
		r.Source = source
		r.Description = RedactSensitive(strings.TrimSpace(r.Description))
		t.EvidenceRequests = append(t.EvidenceRequests, r)
	}
	return validateEvidenceRequests(t.EvidenceRequests)
}

func (t *Task) requestEvidence(rs []EvidenceRequest, stages []Stage, now time.Time) error {
	if len(rs) == 0 || t.State == TaskCanceled || t.State == TaskCanceling {
		return evidenceError("Provide evidence requests for an active or finished task")
	}
	rs = cloneJSON(rs)
	if t.State == TaskDone || t.State == TaskFailed {
		id := newID("evidence")
		for i := range rs {
			rs[i].NodeID = id
		}
		t.PlanRevision++
		t.Plan.Revision = t.PlanRevision
		carryActiveAttemptsPlanRevision(t)
		t.StageID = findStageByKind(stages, StageInProgress, StageInProgress)
		n := PlanNode{ID: id, Title: "Collect evidence", Kind: "evidence", PlanRevision: t.PlanRevision, Goal: "Capture the requested evidence for the previous result. Do not change the result.", StageID: t.StageID, Role: RoleWorker, Assignee: t.Coordinator, State: NodePending, DependsOn: []string{}}
		for _, prev := range t.Plan.Nodes {
			if prev.Kind != "work" || prev.State != NodePassed {
				continue
			}
			n.Assignee = prev.Assignee
			n.DependsOn = append(n.DependsOn, prev.ID)
			t.Plan.Edges = append(t.Plan.Edges, PlanEdge{From: prev.ID, To: id, Kind: EdgeOrder})
		}
		t.Plan.Nodes = append(t.Plan.Nodes, n)
		t.State = TaskQueued
		t.Outcome = ""
		t.Reason = ""
	} else {
		for i := range rs {
			if rs[i].NodeID == "" {
				rs[i].NodeID = t.evidenceTarget()
			}
			j := findNodeIndex(t.Plan.Nodes, rs[i].NodeID)
			if j >= 0 && t.Plan.Nodes[j].State == NodePassed {
				invalidateReviewAfterRequest(t, rs[i].NodeID, now)
				t.Plan.Nodes[j].State = NodePending
				t.State = TaskQueued
			}
		}
	}
	return t.addRequests(rs, "owner")
}

func (t Task) evidenceTarget() string {
	var first, pending string
	for _, n := range t.Plan.Nodes {
		if n.Kind == "review" || n.Kind == answerNodeKind || n.State == NodeSkipped {
			continue
		}
		if n.State == NodeRunning {
			return n.ID
		}
		if pending == "" && (n.State == NodePending || n.State == NodeQueued) {
			pending = n.ID
		}
		if first == "" {
			first = n.ID
		}
	}
	if pending != "" {
		return pending
	}
	return first
}

// EvidenceSatisfied is shared by step verification and Done When checks.
func (t Task) EvidenceSatisfied(requestID, candidateRef string) bool {
	if requestID == "" {
		return false
	}
	for _, e := range t.Evidence {
		if e.RequestID == requestID && e.CandidateRef == candidateRef && (e.Status == "valid" || e.Status == "waived") {
			return true
		}
	}
	return false
}

func (t Task) evidenceRequestSatisfied(requestID, node, ref string) bool {
	if requestID == "" {
		return false
	}
	for _, e := range t.Evidence {
		if e.RequestID != requestID || e.Status == "outdated" {
			continue
		}
		i := findNodeIndex(t.Plan.Nodes, e.NodeID)
		if i < 0 {
			continue
		}
		want := t.Plan.Nodes[i].CandidateRef
		if node == e.NodeID {
			want = ref
		}
		if e.CandidateRef == want && (e.Status == "valid" || e.Status == "waived") {
			return true
		}
	}
	return false
}

func (t Task) missingEvidence(node, ref string) []EvidenceRequest {
	var missing []EvidenceRequest
	for _, r := range t.EvidenceRequests {
		if !r.Required || node != "" && r.NodeID != "" && r.NodeID != node {
			continue
		}
		if node != "" && r.NodeID == "" && !t.isWholeResult(node) {
			continue // A part of the work cannot show the whole; see addProofStep.
		}
		if !t.evidenceRequestSatisfied(r.ID, node, ref) {
			missing = append(missing, r)
		}
	}
	return missing
}

// lastSteps returns the work steps that no other work step builds on.
func (t Task) lastSteps() []string {
	var ids []string
	for _, n := range t.Plan.Nodes {
		if n.Kind != "work" || n.State == NodeSkipped {
			continue
		}
		if !slices.ContainsFunc(DescendantNodes(t.Plan, n.ID), func(id string) bool {
			i := findNodeIndex(t.Plan.Nodes, id)
			return i >= 0 && t.Plan.Nodes[i].Kind == "work" && t.Plan.Nodes[i].State != NodeSkipped
		}) {
			ids = append(ids, n.ID)
		}
	}
	return ids
}

// isWholeResult reports whether the result of a step holds all of the work.
func (t Task) isWholeResult(node string) bool {
	i := findNodeIndex(t.Plan.Nodes, node)
	if i < 0 || t.Plan.Nodes[i].Kind != "work" {
		return true
	}
	last := t.lastSteps()
	return len(last) == 1 && last[0] == node
}

// addProofStep adds a step that records proof of the combined result when the
// work ended in parallel steps and none of them showed what the owner asked for.
func (t *Task) addProofStep(stages []Stage) {
	last := t.lastSteps()
	if len(last) < 2 {
		return
	}
	for _, id := range last {
		if t.Plan.Nodes[findNodeIndex(t.Plan.Nodes, id)].State != NodePassed {
			return
		}
	}
	id := newID("evidence")
	found := false
	for _, m := range t.missingEvidence("", "") {
		for i := range t.EvidenceRequests {
			if r := &t.EvidenceRequests[i]; r.ID == m.ID && r.NodeID == "" {
				r.NodeID, found = id, true
			}
		}
	}
	if !found {
		return
	}
	n := PlanNode{ID: id, Title: "Collect proof", Kind: "evidence", Goal: "Record the requested proof of the combined result. Do not change the result.",
		StageID: findStageByKind(stages, StageInProgress, StageInProgress), Role: RoleWorker, Assignee: t.Coordinator, State: NodePending, DependsOn: last}
	at := len(t.Plan.Nodes)
	for i := range t.Plan.Nodes {
		if r := &t.Plan.Nodes[i]; r.Kind == "review" && !r.State.IsTerminal() {
			at = min(at, i)
			r.DependsOn = append(r.DependsOn, id)
			t.Plan.Edges = append(t.Plan.Edges, PlanEdge{From: id, To: r.ID, Kind: EdgeOrder})
		}
	}
	for _, from := range last {
		t.Plan.Edges = append(t.Plan.Edges, PlanEdge{From: from, To: id, Kind: EdgeOrder})
	}
	t.Plan.Nodes = slices.Insert(t.Plan.Nodes, at, n)
}

func evidenceDiagnostic(rs []EvidenceRequest) string {
	var items []string
	for _, r := range rs {
		items = append(items, r.Kind+": "+r.Description+" ("+r.ID+")")
	}
	return "Missing evidence: " + strings.Join(items, ", ")
}
func (t *Task) outdateEvidence(nodes map[string]bool, keep string) {
	for i, e := range t.Evidence {
		if nodes[e.NodeID] && (keep == "" || keep != e.CandidateRef) {
			t.Evidence[i].Status = "outdated"
		}
	}
}

func (t *Task) acceptEvidence(a *Attempt, status *ExecutionStatus, now time.Time) {
	batch := status.collected
	if status.State == "completed" || status.CandidateRef != "" {
		// A review makes no candidate. The changed step before it already made
		// the old checks invalid; the ones here are about the new candidate.
		if idx := findNodeIndex(t.Plan.Nodes, a.NodeID); idx >= 0 && t.Plan.Nodes[idx].Kind != "review" && t.Plan.Nodes[idx].CandidateRef != "" && t.Plan.Nodes[idx].CandidateRef != status.CandidateRef {
			InvalidateEvidenceForNode(t, a.NodeID, now)
		}
		t.outdateEvidence(map[string]bool{a.NodeID: true}, status.CandidateRef)
	}
	if batch == nil {
		return
	}
	a.EvidenceErrors = batch.Errors
	for _, e := range batch.Items {
		e.CandidateRef = status.CandidateRef
		e.CreatedAt = now
		if e.Origin == "agent" {
			e.Producer = a.Executor
			if i := findNodeIndex(t.Plan.Nodes, a.NodeID); i >= 0 && t.Plan.Nodes[i].Assignee != "" {
				e.Producer = t.Plan.Nodes[i].Assignee
			}
		}
		for _, r := range t.EvidenceRequests {
			if e.Origin == "runtime" && e.Title == candidateDiff {
				break // Lana always records the diff; it answers no request.
			}
			if r.Kind == e.Kind && (r.NodeID == "" || r.NodeID == a.NodeID) && !t.EvidenceSatisfied(r.ID, e.CandidateRef) {
				e.RequestID = r.ID
				break
			}
		}
		t.Evidence = append(t.Evidence, e)
	}
}

func (t *Task) checkEvidence(i int, a *Attempt, status ExecutionStatus, settings ScopeSettings, stages []Stage, now time.Time, events *[]Event) bool {
	if i < 0 || status.State != "completed" || t.Plan.Nodes[i].Kind == "review" {
		return false
	}
	missing := t.missingEvidence(a.NodeID, status.CandidateRef)
	if len(missing) == 0 {
		return false
	}
	n := &t.Plan.Nodes[i]
	diag := evidenceDiagnostic(missing)
	if len(a.EvidenceErrors) > 0 {
		diag += ". " + strings.Join(a.EvidenceErrors, ". ")
	}
	n.CandidateRef = status.CandidateRef
	n.WorktreePath = a.WorktreePath
	n.Outputs = sanitizeOutputs(status.Outputs)
	a.State = "failed"
	a.Error = diag
	a.ReconciliationStatus = "reconciled"
	t.Checks = append(t.Checks, CheckRecord{ID: newID("chk"), TaskID: t.ID, NodeID: n.ID, AttemptID: a.ID, Kind: "evidence_missing", Name: "evidence_missing", Reviewer: "runtime", Status: "failed", Diagnostic: diag, CandidateRef: n.CandidateRef, CreatedAt: now})
	limit := n.RetryLimit
	if limit <= 0 {
		limit = max(1, settings.Limits.DefaultRetryLimit)
	}
	n.Reason = diag
	n.ResumeRef = n.CandidateRef
	if n.RetryCount < limit && !n.SideEffectRisk && (t.ReviewLimit == 0 || t.RepairCount < t.ReviewLimit-1) {
		n.RetryCount++
		n.State = NodePending
		*events = append(*events, taskEvent(t.Scope, *t, "evidence.missing", "system", map[string]any{"node_id": n.ID, "reason": diag}, now))
	} else {
		n.State = NodeNeedsInput
		d := Decision{ID: newID("dec"), TaskID: t.ID, NodeID: n.ID, AttemptID: a.ID, Kind: "evidence_missing", Reason: diag, Action: "evidence_missing", CandidateRef: n.CandidateRef, Status: "pending", Choices: []string{"retry", "waive", "cancel"}, CreatedAt: now}
		t.Decisions = append(t.Decisions, d)
		t.State = TaskNeedsInput
		t.ReturnStageID = t.StageID
		t.StageID = findStageByKind(stages, StageNeedYou, StageNeedYou)
		t.Reason = diag
		*events = append(*events, taskEvent(t.Scope, *t, "decision.requested", "system", map[string]any{"decision_id": d.ID, "node_id": n.ID, "reason": diag}, now))
	}
	return true
}

func (s *Service) waiveEvidence(ctx context.Context, t *Task, d Decision, stages []Stage, events *[]Event, now time.Time) (bool, error) {
	if !ownerAction(d.Actor) {
		return false, ErrForbidden
	}
	idx := findNodeIndex(t.Plan.Nodes, d.NodeID)
	ai := -1
	for i := len(t.Attempts) - 1; i >= 0; i-- {
		if t.Attempts[i].NodeID == d.NodeID {
			ai = i
			break
		}
	}
	if d.Kind != "evidence_missing" || idx < 0 || ai < 0 || t.Attempts[ai].ID != d.AttemptID || t.Plan.Nodes[idx].State != NodeNeedsInput || t.Plan.Nodes[idx].CandidateRef != d.CandidateRef {
		return false, evidenceError("The evidence decision no longer applies")
	}
	n := &t.Plan.Nodes[idx]
	a := &t.Attempts[ai]
	for _, r := range t.missingEvidence(n.ID, n.CandidateRef) {
		t.Evidence = append(t.Evidence, Evidence{ID: newID("evd"), RequestID: r.ID, NodeID: n.ID, AttemptID: a.ID, CandidateRef: n.CandidateRef, Kind: r.Kind, Title: r.Description, Origin: "owner", Producer: d.Actor, CreatedAt: now, Status: "waived"})
	}
	n.State = NodePassed
	n.RetryNote = ""
	n.Reason = ""
	for _, g := range n.Checks {
		if g.Kind == "automated_check" {
			t.Checks = append(t.Checks, CheckRecord{ID: newID("chk"), TaskID: t.ID, NodeID: n.ID, AttemptID: a.ID, GateID: g.ID, Kind: g.Kind, Name: g.Name, Reviewer: "runtime", Status: "passed", CandidateRef: n.CandidateRef, CreatedAt: now})
		}
	}
	t.State = TaskQueued
	t.StageID = t.ReturnStageID
	t.ReturnStageID = ""
	t.Reason = ""
	return s.finishTask(ctx, t, n.ID, n.CandidateRef, stages, events, now)
}

func (t Task) evidenceOnlyRevision() bool {
	if len(t.Plan.Nodes) == 0 {
		return false
	}
	last := t.Plan.Nodes[len(t.Plan.Nodes)-1]
	return last.Kind == "evidence" && last.PlanRevision == t.PlanRevision
}

func (t *Task) invalidateChangedEvidence() {
	for i, e := range t.Evidence {
		idx := findNodeIndex(t.Plan.Nodes, e.NodeID)
		if idx < 0 || t.Plan.Nodes[idx].CandidateRef != e.CandidateRef {
			t.Evidence[i].Status = "outdated"
		}
	}
}

func (t Task) missingForReview(review PlanNode) []EvidenceRequest {
	var missing []EvidenceRequest
	for _, r := range t.missingEvidence("", "") {
		if r.NodeID == review.ID {
			continue
		}
		// A later step may depend on this intermediate review.
		if r.NodeID != "" && slices.Contains(DescendantNodes(t.Plan, review.ID), r.NodeID) {
			continue
		}
		missing = append(missing, r)
	}
	return missing
}

func invalidateReviewAfterRequest(t *Task, id string, now time.Time) {
	for _, dep := range DescendantNodes(t.Plan, id) {
		idx := findNodeIndex(t.Plan.Nodes, dep)
		if idx >= 0 && t.Plan.Nodes[idx].Kind == "review" && t.Plan.Nodes[idx].State == NodePassed {
			InvalidateEvidenceForNode(t, dep, now)
			t.Plan.Nodes[idx].State = NodePending
		}
	}
}

// Interactive workers can receive a new request immediately. All workers
// are checked against the latest saved requests at completion.
func (s *Service) notifyEvidence(ctx context.Context, t Task, count int) {
	for _, a := range t.Attempts {
		if a.State != "running" || a.InputOwner == InputOwnerOwner {
			continue
		}
		for _, r := range t.EvidenceRequests[len(t.EvidenceRequests)-count:] {
			if r.NodeID == a.NodeID {
				_ = s.steerLiveAttempt(ctx, a.ID, fmt.Sprintf("Please also capture %s: %s (%s) in LANA_EVIDENCE_DIR.\r", r.Kind, r.Description, r.ID))
			}
		}
	}
}

// An explicit rejection naming an evidence request goes back to its producer.
// Even after waiver, the pending reviewer must issue a fresh verdict.
func (t *Task) rejectEvidence(idx int, a *Attempt, reason string, settings ScopeSettings, stages []Stage, now time.Time, events *[]Event) bool {
	targetNode := -1
	var targetWorker *Attempt
	for _, r := range t.EvidenceRequests {
		if !r.Required || !strings.Contains(reason, r.ID) {
			continue
		}
		for i, e := range t.Evidence {
			if e.RequestID != r.ID || e.Status != "valid" {
				continue
			}
			wi := findNodeIndex(t.Plan.Nodes, e.NodeID)
			if wi < 0 || wi == idx || (targetNode >= 0 && wi != targetNode) {
				continue
			}
			for j := len(t.Attempts) - 1; j >= 0; j-- {
				worker := &t.Attempts[j]
				if worker.NodeID != e.NodeID || worker.CandidateRef != e.CandidateRef {
					continue
				}
				t.Evidence[i].Status = "outdated"
				targetNode = wi
				targetWorker = worker
				break
			}
		}
	}
	if targetNode < 0 || targetWorker == nil {
		return false
	}
	a.State = "failed"
	a.Error = RedactSensitive(reason)
	a.ReconciliationStatus = "reconciled"
	review := &t.Plan.Nodes[idx]
	review.State = NodePending
	review.Reason = "Waiting for new evidence"
	t.Checks = append(t.Checks, CheckRecord{ID: newID("chk"), TaskID: t.ID, NodeID: a.NodeID, AttemptID: a.ID, Kind: "agent_review", Name: review.Title, Status: "failed", Reviewer: review.Assignee, Diagnostic: a.Error, CandidateRef: a.CandidateRef, CreatedAt: now})
	targetWorker.EvidenceErrors = append(targetWorker.EvidenceErrors, a.Error)
	t.State = TaskQueued
	return t.checkEvidence(targetNode, targetWorker, ExecutionStatus{State: "completed", CandidateRef: targetWorker.CandidateRef, Outputs: t.Plan.Nodes[targetNode].Outputs}, settings, stages, now, events)
}

func ancestorNodes(plan Plan, nodeID string) map[string]bool {
	rev := make(map[string][]string)
	for _, e := range plan.Edges {
		rev[e.To] = append(rev[e.To], e.From)
	}
	for _, n := range plan.Nodes {
		rev[n.ID] = append(rev[n.ID], n.DependsOn...)
	}
	seen := map[string]bool{}
	var walk func(string)
	walk = func(id string) {
		for _, prev := range rev[id] {
			if seen[prev] {
				continue
			}
			seen[prev] = true
			walk(prev)
		}
	}
	walk(nodeID)
	return seen
}

// A review that started on an older candidate or before a new evidence request
// must not pass or finish the task; reset it to pending so a fresh review runs.
func (t *Task) deferStaleReview(idx int, att *Attempt) bool {
	if idx < 0 || t.Plan.Nodes[idx].Kind != "review" {
		return false
	}
	review := &t.Plan.Nodes[idx]
	stale := (review.State != NodeReviewing && review.State != NodeRunning) || len(t.missingForReview(*review)) > 0
	ancestors := ancestorNodes(t.Plan, review.ID)
	attPos := -1
	for i := range t.Attempts {
		if t.Attempts[i].ID == att.ID {
			attPos = i
			break
		}
	}
	if !stale {
		for _, n := range t.Plan.Nodes {
			ref, captured := att.ReviewInputs[n.ID]
			if (!ancestors[n.ID] && !captured) || n.State == NodeSkipped {
				continue
			}
			if n.State != NodePassed {
				stale = true
				break
			}
			if att.ReviewInputs != nil {
				if !captured || ref != n.CandidateRef {
					stale = true
					break
				}
			} else if attPos >= 0 {
				// Attempts dispatched before input snapshots used the preceding worker attempt.
				var foundPrior bool
				var lastRef string
				for i := attPos - 1; i >= 0; i-- {
					if t.Attempts[i].NodeID == n.ID {
						foundPrior = true
						lastRef = t.Attempts[i].CandidateRef
						break
					}
				}
				if foundPrior && n.CandidateRef != lastRef {
					stale = true
					break
				}
			}
		}
	}
	if !stale && attPos >= 0 {
		for _, later := range t.Attempts[attPos+1:] {
			if ancestors[later.NodeID] {
				stale = true
				break
			}
		}
	}
	if !stale {
		for _, e := range t.Evidence {
			if ancestors[e.NodeID] && e.Status == "valid" && e.CreatedAt.After(att.StartedAt) {
				stale = true
				break
			}
		}
	}
	if !stale {
		return false
	}
	att.State = "superseded"
	att.ReconciliationStatus = "reconciled"
	att.Error = "review predates updated candidate or evidence request"
	review.State = NodePending
	review.Reason = "Waiting for updated candidate or evidence"
	if t.State == TaskReviewing {
		t.State = TaskQueued
	}
	return true
}
