package orchestration

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	planChangeKind   = "plan_change"
	extendPlanAction = "extend_plan" // the lead's next part of a plan; not a public action
	maxPlanEdits     = 100           // in one request; the plan itself has no limit
	maxContractRunes = 6000          // the longest contract that reaches a worker in full
)

// planChange is a proposed plan with everything that follows from it. Preview
// shows it and apply carries it out, so the two always agree.
type planChange struct {
	plan      Plan
	added     []string
	changed   []string // steps with another definition or other dependencies
	removed   []string
	skipped   []string
	redo      []string        // steps that start again
	recheck   map[string]bool // of redo: only when their inputs really differ
	stopped   []string        // steps whose running attempt ends
	requests  []EvidenceRequest
	contracts []PlanContract
	impact    PlanImpact
	needs     []string // why an agent cannot apply this without the owner
	stalled   []string // of needs: the next part brings no new work
	restored  int
	title     string // another name of the task
	brief     string // another text of what the whole task is about
}

// proposePlan works out the plan that a request leads to. It is the only way to
// a new plan, for the preview, the action, an approval and the lead's next part.
// It never changes the task.
func (s *Service) proposePlan(ctx context.Context, scope Scope, task Task, actor string, req TaskActionRequest, stages []Stage, now time.Time) (planChange, error) {
	project := task.project()
	if project && task.State.IsTerminal() {
		return planChange{}, codedErr(ErrControlConflict, "task_ended", fmt.Sprintf("this task is %s; reopen it or start a follow-up", task.State), nil)
	}
	draft := cloneJSON(task)
	c := planChange{}
	var next Plan
	var stepIDs []string // changed steps, as the older step edit reports them
	var err error
	stepEdit := len(req.Steps) > 0 || len(req.RemoveSteps) > 0
	switch {
	case req.Action == "restore_plan":
		next, err = draft.earlierPlan(req.PlanRevision)
		c.restored = req.PlanRevision
	case req.Action == extendPlanAction:
		next, err = s.extendPlan(ctx, scope, &draft, &c, actor, req, stages, now)
	case req.Action == "skip":
		if strings.TrimSpace(req.NodeID) == "" || strings.TrimSpace(req.Reason) == "" {
			return planChange{}, codedErr(ErrInvalidInput, "invalid_request", "skip needs a node_id and a reason", nil)
		}
		if next, err = s.applyPlanEdits(ctx, scope, &draft, &c, actor, []PlanEdit{{Op: "skip", NodeID: req.NodeID}}, req.Reason, stages, now); err == nil {
			next.Nodes[findNodeIndex(next.Nodes, strings.TrimSpace(req.NodeID))].RuleID = req.RuleID
		}
	case req.Action == "edit_plan":
		next, err = s.applyPlanEdits(ctx, scope, &draft, &c, actor, req.Edits, req.Reason, stages, now)
	case req.Action == "revise_plan" && stepEdit:
		next, stepIDs, err = s.applyPlanStepEdit(ctx, scope, &draft, req, stages)
	case req.Plan != nil && project:
		next = draft.mergePlan(*req.Plan, ownerAction(actor))
	case req.Plan != nil:
		next = cloneJSON(*req.Plan)
		for i := range next.Nodes {
			// Worktree facts come from the daemon's own record, never from the caller.
			n, old := &next.Nodes[i], PlanNode{}
			if idx := findNodeIndex(task.Plan.Nodes, n.ID); idx >= 0 {
				old = task.Plan.Nodes[idx]
			}
			n.WorktreePath, n.WorktreeBranch, n.TaskOwnedWorktree = old.WorktreePath, old.WorktreeBranch, old.TaskOwnedWorktree
		}
	case strings.TrimSpace(req.ChatInstruction) != "" && project:
		var edits []PlanEdit
		if edits, err = task.chatEdits(req.NodeID, req.ChatInstruction); err == nil {
			next, err = s.applyPlanEdits(ctx, scope, &draft, &c, actor, edits, cmp.Or(req.Reason, req.ChatInstruction), stages, now)
		}
	case strings.TrimSpace(req.ChatInstruction) != "":
		next = applyChatGraphEdit(task.Plan, req.NodeID, req.ChatInstruction, task.Reviewer)
	default:
		err = codedErr(ErrInvalidInput, "invalid_request", "plan or chat_instruction is required", nil)
	}
	if err != nil {
		return planChange{}, err
	}
	if err := ValidatePlan(&next); err != nil {
		return planChange{}, err
	}
	if req.Action == extendPlanAction {
		next.Nodes = slices.Clone(next.Nodes)
		if err := s.leavePaidOut(ctx, stages, task, &next); err != nil {
			return planChange{}, err
		}
	}
	c.plan, c.requests = next, draft.EvidenceRequests
	if title := RedactSensitive(capRunes(strings.TrimSpace(req.Title), 100)); title != task.Title {
		c.title = title
	}
	if brief := RedactSensitive(strings.TrimSpace(req.Brief)); project && brief != strings.TrimSpace(task.Brief) {
		c.brief = brief
	}
	if project {
		if err := task.checkInputs(&c); err != nil {
			return planChange{}, err
		}
	}
	if project || req.Plan != nil {
		if err := s.checkPlanSteps(ctx, scope, c.plan, &task.Plan, stages); err != nil {
			return planChange{}, err
		}
	}
	if len(task.DoneWhen) > 0 {
		if err := validateDoneWhen(task.DoneWhen, &c.plan); err != nil {
			return planChange{}, err
		}
	}
	for _, n := range c.plan.Nodes {
		if findNodeIndex(task.Plan.Nodes, n.ID) < 0 {
			c.added = append(c.added, n.ID)
		}
	}
	if !project {
		for _, old := range task.Plan.Nodes {
			i := findNodeIndex(c.plan.Nodes, old.ID)
			if i < 0 {
				c.removed = append(c.removed, old.ID)
			} else if !stepEdit && planNodeChanged(old, c.plan.Nodes[i]) {
				stepIDs = append(stepIDs, old.ID)
			}
		}
		c.changed, c.redo, c.stopped = stepIDs, stepIDs, stepIDs
		return c, nil
	}
	if err := task.keepsGates(c.plan); err != nil {
		return planChange{}, err
	}
	task.compare(&c)
	if err := task.keepsUnknownOutcomes(c); err != nil {
		return planChange{}, err
	}
	if err := task.checkStrategy(c.plan, slices.Concat(c.added, refIDsOf(c.impact.Dependencies))); err != nil {
		return planChange{}, err
	}
	if req.Action != "revise_plan" && len(c.added)+len(c.changed)+len(c.removed)+len(c.contracts) == 0 {
		return planChange{}, codedErr(ErrInvalidInput, "no_change", "this changes nothing in the plan", nil)
	}
	if !ownerAction(actor) {
		if err := s.refusePaid(ctx, stages, task, c.plan); err != nil {
			return planChange{}, err
		}
	}
	c.needs = task.needsOwner(c)
	if req.Action == extendPlanAction {
		c.stalled = task.stalledPlan(c, req.NodeID)
		c.needs = append(c.needs, c.stalled...)
	}
	if !ownerAction(actor) {
		c.impact.NeedsOwner = c.needs
	}
	return c, nil
}

