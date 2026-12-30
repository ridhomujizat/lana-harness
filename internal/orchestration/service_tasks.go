package orchestration

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// ListTasksFilter filters GET /tasks results within a single scope.
type ListTasksFilter struct {
	BoardID         string
	State           string
	ParentTaskID    string
	IncludeCanceled bool
	ShowChildren    bool
}

// CreateTaskRequest creates a managed task in a project or standalone Workbench space.
type CreateTaskRequest struct {
	EvidenceRequests []EvidenceRequest `json:"evidence_requests"`
	ID               string            `json:"id,omitempty"`
	CommandID        string            `json:"command_id,omitempty"`
	Title            string            `json:"title"`
	Brief            string            `json:"brief"`
	TaskType         string            `json:"task_type,omitempty"`
	BoardID          string            `json:"board_id,omitempty"`
	SourceSessionID  string            `json:"source_session_id,omitempty"`
	OwnerTurnID      string            `json:"owner_turn_id,omitempty"`
	SeparateTask     bool              `json:"separate_task,omitempty"`
	ParentTaskID     string            `json:"parent_task_id,omitempty"`
	DependsOnTasks   []string          `json:"depends_on_tasks,omitempty"`
	Autonomy         AutonomyMode      `json:"autonomy,omitempty"`
	Questions        string            `json:"questions,omitempty"`
	Coordinator      string            `json:"coordinator,omitempty"`
	// A model for the coordinator of this task only, from its choice list.
	CoordinatorProviderID string            `json:"coordinator_provider_id,omitempty"`
	CoordinatorModelID    string            `json:"coordinator_model_id,omitempty"`
	CoordinatorEffort     string            `json:"coordinator_effort,omitempty"`
	Reviewer              string            `json:"reviewer,omitempty"`
	Workspace             string            `json:"workspace,omitempty"`
	Plan                  *Plan             `json:"plan,omitempty"`
	Artifacts             []Artifact        `json:"artifacts,omitempty"`
	WorkflowRunID         string            `json:"workflow_run_id,omitempty"`
	CauseChain            []string          `json:"cause_chain,omitempty"`
	StageOverrides        map[string]string `json:"stage_overrides,omitempty"`
	Start                 *bool             `json:"start,omitempty"`
	Priority              string            `json:"priority,omitempty"`
	Strategy              string            `json:"strategy,omitempty"`
	Workers               int               `json:"workers,omitempty"`
	WorkersExact          bool              `json:"workers_exact,omitempty"`
	FollowUpOf            string            `json:"follow_up_of,omitempty"`
	DoneWhen              []DoneWhenItem    `json:"done_when,omitempty"`
	// DraftPlan lets the coordinator plan the task first. Set by the server.
	DraftPlan bool `json:"-"`

	followUp *followUp // set when an action on a Done task makes this task
}

// TaskActionRequest previews or applies a task action (api-contract.md).
type TaskActionRequest struct {
	EvidenceRequests  []EvidenceRequest `json:"evidence_requests,omitempty"`
	DoneWhen          []DoneWhenItem    `json:"done_when,omitempty"`
	CommandID         string            `json:"command_id,omitempty"`
	ExpectedRevision  int               `json:"expected_revision"`
	Action            string            `json:"action"` // start|move|revise_plan|skip|steer|take_over|give_back|stop_attempt|retry|cancel|reopen|record_check|record_artifact|git_commit|git_integrate|git_cleanup|chat_revise|use_result|undo_result|push_result|set_questions
	StageID           string            `json:"stage_id,omitempty"`
	NodeID            string            `json:"node_id,omitempty"`
	AttemptID         string            `json:"attempt_id,omitempty"`
	PreviewID         string            `json:"preview_id,omitempty"`
	Message           string            `json:"message,omitempty"`
	Reason            string            `json:"reason,omitempty"`
	RuleID            string            `json:"rule_id,omitempty"`
	Plan              *Plan             `json:"plan,omitempty"`
	Check             *CheckRecord      `json:"check,omitempty"`
	Artifact          *Artifact         `json:"artifact,omitempty"`
	ChoiceOverride    string            `json:"choice_override,omitempty"`
	DeviceID          string            `json:"device_id,omitempty"`
	CallerPermissions []string          `json:"caller_permissions,omitempty"`
	ChatInstruction   string            `json:"chat_instruction,omitempty"`
	Steps             []ActivationStep  `json:"steps,omitempty"`
	RemoveSteps       []string          `json:"remove_steps,omitempty"`
	ForceDisposition  string            `json:"force_disposition,omitempty"`
	CommitMessage     string            `json:"commit_message,omitempty"`
	VerifyCommand     string            `json:"verify_command,omitempty"`
	Meta              map[string]string `json:"meta,omitempty"`
	Questions         string            `json:"questions,omitempty"` // for set_questions: auto|lead|owner

	Title        string     `json:"title,omitempty"`         // for a plan change that also gives the task another name
	Brief        string     `json:"brief,omitempty"`         // for a plan change that also gives the task another description
	Edits        []PlanEdit `json:"edits,omitempty"`         // for edit_plan
	PlanRevision int        `json:"plan_revision,omitempty"` // for restore_plan
	Priority     string     `json:"priority,omitempty"`      // for set_priority: high|normal|low
	Strategy     string     `json:"strategy,omitempty"`      // for set_strategy: auto|single|swarm
	Workers      int        `json:"workers,omitempty"`       // for set_strategy
	WorkersExact bool       `json:"workers_exact,omitempty"` // for set_strategy
	Keep         *bool      `json:"keep,omitempty"`          // for keep_workspace
}

// ResolveDecisionRequest resolves a pending decision once (api-contract.md).
type ResolveDecisionRequest struct {
	CommandID        string `json:"command_id,omitempty"`
	ExpectedRevision int    `json:"expected_revision"`
	DecisionID       string `json:"decision_id"`
	CandidateRef     string `json:"candidate_ref,omitempty"`
	Response         string `json:"response"` // approve|reject|retry|reassign|wait|sign_in|cancel|continue|close
	ChoiceOverride   string `json:"choice_override,omitempty"`
	Comment          string `json:"comment,omitempty"`

	Assignments []StageAssignment `json:"assignments,omitempty"` // for stage_assignment

	planOnly bool // the answer came through an agent, which may have left out an external action
}

// ListTasks returns tasks strictly within scope and the current scope cursor.
const waitingForLaptopCancel = "Waiting for the other laptop to stop its step."

func (s *Service) ListTasks(ctx context.Context, scope Scope, filter ListTasksFilter) ([]Task, int64, error) {
	if err := s.verifyScope(ctx, scope); err != nil {
		return nil, 0, err
	}
	if scope.Kind == ScopeWorkbench && strings.TrimSpace(filter.BoardID) != "" {
		return nil, 0, codedErr(ErrBoardOnlyProject, "invalid_request", "board_id filter is only valid for project scopes", nil)
	}
	tasks, cursor, err := s.store.ListTasks(ctx, scope.Key())
	if err != nil {
		return nil, 0, err
	}
	out := make([]Task, 0, len(tasks))
	for _, t := range tasks {
		s.showProgress(&t)
		if !filter.IncludeCanceled && t.State == TaskCanceled && filter.State != string(TaskCanceled) {
			continue
		}
		if filter.BoardID != "" && t.BoardID != filter.BoardID {
			continue
		}
		if filter.State != "" && string(t.State) != filter.State {
			continue
		}
		if filter.ParentTaskID != "" && t.ParentTaskID != filter.ParentTaskID {
			continue
		}
		// Collapse child tasks by default unless explicitly expanded or filtered by parent (REQ-OR-02).
		if !filter.ShowChildren && filter.ParentTaskID == "" && t.ParentTaskID != "" {
			continue
		}
		t.AllowedActions = s.computeAllowedActions(t)
		t.Progress = ComputeProgress(t.Plan)
		t.PlanHistory = nil // GetTask has it.
		t.NormalizeSlices()
		out = append(out, t)
	}
	return out, cursor, nil
}

// GetTask returns a single task snapshot strictly within scope.
func (s *Service) GetTask(ctx context.Context, scope Scope, taskID string) (Task, error) {
	if err := s.verifyScope(ctx, scope); err != nil {
		return Task{}, err
	}
	t, err := s.store.GetTask(ctx, scope.Key(), taskID)
	if err != nil {
		return Task{}, err
	}
	if !t.Scope.Equal(scope) {
		return Task{}, ErrNotFound
	}
	t.AllowedActions = s.computeAllowedActions(t)
	t.Progress = ComputeProgress(t.Plan)
	s.showProgress(&t)
	t.NormalizeSlices()
	return t, nil
}

// CreateTask creates a durable task with applicability evaluation, DAG cycle
// checks, autonomy policy enforcement, atomic source_session_id deduplication
// and immediate dispatch when permitted.
func (s *Service) CreateTask(ctx context.Context, scope Scope, actor string, req CreateTaskRequest) (Task, error) {
	if err := s.verifyScope(ctx, scope); err != nil {
		return Task{}, err
	}
	if sessionID := strings.TrimSpace(req.SourceSessionID); sessionID != "" {
		smu := s.sessionMutex(scope.Key(), sessionID)
		smu.Lock()
		defer smu.Unlock()
	}
	return s.createTaskSessionLocked(ctx, scope, actor, req)
}

