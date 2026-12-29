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
	// inheritedAssignment marks a step whose agent nobody chose: it got the lead.
	inheritedAssignment = "Inherited role default"
	// stageAssignment asks the owner who works in the stages without an agent.
	stageAssignment = "stage_assignment"
)

const noAgentYet = "This stage has no agent yet"

// unassigned tells whether nobody chose an agent for the step.
func (n PlanNode) unassigned() bool {
	if n.Pinned {
		return false
	}
	return n.AssignmentReason == inheritedAssignment || strings.TrimSpace(n.ProfileID+n.ChoiceID+n.Assignee) == ""
}

// stagePolicy gives the stage of a step and who may work there.
func stagePolicy(stages []Stage, stageID, role string) (Stage, *RolePolicy) {
	for _, st := range stages {
		if st.ID == stageID {
			if rp := st.RolePolicies[role]; rp != nil && len(rp.Choices) > 0 {
				return st, rp
			}
			return st, nil
		}
	}
	return Stage{ID: stageID, Name: stageID}, nil
}

// unfitFor tells why an agent cannot do this role in this stage. An agent that
// lists no skills or tools has no known limit.
func (c ChoiceCatalogItem) unfitFor(st Stage, role string) string {
	if !c.Capabilities.SupportsRole(role) {
		return fmt.Sprintf("%s cannot be a %s", c.Name, role)
	}
	lacks := func(kind string, need, have []string) string {
		for _, v := range need {
			if v != "" && len(have) > 0 && !slices.Contains(have, v) {
				return fmt.Sprintf("%s does not have the %s %q that the stage %s needs", c.Name, kind, v, cmp.Or(st.Name, st.ID))
			}
		}
		return ""
	}
	return cmp.Or(lacks("skill", st.Skills, c.Skills), lacks("tool", st.Tools, c.Tools))
}

// canTake tells why an agent cannot be the answer for a stage, also when it
// is only switched off or may not change files here.
func (c ChoiceCatalogItem) canTake(st Stage, role string) string {
	if why := c.unfitFor(st, role); why != "" {
		return why
	}
	if role == RoleWorker {
		return c.CannotWork
	}
	return ""
}

// fitCatalog marks the agents that cannot do the step, so that no choice and
// no pin starts one of them.
func fitCatalog(catalog []ChoiceCatalogItem, st Stage, role string) []ChoiceCatalogItem {
	out := slices.Clone(catalog)
	for i := range out {
		out[i].unfit = out[i].unfitFor(st, role)
	}
	return out
}

// policyFits tells whether some choice of the stage may do the step. One that
// is only busy, signed out or without quota still counts: the step waits.
func policyFits(rp *RolePolicy, catalog []ChoiceCatalogItem, st Stage, role string) bool {
	return rp != nil && slices.ContainsFunc(rp.Choices, func(ch StageChoice) bool {
		item, ok := canonicalProfileMatch(catalog, ch.ProfileID)
		return ok && item.unfitFor(st, role) == ""
	})
}

// bind gives a step to an agent. The model stays only with the same agent.
func (t *Task) bind(n *PlanNode, item ChoiceCatalogItem, reason string) {
	if n.ProfileID != item.ProfileID {
		n.ProviderID, n.ModelID, n.Effort = "", "", ""
		n.AccountRef, n.AccountLabel, n.AccountAuto = "", "", false
	}
	n.ChoiceID, n.ProfileID, n.AssignmentReason = item.ID, item.ProfileID, reason
	n.Assignee = item.ProfileID
	if item.Kind == "native_agent" {
		n.Assignee = item.Name
	}
	if n.Kind == "review" {
		n.SameAgentReview = t.worksIn(item)
	}
}

// release lets the stage choose the agent of the step again.
func (n *PlanNode) release() {
	n.ChoiceID, n.ProfileID, n.ProviderID, n.ModelID, n.Effort = "", "", "", "", ""
	n.AccountRef, n.AccountLabel, n.AccountAuto, n.AssignmentReason = "", "", false, ""
}

// worksIn tells whether the agent does a work step of the plan.
func (t *Task) worksIn(item ChoiceCatalogItem) bool {
	return slices.ContainsFunc(t.Plan.Nodes, func(n PlanNode) bool {
		return n.Kind == "work" && n.State != NodeSkipped && (n.ProfileID == item.ProfileID || sameAgentIdentity(n.Assignee, item.Name))
	})
}