func refIDsOf(refs []StepRef) []string {
	ids := make([]string, 0, len(refs))
	for _, r := range refs {
		ids = append(ids, r.ID)
	}
	return ids
}

// engineStep reports a step that Lana itself adds and removes.
func (n PlanNode) engineStep() bool { return n.leadOnly() || n.Kind == "evidence" }

// define gives a step the definition of d and keeps what happened to the step.
func (n PlanNode) define(d PlanNode) PlanNode {
	n.ID, n.Title, n.Kind, n.StageID, n.Role, n.Group = d.ID, d.Title, d.Kind, d.StageID, d.Role, d.Group
	n.Assignee, n.ChoiceID, n.ProfileID, n.ProviderID, n.ModelID, n.Effort = d.Assignee, d.ChoiceID, d.ProfileID, d.ProviderID, d.ModelID, d.Effort
	n.AccountLabel, n.AccountRef, n.DeviceID, n.DeviceAuto, n.AssignmentReason, n.Pinned = d.AccountLabel, d.AccountRef, d.DeviceID, d.DeviceAuto, d.AssignmentReason, d.Pinned
	n.Goal, n.Instructions, n.ScopePaths, n.WritePaths, n.ExpectedOutputs = d.Goal, d.Instructions, d.ScopePaths, d.WritePaths, d.ExpectedOutputs
	n.AcceptanceCriteria, n.Checks, n.Contracts, n.DependsOn = d.AcceptanceCriteria, d.Checks, d.Contracts, d.DependsOn
	n.RetryLimit, n.SameAgentReview, n.SideEffectRisk = d.RetryLimit, d.SameAgentReview, d.SideEffectRisk
	return n
}

// definition is what a plan says about a step, without what happened to it.
func (n PlanNode) definition() PlanNode { return PlanNode{State: NodePending}.define(n) }

// mergePlan takes the definitions of a plan from outside and keeps the states,
// results, reviews and required checks of the daemon's own record.
func (t *Task) mergePlan(given Plan, owner bool) Plan {
	next := t.Plan
	next.Nodes, next.Edges = nil, slices.Clone(given.Edges)
	next.Goal = cmp.Or(given.Goal, t.Plan.Goal)
	keep := func(given, old []string) []string {
		if given == nil {
			return old
		}
		return given
	}
	for _, g := range given.Nodes {
		d := g.definition()
		d.ID, d.AccountRef, d.AccountLabel, d.AssignmentReason, d.DeviceAuto = strings.TrimSpace(d.ID), "", "", "", false
		d.Pinned = owner && g.Pinned
		i := findNodeIndex(t.Plan.Nodes, d.ID)
		if i < 0 {
			next.Nodes = append(next.Nodes, d)
			continue
		}
		// An omitted field stays as it is, so that nobody widens a step by accident.
		old := t.Plan.Nodes[i]
		d.Title, d.Kind, d.StageID, d.Role, d.Group = cmp.Or(d.Title, old.Title), cmp.Or(d.Kind, old.Kind), cmp.Or(d.StageID, old.StageID), cmp.Or(d.Role, old.Role), cmp.Or(d.Group, old.Group)
		d.Goal, d.Instructions, d.RetryLimit = cmp.Or(d.Goal, old.Goal), cmp.Or(d.Instructions, old.Instructions), cmp.Or(d.RetryLimit, old.RetryLimit)
		d.ScopePaths, d.WritePaths, d.ExpectedOutputs = keep(d.ScopePaths, old.ScopePaths), keep(d.WritePaths, old.WritePaths), keep(d.ExpectedOutputs, old.ExpectedOutputs)
		d.Contracts, d.AcceptanceCriteria = keep(d.Contracts, old.Contracts), keep(d.AcceptanceCriteria, old.AcceptanceCriteria)
		if d.Assignee = cmp.Or(d.Assignee, old.Assignee); d.Assignee == old.Assignee && (d.ProfileID == "" || d.ProfileID == old.ProfileID) {
			d.ProfileID, d.ChoiceID, d.AccountRef, d.AccountLabel, d.AssignmentReason = old.ProfileID, cmp.Or(d.ChoiceID, old.ChoiceID), old.AccountRef, old.AccountLabel, old.AssignmentReason
			d.ProviderID, d.ModelID, d.Effort = cmp.Or(d.ProviderID, old.ProviderID), cmp.Or(d.ModelID, old.ModelID), cmp.Or(d.Effort, old.Effort)
		}
		if d.DeviceID == "" || d.DeviceID == old.DeviceID {
			d.DeviceID, d.DeviceAuto = old.DeviceID, old.DeviceAuto
		}
		d.Checks = mergeRequiredChecks(old.Checks, d.Checks)
		d.Pinned, d.SideEffectRisk, d.SameAgentReview = d.Pinned || old.Pinned, d.SideEffectRisk || old.SideEffectRisk, old.SameAgentReview
		next.Nodes = append(next.Nodes, old.define(d))
	}
	engine := map[string]bool{}
	for _, old := range t.Plan.Nodes {
		if old.engineStep() && findNodeIndex(next.Nodes, old.ID) < 0 {
			next.Nodes, engine[old.ID] = append(next.Nodes, old), true
		}
	}
	for _, e := range t.Plan.Edges {
		to := findNodeIndex(next.Nodes, e.To)
		if to < 0 || findNodeIndex(next.Nodes, e.From) < 0 {
			continue
		}
		if engine[e.To] || engine[e.From] || e.Kind == EdgeInput && slices.Contains(next.Nodes[to].DependsOn, e.From) {
			next.Edges = append(next.Edges, e)
		}
	}
	return next
}

// applyPlanEdits carries out a list of edits on the plan of the draft.
func (s *Service) applyPlanEdits(ctx context.Context, scope Scope, t *Task, c *planChange, actor string, edits []PlanEdit, reason string, stages []Stage, now time.Time) (Plan, error) {
	if len(edits) == 0 || len(edits) > maxPlanEdits {
		return Plan{}, codedErr(ErrInvalidInput, "invalid_request", fmt.Sprintf("edits needs 1 to %d changes", maxPlanEdits), nil)
	}
	for _, e := range edits {
		if err := s.applyPlanEdit(ctx, scope, t, c, actor, e, reason, stages, now); err != nil {
			return Plan{}, err
		}
		if err := ValidatePlan(&t.Plan); err != nil {
			return Plan{}, err
		}
	}
	return t.Plan, nil
}