// createTaskSessionLocked implements CreateTask assuming the caller already
// holds s.sessionMutex when req.SourceSessionID is non-empty.
func (s *Service) createTaskSessionLocked(ctx context.Context, scope Scope, actor string, req CreateTaskRequest) (Task, error) {
	if err := s.verifyScope(ctx, scope); err != nil {
		return Task{}, err
	}
	if scope.Kind == ScopeWorkbench && strings.TrimSpace(req.BoardID) != "" {
		return Task{}, codedErr(ErrBoardOnlyProject, "invalid_request", "standalone Workbench tasks must not specify board_id", nil)
	}
	if strings.TrimSpace(req.Title) == "" && strings.TrimSpace(req.Brief) == "" {
		return Task{}, codedErr(ErrInvalidInput, "invalid_request", "title or brief is required", nil)
	}
	if actor == "" {
		actor = "owner"
	}

	// Atomically converge onto an existing active task bound to the same
	// source_session_id (unless SeparateTask is explicitly set) so concurrent
	// POST /tasks and /tasks/activate calls cannot create duplicate tasks.
	sourceSessionID := strings.TrimSpace(req.SourceSessionID)
	if sourceSessionID != "" && !req.SeparateTask {
		if assoc, ok, err := s.store.FindActiveSourceAssociation(ctx, scope.Key(), sourceSessionID); err == nil && ok {
			if existing, gerr := s.store.GetTask(ctx, scope.Key(), assoc.TaskID); gerr == nil {
				existing.AllowedActions = s.computeAllowedActions(existing)
				existing.Progress = ComputeProgress(existing.Plan)
				existing.NormalizeSlices()
				if req.CommandID != "" {
					respBytes, _ := json.Marshal(existing)
					_ = s.store.SaveCommand(ctx, CommandRecord{
						ScopeKey:    scope.Key(),
						CommandID:   req.CommandID,
						Actor:       actor,
						PayloadHash: hashPayload(req),
						StatusCode:  200,
						Response:    respBytes,
						CreatedAt:   s.now().UTC(),
					})
				}
				existing.Existing = true
				return existing, nil
			}
		}
	}

	// Resolve board outside the scope mutex (EnsureDefaultBoard acquires it).
	var board Board
	var stages []Stage
	var policyVersion int
	var workspaceDir string
	var scopeDisplayName string

	if scope.Kind == ScopeProject {
		var err error
		if strings.TrimSpace(req.BoardID) != "" {
			board, err = s.store.GetBoard(ctx, scope.ProjectID, req.BoardID)
		} else {
			board, err = s.EnsureDefaultBoard(ctx, scope.ProjectID)
		}
		if err != nil {
			return Task{}, err
		}
		if board.Inactive {
			return Task{}, codedErr(ErrControlConflict, "board_inactive", "imported board is inactive until unresolved tools and permissions are configured", nil)
		}
		stages = board.Stages
		policyVersion = board.Version
		if s.projects != nil {
			if p, err := s.projects.GetProject(ctx, scope.ProjectID); err == nil {
				workspaceDir = p.Folder
				scopeDisplayName = p.Name
			}
		}
	} else {
		var err error
		stages, policyVersion, err = s.resolveStagesForScope(ctx, scope, "")
		if err != nil {
			return Task{}, err
		}
	}
	if req.Workspace != "" {
		workspaceDir = req.Workspace
	}

	mu := s.scopeMutex(scope.Key())
	mu.Lock()

	payloadHash := hashPayload(req)
	if req.followUp != nil {
		payloadHash = req.followUp.hash
	}
	if req.CommandID != "" {
		if rec, found, err := s.store.GetCommand(ctx, scope.Key(), req.CommandID); err != nil {
			mu.Unlock()
			return Task{}, err
		} else if found {
			mu.Unlock()
			if rec.Actor != actor {
				return Task{}, codedErr(ErrForbidden, "forbidden", "command_id belongs to another actor", nil)
			}
			if rec.PayloadHash != payloadHash {
				return Task{}, codedErr(ErrCommandConflict, "command_conflict", "command_id already used with different payload", nil)
			}
			var saved Task
			if json.Unmarshal(rec.Response, &saved) == nil {
				return saved, nil
			}
		}
	}

	if err := s.inherit(ctx, scope, &req); err != nil {
		mu.Unlock()
		return Task{}, err
	}
	settings, err := s.loadOrDefaultSettings(ctx, scope)
	if err != nil {
		mu.Unlock()
		return Task{}, err
	}
	autonomy := req.Autonomy
	if autonomy == "" {
		autonomy = settings.Autonomy
	}
	if !ValidAutonomy(autonomy) {
		mu.Unlock()
		return Task{}, codedErr(ErrInvalidInput, "invalid_autonomy", fmt.Sprintf("invalid autonomy mode %q", autonomy), nil)
	}

	coordinator := strings.TrimSpace(req.Coordinator)
	if coordinator == "" {
		coordinator = settings.Coordinator
	}
	if coordinator == "" {
		coordinator = "lana"
	}
	reviewer := strings.TrimSpace(req.Reviewer)
	if reviewer == "" {
		if strings.TrimSpace(req.Coordinator) != "" && (settings.Sources == nil || settings.Sources["reviewer"] == "" || settings.Sources["reviewer"] == "default") {
			reviewer = coordinator
		} else {
			reviewer = settings.Reviewer
		}
	}
	if reviewer == "" {
		reviewer = coordinator
	}

	// Item 5a: Resolve bare agent name ("rina") and catalog ID ("lana-rina")
	// to the exact same canonical choice ID in the scope's authorized catalog.
	// Never silently fall back when an unknown agent is requested or configured!
	if s.catalog != nil {
		if catalog, cerr := s.ListChoices(ctx, scope, "", ""); cerr == nil && len(catalog) > 0 {
			if matched, ok := canonicalProfileMatch(catalog, coordinator); ok {
				coordinator = matched.ID
				if err := validateChoiceModelAndAccount(StageChoice{ID: matched.ID, ProfileID: matched.ProfileID, ProviderID: req.CoordinatorProviderID, ModelID: req.CoordinatorModelID}, matched, s.LocalDeviceID()); err != nil {
					mu.Unlock()
					return Task{}, err
				}
				if err := validateChoiceEffort(matched, req.CoordinatorProviderID, req.CoordinatorModelID, req.CoordinatorEffort); err != nil {
					mu.Unlock()
					return Task{}, err
				}
			} else if strings.TrimSpace(req.Coordinator) != "" || (coordinator != "" && coordinator != "lana" && coordinator != "claude-code") {
				mu.Unlock()
				return Task{}, codedErr(ErrIncompatibleChoice, "unknown_agent", fmt.Sprintf("coordinator %q is not authorized or does not exist in this scope", coordinator), map[string]any{"coordinator": coordinator})
			}
			if matched, ok := canonicalProfileMatch(catalog, reviewer); ok {
				reviewer = matched.ID
			} else if strings.TrimSpace(req.Reviewer) != "" || (reviewer != "" && reviewer != "lana" && reviewer != "claude-code") {
				mu.Unlock()
				return Task{}, codedErr(ErrIncompatibleChoice, "unknown_agent", fmt.Sprintf("reviewer %q is not authorized or does not exist in this scope", reviewer), map[string]any{"reviewer": reviewer})
			}
		}
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = firstLine(req.Brief, 72)
	}
	brief := strings.TrimSpace(req.Brief)
	if brief == "" {
		brief = title
	}
	questions, err := questionsMode(req.Questions)
	if err != nil {
		mu.Unlock()
		return Task{}, err
	}
	priority, err := priorityOf(req.Priority)
	if err != nil {
		mu.Unlock()
		return Task{}, err
	}
	strategy, workers, exact := "", 0, false
	if scope.Kind == ScopeProject {
		if strategy, err = checkedStrategy(req.Strategy, req.Workers, req.WorkersExact); err == nil {
			err = feasibleWorkers(req.Workers, req.WorkersExact, settings.Limits)
		}
		if err != nil {
			mu.Unlock()
			return Task{}, err
		}
		workers, exact = req.Workers, req.WorkersExact
		if wantsPlanFirst(req.Brief) || wantsTalkFirst(req.Brief) {
			autonomy = AutonomyAskFirst // The plan waits for the owner; no work starts.
		}
	}
	now := s.now().UTC()
	taskID := req.ID
	if taskID == "" {
		taskID = newID("task")
	}

	// Build initial plan from supplied Plan or derive from stages & applicability rules.
	var plan Plan
	if req.Plan != nil {
		plan = cloneJSON(*req.Plan)
		for i := range plan.Nodes {
			n := &plan.Nodes[i]
			n.WorktreePath, n.WorktreeBranch, n.TaskOwnedWorktree, n.ExternalAllowed = "", "", false, ""
		}
		plan.Revision = 1
		if plan.Goal == "" {
			plan.Goal = brief
		}
	} else {
		plan = s.buildDefaultPlan(ctx, scope, stages, title, brief, req.TaskType, coordinator, reviewer, req.StageOverrides, actor, now)
	}
	if err := ValidatePlan(&plan); err != nil {
		mu.Unlock()
		return Task{}, err
	}
	if req.Plan != nil && (req.followUp == nil || !req.followUp.evidence) {
		err := s.checkPlanSteps(ctx, scope, plan, nil, stages)
		if err == nil && (!ownerAction(actor) || req.SourceSessionID != "") { // In a chat the agent writes the steps.
			err = s.refusePaid(ctx, stages, Task{Scope: scope}, plan)
		}
		if err != nil {
			mu.Unlock()
			return Task{}, err
		}
	}

	initialStage := StageTodo
	if len(stages) > 0 {
		initialStage = stages[0].ID
	}

	taskKey, kerr := s.store.AllocateTaskKey(ctx, scope.Key(), ScopeKeyPrefix(scope, scopeDisplayName))
	if kerr != nil {
		mu.Unlock()
		return Task{}, kerr
	}

	task := Task{
		ID:                    taskID,
		Key:                   taskKey,
		Title:                 title,
		Brief:                 brief,
		TaskType:              req.TaskType,
		State:                 TaskTodo,
		StageID:               initialStage,
		Revision:              1,
		PolicyVersion:         policyVersion,
		Scope:                 scope,
		SourceSessionID:       req.SourceSessionID,
		ParentTaskID:          req.ParentTaskID,
		DependsOnTasks:        req.DependsOnTasks,
		Coordinator:           coordinator,
		CoordinatorProviderID: req.CoordinatorProviderID,
		CoordinatorModelID:    req.CoordinatorModelID,
		CoordinatorEffort:     req.CoordinatorEffort,
		Reviewer:              reviewer,
		Autonomy:              autonomy,
		Questions:             questions,
		Strategy:              strategy,
		Workers:               workers,
		WorkersExact:          exact,
		PlanRevision:          1,
		Plan:                  plan,
		Attempts:              []Attempt{},
		Artifacts:             cloneJSON(req.Artifacts),
		Checks:                []CheckRecord{},
		Decisions:             []Decision{},
		AuthorityDevice:       s.LocalDeviceID(),
		Workspace:             workspaceDir,
		CauseChain:            req.CauseChain,
		WorkflowRunID:         req.WorkflowRunID,
		CreatedBy:             actor,
		CreatedAt:             now,
		UpdatedAt:             now,
	}
	if scope.Kind == ScopeProject {
		task.ProjectID = scope.ProjectID
		task.BoardID = board.ID
		task.BoardVersion = board.Version
		task.Priority = priority
	} else {
		task.SpaceID = scope.SpaceID
	}

	if err := task.initEvidence(req.EvidenceRequests, stages, board, settings); err != nil {
		mu.Unlock()
		return Task{}, err
	}
	if err := task.initDoneWhen(req.DoneWhen, board, settings, stages); err != nil {
		mu.Unlock()
		return Task{}, err
	}

	if req.followUp != nil {
		task.FollowUpOf, task.Inherited = req.FollowUpOf, req.followUp.inherited
		if req.followUp.evidence {
			task.DoneWhen, task.Plan.DoneWhen = nil, nil // Only the proof is asked for.
		}
	}
	if req.DraftPlan && req.Plan == nil {
		s.addPlanningStep(ctx, scope, &task, settings, stages)
	}
	s.useCoordinatorModel(ctx, scope, &task, stages)
	planning := findNodeIndex(task.Plan.Nodes, planNodeID) == 0 && task.Plan.Nodes[0].Kind == planNodeKind

	// Validate cross-scope references and cycles across parent/child/task deps.
	scopeTasks, _, err := s.store.ListTasks(ctx, scope.Key())
	if err != nil {
		mu.Unlock()
		return Task{}, err
	}
	if err := ValidateTaskDependencies(task, scopeTasks); err != nil {
		mu.Unlock()
		return Task{}, err
	}

	// Normalize external artifacts linked at creation time.
	for i := range task.Artifacts {
		if task.Artifacts[i].ID == "" {
			task.Artifacts[i].ID = newID("art")
		}
		task.Artifacts[i].TaskID = task.ID
		task.Artifacts[i].ScopeKey = scope.Key()
		if task.Artifacts[i].Version <= 0 {
			task.Artifacts[i].Version = 1
		}
		task.Artifacts[i].Valid = true
		if task.Artifacts[i].CreatedAt.IsZero() {
			task.Artifacts[i].CreatedAt = now
		}
	}

	if task.project() && req.Plan != nil {
		if err := task.checkNewPlan(); err != nil {
			mu.Unlock()
			return Task{}, err
		}
		if ownerAction(actor) && task.SourceSessionID == "" {
			task.allowShown(Decision{Allows: task.planPermits()}) // The owner wrote these steps. In a chat the agent does.
		}
	}

	task.Progress = ComputeProgress(task.Plan)
	events := []Event{
		{
			ID:        newID("ev"),
			ScopeKey:  scope.Key(),
			TaskID:    task.ID,
			BoardID:   task.BoardID,
			Type:      "task.created",
			Actor:     actor,
			Revision:  1,
			Data:      map[string]any{"title": task.Title, "autonomy": string(task.Autonomy), "stage_id": task.StageID},
			CreatedAt: now,
		},
	}

	// Emit explicit skip events for any stage skipped by applicability rules.
	for _, n := range task.Plan.Nodes {
		if n.State == NodeSkipped {
			events = append(events, Event{
				ID:       newID("ev"),
				ScopeKey: scope.Key(),
				TaskID:   task.ID,
				BoardID:  task.BoardID,
				Type:     "node.skipped",
				Actor:    n.Actor,
				Revision: 1,
				Data: map[string]any{
					"node_id":       n.ID,
					"rule_id":       n.RuleID,
					"reason":        n.Reason,
					"plan_revision": n.PlanRevision,
				},
				CreatedAt: now,
			})
		}
	}

	// Round 3 Point 7: Check whether the owner's workspace has uncommitted edits
	// at plan time without copying or touching them, and surface a plain notice.
	uncommittedFiles := 0
	dirtyNotice := ""
	if workspaceDir != "" && s.workspace != nil {
		uncommittedFiles = s.workspace.CountUncommittedFiles(ctx, workspaceDir)
		if uncommittedFiles == 1 {
			dirtyNotice = "Workspace has 1 uncommitted file; isolated workers start from HEAD and will not see it."
		} else if uncommittedFiles > 1 {
			dirtyNotice = fmt.Sprintf("Workspace has %d uncommitted files; isolated workers start from HEAD and will not see them.", uncommittedFiles)
		}
	}

	// Apply Autonomy policy (REQ-OR-10, AC-OR-02):
	// - Ask first: prepare plan and request approval before dispatch!
	// - Auto / Full auto: start permitted work unless caller asked not to start.
	shouldDispatch := false
	wantStart := req.Start == nil || *req.Start
	if task.Progress.NoApplicableSteps {
		task.State = TaskNeedsInput
		task.ReturnStageID = task.StageID
		task.StageID = findStageByKind(stages, StageNeedYou, StageNeedYou)
		dec := Decision{
			ID:        newID("dec"),
			TaskID:    task.ID,
			Kind:      "no_applicable_steps",
			Action:    "confirm_disposition",
			Reason:    "No applicable steps in plan; choose how to proceed",
			Choices:   []string{"close", "revise_plan", "cancel"},
			Status:    "pending",
			CreatedAt: now,
		}
		task.Decisions = append(task.Decisions, dec)
	} else if autonomy == AutonomyAskFirst && !planning {
		task.askPlanApproval(scope, stages, &events, now, dirtyNotice, uncommittedFiles)
	} else if wantStart {
		task.State = TaskQueued
		task.StageID = findStageByKind(stages, StageInProgress, StageInProgress)
		shouldDispatch = true
		if uncommittedFiles > 0 {
			events = append(events, Event{
				ID:       newID("ev"),
				ScopeKey: scope.Key(),
				TaskID:   task.ID,
				BoardID:  task.BoardID,
				Type:     "workspace.uncommitted_files_noticed",
				Actor:    "system",
				Revision: 1,
				Data: map[string]any{
					"uncommitted_files": uncommittedFiles,
					"message":           dirtyNotice,
				},
				CreatedAt: now,
			})
		}
	}

	task.AllowedActions = s.computeAllowedActions(task)
	task.NormalizeSlices()

	var cmd *CommandRecord
	if req.CommandID != "" {
		respBytes, _ := json.Marshal(task)
		cmd = &CommandRecord{
			ScopeKey:    scope.Key(),
			CommandID:   req.CommandID,
			Actor:       actor,
			PayloadHash: payloadHash,
			StatusCode:  201,
			Response:    respBytes,
			CreatedAt:   now,
		}
	}
	cursor, err := s.store.SaveTask(ctx, task, 0, events, cmd)
	if err == nil && sourceSessionID != "" {
		_ = s.store.SaveSourceAssociation(ctx, SourceAssociation{
			ScopeKey:        scope.Key(),
			SourceSessionID: sourceSessionID,
			OwnerTurnID:     req.OwnerTurnID,
			TaskID:          task.ID,
			Workspace:       task.Workspace,
			CreatedAt:       now,
		})
	}
	mu.Unlock()
	if err != nil {
		return Task{}, err
	}
	task.Cursor = cursor

	if shouldDispatch && !s.disableAutoExec {
		s.DispatchReadyNodes(ctx, scope, task.ID)
		if latest, err := s.GetTask(ctx, scope, task.ID); err == nil {
			task = latest
		}
	}
	return task, nil
}

func (s *Service) buildDefaultPlan(
	ctx context.Context,
	scope Scope,
	stages []Stage,
	title, brief, taskType, coordinator, reviewer string,
	overrides map[string]string,
	actor string,
	now time.Time,
) Plan {
	catalog, _ := s.ListChoices(ctx, scope, "", "")
	var nodes []PlanNode
	var edges []PlanEdge
	prevID := ""

	// Count work stages so the default two-step plan names its work step after
	// the task title and its review step "Review" (Round 3 Point 8).
	workStageCount := 0
	for _, st := range stages {
		if st.Kind == StageTodo || st.Kind == StageNeedYou || st.Kind == StageDone {
			continue
		}
		if st.Kind != StageReview && !strings.Contains(strings.ToLower(st.Name), "review") {
			workStageCount++
		}
	}
	var workAssignees []string

	for _, st := range stages {
		if st.Kind == StageTodo || st.Kind == StageNeedYou || st.Kind == StageDone {
			continue
		}
		nodeID := st.ID
		kind := "work"
		role := RoleWorker
		fallback := coordinator
		if st.Kind == StageReview || strings.Contains(strings.ToLower(st.Name), "review") {
			kind = "review"
			role = RoleReviewer
			fallback = reviewer
		}

		// Evaluate applicability rules (REQ-OR-04, AC-OR-07).
		skip, ruleID, skipReason := EvaluateApplicability(st, taskType, brief)

		var assignee, choiceID, profID, provID, modID, effort, acctLabel, acctRef, devID, assignReason string
		var pinned, acctAuto, devAuto bool
		if !skip {
			var rp *RolePolicy
			if st.RolePolicies != nil {
				rp = st.RolePolicies[role]
			}
			override := overrides[st.ID]
			resolved, _, err := ResolveStageAssignment(rp, catalog, s.LocalDeviceID(), brief, override, "", "", fallback)
			if err == nil {
				assignee = resolved.ProfileID
				if resolved.AgentName != "" {
					assignee = resolved.AgentName
				}
				if assignee == "" {
					assignee = fallback
				}
				choiceID = resolved.ChoiceID
				profID = resolved.ProfileID
				provID = resolved.ProviderID
				modID = resolved.ModelID
				effort = resolved.Effort
				acctLabel = resolved.AccountLabel
				acctRef = resolved.AccountRef
				devID = resolved.DeviceID
				assignReason = resolved.Reason
				pinned = resolved.Pinned
				acctAuto, devAuto = scope.Kind == ScopeProject && resolved.AccountMode == AccountModeAuto, resolved.deviceAuto
			} else {
				assignee = fallback
			}
		} else {
			assignee = ""
		}

		nodeTitle := st.Name
		if kind == "work" && workStageCount == 1 && st.Kind == StageInProgress {
			nodeTitle = title
		} else if kind == "review" && st.Kind == StageReview {
			nodeTitle = "Review"
		}

		sameAgentRev := false
		if kind == "work" && !skip && assignee != "" {
			workAssignees = append(workAssignees, assignee)
		} else if kind == "review" && !skip && assignee != "" {
			for _, wa := range workAssignees {
				if sameAgentIdentity(wa, assignee) {
					sameAgentRev = true
					break
				}
			}
		}

		node := PlanNode{
			ID:               nodeID,
			Title:            nodeTitle,
			Kind:             kind,
			StageID:          st.ID,
			State:            NodePending,
			Assignee:         assignee,
			Role:             role,
			ChoiceID:         choiceID,
			ProfileID:        profID,
			ProviderID:       provID,
			ModelID:          modID,
			Effort:           effort,
			AccountLabel:     acctLabel,
			AccountRef:       acctRef,
			DeviceID:         devID,
			AssignmentReason: assignReason,
			AccountAuto:      acctAuto,
			DeviceAuto:       devAuto,
			Pinned:           pinned,
			SameAgentReview:  sameAgentRev,
			DependsOn:        []string{},
			Goal:             brief,
			Instructions:     st.Instructions,
			Checks:           cloneJSON(st.Gates),
			RetryLimit:       1,
		}
		if skip {
			node.State = NodeSkipped
			node.Reason = skipReason
			node.RuleID = ruleID
			node.Actor = actor
			node.PlanRevision = 1
			node.At = now.Format(time.RFC3339)
		}
		if prevID != "" {
			node.DependsOn = []string{prevID}
			edges = append(edges, PlanEdge{From: prevID, To: nodeID, Kind: EdgeOrder})
		}
		nodes = append(nodes, node)
		prevID = nodeID
	}

	if len(nodes) == 0 {
		nodes = append(nodes, PlanNode{
			ID:         "execute",
			Title:      title,
			Kind:       "work",
			StageID:    StageInProgress,
			State:      NodePending,
			Assignee:   coordinator,
			Role:       RoleWorker,
			DependsOn:  []string{},
			Goal:       brief,
			RetryLimit: 1,

			AssignmentReason: inheritedAssignment,
		})
	}
	return Plan{
		Revision: 1,
		Goal:     brief,
		Nodes:    nodes,
		Edges:    edges,
	}
}

