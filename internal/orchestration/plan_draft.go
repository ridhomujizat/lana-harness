package orchestration

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	planNodeKind  = "plan"
	planNodeID    = "plan"
	maxDraftSteps = 12 // in one draft; the lead adds the rest in later parts
)

// planDraft is what the coordinator returns from the planning step.
type planDraft struct {
	Title    string           `json:"title"`
	Summary  string           `json:"summary"`
	DoneWhen []DoneWhenItem   `json:"done_when"`
	Steps    []ActivationStep `json:"steps"`
	// Proof maps a requested proof to the step that records it.
	Proof proofSteps `json:"proof"`
	// Review names the reviewer that the owner wants, its model and its laptop.
	// Lana chooses the reviewer itself when it is empty.
	Review *struct {
		Profile string `json:"profile"`
		Laptop  string `json:"laptop"`
		Model   string `json:"model"`
		Effort  string `json:"effort"`
	} `json:"review"`
	// The rest is for a Project task.
	Strategy  string         `json:"strategy"`
	Contracts []PlanContract `json:"contracts"`
	// RefineAfter names steps of this draft. The lead plans the next part from
	// their results.
	RefineAfter []string `json:"refine_after"`
}

// withReview returns the steps, with the review that the lead placed after them.
func (d planDraft) withReview(title string) []ActivationStep {
	if d.Review == nil || strings.TrimSpace(d.Review.Profile) == "" {
		return d.Steps
	}
	review := ActivationStep{
		ID: "review", Title: "Review", Kind: "review", Profile: d.Review.Profile, Laptop: d.Review.Laptop, Model: d.Review.Model, Effort: d.Review.Effort,
		Goal: "Independently verify combined candidate changes for: " + title,
	}
	for _, st := range d.Steps {
		if !slices.ContainsFunc(d.Steps, func(o ActivationStep) bool { return slices.Contains(o.DependsOn, st.ID) }) {
			review.DependsOn = append(review.DependsOn, st.ID)
		}
	}
	return append(slices.Clone(d.Steps), review)
}

// proofSteps ignores a value of another shape: a good plan must not fail over it.
type proofSteps map[string]string

func (p *proofSteps) UnmarshalJSON(b []byte) error {
	var m map[string]string
	if json.Unmarshal(b, &m) == nil {
		*p = m
	}
	return nil
}

// addPlanningStep puts a step in front of the default plan in which the
// coordinator drafts the real one (REQ-OR-40). The default steps stay as the
// fallback. In the Workbench a board with several work stages is a plan already.
// In a Project the lead places its steps on those stages.
func (s *Service) addPlanningStep(ctx context.Context, scope Scope, task *Task, settings ScopeSettings, stages []Stage) {
	work := -1
	pinned := false
	for i, n := range task.Plan.Nodes {
		if n.State == NodeSkipped || n.Kind != "work" {
			continue
		}
		pinned = pinned || n.Pinned
		if work >= 0 && (!task.project() || pinned) {
			return // The plan is there, or the owner said who does each stage.
		}
		if work < 0 {
			work = i
		}
	}
	if work < 0 {
		return
	}
	catalog, err := s.ListChoices(ctx, scope, "", "")
	if err != nil {
		return
	}
	lead, ok := canonicalProfileMatch(catalog, task.Coordinator)
	if !ok || !lead.Available || !lead.Capabilities.SupportsRole(RoleCoordinator) {
		return
	}
	var workers []string
	var offered []ChoiceCatalogItem
	add := func(c ChoiceCatalogItem) {
		limits := ""
		if c.Executor == "codex" {
			limits = ", has no network and no screen, so it cannot download anything or take a picture of an app"
		}
		workers = append(workers, fmt.Sprintf("- %s: %s (%s)%s%s", c.ID, c.Name, c.Executor, limits, planModels(c)))
	}
	first := task.Plan.Nodes[work]
	for _, c := range catalog {
		saved := slices.ContainsFunc(settings.Profiles, func(p Profile) bool { return p.ID == c.ID })
		if saved || len(settings.Profiles) == 0 || first.Pinned && c.ID == first.ChoiceID {
			offered = append(offered, c)
		}
		if !c.Available || c.CannotWork != "" || !c.Capabilities.SupportsRole(RoleWorker) {
			continue
		}
		if first.Pinned && c.ID == first.ChoiceID || !first.Pinned && (saved || len(settings.Profiles) == 0) {
			add(c)
		}
	}
	if len(workers) == 0 {
		return
	}
	node := PlanNode{
		ID: planNodeID, Kind: planNodeKind, Title: "Prepare the plan", StageID: first.StageID, State: NodePending,
		Role: RoleCoordinator, Assignee: lead.ProfileID, ChoiceID: lead.ID, ProfileID: lead.ProfileID,
		DependsOn: []string{}, Goal: task.Brief, RetryLimit: 1,
		Instructions: planInstructions(workers, task, s.workspace.rootNames(ctx, task.Workspace), s.planLaptops(ctx, task.Workspace, offered)),
	}
	if node.Assignee == "" {
		node.Assignee = task.Coordinator
	}
	if task.project() {
		node.Instructions += stageInstructions(task.Plan, stages, catalog)
	}
	for i := range task.Plan.Nodes {
		if n := &task.Plan.Nodes[i]; len(n.DependsOn) == 0 {
			n.DependsOn = []string{planNodeID}
			task.Plan.Edges = append(task.Plan.Edges, PlanEdge{From: planNodeID, To: n.ID, Kind: EdgeOrder})
		}
	}
	task.Plan.Nodes = append([]PlanNode{node}, task.Plan.Nodes...)
}

