package orchestration

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// ValidatePlan validates a task plan graph:
// - unique non-empty node IDs
// - all edge and depends_on endpoints exist
// - syncs edges and depends_on consistently
// - rejects self-loops and dependency cycles (REQ-OR-02)
// - coordinator is NEVER counted as a work node
func ValidatePlan(plan *Plan) error {
	if plan == nil {
		return fmt.Errorf("%w: plan is nil", ErrInvalidGraph)
	}
	if plan.Nodes == nil {
		plan.Nodes = []PlanNode{}
	}
	if plan.Edges == nil {
		plan.Edges = []PlanEdge{}
	}

	nodeByID := make(map[string]int, len(plan.Nodes))
	for i := range plan.Nodes {
		n := &plan.Nodes[i]
		n.ID = strings.TrimSpace(n.ID)
		if n.ID == "" {
			return fmt.Errorf("%w: node at index %d has empty id", ErrInvalidGraph, i)
		}
		if _, dup := nodeByID[n.ID]; dup {
			return fmt.Errorf("%w: duplicate node id %q", ErrInvalidGraph, n.ID)
		}
		if n.Kind == "" {
			n.Kind = "work"
		}
		if n.State == "" {
			n.State = NodePending
		}
		if n.DependsOn == nil {
			n.DependsOn = []string{}
		}
		nodeByID[n.ID] = i
	}

	// Build unified adjacency from both Edges and DependsOn so both fields stay
	// synchronized on the wire contract.
	edgeSet := make(map[string]PlanEdge)
	addEdge := func(e PlanEdge) error {
		e.From = strings.TrimSpace(e.From)
		e.To = strings.TrimSpace(e.To)
		if e.From == "" || e.To == "" {
			return fmt.Errorf("%w: edge endpoints must be non-empty", ErrInvalidGraph)
		}
		if e.From == e.To {
			return fmt.Errorf("%w: self-loop on node %q", ErrCycleDetected, e.From)
		}
		if _, ok := nodeByID[e.From]; !ok {
			return fmt.Errorf("%w: edge source %q does not exist", ErrInvalidGraph, e.From)
		}
		if _, ok := nodeByID[e.To]; !ok {
			return fmt.Errorf("%w: edge target %q does not exist", ErrInvalidGraph, e.To)
		}
		if e.Kind == "" {
			e.Kind = EdgeOrder
		}
		if e.Kind != EdgeOrder && e.Kind != EdgeInput {
			return fmt.Errorf("%w: invalid edge kind %q", ErrInvalidGraph, e.Kind)
		}
		key := e.From + "->" + e.To + ":" + e.Kind + ":" + e.ArtifactName
		edgeSet[key] = e
		return nil
	}

	for _, e := range plan.Edges {
		if err := addEdge(e); err != nil {
			return err
		}
	}
	for _, n := range plan.Nodes {
		for _, dep := range n.DependsOn {
			// Only add an order edge if there isn't already any edge from dep -> n.ID.
			hasExisting := false
			for _, e := range edgeSet {
				if e.From == dep && e.To == n.ID {
					hasExisting = true
					break
				}
			}
			if !hasExisting {
				if err := addEdge(PlanEdge{From: dep, To: n.ID, Kind: EdgeOrder}); err != nil {
					return err
				}
			}
		}
	}

	// Reconstruct canonical Edges and DependsOn in deterministic order.
	canonicalEdges := make([]PlanEdge, 0, len(edgeSet))
	depMap := make(map[string][]string, len(plan.Nodes))
	for _, e := range edgeSet {
		canonicalEdges = append(canonicalEdges, e)
		if !slices.Contains(depMap[e.To], e.From) {
			depMap[e.To] = append(depMap[e.To], e.From)
		}
	}
	slices.SortFunc(canonicalEdges, func(a, b PlanEdge) int {
		if a.From != b.From {
			return strings.Compare(a.From, b.From)
		}
		if a.To != b.To {
			return strings.Compare(a.To, b.To)
		}
		if a.Kind != b.Kind {
			return strings.Compare(a.Kind, b.Kind)
		}
		return strings.Compare(a.ArtifactName, b.ArtifactName)
	})
	plan.Edges = canonicalEdges
	for i := range plan.Nodes {
		deps := depMap[plan.Nodes[i].ID]
		if deps == nil {
			deps = []string{}
		}
		slices.Sort(deps)
		plan.Nodes[i].DependsOn = deps
	}

	// Cycle detection using Kahn's algorithm.
	inDegree := make(map[string]int, len(plan.Nodes))
	adj := make(map[string][]string, len(plan.Nodes))
	for _, n := range plan.Nodes {
		inDegree[n.ID] = len(n.DependsOn)
		for _, dep := range n.DependsOn {
			adj[dep] = append(adj[dep], n.ID)
		}
	}
	queue := make([]string, 0, len(plan.Nodes))
	for _, n := range plan.Nodes {
		if inDegree[n.ID] == 0 {
			queue = append(queue, n.ID)
		}
	}
	visited := 0
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		visited++
		for _, nxt := range adj[cur] {
			inDegree[nxt]--
			if inDegree[nxt] == 0 {
				queue = append(queue, nxt)
			}
		}
	}
	if visited != len(plan.Nodes) {
		return fmt.Errorf("%w: task plan contains a cycle", ErrCycleDetected)
	}
	return nil
}