func sameAgentIdentity(a, b string) bool {
	na := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(a)), "lana-")
	nb := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(b)), "lana-")
	return na != "" && na == nb
}

// PreviewTaskAction previews consequences before moving active/unverified work,
// revising a graph or canceling a task (REQ-OR-05, REQ-OR-07, REQ-OR-24).
func (s *Service) PreviewTaskAction(ctx context.Context, scope Scope, taskID, actor string, req TaskActionRequest) (Preview, error) {
	if err := s.verifyScope(ctx, scope); err != nil {
		return Preview{}, err
	}
	if actor == "" {
		actor = "owner"
	}
	task, err := s.store.GetTask(ctx, scope.Key(), taskID)
	if err != nil {
		return Preview{}, err
	}
	if req.ExpectedRevision > 0 && task.Revision != req.ExpectedRevision {
		return Preview{}, codedErr(ErrStaleRevision, "stale_revision", fmt.Sprintf("task revision %d does not match expected %d", task.Revision, req.ExpectedRevision), map[string]any{"current_revision": task.Revision})
	}

	scopeTasks, _, err := s.store.ListTasks(ctx, scope.Key())
	if err != nil {
		return Preview{}, err
	}
	var affected []string
	var warnings []string
	var impact *PlanImpact
	details := map[string]any{"action": req.Action}

	switch req.Action {
	case "set_done_when", "propose_done_when":
		if err := task.editDoneWhen(req, actor, s.now().UTC()); err != nil {
			return Preview{}, err
		}
		details["done_when"] = req.DoneWhen
		affected = append(affected, task.ID)
	case "cancel":
		affected = append(affected, task.ID)
		for _, other := range scopeTasks {
			if other.ParentTaskID == task.ID || slices.Contains(other.DependsOnTasks, task.ID) {
				affected = append(affected, other.ID)
				warnings = append(warnings, fmt.Sprintf("dependent/child task %s (%s) will be blocked if required outputs are missing", other.ID, other.Title))
			}
		}
		for _, att := range task.Attempts {
			if att.State == "running" {
				warnings = append(warnings, fmt.Sprintf("active attempt %s on node %s will be signaled to stop", att.ID, att.NodeID))
			}
		}
		details["preserves_worktrees"] = true
	case "move":
		stages, _, _ := s.resolveStagesForScope(ctx, scope, task.BoardID)
		if req.StageID == StageDone || stageKindOf(stages, req.StageID) == StageDone {
			if ok, reason, gateDetails := CheckRequiredGates(task, stages); !ok {
				warnings = append(warnings, reason)
				details["blocked_by"] = gateDetails
			}
		}
		if task.State == TaskRunning {
			warnings = append(warnings, "task currently has active running work")
		}
		affected = append(affected, task.ID)
	case "revise_plan", "chat_revise", "edit_plan", "restore_plan", "skip":
		if task.project() {
			stages, _, _ := s.resolveStagesForScope(ctx, scope, task.BoardID)
			change, err := s.proposePlan(ctx, scope, task, actor, req, stages, s.now().UTC())
			if err != nil {
				return Preview{}, err
			}
			impact = &change.impact
			details["summary"] = change.summary()
			for _, r := range impact.Stopped {
				warnings = append(warnings, fmt.Sprintf("the running step %q stops", r.Title))
			}
			for _, reason := range impact.NeedsOwner {
				warnings = append(warnings, "the owner is asked first, because "+reason)
			}
		} else if req.Plan != nil {
			planCopy := cloneJSON(*req.Plan)
			if err := ValidatePlan(&planCopy); err != nil {
				return Preview{}, err
			}
			for _, n := range task.Plan.Nodes {
				if n.State == NodeRunning {
					warnings = append(warnings, fmt.Sprintf("running node %s may be superseded if modified", n.ID))
				}
			}
		}
		affected = append(affected, task.ID)
	default:
		affected = append(affected, task.ID)
	}

	now := s.now().UTC()
	prev := Preview{
		ID:            newID("prev"),
		ScopeKey:      scope.Key(),
		Kind:          "task_action",
		TargetID:      taskID,
		Actor:         actor,
		PayloadHash:   previewHash(req),
		Revisions:     map[string]int{"task:" + task.ID: task.Revision},
		AffectedTasks: affected,
		Warnings:      warnings,
		Summary:       fmt.Sprintf("Preview %s on task %s (%d warning(s))", req.Action, task.ID, len(warnings)),
		Details:       details,
		Impact:        impact,
		ExpiresAt:     now.Add(15 * time.Minute),
		CreatedAt:     now,
	}
	if err := s.store.SavePreview(ctx, prev); err != nil {
		return Preview{}, err
	}
	return prev, nil
}