// namesReviewer tells whether somebody set the reviewer. The settings also name
// the lead when nobody did.
func (c ScopeSettings) namesReviewer() bool {
	src := c.Sources["reviewer"]
	return src != "" && src != "default"
}

// projectDefault is the agent that the project itself names for a role: the
// reviewer of its settings, or its only agent that can do the step. The lead
// does not count, so its work is never taken for granted.
func (s *Service) projectDefault(ctx context.Context, t *Task, settings ScopeSettings, catalog []ChoiceCatalogItem, st Stage, role string) (ChoiceCatalogItem, string) {
	if role == RoleReviewer {
		if !sameAgentIdentity(t.Reviewer, t.Coordinator) || settings.namesReviewer() {
			if item, ok := canonicalProfileMatch(catalog, t.Reviewer); ok && item.canTake(st, role) == "" && item.needsPaid() == nil {
				return item, "Reviewer of the project"
			}
		}
	}
	var members []string
	s.mu.RLock()
	projects := s.projects
	s.mu.RUnlock()
	if projects != nil {
		if p, err := projects.GetProject(ctx, t.Scope.ProjectID); err == nil {
			members = append(members, p.Members...)
		}
	}
	for _, p := range settings.Profiles {
		members = append(members, p.ID)
	}
	var only []ChoiceCatalogItem
	for _, m := range members {
		item, ok := canonicalProfileMatch(catalog, m)
		if !ok || sameAgentIdentity(item.ID, t.Coordinator) || item.canTake(st, role) != "" || item.Paid || item.needsPaid() != nil ||
			slices.ContainsFunc(only, func(o ChoiceCatalogItem) bool { return o.ID == item.ID }) {
			continue
		}
		if role == RoleReviewer && t.worksIn(item) {
			continue // Nobody becomes the reviewer of its own work without a question.
		}
		only = append(only, item)
	}
	if len(only) != 1 {
		return ChoiceCatalogItem{}, ""
	}
	return only[0], "The only agent of the project that can do this step"
}

// askMissingAssignments finds every stage of the plan that has no agent yet and
// asks for all of them in one question, before work starts. It reports whether
// it asked. The steps that have an agent go on when the work has started.
func (s *Service) askMissingAssignments(ctx context.Context, t *Task, stages []Stage, catalog []ChoiceCatalogItem, events *[]Event, now time.Time) bool {
	if !t.project() || slices.ContainsFunc(t.Plan.Nodes, func(n PlanNode) bool { return n.Kind == planNodeKind && !n.State.IsTerminal() }) {
		return false // The plan is not there yet.
	}
	settings, err := s.loadOrDefaultSettings(ctx, t.Scope)
	if err != nil {
		return false
	}
	var missing []MissingAssignment
	for i := range t.Plan.Nodes {
		n := &t.Plan.Nodes[i]
		if n.Kind == "evidence" && n.State == NodePending && strings.TrimSpace(n.ProfileID+n.ChoiceID) == "" && sameAgentIdentity(n.Assignee, t.Coordinator) {
			t.proofByWorker(n, catalog)
		}
		if n.Kind != "work" && n.Kind != "review" || n.Pinned || n.State != NodePending && n.State != NodeQueued || countNodeAttempts(t.Attempts, n.ID) > 0 || t.waitsForAgent(n.ID) {
			continue
		}
		role := executionRole(*n)
		st, rp := stagePolicy(stages, n.StageID, role)
		if !n.unassigned() {
			item, ok := canonicalProfileMatch(catalog, cmp.Or(n.ProfileID, n.ChoiceID, n.Assignee))
			ofStage := rp != nil && slices.ContainsFunc(rp.Choices, func(ch StageChoice) bool { return ch.ID == n.ChoiceID })
			if ok && item.unfitFor(st, role) == "" || !ofStage || policyFits(rp, catalog, st, role) {
				continue // An agent named for the step stays, also when it must wait.
			}
		}
		if policyFits(rp, catalog, st, role) {
			n.release()
			continue
		}
		if item, paid, ok := t.answered(catalog, st, role); ok {
			t.bindChosen(n, item, paid)
			continue
		}
		if item, reason := s.projectDefault(ctx, t, settings, catalog, st, role); reason != "" {
			t.bind(n, item, reason)
			continue
		}
		n.Reason = noAgentYet
		if j := slices.IndexFunc(missing, func(m MissingAssignment) bool { return m.StageID == n.StageID && m.Role == role }); j >= 0 {
			missing[j].NodeIDs = append(missing[j].NodeIDs, n.ID)
		} else {
			missing = append(missing, MissingAssignment{StageID: n.StageID, StageName: cmp.Or(st.Name, n.StageID), Role: role, NodeIDs: []string{n.ID}})
		}
	}
	if len(missing) == 0 {
		return false
	}
	var names []string
	for _, m := range missing {
		names = append(names, m.StageName)
	}
	dec := Decision{
		ID: newID("dec"), TaskID: t.ID, Kind: stageAssignment, Action: "assign_stages", Missing: missing,
		Reason:  "No agent is set for " + strings.Join(names, ", ") + ". Choose who does it, for this task or also for later ones.",
		Choices: []string{"assign", "cancel"}, Status: "pending", CreatedAt: now,
	}
	t.Decisions = append(t.Decisions, dec)
	if t.holds(dec) {
		t.ReturnStageID, t.StageID = t.StageID, findStageByKind(stages, StageNeedYou, StageNeedYou)
		t.State, t.Reason = TaskNeedsInput, dec.Reason
	} else {
		t.syncBranches(stages, now)
	}
	*events = append(*events, taskEvent(t.Scope, *t, "decision.requested", "system", map[string]any{"decision_id": dec.ID, "kind": dec.Kind, "reason": dec.Reason}, now))
	return true
}