// useCoordinatorModel gives the model and effort that the owner picked for the coordinator
// to every step that runs on the coordinator's own agent. A step whose stage
// names its agents keeps what the stage says.
func (s *Service) useCoordinatorModel(ctx context.Context, scope Scope, task *Task, stages []Stage) {
	if task.CoordinatorModelID == "" && task.CoordinatorEffort == "" {
		return
	}
	catalog, err := s.ListChoices(ctx, scope, "", "")
	if err != nil {
		return
	}
	lead, ok := canonicalProfileMatch(catalog, task.Coordinator)
	if !ok {
		return
	}
	for i := range task.Plan.Nodes {
		n := &task.Plan.Nodes[i]
		chosen := slices.ContainsFunc(stages, func(st Stage) bool {
			rp := st.RolePolicies[n.Role]
			return st.ID == n.StageID && rp != nil && len(rp.Choices) > 0
		})
		if n.ProfileID != lead.ProfileID || n.Pinned || n.ModelID != "" || n.Effort != "" || chosen && n.Kind != planNodeKind {
			continue
		}
		n.ProviderID, n.ModelID, n.Effort = task.CoordinatorProviderID, task.CoordinatorModelID, task.CoordinatorEffort
	}
}

// planLaptops lists the linked laptops that a step may use, with the workers
// that can change files there and the agents that can review there.
func (s *Service) planLaptops(ctx context.Context, workspace string, catalog []ChoiceCatalogItem) []string {
	if !s.canSendWork(ctx, workspace) {
		return nil
	}
	var lines []string
	for _, l := range s.Laptops(ctx) {
		can := func(role string) string {
			var ids []string
			for _, c := range catalog {
				if c.Available && (role != RoleWorker || c.CannotWork == "") && c.Capabilities.SupportsRole(role) && l.cannotRun(c.Executor, c.Name, role) == "" {
					ids = append(ids, c.ID)
				}
			}
			return strings.Join(ids, ", ")
		}
		if workers, reviewers := can(RoleWorker), can(RoleReviewer); workers+reviewers != "" {
			lines = append(lines, fmt.Sprintf("- %s: %s (workers: %s; reviewers: %s)", l.ID, l.Name, cmp.Or(workers, "none"), cmp.Or(reviewers, "none")))
		}
	}
	return lines
}

// planModels lists the models of a worker, for an owner who names one. An agent
// with a whole catalog takes any of them, so only its size is worth the space.
func planModels(c ChoiceCatalogItem) string {
	var ids []string
	for _, m := range c.Models {
		if m.Available {
			ids = append(ids, m.ID)
		}
	}
	switch {
	case len(ids) == 0:
		return ""
	case len(ids) > 30:
		return fmt.Sprintf(", %d models by exact id, such as %s", len(ids), ids[0])
	}
	return ", models: " + strings.Join(ids, ", ")
}