// PerformTaskAction executes a validated task mutation with command_id
// idempotency, expected_revision checking, gate enforcement and atomic event
// publication (api-contract.md).
func (s *Service) PerformTaskAction(ctx context.Context, scope Scope, taskID, actor string, req TaskActionRequest) (Task, error) {
	if err := s.verifyScope(ctx, scope); err != nil {
		return Task{}, err
	}
	if actor == "" {
		actor = "owner"
	}

	mu := s.scopeMutex(scope.Key())
	mu.Lock()

	payloadHash := hashPayload(req)
	if req.CommandID != "" {
		if rec, found, err := s.store.GetCommand(ctx, scope.Key(), req.CommandID); err != nil {
			mu.Unlock()
			return Task{}, err
		} else if found {
			mu.Unlock()
			if rec.Actor != actor {
				return Task{}, codedErr(ErrForbidden, "forbidden", "command_id belongs to another actor", nil)
			}
			if rec.PayloadHash != payloadHash {
				return Task{}, codedErr(ErrCommandConflict, "command_conflict", "command_id already used with different payload", nil)
			}
			var saved Task
			if json.Unmarshal(rec.Response, &saved) == nil {
				return saved, nil
			}
		}
	}

	task, err := s.store.GetTask(ctx, scope.Key(), taskID)
	if err != nil {
		mu.Unlock()
		return Task{}, err
	}
	if req.ExpectedRevision > 0 && task.Revision != req.ExpectedRevision {
		mu.Unlock()
		return Task{}, codedErr(ErrStaleRevision, "stale_revision", fmt.Sprintf("task revision %d does not match expected %d", task.Revision, req.ExpectedRevision), map[string]any{"current_revision": task.Revision})
	}
	if !ownerAction(actor) && slices.Contains([]string{"retry", "skip", "revise_plan", "chat_revise", "edit_plan", "restore_plan", "start", "move"}, req.Action) && hasPendingDecision(task.Decisions, ownerTakeover) {
		mu.Unlock()
		return Task{}, codedErr(ErrControlConflict, "control_conflict", "the owner is changing the files; wait until the owner gives the work back", nil)
	}
	// An agent may not start the plan that the owner just sent back.
	sentBack := !ownerAction(actor) && task.planSentBack()
	if sentBack && slices.Contains([]string{"retry", "skip", "start", "move"}, req.Action) {
		mu.Unlock()
		return Task{}, codedErr(ErrGatePending, "gate_pending", "the owner asked for another plan and has not approved one yet; send the change with chat_revise and Lana asks the owner again", nil)
	}
	if req.PreviewID != "" {
		prev, err := s.store.GetPreview(ctx, scope.Key(), req.PreviewID)
		if err != nil || prev.Actor != actor || prev.TargetID != taskID || s.now().UTC().After(prev.ExpiresAt) || prev.Revisions["task:"+task.ID] != task.Revision {
			mu.Unlock()
			return Task{}, codedErr(ErrStalePreview, "stale_preview", "preview is stale or invalid; generate a fresh preview", nil)
		}
		if task.project() && prev.PayloadHash != previewHash(req) {
			mu.Unlock()
			return Task{}, codedErr(ErrStalePreview, "preview_mismatch", "this is not the change that was previewed; preview it again", nil)
		}
	}

	if task.makesFollowUp(req.Action) {
		mu.Unlock()
		return s.createFollowUp(ctx, task, actor, payloadHash, req)
	}
	if err := task.doneIsFinal(req.Action); err != nil {
		mu.Unlock()
		return Task{}, err
	}

	stages, _, _ := s.resolveStagesForScope(ctx, scope, task.BoardID)
	now := s.now().UTC()
	prevRev := task.Revision
	waited := task.State == TaskNeedsInput
	var events []Event
	dispatchAfter := false
	var cancelAttemptIDs, pausedAttempts []string
	var remoteCancels []Attempt
	stoppedBy := "owner"
	if !ownerAction(actor) {
		stoppedBy = "agent"
	}
	noteStopped := func(att Attempt) {
		cancelAttemptIDs = append(cancelAttemptIDs, att.ID)
		if att.DeviceID != "" && att.DeviceID != s.LocalDeviceID() {
			remoteCancels = append(remoteCancels, att)
		}
	}
	stopAttempt := func(att *Attempt) {
		att.State = "canceled"
		att.Error = "stopped by " + stoppedBy
		att.EndedAt = &now
		noteStopped(*att)
	}
	supersedeAttempt := func(att *Attempt) {
		att.State = "superseded"
		att.ReconciliationStatus = "reconciled"
		att.Error = "superseded by plan revision"
		att.EndedAt = &now
		noteStopped(*att)
	}
	action := req.Action
	if action == "skip" && task.project() {
		action = "edit_plan" // A skip changes the plan.
	}

	switch action {
	case "set_done_when", "propose_done_when":
		if err := task.editDoneWhen(req, actor, now); err != nil {
			mu.Unlock()
			return Task{}, err
		}
		dispatchAfter = task.State == TaskQueued
		events = append(events, taskEvent(scope, task, "task."+req.Action, actor, map[string]any{"plan_revision": task.PlanRevision}, now))

	case "request_evidence":
		previousOutcome := task.Outcome
		if err := task.requestEvidence(req.EvidenceRequests, stages, now); err != nil {
			mu.Unlock()
			return Task{}, err
		}
		dispatchAfter = task.State == TaskQueued
		events = append(events, taskEvent(scope, task, "evidence.requested", actor, map[string]any{"plan_revision": task.PlanRevision, "previous_outcome": previousOutcome}, now))
	case "start":
		if hasPendingDecision(task.Decisions, "plan_approval") {
			mu.Unlock()
			return Task{}, codedErr(ErrGatePending, "gate_pending", "plan approval required before starting", nil)
		}
		if task.State == TaskCanceled {
			mu.Unlock()
			return Task{}, codedErr(ErrControlConflict, "task_canceled", "cannot start a canceled task", nil)
		}
		task.State = TaskQueued
		task.StageID = findStageByKind(stages, StageInProgress, StageInProgress)
		events = append(events, taskEvent(scope, task, "task.started", actor, map[string]any{"stage_id": task.StageID}, now))
		dispatchAfter = true

	case "move":
		if strings.TrimSpace(req.StageID) == "" {
			mu.Unlock()
			return Task{}, codedErr(ErrInvalidInput, "invalid_request", "stage_id is required for move", nil)
		}
		if task.State == TaskCanceled {
			mu.Unlock()
			return Task{}, codedErr(ErrControlConflict, "task_canceled", "canceled is a terminal outcome separate from board columns", nil)
		}
		if !stageExists(stages, req.StageID) {
			mu.Unlock()
			return Task{}, codedErr(ErrInvalidInput, "unknown_stage", fmt.Sprintf("stage %q does not exist on this board/policy", req.StageID), nil)
		}
		targetKind := stageKindOf(stages, req.StageID)
		if (targetKind == StageInProgress || targetKind == StageReview || targetKind == StageDone) && hasPendingDecision(task.Decisions, "plan_approval") {
			mu.Unlock()
			return Task{}, codedErr(ErrGatePending, "gate_pending", "plan approval required before moving into execution", nil)
		}
		// Moving to Done ALWAYS enforces all applicable required gates (REQ-OR-05, AC-OR-13).
		if req.StageID == StageDone || targetKind == StageDone {
			if ok, reason, details := CheckRequiredGates(task, stages); !ok {
				mu.Unlock()
				return Task{}, codedErr(ErrGatePending, "gate_pending", reason, details)
			}
			if task.project() {
				finished := !slices.ContainsFunc(task.Plan.Nodes, func(n PlanNode) bool { return !n.State.IsTerminal() })
				if task.Pause != nil || !finished && !ownerAction(actor) {
					mu.Unlock()
					return Task{}, codedErr(ErrControlConflict, "not_finished", "the task is paused or still has work to do", nil)
				}
				if finished { // The same end as without the move: last review, delivery, report.
					more, ferr := s.finishTask(ctx, &task, "", latestCandidate(task.Plan), stages, &events, now)
					if ferr != nil {
						mu.Unlock()
						return Task{}, ferr
					}
					dispatchAfter = more
					break
				}
			}
			task.State = TaskDone
			task.markDone(now)
			if task.Outcome == "" {
				task.Outcome = "completed"
			}
		} else if targetKind == StageInProgress {
			task.State = TaskQueued
			dispatchAfter = true
		} else if targetKind == StageReview {
			task.State = TaskReviewing
		} else if targetKind == StageNeedYou {
			task.ReturnStageID = task.StageID
			task.State = TaskNeedsInput
		}
		oldStage := task.StageID
		task.StageID = req.StageID
		events = append(events, taskEvent(scope, task, "task.moved", actor, map[string]any{"from": oldStage, "to": req.StageID}, now))

	case "skip":
		if strings.TrimSpace(req.NodeID) == "" {
			mu.Unlock()
			return Task{}, codedErr(ErrInvalidInput, "invalid_request", "node_id is required for skip", nil)
		}
		if strings.TrimSpace(req.Reason) == "" {
			mu.Unlock()
			return Task{}, codedErr(ErrInvalidInput, "invalid_request", "skip requires a reason", nil)
		}
		idx := findNodeIndex(task.Plan.Nodes, req.NodeID)
		if idx < 0 {
			mu.Unlock()
			return Task{}, codedErr(ErrNotFound, "node_not_found", fmt.Sprintf("node %q not found", req.NodeID), nil)
		}
		node := &task.Plan.Nodes[idx]
		// A user-approved skip cannot implicitly waive required verification gates (REQ-OR-05, AC-OR-07)!
		for _, g := range node.Checks {
			if g.Required && (g.Kind == "agent_review" || g.Kind == "human_approval" || g.Kind == "automated_check") {
				if !gateSatisfied(task, node.ID, node.CandidateRef, g) {
					mu.Unlock()
					return Task{}, codedErr(ErrGatePending, "gate_pending", fmt.Sprintf("cannot skip %q: required verification %q cannot be waived", node.Title, g.Name), map[string]any{
						"node_id": node.ID,
						"gate_id": g.ID,
					})
				}
			}
		}
		node.State = NodeSkipped
		node.Reason = req.Reason
		node.RuleID = req.RuleID
		node.Actor = actor
		node.PlanRevision = task.PlanRevision
		node.At = now.Format(time.RFC3339)
		for i := range task.Attempts {
			att := &task.Attempts[i]
			if att.NodeID == node.ID && (att.State == "running" || att.State == "queued" || att.State == "canceling") {
				stopAttempt(att)
			}
		}
		task.dropStepQuestions(func(id string) bool { return id == node.ID })
		if task.State == TaskNeedsInput && !task.held() {
			task.State, task.Reason = TaskQueued, ""
			task.StageID, task.ReturnStageID = cmp.Or(task.ReturnStageID, findStageByKind(stages, StageInProgress, StageInProgress)), ""
		}
		events = append(events, taskEvent(scope, task, "node.skipped", actor, map[string]any{
			"node_id":       node.ID,
			"reason":        req.Reason,
			"rule_id":       req.RuleID,
			"plan_revision": task.PlanRevision,
		}, now))
		dispatchAfter = true

	case "revise_plan", "chat_revise", "edit_plan", "restore_plan":
		if task.State == TaskCanceled {
			mu.Unlock()
			return Task{}, codedErr(ErrControlConflict, "task_canceled", "cannot revise a canceled task", nil)
		}
		change, err := s.proposePlan(ctx, scope, task, actor, req, stages, now)
		if err != nil {
			mu.Unlock()
			return Task{}, err
		}
		if len(change.impact.NeedsOwner) > 0 {
			// The current plan goes on until the owner answers.
			task.askPlanChange(change, actor, "", req, &events, now)
			if d := task.blockingQuestion(); d != nil && slices.Contains([]TaskState{TaskRunning, TaskQueued, TaskReviewing}, task.State) {
				task.holdFor(stages, d.Reason)
			}
			break
		}
		for _, att := range s.applyPlanChange(&task, change, actor, req.Reason, stages, now, &events) {
			noteStopped(att)
		}
		if sentBack && task.State == TaskTodo {
			task.askPlanApproval(scope, stages, &events, now, "", 0)
		}
		if task.State == TaskRunning || task.State == TaskQueued || task.State == TaskReviewing {
			dispatchAfter = true
		}

	case "set_strategy":
		if err := s.setStrategy(ctx, &task, actor, req.Strategy, req.Workers, req.WorkersExact); err != nil {
			mu.Unlock()
			return Task{}, err
		}
		events = append(events, taskEvent(scope, task, "task.strategy_changed", actor, map[string]any{"strategy": task.Strategy, "workers": task.Workers, "workers_exact": task.WorkersExact}, now))
		dispatchAfter = task.State == TaskRunning || task.State == TaskQueued || task.State == TaskReviewing

	case "steer":
		attIdx := findTargetAttempt(task.Attempts, req.AttemptID, req.NodeID)
		if attIdx < 0 {
			mu.Unlock()
			return Task{}, codedErr(ErrNotFound, "attempt_not_found", "no active attempt found to steer", nil)
		}
		att := &task.Attempts[attIdx]
		if att.InputOwner == InputOwnerOwner {
			mu.Unlock()
			return Task{}, codedErr(ErrControlConflict, "control_conflict", "owner holds exclusive input control; give back before steering", map[string]any{"attempt_id": att.ID})
		}
		if n := findPlanNodeByID(task.Plan, att.NodeID); task.project() && n.SideEffectRisk && !ownerAction(actor) {
			mu.Unlock()
			return Task{}, codedErr(ErrForbidden, "owner_decides", "this step acts outside the project, so only the owner may tell it more", map[string]any{"node_id": n.ID})
		}
		if err := s.steerLiveAttempt(ctx, att.ID, req.Message); err != nil {
			mu.Unlock()
			return Task{}, err
		}
		events = append(events, taskEvent(scope, task, "attempt.steered", actor, map[string]any{"attempt_id": att.ID, "node_id": att.NodeID}, now))

	case "take_over":
		attIdx := findTargetAttempt(task.Attempts, req.AttemptID, req.NodeID)
		if attIdx < 0 {
			mu.Unlock()
			return Task{}, codedErr(ErrNotFound, "attempt_not_found", "no active attempt found to take over", nil)
		}
		att := &task.Attempts[attIdx]
		if err := s.takeOverLiveAttempt(ctx, att.ID); err != nil {
			mu.Unlock()
			return Task{}, err
		}
		att.InputOwner = InputOwnerOwner
		if nIdx := findNodeIndex(task.Plan.Nodes, att.NodeID); nIdx >= 0 {
			task.Plan.Nodes[nIdx].InputOwner = InputOwnerOwner
		}
		events = append(events, taskEvent(scope, task, "attempt.taken_over", actor, map[string]any{"attempt_id": att.ID, "node_id": att.NodeID}, now))

	case "give_back":
		attIdx := findTargetAttempt(task.Attempts, req.AttemptID, req.NodeID)
		if attIdx < 0 {
			mu.Unlock()
			return Task{}, codedErr(ErrNotFound, "attempt_not_found", "no active attempt found to give back", nil)
		}
		att := &task.Attempts[attIdx]
		if err := s.giveBackLiveAttempt(ctx, att.ID); err != nil {
			mu.Unlock()
			return Task{}, err
		}
		att.InputOwner = InputOwnerCoordinator
		att.ReconciliationStatus = "reconciled"
		// Reconcile manual edits made while owner had control (REQ-OR-26, AC-OR-12).
		if att.WorktreePath != "" && s.workspace != nil {
			newRef := s.workspace.HeadSHA(ctx, att.WorktreePath)
			if newRef != "" && newRef != att.CandidateRef {
				att.CandidateRef = newRef
				if nIdx := findNodeIndex(task.Plan.Nodes, att.NodeID); nIdx >= 0 {
					task.Plan.Nodes[nIdx].CandidateRef = newRef
				}
				InvalidateEvidenceForNode(&task, att.NodeID, now)
			}
		}
		if nIdx := findNodeIndex(task.Plan.Nodes, att.NodeID); nIdx >= 0 {
			task.Plan.Nodes[nIdx].InputOwner = InputOwnerCoordinator
		}
		events = append(events, taskEvent(scope, task, "attempt.given_back", actor, map[string]any{"attempt_id": att.ID, "node_id": att.NodeID, "candidate_ref": att.CandidateRef}, now))
		dispatchAfter = true

	case "stop_attempt":
		// Stop attempt terminates ONLY the target attempt; it does NOT cancel the task (REQ-OR-26, AC-OR-12).
		attIdx := findTargetAttempt(task.Attempts, req.AttemptID, req.NodeID)
		if attIdx < 0 {
			mu.Unlock()
			return Task{}, codedErr(ErrNotFound, "attempt_not_found", "no active attempt found to stop", nil)
		}
		att := &task.Attempts[attIdx]
		nodeSkipped := false
		if task.project() {
			att.stop(stoppedBy)
			noteStopped(*att)
			// Only the owner knows what a stopped external action did. That is asked
			// when the worker has ended.
			node := findPlanNodeByID(task.Plan, att.NodeID)
			nodeSkipped = node.SideEffectRisk && node.State == NodeRunning
		} else {
			stopAttempt(att)
		}
		if nIdx := findNodeIndex(task.Plan.Nodes, att.NodeID); nIdx >= 0 && !nodeSkipped {
			if task.Plan.Nodes[nIdx].State == NodeSkipped {
				nodeSkipped = true
			} else {
				// It waits for the owner, who can retry it or change the plan.
				task.Plan.Nodes[nIdx].State = NodeNeedsInput
				task.Plan.Nodes[nIdx].Reason = "attempt stopped by " + stoppedBy
			}
		}
		if !nodeSkipped {
			task.State = TaskNeedsInput
			task.ReturnStageID = task.StageID
			task.StageID = findStageByKind(stages, StageNeedYou, StageNeedYou)
			task.askStoppedStep(*att, ownerAction(actor), now)
		}
		events = append(events, taskEvent(scope, task, "attempt.stopped", actor, map[string]any{"attempt_id": att.ID, "node_id": att.NodeID}, now))

	case "retry":
		if task.State == TaskCanceled || task.State == TaskCanceling {
			mu.Unlock()
			return Task{}, codedErr(ErrControlConflict, "task_canceled", "never retry a canceled task", nil)
		}
		targetNode := req.NodeID
		if targetNode == "" {
			for _, n := range task.Plan.Nodes {
				if n.State == NodeFailed || n.State == NodeNeedsInput {
					targetNode = n.ID
					break
				}
			}
		}
		idx := findNodeIndex(task.Plan.Nodes, targetNode)
		if idx < 0 {
			mu.Unlock()
			return Task{}, codedErr(ErrNotFound, "node_not_found", "no retryable node found", nil)
		}
		node := &task.Plan.Nodes[idx]
		if nodeHasActiveAttempt(task.Attempts, node.ID) {
			mu.Unlock()
			return Task{}, codedErr(ErrControlConflict, "attempt_active", "this step still runs. Stop it first, or send it a message", map[string]any{"node_id": node.ID})
		}
		if d := task.ownerQuestionAbout(node.ID); d != nil && task.project() {
			if !ownerAction(actor) {
				mu.Unlock()
				return Task{}, codedErr(ErrForbidden, "owner_decides", "this step waits for the owner's answer. Give it with their own words", map[string]any{"node_id": node.ID, "decision_id": d.ID})
			}
			d.Actor = actor // The owner allows one more try.
		}
		if node.SideEffectRisk {
			mu.Unlock()
			return Task{}, codedErr(ErrControlConflict, "reconcile_required", "node carries external side-effect risk; reconcile before retrying", map[string]any{"node_id": node.ID})
		}
		if ownerAction(actor) {
			node.resetStrategy()
		}
		if req.ChoiceOverride != "" {
			if !ownerAction(actor) {
				if err := s.refusePaidAgent(ctx, stages, task, node.ID, req.ChoiceOverride); err != nil {
					mu.Unlock()
					return Task{}, err
				}
			}
			node.reassign(req.ChoiceOverride, stages)
		}
		if req.DeviceID != "" {
			node.DeviceID = req.DeviceID
		}
		note := strings.TrimSpace(req.Message)
		if note == "" {
			note = strings.TrimSpace(req.ChatInstruction)
		}
		if note == "" {
			note = strings.TrimSpace(req.Reason)
		}
		if note != "" {
			node.RetryNote = capRunes(RedactSensitive(note), 8000)
		}
		if node.Kind == "work" && node.CandidateRef != "" {
			node.ResumeRef = node.CandidateRef
		}
		if node.State == NodePassed {
			InvalidateEvidenceForNode(&task, node.ID, now)
		}
		node.State = NodePending
		node.Reason = ""
		task.dropStepQuestions(func(id string) bool { return id == node.ID })
		task.State = TaskQueued
		task.StageID = findStageByKind(stages, StageInProgress, StageInProgress)
		events = append(events, taskEvent(scope, task, "node.retried", actor, map[string]any{"node_id": node.ID}, now))
		dispatchAfter = true

	case "cancel":
		// Idempotent if already canceled (REQ-OR-07, AC-OR-05).
		if task.State == TaskCanceled {
			mu.Unlock()
			task.AllowedActions = s.computeAllowedActions(task)
			task.NormalizeSlices()
			return task, nil
		}
		// Fence all pending/queued work atomically, signal active local/remote attempts.
		remoteNodes := map[string]bool{}
		for i := range task.Attempts {
			att := &task.Attempts[i]
			if att.State == "running" || att.State == "queued" || att.State == "canceling" {
				if att.DeviceID != "" && att.DeviceID != s.LocalDeviceID() {
					att.State = "canceling"
					remoteCancels = append(remoteCancels, *att)
					remoteNodes[att.NodeID] = true
				} else {
					att.State = "canceled"
					att.EndedAt = &now
					cancelAttemptIDs = append(cancelAttemptIDs, att.ID)
				}
			}
		}
		for i := range task.Plan.Nodes {
			n := &task.Plan.Nodes[i]
			if !n.State.IsTerminal() {
				if remoteNodes[n.ID] {
					n.State = NodeCanceling
				} else {
					n.State = NodeCanceled
				}
				n.Reason = req.Reason
				if n.Reason == "" {
					n.Reason = "canceled by owner"
				}
			}
		}
		for i := range task.Decisions {
			if task.Decisions[i].open() {
				task.Decisions[i].Status = "invalidated"
			}
		}
		if len(remoteCancels) > 0 {
			// Retain last column and show canceling until remote peer reconnects & reconciles (AC-OR-20).
			task.State = TaskCanceling
			task.Reason = req.Reason
			if task.Reason == "" {
				task.Reason = waitingForLaptopCancel
			}
			events = append(events, taskEvent(scope, task, "task.canceling", actor, map[string]any{"reason": task.Reason}, now))
		} else {
			task.State = TaskCanceled
			task.Outcome = "canceled"
			task.Reason = req.Reason
			if task.Reason == "" {
				task.Reason = "canceled by owner"
			}
			events = append(events, taskEvent(scope, task, "task.canceled", actor, map[string]any{"reason": task.Reason}, now))
		}

	case "reopen":
		if task.State != TaskDone && task.State != TaskFailed {
			mu.Unlock()
			return Task{}, codedErr(ErrControlConflict, "cannot_reopen", fmt.Sprintf("cannot reopen task in state %s", task.State), nil)
		}
		var targets []string
		if req.NodeID != "" {
			if findNodeIndex(task.Plan.Nodes, req.NodeID) < 0 {
				mu.Unlock()
				return Task{}, codedErr(ErrNotFound, "node_not_found", fmt.Sprintf("node %q not found", req.NodeID), nil)
			}
			targets = []string{req.NodeID}
		} else {
			targets = reopenTargets(task.Plan)
		}
		priorOutcome := task.Outcome
		task.PlanRevision++
		task.Plan.Revision = task.PlanRevision
		allAffected := map[string]bool{}
		targetSet := map[string]bool{}
		for _, targetID := range targets {
			targetSet[targetID] = true
			allAffected[targetID] = true
			for _, desc := range InvalidateEvidenceForNode(&task, targetID, now) {
				allAffected[desc] = true
			}
		}
		// A repeated step must not accept the result of its earlier attempt.
		for i := range task.Attempts {
			if att := &task.Attempts[i]; allAffected[att.NodeID] && (att.State == "running" || att.State == "queued") {
				supersedeAttempt(att)
			}
		}
		carryActiveAttemptsPlanRevision(&task)
		for i := range task.Plan.Nodes {
			n := &task.Plan.Nodes[i]
			if !allAffected[n.ID] {
				continue
			}
			if n.State == NodeSkipped && !targetSet[n.ID] {
				continue
			}
			n.State = NodePending
			n.RetryCount = 0
			if ownerAction(actor) {
				n.resetStrategy()
			}
			if n.Kind == "work" && n.CandidateRef != "" {
				n.ResumeRef = n.CandidateRef
			}
			n.CandidateRef = ""
			n.WorktreePath = ""
			n.WorktreeBranch = ""
			n.TaskOwnedWorktree = false
			n.Outputs = nil
			if targetSet[n.ID] {
				n.Reason = ""
			}
		}
		task.reopenDoneWhen(allAffected, true)
		ts := now.UTC()
		for i := range task.Artifacts {
			a := &task.Artifacts[i]
			if a.Valid && (targetSet[a.ProducerNode] || a.Name == "verified_changes") {
				a.Valid = false
				a.InvalidatedAt = &ts
			}
		}
		for i := range task.Decisions {
			d := &task.Decisions[i]
			if d.open() || (d.Status == "resolved" && d.NodeID == "" && (d.Kind == "gate_approval" || d.Kind == "publish_approval")) {
				d.Status = "invalidated"
			}
		}
		task.Outcome = ""
		task.Reason = ""
		task.ReturnStageID = ""
		task.clearResult()
		task.ResultRepairs = 0
		task.CandidateWorktree = ""
		task.CandidateBranch = ""
		task.CandidateRef = ""
		task.ChangedFiles = nil
		task.ChangedAdded = 0
		task.ChangedDeleted = 0
		task.ReviewRound = 0
		task.Findings = nil
		task.PreviousCandidate = ""
		task.RepairCount = 0
		task.RepairPending = false
		task.ReopenReason = RedactSensitive(strings.TrimSpace(req.Reason))
		if task.Autonomy == AutonomyAskFirst || len(targets) == 0 {
			task.State = TaskTodo
			task.StageID = findStageByKind(stages, StageTodo, StageTodo)
		} else {
			task.State = TaskQueued
			task.StageID = findStageByKind(stages, StageInProgress, StageInProgress)
			dispatchAfter = true
		}
		events = append(events, taskEvent(scope, task, "task.reopened", actor, map[string]any{
			"prior_outcome": priorOutcome,
			"reason":        task.ReopenReason,
			"plan_revision": task.PlanRevision,
			"nodes":         targets,
		}, now))

	case "push_result":
		if !ownerAction(actor) {
			mu.Unlock()
			return Task{}, codedErr(ErrForbidden, "forbidden", "only the owner may push a result", nil)
		}
		var err error
		if dispatchAfter, err = s.pushNow(ctx, &task, actor, stages, &events, now); err != nil {
			mu.Unlock()
			return Task{}, err
		}

	case "use_result", "undo_result":
		if !ownerAction(actor) {
			mu.Unlock()
			return Task{}, codedErr(ErrForbidden, "forbidden", "only the owner may change what is in the project folder", nil)
		}
		var err error
		if req.Action == "undo_result" {
			err = s.undoResult(ctx, &task, actor, &events, now)
		} else {
			s.workFolderBack(ctx, &task)
			dispatchAfter, err = s.useResult(ctx, &task, actor, stages, &events, now)
		}
		if err != nil {
			mu.Unlock()
			return Task{}, err
		}

	case "record_artifact":
		if req.Artifact == nil || strings.TrimSpace(req.Artifact.Name) == "" {
			mu.Unlock()
			return Task{}, codedErr(ErrInvalidInput, "invalid_request", "artifact with name is required", nil)
		}
		if task.project() {
			art, dispatch := s.recordArtifact(ctx, &task, *req.Artifact, stages, now)
			dispatchAfter = dispatch && task.State.IsActive()
			events = append(events, taskEvent(scope, task, "artifact.recorded", actor, map[string]any{"artifact_id": art.ID, "name": art.Name, "version": art.Version}, now))
			break
		}
		art := *req.Artifact
		if art.ID == "" {
			art.ID = newID("art")
		}
		art.TaskID = task.ID
		art.ScopeKey = scope.Key()
		art.Valid = true
		art.CreatedAt = now
		// Supersede older versions of the same artifact and invalidate approvals bound to old asset (REQ-OR-13, AC-OR-10).
		maxVer := 0
		for i := range task.Artifacts {
			if task.Artifacts[i].Name == art.Name {
				if task.Artifacts[i].Version > maxVer {
					maxVer = task.Artifacts[i].Version
				}
				if task.Artifacts[i].Valid {
					task.Artifacts[i].Valid = false
					task.Artifacts[i].SupersededBy = art.ID
					task.Artifacts[i].InvalidatedAt = &now
				}
			}
		}
		art.Version = maxVer + 1
		task.Artifacts = append(task.Artifacts, art)
		if art.ProducerNode != "" {
			if idx := findNodeIndex(task.Plan.Nodes, art.ProducerNode); idx >= 0 && art.CandidateRef != "" {
				task.Plan.Nodes[idx].CandidateRef = art.CandidateRef
			}
			InvalidateEvidenceForNode(&task, art.ProducerNode, now)
		}
		// Replacing an approved asset invalidates prior approvals for it (AC-OR-10).
		if maxVer > 0 {
			for i := range task.Decisions {
				if task.Decisions[i].Status == "resolved" && (task.Decisions[i].Kind == "publish_approval" || task.Decisions[i].Kind == "gate_approval") {
					task.Decisions[i].Status = "invalidated"
				}
			}
		}
		events = append(events, taskEvent(scope, task, "artifact.recorded", actor, map[string]any{"artifact_id": art.ID, "name": art.Name, "version": art.Version}, now))

	case "restore_artifact":
		if !ownerAction(actor) {
			mu.Unlock()
			return Task{}, codedErr(ErrForbidden, "forbidden", "only the owner may restore an earlier version", nil)
		}
		if !task.project() || req.Artifact == nil || req.Artifact.ID == "" {
			mu.Unlock()
			return Task{}, codedErr(ErrInvalidInput, "invalid_request", "restore_artifact needs the id of a version of a project task", nil)
		}
		restored, dispatch, err := s.restoreArtifact(ctx, &task, req.Artifact.ID, stages, now)
		if err != nil {
			mu.Unlock()
			return Task{}, err
		}
		dispatchAfter = dispatch
		events = append(events, taskEvent(scope, task, "artifact.restored", actor, map[string]any{"artifact_id": restored.ID, "restored_from": req.Artifact.ID, "name": restored.Name, "version": restored.Version}, now))

	case "keep_workspace":
		if !ownerAction(actor) {
			mu.Unlock()
			return Task{}, codedErr(ErrForbidden, "forbidden", "only the owner may keep the work folders", nil)
		}
		if !task.canKeepWorkspace() {
			mu.Unlock()
			return Task{}, codedErr(ErrControlConflict, "already_cleaned", "The temporary files of this task are gone already.", nil)
		}
		task.KeepWorkspace = req.Keep == nil || *req.Keep
		events = append(events, taskEvent(scope, task, "task.keep_workspace", actor, map[string]any{"keep": task.KeepWorkspace}, now))

	case "follow_up":
		mu.Unlock()
		return Task{}, codedErr(ErrControlConflict, "not_done", "Only a project task that is done can have a follow-up. Change or retry this task instead.", nil)

	case "record_check":
		if req.Check == nil || strings.TrimSpace(req.Check.Name) == "" {
			mu.Unlock()
			return Task{}, codedErr(ErrInvalidInput, "invalid_request", "check with name is required", nil)
		}
		chk := *req.Check
		chk.Diagnostic = RedactSensitive(chk.Diagnostic)
		if chk.ID == "" {
			chk.ID = newID("chk")
		}
		chk.TaskID = task.ID
		chk.CreatedAt = now
		if chk.Reviewer == "" {
			chk.Reviewer = actor
		}
		// Enforce independent review: a worker's self-report cannot approve its own work (REQ-OR-12, AC-OR-08)!
		if chk.Kind == "agent_review" && chk.Status == "passed" {
			if idx := findNodeIndex(task.Plan.Nodes, chk.NodeID); idx >= 0 {
				if task.Plan.Nodes[idx].Assignee != "" && task.Plan.Nodes[idx].Assignee == chk.Reviewer {
					mu.Unlock()
					return Task{}, codedErr(ErrForbidden, "self_approval_forbidden", "a worker cannot approve its own work; independent reviewer required", map[string]any{"node_id": chk.NodeID, "assignee": task.Plan.Nodes[idx].Assignee})
				}
			}
		}
		task.Checks = append(task.Checks, chk)
		if chk.Status == "failed" && chk.NodeID != "" {
			InvalidateEvidenceForNode(&task, chk.NodeID, now)
			if idx := findNodeIndex(task.Plan.Nodes, chk.NodeID); idx >= 0 {
				task.Plan.Nodes[idx].State = NodeFailed
				task.Plan.Nodes[idx].Reason = chk.Diagnostic
			}
			task.State = TaskNeedsInput
			task.ReturnStageID = task.StageID
			task.StageID = findStageByKind(stages, StageNeedYou, StageNeedYou)
		}
		events = append(events, taskEvent(scope, task, "check.recorded", actor, map[string]any{"check_id": chk.ID, "status": chk.Status, "node_id": chk.NodeID}, now))

	case "git_commit":
		ctx = s.evidence.gitContext(ctx, task.ID)
		settings, _ := s.loadOrDefaultSettings(ctx, scope)
		isOwnerActor := actor == "owner" || strings.HasPrefix(actor, "owner:")
		if !settings.Git.AutoCommit && !isOwnerActor && !slices.Contains(req.CallerPermissions, "git.commit") {
			mu.Unlock()
			return Task{}, codedErr(ErrPermissionDenied, "forbidden", "explicit authority required for git commit", nil)
		}
		dir := task.Workspace
		if req.NodeID != "" {
			for i := len(task.Attempts) - 1; i >= 0; i-- {
				a := task.Attempts[i]
				if a.NodeID == req.NodeID && a.TaskOwnedWorktree && a.WorktreePath != "" {
					dir = a.WorktreePath
					break
				}
			}
		}
		if strings.TrimSpace(dir) == "" {
			mu.Unlock()
			return Task{}, codedErr(ErrInvalidInput, "missing_workspace", "task has no bound workspace for git commit", nil)
		}
		msg := req.CommitMessage
		if msg == "" {
			msg = "Lana task: " + task.Title
		}
		sha, err := s.workspace.CommitChanges(ctx, dir, msg)
		if err != nil {
			mu.Unlock()
			return Task{}, err
		}
		events = append(events, taskEvent(scope, task, "git.committed", actor, map[string]any{"candidate_ref": sha, "dir": dir}, now))

	case "git_integrate":
		settings, _ := s.loadOrDefaultSettings(ctx, scope)
		isOwnerActor := actor == "owner" || strings.HasPrefix(actor, "owner:")
		if settings.Git.RequireAuthority && !settings.Git.DirectIntegrate && !isOwnerActor && !slices.Contains(req.CallerPermissions, "git.integrate") {
			mu.Unlock()
			return Task{}, codedErr(ErrPermissionDenied, "forbidden", "explicit authority required for git integration", nil)
		}
		dir := task.Workspace
		if strings.TrimSpace(dir) == "" {
			mu.Unlock()
			return Task{}, codedErr(ErrInvalidInput, "missing_workspace", "task has no bound workspace for git integration", nil)
		}
		branch := ""
		if req.Meta != nil {
			branch = strings.TrimSpace(req.Meta["branch"])
		}
		if branch == "" && req.NodeID != "" {
			for i := len(task.Attempts) - 1; i >= 0; i-- {
				a := task.Attempts[i]
				if a.NodeID == req.NodeID && a.TaskOwnedWorktree {
					branch = a.WorktreeBranch
					break
				}
			}
		}
		sha, err := s.workspace.IntegrateWorktree(ctx, dir, branch, req.VerifyCommand)
		if err != nil {
			mu.Unlock()
			return Task{}, err
		}
		task.IntegratedRef = sha
		events = append(events, taskEvent(scope, task, "git.integrated", actor, map[string]any{"branch": branch, "candidate_ref": sha}, now))

	case "git_cleanup":
		settings, _ := s.loadOrDefaultSettings(ctx, scope)
		isOwnerActor := actor == "owner" || strings.HasPrefix(actor, "owner:")
		if settings.Git.RequireAuthority && !settings.Git.CleanupWorktrees && !isOwnerActor && !slices.Contains(req.CallerPermissions, "git.cleanup") {
			mu.Unlock()
			return Task{}, codedErr(ErrPermissionDenied, "forbidden", "explicit authority required for worktree cleanup", nil)
		}
		if strings.TrimSpace(task.Workspace) == "" {
			mu.Unlock()
			return Task{}, codedErr(ErrInvalidInput, "missing_workspace", "task has no bound workspace for worktree cleanup", nil)
		}
		wtPath := strings.TrimSpace(req.Meta["worktree_path"])
		taskOwned, integrated := false, false
		for _, a := range task.Attempts {
			if !a.TaskOwnedWorktree || a.WorktreePath == "" || (wtPath != "" && a.WorktreePath != wtPath) || (req.NodeID != "" && a.NodeID != req.NodeID) {
				continue
			}
			wtPath = a.WorktreePath
			taskOwned = true
			// The worktree may have gained new commits since integration.
			if task.IntegratedRef != "" {
				head := s.workspace.CommitSHA(ctx, wtPath)
				_, err := s.workspace.gitCmd(ctx, s.workspace.store(ctx, task.Workspace), "merge-base", "--is-ancestor", head, task.IntegratedRef)
				integrated = err == nil
			}
			break
		}
		if err := s.workspace.CleanupWorktree(ctx, s.workspace.store(ctx, task.Workspace), wtPath, taskOwned, integrated); err != nil {
			mu.Unlock()
			return Task{}, err
		}
		events = append(events, taskEvent(scope, task, "git.worktree_cleaned", actor, map[string]any{"worktree_path": wtPath}, now))

	case "set_priority":
		if err := task.setPriority(req.Priority); err != nil {
			mu.Unlock()
			return Task{}, err
		}
		dispatchAfter = task.State.IsActive()
		events = append(events, taskEvent(scope, task, "task.priority_changed", actor, map[string]any{"priority": task.Priority}, now))

	case "set_questions":
		settings, serr := s.loadOrDefaultSettings(ctx, scope)
		if serr == nil {
			serr = s.setQuestions(ctx, &task, req.Questions, settings)
		}
		if serr != nil {
			mu.Unlock()
			return Task{}, serr
		}
		events = append(events, taskEvent(scope, task, "task.questions_changed", actor, map[string]any{"questions": task.Questions}, now))
		dispatchAfter = true

	case "pause", "resume":
		if !task.project() {
			mu.Unlock()
			return Task{}, codedErr(ErrInvalidInput, "unknown_action", "only a Project task can be paused", nil)
		}
		if req.Action == "pause" {
			stopping, perr := task.pause(actor, strings.TrimSpace(req.Reason), &events, now)
			if perr != nil {
				mu.Unlock()
				return Task{}, perr
			}
			pausedAttempts = stopping
		} else if task.Pause != nil {
			task.Pause = nil
			events = append(events, taskEvent(scope, task, "task.resumed", actor, nil, now))
			dispatchAfter = true
			if len(task.Plan.Nodes) > 0 && !slices.ContainsFunc(task.Plan.Nodes, func(n PlanNode) bool { return !n.State.IsTerminal() }) {
				// The last result came during the pause, so only the ending is left.
				more, ferr := s.finishTask(ctx, &task, "", latestCandidate(task.Plan), stages, &events, now)
				if ferr != nil {
					mu.Unlock()
					return Task{}, ferr
				}
				dispatchAfter = more
			}
		}

	default:
		mu.Unlock()
		return Task{}, codedErr(ErrInvalidInput, "unknown_action", fmt.Sprintf("unsupported task action %q", req.Action), nil)
	}

	task.syncQuestions(stages, now)
	// A question that no longer fits is gone, and its step asks again right away.
	dispatchAfter = dispatchAfter || waited && task.project() && (task.State == TaskQueued || task.State == TaskRunning)
	task.trackUsage()
	task.Revision++
	task.UpdatedAt = now
	task.Progress = ComputeProgress(task.Plan)
	task.AllowedActions = s.computeAllowedActions(task)
	task.NormalizeSlices()

	var cmd *CommandRecord
	if req.CommandID != "" {
		respBytes, _ := json.Marshal(task)
		cmd = &CommandRecord{
			ScopeKey:    scope.Key(),
			CommandID:   req.CommandID,
			Actor:       actor,
			PayloadHash: payloadHash,
			StatusCode:  200,
			Response:    respBytes,
			CreatedAt:   now,
		}
	}
	cursor, err := s.store.SaveTask(ctx, task, prevRev, events, cmd)
	mu.Unlock()
	if err != nil {
		return Task{}, err
	}
	task.Cursor = cursor

	if req.PreviewID != "" {
		_ = s.store.DeletePreview(ctx, scope.Key(), req.PreviewID)
	}

	if req.Action == "request_evidence" {
		s.notifyEvidence(ctx, task, len(req.EvidenceRequests))
	}
	s.stopForPause(scope, task.ID, pausedAttempts)
	// Signal live local & remote attempts outside the scope lock.
	task = s.signalStopped(ctx, scope, task, cancelAttemptIDs, remoteCancels)

	if task.State == TaskDone {
		s.maybeCaptureProjectLearning(ctx, task)
	}
	if dispatchAfter && !s.disableAutoExec {
		s.DispatchReadyNodes(ctx, scope, task.ID)
		if latest, err := s.GetTask(ctx, scope, task.ID); err == nil {
			task = latest
		}
	}
	return task, nil
}