func (s *Service) applyPlanEdit(ctx context.Context, scope Scope, t *Task, c *planChange, actor string, e PlanEdit, reason string, stages []Stage, now time.Time) error {
	bad := func(format string, args ...any) error {
		return codedErr(ErrInvalidInput, "invalid_request", fmt.Sprintf(format, args...), map[string]any{"op": e.Op, "node_id": e.NodeID})
	}
	e.Op, e.NodeID = strings.TrimSpace(e.Op), strings.TrimSpace(e.NodeID)
	if e.Op == "contract" {
		if e.Contract == nil {
			return bad("contract is required")
		}
		if err := e.Contract.check(); err != nil {
			return err
		}
		if old := t.contract(strings.TrimSpace(e.Contract.Name)); old == nil || old.Digest != textDigest(contractText(e.Contract.Text)) {
			c.contracts = append(c.contracts, PlanContract{Name: strings.TrimSpace(e.Contract.Name), Text: e.Contract.Text})
		}
		return nil
	}
	i := findNodeIndex(t.Plan.Nodes, e.NodeID)
	if i < 0 && (e.NodeID != "" || e.Op != "add_after") {
		return codedErr(ErrNotFound, "node_not_found", fmt.Sprintf("node %q not found", e.NodeID), map[string]any{"node_id": e.NodeID})
	}
	if i >= 0 && t.Plan.Nodes[i].engineStep() {
		return bad("Lana manages the step %q itself", t.Plan.Nodes[i].Title)
	}
	steps := func(req TaskActionRequest) (err error) {
		t.Plan, _, err = s.applyPlanStepEdit(ctx, scope, t, req, stages)
		return err
	}
	switch e.Op {
	case "add_before", "add_after", "add_parallel":
		return s.addStep(ctx, scope, t, actor, e, i, stages)

	case "edit":
		if e.Step == nil {
			return bad("step is required")
		}
		st := *e.Step
		st.ID = e.NodeID
		if st.DependsOn != nil {
			if err := t.keepsNamedInputs(e.NodeID, st.DependsOn, st.Inputs); err != nil {
				return err
			}
		}
		return steps(TaskActionRequest{Steps: []ActivationStep{st}})

	case "set_dependencies":
		if err := t.keepsNamedInputs(e.NodeID, e.DependsOn, nil); err != nil {
			return err
		}
		return steps(TaskActionRequest{Steps: []ActivationStep{{ID: e.NodeID, DependsOn: append([]string{}, e.DependsOn...)}}})

	case "reassign":
		choice := strings.TrimSpace(e.ChoiceID)
		if choice == "" {
			return codedErr(ErrInvalidInput, "choice_required", "name the agent that takes the step over", nil)
		}
		n := &t.Plan.Nodes[i]
		if err := s.checkChoice(ctx, scope, *n, choice, stages); err != nil {
			return err
		}
		n.reassign(choice, stages)
		n.Assignee, n.Pinned = choice, ownerAction(actor)
		return nil

	case "skip":
		n := &t.Plan.Nodes[i]
		if n.State == NodePassed || n.State == NodeSkipped {
			return bad("the step %q is already %s", n.Title, n.State)
		}
		n.State, n.Reason, n.Actor, n.At, n.PlanRevision = NodeSkipped, cmp.Or(strings.TrimSpace(reason), "Skipped"), actor, now.Format(time.RFC3339), t.PlanRevision+1
		return nil

	case "remove":
		// The steps after it wait for what it waited for.
		gone := t.Plan.Nodes[i]
		for _, edge := range t.Plan.Edges {
			if edge.From == gone.ID && edge.Kind == EdgeInput {
				return missingInput(t.Plan, edge)
			}
		}
		t.Plan.Edges = slices.DeleteFunc(t.Plan.Edges, func(edge PlanEdge) bool { return edge.From == gone.ID })
		for j := range t.Plan.Nodes {
			if n := &t.Plan.Nodes[j]; slices.Contains(n.DependsOn, gone.ID) {
				n.DependsOn = slices.DeleteFunc(n.DependsOn, func(id string) bool { return id == gone.ID })
				t.Plan.joinAfter(n.ID, gone.DependsOn...)
			}
		}
		return steps(TaskActionRequest{RemoveSteps: []string{gone.ID}})
	}
	return bad("unknown op %q", e.Op)
}

func (k PlanContract) check() error {
	if strings.TrimSpace(k.Name) == "" || strings.TrimSpace(k.Text) == "" {
		return codedErr(ErrInvalidInput, "invalid_contract", "a contract needs a name and a text", nil)
	}
	if n := len([]rune(k.Text)); n > maxContractRunes {
		return codedErr(ErrInvalidInput, "invalid_contract", fmt.Sprintf("the contract %q has %d characters, the most is %d", k.Name, n, maxContractRunes), nil)
	}
	return nil
}

// addStep puts a new step before, after or beside a step, or at the end of the
// work when there is no such step (i < 0).
func (s *Service) addStep(ctx context.Context, scope Scope, t *Task, actor string, e PlanEdit, i int, stages []Stage) error {
	if e.Step == nil || strings.TrimSpace(e.Step.Title+e.Step.Goal) == "" {
		return codedErr(ErrInvalidInput, "invalid_request", "a new step needs a title or a goal", nil)
	}
	st := *e.Step
	if st.ID = strings.TrimSpace(st.ID); st.ID == "" {
		st.ID = t.freeStepID("step")
	}
	if findNodeIndex(t.Plan.Nodes, st.ID) >= 0 {
		return codedErr(ErrInvalidGraph, "duplicate_step", fmt.Sprintf("there is already a step %q", st.ID), map[string]any{"node_id": st.ID})
	}
	target := PlanNode{}
	var deps, joins []string
	if i >= 0 {
		target = t.Plan.Nodes[i]
	}
	switch {
	case i < 0:
		deps = t.lastSteps()
	case e.Op == "add_before":
		deps, joins = target.DependsOn, []string{target.ID}
	default:
		if deps = target.DependsOn; e.Op == "add_after" {
			deps = []string{target.ID}
		}
		for _, n := range t.Plan.Nodes {
			if slices.Contains(n.DependsOn, target.ID) && t.canWaitForMore(n) {
				joins = append(joins, n.ID)
			}
		}
	}
	if st.DependsOn == nil {
		st.DependsOn = append([]string{}, deps...)
	}
	// Without an agent or files of its own it gets those of the step beside it. A
	// new edge never brings a new permission.
	model := target
	if model.Kind != "work" {
		model = PlanNode{ScopePaths: t.approvedPaths()}
		if w := slices.IndexFunc(t.Plan.Nodes, func(n PlanNode) bool { return n.Kind == "work" && n.State != NodeSkipped }); w >= 0 {
			paths := model.ScopePaths
			model = t.Plan.Nodes[w]
			model.ScopePaths = paths
		}
	}
	work := st.Kind == "" || st.Kind == "work"
	if work && st.ScopePaths == nil {
		st.ScopePaths = slices.Clone(model.ScopePaths)
	}
	st.Group = cmp.Or(st.Group, target.Group)
	plan, _, err := s.applyPlanStepEdit(ctx, scope, t, TaskActionRequest{Steps: []ActivationStep{st}}, stages)
	if err != nil {
		return err
	}
	n := plan.Nodes[len(plan.Nodes)-1]
	if work && st.Agent == "" && st.Profile == "" && st.Account == "" && model.ID != "" {
		n.Assignee, n.ChoiceID, n.ProfileID, n.StageID = model.Assignee, model.ChoiceID, model.ProfileID, model.StageID
		if st.Model == "" {
			n.ProviderID, n.ModelID, n.Effort = model.ProviderID, model.ModelID, cmp.Or(st.Effort, model.Effort)
		}
		if st.Laptop == "" {
			n.DeviceID, n.DeviceAuto = model.DeviceID, model.DeviceAuto
		}
		if !ownerAction(actor) && st.Model == "" { // The owner agreed to pay for that step only.
			reason := n.AssignmentReason
			n.AssignmentReason = ""
			only := Plan{Nodes: []PlanNode{n}}
			if err := s.leavePaidOut(ctx, stages, *t, &only); err != nil {
				return err
			}
			n = only.Nodes[0]
			n.AssignmentReason = reason
		}
	}
	// Keep the list in reading order: beside the target, else before the review.
	at := i + 1
	switch {
	case i < 0:
		at = len(plan.Nodes) - 1
		if r := slices.IndexFunc(plan.Nodes, func(p PlanNode) bool { return p.Kind == "review" && !p.State.IsTerminal() }); r >= 0 {
			at = r
		}
	case e.Op == "add_before":
		at = i
	}
	plan.Nodes = slices.Insert(plan.Nodes[:len(plan.Nodes)-1], at, n)
	for _, id := range joins {
		plan.joinAfter(id, n.ID)
	}
	if work {
		plan.coverByReview(n.ID)
	}
	t.Plan = plan
	return nil
}

