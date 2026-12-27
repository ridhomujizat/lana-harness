package orchestration

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// CreateBoardRequest creates a project board from default, blank, template,
// duplicated existing board or custom stages (REQ-OR-01, REQ-OR-03, REQ-OR-20).
type CreateBoardRequest struct {
	EvidenceRequests []EvidenceRequest `json:"evidence_requests,omitempty"`
	CommandID        string            `json:"command_id,omitempty"`
	Name             string            `json:"name"`
	Mode             string            `json:"mode,omitempty"` // "default" | "blank" | "template" | "duplicate" | "draft"
	SourceBoardID    string            `json:"source_board_id,omitempty"`
	Template         *BoardTemplate    `json:"template,omitempty"`
	Stages           []Stage           `json:"stages,omitempty"`
	IsDefault        bool              `json:"is_default,omitempty"`
	Description      string            `json:"description,omitempty"`
	DoneWhen         []DoneWhenItem    `json:"done_when,omitempty"`
}

// BoardEditRequest is the proposed edit for preview/apply (REQ-OR-06, AC-OR-14).
type BoardEditRequest struct {
	EvidenceRequests []EvidenceRequest `json:"evidence_requests,omitempty"`
	DoneWhen         []DoneWhenItem    `json:"done_when,omitempty"`
	CommandID        string            `json:"command_id,omitempty"`
	ExpectedRevision int               `json:"expected_revision"`
	Name             string            `json:"name,omitempty"`
	Stages           []Stage           `json:"stages"`
	PreviewID        string            `json:"preview_id,omitempty"`
	MigrationScope   string            `json:"migration_scope,omitempty"` // "future" | "active" | "selected"
	SelectedTaskIDs  []string          `json:"selected_task_ids,omitempty"`
	StageMappings    map[string]string `json:"stage_mappings,omitempty"` // removedStageID -> replacementStageID
	Activate         *bool             `json:"activate,omitempty"`
}

// ImportBoardRequest imports a sanitized BoardTemplate into a project.
type ImportBoardRequest struct {
	CommandID string        `json:"command_id,omitempty"`
	Template  BoardTemplate `json:"template"`
	Enable    bool          `json:"enable,omitempty"`
}

// ImportBoardResult returns the imported board and any unresolved local bindings.
type ImportBoardResult struct {
	Board           Board    `json:"board"`
	UnresolvedTools []string `json:"unresolved_tools"`
	Active          bool     `json:"active"`
}