// signalStopped tells the local and remote workers of ended attempts to stop.
func (s *Service) signalStopped(ctx context.Context, scope Scope, task Task, ids []string, remote []Attempt) Task {
	if task.project() && task.State != TaskCanceling && task.State != TaskCanceled {
		return s.endStopped(ctx, task, ids)
	}
	for _, attID := range ids {
		s.stopLiveAttempt(ctx, attID)
		s.evidence.cleanupAttempt(task.ID, attID)
	}
	for _, ratt := range remote {
		if latest, err := s.ReconcileRemoteAttempt(ctx, scope, task.ID, ratt.ID); err == nil {
			task = latest
		}
	}
	return task
}

// ResolveDecision resolves a pending decision ONCE across both Projects and
// Workbench views, enforcing candidate ref binding and concurrency safety
// (REQ-OR-26, AC-OR-11).
func (s *Service) ResolveDecision(ctx context.Context, scope Scope, taskID, actor string, req ResolveDecisionRequest) (Task, error) {
	if err := s.verifyScope(ctx, scope); err != nil {
		return Task{}, err
	}
	if actor == "" {
		actor = "owner"
	}
	if strings.TrimSpace(req.DecisionID) == "" || strings.TrimSpace(req.Response) == "" {
		return Task{}, codedErr(ErrInvalidInput, "invalid_request", "decision_id and response are required", nil)
	}

	mu := s.scopeMutex(scope.Key())
	mu.Lock()

	payloadHash := hashPayload(req)
	if req.CommandID != "" {
		if rec, found, err := s.store.GetCommand(ctx, scope.Key(), req.CommandID); err != nil {
			mu.Unlock()
			return Task{}, err
		} else if found {
			mu.Unlock()
			if rec.Actor != actor {
				return Task{}, codedErr(ErrForbidden, "forbidden", "command_id belongs to another actor", nil)
			}
			if rec.PayloadHash != payloadHash {
				return Task{}, codedErr(ErrCommandConflict, "command_conflict", "command_id already used with different payload", nil)
			}
			var saved Task
			if json.Unmarshal(rec.Response, &saved) == nil {
				return saved, nil
			}
		}
	}

	task, err := s.store.GetTask(ctx, scope.Key(), taskID)
	if err != nil {
		mu.Unlock()
		return Task{}, err
	}
	if req.ExpectedRevision > 0 && task.Revision != req.ExpectedRevision {
		mu.Unlock()
		return Task{}, codedErr(ErrStaleRevision, "stale_revision", fmt.Sprintf("task revision %d does not match expected %d", task.Revision, req.ExpectedRevision), map[string]any{"current_revision": task.Revision})
	}

	decIdx := -1
	for i := range task.Decisions {
		if task.Decisions[i].ID == req.DecisionID {
			decIdx = i
			break
		}
	}
	if decIdx < 0 {
		mu.Unlock()
		return Task{}, codedErr(ErrNotFound, "decision_not_found", fmt.Sprintf("decision %q not found", req.DecisionID), nil)
	}
	dec := &task.Decisions[decIdx]
	if !dec.open() {
		mu.Unlock()
		return Task{}, codedErr(ErrAlreadyResolved, "already_resolved", fmt.Sprintf("decision %q was already %s", dec.ID, dec.Status), map[string]any{"status": dec.Status, "resolution": dec.Resolution})
	}
	if dec.CandidateRef != "" && req.CandidateRef != "" && dec.CandidateRef != req.CandidateRef {
		mu.Unlock()
		return Task{}, codedErr(ErrStaleRevision, "stale_candidate", "candidate version changed since this decision was requested", map[string]any{
			"expected_candidate": dec.CandidateRef,
			"provided_candidate": req.CandidateRef,
		})
	}
	if len(dec.Choices) > 0 && dec.Kind != workerQuestion && !slices.Contains(dec.Choices, req.Response) {
		mu.Unlock()
		return Task{}, codedErr(ErrInvalidInput, "invalid_choice", fmt.Sprintf("response %q is not in allowed choices %v", req.Response, dec.Choices), nil)
	}
	ownerOnly := dec.Kind == "plan_approval" || dec.Kind == "gate_approval" || dec.Kind == "publish_approval" || dec.Kind == "reconcile_uncertain" ||
		dec.Kind == workerQuestion || dec.Kind == stageAssignment || dec.Kind == planChangeKind || dec.Kind == resultApproval || dec.Kind == pushApproval || req.Response == "save" || req.Response == "keep"
	// The owner's linked laptops may answer a plan approval and a question of a
	// worker, no other owner decision.
	linkedPlan := (dec.Kind == "plan_approval" || dec.Kind == workerQuestion) && strings.HasPrefix(actor, "peer:")
	if (ownerOnly || req.Response == "waive" || req.Response == "accept") && !ownerAction(actor) && !linkedPlan {
		mu.Unlock()
		return Task{}, codedErr(ErrForbidden, "forbidden", fmt.Sprintf("only the owner may %s a decision", req.Response), nil)
	}

	if dec.Kind == quotaDecision && req.Response == "reassign" && req.ChoiceOverride == "" {
		mu.Unlock()
		return Task{}, codedErr(ErrInvalidInput, "choice_required", "name the agent that takes the step over", nil)
	}

	stages, _, _ := s.resolveStagesForScope(ctx, scope, task.BoardID)
	if req.Response == "reassign" && !ownerAction(actor) {
		if err := s.refusePaidAgent(ctx, stages, task, dec.NodeID, req.ChoiceOverride); err != nil {
			mu.Unlock()
			return Task{}, err
		}
	}

	now := s.now().UTC()
	dec.Status = "resolved"
	dec.Resolution = req.Response
	dec.Actor = actor
	dec.Comment = req.Comment
	dec.ResolvedAt = &now
	task.dropReviewQuestions(dec.NodeID)

	prevRev := task.Revision
	dispatchAfter := false
	events := []Event{
		taskEvent(scope, task, "decision.resolved", actor, map[string]any{
			"decision_id": dec.ID,
			"kind":        dec.Kind,
			"response":    req.Response,
		}, now),
	}

	var confirmed *Attempt
	response := req.Response
	if handled, dispatch, err := s.resolveDoneWhen(ctx, &task, dec, actor, stages, &events, now); handled {
		if err != nil {
			mu.Unlock()
			return Task{}, err
		}
		dispatchAfter = dispatch
		response = ""
		if last := len(task.Attempts) - 1; req.Response == "give_back" && task.State == TaskRunning && last >= 0 {
			confirmed = &task.Attempts[last]
		}
	}
	if dec.Kind == workerQuestion {
		// The answer is a text of its own, also when it reads like "cancel".
		task.resolveQuestion(dec, actor, capRunes(RedactSensitive(strings.TrimSpace(req.Response)), 4000), stages, &events, now)
		dispatchAfter = true
		response = ""
	}
	var stoppedIDs []string
	var stoppedRemote []Attempt
	if dec.Kind == planChangeKind {
		dispatch, stopped, err := s.resolvePlanChange(ctx, &task, decIdx, actor, req.Response, req.planOnly, stages, &events, now)
		if err != nil {
			mu.Unlock()
			return Task{}, err
		}
		for _, a := range stopped {
			stoppedIDs = append(stoppedIDs, a.ID)
			if a.DeviceID != "" && a.DeviceID != s.LocalDeviceID() {
				stoppedRemote = append(stoppedRemote, a)
			}
		}
		dispatchAfter, response = dispatch, ""
	}
	if dec.Kind == stepStopped && response == "retry" && strings.TrimSpace(req.Comment) != "" {
		response = "reject" // It goes on with the owner's note.
	}
	switch response {
	case "assign":
		if err := s.assignStages(ctx, &task, dec, req.Assignments, actor, stages, &events, now); err != nil {
			mu.Unlock()
			return Task{}, err
		}
		dispatchAfter = true
	case "waive":
		dispatch, err := s.waiveEvidence(ctx, &task, *dec, stages, &events, now)
		if err != nil {
			mu.Unlock()
			return Task{}, err
		}
		dispatchAfter = dispatch
	case "cancel":
		// The answer is saved first. The cancel itself follows below, as from
		// the task menu, so that it also stops the steps that still run.

	case "close":
		if dec.Kind == "no_applicable_steps" {
			task.State = TaskDone
			task.markDone(now)
			task.StageID = findStageByKind(stages, StageDone, StageDone)
			task.Outcome = "closed_no_applicable_steps"
		}

	case "repair":
		if dec.Kind != gitIntegration || dec.Action != "resolve_result_conflict" {
			mu.Unlock()
			return Task{}, codedErr(ErrInvalidInput, "invalid_choice", "this decision has no conflict to repair", nil)
		}
		task.ResultRepairs = 0
		dispatch, err := s.finishTask(ctx, &task, dec.NodeID, dec.CandidateRef, stages, &events, now)
		if err != nil {
			mu.Unlock()
			return Task{}, err
		}
		dispatchAfter = dispatch

	case "approve", "continue", "retry", "reassign", "save", "keep":
		s.ownerRetries(&task, dec, actor)
		// A linked laptop and an answer in a chat approve the plan only.
		if yes := response == "approve" && (dec.Kind == "plan_approval" || dec.Kind == "publish_approval") || response == "retry" && dec.Kind == "reconcile_uncertain"; yes && ownerAction(actor) && !req.planOnly {
			task.allowShown(*dec)
		}
		kept := response == "approve" && dec.Kind == "reconcile_uncertain" && task.keepExternal(*dec)
		if response == "approve" && dec.Kind == "reconcile_uncertain" && !kept {
			idx := findNodeIndex(task.Plan.Nodes, dec.NodeID)
			for i := range task.Attempts {
				a := &task.Attempts[i]
				if a.ID == dec.AttemptID && a.NodeID == dec.NodeID && a.State == "uncertain" && (task.project() || a.PlanRevision == task.PlanRevision) {
					confirmed = a
					a.PlanRevision = task.PlanRevision // Other branches may have changed the plan meanwhile.
					break
				}
			}
			if confirmed == nil || idx < 0 {
				mu.Unlock()
				return Task{}, codedErr(ErrControlConflict, "stale_attempt", "uncertain attempt is no longer current", nil)
			}
			// Resume the original attempt at verification, without starting its executor again.
			confirmed.State = "running"
			confirmed.ReconciliationStatus = "reconciled"
			task.Plan.Nodes[idx].State = NodeRunning
			task.Plan.Nodes[idx].Reason = ""
			task.State = TaskRunning
			task.StageID = task.ReturnStageID
			task.ReturnStageID = ""
			task.Reason = ""
			break
		}
		if dec.Kind == dependencyLost {
			lost := lostDependencies(task, s.scopeTasks(ctx, scope))
			task.DependsOnTasks = slices.DeleteFunc(task.DependsOnTasks, func(id string) bool { return slices.Contains(lost, id) })
		}
		// These decisions come after the last step, so only the ending runs again.
		finishOnly := kept || dec.Kind == "publish_approval" || dec.Kind == "gate_approval" || dec.Kind == gitIntegration || dec.Kind == resultApproval || dec.Kind == pushApproval
		if dec.NodeID != "" {
			if nIdx := findNodeIndex(task.Plan.Nodes, dec.NodeID); nIdx >= 0 {
				if req.Response == "reassign" && req.ChoiceOverride != "" {
					task.Plan.Nodes[nIdx].reassign(req.ChoiceOverride, stages)
				}
				if finishOnly {
					// Every step is done; do not reset completed work.
				} else {
					n := &task.Plan.Nodes[nIdx]
					n.State = NodePending
					n.Reason = ""
					if ownerAction(actor) && (response == "retry" || response == "reassign") {
						n.resetStrategy()
					}
				}
			}
		}
		if task.ReturnStageID != "" && stageExists(stages, task.ReturnStageID) {
			task.StageID = task.ReturnStageID
			task.ReturnStageID = ""
		} else {
			task.StageID = findStageByKind(stages, StageInProgress, StageInProgress)
		}
		if finishOnly {
			dispatch, err := s.finishTask(ctx, &task, dec.NodeID, dec.CandidateRef, stages, &events, now)
			if err != nil {
				mu.Unlock()
				return Task{}, err
			}
			dispatchAfter = dispatch
		} else {
			task.State = TaskQueued
			task.Reason = ""
			dispatchAfter = true
		}

	case "wait":
		// Owner chose to wait for a pinned unavailable tool/account (Item 3).
		// Keep task queued/waiting explicitly with a clear waiting reason so the
		// periodic scheduler can retry once the tool/account returns.
		if dec.NodeID != "" {
			if nIdx := findNodeIndex(task.Plan.Nodes, dec.NodeID); nIdx >= 0 {
				task.Plan.Nodes[nIdx].State = NodeQueued
				task.Plan.Nodes[nIdx].Reason = "waiting for pinned tool or account to become available"
			}
		}
		task.State = TaskQueued
		task.Reason = "waiting for pinned tool or account to become available"
		if task.ReturnStageID != "" && stageExists(stages, task.ReturnStageID) {
			task.StageID = task.ReturnStageID
			task.ReturnStageID = ""
		}
		events = append(events, taskEvent(scope, task, "decision.wait_recorded", actor, map[string]any{
			"decision_id": dec.ID,
			"node_id":     dec.NodeID,
			"reason":      task.Reason,
		}, now))

	case "sign_in":
		// Owner chose sign_in for a signed-out pinned account (Item 3).
		// Emit an explicit sign-in event and create a follow-up resume decision
		// so the task is actionable once sign-in completes.
		if dec.NodeID != "" {
			if nIdx := findNodeIndex(task.Plan.Nodes, dec.NodeID); nIdx >= 0 {
				task.Plan.Nodes[nIdx].State = NodeNeedsInput
				task.Plan.Nodes[nIdx].Reason = "awaiting sign-in for pinned account"
			}
		}
		task.State = TaskNeedsInput
		task.Reason = "awaiting sign-in for pinned account; retry once signed in"
		followDec := Decision{
			ID:        newID("dec"),
			TaskID:    task.ID,
			NodeID:    dec.NodeID,
			Kind:      "tool_unavailable",
			Action:    "resume_after_sign_in",
			Reason:    "Confirm once account sign-in is complete to resume",
			Choices:   []string{"retry", "reassign", "cancel"},
			Status:    "pending",
			CreatedAt: now,
		}
		task.Decisions = append(task.Decisions, followDec)
		events = append(events, taskEvent(scope, task, "account.sign_in_requested", actor, map[string]any{
			"decision_id":          dec.ID,
			"followup_decision_id": followDec.ID,
			"node_id":              dec.NodeID,
		}, now))

	case "revise_plan":
		if dec.Kind == "plan_approval" && task.replan(req.Comment) {
			// The lead changes its plan and the owner gets it for approval again.
			if task.ReturnStageID != "" && stageExists(stages, task.ReturnStageID) {
				task.StageID = task.ReturnStageID
			}
			task.ReturnStageID = ""
			events = append(events, taskEvent(scope, task, "plan.revision_requested", actor, map[string]any{
				"decision_id": dec.ID,
			}, now))
			dispatchAfter = true
			break
		}
		// Owner chose revise_plan (e.g. from no_applicable_steps) -> move task
		// back to Todo so a revised plan can be submitted cleanly (Item 3).
		task.State = TaskTodo
		task.StageID = findStageByKind(stages, StageTodo, StageTodo)
		task.ReturnStageID = ""
		task.Reason = "awaiting revised plan from owner"
		events = append(events, taskEvent(scope, task, "plan.revision_requested", actor, map[string]any{
			"decision_id": dec.ID,
		}, now))

	case "reject":
		if dec.Kind == resultApproval {
			note := strings.TrimSpace(req.Comment)
			if !task.reworkResult(s.workspace.commitOf(ctx, s.workspace.store(ctx, task.Workspace), dec.CandidateRef), note, nil, now) {
				mu.Unlock()
				return Task{}, codedErr(ErrControlConflict, "cannot_rework", "This task has no step that can change the result. Reopen it with a new plan.", nil)
			}
			dispatchAfter = true
			break
		}
		if nIdx := findNodeIndex(task.Plan.Nodes, dec.NodeID); nIdx >= 0 && dec.Kind == stepStopped {
			n, note := &task.Plan.Nodes[nIdx], req.Comment
			if n.RetryNote != "" { // The stopped run did not finish this wish.
				note = n.RetryNote + "\n\n" + note
			}
			task.reworkStep(n, note, now)
			events = append(events, taskEvent(scope, task, "node.retried", actor, map[string]any{"node_id": dec.NodeID}, now))
			dispatchAfter = true
			break
		}
		if nIdx := findNodeIndex(task.Plan.Nodes, dec.NodeID); nIdx >= 0 && dec.Kind == "gate_approval" && task.Plan.Nodes[nIdx].Kind == "work" {
			// "Request changes" sends the step back instead of ending the task.
			if _, own := task.unapproved(task.Plan.Nodes[nIdx]); own {
				task.reworkStep(&task.Plan.Nodes[nIdx], req.Comment, now)
				events = append(events, taskEvent(scope, task, "node.retried", actor, map[string]any{"node_id": dec.NodeID}, now))
				dispatchAfter = true
				break
			}
		}
		if dec.NodeID != "" {
			if nIdx := findNodeIndex(task.Plan.Nodes, dec.NodeID); nIdx >= 0 {
				task.Plan.Nodes[nIdx].State = NodeFailed
				task.Plan.Nodes[nIdx].Reason = "rejected by owner: " + req.Comment
			}
			InvalidateEvidenceForNode(&task, dec.NodeID, now)
		}
		task.State = TaskFailed
		task.Reason = "rejected by owner"
	}

	task.syncQuestions(stages, now)
	task.Revision++
	task.UpdatedAt = now
	task.Progress = ComputeProgress(task.Plan)
	task.AllowedActions = s.computeAllowedActions(task)
	task.NormalizeSlices()

	var cmd *CommandRecord
	if req.CommandID != "" {
		respBytes, _ := json.Marshal(task)
		cmd = &CommandRecord{
			ScopeKey:    scope.Key(),
			CommandID:   req.CommandID,
			Actor:       actor,
			PayloadHash: payloadHash,
			StatusCode:  200,
			Response:    respBytes,
			CreatedAt:   now,
		}
	}
	cursor, err := s.store.SaveTask(ctx, task, prevRev, events, cmd)
	mu.Unlock()
	if err != nil {
		return Task{}, err
	}
	task.Cursor = cursor
	task = s.signalStopped(ctx, scope, task, stoppedIDs, stoppedRemote)

	if response == "cancel" {
		return s.PerformTaskAction(ctx, scope, taskID, actor, TaskActionRequest{Action: "cancel"})
	}
	if confirmed != nil {
		a := confirmed
		node := task.Plan.Nodes[findNodeIndex(task.Plan.Nodes, a.NodeID)]
		alloc := WorktreeAllocation{WorkspacePath: task.Workspace, WorktreePath: a.WorktreePath, Branch: a.WorktreeBranch, BaseRef: a.BaseRef, StartRef: a.StartRef, TaskOwned: a.TaskOwnedWorktree, Isolated: a.TaskOwnedWorktree, IsGit: a.TaskOwnedWorktree || s.workspace.CommitSHA(ctx, a.WorktreePath) != ""}
		status := ExecutionStatus{State: "completed", Summary: "Effect confirmed by " + actor, CandidateRef: a.CandidateRef, ChangedFiles: a.ChangedFiles}
		if a.Executor == ownerExecutor {
			status.Summary = "The owner changed the files."
			node.ScopePaths = nil // The owner may change any file.
		}
		status.confirmed = task.project() && node.SideEffectRisk && dec.Kind == "reconcile_uncertain"
		s.verifyAndCompleteAttempt(scope, taskID, a.ID, node, a.ReusedSourceSession, status, ExecutionHandle{ExternalSessionID: a.ExternalSessionID}, alloc, a.AdoptedBaseline, a.HasAdoptedBaseline)
		return s.GetTask(ctx, scope, taskID)
	}
	if task.State == TaskDone {
		s.maybeCaptureProjectLearning(ctx, task)
	}
	if dispatchAfter && !s.disableAutoExec {
		s.DispatchReadyNodes(ctx, scope, task.ID)
		if latest, err := s.GetTask(ctx, scope, task.ID); err == nil {
			task = latest
		}
	}
	return task, nil
}