// ValidateTaskDependencies checks parent/child and inter-task dependencies
// within the same scope for cycles and cross-scope violations (REQ-OR-02).
func ValidateTaskDependencies(target Task, scopeTasks []Task) error {
	taskMap := make(map[string]Task, len(scopeTasks)+1)
	for _, t := range scopeTasks {
		taskMap[t.ID] = t
	}
	taskMap[target.ID] = target

	// Check parent and depends_on references exist in the same scope.
	if target.ParentTaskID != "" {
		if target.ParentTaskID == target.ID {
			return fmt.Errorf("%w: task cannot be its own parent", ErrCycleDetected)
		}
		parent, ok := taskMap[target.ParentTaskID]
		if !ok {
			return fmt.Errorf("%w: parent task %q not found in scope", ErrCrossScope, target.ParentTaskID)
		}
		if !parent.Scope.Equal(target.Scope) {
			return fmt.Errorf("%w: parent task %q belongs to another scope", ErrCrossScope, target.ParentTaskID)
		}
	}
	for _, depID := range target.DependsOnTasks {
		if depID == target.ID {
			return fmt.Errorf("%w: task cannot depend on itself", ErrCycleDetected)
		}
		dep, ok := taskMap[depID]
		if !ok {
			return fmt.Errorf("%w: dependency task %q not found in scope", ErrCrossScope, depID)
		}
		if !dep.Scope.Equal(target.Scope) {
			return fmt.Errorf("%w: dependency task %q belongs to another scope", ErrCrossScope, depID)
		}
	}

	// DFS across combined parent + depends_on edges starting from target.
	const (
		unvisited = 0
		visiting  = 1
		done      = 2
	)
	state := make(map[string]int, len(taskMap))
	var dfs func(id string) error
	dfs = func(id string) error {
		state[id] = visiting
		t, ok := taskMap[id]
		if ok {
			var next []string
			if t.ParentTaskID != "" {
				next = append(next, t.ParentTaskID)
			}
			next = append(next, t.DependsOnTasks...)
			for _, nid := range next {
				switch state[nid] {
				case visiting:
					return fmt.Errorf("%w: cycle across task/parent dependencies involving %q", ErrCycleDetected, nid)
				case unvisited:
					if err := dfs(nid); err != nil {
						return err
					}
				}
			}
		}
		state[id] = done
		return nil
	}
	for id := range taskMap {
		if state[id] == unvisited {
			if err := dfs(id); err != nil {
				return err
			}
		}
	}
	return nil
}

// ComputeProgress computes completed/total applicable work nodes (REQ-OR-04,
// api-contract.md). Skipped nodes are excluded from the denominator; check-only
// and decision-only nodes are shown separately and do not inflate work count;
// the coordinator root is never in Plan.Nodes.
func ComputeProgress(plan Plan) Progress {
	var completed, total int
	for _, n := range plan.Nodes {
		if n.Kind == "check" || n.Kind == "decision" || n.Kind == answerNodeKind {
			continue
		}
		if n.State == NodeSkipped {
			continue
		}
		total++
		if n.State == NodePassed {
			completed++
		}
	}
	return Progress{
		Completed:         completed,
		Total:             total,
		NoApplicableSteps: total == 0,
	}
}

