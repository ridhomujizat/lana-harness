package orchestration

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// checkPlanSteps refuses a plan from outside with a step that could never run,
// or that names files outside the workspace. Steps that old already has pass.
func (s *Service) checkPlanSteps(ctx context.Context, scope Scope, plan Plan, old *Plan, stages []Stage) error {
	var catalog []ChoiceCatalogItem
	if s.catalog != nil {
		catalog, _ = s.ListChoices(ctx, scope, "", "")
	}
	for _, n := range plan.Nodes {
		if old != nil {
			if i := findNodeIndex(old.Nodes, n.ID); i >= 0 && sameStepRules(old.Nodes[i], n) {
				continue
			}
		}
		bad := func(format string, args ...any) error {
			return codedErr(ErrInvalidGraph, "invalid_step", fmt.Sprintf("Step %q ", n.ID)+fmt.Sprintf(format, args...), map[string]any{"node_id": n.ID})
		}
		if !slices.Contains([]string{"", "work", "check", "review", "decision", planNodeKind, answerNodeKind}, n.Kind) {
			return bad("has the unknown kind %q.", n.Kind)
		}
		if !slices.Contains([]string{"", RoleWorker, RoleReviewer, RoleCoordinator}, n.Role) {
			return bad("has the unknown role %q.", n.Role)
		}
		if n.StageID != "" && len(stages) > 0 && !slices.ContainsFunc(stages, func(st Stage) bool { return st.ID == n.StageID }) {
			return bad("is in the stage %q, which the board does not have.", n.StageID)
		}
		if _, known := canonicalProfileMatch(catalog, n.ProfileID); n.ProfileID != "" && len(catalog) > 0 && !known {
			return bad("needs the agent %q, which is not available here.", n.ProfileID)
		}
		for _, p := range slices.Concat(n.ScopePaths, n.WritePaths) {
			if !filepath.IsLocal(filepath.FromSlash(p)) {
				return bad("may only name files inside the project, not %q.", p)
			}
		}
	}
	return nil
}

// paidPick is an agent or a model that costs money for each call and that the
// owner did not choose.
type paidPick struct {
	node  int
	agent bool // the agent itself, not only its model
	name  string
}

// paidPicks lists what a plan of an agent changes in the task and only the owner
// may choose. The owner's choices are the agents of a stage, their provider and
// the answers about a stage.
func (s *Service) paidPicks(ctx context.Context, stages []Stage, task Task, plan Plan) ([]paidPick, error) {
	if !task.project() {
		return nil, nil
	}
	var catalog []ChoiceCatalogItem
	var picks []paidPick
	for i, n := range plan.Nodes {
		was := findPlanNodeByID(task.Plan, n.ID)
		sameAgent := n.ProfileID == was.ProfileID && n.ChoiceID == was.ChoiceID && n.Assignee == was.Assignee
		if n.unassigned() && n.ProviderID+n.ModelID == "" || sameAgent && n.ProviderID == was.ProviderID && n.ModelID == was.ModelID {
			continue
		}
		if catalog == nil {
			var err error
			if catalog, err = s.ListChoices(ctx, task.Scope, "", ""); err != nil {
				return nil, err
			}
		}
		item, ok := canonicalProfileMatch(catalog, cmp.Or(n.ProfileID, n.ChoiceID, n.Assignee))
		provider := item.DefaultProvider
		role := executionRole(n)
		st, rp := stagePolicy(stages, n.StageID, role)
		said, _, chosen := task.answered(catalog, st, role)
		chosen = chosen && said.ID == item.ID
		if rp != nil {
			for _, ch := range rp.Choices {
				if ch.ID == n.ChoiceID || ok && (ch.ProfileID == item.ProfileID || ch.ProfileID == item.ID) {
					chosen, provider = true, cmp.Or(ch.ProviderID, provider)
					break
				}
			}
		}
		if item.Paid && !chosen && !sameAgent {
			picks = append(picks, paidPick{node: i, agent: true, name: item.Name})
			continue
		}
		if item.Kind != "native_agent" || n.ProviderID+n.ModelID == "" {
			continue
		}
		m, listed := choiceModel(item, n.ProviderID, n.ModelID)
		uses := cmp.Or(n.ProviderID, m.ProviderID)
		if uses != "" && uses != provider && (m.Paid || !listed && item.providerCosts(uses, true)) {
			picks = append(picks, paidPick{node: i, name: strings.Trim(uses+"/"+n.ModelID, "/")})
		}
	}
	return picks, nil
}