// ListEvents returns deduplicated per-scope events strictly after cursor.
func (s *Service) ListEvents(ctx context.Context, scope Scope, after int64, limit int) (events []Event, cursor int64, expired bool, err error) {
	if err := s.verifyScope(ctx, scope); err != nil {
		return nil, 0, false, err
	}
	events, cursor, expired, err = s.store.ListEvents(ctx, scope.Key(), after, limit)
	if err != nil {
		return nil, 0, false, err
	}
	// Deduplicate by event ID preserving order.
	seen := make(map[string]bool, len(events))
	out := make([]Event, 0, len(events))
	for _, ev := range events {
		if seen[ev.ID] {
			continue
		}
		seen[ev.ID] = true
		out = append(out, ev)
	}
	return out, cursor, expired, nil
}

func (s *Service) computeAllowedActions(t Task) []string {
	actions := make([]string, 0, 8)
	if t.State == TaskCanceled {
		return actions
	}
	actions = append(actions, "request_evidence")
	if t.canKeepWorkspace() {
		actions = append(actions, "keep_workspace")
	}
	if s.canRestore(t) {
		actions = append(actions, "restore_artifact")
	}
	if t.State == TaskDone || t.State == TaskFailed {
		actions = append(actions, "reopen")
		if t.State == TaskDone && t.project() {
			actions = append(actions, "follow_up")
		}
		if t.State == TaskFailed {
			actions = append(actions, "retry", "cancel")
		}
		if t.canUseResult() {
			actions = append(actions, "use_result")
		}
		if t.State == TaskDone && t.IntegratedRef != "" {
			actions = append(actions, "undo_result")
		}
		if t.canPush() {
			actions = append(actions, "push_result")
		}
		return actions
	}
	if t.State == TaskTodo {
		actions = append(actions, "start")
	}
	actions = append(actions, "set_done_when", "propose_done_when", "move", "revise_plan", "skip", "cancel")
	if t.project() && t.State != TaskTodo && t.State != TaskCanceling {
		if t.Pause == nil {
			actions = append(actions, "pause")
		} else {
			actions = append(actions, "resume")
		}
	}
	if t.project() {
		actions = append(actions, "set_priority")
	}
	if t.project() {
		actions = append(actions, "edit_plan", "set_strategy")
		if len(t.PlanHistory) > 0 {
			actions = append(actions, "restore_plan")
		}
	}

	hasLiveRunning := false
	hasOwnerControl := false
	supportsSteer := false
	supportsTakeOver := false
	supportsStop := false
	s.liveMu.Lock()
	for _, att := range t.Attempts {
		if att.State != "running" {
			continue
		}
		live := s.liveAttempts[att.ID]
		isRemote := att.DeviceID != "" && att.DeviceID != s.LocalDeviceID()
		if live == nil && !isRemote {
			// Attempt is not currently live on this daemon (e.g. disconnected or
			// awaiting reconciliation): do NOT advertise steer/take_over/give_back!
			continue
		}
		hasLiveRunning = true
		if att.InputOwner == InputOwnerOwner {
			hasOwnerControl = true
		}
		if live != nil {
			caps := live.adapter.Capabilities()
			interactive := true
			if cli, ok := live.adapter.(*BuiltinCLIAdapter); ok {
				interactive = live.handle.Reused && cli.HasPaneControl()
			}
			if interactive {
				supportsSteer = supportsSteer || caps.Steer
				supportsTakeOver = supportsTakeOver || caps.ExclusiveInput
			}
			supportsStop = supportsStop || caps.Stop
		} else if isRemote {
			supportsStop = true
		}
	}
	s.liveMu.Unlock()
	if hasLiveRunning {
		if supportsSteer && !hasOwnerControl {
			actions = append(actions, "steer")
		}
		if supportsTakeOver {
			if hasOwnerControl {
				actions = append(actions, "give_back")
			} else {
				actions = append(actions, "take_over")
			}
		}
		if supportsStop {
			actions = append(actions, "stop_attempt")
		}
	}
	for _, n := range t.Plan.Nodes {
		if n.State == NodeFailed || n.State == NodeNeedsInput {
			actions = append(actions, "retry")
			break
		}
	}
	return actions
}

