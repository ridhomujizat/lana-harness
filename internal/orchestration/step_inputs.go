package orchestration

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// artifactFrom returns the current version of an output of a step, or of a
// contract when producer is empty.
func (t *Task) artifactFrom(producer, name string) *Artifact {
	for i := len(t.Artifacts) - 1; i >= 0; i-- {
		a := &t.Artifacts[i]
		if !a.Valid || a.InvalidatedAt != nil || name != "" && !strings.EqualFold(a.Name, name) {
			continue
		}
		if a.ProducerNode == producer || producer != "" && a.ProducerNode == "external" {
			return a
		}
	}
	return nil
}

// contract returns the current version of a shared contract.
func (t *Task) contract(name string) *Artifact {
	for i := len(t.Artifacts) - 1; i >= 0; i-- {
		if a := &t.Artifacts[i]; a.Kind == KindContract && a.Valid && a.InvalidatedAt == nil && strings.EqualFold(a.Name, name) {
			return a
		}
	}
	return nil
}

// consumedInputs lists what a step works from now. A step that names the outputs
// it needs depends on those only; else it takes the whole result of the step
// before it.
func (t *Task) consumedInputs(n PlanNode) []ConsumedInput {
	var out []ConsumedInput
	named := map[string]bool{}
	of := func(a *Artifact) ConsumedInput {
		return ConsumedInput{Name: a.Name, ProducerNode: a.ProducerNode, ArtifactID: a.ID, Version: a.Version, Digest: a.Digest}
	}
	for _, name := range n.Contracts {
		if a := t.contract(name); a != nil {
			out = append(out, of(a))
		} else {
			out = append(out, ConsumedInput{Name: name})
		}
	}
	for _, e := range t.Plan.Edges {
		if e.To != n.ID || e.Kind != EdgeInput {
			continue
		}
		named[e.From] = true
		if a := t.artifactFrom(e.From, e.ArtifactName); a != nil {
			out = append(out, of(a))
		} else {
			out = append(out, ConsumedInput{Name: e.ArtifactName, ProducerNode: e.From})
		}
	}
	for _, p := range t.Plan.Nodes {
		if slices.Contains(n.DependsOn, p.ID) && !named[p.ID] && p.State != NodeSkipped {
			out = append(out, ConsumedInput{ProducerNode: p.ID, Digest: p.OutputDigest})
		}
	}
	return out
}

// inputKey identifies the work of a step: its assignment and the content of its
// inputs. It is empty when one of them is unknown, and then nothing is reused.
func inputKey(n PlanNode, inputs []ConsumedInput) string {
	digests := []string{}
	for _, in := range inputs {
		if in.Digest == "" {
			return ""
		}
		digests = append(digests, in.ProducerNode+"\x00"+strings.ToLower(in.Name)+"\x00"+in.Digest)
	}
	slices.Sort(digests)
	return textDigest(stepKey(n) + "\n" + strings.Join(digests, "\n"))
}

// stepKey identifies the assignment of a step without its inputs.
func stepKey(n PlanNode) string {
	b, _ := json.Marshal([]any{n.Kind, n.Goal, n.Instructions, n.ScopePaths, n.ExpectedOutputs, n.AcceptanceCriteria, n.Checks})
	return textDigest(string(b))
}

// lastCompleted returns the newest finished attempt of a step.
func (t *Task) lastCompleted(nodeID string) *Attempt {
	for i := len(t.Attempts) - 1; i >= 0; i-- {
		if a := &t.Attempts[i]; a.NodeID == nodeID && a.State == "completed" {
			return a
		}
	}
	return nil
}

// reuseUnchanged passes the steps again whose assignment and inputs still have
// the same content as when they finished. The rest runs again, from its earlier
// result, and hears what changed.
func (t *Task) reuseUnchanged(events *[]Event, now time.Time) (changed bool) {
	if !t.project() {
		return false
	}
	own := *t
	own.DependsOnTasks = nil
	for again := true; again; {
		again = false
		for i := range t.Plan.Nodes {
			n := &t.Plan.Nodes[i]
			if !n.Recheck || n.State != NodePending || n.Kind == "review" && !t.reviewHolds(*n) {
				continue
			}
			own.Plan, own.Artifacts, own.Decisions = t.Plan, t.Artifacts, t.Decisions
			if ready, _ := EvaluateNodeReadiness(own, n.ID, nil); !ready {
				continue
			}
			n.Recheck = false
			changed, again = true, true
			att := t.lastCompleted(n.ID)
			if att == nil {
				continue
			}
			inputs := t.consumedInputs(*n)
			if key := inputKey(*n, inputs); key != "" && key == att.InputKey {
				t.passAgain(n, att)
				*events = append(*events, taskEvent(t.Scope, *t, "node.reused", "system", map[string]any{"node_id": n.ID, "attempt_id": att.ID, "reason": "The inputs did not change."}, now))
				continue
			}
			if n.ResumeRef == "" {
				n.ResumeRef = att.CandidateRef
			}
			n.Recovery = "Runs again because " + changedInputs(att.Inputs, inputs, *t) + ". Reuse the earlier result and change only what this affects."
		}
	}
	return changed
}