func planInstructions(workers []string, task *Task, repos, laptops []string) string {
	var b strings.Builder
	b.WriteString(`You are the lead. Only plan: read the project, change no file, start no agent and do none of the work yourself.
Split the request above into the smallest useful set of steps. One step is right for a small job. Give parallel steps scope_paths that do not overlap. A worker sees the goal of its own step, the brief of the task and the reports of the steps it waits for, so do not repeat those. The goal says what to build, the files, and every name or format that a step beside it relies on.
Follow the owner's wishes about how to split the work and who does what, also when they ask for more steps than you would choose. Lana adds the final review itself, so plan no review step.

Workers (use the id before the colon as profile):
`)
	b.WriteString(strings.Join(workers, "\n"))
	b.WriteString(`

Only when the request names a model for a step, or asks for different or better models, add "model" with a model listed for that worker, and "effort" (low, medium, high) when the request asks for it. Leave both out otherwise.
Only when the request names who reviews, or with which model, add "review":{"profile":"worker id","model":"model id"} next to steps. It should not be the agent that did the work.
Only when the request says that the owner must approve or confirm a result before the work goes on, such as a design, make that result its own step and add "approval" with a short question for the owner, in the owner's language. Every step that builds on it must depend on it.`)
	if len(laptops) > 0 {
		b.WriteString("\n\nThese linked laptops can also run a step. Only when the request asks for one of them, add \"laptop\" with the id before the colon to that step, and give it one of the workers listed there. Lana moves the files both ways. The final review runs on this laptop. Only when the request wants the review on a linked laptop too, add \"review\":{\"profile\":\"reviewer id\",\"laptop\":\"laptop id\"} next to steps, with one of the reviewers listed there, and not the agent that did the work when there is another one.\n" + strings.Join(laptops, "\n"))
	}
	if len(repos) > 0 {
		b.WriteString("\n\nThe project folder holds several Git repositories, each in its own folder: " + strings.Join(repos, ", ") +
			". Give every step scope_paths that start with the folder of each repository it changes, such as " + repos[0] + "/. A check command runs in a copy of the project folder that holds only the repositories named in scope_paths, so start it with cd into one of those. Write no check that a repository did not change: Lana keeps each step inside its scope_paths.")
	}
	b.WriteString(task.inheritedNote())
	if task.hasOwnerDoneWhen() {
		b.WriteString("\n\nThe owner already wrote the Done when list. Return an empty done_when. The list:")
		for _, d := range task.DoneWhen {
			b.WriteString("\n- " + d.Text)
		}
	} else {
		b.WriteString(`

Draft the Done when list: one to five outcomes, each with one check. Use kind "command" with a command that Lana can run in the project folder, without a network or a new install, or kind "review" when a person must read the result. Write it in the owner's language.`)
	}
	if len(task.EvidenceRequests) > 0 {
		b.WriteString("\n\nThe owner also asked for proof. Lana collects it, so do not list it in done_when. In proof, name for each id the one step whose result it shows, and say so in the goal of that step:")
		for _, r := range task.EvidenceRequests {
			b.WriteString("\n- " + r.ID + ": " + r.Kind + ", " + r.Description)
		}
	}
	proof := ""
	if len(task.EvidenceRequests) > 0 {
		proof = `,"proof":{"proof id":"short_id"}`
	}
	b.WriteString("\n\nEnd your message with exactly one block in this form:\n```lana-plan\n" +
		`{"title":"short task title","summary":"one sentence on the split","done_when":[{"text":"All tests pass","check":{"kind":"command","command":"npm test"}},{"text":"The page is easy to use","check":{"kind":"review"}}],"steps":[{"id":"short_id","title":"Short title","goal":"Complete assignment","profile":"worker id","depends_on":[],"scope_paths":["src/a.js"]}]` + proof + `}` +
		"\n```")
	return b.String()
}

func (t *Task) hasOwnerDoneWhen() bool {
	return slices.ContainsFunc(t.DoneWhen, func(d DoneWhenItem) bool { return d.Source != "agent" })
}

func parsePlanDraft(message string) (planDraft, error) {
	d, err := readPlanDraft(message)
	if err == nil && len(d.Steps) == 0 {
		err = fmt.Errorf("the plan has no steps, expected 1 to %d", maxDraftSteps)
	}
	return d, err
}