func findNodeIndex(nodes []PlanNode, id string) int {
	for i := range nodes {
		if nodes[i].ID == id {
			return i
		}
	}
	return -1
}

func findTargetAttempt(attempts []Attempt, attemptID, nodeID string) int {
	if attemptID != "" {
		for i := len(attempts) - 1; i >= 0; i-- {
			if attempts[i].ID == attemptID {
				return i
			}
		}
		return -1
	}
	for i := len(attempts) - 1; i >= 0; i-- {
		if attempts[i].State == "running" && (nodeID == "" || attempts[i].NodeID == nodeID) {
			return i
		}
	}
	return -1
}

func findStageByKind(stages []Stage, kind, fallback string) string {
	for _, st := range stages {
		if st.Kind == kind || st.ID == kind {
			return st.ID
		}
	}
	if len(stages) > 0 && fallback == "" {
		return stages[0].ID
	}
	return fallback
}

func stageExists(stages []Stage, id string) bool {
	for _, st := range stages {
		if st.ID == id {
			return true
		}
	}
	return false
}

func stageKindOf(stages []Stage, id string) string {
	for _, st := range stages {
		if st.ID == id {
			return st.Kind
		}
	}
	return ""
}

func taskEvent(scope Scope, task Task, typ, actor string, data map[string]any, at time.Time) Event {
	return Event{
		ID:        newID("ev"),
		ScopeKey:  scope.Key(),
		TaskID:    task.ID,
		BoardID:   task.BoardID,
		Type:      typ,
		Actor:     actor,
		Revision:  task.Revision + 1,
		Data:      data,
		CreatedAt: at,
	}
}

func applyChatGraphEdit(plan Plan, targetNodeID, instruction, reviewer string) Plan {
	next := cloneJSON(plan)
	lower := strings.ToLower(instruction)
	if strings.Contains(lower, "parallel") && (strings.Contains(lower, "check") || strings.Contains(lower, "test")) {
		newID := fmt.Sprintf("check_%d", len(next.Nodes)+1)
		title := firstLine(instruction, 64)
		var deps []string
		if targetNodeID != "" {
			if idx := findNodeIndex(next.Nodes, targetNodeID); idx >= 0 {
				deps = slices.Clone(next.Nodes[idx].DependsOn)
			}
		}
		if deps == nil {
			deps = []string{}
		}
		next.Nodes = append(next.Nodes, PlanNode{
			ID:        newID,
			Title:     title,
			Kind:      "check",
			StageID:   StageReview,
			State:     NodePending,
			Assignee:  reviewer,
			Role:      RoleReviewer,
			DependsOn: deps,
		})
		for _, dep := range deps {
			next.Edges = append(next.Edges, PlanEdge{From: dep, To: newID, Kind: EdgeOrder})
		}
		return next
	}
	newID := fmt.Sprintf("step_%d", len(next.Nodes)+1)
	var deps []string
	if targetNodeID != "" {
		deps = []string{targetNodeID}
		next.Edges = append(next.Edges, PlanEdge{From: targetNodeID, To: newID, Kind: EdgeOrder})
	} else {
		deps = []string{}
	}
	next.Nodes = append(next.Nodes, PlanNode{
		ID:        newID,
		Title:     firstLine(instruction, 64),
		Kind:      "work",
		StageID:   StageInProgress,
		State:     NodePending,
		Assignee:  reviewer,
		Role:      RoleWorker,
		DependsOn: deps,
		Goal:      instruction,
	})
	return next
}