// EvaluateNodeReadiness reports whether nodeID is ready to run, or returns a
// human-readable pending/blocking reason if prerequisites are missing
// (REQ-OR-05, REQ-OR-11).
func EvaluateNodeReadiness(task Task, nodeID string, scopeTasks map[string]Task) (ready bool, reason string) {
	// Check task-level dependencies first (e.g., canceled/failed predecessor task).
	for _, depTaskID := range task.DependsOnTasks {
		depTask, ok := scopeTasks[depTaskID]
		if !ok {
			return false, fmt.Sprintf("waiting on missing dependency task %s", depTaskID)
		}
		switch depTask.State {
		case TaskDone:
		case TaskCanceled:
			return false, fmt.Sprintf("blocked: dependency task %s was canceled", depTaskID)
		case TaskFailed:
			return false, fmt.Sprintf("blocked: dependency task %s failed", depTaskID)
		default:
			return false, fmt.Sprintf("waiting for dependency task %s (%s)", depTaskID, depTask.State)
		}
	}

	nodeByID := make(map[string]PlanNode, len(task.Plan.Nodes))
	for _, n := range task.Plan.Nodes {
		nodeByID[n.ID] = n
	}
	node, ok := nodeByID[nodeID]
	if !ok {
		return false, "node not found"
	}
	if node.State != NodePending && node.State != NodeQueued {
		return false, fmt.Sprintf("node is %s", node.State)
	}
	if task.leadHas(nodeID) {
		return false, leadReads
	}
	if task.waitsForAgent(nodeID) {
		return false, noAgentYet
	}
	if task.reviewAsks(nodeID) {
		return false, "waiting for your decision about the review"
	}
	if task.stopping(nodeID) {
		return false, stillStopping
	}
	if task.asksExternal(nodeID) {
		return false, waitsForOwner
	}
	if task.waitsForPlanChange(node) != nil {
		return false, "waiting for your answer to the proposed plan"
	}

	// Check incoming edges: order edges accept passed or validly skipped;
	// input edges require a valid artifact reference with compatible version!
	for _, e := range task.Plan.Edges {
		if e.To != nodeID {
			continue
		}
		pred, exists := nodeByID[e.From]
		if !exists {
			return false, fmt.Sprintf("missing predecessor node %s", e.From)
		}
		if g, ok := task.unapproved(pred); ok {
			return false, fmt.Sprintf("waiting for your approval of %s: %s", pred.Title, g.Name)
		}
		if e.Kind == EdgeInput {
			if !hasValidArtifact(task, e.From, e.ArtifactName) {
				if pred.State == NodeSkipped {
					return false, fmt.Sprintf("blocked: required input %q from skipped step %s has no accepted artifact", e.ArtifactName, e.From)
				}
				if pred.State == NodePassed {
					return false, fmt.Sprintf("blocked: required input %q from %s is empty or invalid", e.ArtifactName, e.From)
				}
				if pred.State == NodeCanceled {
					return false, fmt.Sprintf("blocked: required input %q from canceled step %s", e.ArtifactName, e.From)
				}
				return false, fmt.Sprintf("waiting for required input %q from %s (%s)", e.ArtifactName, e.From, pred.State)
			}
			continue
		}
		// Order edge.
		switch pred.State {
		case NodePassed, NodeSkipped:
		case NodeCanceled:
			return false, fmt.Sprintf("blocked: predecessor %s was canceled", e.From)
		case NodeFailed:
			return false, fmt.Sprintf("blocked: predecessor %s failed", e.From)
		default:
			return false, fmt.Sprintf("waiting for %s (%s)", e.From, pred.State)
		}
	}

	// Also verify any depends_on not already covered by an edge.
	for _, depID := range node.DependsOn {
		pred, exists := nodeByID[depID]
		if !exists {
			return false, fmt.Sprintf("missing predecessor %s", depID)
		}
		if pred.State != NodePassed && pred.State != NodeSkipped {
			return false, fmt.Sprintf("waiting for %s (%s)", depID, pred.State)
		}
		if g, ok := task.unapproved(pred); ok {
			return false, fmt.Sprintf("waiting for your approval of %s: %s", pred.Title, g.Name)
		}
	}
	// Proof is only missing once the steps that record it are done.
	if node.Kind == "review" {
		if missing := task.missingForReview(node); len(missing) > 0 {
			return false, evidenceDiagnostic(missing)
		}
	}
	return true, ""
}

