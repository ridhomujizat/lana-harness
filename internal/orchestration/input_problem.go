package orchestration

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// maxInputProblems is how often a step repairs an output that a consumer
// rejected before the owner is asked.
const maxInputProblems = 2

// producerOf finds the step that made an input of n. It is empty when the
// report does not say clearly enough which one.
func (t *Task) producerOf(n PlanNode, name string) (producer string, current *Artifact) {
	before := ancestorNodes(t.Plan, n.ID)
	found := map[string]bool{}
	for _, e := range t.Plan.Edges {
		if e.To == n.ID && e.Kind == EdgeInput && strings.EqualFold(e.ArtifactName, name) {
			found[e.From] = true
		}
	}
	if len(found) == 0 && name != "" {
		for _, a := range t.Artifacts {
			if before[a.ProducerNode] && (strings.EqualFold(a.Name, name) || a.Path != "" && strings.EqualFold(a.Path, name)) {
				found[a.ProducerNode] = true
			}
		}
	}
	if len(found) == 0 && t.contract(name) == nil {
		// Without a name that Lana knows, only a single source is clear.
		for _, p := range t.Plan.Nodes {
			if p.Kind == "work" && p.State != NodeSkipped && (slices.Contains(n.DependsOn, p.ID) || strings.EqualFold(p.ID, name)) && before[p.ID] {
				found[p.ID] = true
			}
		}
	}
	if len(found) != 1 {
		return "", nil
	}
	for id := range found {
		producer = id
	}
	return producer, t.artifactFrom(producer, name)
}

// rejectInput handles the report of a worker that cannot work with an input. The
// step that made the input repairs it, and the steps that use it are compared
// again after that. The lead decides when it is not clear who made it.
func (s *Service) rejectInput(ctx context.Context, t *Task, nIdx int, att *Attempt, p InputProblem, settings ScopeSettings, stages []Stage, events *[]Event, now time.Time) {
	n := &t.Plan.Nodes[nIdx]
	att.State, att.ReconciliationStatus, att.ErrorCode = "failed", "reconciled", CodeInvalidInput
	name := firstNonEmpty(p.Name, "an input")
	att.Error = fmt.Sprintf("Cannot work with %s: %s", name, p.Reason)
	producer, current := t.producerOf(*n, p.Name)
	data := map[string]any{"attempt_id": att.ID, "node_id": n.ID, "input": name, "version": p.Version, "producer": producer, "reason": p.Reason}

	if current != nil && p.Version > 0 && current.Version > p.Version {
		n.State, n.Reason = NodePending, fmt.Sprintf("%s already has a newer version", name)
		*events = append(*events, taskEvent(t.Scope, *t, "input.replaced", "system", data, now))
		return
	}
	*events = append(*events, taskEvent(t.Scope, *t, "input.rejected", n.Assignee, data, now))
	if producer == "" {
		s.askQuestion(ctx, t, n, att, stepQuestion{
			Question: fmt.Sprintf("This step cannot work with %s: %s Which step or contract must change, and how?", name, ensureSentence(p.Reason)),
			Why:      p.Evidence,
		}, settings, events, now)
		return
	}
	w := &t.Plan.Nodes[findNodeIndex(t.Plan.Nodes, producer)]
	if w.InputProblems >= maxInputProblems || w.SideEffectRisk {
		n.State, n.Reason = NodeNeedsInput, att.Error
		d := Decision{
			ID: newID("dec"), TaskID: t.ID, NodeID: n.ID, AttemptID: att.ID, Kind: "escalation", Action: "resolve_input",
			Reason:  fmt.Sprintf("%s was repaired %d times and %q still cannot work with it: %s", name, w.InputProblems, n.Title, p.Reason),
			Choices: []string{"retry", "reassign", "cancel"}, Status: "pending", CreatedAt: now,
		}
		t.Decisions = append(t.Decisions, d)
		t.holdFor(stages, d.Reason)
		*events = append(*events, taskEvent(t.Scope, *t, "decision.requested", "system", map[string]any{"decision_id": d.ID, "node_id": n.ID, "reason": d.Reason}, now))
		return
	}
	w.InputProblems++
	version := ""
	if p.Version > 0 {
		version = fmt.Sprintf(" version %d", p.Version)
	}
	note := fmt.Sprintf("The step %q cannot work with %s%s: %s", n.Title, name, version, p.Reason)
	if p.Evidence != "" {
		note += "\nEvidence: " + p.Evidence
	}
	t.reworkStep(w, note+"\nRepair only this and keep the rest.", now)
	w.Recovery = "Repairs " + name + " for " + n.Title + " and keeps the rest of the earlier result."
	n.State, n.Reason = NodePending, fmt.Sprintf("Waits for a corrected %s from %s", name, w.Title)
}

// holdFor puts the task in Need You.
func (t *Task) holdFor(stages []Stage, reason string) {
	needYou := findStageByKind(stages, StageNeedYou, StageNeedYou)
	if t.StageID != needYou {
		t.ReturnStageID, t.StageID = t.StageID, needYou
	}
	t.State, t.Reason = TaskNeedsInput, reason
}