// canWaitForMore tells whether a step can still take in the result of a new
// step. A review always does, because its subject changes.
func (t *Task) canWaitForMore(n PlanNode) bool {
	switch {
	case n.engineStep() || n.State == NodeSkipped:
		return false
	case n.Kind == "review":
		return true
	}
	return n.State != NodePassed && n.State != NodeRunning && n.State != NodeReviewing && !nodeHasActiveAttempt(t.Attempts, n.ID)
}

// joinAfter lets a step also wait for other steps.
func (p *Plan) joinAfter(id string, deps ...string) {
	n := &p.Nodes[findNodeIndex(p.Nodes, id)]
	for _, dep := range deps {
		if dep != id && !slices.Contains(n.DependsOn, dep) {
			n.DependsOn = append(n.DependsOn, dep)
		}
	}
	addPlanStepEdges(p, id, deps)
}

// coverByReview makes the last review also look at a new step, unless another
// review already does.
func (p *Plan) coverByReview(id string) {
	before, last := ancestorNodes(*p, id), ""
	for _, n := range p.Nodes {
		if n.Kind != "review" || n.State == NodeSkipped || before[n.ID] {
			continue
		}
		if ancestorNodes(*p, n.ID)[id] {
			return
		}
		last = n.ID
	}
	if last != "" {
		p.joinAfter(last, id)
	}
}

// freeStepID returns an ID that no step of the task ever had.
func (t *Task) freeStepID(prefix string) string {
	used := map[string]bool{}
	for _, n := range t.Plan.Nodes {
		used[n.ID] = true
	}
	for _, a := range t.Attempts {
		used[a.NodeID] = true
	}
	for _, h := range t.PlanHistory {
		for _, id := range slices.Concat(h.Added, h.Removed) {
			used[id] = true
		}
	}
	for i := len(t.Plan.Nodes) + 1; ; i++ {
		if id := fmt.Sprintf("%s-%d", prefix, i); !used[id] {
			return id
		}
	}
}

// checkChoice refuses an agent that is not offered here or cannot do the step.
func (s *Service) checkChoice(ctx context.Context, scope Scope, n PlanNode, choice string, stages []Stage) error {
	role := executionRole(n)
	for _, st := range stages {
		if rp := st.RolePolicies[role]; st.ID == n.StageID && rp != nil && slices.ContainsFunc(rp.Choices, func(c StageChoice) bool { return c.ID == choice }) {
			return nil
		}
	}
	catalog, err := s.ListChoices(ctx, scope, "", "")
	if err != nil || len(catalog) == 0 {
		return err
	}
	m, ok := canonicalProfileMatch(catalog, choice)
	if !ok {
		return codedErr(ErrIncompatibleChoice, "unknown_agent", fmt.Sprintf("the agent %q is not available here", choice), map[string]any{"choice_id": choice})
	}
	if role == RoleWorker && m.CannotWork != "" || !m.Capabilities.SupportsRole(role) {
		return codedErr(ErrIncompatibleChoice, "incompatible_choice", fmt.Sprintf("%s cannot do this step: %s", m.Name, cmp.Or(m.CannotWork, "it does not support the role "+role)), map[string]any{"choice_id": choice})
	}
	return nil
}

func missingInput(p Plan, e PlanEdge) error {
	name := func(id string) string {
		if i := findNodeIndex(p.Nodes, id); i >= 0 {
			return cmp.Or(p.Nodes[i].Title, id)
		}
		return id
	}
	return codedErr(ErrInvalidGraph, "missing_input", fmt.Sprintf("the step %q needs %q from %q", name(e.To), e.ArtifactName, name(e.From)), map[string]any{"node_id": e.To, "from": e.From, "name": e.ArtifactName})
}

// keepsNamedInputs refuses new dependencies that drop a named input of a step.
// inputs is the new list of inputs, or nil when they stay as they are.
func (t *Task) keepsNamedInputs(id string, deps []string, inputs []StepInput) error {
	for _, e := range t.Plan.Edges {
		if inputs == nil && e.To == id && e.Kind == EdgeInput && !slices.Contains(deps, e.From) {
			return missingInput(t.Plan, e)
		}
	}
	return nil
}

// checkInputs makes sure that each named input has a step that delivers it, and
// that each contract exists.
func (t *Task) checkInputs(c *planChange) error {
	p := &c.plan
	for i, e := range p.Edges {
		if e.Kind != EdgeInput || strings.TrimSpace(e.ArtifactName) == "" {
			continue
		}
		to, from := p.Nodes[findNodeIndex(p.Nodes, e.To)], &p.Nodes[findNodeIndex(p.Nodes, e.From)]
		if to.State.IsTerminal() {
			continue
		}
		if a := t.artifactFrom(from.ID, e.ArtifactName); a != nil {
			p.Edges[i].ArtifactName = a.Name
			continue
		}
		if hasValidArtifact(*t, from.ID, e.ArtifactName) {
			continue // Linked from outside the task.
		}
		listed := func(n PlanNode) int {
			return slices.IndexFunc(n.ExpectedOutputs, func(o string) bool { return strings.EqualFold(o, e.ArtifactName) })
		}
		if from.State.IsTerminal() && !from.Recheck {
			if j := findNodeIndex(t.Plan.Nodes, from.ID); j < 0 || t.Plan.Nodes[j].State != from.State || !slices.Contains(t.Plan.Edges, e) {
				return missingInput(*p, e)
			}
			continue // It was like this before.
		}
		if j := listed(*from); j >= 0 {
			p.Edges[i].ArtifactName = from.ExpectedOutputs[j]
			continue
		}
		if slices.Contains(t.Plan.Edges, e) {
			if j := findNodeIndex(t.Plan.Nodes, from.ID); j >= 0 && listed(t.Plan.Nodes[j]) >= 0 {
				return missingInput(*p, e)
			}
			continue
		}
		if nodeHasActiveAttempt(t.Attempts, from.ID) {
			return missingInput(*p, e) // It already works without knowing about this output.
		}
		from.ExpectedOutputs = append(slices.Clone(from.ExpectedOutputs), e.ArtifactName)
	}
	for _, n := range p.Nodes {
		if i := findNodeIndex(t.Plan.Nodes, n.ID); i >= 0 && slices.Equal(t.Plan.Nodes[i].Contracts, n.Contracts) {
			continue
		}
		for _, name := range n.Contracts {
			if t.contract(name) == nil && !slices.ContainsFunc(c.contracts, func(k PlanContract) bool { return strings.EqualFold(k.Name, name) }) {
				return codedErr(ErrInvalidGraph, "unknown_contract", fmt.Sprintf("the step %q names the contract %q, which does not exist", n.Title, name), map[string]any{"node_id": n.ID, "contract": name})
			}
		}
	}
	return nil
}