func hasValidArtifact(task Task, producerNode, artifactName string) bool {
	for _, a := range task.Artifacts {
		if !a.Valid || a.InvalidatedAt != nil {
			continue
		}
		if artifactName != "" && a.Name != artifactName {
			continue
		}
		if producerNode != "" && a.ProducerNode != "" && a.ProducerNode != producerNode {
			// Accept an explicitly linked pre-approved artifact (ProducerNode == "" or "external")
			// even when the step was skipped (REQ-OR-05)!
			if a.ProducerNode != "external" {
				continue
			}
		}
		if strings.TrimSpace(a.Summary) == "" && strings.TrimSpace(a.Path) == "" && strings.TrimSpace(a.CandidateRef) == "" && len(a.Metadata) == 0 {
			continue
		}
		return true
	}
	return false
}

// DescendantNodes returns all transitive downstream nodes of startNodeID in plan.
func DescendantNodes(plan Plan, startNodeID string) []string {
	adj := make(map[string][]string)
	for _, e := range plan.Edges {
		adj[e.From] = append(adj[e.From], e.To)
	}
	for _, n := range plan.Nodes {
		for _, dep := range n.DependsOn {
			adj[dep] = append(adj[dep], n.ID)
		}
	}
	seen := map[string]bool{}
	var out []string
	var walk func(string)
	walk = func(id string) {
		for _, nxt := range adj[id] {
			if seen[nxt] {
				continue
			}
			seen[nxt] = true
			out = append(out, nxt)
			walk(nxt)
		}
	}
	walk(startNodeID)
	slices.Sort(out)
	return out
}

// InvalidateEvidenceForNode invalidates checks, approvals and downstream
// artifacts/evidence when a node's candidate changes or fails review (REQ-OR-12,
// REQ-OR-13, AC-OR-08, AC-OR-10). Unaffected sibling nodes keep their evidence.
func InvalidateEvidenceForNode(task *Task, nodeID string, now time.Time) []string {
	return task.invalidateFrom(nodeID, false, now)
}

// recheckStep makes a finished step compare its inputs again. It keeps its
// result when they did not change, and the steps after it do the same.
func (t *Task) recheckStep(nodeID string, now time.Time) {
	if i := findNodeIndex(t.Plan.Nodes, nodeID); i >= 0 && t.Plan.Nodes[i].State == NodePassed {
		t.invalidateFrom(nodeID, true, now)
	}
}

// invalidateFrom is the shared part. With recheck the step itself may keep its
// result too.
func (t *Task) invalidateFrom(nodeID string, recheck bool, now time.Time) []string {
	affected := map[string]bool{nodeID: true}
	descendants := DescendantNodes(t.Plan, nodeID)
	for _, d := range descendants {
		affected[d] = true
	}
	for _, n := range t.Plan.Nodes {
		if t.project() && n.ID != nodeID && (n.staysFinished() && n.State == NodePassed || t.outcomeUnknown(n.ID)) {
			delete(affected, n.ID)
		}
	}
	descendants = slices.DeleteFunc(descendants, func(id string) bool { return !affected[id] })
	t.outdateEvidence(affected, "")
	t.reopenDoneWhen(affected, false)
	ts := now.UTC()
	for i := range t.Checks {
		if affected[t.Checks[i].NodeID] && t.Checks[i].Status != "invalidated" {
			if t.project() {
				t.Checks[i].Prior = t.Checks[i].Status
			}
			t.Checks[i].Status = "invalidated"
			t.Checks[i].InvalidatedAt = &ts
		}
	}
	for i := range t.Decisions {
		// The answer to a question of a worker holds for every later try.
		if d := t.Decisions[i]; affected[d.NodeID] && d.Status == "resolved" && d.Kind != workerQuestion {
			if t.project() {
				t.Decisions[i].Prior = d.Status
			}
			t.Decisions[i].Status = "invalidated"
		}
	}
	for i := range t.Artifacts {
		if t.Artifacts[i].ProducerNode != "" && affected[t.Artifacts[i].ProducerNode] && (recheck || t.Artifacts[i].ProducerNode != nodeID) {
			t.Artifacts[i].Valid = false
			t.Artifacts[i].InvalidatedAt = &ts
		}
	}
	// Reset affected non-skipped descendants back to pending so they rerun on new evidence.
	for i := range t.Plan.Nodes {
		n := &t.Plan.Nodes[i]
		if n.ID == nodeID && !recheck {
			n.Recheck = false
			continue
		}
		if affected[n.ID] && n.State != NodeSkipped && n.State != NodePending && n.State != NodeRunning && n.State != NodeReviewing {
			// A Project step first compares its inputs and may keep its result.
			n.Recheck = n.Recheck || t.project() && n.State == NodePassed
			n.State = NodePending
			n.Reason = fmt.Sprintf("rechecking after %s changed", nodeID)
		}
	}
	return descendants
}

