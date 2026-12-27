package orchestration

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode"
)

// BoardStep is one stage of a board, as the lead passes on what the owner said
// in chat. In a changed board, an empty field keeps what the stage has.
type BoardStep struct {
	Name         string  `json:"name"`
	Profile      string  `json:"profile"`
	Model        string  `json:"model"`
	Effort       string  `json:"effort"`
	Instructions string  `json:"instructions"`
	Approval     *string `json:"approval"` // a question for the owner; "" removes it
}

// SetBoardStages creates a board with these stages, or gives them to boardID.
// Todo, Review, Need You and Done are always there. A new board becomes the one
// for new tasks. A task that already runs stays on the stages it started with.
func (s *Service) SetBoardStages(ctx context.Context, projectID, actor, commandID, boardID, name string, steps []BoardStep) (Board, error) {
	catalog, err := s.ListChoices(ctx, Scope{Kind: ScopeProject, ProjectID: projectID}, "", "")
	if err != nil {
		return Board{}, err
	}
	old := DefaultBoardStages()
	if boardID != "" {
		board, err := s.GetBoard(ctx, projectID, boardID)
		if err != nil {
			return Board{}, err
		}
		old = board.Stages
	}
	if name = strings.TrimSpace(name); name == "" && boardID == "" {
		name = "Project board"
	}
	stages, err := stagesFromChat(old, boardID == "", steps, catalog)
	if err != nil {
		return Board{}, err
	}
	if boardID != "" {
		return s.ApplyBoardEdit(ctx, projectID, boardID, actor, BoardEditRequest{CommandID: commandID, Name: name, Stages: stages, MigrationScope: MigrationFuture})
	}
	return s.CreateBoard(ctx, projectID, actor, CreateBoardRequest{CommandID: commandID, Name: name, Stages: stages, IsDefault: true})
}

func stagesFromChat(old []Stage, created bool, steps []BoardStep, catalog []ChoiceCatalogItem) ([]Stage, error) {
	invalid := func(format string, args ...any) error {
		return codedErr(ErrInvalidInput, "invalid_board", fmt.Sprintf(format, args...), nil)
	}
	fixed := func(kind string) []Stage {
		other := func(st Stage) bool { return st.Kind != kind }
		if own := slices.DeleteFunc(cloneJSON(old), other); len(own) > 0 {
			return own
		}
		return slices.DeleteFunc(DefaultBoardStages(), other)
	}
	var middle []Stage
	var work []string
	for _, step := range steps {
		step.Name = strings.TrimSpace(step.Name)
		id := stageSlug(step.Name)
		if id == "" {
			return nil, invalid("every stage needs a name")
		}
		if slices.Contains([]string{StageTodo, "to_do", StageNeedYou, "needs_you", StageDone}, id) {
			continue // Lana adds these itself.
		}
		review := strings.Contains(id, "review")
		i := slices.IndexFunc(old, func(st Stage) bool { return st.ID == id || strings.EqualFold(st.Name, step.Name) })
		st := Stage{ID: id, Kind: "custom"}
		switch {
		case i >= 0 && (!created || old[i].Kind != StageInProgress):
			st = cloneJSON(old[i])
			review = review || st.Kind == StageReview
		case review:
			st = fixed(StageReview)[0]
			st.ID, st.RolePolicies, st.Instructions = id, nil, ""
		}
		st.Name = step.Name
		role := RoleWorker
		if review {
			role = RoleReviewer
		} else {
			work = append(work, st.Name)
		}
		if err := st.useAgent(step, role, catalog); err != nil {
			return nil, err
		}
		if text := strings.TrimSpace(step.Instructions); text != "" {
			st.Instructions = text
		}
		if step.Approval != nil && !review {
			st.Gates = slices.DeleteFunc(st.Gates, func(g StageGate) bool { return g.Kind == "human_approval" })
			if ask := strings.TrimSpace(*step.Approval); ask != "" {
				st.Gates = append(st.Gates, StageGate{ID: "owner_approval", Kind: "human_approval", Name: capRunes(ask, 300), Required: true})
			}
		}
		middle = append(middle, st)
	}
	if len(work) == 0 {
		return nil, invalid("name at least one stage in which work is done, such as Design or Coding")
	}
	isWork := func(st Stage) bool {
		return st.Kind != StageReview && !strings.Contains(strings.ToLower(st.Name), "review")
	}
	last := -1
	for i := range middle {
		if !isWork(middle[i]) {
			continue
		}
		last = i
		if middle[i].Instructions == "" && len(work) > 1 {
			middle[i].Instructions = fmt.Sprintf("Do only the %s part of the task. The stages that work on it, in order: %s.", middle[i].Name, strings.Join(work, ", "))
		}
	}
	if !slices.ContainsFunc(middle, func(st Stage) bool { return st.Kind == StageInProgress }) {
		middle[last].Kind = StageInProgress
	}
	if !slices.ContainsFunc(middle, func(st Stage) bool { return !isWork(st) }) {
		middle = append(middle, fixed(StageReview)...)
	}
	return slices.Concat(fixed(StageTodo), middle, fixed(StageNeedYou), fixed(StageDone)), nil
}