// proofByWorker gives a step that only records proof to the agent of the last
// work step, not to the lead.
func (t *Task) proofByWorker(n *PlanNode, catalog []ChoiceCatalogItem) {
	for i := len(t.Plan.Nodes) - 1; i >= 0; i-- {
		w := t.Plan.Nodes[i]
		if w.Kind != "work" || w.State == NodeSkipped || w.ProfileID == "" {
			continue
		}
		if item, ok := canonicalProfileMatch(catalog, w.ProfileID); ok {
			t.bind(n, item, "It made the result that the proof shows")
			return
		}
	}
}

// answered finds the owner's choice for this stage in an earlier answer, for
// the steps that a later plan adds.
func (t *Task) answered(catalog []ChoiceCatalogItem, st Stage, role string) (item ChoiceCatalogItem, paid, ok bool) {
	for i := len(t.Decisions) - 1; i >= 0; i-- {
		for _, a := range t.Decisions[i].Assignments {
			if a.StageID != st.ID || a.Role != role {
				continue
			}
			if item, ok := canonicalProfileMatch(catalog, a.ChoiceID); ok && item.canTake(st, role) == "" {
				return item, a.Paid, true
			}
		}
	}
	return ChoiceCatalogItem{}, false, false
}

// bindChosen gives a step to the agent that the owner chose for its stage. paid
// means that the owner agreed to an account that costs money.
func (t *Task) bindChosen(n *PlanNode, item ChoiceCatalogItem, paid bool) {
	t.bind(n, item, "Chosen by the owner for this stage")
	if a := item.needsPaid(); paid && a != nil {
		n.AccountRef, n.AccountLabel, n.AccountAuto = a.Ref, a.name(), false
	}
}