// reopenTargets returns every non-skipped work step that no other non-skipped
// work step depends on, falling back to non-skipped nodes when no work step applies.
func reopenTargets(plan Plan) []string {
	workNodes := map[string]bool{}
	for _, n := range plan.Nodes {
		if n.Kind == "work" && n.State != NodeSkipped {
			workNodes[n.ID] = true
		}
	}
	var targets []string
	for _, n := range plan.Nodes {
		if !workNodes[n.ID] {
			continue
		}
		hasDependentWork := false
		for _, desc := range DescendantNodes(plan, n.ID) {
			if workNodes[desc] {
				hasDependentWork = true
				break
			}
		}
		if !hasDependentWork {
			targets = append(targets, n.ID)
		}
	}
	if len(targets) == 0 {
		for _, n := range plan.Nodes {
			if n.State != NodeSkipped {
				targets = append(targets, n.ID)
			}
		}
	}
	return targets
}

// EvaluateApplicability evaluates stage applicability rules for a task brief
// and task type (REQ-OR-04, AC-OR-07). A bug label alone never waives design if
// layout/interaction design is required.
func EvaluateApplicability(stage Stage, taskType, brief string) (skip bool, ruleID, reason string) {
	lowerBrief := strings.ToLower(brief)
	lowerType := strings.ToLower(strings.TrimSpace(taskType))

	noVisualSignal := strings.Contains(lowerBrief, "no visual change") ||
		strings.Contains(lowerBrief, "without visual change") ||
		strings.Contains(lowerBrief, "parsing bug") ||
		strings.Contains(lowerBrief, "parser bug") ||
		strings.Contains(lowerBrief, "parser-only") ||
		strings.Contains(lowerBrief, "approved design") ||
		strings.Contains(lowerBrief, "using an approved design")

	// Explicit layout/visual/UI design signals block skipping design even on a bug!
	needsVisualDesign := strings.Contains(lowerBrief, "layout") ||
		strings.Contains(lowerBrief, "interaction design") ||
		strings.Contains(lowerBrief, "new screen") ||
		strings.Contains(lowerBrief, "new settings screen") ||
		strings.Contains(lowerBrief, "ui redesign") ||
		(!noVisualSignal && strings.Contains(lowerBrief, "visual change")) ||
		strings.Contains(lowerBrief, "design and build")

	for _, rule := range stage.ApplicabilityRules {
		if !rule.AllowSkip {
			continue
		}
		if rule.RequireWhen != "" && strings.Contains(lowerBrief, strings.ToLower(rule.RequireWhen)) {
			return false, "", ""
		}
		switch rule.SkipWhen {
		case "non_visual_bug", "no_visual_change":
			if needsVisualDesign {
				return false, "", ""
			}
			isBug := lowerType == "bug" || strings.Contains(lowerBrief, "bug") || strings.Contains(lowerBrief, "fix")
			if noVisualSignal && (isBug || strings.Contains(lowerBrief, "approved design")) {
				desc := rule.Description
				if desc == "" {
					desc = "Non-visual change requires no design stage"
				}
				return true, rule.ID, desc
			}
		case "approved_design_provided":
			if strings.Contains(lowerBrief, "approved design") {
				return true, rule.ID, "Using linked approved design"
			}
		default:
			if rule.SkipWhen != "" && strings.Contains(lowerBrief, strings.ToLower(rule.SkipWhen)) && !needsVisualDesign {
				return true, rule.ID, rule.Description
			}
		}
	}
	return false, "", ""
}