// applyPlanStepEdit applies incremental revise_plan steps and remove_steps to
// the task's plan while preserving daemon-owned worktree/state/candidate facts.
// Changed steps are returned so the caller can invalidate their evidence.
func (s *Service) applyPlanStepEdit(
	ctx context.Context,
	scope Scope,
	task *Task,
	req TaskActionRequest,
	stages []Stage,
) (Plan, []string, error) {
	catalog, err := s.ListChoices(ctx, scope, "", "")
	if err != nil {
		return Plan{}, nil, err
	}
	settings, _ := s.loadOrDefaultSettings(ctx, scope)
	defaultCoord := strings.TrimSpace(task.Coordinator)
	if defaultCoord == "" {
		defaultCoord = strings.TrimSpace(settings.Coordinator)
	}
	if defaultCoord == "" {
		defaultCoord = "claude-code"
	}
	reviewer := strings.TrimSpace(task.Reviewer)
	if reviewer == "" {
		reviewer = strings.TrimSpace(settings.Reviewer)
	}
	if reviewer == "" {
		reviewer = defaultCoord
	}

	newPlan := cloneJSON(task.Plan)
	// The review of a project moves along with the work, unless the request
	// says itself what the review waits for.
	followsWork := func(n PlanNode) bool {
		return task.project() && req.Action == "revise_plan" && n.Kind == "review" && n.State == NodePending &&
			!slices.ContainsFunc(req.Steps, func(st ActivationStep) bool { return strings.TrimSpace(st.ID) == n.ID })
	}

	removeSet := map[string]bool{}
	for _, raw := range req.RemoveSteps {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if findNodeIndex(newPlan.Nodes, id) < 0 {
			return Plan{}, nil, codedErr(ErrNotFound, "node_not_found", fmt.Sprintf("node %q not found", id), nil)
		}
		removeSet[id] = true
	}
	if len(removeSet) > 0 {
		for _, n := range newPlan.Nodes {
			if !removeSet[n.ID] {
				continue
			}
			if n.State == NodeRunning || n.State == NodeReviewing || n.State == NodeCanceling || nodeHasActiveAttempt(task.Attempts, n.ID) {
				return Plan{}, nil, codedErr(ErrControlConflict, "control_conflict", fmt.Sprintf("step %q is running; stop its attempt before removing it", n.ID), map[string]any{"node_id": n.ID})
			}
			for _, g := range n.Checks {
				if !g.Required {
					continue
				}
				label := strings.TrimSpace(g.Name)
				if label == "" {
					label = strings.TrimSpace(g.ID)
				}
				if label == "" {
					label = "unnamed"
				}
				if task.project() {
					return Plan{}, nil, codedErr(ErrGatePending, "review_protected",
						fmt.Sprintf("cannot remove step %q: required check %q cannot be dropped", n.ID, label),
						map[string]any{"node_id": n.ID, "gate_id": g.ID})
				}
				return Plan{}, nil, codedErr(ErrInvalidInput, "invalid_request",
					fmt.Sprintf("cannot remove step %q: required check %q cannot be dropped", n.ID, label),
					map[string]any{"node_id": n.ID, "gate_id": g.ID})
			}
			for _, dw := range task.DoneWhen {
				if dw.NodeID != n.ID {
					continue
				}
				text := strings.TrimSpace(dw.Text)
				if text == "" {
					text = dw.ID
				}
				return Plan{}, nil, codedErr(ErrInvalidInput, "invalid_request",
					fmt.Sprintf("cannot remove step %q: done when item %q is bound to it", n.ID, text),
					map[string]any{"node_id": n.ID, "done_when_id": dw.ID})
			}
		}
		var dependents []string
		for _, n := range newPlan.Nodes {
			if removeSet[n.ID] || followsWork(n) {
				continue
			}
			depends := false
			for _, dep := range n.DependsOn {
				if removeSet[dep] {
					depends = true
					break
				}
			}
			if !depends {
				for _, e := range newPlan.Edges {
					if e.To == n.ID && removeSet[e.From] {
						depends = true
						break
					}
				}
			}
			if depends {
				dependents = append(dependents, n.ID)
			}
		}
		if len(dependents) > 0 {
			slices.Sort(dependents)
			removed := make([]string, 0, len(removeSet))
			for id := range removeSet {
				removed = append(removed, id)
			}
			slices.Sort(removed)
			return Plan{}, nil, codedErr(ErrInvalidInput, "invalid_request",
				fmt.Sprintf("cannot remove step(s) %s: required by dependent step(s) %s", strings.Join(removed, ", "), strings.Join(dependents, ", ")),
				map[string]any{"dependents": dependents})
		}
		keptNodes := make([]PlanNode, 0, len(newPlan.Nodes)-len(removeSet))
		for _, n := range newPlan.Nodes {
			if !removeSet[n.ID] {
				keptNodes = append(keptNodes, n)
			}
		}
		newPlan.Nodes = keptNodes
		keptEdges := make([]PlanEdge, 0, len(newPlan.Edges))
		for _, e := range newPlan.Edges {
			if !removeSet[e.From] && !removeSet[e.To] {
				keptEdges = append(keptEdges, e)
			}
		}
		newPlan.Edges = keptEdges
	}

	workAssignees := map[string]bool{}
	for _, n := range newPlan.Nodes {
		if n.Kind == "work" {
			workAssignees[n.Assignee] = true
			if n.ProfileID != "" {
				workAssignees[n.ProfileID] = true
			}
		}
	}
	var changedIDs []string
	changedSet := map[string]bool{}
	for i, st := range req.Steps {
		stepID := strings.TrimSpace(st.ID)
		if stepID == "" {
			stepID = fmt.Sprintf("step-%d", i+1)
		}
		idx := findNodeIndex(newPlan.Nodes, stepID)
		var existing PlanNode
		if idx >= 0 {
			existing = newPlan.Nodes[idx]
			if strings.TrimSpace(st.Kind) == "" {
				st.Kind = existing.Kind
			}
			if strings.TrimSpace(st.Title) == "" {
				st.Title = existing.Title
			}
			if strings.TrimSpace(st.Goal) == "" {
				st.Goal = existing.Goal
			}
			if st.ScopePaths == nil {
				st.ScopePaths = slices.Clone(existing.ScopePaths)
			}
			if st.DependsOn == nil {
				st.DependsOn = slices.Clone(existing.DependsOn)
			}
			if st.Contracts == nil {
				st.Contracts = slices.Clone(existing.Contracts)
			}
			st.Group = cmp.Or(st.Group, existing.Group)
			if st.ExpectedOutputs == nil {
				st.ExpectedOutputs = slices.Clone(existing.ExpectedOutputs)
			}
			if st.Checks == nil {
				st.Checks = slices.Clone(existing.Checks)
			} else {
				st.Checks = mergeRequiredChecks(existing.Checks, st.Checks)
			}
		}
		keepAgent := idx >= 0 && strings.TrimSpace(st.Agent) == "" && strings.TrimSpace(st.Profile) == ""
		var laptops []Laptop
		if st.Laptop != "" {
			laptops = s.Laptops(ctx)
		}
		if keepAgent && (st.Account != "" || st.Laptop != "" || st.Model != "" || st.Effort != "") {
			st.Profile = existing.ProfileID
		}
		if idx >= 0 && !keepAgent && st.Model == "" && st.Effort == "" {
			if m, ok := canonicalProfileMatch(catalog, cmp.Or(strings.TrimSpace(st.Profile), strings.TrimSpace(st.Agent))); ok && m.ProfileID == existing.ProfileID {
				st.Model, st.Effort = existing.ModelID, existing.Effort
			}
		}
		converted, cerr := s.planNodeFromActivationStep(laptops, catalog, settings, stages, defaultCoord, reviewer, st, i, false, workAssignees)
		if cerr != nil {
			return Plan{}, nil, cerr
		}
		for _, id := range st.Proof {
			r := slices.IndexFunc(task.EvidenceRequests, func(r EvidenceRequest) bool { return r.ID == id })
			if r < 0 || converted.Kind != "work" {
				return Plan{}, nil, codedErr(ErrInvalidInput, "invalid_request", fmt.Sprintf("step %q cannot record proof %q", stepID, id), nil)
			}
			task.EvidenceRequests[r].NodeID = converted.ID
		}
		if keepAgent {
			converted.Assignee = existing.Assignee
			converted.ProfileID = existing.ProfileID
			converted.ChoiceID = existing.ChoiceID
			if st.Model == "" {
				converted.ProviderID, converted.ModelID = existing.ProviderID, existing.ModelID
				converted.Effort = cmp.Or(st.Effort, existing.Effort)
			}
		}
		if idx >= 0 && st.Account != "" && converted.AccountLabel != "" && st.Laptop == "" && existing.DeviceID != "" && existing.DeviceID != "local" && existing.DeviceID != s.LocalDeviceID() {
			return Plan{}, nil, codedErr(ErrInvalidInput, "account_device", "select an account on the step's device", nil)
		}
		if idx >= 0 && st.Laptop == "" {
			converted.DeviceID = newPlan.Nodes[idx].DeviceID
		} else if idx >= 0 && converted.DeviceID == "" {
			converted.DeviceID = s.LocalDeviceID()
		}
		for _, dep := range converted.DependsOn {
			if removeSet[dep] {
				return Plan{}, nil, codedErr(ErrInvalidInput, "invalid_request",
					fmt.Sprintf("cannot remove step %q: required by dependent step %s", dep, converted.ID),
					map[string]any{"dependents": []string{converted.ID}})
			}
		}
		if idx < 0 {
			newPlan.Nodes = append(newPlan.Nodes, converted)
			newPlan.Edges = append(newPlan.Edges, inputEdges(converted.ID, st.Inputs)...)
			addPlanStepEdges(&newPlan, converted.ID, converted.DependsOn)
			continue
		}
		old := &newPlan.Nodes[idx]
		if !keepAgent && old.unassigned() {
			old.AssignmentReason = "" // Now somebody chose its agent.
		}
		old.Group = converted.Group
		old.SideEffectRisk = old.SideEffectRisk || converted.SideEffectRisk
		newModel := old.ModelID != converted.ModelID || old.Effort != converted.Effort
		changed := st.Account != "" || planNodeChanged(*old, converted) || newModel || st.Laptop != "" && old.DeviceID != converted.DeviceID ||
			st.Inputs != nil || !slices.Equal(old.Contracts, converted.Contracts)
		if !changed {
			continue
		}
		newDeps := map[string]bool{}
		for _, dep := range converted.DependsOn {
			newDeps[dep] = true
		}
		keptEdges := newPlan.Edges[:0]
		for _, e := range newPlan.Edges {
			if e.To == old.ID && (!newDeps[e.From] || st.Inputs != nil && e.Kind == EdgeInput) {
				continue
			}
			keptEdges = append(keptEdges, e)
		}
		newPlan.Edges = append(keptEdges, inputEdges(old.ID, st.Inputs)...)
		addPlanStepEdges(&newPlan, old.ID, converted.DependsOn)
		if old.Kind != converted.Kind {
			old.Kind = converted.Kind
			old.StageID = converted.StageID
			old.Role = converted.Role
		}
		old.Title = converted.Title
		old.Goal = converted.Goal
		old.ScopePaths = converted.ScopePaths
		old.DependsOn = converted.DependsOn
		old.ExpectedOutputs = converted.ExpectedOutputs
		old.Assignee = converted.Assignee
		if old.ProfileID != converted.ProfileID || newModel {
			// The model belonged to the agent that had the step before.
			old.ProviderID, old.ModelID, old.Effort = converted.ProviderID, converted.ModelID, converted.Effort
		}
		if old.ProfileID != converted.ProfileID {
			old.AccountRef, old.AccountLabel, old.AssignmentReason = "", "", "" // So did its account.
			old.AccountAuto = false
		}
		if st.Laptop != "" {
			old.DeviceAuto = false
		}
		if st.Account != "" {
			old.AccountRef, old.AccountLabel, old.AccountAuto = converted.AccountRef, converted.AccountLabel, false
			old.Pinned = old.Pinned || converted.Pinned
		}
		old.ProfileID = converted.ProfileID
		old.ChoiceID = converted.ChoiceID
		old.DeviceID = converted.DeviceID
		old.Checks = converted.Checks
		old.Contracts = converted.Contracts
		if !changedSet[old.ID] {
			changedSet[old.ID] = true
			changedIDs = append(changedIDs, old.ID)
		}
	}
	for _, r := range newPlan.Nodes {
		if followsWork(r) {
			newPlan.reviewAfterWork(r.ID, task.Plan)
		}
	}
	return newPlan, changedIDs, nil
}

// reviewAfterWork lets the review of a changed plan wait for the new steps at
// the end of the work, and no longer for steps that are gone.
func (p *Plan) reviewAfterWork(review string, before Plan) {
	r := &p.Nodes[findNodeIndex(p.Nodes, review)]
	kept := r.DependsOn[:0:0]
	for _, id := range r.DependsOn {
		if findNodeIndex(p.Nodes, id) >= 0 {
			kept = append(kept, id)
		}
	}
	r.DependsOn = kept
	had := reviewedWork(before)
	for _, n := range p.Nodes {
		if n.Kind != "work" || n.State == NodeSkipped || findNodeIndex(before.Nodes, n.ID) >= 0 && !had[n.ID] ||
			ancestorNodes(*p, review)[n.ID] || ancestorNodes(*p, n.ID)[review] ||
			slices.ContainsFunc(p.Nodes, func(o PlanNode) bool { return o.Kind == "work" && slices.Contains(o.DependsOn, n.ID) }) {
			continue
		}
		r.DependsOn = append(r.DependsOn, n.ID)
		addPlanStepEdges(p, review, []string{n.ID})
	}
}

func requiredCheckKey(g StageGate) string {
	if id := strings.TrimSpace(g.ID); id != "" {
		return "id:" + id
	}
	return "name:" + strings.TrimSpace(g.Name) + "|" + g.Kind
}

func mergeRequiredChecks(existing, requested []StageGate) []StageGate {
	requiredKeys := map[string]bool{}
	out := make([]StageGate, 0, len(existing)+len(requested))
	for _, g := range existing {
		if !g.Required {
			continue
		}
		requiredKeys[requiredCheckKey(g)] = true
		out = append(out, g)
	}
	for _, g := range requested {
		if requiredKeys[requiredCheckKey(g)] {
			continue
		}
		out = append(out, g)
	}
	return out
}

func addPlanStepEdges(plan *Plan, to string, deps []string) {
	for _, dep := range deps {
		exists := false
		for _, e := range plan.Edges {
			if e.From == dep && e.To == to {
				exists = true
				break
			}
		}
		if !exists {
			plan.Edges = append(plan.Edges, PlanEdge{From: dep, To: to, Kind: EdgeOrder})
		}
	}
}

func nodeHasActiveAttempt(attempts []Attempt, nodeID string) bool {
	for i := range attempts {
		a := attempts[i]
		if a.NodeID == nodeID && (a.State == "running" || a.State == "queued" || a.State == "canceling") {
			return true
		}
	}
	return false
}

func sortedStrings(in []string) []string {
	out := slices.Clone(in)
	slices.Sort(out)
	return out
}

func stageGatesEqual(a, b []StageGate) bool {
	return slices.EqualFunc(a, b, func(x, y StageGate) bool {
		return x.ID == y.ID &&
			x.Kind == y.Kind &&
			x.Name == y.Name &&
			x.Required == y.Required &&
			x.Command == y.Command &&
			x.ReviewerRole == y.ReviewerRole &&
			x.RequireFreshAsset == y.RequireFreshAsset &&
			slices.Equal(x.Criteria, y.Criteria)
	})
}

func planNodeChanged(oldNode, newNode PlanNode) bool {
	return oldNode.Title != newNode.Title ||
		oldNode.Goal != newNode.Goal ||
		oldNode.Kind != newNode.Kind ||
		!slices.Equal(oldNode.ScopePaths, newNode.ScopePaths) ||
		!slices.Equal(sortedStrings(oldNode.DependsOn), sortedStrings(newNode.DependsOn)) ||
		!slices.Equal(oldNode.ExpectedOutputs, newNode.ExpectedOutputs) ||
		oldNode.Assignee != newNode.Assignee ||
		!stageGatesEqual(oldNode.Checks, newNode.Checks)
}

func carryActiveAttemptsPlanRevision(t *Task) {
	for i := range t.Attempts {
		a := &t.Attempts[i]
		if a.PlanRevision == t.PlanRevision-1 && (a.State == "running" || a.State == "queued") {
			a.PlanRevision = t.PlanRevision
		}
	}
}

func capRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}
