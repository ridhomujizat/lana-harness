package orchestration

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// A step that acts outside the project, such as publishing or sending, starts
// only after the owner allowed exactly that step. The approval mode never does
// that by itself: Full auto works within what the owner already allowed.

// stepSource is one place that a step takes its input from: the step that makes
// it, and the output by name when the plan names one.
type stepSource struct{ From, Name string }

// sources lists where the plan says that a step takes its inputs from. A
// step that records proof passes on what it got, and the other steps that Lana
// adds itself bring no content.
func (t *Task) sources(n PlanNode) []stepSource {
	var out []stepSource
	named := map[string]bool{}
	for _, e := range t.Plan.Edges {
		if e.To == n.ID && e.Kind == EdgeInput {
			named[e.From] = true
			out = append(out, stepSource{e.From, e.ArtifactName})
		}
	}
	for _, id := range n.DependsOn {
		switch p := findPlanNodeByID(t.Plan, id); {
		case named[id] || p.State == NodeSkipped || p.leadOnly():
		case p.Kind == "evidence":
			out = append(out, t.sources(p)...)
		default:
			out = append(out, stepSource{From: id})
		}
	}
	slices.SortFunc(out, func(a, b stepSource) int {
		return cmp.Or(strings.Compare(a.From, b.From), strings.Compare(a.Name, b.Name))
	})
	return slices.Compact(out)
}

func (s stepSource) key() string { return s.From + "#" + strings.ToLower(s.Name) }

// eachSource visits the inputs of a step, nearest first, and goes on with the
// inputs of the step that makes one when visit says so. When n itself names what
// it takes from a step, the other outputs of that step do not matter.
func (t *Task) eachSource(n PlanNode, visit func(src stepSource, from PlanNode) (deeper bool)) {
	named, seen := map[string]bool{}, map[string]bool{}
	for _, src := range t.sources(n) {
		named[src.From] = named[src.From] || src.Name != ""
	}
	for next := []PlanNode{n}; len(next) > 0; next = next[1:] {
		for _, src := range t.sources(next[0]) {
			from := findPlanNodeByID(t.Plan, src.From)
			if from.ID == "" || seen[src.key()] || src.Name == "" && named[src.From] {
				continue
			}
			seen[src.key()] = true
			if visit(src, from) {
				next = append(next, from)
			}
		}
	}
}

// terms identifies what a step does as the owner reads it: its texts, its
// criteria, the exact versions of its contracts and where its inputs come from.
// externalAction shows every part of it.
func (t *Task) terms(n PlanNode) string {
	list := func(l []string) []string { return append([]string{}, l...) }
	contracts, sources := []string{}, []string{}
	for _, name := range sortedStrings(n.Contracts) {
		if c := t.contract(name); c != nil {
			contracts = append(contracts, c.Name, fmt.Sprint(c.Version), c.Digest)
		} else {
			contracts = append(contracts, name)
		}
	}
	for _, src := range t.sources(n) {
		sources = append(sources, src.key())
	}
	return hashPayload([]any{n.Title, n.Goal, n.Instructions, list(n.AcceptanceCriteria), list(n.ExpectedOutputs), n.State == NodeSkipped, contracts, sources})
}

// made identifies the content of an input that is there. It is empty while the
// step that makes it still has to run or to compare its own inputs.
func (t *Task) made(src stepSource) string {
	p := findPlanNodeByID(t.Plan, src.From)
	if p.State != NodePassed || p.Recheck {
		return ""
	}
	of := func(a Artifact) []string {
		return []string{strings.ToLower(a.Name), fmt.Sprint(a.Version), cmp.Or(a.Digest, a.ID)}
	}
	if src.Name != "" {
		if a := t.artifactFrom(p.ID, src.Name); a != nil {
			return hashPayload(of(*a))
		}
	}
	whole := p.OutputDigest
	if a := t.lastCompleted(p.ID); whole == "" && a != nil {
		whole = a.ID // Nobody knows the content, so another run counts as another result.
	}
	parts := [][]string{{whole}}
	for _, a := range t.outputsOf(p.ID) {
		parts = append(parts, of(a))
	}
	return hashPayload(parts)
}