// assignStages takes the owner's answer to a stage question. The caller holds
// the lock of the project.
func (s *Service) assignStages(ctx context.Context, t *Task, d *Decision, answers []StageAssignment, actor string, stages []Stage, events *[]Event, now time.Time) error {
	bad := func(code, format string, args ...any) error {
		return codedErr(ErrInvalidInput, code, fmt.Sprintf(format, args...), nil)
	}
	if d.Kind != stageAssignment {
		return bad("invalid_choice", "this decision does not ask for an agent")
	}
	catalog, err := s.ListChoices(ctx, t.Scope, "", "")
	if err != nil {
		return err
	}
	for i, a := range answers {
		known := slices.ContainsFunc(d.Missing, func(m MissingAssignment) bool { return m.StageID == a.StageID && m.Role == a.Role })
		if !known || slices.ContainsFunc(answers[:i], func(o StageAssignment) bool { return o.StageID == a.StageID && o.Role == a.Role }) {
			return bad("unknown_stage", "the question does not ask for a %s in the stage %q, or it is answered twice", a.Role, a.StageID)
		}
	}
	picked := make([]ChoiceCatalogItem, len(d.Missing))
	d.Assignments = nil
	for i, m := range d.Missing {
		j := slices.IndexFunc(answers, func(a StageAssignment) bool { return a.StageID == m.StageID && a.Role == m.Role })
		if j < 0 || strings.TrimSpace(answers[j].ChoiceID) == "" {
			return bad("choice_required", "choose an agent for the stage %s", m.StageName)
		}
		st, _ := stagePolicy(stages, m.StageID, m.Role)
		item, ok := canonicalProfileMatch(catalog, answers[j].ChoiceID)
		if !ok {
			return codedErr(ErrIncompatibleChoice, "unknown_agent", fmt.Sprintf("the agent %q does not exist in this project", answers[j].ChoiceID), nil)
		}
		if why := item.canTake(st, m.Role); why != "" {
			return codedErr(ErrIncompatibleChoice, "incompatible_choice", why, map[string]any{"stage_id": m.StageID, "choice_id": item.ID})
		}
		if !item.Available {
			return codedErr(ErrIncompatibleChoice, "choice_unavailable", item.Name+" cannot work now: "+cmp.Or(item.Reason, "it is unavailable"), map[string]any{"stage_id": m.StageID, "choice_id": item.ID})
		}
		paid := item.needsPaid()
		if paid != nil && !answers[j].Paid {
			return codedErr(ErrInvalidInput, "paid_account", fmt.Sprintf("%s has only the paid account %s, so each call costs money. Confirm that with paid, or choose another agent", item.Name, paid.name()), map[string]any{"stage_id": m.StageID, "choice_id": item.ID})
		}
		picked[i] = item
		d.Assignments = append(d.Assignments, StageAssignment{StageID: m.StageID, Role: m.Role, ChoiceID: item.ID, Persist: answers[j].Persist, Paid: paid != nil})
	}
	if err := s.keepAssignments(ctx, t, d.Assignments, picked, actor, now); err != nil {
		return err
	}
	for i, m := range d.Missing {
		for _, id := range m.NodeIDs {
			if j := findNodeIndex(t.Plan.Nodes, id); j >= 0 && !t.Plan.Nodes[j].State.IsTerminal() {
				n := &t.Plan.Nodes[j]
				t.bindChosen(n, picked[i], d.Assignments[i].Paid)
				n.Reason = ""
			}
		}
		*events = append(*events, taskEvent(t.Scope, *t, "stage.assigned", actor, map[string]any{
			"stage_id": m.StageID, "role": m.Role, "choice_id": picked[i].ID, "persist": d.Assignments[i].Persist, "node_ids": m.NodeIDs}, now))
	}
	for i := range t.Plan.Nodes { // The worker of a review can be known only now.
		n := &t.Plan.Nodes[i]
		if item, ok := canonicalProfileMatch(catalog, n.ProfileID); ok && n.Kind == "review" && n.State == NodePending {
			n.SameAgentReview = t.worksIn(item)
		}
	}
	t.State, t.Reason = TaskQueued, ""
	if t.ReturnStageID != "" && stageExists(stages, t.ReturnStageID) {
		t.StageID = t.ReturnStageID
	} else {
		t.StageID = findStageByKind(stages, StageInProgress, StageInProgress)
	}
	t.ReturnStageID = ""
	return nil
}

// keepAssignments writes the choices that also hold for later tasks into the
// board, as a new version of it.
func (s *Service) keepAssignments(ctx context.Context, t *Task, answers []StageAssignment, picked []ChoiceCatalogItem, actor string, now time.Time) error {
	if !slices.ContainsFunc(answers, func(a StageAssignment) bool { return a.Persist }) {
		return nil
	}
	board, err := s.store.GetBoard(ctx, t.Scope.ProjectID, t.BoardID)
	if err != nil {
		return err
	}
	board.Stages = cloneJSON(board.Stages)
	for i, a := range answers {
		if !a.Persist {
			continue
		}
		j := slices.IndexFunc(board.Stages, func(st Stage) bool { return st.ID == a.StageID })
		if j < 0 {
			return codedErr(ErrInvalidInput, "unknown_stage", fmt.Sprintf("the board has no stage %q, so the choice can only hold for this task", a.StageID), nil)
		}
		st := &board.Stages[j]
		if st.RolePolicies == nil {
			st.RolePolicies = map[string]*RolePolicy{}
		}
		// Choices that are there cannot do this stage, but the owner may repair them.
		rp := &RolePolicy{StageID: a.StageID, Role: a.Role, Mode: StagePolicyLeadChooses}
		if old := st.RolePolicies[a.Role]; old != nil {
			rp.Choices = slices.DeleteFunc(old.Choices, func(ch StageChoice) bool { return ch.ID == picked[i].ID })
		}
		choice := StageChoice{ID: picked[i].ID, ProfileID: picked[i].ProfileID}
		if paid := picked[i].needsPaid(); a.Paid && paid != nil {
			choice.Account = &AccountBinding{Mode: AccountModePinned, DeviceID: paid.DeviceID, Ref: paid.Ref, Label: paid.name()}
		}
		rp.Choices = append(rp.Choices, choice)
		st.RolePolicies[a.Role] = rp
	}
	board.Version++
	board.Revision++
	board.UpdatedAt = now
	version := BoardVersion{
		BoardID: board.ID, ProjectID: board.ProjectID, Version: board.Version, Name: board.Name, Stages: board.Stages,
		EvidenceRequests: board.EvidenceRequests, Actor: actor, CreatedAt: now, DoneWhen: board.DoneWhen,
	}
	return s.store.SaveBoard(ctx, board, version, &Event{
		ID: newID("ev"), ScopeKey: t.Scope.Key(), BoardID: board.ID, Type: "board.updated", Actor: actor, Revision: board.Revision,
		Data: map[string]any{"board_id": board.ID, "version": board.Version, "reason": stageAssignment}, CreatedAt: now,
	})
}