// passAgain restores the result of a step and what was checked about it.
func (t *Task) passAgain(n *PlanNode, att *Attempt) {
	n.State, n.Reason, n.Recovery = NodePassed, "", ""
	if n.Kind == "review" {
		t.keepReview(*att)
	}
	n.CandidateRef, n.WorktreePath = att.CandidateRef, att.WorktreePath
	for i := range t.Artifacts {
		if a := &t.Artifacts[i]; a.ProducerNode == n.ID && a.SupersededBy == "" {
			a.Valid, a.InvalidatedAt = true, nil
		}
	}
	for i := range t.Checks {
		if c := &t.Checks[i]; c.NodeID == n.ID && c.AttemptID == att.ID && c.Prior != "" {
			c.Status, c.Prior, c.InvalidatedAt = c.Prior, "", nil
		}
	}
	for i := range t.Decisions {
		if d := &t.Decisions[i]; d.NodeID == n.ID && d.Prior != "" && d.CandidateRef == att.CandidateRef {
			d.Status, d.Prior = d.Prior, ""
		}
	}
	for i := range t.Evidence {
		if e := &t.Evidence[i]; e.NodeID == n.ID && e.AttemptID == att.ID && e.CandidateRef == att.CandidateRef && e.Status == "outdated" {
			e.Status = "valid"
			if e.Origin == "owner" {
				e.Status = "waived"
			}
		}
	}
}

// changedInputs says in words which inputs differ from those of the last try.
func changedInputs(before, now []ConsumedInput, t Task) string {
	old := map[string]ConsumedInput{}
	for _, in := range before {
		old[in.ProducerNode+"\x00"+strings.ToLower(in.Name)] = in
	}
	var out []string
	for _, in := range now {
		was, known := old[in.ProducerNode+"\x00"+strings.ToLower(in.Name)]
		if known && was.Digest != "" && was.Digest == in.Digest {
			continue
		}
		name := in.Name
		if name == "" {
			name = "the result of " + in.ProducerNode
			if i := findNodeIndex(t.Plan.Nodes, in.ProducerNode); i >= 0 {
				name = "the result of " + t.Plan.Nodes[i].Title
			}
		}
		if known && was.Version > 0 && in.Version > was.Version {
			name += fmt.Sprintf(" (version %d, before %d)", in.Version, was.Version)
		}
		out = append(out, name)
	}
	if len(out) == 0 {
		return "the assignment changed"
	}
	return strings.Join(out, ", ") + " changed"
}

// staleInputs reports whether a finished attempt worked from inputs that were
// replaced while it ran.
func (t *Task) staleInputs(n PlanNode, att Attempt) bool {
	if !t.project() || n.Kind == "review" {
		return false
	}
	for _, in := range att.Inputs {
		if in.ProducerNode == "" || in.ProducerNode == "external" {
			if a := t.contract(in.Name); a != nil && a.Digest != in.Digest {
				return true
			}
			continue
		}
		i := findNodeIndex(t.Plan.Nodes, in.ProducerNode)
		if i < 0 || !slices.Contains(n.DependsOn, in.ProducerNode) {
			continue
		}
		p := t.Plan.Nodes[i]
		if p.State != NodePassed && p.State != NodeSkipped {
			return true
		}
		if in.Name == "" {
			if p.OutputDigest != in.Digest {
				return true
			}
		} else if a := t.artifactFrom(p.ID, in.Name); a == nil || a.Digest != in.Digest {
			return true
		}
	}
	return false
}

// inputPrompt names the inputs of a step with their versions. A contract is
// short and comes in full; files are read in the work folder.
func (t *Task) inputPrompt(n PlanNode, inputs []ConsumedInput) string {
	var b strings.Builder
	for _, in := range inputs {
		if in.ArtifactID == "" {
			continue // The handover holds the report of that step.
		}
		i := slices.IndexFunc(t.Artifacts, func(a Artifact) bool { return a.ID == in.ArtifactID })
		if i < 0 {
			continue
		}
		a := t.Artifacts[i]
		fmt.Fprintf(&b, "\n- %s, version %d", a.Name, a.Version)
		if a.Path != "" {
			fmt.Fprintf(&b, ", at %s", a.Path)
		}
		if a.Kind == KindContract {
			fmt.Fprintf(&b, " (shared contract):\n%s", shorten(a.Summary, 6000))
		}
	}
	if b.Len() == 0 {
		return ""
	}
	return "\n\nInputs of this step. Work from exactly these versions:" + b.String()
}