// outputsOf lists the current outputs of a step by name.
func (t *Task) outputsOf(id string) []Artifact {
	var out []Artifact
	for _, a := range t.Artifacts {
		if a.ProducerNode == id && a.SupersededBy == "" && a.Kind != KindOriginal {
			out = append(out, a)
		}
	}
	slices.SortFunc(out, func(a, b Artifact) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return out
}

// permit is what an answer of the owner allows an external step: its assignment,
// and for each input either the content that is there or, while it still has to
// be made, the assignment of the step that makes it. Every question uses it.
type permit struct {
	Action string            `json:"action"`
	Inputs map[string]string `json:"inputs,omitempty"`
}

const (
	inputMade    = "made:"
	inputPlanned = "plan:"
)

func (t *Task) permit(n PlanNode) string {
	p := permit{Action: t.terms(n), Inputs: map[string]string{}}
	t.eachSource(n, func(src stepSource, from PlanNode) bool {
		if content := t.made(src); content != "" {
			p.Inputs[src.key()] = inputMade + content
			return false
		}
		p.Inputs[src.key()] = inputPlanned + t.terms(from)
		return true
	})
	b, _ := json.Marshal(p)
	return string(b)
}

func parsePermit(text string) (p permit) {
	_ = json.Unmarshal([]byte(text), &p) // Anything else allows nothing.
	return p
}

// checkPermit compares a permit with what the step would do now. It counts when
// all of it is the same, and it is over when it can never count again. Between
// the two an input is made again and may still come out the same.
func (t *Task) checkPermit(n PlanNode, text string) (counts, over bool) {
	p := parsePermit(text)
	if p.Action != t.terms(n) {
		return false, true
	}
	counts = true
	t.eachSource(n, func(src stepSource, from PlanNode) bool {
		allowed := p.Inputs[src.key()]
		if strings.HasPrefix(allowed, inputPlanned) {
			over = over || allowed != inputPlanned+t.terms(from)
			return true
		}
		content := t.made(src)
		counts = counts && content != ""
		over = over || from.State == NodeSkipped || content != "" && allowed != inputMade+content
		return false
	})
	return counts && !over, over
}

// externalAllowed reports whether the owner allowed exactly what the step would
// do now. The approval of another step says nothing about it.
func (t *Task) externalAllowed(n PlanNode) bool {
	if !t.project() || !n.SideEffectRisk {
		return true
	}
	counts, _ := t.checkPermit(n, n.ExternalAllowed)
	return counts
}

// allowShown gives the external steps the permission that the question of d
// showed. A step that changed since then asks again before it starts.
func (t *Task) allowShown(d Decision) {
	for id, permit := range d.Allows {
		if i := findNodeIndex(t.Plan.Nodes, id); i >= 0 {
			t.Plan.Nodes[i].ExternalAllowed = permit
		}
	}
}

// planPermits lists what an approval of the whole plan allows.
func (t *Task) planPermits() map[string]string { return t.permits(t.externalSteps()) }

func (t *Task) permits(ids []string) map[string]string {
	out := map[string]string{}
	for _, id := range ids {
		out[id] = t.permit(findPlanNodeByID(t.Plan, id))
	}
	return out
}

// externalSteps lists the steps of the plan that act outside the project.
func (t *Task) externalSteps() []string {
	ids := []string{}
	for _, n := range t.Plan.Nodes {
		if t.project() && n.SideEffectRisk && n.State != NodeSkipped {
			ids = append(ids, n.ID)
		}
	}
	return ids
}

// StepsToAllow names the steps that wait for the owner's own permission, because
// they act outside the project.
func (t *Task) StepsToAllow() (titles []string) {
	if t.State.IsTerminal() {
		return nil
	}
	for _, n := range t.Plan.Nodes {
		if (n.State == NodePending || n.State == NodeQueued) && !t.externalAllowed(n) {
			titles = append(titles, n.Title)
		}
	}
	return titles
}

// forbidExternal takes the permission of a step back. A step that the owner left
// out acts only after a new answer, also when somebody brings it back.
func (t *Task) forbidExternal(ids []string) {
	for _, id := range ids {
		if i := findNodeIndex(t.Plan.Nodes, id); i >= 0 {
			t.Plan.Nodes[i].ExternalAllowed = ""
		}
	}
	for i := range t.Decisions {
		if d := &t.Decisions[i]; d.Kind == "publish_approval" && slices.Contains(ids, d.NodeID) {
			d.Status = "invalidated"
		}
	}
}

// forbidSwapped takes the permissions back that let a step work from a, a version
// that somebody reported instead of the step that makes it. The owner allowed
// what the plan delivers. A permission that holds the content compares it anyway.
func (t *Task) forbidSwapped(a Artifact) {
	uses := func(t *Task, id, text string) (found bool) {
		p := parsePermit(text)
		t.eachSource(findPlanNodeByID(t.Plan, id), func(src stepSource, _ PlanNode) bool {
			if !strings.HasPrefix(p.Inputs[src.key()], inputPlanned) {
				return false
			}
			same := strings.EqualFold(src.Name, a.Name)
			found = found || a.ProducerNode == src.From && (same || src.Name == "") || a.ProducerNode == "external" && same
			return true
		})
		return found
	}
	for i := range t.Plan.Nodes {
		if n := &t.Plan.Nodes[i]; n.ExternalAllowed != "" && uses(t, n.ID, n.ExternalAllowed) {
			n.ExternalAllowed = ""
		}
	}
	for i := range t.Decisions {
		d := &t.Decisions[i]
		if d.Status != "pending" || len(d.Allows) == 0 {
			continue
		}
		view, _ := t.asked(*d)
		maps.DeleteFunc(d.Allows, func(id, text string) bool { return uses(view, id, text) }) // renewApprovals asks again.
	}
}

// withChoices fills in the agent and the laptop that a step of an earlier plan
// did not name and has in the plan now. Lana chose them since then, so they are
// no change of the step.
func (plan Plan) withChoices(now Plan) Plan {
	plan = cloneJSON(plan)
	for i := range plan.Nodes {
		n, live := &plan.Nodes[i], findPlanNodeByID(now, plan.Nodes[i].ID)
		if live.ID == "" {
			continue
		}
		if n.DeviceID == "" {
			n.DeviceID, n.DeviceAuto = live.DeviceID, live.DeviceAuto
		}
		if n.ProfileID == "" || n.ProfileID == live.ProfileID {
			n.Assignee, n.ProfileID, n.ChoiceID = cmp.Or(n.Assignee, live.Assignee), live.ProfileID, cmp.Or(n.ChoiceID, live.ChoiceID)
			n.ProviderID, n.ModelID, n.Effort = cmp.Or(n.ProviderID, live.ProviderID), cmp.Or(n.ModelID, live.ModelID), cmp.Or(n.Effort, live.Effort)
		}
	}
	return plan
}

// asked returns the external steps that a question is about, and the task as its
// answer would leave it.
func (t *Task) asked(d Decision) (view *Task, ids []string) {
	switch {
	case d.Kind == "plan_approval":
		return t, t.externalSteps()
	case d.Kind == planChangeKind && d.Plan != nil:
		next := t.proposed(d)
		return &next, newExternal(t.Plan, next.Plan)
	case d.Kind == "publish_approval" || d.Kind == "reconcile_uncertain" && len(d.Allows) > 0:
		if findPlanNodeByID(t.Plan, d.NodeID).SideEffectRisk {
			return t, []string{d.NodeID}
		}
	}
	return t, nil
}

// renewApprovals ends the permissions and the questions of external steps that
// would now do something else than the owner allowed or reads. It runs after
// every change of a task. An answer to the earlier question then counts for
// nothing, because the new one has its own id.
func (t *Task) renewApprovals(now time.Time) {
	if !t.project() {
		return
	}
	for i := range t.Plan.Nodes {
		n := &t.Plan.Nodes[i]
		if n.ExternalAllowed == "" {
			continue
		}
		if _, over := t.checkPermit(*n, n.ExternalAllowed); over {
			n.ExternalAllowed = "" // Going back to the earlier text does not bring it back.
		}
	}
	dropped := false
	for i := range t.Decisions {
		d := &t.Decisions[i]
		if d.Status != "pending" {
			continue
		}
		view, ids := t.asked(*d)
		single := d.Kind == "publish_approval" || d.Kind == "reconcile_uncertain"
		if single && len(ids) == 0 || len(ids) == len(d.Allows) && !slices.ContainsFunc(ids, func(id string) bool {
			counts, _ := view.checkPermit(findPlanNodeByID(view.Plan, id), d.Allows[id])
			return !counts
		}) {
			continue
		}
		switch d.Kind {
		case "publish_approval":
			d.Status, dropped = "invalidated", true // The step asks again when it can start.
			continue
		case "reconcile_uncertain":
			k := slices.IndexFunc(t.Attempts, func(a Attempt) bool { return a.ID == d.AttemptID })
			if k < 0 {
				continue
			}
			d.Reason = t.againReason(findPlanNodeByID(t.Plan, d.NodeID), t.Attempts[k])
		case "plan_approval", planChangeKind:
			d.Reason = view.nameExternal(d.Reason, ids)
		default:
			continue
		}
		d.Allows, d.ID, d.CreatedAt = view.permits(ids), newID("dec"), now
	}
	if dropped && t.State == TaskNeedsInput && t.heldByOwner() == nil && t.stepAsks() == nil {
		t.State, t.Reason = TaskQueued, "" // It waited for that answer only.
	}
}

// after is the task as a proposed plan would leave it, for what its question says.
func (t *Task) after(c planChange) Task {
	next := cloneJSON(*t)
	next.Plan = cloneJSON(c.plan)
	for _, id := range c.redo {
		if i := findNodeIndex(next.Plan.Nodes, id); i >= 0 {
			next.Plan.Nodes[i].State = NodePending
		}
	}
	for _, k := range c.contracts {
		next.writeContract(k.Name, k.Text, t.UpdatedAt)
	}
	next.syncDoneWhen()
	return next
}

// proposed is the task as the open proposal d would leave it. The other steps
// went on since then.
func (t *Task) proposed(d Decision) Task {
	c := planChange{plan: d.Plan.withChoices(t.Plan)}
	for i := range c.plan.Nodes {
		n, live := &c.plan.Nodes[i], findPlanNodeByID(t.Plan, c.plan.Nodes[i].ID)
		if live.ID == "" {
			c.added = append(c.added, n.ID)
		} else if n.State != NodeSkipped && live.State != NodeSkipped {
			n.State, n.Recheck, n.CandidateRef, n.OutputDigest = live.State, live.Recheck, live.CandidateRef, live.OutputDigest
		}
	}
	if d.Edit != nil {
		for _, e := range d.Edit.Edits {
			if e.Contract != nil {
				c.contracts = append(c.contracts, PlanContract{Name: strings.TrimSpace(e.Contract.Name), Text: e.Contract.Text})
			}
		}
	}
	t.compare(&c)
	return t.after(c)
}

// newExternal lists the external steps that a changed plan adds. Its question
// names them.
func newExternal(before, after Plan) []string {
	ids := []string{}
	for _, n := range after.Nodes {
		if n.SideEffectRisk && !findPlanNodeByID(before, n.ID).SideEffectRisk {
			ids = append(ids, n.ID)
		}
	}
	return ids
}

const externalNote = ". These steps act outside the project, and your approval allows them: "

// nameExternal adds these external steps to the reason of a question about the
// plan. The owner must read what the answer allows.
func (t *Task) nameExternal(reason string, ids []string) string {
	reason, _, _ = strings.Cut(reason, externalNote)
	var titles, steps []string
	for _, id := range ids {
		n := findPlanNodeByID(t.Plan, id)
		titles, steps = append(titles, t.stepName(n)), append(steps, t.externalAction(n))
	}
	if len(steps) == 0 {
		return reason
	}
	if len(steps) > 1 { // All of them stand at the top, also when the first text is long.
		steps[0] = strings.Join(titles, ", ") + ".\n\n" + steps[0]
	}
	return strings.TrimSuffix(reason, ".") + externalNote + strings.Join(steps, "\n\n")
}

// stepName is the title of a step, with its id when another step is called the same.
func (t *Task) stepName(n PlanNode) string {
	name := fmt.Sprintf("%q", cmp.Or(n.Title, n.ID))
	if slices.ContainsFunc(t.Plan.Nodes, func(o PlanNode) bool { return o.ID != n.ID && o.Title == n.Title }) {
		name += " (" + n.ID + ")"
	}
	return name
}

// externalAction says everything that a permit of the step holds, with every text
// and never a part of it: what the step does and where its inputs come from. For
// an input that still has to be made it says how the step before it makes it.
func (t *Task) externalAction(n PlanNode) string {
	said := map[string]bool{}
	out := t.stepText(n, "\nWorks from: ", "\n", said)
	var steps []string
	t.eachSource(n, func(src stepSource, from PlanNode) bool {
		if t.made(src) != "" {
			return false
		}
		if !said["step "+from.ID] {
			said["step "+from.ID] = true
			steps = append(steps, "\n- "+t.stepText(from, "\n  from ", "\n  ", said))
		}
		return true
	})
	if len(steps) > 0 {
		out += "\nThese steps still have to make it:" + strings.Join(steps, "")
	}
	return out
}

// stepText is the assignment of a step in words. The text of a contract that
// was said already is not repeated, only its version.
func (t *Task) stepText(n PlanNode, from, line string, said map[string]bool) string {
	out := t.stepName(n)
	if goal := strings.TrimSpace(n.Goal); goal != "" && goal != n.Title {
		out += ": " + goal
	}
	if n.State == NodeSkipped {
		out += " (left out)"
	}
	if names := t.sourceNames(n); names != "" {
		out += from + names
	}
	for _, more := range [][2]string{{"Instructions", n.Instructions}, {"Must be true", strings.Join(n.AcceptanceCriteria, "; ")}, {"Delivers", strings.Join(n.ExpectedOutputs, ", ")}} {
		if text := strings.TrimSpace(more[1]); text != "" {
			out += line + more[0] + ": " + text
		}
	}
	for _, name := range n.Contracts {
		out += line + "Uses: " + name
		c := t.contract(name)
		if c == nil {
			continue
		}
		out += fmt.Sprintf(" (version %d)", c.Version)
		if key := "contract " + strings.ToLower(name); !said[key] {
			said[key] = true
			out += ": "
			if c.Path != "" {
				out += "the file " + c.Path + "\n"
			}
			out += c.Summary
		}
	}
	return out
}

// sourceNames names the inputs of a step, with the versions of those that are there.
func (t *Task) sourceNames(n PlanNode) string {
	var names []string
	for _, src := range t.sources(n) {
		p := findPlanNodeByID(t.Plan, src.From)
		there, step := t.made(src) != "", t.stepName(p)
		if a := t.artifactFrom(src.From, src.Name); there && src.Name != "" && a != nil {
			names = append(names, fmt.Sprintf("%s (version %d) of %s", src.Name, a.Version, step))
			continue
		}
		name := "the result of " + step
		if src.Name != "" {
			name = src.Name + " of " + step
		}
		var parts []string
		if there {
			if runs := t.completedRuns(p.ID); runs > 1 {
				parts = append(parts, fmt.Sprintf("run %d", runs))
			}
			for _, a := range t.outputsOf(p.ID) {
				parts = append(parts, fmt.Sprintf("%s version %d", a.Name, a.Version))
			}
		}
		if len(parts) > 0 {
			name += " (" + strings.Join(parts, ", ") + ")"
		}
		names = append(names, name)
	}
	return strings.Join(names, ", ")
}

func (t *Task) completedRuns(nodeID string) (runs int) {
	for _, a := range t.Attempts {
		if a.NodeID == nodeID && a.State == "completed" {
			runs++
		}
	}
	return runs
}

// actedBefore returns the last attempt of an external step that may have acted,
// unless the owner allowed another one after it.
func (t *Task) actedBefore(n PlanNode) *Attempt {
	if !t.project() || !n.SideEffectRisk {
		return nil
	}
	for i := len(t.Attempts) - 1; i >= 0; i-- {
		a := &t.Attempts[i]
		if a.NodeID != n.ID || a.NotActed {
			continue
		}
		if t.reconciled(a.ID, "retry") {
			return nil
		}
		return a
	}
	return nil
}

// actedEarlier names the finished external steps that worked with another
// version than the result holds now.
func (t *Task) actedEarlier() string {
	var names []string
	for _, n := range t.Plan.Nodes {
		if a := t.actedBefore(n); a != nil && n.State == NodePassed && a.InputKey != "" && inputKey(n, t.consumedInputs(n)) != a.InputKey {
			names = append(names, fmt.Sprintf("%q", n.Title))
		}
	}
	if len(names) == 0 {
		return ""
	}
	return " " + strings.Join(names, ", ") + " acted with an earlier version, and Lana does not repeat that by itself."
}

// reconciled reports whether the owner gave this answer about an attempt.
func (t *Task) reconciled(attemptID, answer string) bool {
	return slices.ContainsFunc(t.Decisions, func(d Decision) bool {
		return d.Kind == "reconcile_uncertain" && d.AttemptID == attemptID && d.Resolution == answer
	})
}

// askAgain asks the owner before an external step runs a second time, whatever
// sent it back. It reports whether the step has to wait.
func (t *Task) askAgain(n *PlanNode, events *[]Event, now time.Time) bool {
	a := t.actedBefore(*n)
	if a == nil {
		return false
	}
	if a.State != "completed" {
		a.State, a.ReconciliationStatus = "uncertain", "uncertain"
	}
	d := Decision{
		ID: newID("dec"), TaskID: t.ID, NodeID: n.ID, AttemptID: a.ID, Kind: "reconcile_uncertain", Action: "reconcile_before_retry", Reason: t.againReason(*n, *a),
		Allows: map[string]string{n.ID: t.permit(*n)}, Choices: []string{"approve", "retry", "cancel"}, Status: "pending", CreatedAt: now,
	}
	t.Decisions = append(t.Decisions, d)
	n.State, n.Reason, n.QueuedAt = NodeNeedsInput, "waiting for your answer, because it acted outside the project before", nil
	*events = append(*events, taskEvent(t.Scope, *t, "decision.requested", "system", map[string]any{"decision_id": d.ID, "node_id": n.ID, "kind": d.Kind, "reason": d.Reason}, now))
	return true
}

// againReason asks whether an external step may act once more.
func (t *Task) againReason(n PlanNode, a Attempt) string {
	reason := fmt.Sprintf("%q already ran, and nobody confirmed what it did outside the project.", n.Title)
	if a.State == "completed" {
		reason = fmt.Sprintf("%q already acted outside the project.", n.Title)
		if inputs := t.consumedInputs(n); a.InputKey != "" && inputKey(n, inputs) != a.InputKey {
			reason += " Since then " + changedInputs(a.Inputs, inputs, *t) + "."
		}
	}
	return reason + " Lana does not repeat it by itself. Doing it again means " + t.externalAction(n)
}

// keepExternal keeps the result of a finished external step as the owner said.
// It reports false for an attempt without a result.
func (t *Task) keepExternal(d Decision) bool {
	i := findNodeIndex(t.Plan.Nodes, d.NodeID)
	j := slices.IndexFunc(t.Attempts, func(a Attempt) bool { return a.ID == d.AttemptID && a.NodeID == d.NodeID && a.State == "completed" })
	if !t.project() || i < 0 || j < 0 {
		return false
	}
	n := &t.Plan.Nodes[i]
	t.passAgain(n, &t.Attempts[j])
	n.Recheck, n.ResumeRef, n.RetryNote = false, "", ""
	return true
}

// asksExternal reports whether the owner has not answered yet.
func (t *Task) asksExternal(nodeID string) bool {
	return slices.ContainsFunc(t.Decisions, func(d Decision) bool {
		return d.Kind == "publish_approval" && d.NodeID == nodeID && d.Status == "pending"
	})
}

// askExternal asks the owner before a step acts outside the project. Only this
// step and the steps behind it wait. It reports whether the step has to wait.
func (t *Task) askExternal(n *PlanNode, events *[]Event, now time.Time) bool {
	if t.externalAllowed(*n) {
		return false
	}
	reason := "This step acts outside the project and starts only after your approval. " + t.externalAction(*n)
	d := Decision{
		ID: newID("dec"), TaskID: t.ID, NodeID: n.ID, GateID: "external:" + n.ID, Kind: "publish_approval", Action: "allow_external", Reason: reason,
		Allows: map[string]string{n.ID: t.permit(*n)}, Choices: []string{"approve", "cancel"}, Status: "pending", CreatedAt: now,
	}
	t.Decisions = append(t.Decisions, d)
	n.State, n.Reason, n.QueuedAt = NodePending, waitsForOwner, nil
	*events = append(*events, taskEvent(t.Scope, *t, "decision.requested", "system", map[string]any{"decision_id": d.ID, "node_id": n.ID, "kind": d.Kind, "reason": d.Reason}, now))
	return true
}

const externalInstructions = `
This step acts outside the project. Do exactly the action of the assignment, and only once. Ask or refuse an input before you act, never after, and then add "acted":false to that JSON object. Without it the owner first has to check what happened. When you acted, say what you did and where the owner can check it.`

const waitsForOwner = "waiting for your approval to act outside the project"

// outcomeUnknown reports whether nobody knows yet if the external action of a
// step happened.
func (t *Task) outcomeUnknown(nodeID string) bool {
	return slices.ContainsFunc(t.Decisions, func(d Decision) bool {
		return d.Kind == "reconcile_uncertain" && d.NodeID == nodeID && d.Status == "pending"
	})
}

// keepsUnknownOutcomes refuses a change that would run an external action again,
// or forget it, before the owner said whether it happened.
func (t *Task) keepsUnknownOutcomes(c planChange) error {
	for _, n := range t.Plan.Nodes {
		touched := slices.Contains(c.changed, n.ID) || slices.Contains(c.removed, n.ID) || slices.Contains(c.redo, n.ID)
		dropped := n.SideEffectRisk && slices.Contains(c.stopped, n.ID) && (slices.Contains(c.removed, n.ID) || slices.Contains(c.skipped, n.ID))
		if touched && t.outcomeUnknown(n.ID) {
			return codedErr(ErrControlConflict, "outcome_unknown", fmt.Sprintf("Nobody knows yet whether %q acted outside the project. The owner answers that first, then the step can change.", n.Title), map[string]any{"node_id": n.ID})
		}
		if dropped {
			return codedErr(ErrControlConflict, "outcome_unknown", fmt.Sprintf("%q is acting outside the project right now. Stop it first, then say whether it happened.", n.Title), map[string]any{"node_id": n.ID})
		}
	}
	return nil
}