// CheckRequiredGates verifies that all applicable required gates (automated
// checks, independent review, human approvals, publication receipts) have valid
// evidence bound to the current candidate (REQ-OR-05, REQ-OR-12, REQ-OR-13).
func CheckRequiredGates(task Task, stages []Stage) (bool, string, map[string]any) {
	if missing := task.missingEvidence("", ""); len(missing) > 0 {
		return false, evidenceDiagnostic(missing), map[string]any{"kind": "evidence_missing", "request_id": missing[0].ID}
	}
	progress := ComputeProgress(task.Plan)
	if progress.NoApplicableSteps && task.Outcome == "" {
		return false, "No applicable steps; explicit disposition required", map[string]any{
			"reason": "no_applicable_steps",
		}
	}

	// Every non-skipped work/review node must have passed.
	for _, n := range task.Plan.Nodes {
		if n.State == NodeSkipped {
			continue
		}
		if n.State != NodePassed {
			return false, fmt.Sprintf("Step %q is still %s", n.Title, n.State), map[string]any{
				"node_id": n.ID,
				"state":   string(n.State),
			}
		}
		// Check per-node required gates.
		for _, g := range n.Checks {
			if !g.Required {
				continue
			}
			if !gateSatisfied(task, n.ID, n.CandidateRef, g) {
				return false, fmt.Sprintf("Required gate %q on %q has not passed", g.Name, n.Title), map[string]any{
					"node_id": n.ID,
					"gate_id": g.ID,
					"kind":    g.Kind,
				}
			}
		}
	}

	for _, item := range task.DoneWhen {
		if item.Status != "met" && item.Status != "accepted" {
			return false, item.Text, map[string]any{"done_when_id": item.ID}
		}
	}
	// Check stage-level required gates. A stage does not apply only when all of
	// its steps were skipped.
	skipped, applies := map[string]bool{}, map[string]bool{}
	for _, n := range task.Plan.Nodes {
		if n.State == NodeSkipped {
			skipped[n.StageID] = true
		} else {
			applies[n.StageID] = true
		}
	}
	for _, st := range stages {
		if skipped[st.ID] && !applies[st.ID] {
			continue
		}
		for _, g := range st.Gates {
			if !g.Required {
				continue
			}
			if !stageGateSatisfied(task, st.ID, g) {
				return false, fmt.Sprintf("Required gate %q in stage %q is still pending", g.Name, st.Name), map[string]any{
					"stage_id": st.ID,
					"gate_id":  g.ID,
					"kind":     g.Kind,
				}
			}
		}
	}

	// Ensure no pending blocking decisions remain.
	for _, d := range task.Decisions {
		if d.Status == "pending" && d.Kind != "done_when_change" {
			return false, fmt.Sprintf("Decision %q is still pending", d.Action), map[string]any{
				"decision_id": d.ID,
				"kind":        d.Kind,
			}
		}
	}
	return true, "", nil
}

func gateSatisfied(task Task, nodeID, candidateRef string, g StageGate) bool {
	if g.Kind == "human_approval" {
		return slices.ContainsFunc(task.Decisions, func(d Decision) bool {
			return (d.NodeID == "" || d.NodeID == nodeID) && d.approves(g, candidateRef)
		})
	}
	for _, c := range task.Checks {
		if c.Status != "passed" || c.InvalidatedAt != nil {
			continue
		}
		if c.NodeID != "" && nodeID != "" && c.NodeID != nodeID {
			continue
		}
		if g.ID != "" && c.GateID != "" && c.GateID != g.ID {
			continue
		}
		if g.Kind != "" && c.Kind != g.Kind {
			continue
		}
		if candidateRef != "" && c.CandidateRef != "" && c.CandidateRef != candidateRef {
			continue
		}
		// Enforce independent review: a worker's self-report cannot approve its own work!
		if g.Kind == "agent_review" {
			for _, n := range task.Plan.Nodes {
				if n.ID == nodeID && n.Kind == "work" && n.Assignee != "" && c.Reviewer == n.Assignee {
					return false
				}
			}
		}
		return true
	}
	return false
}