// ListBoards returns all boards in a project, auto-initializing the default
// board on first use (REQ-OR-01).
func (s *Service) ListBoards(ctx context.Context, projectID string) ([]Board, error) {
	scope := Scope{Kind: ScopeProject, ProjectID: projectID}
	if err := s.verifyScope(ctx, scope); err != nil {
		return nil, err
	}
	boards, err := s.store.ListBoards(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if len(boards) == 0 {
		def, err := s.EnsureDefaultBoard(ctx, projectID)
		if err != nil {
			return nil, err
		}
		boards = []Board{def}
	}
	return boards, nil
}

// EnsureDefaultBoard guarantees exactly one default board exists for projectID
// with the exact REQ-OR-01 columns: Todo -> In Progress -> Review -> Need You -> Done.
func (s *Service) EnsureDefaultBoard(ctx context.Context, projectID string) (Board, error) {
	scope := Scope{Kind: ScopeProject, ProjectID: projectID}
	if err := s.verifyScope(ctx, scope); err != nil {
		return Board{}, err
	}
	mu := s.scopeMutex(scope.Key())
	mu.Lock()
	defer mu.Unlock()

	boards, err := s.store.ListBoards(ctx, projectID)
	if err != nil {
		return Board{}, err
	}
	for _, b := range boards {
		if b.IsDefault {
			return b, nil
		}
	}
	if len(boards) > 0 {
		return boards[0], nil
	}
	now := s.now().UTC()
	stages := DefaultBoardStages()
	board := Board{
		ID:        newID("brd"),
		ProjectID: projectID,
		Name:      "Default",
		IsDefault: true,
		Revision:  1,
		Version:   1,
		Stages:    stages,
		CreatedAt: now,
		UpdatedAt: now,
	}
	ver := BoardVersion{
		BoardID:   board.ID,
		ProjectID: projectID,
		Version:   1,
		Name:      board.Name,
		Stages:    stages,
		Actor:     "system",
		CreatedAt: now,
	}
	ev := &Event{
		ID:        newID("ev"),
		ScopeKey:  scope.Key(),
		BoardID:   board.ID,
		Type:      "board.created",
		Actor:     "system",
		Revision:  1,
		Data:      map[string]any{"board_id": board.ID, "name": board.Name, "is_default": true},
		CreatedAt: now,
	}
	if err := s.store.SaveBoard(ctx, board, ver, ev); err != nil {
		return Board{}, err
	}
	return board, nil
}

// GetBoard returns a single project board.
func (s *Service) GetBoard(ctx context.Context, projectID, boardID string) (Board, error) {
	scope := Scope{Kind: ScopeProject, ProjectID: projectID}
	if err := s.verifyScope(ctx, scope); err != nil {
		return Board{}, err
	}
	return s.store.GetBoard(ctx, projectID, boardID)
}

// GetBoardVersion returns a pinned historical snapshot of a board (REQ-OR-06).
func (s *Service) GetBoardVersion(ctx context.Context, projectID, boardID string, version int) (BoardVersion, error) {
	scope := Scope{Kind: ScopeProject, ProjectID: projectID}
	if err := s.verifyScope(ctx, scope); err != nil {
		return BoardVersion{}, err
	}
	return s.store.GetBoardVersion(ctx, projectID, boardID, version)
}

// CreateBoard creates a new board in projectID (blank, template, duplicate,
// chat description, or default).
func (s *Service) CreateBoard(ctx context.Context, projectID, actor string, req CreateBoardRequest) (Board, error) {
	scope := Scope{Kind: ScopeProject, ProjectID: projectID}
	if err := s.verifyScope(ctx, scope); err != nil {
		return Board{}, err
	}
	if actor == "" {
		actor = "owner"
	}

	// Ensure default board exists first so projects always have one default.
	existing, err := s.store.ListBoards(ctx, projectID)
	if err != nil {
		return Board{}, err
	}

	mu := s.scopeMutex(scope.Key())
	mu.Lock()
	defer mu.Unlock()

	payloadHash := hashPayload(req)
	if req.CommandID != "" {
		if rec, found, err := s.store.GetCommand(ctx, scope.Key(), req.CommandID); err != nil {
			return Board{}, err
		} else if found {
			if rec.Actor != actor {
				return Board{}, codedErr(ErrForbidden, "forbidden", "command_id belongs to another actor", nil)
			}
			if rec.PayloadHash != payloadHash {
				return Board{}, codedErr(ErrCommandConflict, "command_conflict", "command_id already used with different payload", nil)
			}
			var saved Board
			if json.Unmarshal(rec.Response, &saved) == nil {
				return saved, nil
			}
		}
	}

	name := strings.TrimSpace(req.Name)
	var stages []Stage
	inactive := false

	switch {
	case req.SourceBoardID != "" || req.Mode == "duplicate":
		src, err := s.store.GetBoard(ctx, projectID, req.SourceBoardID)
		if err != nil {
			return Board{}, err
		}
		if name == "" {
			name = src.Name + " Copy"
		}
		stages = cloneJSON(src.Stages)
		if req.DoneWhen == nil {
			req.DoneWhen = src.DoneWhen
		}
		if req.EvidenceRequests == nil {
			req.EvidenceRequests = cloneJSON(src.EvidenceRequests)
		}
	case req.Template != nil || req.Mode == "template":
		if req.Template == nil {
			return Board{}, codedErr(ErrInvalidInput, "invalid_request", "template is required for template mode", nil)
		}
		if name == "" {
			name = req.Template.Name
		}
		stages = cloneJSON(req.Template.Stages)
	case req.Mode == "blank":
		if len(req.Stages) > 0 {
			stages = cloneJSON(req.Stages)
		} else {
			stages = []Stage{
				{ID: StageTodo, Name: "Todo", Kind: StageTodo, Order: 0},
				{ID: StageDone, Name: "Done", Kind: StageDone, Order: 1},
			}
		}
	case len(req.Stages) > 0:
		stages = cloneJSON(req.Stages)
	case strings.Contains(strings.ToLower(req.Description), "ugc"):
		stages = defaultUGCStages()
	default:
		stages = DefaultBoardStages()
	}

	if name == "" {
		return Board{}, codedErr(ErrInvalidInput, "invalid_request", "board name is required", nil)
	}
	catalog, _ := s.ListChoices(ctx, scope, "", "")
	if err := validateDefaults(req.DoneWhen, stages); err != nil {
		return Board{}, err
	}
	if err := s.validateBoardStages(stages, catalog); err != nil {
		return Board{}, err
	}
	for i := range stages {
		stages[i].Order = i
	}

	now := s.now().UTC()
	if err := validateEvidenceRequests(req.EvidenceRequests); err != nil {
		return Board{}, err
	}
	isDefault := req.IsDefault || len(existing) == 0
	board := Board{
		ID:               newID("brd"),
		ProjectID:        projectID,
		Name:             name,
		IsDefault:        isDefault,
		EvidenceRequests: req.EvidenceRequests,
		DoneWhen:         req.DoneWhen,
		Revision:         1,
		Version:          1,
		Stages:           stages,
		Inactive:         inactive,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	ver := BoardVersion{
		BoardID:          board.ID,
		ProjectID:        projectID,
		Version:          1,
		Name:             board.Name,
		Stages:           stages,
		EvidenceRequests: req.EvidenceRequests,
		DoneWhen:         req.DoneWhen,
		Actor:            actor,
		CreatedAt:        now,
	}
	ev := &Event{
		ID:        newID("ev"),
		ScopeKey:  scope.Key(),
		BoardID:   board.ID,
		Type:      "board.created",
		Actor:     actor,
		Revision:  1,
		Data:      map[string]any{"board_id": board.ID, "name": board.Name, "version": 1},
		CreatedAt: now,
	}
	if err := s.store.SaveBoard(ctx, board, ver, ev); err != nil {
		return Board{}, err
	}
	if req.CommandID != "" {
		raw, _ := json.Marshal(board)
		_ = s.store.SaveCommand(ctx, CommandRecord{
			ScopeKey:    scope.Key(),
			CommandID:   req.CommandID,
			Actor:       actor,
			PayloadHash: payloadHash,
			StatusCode:  201,
			Response:    raw,
			CreatedAt:   now,
		})
	}
	return board, nil
}

// PreviewBoardEdit computes read-only impact of changing a live board:
// affected cards, removed stages, running steps, new permissions and bound
// revisions so ApplyBoardEdit rejects drift (REQ-OR-06, AC-OR-14).
func (s *Service) PreviewBoardEdit(ctx context.Context, projectID, boardID, actor string, req BoardEditRequest) (Preview, error) {
	scope := Scope{Kind: ScopeProject, ProjectID: projectID}
	if err := s.verifyScope(ctx, scope); err != nil {
		return Preview{}, err
	}
	if actor == "" {
		actor = "owner"
	}
	board, err := s.store.GetBoard(ctx, projectID, boardID)
	if err != nil {
		return Preview{}, err
	}
	if req.ExpectedRevision > 0 && board.Revision != req.ExpectedRevision {
		return Preview{}, codedErr(ErrStaleRevision, "stale_revision", fmt.Sprintf("board revision %d does not match expected %d", board.Revision, req.ExpectedRevision), map[string]any{"current_revision": board.Revision})
	}
	catalog, _ := s.ListChoices(ctx, scope, "", "")
	if err := validateDefaults(req.DoneWhen, req.Stages); err != nil {
		return Preview{}, err
	}
	if err := s.validateBoardStages(req.Stages, catalog); err != nil {
		return Preview{}, err
	}

	newStageIDs := map[string]bool{}
	for _, st := range req.Stages {
		newStageIDs[st.ID] = true
	}
	var removedStages []string
	for _, oldSt := range board.Stages {
		if !newStageIDs[oldSt.ID] {
			removedStages = append(removedStages, oldSt.ID)
		}
	}

	// Detect any new tools/permissions introduced by the edit.
	oldTools := map[string]bool{}
	for _, st := range board.Stages {
		for _, t := range st.Tools {
			oldTools[t] = true
		}
	}
	var newPerms []string
	for _, st := range req.Stages {
		for _, t := range st.Tools {
			if !oldTools[t] && !slices.Contains(newPerms, t) {
				newPerms = append(newPerms, t)
			}
		}
	}

	tasks, _, err := s.store.ListTasks(ctx, scope.Key())
	if err != nil {
		return Preview{}, err
	}
	revisions := map[string]int{"board:" + board.ID: board.Revision}
	affected := make([]string, 0)
	var warnings []string
	for _, t := range tasks {
		if t.BoardID != boardID || !t.State.IsActive() {
			continue
		}
		affected = append(affected, t.ID)
		revisions["task:"+t.ID] = t.Revision
		if slices.Contains(removedStages, t.StageID) {
			warnings = append(warnings, fmt.Sprintf("task %s (%s) is currently in removed stage %s and requires a replacement mapping", t.ID, t.Title, t.StageID))
		}
		if t.State == TaskRunning {
			warnings = append(warnings, fmt.Sprintf("task %s (%s) has an active running step that will remain on its current plan until safe stop", t.ID, t.Title))
		}
	}

	now := s.now().UTC()
	preview := Preview{
		ID:       newID("prev"),
		ScopeKey: scope.Key(),
		Kind:     "board_edit",
		TargetID: boardID,
		Actor:    actor,
		PayloadHash: hashPayload(struct {
			Name             string
			Stages           []Stage
			EvidenceRequests []EvidenceRequest
			DoneWhen         []DoneWhenItem
		}{Name: req.Name, Stages: req.Stages, EvidenceRequests: req.EvidenceRequests, DoneWhen: req.DoneWhen}),
		Revisions:     revisions,
		AffectedTasks: affected,
		RemovedStages: removedStages,
		NewPerms:      newPerms,
		Warnings:      warnings,
		Summary:       fmt.Sprintf("%d active task(s) affected, %d stage(s) removed", len(affected), len(removedStages)),
		Details: map[string]any{
			"migration_options": []string{MigrationFuture, MigrationActive, MigrationSelected},
		},
		ExpiresAt: now.Add(15 * time.Minute),
		CreatedAt: now,
	}
	if err := s.store.SavePreview(ctx, preview); err != nil {
		return Preview{}, err
	}
	return preview, nil
}

// ApplyBoardEdit applies a validated board edit with version snapshot, drift
// check against preview_id, and explicit task migration policy (future, active
// or selected) with required stage mappings for removed active stages
// (REQ-OR-06, AC-OR-14).
func (s *Service) ApplyBoardEdit(ctx context.Context, projectID, boardID, actor string, req BoardEditRequest) (Board, error) {
	scope := Scope{Kind: ScopeProject, ProjectID: projectID}
	if err := s.verifyScope(ctx, scope); err != nil {
		return Board{}, err
	}
	if actor == "" {
		actor = "owner"
	}
	mu := s.scopeMutex(scope.Key())
	mu.Lock()
	defer mu.Unlock()

	payloadHash := hashPayload(req)
	if req.CommandID != "" {
		if rec, found, err := s.store.GetCommand(ctx, scope.Key(), req.CommandID); err != nil {
			return Board{}, err
		} else if found {
			if rec.Actor != actor {
				return Board{}, codedErr(ErrForbidden, "forbidden", "command_id belongs to another actor", nil)
			}
			if rec.PayloadHash != payloadHash {
				return Board{}, codedErr(ErrCommandConflict, "command_conflict", "command_id already used with different payload", nil)
			}
			var saved Board
			if json.Unmarshal(rec.Response, &saved) == nil {
				return saved, nil
			}
		}
	}

	board, err := s.store.GetBoard(ctx, projectID, boardID)
	if err != nil {
		return Board{}, err
	}
	if req.ExpectedRevision > 0 && board.Revision != req.ExpectedRevision {
		return Board{}, codedErr(ErrStaleRevision, "stale_revision", fmt.Sprintf("board revision %d does not match expected %d", board.Revision, req.ExpectedRevision), map[string]any{"current_revision": board.Revision})
	}
	catalog, _ := s.ListChoices(ctx, scope, "", "")
	if err := validateDefaults(req.DoneWhen, req.Stages); err != nil {
		return Board{}, err
	}
	if err := s.validateBoardStages(req.Stages, catalog); err != nil {
		return Board{}, err
	}

	tasks, _, err := s.store.ListTasks(ctx, scope.Key())
	if err != nil {
		return Board{}, err
	}

	// Validate preview binding and detect any drift (REQ-OR-06, AC-OR-14).
	if req.PreviewID != "" {
		prev, err := s.store.GetPreview(ctx, scope.Key(), req.PreviewID)
		if err != nil {
			return Board{}, codedErr(ErrStalePreview, "stale_preview", "preview not found or expired", nil)
		}
		if prev.Actor != actor || prev.TargetID != boardID || prev.Kind != "board_edit" {
			return Board{}, codedErr(ErrStalePreview, "stale_preview", "preview does not match actor or board", nil)
		}
		if s.now().UTC().After(prev.ExpiresAt) {
			return Board{}, codedErr(ErrStalePreview, "stale_preview", "preview has expired; generate a new preview", nil)
		}
		wantEditHash := hashPayload(struct {
			Name             string
			Stages           []Stage
			EvidenceRequests []EvidenceRequest
			DoneWhen         []DoneWhenItem
		}{Name: req.Name, Stages: req.Stages, EvidenceRequests: req.EvidenceRequests, DoneWhen: req.DoneWhen})
		if prev.PayloadHash != wantEditHash {
			return Board{}, codedErr(ErrStalePreview, "stale_preview", "payload changed since preview was generated", nil)
		}
		if prev.Revisions["board:"+board.ID] != board.Revision {
			return Board{}, codedErr(ErrStalePreview, "stale_preview", "board changed since preview was generated", nil)
		}
		for _, t := range tasks {
			if wantRev, ok := prev.Revisions["task:"+t.ID]; ok && wantRev != t.Revision {
				return Board{}, codedErr(ErrStalePreview, "stale_preview", fmt.Sprintf("affected task %s changed since preview", t.ID), map[string]any{"task_id": t.ID})
			}
		}
	}

	migScope := req.MigrationScope
	if migScope == "" {
		migScope = MigrationFuture
	}
	switch migScope {
	case MigrationFuture, MigrationActive, MigrationSelected:
	default:
		return Board{}, codedErr(ErrInvalidInput, "invalid_migration_scope", "migration_scope must be future, active or selected", nil)
	}
	if migScope == MigrationSelected && len(req.SelectedTaskIDs) == 0 {
		return Board{}, codedErr(ErrInvalidInput, "invalid_migration_scope", "selected_task_ids is required when migration_scope is selected", nil)
	}

	newStageIDs := map[string]bool{}
	for i := range req.Stages {
		req.Stages[i].Order = i
		newStageIDs[req.Stages[i].ID] = true
	}

	// Determine which active tasks are migrated; verify stage mappings for removed active stages!
	var toMigrate []Task
	for _, t := range tasks {
		if t.BoardID != boardID || !t.State.IsActive() {
			continue
		}
		migrate := migScope == MigrationActive || (migScope == MigrationSelected && slices.Contains(req.SelectedTaskIDs, t.ID))
		if !migrate {
			// Untouched tasks stay pinned to their prior BoardVersion!
			continue
		}
		if !newStageIDs[t.StageID] {
			replacement := strings.TrimSpace(req.StageMappings[t.StageID])
			if replacement == "" || !newStageIDs[replacement] {
				return Board{}, codedErr(ErrInvalidInput, "missing_stage_mapping", fmt.Sprintf("removed active stage %q requires a valid replacement stage mapping", t.StageID), map[string]any{
					"removed_stage_id": t.StageID,
					"task_id":          t.ID,
				})
			}
		}
		toMigrate = append(toMigrate, t)
	}

	now := s.now().UTC()
	if strings.TrimSpace(req.Name) != "" {
		board.Name = strings.TrimSpace(req.Name)
	}
	if req.DoneWhen != nil {
		board.DoneWhen = cloneJSON(req.DoneWhen)
	}
	if req.EvidenceRequests != nil {
		if err := validateEvidenceRequests(req.EvidenceRequests); err != nil {
			return Board{}, err
		}
		board.EvidenceRequests = cloneJSON(req.EvidenceRequests)
	}
	board.Stages = cloneJSON(req.Stages)
	board.Revision++
	board.Version++
	if req.Activate != nil {
		board.Inactive = !*req.Activate
	}
	board.UpdatedAt = now

	ver := BoardVersion{
		BoardID:          board.ID,
		ProjectID:        projectID,
		Version:          board.Version,
		Name:             board.Name,
		Stages:           board.Stages,
		EvidenceRequests: board.EvidenceRequests,
		Actor:            actor,
		CreatedAt:        now,
		DoneWhen:         board.DoneWhen,
	}
	ev := &Event{
		ID:        newID("ev"),
		ScopeKey:  scope.Key(),
		BoardID:   board.ID,
		Type:      "board.updated",
		Actor:     actor,
		Revision:  board.Revision,
		Data:      map[string]any{"board_id": board.ID, "version": board.Version, "migration_scope": migScope, "migrated_tasks": len(toMigrate)},
		CreatedAt: now,
	}
	if err := s.store.SaveBoard(ctx, board, ver, ev); err != nil {
		return Board{}, err
	}

	// Migrate chosen tasks to the new BoardVersion while preserving completed
	// history and letting active running steps finish on their current plan.
	for _, t := range toMigrate {
		prevRev := t.Revision
		t.BoardVersion = board.Version
		if !newStageIDs[t.StageID] {
			t.StageID = req.StageMappings[t.StageID]
		}
		// Add newly inserted stages as pending nodes for tasks not currently mid-step.
		existingStageNodes := map[string]bool{}
		for _, n := range t.Plan.Nodes {
			if n.StageID != "" {
				existingStageNodes[n.StageID] = true
			}
		}
		for _, st := range board.Stages {
			if st.Kind == StageTodo || st.Kind == StageDone || st.Kind == StageNeedYou {
				continue
			}
			if !existingStageNodes[st.ID] && st.Kind == "custom" {
				t.Plan.Nodes = append(t.Plan.Nodes, PlanNode{
					ID:        st.ID,
					Title:     st.Name,
					Kind:      "review",
					StageID:   st.ID,
					State:     NodePending,
					Assignee:  t.Reviewer,
					Role:      RoleReviewer,
					DependsOn: []string{},
					Checks:    cloneJSON(st.Gates),
				})
			}
		}
		t.PlanRevision++
		t.Plan.Revision = t.PlanRevision
		carryActiveAttemptsPlanRevision(&t)
		t.Progress = ComputeProgress(t.Plan)
		t.Revision++
		t.UpdatedAt = now
		migEv := Event{
			ID:        newID("ev"),
			ScopeKey:  scope.Key(),
			TaskID:    t.ID,
			BoardID:   board.ID,
			Type:      "task.board_migrated",
			Actor:     actor,
			Revision:  t.Revision,
			Data:      map[string]any{"board_version": board.Version, "stage_id": t.StageID},
			CreatedAt: now,
		}
		_, _ = s.store.SaveTask(ctx, t, prevRev, []Event{migEv}, nil)
	}

	if req.PreviewID != "" {
		_ = s.store.DeletePreview(ctx, scope.Key(), req.PreviewID)
	}
	if req.CommandID != "" {
		raw, _ := json.Marshal(board)
		_ = s.store.SaveCommand(ctx, CommandRecord{
			ScopeKey:    scope.Key(),
			CommandID:   req.CommandID,
			Actor:       actor,
			PayloadHash: payloadHash,
			StatusCode:  200,
			Response:    raw,
			CreatedAt:   now,
		})
	}
	return board, nil
}

// ExportBoard produces a sanitized reusable BoardTemplate omitting credentials,
// local account bindings, machine paths, private inputs, history and approvals
// (REQ-OR-20, REQ-OR-30, AC-OR-17, AC-OR-23).
func (s *Service) ExportBoard(ctx context.Context, projectID, boardID string) (BoardTemplate, error) {
	scope := Scope{Kind: ScopeProject, ProjectID: projectID}
	if err := s.verifyScope(ctx, scope); err != nil {
		return BoardTemplate{}, err
	}
	board, err := s.store.GetBoard(ctx, projectID, boardID)
	if err != nil {
		return BoardTemplate{}, err
	}
	settings, err := s.loadOrDefaultSettings(ctx, scope)
	if err != nil {
		return BoardTemplate{}, err
	}
	return SanitizeBoardForExport(board, settings), nil
}

// ImportBoard validates a sanitized BoardTemplate and creates it as inactive
// whenever tools or local bindings remain unresolved (REQ-OR-20, AC-OR-17).
func (s *Service) ImportBoard(ctx context.Context, projectID, actor string, req ImportBoardRequest) (ImportBoardResult, error) {
	scope := Scope{Kind: ScopeProject, ProjectID: projectID}
	if err := s.verifyScope(ctx, scope); err != nil {
		return ImportBoardResult{}, err
	}
	if actor == "" {
		actor = "owner"
	}
	catalog, err := s.ListChoices(ctx, scope, "", "")
	if err != nil {
		return ImportBoardResult{}, err
	}
	unresolved, err := ValidateImportedTemplate(req.Template, catalog)
	if err != nil {
		return ImportBoardResult{}, err
	}
	if req.Enable && len(unresolved) > 0 {
		return ImportBoardResult{}, codedErr(ErrIncompatibleChoice, "unresolved_tools", "cannot enable imported board until missing tools/permissions are resolved", map[string]any{
			"unresolved_tools": unresolved,
		})
	}

	now := s.now().UTC()
	stages := cloneJSON(req.Template.Stages)
	for i := range stages {
		stages[i].Order = i
		// Ensure imported templates never carry foreign account refs.
		for _, rp := range stages[i].RolePolicies {
			if rp == nil {
				continue
			}
			for j := range rp.Choices {
				rp.Choices[j].Account = nil
				rp.Choices[j].DeviceID = ""
			}
		}
	}
	inactive := !req.Enable || len(unresolved) > 0
	board := Board{
		ID:        newID("brd"),
		ProjectID: projectID,
		Name:      req.Template.Name,
		IsDefault: false,
		Revision:  1,
		Version:   1,
		Stages:    stages,
		Template:  req.Template.Name,
		Inactive:  inactive,
		CreatedAt: now,
		UpdatedAt: now,
	}
	ver := BoardVersion{
		BoardID:   board.ID,
		ProjectID: projectID,
		Version:   1,
		Name:      board.Name,
		Stages:    stages,
		Actor:     actor,
		CreatedAt: now,
	}
	ev := &Event{
		ID:        newID("ev"),
		ScopeKey:  scope.Key(),
		BoardID:   board.ID,
		Type:      "board.imported",
		Actor:     actor,
		Revision:  1,
		Data:      map[string]any{"board_id": board.ID, "inactive": inactive, "unresolved_tools": unresolved},
		CreatedAt: now,
	}
	if err := s.store.SaveBoard(ctx, board, ver, ev); err != nil {
		return ImportBoardResult{}, err
	}
	if unresolved == nil {
		unresolved = []string{}
	}
	return ImportBoardResult{
		Board:           board,
		UnresolvedTools: unresolved,
		Active:          !inactive,
	}, nil
}

func (s *Service) validateBoardStages(stages []Stage, catalog []ChoiceCatalogItem) error {
	if len(stages) == 0 {
		return codedErr(ErrInvalidInput, "invalid_board", "board must have at least one stage", nil)
	}
	if !slices.ContainsFunc(stages, func(st Stage) bool { return st.Kind == StageDone }) {
		return codedErr(ErrInvalidInput, "invalid_board", "The board needs a stage for finished tasks.", nil)
	}
	seen := map[string]bool{}
	for i, st := range stages {
		if err := validateEvidenceRequests(st.EvidenceRequests); err != nil {
			return err
		}
		id := strings.TrimSpace(st.ID)
		if id == "" {
			return codedErr(ErrInvalidInput, "invalid_board", fmt.Sprintf("stage at index %d requires a stable id", i), nil)
		}
		if seen[id] {
			return codedErr(ErrInvalidInput, "invalid_board", fmt.Sprintf("duplicate stage id %q", id), nil)
		}
		seen[id] = true
		if strings.TrimSpace(st.Name) == "" {
			return codedErr(ErrInvalidInput, "invalid_board", fmt.Sprintf("stage %q requires a name", id), nil)
		}
		for _, rp := range st.RolePolicies {
			if err := ValidateRolePolicy(rp, catalog, s.LocalDeviceID()); err != nil {
				return err
			}
		}
	}
	return nil
}

func defaultUGCStages() []Stage {
	return []Stage{
		{ID: "ideas", Name: "Ideas", Kind: StageTodo, Order: 0},
		{ID: "research", Name: "Research", Kind: "custom", Order: 1},
		{ID: "script", Name: "Script", Kind: "custom", Order: 2},
		{ID: "generate_video", Name: "Generate Video", Kind: StageInProgress, Order: 3},
		{ID: "editing", Name: "Editing", Kind: "custom", Order: 4},
		{
			ID: "review", Name: "Review", Kind: StageReview, Order: 5,
			Gates: []StageGate{
				{ID: "duration_check", Kind: "automated_check", Name: "Duration & aspect ratio", Required: true},
				{ID: "brand_review", Kind: "agent_review", Name: "Brand review", Required: true, ReviewerRole: RoleReviewer},
			},
		},
		{
			ID: "approval", Name: "Approval", Kind: StageNeedYou, Order: 6,
			Gates: []StageGate{
				{ID: "owner_publish_approval", Kind: "human_approval", Name: "Owner publish approval", Required: true, RequireFreshAsset: true},
			},
		},
		{
			ID: "published", Name: "Published", Kind: StageDone, Order: 7,
			Gates: []StageGate{
				{ID: "publish_receipt", Kind: "publication_receipt", Name: "Publication receipt", Required: true},
			},
		},
	}
}