// readPlanDraft reads a draft. A later part may be empty.
func readPlanDraft(message string) (planDraft, error) {
	var d planDraft
	block := lastFencedBlock(message, "lana-plan")
	if strings.TrimSpace(block) == "" {
		return d, errors.New("the lead returned no plan")
	}
	if err := json.Unmarshal([]byte(block), &d); err != nil {
		return d, fmt.Errorf("the plan could not be read: %w", err)
	}
	if len(d.Steps) > maxDraftSteps {
		return d, fmt.Errorf("the plan has %d steps, expected 1 to %d", len(d.Steps), maxDraftSteps)
	}
	for _, st := range d.Steps {
		if st.Kind != "" && st.Kind != "work" {
			return d, fmt.Errorf("step %q is not a work step", st.ID)
		}
		if strings.TrimSpace(st.ID) == "" || isPlanStep(st.ID) || strings.TrimSpace(st.Goal) == "" || strings.TrimSpace(st.Profile) == "" {
			return d, fmt.Errorf("step %q needs its own id, a goal and a profile", st.ID)
		}
	}
	for _, item := range d.DoneWhen {
		if k := item.Check.Kind; k != "command" && k != "review" && k != "owner" {
			return d, fmt.Errorf("unknown check %q", k)
		}
	}
	for _, id := range d.RefineAfter {
		if !slices.ContainsFunc(d.Steps, func(st ActivationStep) bool { return st.ID == id }) {
			return d, fmt.Errorf("refine_after names %q, which is not a step of this draft", id)
		}
	}
	return d, nil
}

// checkDraft refuses a draft that names another worker or strategy than the
// task allows.
func (t *Task) checkDraft(planning PlanNode, d planDraft) error {
	allowed := strings.Split(planning.Instructions, "\n")
	for _, st := range d.Steps {
		if st.Profile == "" {
			continue // The stage or the owner chooses.
		}
		if !slices.ContainsFunc(allowed, func(l string) bool { return strings.HasPrefix(l, "- "+st.Profile+": ") }) {
			return fmt.Errorf("step %q names an unknown worker %q", st.ID, st.Profile)
		}
	}
	if !t.project() {
		return nil
	}
	strategy, err := checkedStrategy(d.Strategy, 0, false)
	if err == nil && strategy != "" && t.Strategy != "" && strategy != t.Strategy {
		err = fmt.Errorf("the owner chose the strategy %s, not %s", t.Strategy, strategy)
	}
	return err
}

