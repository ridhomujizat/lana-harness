package orchestration

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

const maxPlanHistory = 50

// summary says in one line what a change does.
func (c planChange) summary() string {
	names := func(refs []StepRef) string {
		var out []string
		for _, r := range refs[:min(len(refs), 3)] {
			out = append(out, fmt.Sprintf("%q", capRunes(r.Title, 60)))
		}
		if more := len(refs) - len(out); more > 0 {
			out = append(out, fmt.Sprintf("%d more", more))
		}
		return strings.Join(out, ", ")
	}
	var parts []string
	add := func(word string, refs []StepRef) {
		if len(refs) > 0 {
			parts = append(parts, word+" "+names(refs))
		}
	}
	if c.restored > 0 {
		parts = append(parts, fmt.Sprintf("goes back to plan %d", c.restored))
	}
	add("adds", c.impact.Added)
	add("changes", c.impact.Changed)
	add("changes the order of", c.impact.Dependencies)
	add("removes", c.impact.Removed)
	for _, k := range c.contracts {
		parts = append(parts, fmt.Sprintf("writes the contract %q", k.Name))
	}
	if c.title != "" {
		parts = append(parts, fmt.Sprintf("renames the task to %q", c.title))
	}
	if c.brief != "" {
		parts = append(parts, fmt.Sprintf("describes the whole task as %q", capRunes(c.brief, 1500)))
	}
	if len(parts) == 0 {
		return "The steps stay the same."
	}
	s := strings.Join(parts, "; ")
	return strings.ToUpper(s[:1]) + s[1:] + "."
}

// recordPlanChange saves the earlier definition of the steps that a change
// touches. It runs before the new plan is in place.
func (t *Task) recordPlanChange(c planChange, actor, reason string, now time.Time) {
	h := PlanChange{
		Revision: t.PlanRevision, Actor: actor, Reason: capRunes(RedactSensitive(strings.TrimSpace(reason)), 1000), Summary: c.summary(),
		Added: c.added, Changed: c.changed, Removed: c.removed, Restored: c.restored, At: now,
	}
	for _, n := range t.Plan.Nodes {
		if !slices.Contains(c.changed, n.ID) && !slices.Contains(c.removed, n.ID) {
			continue
		}
		d := n.definition()
		if n.State == NodeSkipped {
			d.State, d.Reason = n.State, n.Reason
		}
		h.Before = append(h.Before, d)
		for _, e := range t.Plan.Edges {
			if e.To == n.ID && e.Kind == EdgeInput {
				h.Edges = append(h.Edges, e)
			}
		}
	}
	t.PlanHistory = append(t.PlanHistory, h)
	if extra := len(t.PlanHistory) - maxPlanHistory; extra > 0 {
		t.PlanHistory = slices.Delete(t.PlanHistory, 0, extra)
	}
}

// earlierPlan undoes the saved changes after a revision. States and results of
// the steps stay, required checks stay, and so does a finished external action.
func (t *Task) earlierPlan(revision int) (Plan, error) {
	if len(t.PlanHistory) == 0 || revision < t.PlanHistory[0].Revision-1 || revision >= t.PlanHistory[len(t.PlanHistory)-1].Revision {
		return Plan{}, codedErr(ErrInvalidInput, "unknown_plan_revision", fmt.Sprintf("there is no saved plan %d to go back to", revision), nil)
	}
	next := cloneJSON(t.Plan)
	external := func(id string) bool {
		n := findPlanNodeByID(t.Plan, id)
		return n.SideEffectRisk && n.State == NodePassed
	}
	for i := len(t.PlanHistory) - 1; i >= 0 && t.PlanHistory[i].Revision > revision; i-- {
		h := t.PlanHistory[i]
		next.Nodes = slices.DeleteFunc(next.Nodes, func(n PlanNode) bool { return slices.Contains(h.Added, n.ID) && !external(n.ID) })
		for _, d := range h.Before {
			if external(d.ID) {
				continue
			}
			j := findNodeIndex(next.Nodes, d.ID)
			if j < 0 {
				j = len(next.Nodes)
				next.Nodes = append(next.Nodes, d)
				// A step that finished before keeps its result when its inputs did not change.
				next.Nodes[j].Recheck = d.State == NodePending && t.lastCompleted(d.ID) != nil
			} else {
				cur := next.Nodes[j]
				d.Checks = mergeRequiredChecks(cur.Checks, d.Checks)
				d.SideEffectRisk = d.SideEffectRisk || cur.SideEffectRisk // An action outside the project stays one.
				next.Nodes[j] = cur.define(d)
				if cur.State == NodeSkipped && d.State != NodeSkipped {
					next.Nodes[j].State, next.Nodes[j].Reason = NodePending, ""
				} else if d.State == NodeSkipped && cur.State == NodePending {
					next.Nodes[j].State, next.Nodes[j].Reason = NodeSkipped, cmp.Or(d.Reason, "Skipped")
				}
			}
			next.Edges = slices.DeleteFunc(next.Edges, func(e PlanEdge) bool { return e.To == d.ID })
			for _, e := range h.Edges {
				if e.To == d.ID {
					next.Edges = append(next.Edges, e)
				}
			}
		}
	}
	// Steps that Lana added later, or that must stay, can point at a step that is gone.
	known := func(id string) bool { return findNodeIndex(next.Nodes, id) >= 0 }
	for i := range next.Nodes {
		next.Nodes[i].DependsOn = slices.DeleteFunc(next.Nodes[i].DependsOn, func(id string) bool { return !known(id) })
	}
	next.Edges = slices.DeleteFunc(next.Edges, func(e PlanEdge) bool { return !known(e.From) || !known(e.To) })
	return next, nil
}
