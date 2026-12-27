package orchestration

import (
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