// applyPlanDraft replaces the default steps of a task with the drafted ones.
// The task is unchanged when the draft cannot be used.
func (s *Service) applyPlanDraft(ctx context.Context, scope Scope, task *Task, d planDraft, now time.Time) error {
	planning := task.Plan.Nodes[findNodeIndex(task.Plan.Nodes, planNodeID)]
	if err := task.checkDraft(planning, d); err != nil {
		return err
	}
	stages, _, err := s.resolveStagesForScope(ctx, scope, task.BoardID)
	if err != nil {
		return err
	}
	if !task.project() {
		d.Contracts, d.RefineAfter = nil, nil
	} else if err := task.placeSteps(&d, stages, true); err != nil {
		return err
	}
	reviewer := task.Reviewer
	if task.project() && sameAgentIdentity(reviewer, task.Coordinator) {
		settings, err := s.loadOrDefaultSettings(ctx, scope)
		if err != nil {
			return err
		}
		if !settings.namesReviewer() {
			reviewer = "" // Nobody named one. The lead does not review without a question.
		}
	}
	plan, err := s.buildPlanFromActivationSteps(ctx, ActivationRequest{
		Scope: scope, BoardID: task.BoardID, Coordinator: task.Coordinator, Reviewer: reviewer, Steps: d.withReview(task.Title),
	}, task.Title, task.Brief)
	if err != nil {
		return err
	}
	for i := range plan.Nodes {
		if n := &plan.Nodes[i]; len(n.DependsOn) == 0 {
			n.DependsOn = []string{planNodeID}
			plan.Edges = append(plan.Edges, PlanEdge{From: planNodeID, To: n.ID, Kind: EdgeOrder})
		}
	}
	plan.Nodes = append([]PlanNode{planning}, plan.Nodes...)
	for _, n := range task.Plan.Nodes { // The rule that skipped a stage still holds.
		if task.project() && n.State == NodeSkipped && !slices.ContainsFunc(plan.Nodes, func(p PlanNode) bool { return p.StageID == n.StageID || p.ID == n.ID }) {
			n.DependsOn = []string{}
			plan.Nodes = append(plan.Nodes, n)
		}
	}
	if len(d.RefineAfter) > 0 {
		later := planning.nextPart(task.freeStepID(planNodeID), d.RefineAfter)
		plan.Nodes = append(plan.Nodes, later)
		for _, n := range plan.Nodes {
			if n.Kind == "review" {
				plan.joinAfter(n.ID, later.ID) // It looks at the later part too.
			}
		}
	}
	plan.Goal, plan.Revision = task.Brief, task.PlanRevision+1
	if err := ValidatePlan(&plan); err != nil {
		return err
	}
	if err := s.leavePaidOut(ctx, stages, *task, &plan); err != nil {
		return err
	}
	next := cloneJSON(*task)
	next.Plan, next.PlanRevision, next.PlanHistory = plan, plan.Revision, nil
	if task.project() {
		for _, k := range d.Contracts {
			if err := k.check(); err != nil {
				return err
			}
			next.writeContract(k.Name, k.Text, now)
		}
		if d.Strategy == StrategySingle {
			next.Strategy = d.Strategy
		}
		if err := next.checkNewPlan(); err != nil {
			return err
		}
		next.Strategy, plan = task.Strategy, next.Plan
		if short := next.missingWorkers(); short != "" && len(d.RefineAfter) == 0 && planning.RetryCount == 0 {
			return errors.New(short)
		}
	}
	s.useCoordinatorModel(ctx, scope, &next, stages)
	plan = next.Plan
	for i := range next.EvidenceRequests {
		if r := &next.EvidenceRequests[i]; findNodeIndex(plan.Nodes, r.NodeID) < 0 {
			r.NodeID = ""
			if i := findNodeIndex(plan.Nodes, d.Proof[r.ID]); i >= 0 && plan.Nodes[i].Kind == "work" {
				r.NodeID = plan.Nodes[i].ID
			}
		}
	}
	if len(d.DoneWhen) > 0 && !task.hasOwnerDoneWhen() {
		if err := next.replaceDoneWhen(d.DoneWhen, "agent", now); err != nil {
			return err
		}
	} else if err := validateDoneWhen(next.DoneWhen, &plan); err != nil {
		return err
	}
	// New task fills an empty title with the start of the request.
	if title := strings.TrimSpace(d.Title); title != "" && strings.HasPrefix(task.Brief, strings.TrimSuffix(task.Title, "…")) {
		next.Title = RedactSensitive(capRunes(title, 100))
	}
	next.syncDoneWhen()
	*task = next
	return nil
}

// finishPlanning ends the planning step. The lead gets one more try for a plan
// that cannot be used. After that the task continues with the default steps.
func (s *Service) finishPlanning(ctx context.Context, scope Scope, task *Task, attIdx int, status ExecutionStatus, stages []Stage, events *[]Event, now time.Time) (dispatch bool) {
	if task.Attempts[attIdx].NodeID != planNodeID {
		return s.finishNextPart(ctx, scope, task, attIdx, status, stages, events, now)
	}
	draft, err := planDraft{}, error(nil)
	if status.State == "completed" {
		draft, err = parsePlanDraft(status.Summary)
	} else {
		err = errors.New(status.Error)
	}
	if err == nil {
		err = s.applyPlanDraft(ctx, scope, task, draft, now)
	}
	att := &task.Attempts[attIdx]
	att.PlanRevision = task.PlanRevision
	att.ReconciliationStatus = "reconciled"
	node := &task.Plan.Nodes[findNodeIndex(task.Plan.Nodes, planNodeID)]
	node.State = NodePassed
	node.CandidateRef, node.WorktreeBranch, node.ResumeRef = "", "", ""
	att.CandidateRef = ""
	again := err != nil && status.State == "completed" && node.RetryCount == 0
	if again {
		node.RetryCount++
		node.State = NodePending
		node.RetryNote = unusableDraft(err)
	}
	if err != nil {
		att.State = "failed"
		att.Error = RedactSensitive(err.Error())
	}
	if again {
		node.Reason = "Asking for a new plan: " + att.Error
		task.State = TaskQueued
		*events = append(*events, taskEvent(scope, *task, "plan.draft_retried", "system", map[string]any{"attempt_id": att.ID, "error": att.Error}, now))
		return true
	}
	node.RetryNote = ""
	if err != nil {
		node.Reason = "Continues as one step: " + att.Error
		*events = append(*events, taskEvent(scope, *task, "plan.draft_failed", "system", map[string]any{"attempt_id": att.ID, "error": att.Error}, now))
	} else {
		att.State = "completed"
		att.Summary = RedactSensitive(draft.Summary)
		node.Reason = ""
		if len(draft.RefineAfter) == 0 {
			node.Reason = task.missingWorkers()
		}
		*events = append(*events, taskEvent(scope, *task, "plan.drafted", node.Assignee, map[string]any{"attempt_id": att.ID, "steps": len(draft.Steps), "plan_revision": task.PlanRevision}, now))
	}
	if task.Autonomy == AutonomyAskFirst || task.planSentBack() {
		task.askPlanApproval(scope, stages, events, now, "", 0)
		return false
	}
	task.State = TaskQueued
	return true
}