// stepCatalog prepares the catalog for one step of a Project task. A step that
// Lana gave to an agent of its stage goes back to the stage when that agent
// cannot run and another one can. A pin and an agent named for the step stay.
func (s *Service) stepCatalog(t *Task, n *PlanNode, stages []Stage, catalog []ChoiceCatalogItem) []ChoiceCatalogItem {
	if n.DeviceID == deviceAuto {
		n.DeviceAuto, n.DeviceID = true, ""
	}
	if !t.project() || n.leadOnly() {
		return catalog
	}
	role := executionRole(*n)
	st, rp := stagePolicy(stages, n.StageID, role)
	catalog = fitCatalog(catalog, st, role)
	if n.DeviceAuto {
		n.DeviceID = "" // placeStep picks it for every try.
	}
	if n.Pinned || rp == nil || n.ProfileID == "" || rp.Mode == StagePolicyFixed || !slices.ContainsFunc(rp.Choices, func(ch StageChoice) bool { return ch.ID == n.ChoiceID }) {
		return catalog
	}
	if item, ok := canonicalProfileMatch(catalog, n.ProfileID); ok && s.canStart(n, item) {
		return catalog
	}
	if next, _, err := ResolveStageAssignment(rp, catalog, s.LocalDeviceID(), t.Brief+" "+n.Goal, "", "", "", ""); err == nil && next.Available {
		n.release()
	}
	return catalog
}

// canStart tells whether the agent can start this step now, with the account
// of the step or, when Lana chooses it, with another one.
func (s *Service) canStart(n *PlanNode, item ChoiceCatalogItem) bool {
	probe := *n
	if restoreLaunchAccount(&probe, item, s.LocalDeviceID()) != nil {
		return false
	}
	ch := StageChoice{ID: n.ChoiceID, ProfileID: item.ProfileID, ProviderID: n.ProviderID, ModelID: n.ModelID, DeviceID: n.DeviceID}
	if probe.AccountRef != "" {
		ch.Account = &AccountBinding{Mode: AccountModePinned, Ref: probe.AccountRef, Label: probe.AccountLabel, DeviceID: n.DeviceID}
	}
	return resolveOneChoice(ch, item, s.LocalDeviceID(), "", false).Available
}

// explainFallback adds the better choices that could not run to the reason.
func (r *ResolvedAssignment) explainFallback(t *Task, alternatives []AssignmentAlternative) {
	if !t.project() || r.Pinned || !r.Available {
		return
	}
	for _, a := range alternatives {
		if !a.Available && a.Reason != "" {
			r.Reason += "; not " + cmp.Or(a.ProfileID, a.ChoiceID) + ": " + strings.TrimSuffix(a.Reason, ".")
		}
	}
}

// autoParts lists what Lana chose by itself for this try. A value that an
// earlier try chose stays a free choice.
func (t *Task) autoParts(n PlanNode, r ResolvedAssignment) []string {
	if !t.project() {
		return nil
	}
	var before []string
	for _, a := range t.Attempts {
		if a.NodeID == n.ID && a.ProfileID == r.ProfileID {
			before = a.Auto
		}
	}
	var auto []string
	add := func(name string, free bool) {
		if free || slices.Contains(before, name) {
			auto = append(auto, name)
		}
	}
	add("model", r.modelAuto && n.ModelID == "")
	add("effort", r.Effort == "" && n.Effort == "")
	if r.AccountMode == AccountModeAuto {
		auto = append(auto, "account")
	}
	if n.DeviceAuto {
		auto = append(auto, "device")
	}
	return auto
}