// checkNewPlan validates the inputs, contracts and strategy of a first plan.
func (t *Task) checkNewPlan() error {
	before := *t
	before.Plan = Plan{}
	c := planChange{plan: t.Plan}
	if err := before.checkInputs(&c); err != nil {
		return err
	}
	ids := make([]string, 0, len(c.plan.Nodes))
	for _, n := range c.plan.Nodes {
		ids = append(ids, n.ID)
	}
	if err := t.checkStrategy(c.plan, ids); err != nil {
		return err
	}
	t.Plan = c.plan
	return nil
}

// reviewedWork lists the work that a review of the plan looks at.
func reviewedWork(p Plan) map[string]bool {
	out := map[string]bool{}
	for _, r := range p.Nodes {
		if r.Kind != "review" || r.State == NodeSkipped {
			continue
		}
		before := ancestorNodes(p, r.ID)
		for _, n := range p.Nodes {
			if n.Kind == "work" && n.State != NodeSkipped && (before[n.ID] || len(r.DependsOn) == 0) {
				out[n.ID] = true
			}
		}
	}
	return out
}

// keepsGates refuses a plan that drops a required check, or that leaves work
// without the review it had. Nobody can do that with an edit, also not the owner.
func (t *Task) keepsGates(next Plan) error {
	refuse := func(n PlanNode, format string, args ...any) error {
		return codedErr(ErrGatePending, "review_protected", fmt.Sprintf(format, args...), map[string]any{"node_id": n.ID})
	}
	left := reviewedWork(next)
	for _, old := range t.Plan.Nodes {
		i := findNodeIndex(next.Nodes, old.ID)
		gone := i < 0 || next.Nodes[i].State == NodeSkipped && old.State != NodeSkipped
		for _, g := range old.Checks {
			if !gone || !g.Required || i >= 0 && gateSatisfied(*t, old.ID, old.CandidateRef, g) {
				continue
			}
			label := cmp.Or(strings.TrimSpace(g.Name), strings.TrimSpace(g.ID), "unnamed")
			return refuse(old, "cannot remove step %q: required check %q cannot be dropped", old.ID, label)
		}
		if old.Kind != "review" || old.State == NodeSkipped || !gone && next.Nodes[i].Kind == "review" && slices.Equal(old.DependsOn, next.Nodes[i].DependsOn) {
			continue
		}
		had := reviewedWork(Plan{Nodes: t.Plan.Nodes, Edges: t.Plan.Edges})
		for _, n := range next.Nodes {
			// A plan with only new steps must not lose the review either.
			lost := had[n.ID] || gone && findNodeIndex(t.Plan.Nodes, n.ID) < 0
			if n.Kind == "work" && n.State != NodeSkipped && lost && !left[n.ID] {
				return refuse(old, "The review step %q is required: without it nobody checks %q. You can change who reviews, or ask for a different review.", old.Title, n.Title)
			}
		}
	}
	return nil
}

// workChanges names what differs in the assignment of a step.
func workChanges(old, n PlanNode, before, after Plan) []string {
	var out []string
	add := func(changed bool, word string) {
		if changed {
			out = append(out, word)
		}
	}
	inputs := func(p Plan) []PlanEdge {
		return slices.DeleteFunc(slices.Clone(p.Edges), func(e PlanEdge) bool { return e.To != n.ID || e.Kind != EdgeInput })
	}
	add(old.Kind != n.Kind || old.StageID != n.StageID, "kind")
	add(old.Goal != n.Goal || old.Instructions != n.Instructions, "goal")
	add(!slices.Equal(old.ScopePaths, n.ScopePaths) || !slices.Equal(old.WritePaths, n.WritePaths), "files")
	add(!slices.Equal(old.ExpectedOutputs, n.ExpectedOutputs), "outputs")
	add(!slices.Equal(inputs(before), inputs(after)), "inputs")
	add(!slices.Equal(old.Contracts, n.Contracts), "contracts")
	add(!slices.Equal(old.AcceptanceCriteria, n.AcceptanceCriteria), "criteria")
	add(!stageGatesEqual(old.Checks, n.Checks), "checks")
	add(agentChanged(old, n), "agent")
	add(old.DeviceID != n.DeviceID, "device")
	return out
}

// keepReassignedWork preserves the files, never the verdict, of a reassigned
// step. A revised repair brief may describe the same work in different words.
func (t *Task) keepReassignedWork(c planChange) {
	for _, id := range c.redo {
		i, j := findNodeIndex(t.Plan.Nodes, id), findNodeIndex(c.plan.Nodes, id)
		if i < 0 || j < 0 || c.recheck[id] {
			continue
		}
		old, n := t.Plan.Nodes[i], &c.plan.Nodes[j]
		if old.Kind != "work" || old.SideEffectRisk || n.SideEffectRisk {
			continue
		}
		changes := workChanges(old, *n, t.Plan, c.plan)
		if !slices.Equal(sortedStrings(old.DependsOn), sortedStrings(n.DependsOn)) ||
			slices.ContainsFunc(changes, func(s string) bool { return s != "agent" && s != "goal" }) ||
			slices.ContainsFunc(n.DependsOn, func(dep string) bool { return slices.Contains(c.redo, dep) }) || len(c.contracts) > 0 {
			n.ResumeRef = ""
			continue
		}
		if agentChanged(old, *n) && (old.State == NodePassed || old.ResumeRef != "") {
			n.ResumeRef = cmp.Or(old.ResumeRef, old.CandidateRef)
		}
	}
}

// quietChanges names what differs without a reason to do the work again.
func quietChanges(old, n PlanNode) (out []string) {
	if old.SideEffectRisk != n.SideEffectRisk {
		out = append(out, "acts outside the project")
	}
	if old.RetryLimit != n.RetryLimit {
		out = append(out, "retry limit")
	}
	return out
}

func pinnedLabel(n PlanNode) string {
	if n.AccountAuto {
		return ""
	}
	return n.AccountLabel
}

func agentChanged(old, n PlanNode) bool {
	return old.Assignee != n.Assignee || old.ProfileID != n.ProfileID || old.ChoiceID != n.ChoiceID ||
		old.ProviderID != n.ProviderID || old.ModelID != n.ModelID || old.Effort != n.Effort ||
		pinnedLabel(old) != pinnedLabel(n)
}