// latestCandidate is the output of the last step that made one.
func latestCandidate(plan Plan) string {
	latest := ""
	for _, n := range plan.Nodes {
		if n.State != NodeSkipped && n.CandidateRef != "" {
			latest = n.CandidateRef
		}
	}
	return latest
}

func stageGateSatisfied(task Task, stageID string, g StageGate) bool {
	if g.Kind == "human_approval" {
		// An approval given when the step ended still counts after later steps. It
		// also covers the steps of the stage that this step builds on.
		covered := map[string]bool{}
		for _, n := range task.Plan.Nodes {
			if n.StageID == stageID && n.State == NodePassed && gateSatisfied(task, n.ID, n.CandidateRef, g) {
				covered[n.ID] = true
				for id := range ancestorNodes(task.Plan, n.ID) {
					covered[id] = true
				}
			}
		}
		steps, approved := 0, 0
		for _, n := range task.Plan.Nodes {
			if n.StageID == stageID && n.State == NodePassed && !n.leadOnly() {
				steps++
				if covered[n.ID] {
					approved++
				}
			}
		}
		if steps > 0 && steps == approved {
			return true
		}
	}
	latest := latestCandidate(task.Plan)
	if g.Kind == "human_approval" {
		return slices.ContainsFunc(task.Decisions, func(d Decision) bool {
			return (d.StageID == stageID || d.StageID == "" && d.GateID == "") && d.approves(g, latest)
		})
	}
	if g.Kind == "publication_receipt" {
		for _, a := range task.Artifacts {
			if a.Kind == "receipt" && a.Valid && a.InvalidatedAt == nil {
				return true
			}
		}
		for _, c := range task.Checks {
			if c.Kind == "publication_receipt" && c.Status == "passed" && c.InvalidatedAt == nil {
				return true
			}
		}
		return false
	}
	for _, c := range task.Checks {
		if c.Status != "passed" || c.InvalidatedAt != nil {
			continue
		}
		if g.ID != "" && c.GateID != "" && c.GateID != g.ID {
			continue
		}
		if g.Kind != "" && c.Kind != g.Kind {
			continue
		}
		if latest != "" && c.CandidateRef != "" && c.CandidateRef != latest {
			continue
		}
		// Independent review check: reviewer cannot be the sole worker of the reviewed work node.
		if g.Kind == "agent_review" && c.Reviewer != "" {
			selfApproved := false
			for _, n := range task.Plan.Nodes {
				if n.ID == c.NodeID && n.Kind == "work" && n.Assignee == c.Reviewer {
					selfApproved = true
					break
				}
			}
			if selfApproved {
				continue
			}
		}
		return true
	}
	// A passed review counts when it belongs to this stage or covers all its work.
	if g.Kind == "agent_review" {
		for _, r := range task.Plan.Nodes {
			if r.Kind != "review" || r.State != NodePassed {
				continue
			}
			covered := ancestorNodes(task.Plan, r.ID)
			missed := slices.ContainsFunc(task.Plan.Nodes, func(n PlanNode) bool {
				return n.StageID == stageID && n.Kind == "work" && n.State != NodeSkipped && !covered[n.ID] && len(r.DependsOn) > 0
			})
			if r.StageID == stageID || !missed {
				return true
			}
		}
	}
	return false
}

// approves reports whether the owner approved gate g for the output ref.
// Decisions of older versions name no gate and count for each one.
func (d Decision) approves(g StageGate, ref string) bool {
	if d.Status != "resolved" || d.Kind != "gate_approval" && d.Kind != "publish_approval" {
		return false
	}
	if d.Resolution != "approve" && d.Resolution != "approved" && d.Resolution != "yes" {
		return false
	}
	if d.GateID == "" {
		return ref == "" || d.CandidateRef == "" || d.CandidateRef == ref
	}
	return d.GateID == g.ID && d.CandidateRef == ref
}
