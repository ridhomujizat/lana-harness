package orchestration

import (
	"fmt"
	"slices"
	"strings"
)

// The lead of a Project places its steps on the work stages of the board. Who
// works in a stage is the owner's choice, so the lead names an agent only where
// the board leaves that open.

// worksOn reports whether agents make something in this stage.
func (st Stage) worksOn() bool {
	switch st.Kind {
	case StageTodo, StageNeedYou, StageDone, StageReview:
		return false
	}
	return !strings.Contains(strings.ToLower(st.Name), "review")
}

func workStages(stages []Stage) []Stage {
	return slices.DeleteFunc(slices.Clone(stages), func(st Stage) bool { return !st.worksOn() })
}

func (st Stage) needed() bool {
	return slices.ContainsFunc(st.Gates, func(g StageGate) bool { return g.Required })
}

func (p Plan) skipsStage(id string) bool {
	return slices.ContainsFunc(p.Nodes, func(n PlanNode) bool { return n.StageID == id && n.State == NodeSkipped })
}

// stageInstructions tells the lead which stages it can use. One stage needs no
// words.
func stageInstructions(plan Plan, stages []Stage, catalog []ChoiceCatalogItem) string {
	var lines []string
	for _, st := range workStages(stages) {
		if plan.skipsStage(st.ID) {
			continue
		}
		who := "the owner chooses the agent"
		if _, rp := stagePolicy(stages, st.ID, RoleWorker); rp != nil {
			var ids []string
			for _, c := range rp.Choices {
				if item, ok := canonicalProfileMatch(catalog, c.ProfileID); ok && !slices.Contains(ids, item.ID) {
					ids = append(ids, item.ID)
				}
			}
			who = "workers: " + strings.Join(ids, ", ")
		}
		line := fmt.Sprintf("* %s: %s (%s)", st.ID, st.Name, who)
		if st.needed() {
			line += ", needed"
		}
		lines = append(lines, line)
	}
	if len(lines) < 2 {
		return ""
	}
	return "\n\nThe board has these stages. Give each step the \"stage\" where its work belongs, with the id before the colon, and a profile of that stage. Leave out a stage that this request does not need, but never a needed one.\n" + strings.Join(lines, "\n")
}

// placeSteps checks the stages of a draft and takes out the agents that the lead
// may not choose. Such a step gets its agent from the stage, or the owner is
// asked. The lead never names itself as a worker.
func (t *Task) placeSteps(d *planDraft, stages []Stage, whole bool) error {
	several := len(workStages(stages)) > 1
	used := map[string]bool{}
	at := make([]Stage, len(d.Steps))
	for i := range d.Steps {
		st := &d.Steps[i]
		id := findStageByKind(stages, StageInProgress, StageInProgress)
		for _, s := range workStages(stages) {
			if name := strings.TrimSpace(st.Stage); strings.EqualFold(s.ID, name) || strings.EqualFold(s.Name, name) {
				id = s.ID
			}
		}
		used[id] = true
		at[i], _ = stagePolicy(stages, id, RoleWorker)
		_, rp := stagePolicy(stages, id, RoleWorker)
		open := rp == nil && several && strings.TrimSpace(st.Stage) != ""
		other := rp != nil && !slices.ContainsFunc(rp.Choices, func(c StageChoice) bool {
			return sameAgentIdentity(c.ProfileID, st.Profile) || sameAgentIdentity(c.ID, st.Profile)
		})
		if open || other || rp == nil && sameAgentIdentity(st.Profile, t.Coordinator) {
			st.Profile, st.Agent, st.Model, st.Effort = "", "", "", ""
		}
	}
	if !several {
		return nil
	}
	// What a stage must pass comes before the work of the stages after it.
	for i := range d.Steps {
		st := &d.Steps[i]
		before := func(s Stage, id string) {
			if s.needed() && s.Order < at[i].Order && !slices.Contains(st.DependsOn, id) {
				st.DependsOn = append(st.DependsOn, id)
			}
		}
		for j, o := range d.Steps {
			before(at[j], o.ID)
		}
		for _, n := range t.Plan.Nodes {
			if n.Kind == "work" && !whole && n.State != NodeSkipped {
				s, _ := stagePolicy(stages, n.StageID, RoleWorker)
				before(s, n.ID)
			}
		}
	}
	// The last steps of a stage carry its gates, as the one step of a stage does
	// in the default plan.
	for i := range d.Steps {
		st := &d.Steps[i]
		more := false
		for j, o := range d.Steps {
			needs := slices.Contains(o.DependsOn, st.ID) || slices.ContainsFunc(o.Inputs, func(in StepInput) bool { return in.Step == st.ID })
			more = more || needs && at[j].ID == at[i].ID
		}
		if more {
			continue
		}
		for _, g := range at[i].Gates {
			if g.Required && g.Kind == "human_approval" {
				st.Approval = "" // One question for one step.
			}
			st.Checks = append(st.Checks, g)
		}
	}
	if !whole {
		return nil
	}
	for _, st := range workStages(stages) {
		if st.needed() && !used[st.ID] && !t.Plan.skipsStage(st.ID) {
			return fmt.Errorf("the stage %s is needed, but no step is in it", st.ID)
		}
	}
	return nil
}