// compare works out what a new plan does to the steps of the task.
func (t *Task) compare(c *planChange) {
	im := &c.impact
	c.recheck = map[string]bool{}
	ref := func(n PlanNode, note string) StepRef {
		return StepRef{ID: n.ID, Title: cmp.Or(n.Title, n.ID), Note: note}
	}
	title := func(id string) string {
		if i := findNodeIndex(c.plan.Nodes, id); i >= 0 {
			return cmp.Or(c.plan.Nodes[i].Title, id)
		}
		return id
	}
	titles := func(ids []string) string {
		var names []string
		for _, id := range ids {
			names = append(names, title(id))
		}
		return strings.Join(names, ", ")
	}
	runs := func(n PlanNode) bool {
		return n.State == NodeRunning || n.State == NodeReviewing || nodeHasActiveAttempt(t.Attempts, n.ID)
	}
	touched := map[string]bool{} // no longer finished or running as before
	again := func(old PlanNode, note string, recheck bool) {
		c.redo, c.recheck[old.ID], touched[old.ID] = append(c.redo, old.ID), recheck, true
		if runs(old) {
			c.stopped, im.Stopped = append(c.stopped, old.ID), append(im.Stopped, ref(old, ""))
		} else if old.State == NodePassed {
			im.Rechecked = append(im.Rechecked, ref(old, note))
		}
	}
	for _, id := range c.added {
		n := c.plan.Nodes[findNodeIndex(c.plan.Nodes, id)]
		note := ""
		if len(n.DependsOn) > 0 {
			note = "after " + titles(n.DependsOn)
		}
		im.Added = append(im.Added, ref(n, note))
	}
	for _, old := range t.Plan.Nodes {
		i := findNodeIndex(c.plan.Nodes, old.ID)
		if i < 0 {
			c.removed, touched[old.ID] = append(c.removed, old.ID), true
			im.Removed = append(im.Removed, ref(old, ""))
			if runs(old) {
				c.stopped, im.Stopped = append(c.stopped, old.ID), append(im.Stopped, ref(old, ""))
			}
			continue
		}
		n := c.plan.Nodes[i]
		if n.State == NodeSkipped && old.State != NodeSkipped {
			c.changed, c.skipped, touched[old.ID] = append(c.changed, old.ID), append(c.skipped, old.ID), true
			im.Changed = append(im.Changed, ref(n, "skipped"))
			if runs(old) {
				c.stopped, im.Stopped = append(c.stopped, old.ID), append(im.Stopped, ref(old, ""))
			}
			continue
		}
		if old.State == NodeSkipped && n.State != NodeSkipped {
			c.changed, touched[old.ID] = append(c.changed, old.ID), true
			im.Changed = append(im.Changed, ref(n, "no longer skipped"))
			continue
		}
		what, quiet := workChanges(old, n, t.Plan, c.plan), quietChanges(old, n)
		view := old.Title != n.Title || old.Group != n.Group
		moved := !slices.Equal(sortedStrings(old.DependsOn), sortedStrings(n.DependsOn))
		if len(what)+len(quiet) == 0 && !view && !moved {
			continue
		}
		c.changed = append(c.changed, old.ID)
		if len(what)+len(quiet) > 0 || view {
			im.Changed = append(im.Changed, ref(n, cmp.Or(strings.Join(slices.Concat(what, quiet), ", "), "name")))
		}
		if moved {
			im.Dependencies = append(im.Dependencies, ref(n, "waits for "+cmp.Or(titles(n.DependsOn), "nothing")))
		}
		if len(what) > 0 {
			again(old, "runs again", false)
			continue
		}
		if !moved {
			continue
		}
		before := ancestorNodes(t.Plan, old.ID)
		fresh := slices.ContainsFunc(n.DependsOn, func(id string) bool { return !before[id] })
		lost := slices.ContainsFunc(old.DependsOn, func(id string) bool { return findNodeIndex(c.plan.Nodes, id) < 0 })
		switch {
		case runs(old):
			if fresh {
				again(old, "", true)
			}
		case old.State == NodePassed && old.SideEffectRisk:
			// An external action never happens twice because of an edge.
		case old.State == NodePassed:
			if fresh || lost {
				again(old, "its inputs are compared again", true)
			}
		case old.State == NodeFailed || old.State == NodeCanceled || old.State == NodeNeedsInput && !t.asks(old.ID):
			again(old, "", true)
		}
	}
	for _, k := range c.contracts {
		for _, n := range t.Plan.Nodes {
			if n.State == NodePassed && !n.SideEffectRisk && !touched[n.ID] && slices.ContainsFunc(n.Contracts, func(name string) bool { return strings.EqualFold(name, k.Name) }) {
				again(n, "the contract "+k.Name+" changed", true)
			}
		}
	}
	// What builds on a step that runs again is compared again.
	for _, id := range slices.Clone(c.redo) {
		for _, below := range DescendantNodes(c.plan, id) {
			if i := findNodeIndex(t.Plan.Nodes, below); i >= 0 && !touched[below] {
				if n := t.Plan.Nodes[i]; n.State == NodePassed && !n.staysFinished() {
					touched[below] = true
					im.Rechecked = append(im.Rechecked, ref(n, "its inputs are compared again"))
				}
			}
		}
	}
	for _, n := range t.Plan.Nodes {
		if !touched[n.ID] {
			if runs(n) {
				im.Kept = append(im.Kept, ref(n, "running"))
			} else if n.State == NodePassed && !n.engineStep() {
				im.Kept = append(im.Kept, ref(n, "finished"))
			}
			continue
		}
		seen := map[string]bool{}
		lost := func(name string) {
			if !seen[name] {
				seen[name] = true
				im.Checks = append(im.Checks, StepRef{ID: n.ID, Title: name, Note: cmp.Or(n.Title, n.ID)})
			}
		}
		for _, k := range t.Checks {
			if k.NodeID == n.ID && k.Status == "passed" {
				lost(cmp.Or(k.Name, k.Kind))
			}
		}
		for _, d := range t.Decisions {
			if d.NodeID == n.ID && d.Kind == "gate_approval" && d.Status == "resolved" && d.Resolution == "approve" {
				lost("your approval")
			}
		}
	}
}

// asks tells whether a step waits for the answer to its own question.
func (t *Task) asks(nodeID string) bool {
	return slices.ContainsFunc(t.Decisions, func(d Decision) bool { return d.open() && d.Kind == workerQuestion && d.NodeID == nodeID })
}