func unusableDraft(err error) string {
	return "Your plan could not be used: " + capRunes(RedactSensitive(err.Error()), 500) + ". Send the whole plan again as valid JSON, and write every double quote inside a text as \\\"."
}

// replan sends the plan back to the lead with what the owner wants changed. It
// reports false when there is no lead's plan or no wish: the owner then changes
// the steps by hand.
func (t *Task) replan(wish string) bool {
	i := findNodeIndex(t.Plan.Nodes, planNodeID)
	if wish = strings.TrimSpace(wish); wish == "" || i < 0 || t.Plan.Nodes[i].Kind != planNodeKind {
		return false
	}
	var b strings.Builder
	b.WriteString("The owner read your plan and did not approve it yet. Change it as the owner asks and send the whole plan again. The owner wants: " + capRunes(RedactSensitive(wish), 2000) + "\nYour plan was:")
	for _, n := range t.Plan.Nodes {
		if n.Kind == "work" {
			fmt.Fprintf(&b, "\n- %s (%s, after %s): %s", n.ID, n.Title, strings.Join(n.DependsOn, ", "), capRunes(n.Goal, 600))
		}
	}
	n := &t.Plan.Nodes[i]
	n.State, n.Reason, n.RetryCount, n.RetryNote = NodePending, "", 0, capRunes(b.String(), 12000)
	t.State, t.Reason = TaskQueued, ""
	return true
}

// planSentBack tells whether the owner sent the last plan back and has not
// seen a new one.
func (t *Task) planSentBack() bool {
	for i := len(t.Decisions) - 1; i >= 0; i-- {
		if d := t.Decisions[i]; d.Kind == "plan_approval" {
			return d.Status == "resolved" && d.Resolution == "revise_plan"
		}
	}
	return false
}

// askPlanApproval holds the task until the owner approves its plan.
func (t *Task) askPlanApproval(scope Scope, stages []Stage, events *[]Event, now time.Time, notice string, uncommitted int) {
	t.State = TaskNeedsInput
	t.ReturnStageID = t.StageID
	t.StageID = findStageByKind(stages, StageNeedYou, StageNeedYou)
	reason := "Ask first policy requires plan approval before dispatching workers"
	if notice != "" {
		reason += ". " + notice
	}
	dec := Decision{
		ID: newID("dec"), TaskID: t.ID, Kind: "plan_approval", DoneWhen: t.DoneWhen, Action: "approve_plan", Reason: t.nameExternal(reason, t.externalSteps()), Allows: t.planPermits(),
		UncommittedFiles: uncommitted, Choices: []string{"approve", "revise_plan", "cancel"}, Status: "pending", CreatedAt: now,
	}
	t.Decisions = append(t.Decisions, dec)
	data := map[string]any{"decision_id": dec.ID, "kind": dec.Kind}
	if uncommitted > 0 {
		data["uncommitted_files"] = uncommitted
	}
	*events = append(*events, taskEvent(scope, *t, "decision.requested", "system", data, now))
}