// refusePaid tells an agent that its plan needs the owner for a paid choice.
func (s *Service) refusePaid(ctx context.Context, stages []Stage, task Task, plan Plan) error {
	picks, err := s.paidPicks(ctx, stages, task, plan)
	if err != nil || len(picks) == 0 {
		return err
	}
	p, what := picks[0], "model"
	if p.agent {
		what = "agent"
	}
	n := plan.Nodes[p.node]
	return codedErr(ErrForbidden, "paid_model", fmt.Sprintf("the %s %q of step %q costs money for each call, so only the owner can choose it; leave it out", what, p.name, n.Title), map[string]any{"node_id": n.ID})
}

// leavePaidOut takes the paid choices out of a plan that the lead made by
// itself. The stage, or the owner's answer to a question, decides instead.
func (s *Service) leavePaidOut(ctx context.Context, stages []Stage, task Task, plan *Plan) error {
	picks, err := s.paidPicks(ctx, stages, task, *plan)
	for _, p := range picks {
		n := &plan.Nodes[p.node]
		if p.agent {
			n.release()
			n.Assignee, n.Pinned = "", false
		} else {
			n.ProviderID, n.ModelID, n.Effort = "", "", ""
		}
	}
	return err
}

// refusePaidAgent is refusePaid for an agent that somebody else than the owner
// names for one step.
func (s *Service) refusePaidAgent(ctx context.Context, stages []Stage, task Task, nodeID, choice string) error {
	next := cloneJSON(task.Plan)
	i := findNodeIndex(next.Nodes, nodeID)
	if i < 0 || choice == "" {
		return nil
	}
	next.Nodes[i].reassign(choice, stages)
	return s.refusePaid(ctx, stages, task, next)
}

// sameStepRules tells whether two versions of a step agree in all that
// checkPlanSteps looks at.
func sameStepRules(a, b PlanNode) bool {
	return a.Kind == b.Kind && a.Role == b.Role && a.StageID == b.StageID && a.ProfileID == b.ProfileID &&
		slices.Equal(a.ScopePaths, b.ScopePaths) && slices.Equal(a.WritePaths, b.WritePaths)
}

// checkSettingsAgents refuses agents that no task could use.
func (s *Service) checkSettingsAgents(ctx context.Context, scope Scope, patch SettingsPatch, cur ScopeSettings) error {
	if patch.Profiles != nil {
		seen := map[string]bool{}
		for _, p := range cur.Profiles {
			bad := func(reason string) error {
				return codedErr(ErrInvalidInput, "invalid_profile", fmt.Sprintf("Agent %q %s", p.ID, reason), nil)
			}
			if p.ID != "" && (!safeComponent(p.ID) || seen[p.ID]) {
				return bad("needs an ID of its own without slashes.")
			}
			seen[p.ID] = true
			if _, known := s.adapters.Get(p.Executor); !known && len(s.adapters.List()) > 0 {
				return bad(fmt.Sprintf("uses the unknown tool %q.", p.Executor))
			}
		}
	}
	if s.catalog == nil {
		return nil
	}
	catalog, _ := s.ListChoices(ctx, scope, "", "")
	if len(catalog) == 0 {
		return nil
	}
	for code, name := range map[string]*string{"invalid_coordinator": patch.Coordinator, "invalid_reviewer": patch.Reviewer} {
		if name == nil {
			continue
		}
		ref := strings.TrimSpace(*name)
		_, known := canonicalProfileMatch(catalog, ref)
		known = known || ref == "lana" || ref == "claude-code" || slices.ContainsFunc(cur.Profiles, func(p Profile) bool { return p.ID == ref })
		if !known {
			return codedErr(ErrInvalidInput, code, fmt.Sprintf("There is no agent %q here.", ref), nil)
		}
	}
	return nil
}