// approvedPaths lists the files that the work of the task may change. It is
// empty when a step may change all of them.
func (t *Task) approvedPaths() []string {
	var out []string
	for _, n := range t.Plan.Nodes {
		if n.Kind != "work" || n.State == NodeSkipped {
			continue
		}
		if len(n.ScopePaths) == 0 {
			return nil
		}
		for _, p := range n.ScopePaths {
			if !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	return out
}

// needsOwner lists why an agent cannot make this change on its own. The lead
// may add work and checks, run steps in parallel, change the dependencies of
// steps that wait and give them to another agent.
func (t *Task) needsOwner(c planChange) []string {
	var out []string
	title := func(p Plan, id string) string { n := findPlanNodeByID(p, id); return cmp.Or(n.Title, id) }
	for _, id := range c.changed {
		if old, n := findPlanNodeByID(t.Plan, id), findPlanNodeByID(c.plan, id); old.Pinned && (agentChanged(old, n) || old.DeviceID != n.DeviceID) {
			out = append(out, fmt.Sprintf("it replaces the agent that the owner chose for %q", old.Title))
		}
	}
	const newBrief = "it changes what the whole task is about"
	if c.brief != "" && t.SourceSessionID == "" {
		out = append(out, newBrief) // The owner wrote that text.
	}
	// The owner still looks at the whole plan, so there is nothing to ask twice.
	if hasPendingDecision(t.Decisions, "plan_approval") || t.planSentBack() {
		return out
	}
	if c.brief != "" && len(out) == 0 {
		out = append(out, newBrief)
	}
	for _, id := range c.removed {
		out = append(out, fmt.Sprintf("it removes the step %q", title(t.Plan, id)))
	}
	for _, id := range c.skipped {
		out = append(out, fmt.Sprintf("it skips the step %q", title(t.Plan, id)))
	}
	for _, id := range c.stopped {
		// A review of work that just changed has nothing left to interrupt.
		if n := findPlanNodeByID(t.Plan, id); n.Kind != "review" && !slices.Contains(c.removed, id) {
			out = append(out, fmt.Sprintf("it stops the running step %q", title(t.Plan, id)))
		}
	}
	approved := t.approvedPaths()
	for _, n := range c.plan.Nodes {
		old := findPlanNodeByID(t.Plan, n.ID)
		if n.SideEffectRisk && (!old.SideEffectRisk || old.State == NodePassed && slices.Contains(c.redo, n.ID)) {
			out = append(out, fmt.Sprintf("the step %q acts outside the project", n.Title))
		}
		if n.Kind != "work" || len(approved) == 0 || old.ID != "" && slices.Equal(old.ScopePaths, n.ScopePaths) {
			continue
		}
		if len(n.ScopePaths) == 0 {
			out = append(out, fmt.Sprintf("the step %q may change any file, the approved plan only %s", n.Title, strings.Join(approved, ", ")))
		} else if beyond := InspectScope(n.ScopePaths, approved); len(beyond) > 0 {
			out = append(out, fmt.Sprintf("the step %q may change %s, which the approved plan does not", n.Title, strings.Join(beyond, ", ")))
		}
	}
	return out
}

func findPlanNodeByID(p Plan, id string) PlanNode {
	if i := findNodeIndex(p.Nodes, id); i >= 0 {
		return p.Nodes[i]
	}
	return PlanNode{}
}

// applyPlanChange puts a proposed plan into the task. Attempts of steps that do
// not change go on. It returns the attempts that the caller has to stop.
func (s *Service) applyPlanChange(task *Task, c planChange, actor, reason string, stages []Stage, now time.Time, events *[]Event) (stopped []Attempt) {
	project := task.project()
	task.PlanRevision++
	c.plan.Revision = task.PlanRevision
	stoppedBy := "owner"
	if !ownerAction(actor) {
		stoppedBy = "agent"
	}
	for i := range task.Attempts {
		att := &task.Attempts[i]
		if att.State != "running" && att.State != "queued" && att.State != "canceling" {
			continue
		}
		switch {
		case slices.Contains(c.removed, att.NodeID):
			if att.State == "canceling" {
				continue
			}
			if project {
				att.stop(stoppedBy)
				stopped = append(stopped, *att)
				continue
			}
			att.State, att.ReconciliationStatus, att.Error = "superseded", "reconciled", "superseded by plan revision"
		case project && slices.Contains(c.stopped, att.NodeID):
			// The step waits for the confirmed end, so two workers never write at once.
			att.stop(stoppedBy)
			if findPlanNodeByID(c.plan, att.NodeID).SideEffectRisk {
				att.PlanRevision = task.PlanRevision // The owner can still say that it happened.
			}
			stopped = append(stopped, *att)
			continue
		case slices.Contains(c.stopped, att.NodeID):
			att.State, att.Error = "canceled", "stopped by "+stoppedBy
		default:
			if att.State != "canceling" {
				att.PlanRevision = max(att.PlanRevision, task.PlanRevision)
			}
			continue
		}
		att.EndedAt = &now
		stopped = append(stopped, *att)
	}
	stepsChanged := len(c.changed) > 0 || !slices.EqualFunc(task.Plan.Nodes, c.plan.Nodes, func(a, b PlanNode) bool { return a.ID == b.ID })
	if project {
		task.recordPlanChange(c, actor, reason, now)
		task.keepReassignedWork(c)
	}
	task.Plan, task.EvidenceRequests = c.plan, c.requests
	task.Title = cmp.Or(c.title, task.Title)
	task.Brief = cmp.Or(c.brief, task.Brief)
	for _, k := range c.contracts {
		task.writeContract(k.Name, k.Text, now)
	}
	for _, id := range c.redo {
		if c.recheck[id] {
			task.keepOwnResults(id)
		}
		InvalidateEvidenceForNode(task, id, now)
		if idx := findNodeIndex(task.Plan.Nodes, id); idx >= 0 {
			n := &task.Plan.Nodes[idx]
			if n.SideEffectRisk && task.stopping(id) && n.State == NodeRunning {
				continue // The owner says first whether the external action happened.
			}
			n.State, n.Reason, n.Recheck = NodePending, "plan revised", c.recheck[id]
		}
	}
	// A question about the earlier version of a step has its answer now.
	task.dropStepQuestions(func(id string) bool {
		return slices.Contains(c.redo, id) || slices.Contains(c.skipped, id) || findNodeIndex(task.Plan.Nodes, id) < 0
	})
	task.dropReviewRepairFor(c.redo)
	if ownerAction(actor) {
		task.leaveRepairFor(c.redo)
	}
	task.forbidExternal(c.skipped)
	task.syncDoneWhen()
	task.invalidateChangedEvidence()
	data := map[string]any{"plan_revision": task.PlanRevision, "reason": reason}
	if project {
		data["summary"], data["added"], data["changed"], data["removed"], data["stopped"] = c.summary(), c.added, c.changed, c.removed, c.stopped
		if c.restored > 0 {
			data["restored"] = c.restored
		}
	}
	*events = append(*events, taskEvent(task.Scope, *task, "plan.revised", actor, data, now))
	if stepsChanged && task.State == TaskNeedsInput && (!task.held() || project && task.heldByOwner() == nil && task.canGoOn()) {
		// The owner says what a stopped, failed or finished step should do instead.
		task.State = TaskQueued
		task.StageID = findStageByKind(stages, StageInProgress, StageInProgress)
		if len(c.redo) > 0 {
			task.StageID = task.Plan.Nodes[findNodeIndex(task.Plan.Nodes, c.redo[0])].StageID
		}
		task.ReturnStageID, task.Reason = "", ""
	}
	return stopped
}

// keepOwnResults remembers what was checked about a step before it is compared
// again, so that an unchanged result keeps its checks and approvals.
func (t *Task) keepOwnResults(id string) {
	for i := range t.Checks {
		if k := &t.Checks[i]; k.NodeID == id && k.Status != "invalidated" {
			k.Prior = k.Status
		}
	}
	for i := range t.Decisions {
		if d := &t.Decisions[i]; d.NodeID == id && d.Status == "resolved" && d.Kind != workerQuestion {
			d.Prior = d.Status
		}
	}
}

// held reports a decision that the whole task waits for. A proposed plan change
// is not one: the current plan goes on.
func (t *Task) held() bool {
	return slices.ContainsFunc(t.Decisions, func(d Decision) bool { return d.Status == "pending" && d.Kind != planChangeKind })
}

// writeContract saves a contract. Another text becomes the next version.
func (t *Task) writeContract(name, text string, now time.Time) {
	name, text = strings.TrimSpace(name), contractText(text)
	a := Artifact{ID: newID("art"), TaskID: t.ID, ScopeKey: t.Scope.Key(), Name: name, Kind: KindContract, Version: 1, Summary: text, Digest: textDigest(text), Validation: ArtifactReported, Valid: true, CreatedAt: now}
	if old := t.contract(name); old != nil {
		if old.Digest == a.Digest {
			return
		}
		a.Name, a.Version = old.Name, old.Version+1
		old.Valid, old.SupersededBy, old.InvalidatedAt = false, a.ID, &now
	}
	t.Artifacts = append(t.Artifacts, a)
}

func contractText(text string) string { return RedactSensitive(strings.TrimSpace(text)) }

// samePlan compares what two plans tell the workers. States do not count, and
// neither do the steps that Lana adds itself.
func samePlan(a, b Plan) bool {
	steps := func(p Plan) (out []PlanNode) {
		for _, n := range p.Nodes {
			if !n.engineStep() {
				out = append(out, n)
			}
		}
		slices.SortFunc(out, func(x, y PlanNode) int { return strings.Compare(x.ID, y.ID) })
		return out
	}
	return slices.EqualFunc(steps(a), steps(b), func(x, y PlanNode) bool {
		return x.ID == y.ID && x.Title == y.Title && (x.State == NodeSkipped) == (y.State == NodeSkipped) &&
			slices.Equal(sortedStrings(x.DependsOn), sortedStrings(y.DependsOn)) && len(workChanges(x, y, a, b))+len(quietChanges(x, y)) == 0
	})
}

// askPlanChange keeps the current plan going and asks the owner about another
// one. A newer proposal replaces the one before it.
func (t *Task) askPlanChange(c planChange, actor, nodeID string, req TaskActionRequest, events *[]Event, now time.Time) {
	t.dropPlanChange("Another proposal replaced this one")
	req.CommandID, req.PreviewID, req.ExpectedRevision, req.CallerPermissions = "", "", 0, nil
	req.Meta = map[string]string{"requested_by": actor}
	c.plan.Revision = t.PlanRevision
	next, external := t.after(c), newExternal(t.Plan, c.plan)
	d := Decision{
		ID: newID("dec"), TaskID: t.ID, NodeID: nodeID, Kind: planChangeKind, Action: "approve_plan_change", Reason: next.nameExternal(planChangeReason(c, req), external), Allows: next.permits(external),
		Choices: []string{"approve", "reject"}, Status: "pending", CreatedAt: now, Plan: &c.plan, Edit: &req,
	}
	t.Decisions = append(t.Decisions, d)
	*events = append(*events, taskEvent(t.Scope, *t, "decision.requested", actor, map[string]any{"decision_id": d.ID, "kind": d.Kind, "reason": d.Reason}, now))
}

func planChangeReason(c planChange, req TaskActionRequest) string {
	why := ""
	if r := strings.TrimSpace(req.Reason); r != "" {
		why = " Why: " + capRunes(RedactSensitive(r), 1000)
	}
	return fmt.Sprintf("%s proposes another plan. %s Only you can allow it, because %s.%s", req.Meta["requested_by"], c.summary(), strings.Join(c.needs, "; "), why)
}

// waitsForPlanChange returns the open proposal that the lead's next part waits
// for. Two proposals at once would not know of each other.
func (t *Task) waitsForPlanChange(n PlanNode) *Decision {
	for i := range t.Decisions {
		if d := &t.Decisions[i]; n.Kind == planNodeKind && n.ID != planNodeID && d.Kind == planChangeKind && d.Status == "pending" {
			return d
		}
	}
	return nil
}

// dropPlanChange closes an open proposal.
func (t *Task) dropPlanChange(why string) {
	for i := range t.Decisions {
		if d := &t.Decisions[i]; d.Kind == planChangeKind && d.Status == "pending" {
			d.Status, d.Resolution, d.Plan, d.Edit = "invalidated", why, nil, nil
			if i := findNodeIndex(t.Plan.Nodes, d.NodeID); i >= 0 && t.Plan.Nodes[i].Kind == planNodeKind {
				// The lead plans this part again after the owner's answer.
				t.Plan.Nodes[i].State, t.Plan.Nodes[i].Reason = NodePending, why
			}
		}
	}
}

func (t *Task) endRefinement(nodeID, reason string) {
	if i := findNodeIndex(t.Plan.Nodes, nodeID); i >= 0 && t.Plan.Nodes[i].Kind == planNodeKind && t.Plan.Nodes[i].State == NodeNeedsInput {
		t.Plan.Nodes[i].State, t.Plan.Nodes[i].Reason = NodePassed, reason
	}
}

// resolvePlanChange carries out the owner's answer to a proposed plan. The
// change is worked out again against the plan of now. When that gives another
// result than the owner saw, the owner is asked again.
func (s *Service) resolvePlanChange(ctx context.Context, task *Task, i int, actor, response string, planOnly bool, stages []Stage, events *[]Event, now time.Time) (dispatch bool, stopped []Attempt, err error) {
	d := &task.Decisions[i]
	req, seen, seenReason, nodeID := d.Edit, d.Plan, d.Reason, d.NodeID
	d.Edit, d.Plan = nil, nil
	if response == "approve" {
		if req == nil || seen == nil {
			return false, nil, codedErr(ErrStaleRevision, "stale_plan_change", "this proposal is no longer complete; ask for it again", nil)
		}
		c, err := s.proposePlan(ctx, task.Scope, *task, actor, *req, stages, now)
		if err != nil {
			return false, nil, codedErr(ErrStaleRevision, "stale_plan_change", "The plan changed since this was proposed: "+err.Error()+" Reject it, or ask for a new proposal.", nil)
		}
		// renewApprovals keeps the part about the external steps up to date.
		seenReason, _, _ = strings.Cut(seenReason, externalNote)
		if !samePlan(c.plan, seen.withChoices(c.plan)) || strings.TrimSuffix(planChangeReason(c, *req), ".") != strings.TrimSuffix(seenReason, ".") {
			d.Status, d.Resolution = "invalidated", ""
			task.askPlanChange(c, req.Meta["requested_by"], nodeID, *req, events, now)
			return task.State != TaskNeedsInput, nil, nil
		}
		shown := *d
		stopped = s.applyPlanChange(task, c, actor, req.Reason, stages, now, events)
		if !planOnly {
			task.allowShown(shown) // The question named the new external steps, with all their texts.
		}
		task.endRefinement(nodeID, "")
	} else {
		task.endRefinement(nodeID, "You did not approve the next steps")
	}
	if task.State == TaskNeedsInput && !task.held() {
		dispatch, err = s.finishTask(ctx, task, nodeID, latestCandidate(task.Plan), stages, events, now)
		return dispatch, stopped, err
	}
	return task.State.IsActive(), stopped, nil
}

// previewHash is the exact change that a preview is bound to. What may differ
// between preview and apply is left out.
func previewHash(req TaskActionRequest) string {
	req.CommandID, req.PreviewID, req.ExpectedRevision, req.CallerPermissions = "", "", 0, nil
	return hashPayload(req)
}

// PlanIsDraft reports whether the task waits for the owner's approval of its
// first plan, so that no step of the work ran or can run.
func (s *Service) PlanIsDraft(ctx context.Context, taskID string) bool {
	active, err := s.store.ListAllActiveTasks(ctx)
	if err != nil {
		return false
	}
	for _, t := range active {
		if t.ID == taskID {
			return t.project() && t.State == TaskNeedsInput && hasPendingDecision(t.Decisions, "plan_approval") &&
				!slices.ContainsFunc(t.Plan.Nodes, func(n PlanNode) bool { return n.Kind == "work" && n.State != NodePending })
		}
	}
	return false
}