// useAgent makes the stage always use the agent, model and effort of the step.
func (st *Stage) useAgent(step BoardStep, role string, catalog []ChoiceCatalogItem) error {
	profile, model, effort := strings.TrimSpace(step.Profile), strings.TrimSpace(step.Model), strings.ToLower(strings.TrimSpace(step.Effort))
	if profile == "" && model == "" && effort == "" {
		return nil
	}
	var choice StageChoice
	if rp := st.RolePolicies[role]; rp != nil && len(rp.Choices) > 0 {
		choice = rp.Choices[max(0, slices.IndexFunc(rp.Choices, func(c StageChoice) bool { return c.ID == rp.FixedChoiceID }))]
	}
	if profile == "" && choice.ProfileID == "" {
		return codedErr(ErrInvalidInput, "invalid_board", fmt.Sprintf("stage %q names a model or effort, so name its agent in profile too", st.Name), nil)
	}
	item, ok := canonicalProfileMatch(catalog, cmp.Or(profile, choice.ProfileID))
	if !ok {
		item, ok = canonicalProfileMatch(catalog, strings.ReplaceAll(strings.ToLower(profile), " ", "-"))
	}
	if !ok || !item.Capabilities.SupportsRole(role) || role == RoleWorker && item.CannotWork != "" {
		var ids []string
		for _, c := range catalog {
			if c.Available && c.Capabilities.SupportsRole(role) && (role != RoleWorker || c.CannotWork == "") {
				ids = append(ids, c.ID)
			}
		}
		return codedErr(ErrIncompatibleChoice, "unknown_agent", fmt.Sprintf("stage %q cannot use the agent %q. Use one of: %s", st.Name, cmp.Or(profile, choice.ProfileID), strings.Join(ids, ", ")), nil)
	}
	if item.ProfileID != choice.ProfileID {
		choice = StageChoice{ID: item.ID, ProfileID: item.ProfileID}
	}
	if model != "" {
		info, ok := choiceModel(item, "", model)
		if !ok {
			return codedErr(ErrIncompatibleChoice, "incompatible_model", fmt.Sprintf("stage %q: %s has no model %q%s", st.Name, item.Name, model, planModels(item)), nil)
		}
		if info.ID != choice.ModelID {
			choice.Effort = ""
		}
		choice.ModelID, choice.ProviderID = info.ID, info.ProviderID
	}
	if effort != "" {
		if err := validateChoiceEffort(item, choice.ProviderID, choice.ModelID, effort); err != nil {
			return err
		}
		choice.Effort = effort
	}
	if st.RolePolicies == nil {
		st.RolePolicies = map[string]*RolePolicy{}
	}
	st.RolePolicies[role] = &RolePolicy{Role: role, Mode: StagePolicyFixed, FixedChoiceID: choice.ID, Choices: []StageChoice{choice}}
	return nil
}

func stageSlug(name string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(name), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }), "_")
}
