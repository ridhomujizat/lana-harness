package orchestration

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// PumpQueuedTasks advances ready/queued tasks fairly across all projects and
// Workbench spaces so no single scope starves others (REQ-OR-17, AC-OR-04).
func (s *Service) PumpQueuedTasks(ctx context.Context) {
	active, err := s.store.ListAllActiveTasks(ctx)
	if err != nil || len(active) == 0 {
		return
	}
	byScope := map[string][]Task{}
	scopes := make([]string, 0)
	for _, t := range active {
		if t.Pause == nil && (t.State == TaskQueued || t.State == TaskRunning || t.State == TaskReviewing) {
			sk := t.Scope.Key()
			if _, ok := byScope[sk]; !ok {
				scopes = append(scopes, sk)
			}
			byScope[sk] = append(byScope[sk], t)
		}
	}
	ordered := s.admission.FairOrderScopes(scopes)
	var queue []Task
	for _, sk := range ordered {
		queue = append(queue, byScope[sk]...)
	}
	for _, t := range queueOrder(queue, s.now()) {
		if scope, ok := parseScopeKey(t.Scope.Key()); ok {
			s.DispatchReadyNodes(ctx, scope, t.ID)
		}
	}
}

// DispatchReadyNodes inspects a task's DAG, admits eligible independent nodes
// concurrently within resource/write limits, and launches local or remote
// attempts (REQ-OR-11, REQ-OR-17, REQ-OR-18, AC-OR-04, AC-OR-06, AC-OR-19).
func (s *Service) DispatchReadyNodes(ctx context.Context, scope Scope, taskID string) {
	if s.isPaused() {
		return
	}
	mu := s.scopeMutex(scope.Key())
	mu.Lock()

	task, err := s.store.GetTask(ctx, scope.Key(), taskID)
	if err != nil || !task.State.IsActive() || task.project() && task.State == TaskFailed || task.State == TaskCanceling || task.State == TaskNeedsInput || task.Pause != nil || hasPendingDecision(task.Decisions, "plan_approval") {
		mu.Unlock()
		return
	}
	settings, err := s.loadOrDefaultSettings(ctx, scope)
	if err != nil {
		mu.Unlock()
		return
	}
	stages, _, err := s.resolveStagesForScope(ctx, scope, task.BoardID)
	if err != nil {
		mu.Unlock()
		return
	}

	// Enforce hard token/cost budgets before launching new work (REQ-OR-17, AC-OR-04).
	if exceeded, reason := CheckBudget(task, settings.Limits); exceeded {
		prevRev := task.Revision
		now := s.now().UTC()
		dec := Decision{
			ID:        newID("dec"),
			TaskID:    task.ID,
			Kind:      "budget_exhausted",
			Action:    "increase_budget_or_stop",
			Reason:    reason,
			Choices:   []string{"continue", "cancel"},
			Status:    "pending",
			CreatedAt: now,
		}
		task.Decisions = append(task.Decisions, dec)
		task.ReturnStageID = task.StageID
		task.StageID = findStageByKind(stages, StageNeedYou, StageNeedYou)
		task.State = TaskNeedsInput
		task.Reason = reason
		task.Revision++
		task.UpdatedAt = now
		ev := taskEvent(scope, task, "budget.exhausted", "system", map[string]any{"reason": reason, "decision_id": dec.ID}, now)
		_, _ = s.store.SaveTask(ctx, task, prevRev, []Event{ev}, nil)
		mu.Unlock()
		return
	}

	scopeTasksList, _, _ := s.store.ListTasks(ctx, scope.Key())
	scopeTasksMap := make(map[string]Task, len(scopeTasksList))
	for _, st := range scopeTasksList {
		scopeTasksMap[st.ID] = st
	}
	if s.askLostDependency(ctx, scope, &task, scopeTasksMap, stages) {
		mu.Unlock()
		return
	}

	catalog, _ := s.ListChoices(ctx, scope, "", "")

	type launchSpec struct {
		runCtx       context.Context
		cancel       context.CancelFunc
		node         PlanNode
		attempt      Attempt
		assignment   ResolvedAssignment
		adapter      Adapter
		leaseKey     string
		remoteDevice string
		remotePath   string
		priorDiag    string
	}
	var toLaunch []launchSpec
	var events []Event
	changed := false
	now := s.now().UTC()
	prevRev := task.Revision

	if s.askMissingAssignments(ctx, &task, stages, catalog, &events, now) {
		task.Revision++
		task.UpdatedAt = now
		task.AllowedActions = s.computeAllowedActions(task)
		_, err := s.store.SaveTask(ctx, task, prevRev, events, nil)
		if err != nil || task.State == TaskNeedsInput {
			mu.Unlock()
			return
		}
		prevRev, events = task.Revision, nil
	}

	if task.reuseUnchanged(&events, now) {
		changed = true
		// Steps that kept their result can be the last ones.
		more, ferr := s.finishTask(ctx, &task, "", latestCandidate(task.Plan), stages, &events, now)
		if ferr != nil || !more {
			task.syncQuestions(stages, now)
			task.Revision++
			task.UpdatedAt = now
			task.Progress = ComputeProgress(task.Plan)
			task.AllowedActions = s.computeAllowedActions(task)
			if ferr == nil {
				_, ferr = s.store.SaveTask(ctx, task, prevRev, events, nil)
			}
			mu.Unlock()
			if ferr == nil {
				s.maybeCaptureProjectLearning(ctx, task)
			}
			return
		}
	}

	// Track whether any work node has already claimed task.SourceSessionID so
	// at most ONE compatible work step reuses the owner's pane (Round 2 Item B).
	sourceClaimedBy := ""
	if task.SourceSessionID != "" {
		for _, a := range task.Attempts {
			if a.ReusedSourceSession || (a.ExternalSessionID != "" && a.ExternalSessionID == task.SourceSessionID) {
				sourceClaimedBy = a.NodeID
				break
			}
		}
	}

	// Count active attempts so we know if parallel Git edits need worktree isolation.
	activeGitNodes := 0
	for _, n := range task.Plan.Nodes {
		if n.State == NodeRunning {
			activeGitNodes++
		}
	}

	for _, i := range task.startOrder() {
		node := &task.Plan.Nodes[i]
		if node.State != NodePending && node.State != NodeQueued {
			continue
		}
		ready, waitReason := EvaluateNodeReadiness(task, node.ID, scopeTasksMap)
		if !ready {
			if node.Reason != waitReason || node.QueuedAt != nil {
				node.Reason, node.QueuedAt = waitReason, nil // It takes no turn from others.
				changed = true
			}
			continue
		}
		if node.waits(now) {
			continue
		}
		if task.askAgain(node, &events, now) || task.askExternal(node, &events, now) {
			changed = true
			continue
		}

		// Revalidate assignment before launch (REQ-OR-27..30).
		// Item 5d: An already-bound step keeps its original assignment even if
		// the stage routing policy was later edited to remove that choice; only
		// unbound steps resolve against the updated stage policy.
		role := executionRole(*node)
		if node.Kind == "review" && node.DeviceID == "" {
			// Lana adds reviews in several places, always without a laptop.
			node.DeviceID = stageLaptop(stages, node.StageID, role, node.ProfileID)
		}
		if node.DeviceID == "local" {
			node.DeviceID = s.LocalDeviceID()
		}
		catalog := s.stepCatalog(&task, node, stages, catalog)
		var resolved ResolvedAssignment
		var rerr error
		if strings.TrimSpace(node.ProfileID) != "" {
			// Preserve already-bound assignment when the profile/agent still exists in scope.
			item, ok := canonicalProfileMatch(catalog, node.ProfileID)
			if !ok {
				rerr = codedErr(ErrIncompatibleChoice, "unknown_agent", fmt.Sprintf("bound profile %q is no longer authorized in this scope", node.ProfileID), map[string]any{"profile_id": node.ProfileID})
			} else if err := restoreLaunchAccount(node, item, s.LocalDeviceID()); err != nil {
				rerr = err
			} else {
				boundChoice := StageChoice{
					ID:         node.ChoiceID,
					ProfileID:  item.ProfileID,
					ProviderID: node.ProviderID,
					ModelID:    node.ModelID,
					DeviceID:   node.DeviceID,
				}
				if node.AccountRef != "" {
					boundChoice.Account = &AccountBinding{
						Mode:     AccountModePinned,
						DeviceID: node.DeviceID,
						Ref:      node.AccountRef,
						Label:    node.AccountLabel,
					}
				}
				reason := node.AssignmentReason
				if reason == "" {
					reason = "Preserved existing step binding"
				}
				resolved = resolveOneChoice(boundChoice, item, s.LocalDeviceID(), reason, node.Pinned)
			}
		} else {
			var rp *RolePolicy
			for _, st := range stages {
				if st.ID == node.StageID && st.RolePolicies != nil {
					rp = st.RolePolicies[role]
					break
				}
			}
			fallback := node.Assignee
			if fallback == "" {
				fallback = settings.Coordinator
			}
			overrideChoice := ""
			if node.Pinned && node.ChoiceID != "" {
				overrideChoice = node.ChoiceID
			}
			var others []AssignmentAlternative
			resolved, others, rerr = ResolveStageAssignment(rp, catalog, s.LocalDeviceID(), task.Brief+" "+node.Goal, overrideChoice, node.ChoiceID, node.AssignmentReason, fallback)
			resolved.explainFallback(&task, others)
		}
		if rerr == nil {
			s.placeStep(ctx, &task, node, &resolved)
		}
		if rerr == nil && resolved.AccountMode == AccountModePinned && (resolved.DeviceID != s.LocalDeviceID() || (node.DeviceID != "" && node.DeviceID != s.LocalDeviceID())) {
			rerr = fmt.Errorf("%s cannot send a pinned local account to another device. Choose a local executor", resolved.Executor)
		}
		if rerr != nil {
			// Unauthorized or incompatible choice (e.g., member removed after preview) -> Need You!
			node.State = NodeNeedsInput
			node.Reason = rerr.Error()
			dec := Decision{
				ID:        newID("dec"),
				TaskID:    task.ID,
				NodeID:    node.ID,
				Kind:      "tool_unavailable",
				Action:    "reassign_step",
				Reason:    rerr.Error(),
				Choices:   []string{"reassign", "wait", "cancel"},
				Status:    "pending",
				CreatedAt: now,
			}
			task.Decisions = append(task.Decisions, dec)
			task.State = TaskNeedsInput
			task.ReturnStageID = task.StageID
			task.StageID = findStageByKind(stages, StageNeedYou, StageNeedYou)
			events = append(events, taskEvent(scope, task, "decision.requested", "system", map[string]any{"decision_id": dec.ID, "node_id": node.ID, "reason": rerr.Error()}, now))
			changed = true
			continue
		}

		// When a work step is adopted directly by the already-live Workbench
		// caller pane (lana_task_start), it runs inside that live session and
		// reports via lana_task_report_step rather than spawning a fresh CLI
		// binary on the daemon's PATH (Round 2 Item F).
		if node.AdoptedCallerSession && task.SourceSessionID != "" && !resolved.Available {
			resolved.Available = true
			resolved.Unavailable = ""
		}

		// Determine local vs remote device placement (REQ-OR-18, AC-OR-19).
		targetDevice := node.DeviceID
		if targetDevice == "" {
			targetDevice = resolved.DeviceID
		}
		if targetDevice == "" {
			targetDevice = s.LocalDeviceID()
		}
		mapping, mapped := findDeviceMapping(settings.DeviceMappings, targetDevice)
		if targetDevice != s.LocalDeviceID() && !mapped && !s.canSendWork(ctx, task.Workspace) {
			resolved.Available = false
			resolved.Unavailable = "This project has no Git commit yet, so Lana cannot send it to another laptop."
		}

		if waits, isNew := task.waitForQuota(node, resolved, &events, now); waits {
			changed = changed || isNew
			continue
		}

		// Pinned unavailable tool or account NEVER silently falls back (REQ-OR-08, REQ-OR-29, AC-OR-01, AC-OR-22).
		if !resolved.Available {
			node.State = NodeNeedsInput
			node.Reason = resolved.Unavailable
			dec := Decision{
				ID:        newID("dec"),
				TaskID:    task.ID,
				NodeID:    node.ID,
				Kind:      "tool_unavailable",
				Action:    "resolve_unavailable_tool",
				Reason:    resolved.Unavailable,
				Choices:   []string{"wait", "sign_in", "reassign", "cancel"},
				Status:    "pending",
				CreatedAt: now,
			}
			task.Decisions = append(task.Decisions, dec)
			task.State = TaskNeedsInput
			task.ReturnStageID = task.StageID
			task.StageID = findStageByKind(stages, StageNeedYou, StageNeedYou)
			events = append(events, taskEvent(scope, task, "decision.requested", "system", map[string]any{"decision_id": dec.ID, "node_id": node.ID, "reason": resolved.Unavailable}, now))
			changed = true
			continue
		}

		var remotePath string
		if targetDevice != s.LocalDeviceID() && mapped {
			if len(mapping.AllowedExecutors) > 0 && !slices.Contains(mapping.AllowedExecutors, resolved.Executor) {
				node.State = NodeNeedsInput
				node.Reason = fmt.Sprintf("executor %s is not authorized on device %s", resolved.Executor, targetDevice)
				changed = true
				continue
			}
			remotePath = mapping.WorkspacePath
		}

		// Reserve scope + device compute capacity (REQ-OR-17, AC-OR-04).
		attemptID := newID("att")
		leaseKey := attemptLease(scope, task.ID, attemptID)
		isolateGit := settings.Git.IsolateWorktrees && task.Workspace != "" && (activeGitNodes > 0 || len(toLaunch) > 0)
		wsKey, writes := task.Workspace, node.WritePaths
		if isolateGit {
			// Isolated Git worktrees don't conflict with sibling writers!
			wsKey = ""
		}
		awayOn := ""
		if targetDevice != s.LocalDeviceID() && task.project() {
			awayOn = targetDevice
		}
		if task.project() {
			wsKey, writes = s.writeClaim(ctx, task, *node, settings.Git.IsolateWorktrees, targetDevice, remotePath)
		}
		admitted, qReason := s.admit(ctx, &task, node, AdmissionLease{
			Device:        awayOn,
			Key:           leaseKey,
			ScopeKey:      scope.Key(),
			TaskID:        task.ID,
			NodeID:        node.ID,
			Role:          role,
			WorkspaceKey:  wsKey,
			WritePaths:    writes,
			IsCoordinator: role == RoleCoordinator,
		})
		if !admitted {
			if node.State != NodeQueued {
				events = append(events, taskEvent(scope, task, "resource.queued", "system", map[string]any{"node_id": node.ID, "reason": qReason}, now))
			}
			if node.State != NodeQueued || node.Reason != qReason {
				node.State = NodeQueued
				node.Reason = qReason
				changed = true
			}
			continue
		}

		var adapter Adapter
		if targetDevice == s.LocalDeviceID() {
			var ok bool
			adapter, ok = s.adapters.Get(resolved.Executor)
			if !ok {
				s.admission.Release(leaseKey)
				node.State = NodeFailed
				node.Reason = fmt.Sprintf("executor adapter %q not registered", resolved.Executor)
				changed = true
				continue
			}
		}

		seq := countNodeAttempts(task.Attempts, node.ID) + 1
		dispatchKey := fmt.Sprintf("dk:%s:%d:%s:%d", task.ID, task.PlanRevision, node.ID, seq)
		leaseGen := int64(seq)

		autoParts := task.autoParts(*node, resolved)
		if task.project() {
			startsOn(catalog, resolved)
		}

		// Record requested and resolved assignment with safe labels only (REQ-OR-30).
		if resolved.AgentName != "" {
			node.Assignee = resolved.AgentName
		} else if resolved.ProfileID != "" {
			node.Assignee = resolved.ProfileID
		}
		node.ChoiceID = resolved.ChoiceID
		if node.ProfileID != resolved.ProfileID || node.ModelID != "" && node.ModelID != resolved.ModelID {
			node.Effort = ""
		}
		node.Effort = cmp.Or(node.Effort, resolved.Effort)
		if item, ok := canonicalProfileMatch(catalog, resolved.ProfileID); ok && node.Effort == "" && resolved.Executor == "antigravity" {
			// agy has no model without an effort.
			m, _ := choiceModel(item, resolved.ProviderID, resolved.ModelID)
			node.Effort = m.DefaultEffort
		}
		node.ProfileID = resolved.ProfileID
		node.ProviderID = resolved.ProviderID
		node.ModelID = resolved.ModelID
		node.AccountLabel = resolved.AccountLabel
		node.AccountRef = resolved.AccountRef
		node.AccountAuto = task.project() && resolved.AccountMode == AccountModeAuto
		node.DeviceID = targetDevice
		node.AssignmentReason = resolved.Reason
		node.State = NodeRunning
		if node.Kind == "review" {
			node.State = NodeReviewing
			task.dropReviewQuestions(node.ID)
		}
		node.Reason = ""
		node.RetryAt = nil
		node.InputOwner = InputOwnerCoordinator

		// Collect most recent failed check diagnostic for bounded repair (REQ-OR-14).
		priorDiag := latestFailedDiagnostic(task.Checks, node.ID)
		if task.ReopenReason != "" && !task.RepairPending {
			note := "Reopen note: " + task.ReopenReason
			if priorDiag != "" {
				priorDiag = note + "\n" + priorDiag
			} else {
				priorDiag = note
			}
		}
		if note := strings.TrimSpace(node.RetryNote); note != "" {
			retryNote := "Retry note from the owner/leader: " + note
			if priorDiag != "" {
				priorDiag = retryNote + "\n" + priorDiag
			} else {
				priorDiag = retryNote
			}
		}

		// Round 2 Item B: Reuse task.SourceSessionID for at most ONE compatible
		// work step (same executor, no conflicting pin). Review steps NEVER
		// reuse the owner's pane.
		reuseSource := false
		if targetDevice == s.LocalDeviceID() && canReuseSourceSession(ctx, task, *node, resolved, adapter, sourceClaimedBy) {
			reuseSource = true
			sourceClaimedBy = node.ID
		}

		att := Attempt{
			ID:                   attemptID,
			TaskID:               task.ID,
			PlanRevision:         task.PlanRevision,
			NodeID:               node.ID,
			Sequence:             seq,
			State:                "running",
			DeviceID:             targetDevice,
			Executor:             resolved.Executor,
			ProfileID:            resolved.ProfileID,
			ChoiceID:             resolved.ChoiceID,
			ProviderID:           resolved.ProviderID,
			ModelID:              resolved.ModelID,
			Effort:               node.Effort,
			AccountLabel:         resolved.AccountLabel,
			AccountRef:           resolved.AccountRef,
			AssignmentReason:     resolved.Reason,
			Auto:                 autoParts,
			Paid:                 resolved.Paid,
			ReusedSourceSession:  reuseSource,
			InputOwner:           InputOwnerCoordinator,
			Workspace:            task.Workspace,
			DispatchKey:          dispatchKey,
			LeaseGeneration:      leaseGen,
			ReconciliationStatus: "clean",
			StartedAt:            now,
		}
		if node.Kind == "review" {
			ancestors := ancestorNodes(task.Plan, node.ID)
			att.ReviewInputs = make(map[string]string)
			for _, input := range task.Plan.Nodes {
				if ancestors[input.ID] || len(node.DependsOn) == 0 && input.Kind == "work" && input.State == NodePassed {
					att.ReviewInputs[input.ID] = input.CandidateRef
				}
			}
		}
		att.Inputs = task.consumedInputs(*node)
		att.InputKey = inputKey(*node, att.Inputs)
		att.StepKey = stepKey(*node)
		att.Recovery = node.Recovery
		task.Attempts = append(task.Attempts, att)
		if node.Kind == "review" {
			task.State = TaskReviewing
			task.StageID = findStageByKind(stages, StageReview, StageReview)
		} else {
			task.State = TaskRunning
			if node.StageID != "" && stageExists(stages, node.StageID) {
				task.StageID = node.StageID
			} else {
				task.StageID = findStageByKind(stages, StageInProgress, StageInProgress)
			}
		}
		events = append(events, taskEvent(scope, task, "attempt.started", "system", map[string]any{
			"attempt_id":        att.ID,
			"node_id":           node.ID,
			"executor":          att.Executor,
			"profile_id":        att.ProfileID,
			"provider_id":       att.ProviderID,
			"model_id":          att.ModelID,
			"account_label":     att.AccountLabel, // safe label ONLY, never credentials/ref!
			"device_id":         att.DeviceID,
			"assignment_reason": att.AssignmentReason,
			"effort":            att.Effort,
			"auto":              att.Auto,
			"dispatch_key":      att.DispatchKey,
		}, now))
		if targetDevice != s.LocalDeviceID() && remotePath == "" {
			adapter = &linkedLaptop{svc: s, scope: scope, node: *node, att: att}
		}
		toLaunch = append(toLaunch, launchSpec{
			node:         *node,
			attempt:      att,
			assignment:   resolved,
			adapter:      adapter,
			leaseKey:     leaseKey,
			remoteDevice: targetDevice,
			remotePath:   remotePath,
			priorDiag:    priorDiag,
		})
		changed = true
	}

	stage, state := task.StageID, task.State
	task.syncQuestions(stages, now)
	changed = changed || task.StageID != stage || task.State != state
	if changed {
		task.Revision++
		task.UpdatedAt = now
		task.Progress = ComputeProgress(task.Plan)
		task.AllowedActions = s.computeAllowedActions(task)
		if _, err := s.store.SaveTask(ctx, task, prevRev, events, nil); err != nil {
			for _, spec := range toLaunch {
				s.admission.Release(spec.leaseKey)
			}
			mu.Unlock()
			return
		}
	}
	// Publish a cancellable launch before cancellation can observe the running attempt.
	for i := range toLaunch {
		spec := &toLaunch[i]
		if spec.remotePath == "" {
			spec.runCtx, spec.cancel = context.WithCancel(s.rootContext())
			s.liveMu.Lock()
			s.liveAttempts[spec.attempt.ID] = &liveAttempt{adapter: spec.adapter, cancel: spec.cancel}
			s.liveMu.Unlock()
		}
	}
	mu.Unlock()

	// Launch admitted attempts asynchronously on the daemon root context so
	// closing HTTP requests or UI panels never stops execution (REQ-OR-16).
	for _, spec := range toLaunch {
		spec := spec
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			if spec.node.Kind == "work" && spec.node.Role == "" {
				spec.node.Role = RoleWorker
			}
			if spec.node.Kind == "review" && len(task.DoneWhen) > 0 {
				spec.node.Role = RoleReviewer
			}
			task.workerPrompt(&spec.node)
			spec.node.Instructions += s.knowledgeFor(s.rootContext(), task, spec.node)
			if l, ok := spec.adapter.(*linkedLaptop); ok {
				l.node = spec.node
				s.runLinkedNodeAttempt(spec.runCtx, spec.cancel, task, spec.assignment, l, spec.leaseKey, spec.priorDiag)
			} else if spec.remoteDevice != s.LocalDeviceID() {
				if !s.linkedAssignment(s.rootContext(), task, &spec.node, &spec.attempt) {
					s.admission.Release(spec.leaseKey)
					if !s.disableAutoExec {
						s.PumpQueuedTasks(s.rootContext())
					}
					return
				}
				s.runRemoteNodeAttempt(scope, task.ID, spec.node, spec.attempt, spec.remotePath, spec.leaseKey, spec.priorDiag)
			} else {
				s.runLocalNodeAttempt(spec.runCtx, spec.cancel, scope, task, spec.node, spec.attempt, spec.assignment, spec.adapter, spec.leaseKey, spec.priorDiag)
			}
		}()
	}
}

func (s *Service) runLocalNodeAttempt(
	runCtx context.Context,
	cancel context.CancelFunc,
	scope Scope,
	taskSnapshot Task,
	node PlanNode,
	att Attempt,
	assignment ResolvedAssignment,
	adapter Adapter,
	leaseKey string,
	priorDiag string,
) {
	var releaseOnce sync.Once
	releaseLease := func() { releaseOnce.Do(func() { s.admission.Release(leaseKey) }) }
	defer releaseLease()
	defer cancel()
	defer func() {
		s.liveMu.Lock()
		live := s.liveAttempts[att.ID]
		delete(s.liveAttempts, att.ID)
		s.liveMu.Unlock()
		if live.done != nil {
			close(live.done)
		}
	}()
	if runCtx.Err() != nil {
		return
	}

	// Prepare workspace / isolated Git worktree initialized from combined
	// prerequisite candidates (REQ-OR-15, Round 2 Item C).
	// An adopted owner session works in its own directory (taskSnapshot.Workspace)
	// so we record its pre-existing dirty baseline instead of creating an isolated
	// worktree, and never touch unrelated owner edits.
	settings, _ := s.loadOrDefaultSettings(runCtx, scope)
	inputRefs := collectInputCandidateRefs(taskSnapshot, node)
	if node.ResumeRef == "" && taskSnapshot.repairingStep(node.ID) && node.Kind == "work" && node.CandidateRef != "" {
		inputRefs = append([]string{node.CandidateRef}, inputRefs...)
	}
	if node.ResumeRef != "" && taskSnapshot.Workspace != "" && !strings.HasPrefix(node.ResumeRef, "nogit-") && !strings.Contains(node.ResumeRef, "-dirty-") {
		sha, err := s.workspace.gitCmd(runCtx, s.workspace.store(runCtx, taskSnapshot.Workspace), "rev-parse", "--verify", "--end-of-options", node.ResumeRef+"^{commit}")
		if err != nil {
			releaseLease()
			s.recordCandidateMergeConflict(scope, taskSnapshot.ID, att.ID, node.ID, "resume commit "+node.ResumeRef+" unavailable; restore the previous candidate before retrying", nil)
			return
		}
		inputRefs = append([]string{strings.TrimSpace(string(sha))}, inputRefs...)
	}
	isolate := !att.ReusedSourceSession && settings.Git.IsolateWorktrees && taskSnapshot.Workspace != "" && (len(taskSnapshot.DoneWhen) > 0 || len(taskSnapshot.Plan.Nodes) > 1 || len(inputRefs) > 0)
	repos, err := s.workspace.roots(runCtx, taskSnapshot.Workspace)
	if err != nil {
		releaseLease()
		s.completeAttempt(scope, taskSnapshot.ID, att.ID, node.ID, ExecutionStatus{State: "failed", Error: "workspace setup failed: " + err.Error(), notStarted: true}, "", "")
		return
	}
	var stepRepos []string
	if len(repos) > 0 {
		// A step never works in the owner's own repositories. The lead only reads.
		isolate = !att.ReusedSourceSession && settings.Git.IsolateWorktrees && !node.leadOnly()
		if isolate {
			stepRepos = taskSnapshot.stepRepos(node, repos)
		}
	}
	_, linked := adapter.(*linkedLaptop)
	if linked && !isolate {
		// The result is written into this worktree, so it is never the folder of the owner.
		isolate, stepRepos = true, taskSnapshot.stepRepos(node, repos)
	}
	var alloc WorktreeAllocation
	earlier := s.resumable(runCtx, taskSnapshot, node, att, adapter)
	var adoptedBaseline map[string]string
	hasAdoptedBaseline := false
	if taskSnapshot.Workspace != "" && s.workspace != nil {
		if att.ReusedSourceSession {
			var baseRef string
			// A retry in the same pane must include edits from the first attempt.
			for _, prior := range taskSnapshot.Attempts {
				if prior.NodeID == node.ID && prior.ReusedSourceSession && prior.ExternalSessionID == taskSnapshot.SourceSessionID && prior.HasAdoptedBaseline {
					adoptedBaseline, baseRef = prior.AdoptedBaseline, prior.BaseRef
					hasAdoptedBaseline = true
					break
				}
			}
			if !hasAdoptedBaseline {
				var berr error
				adoptedBaseline, berr = s.workspace.CaptureDirtyBaseline(runCtx, taskSnapshot.Workspace)
				if berr != nil {
					releaseLease()
					s.completeAttempt(scope, taskSnapshot.ID, att.ID, node.ID, ExecutionStatus{
						State: "failed",
						Error: "capture dirty baseline failed: " + berr.Error(), notStarted: true,
					}, "", "")
					return
				}
				hasAdoptedBaseline = true
				baseRef = s.workspace.CommitSHA(runCtx, taskSnapshot.Workspace)
			}
			alloc = WorktreeAllocation{
				WorkspacePath: taskSnapshot.Workspace,
				WorktreePath:  taskSnapshot.Workspace,
				IsGit:         baseRef != "",
				BaseRef:       baseRef,
				StartRef:      baseRef,
			}
		} else if earlier != nil {
			alloc = WorktreeAllocation{
				WorkspacePath: taskSnapshot.Workspace, WorktreePath: earlier.WorktreePath, Branch: earlier.WorktreeBranch,
				BaseRef: earlier.BaseRef, StartRef: s.workspace.CommitSHA(runCtx, earlier.WorktreePath),
				IsGit: true, Isolated: true, TaskOwned: true,
			}
		} else {
			var err error
			alloc, err = s.workspace.PrepareWorkspaceWithInputs(withRepos(runCtx, stepRepos), taskSnapshot.Workspace, taskSnapshot.ID, node.ID, isolate, inputRefs)
			if err != nil {
				releaseLease()
				var ce *CodedError
				if errors.As(err, &ce) && ce.Code == "candidate_merge_conflict" {
					s.recordCandidateMergeConflict(scope, taskSnapshot.ID, att.ID, node.ID, ce.Message, ce.Details)
					return
				}
				s.completeAttempt(scope, taskSnapshot.ID, att.ID, node.ID, ExecutionStatus{
					State: "failed",
					Error: "workspace setup failed: " + err.Error(), notStarted: true,
				}, "", "")
				return
			}
		}
	}

	if earlier == nil && !linked && alloc.TaskOwned && node.ResumeRef != "" {
		recovered, err := s.recoverQuotaWork(runCtx, taskSnapshot, node, &alloc)
		if err != nil {
			releaseLease()
			s.recordCandidateMergeConflict(scope, taskSnapshot.ID, att.ID, node.ID, err.Error(), nil)
			return
		}
		if recovered != "" {
			node.ResumeRef = alloc.StartRef
			node.Instructions += "\nLana has already restored the earlier quota checkpoint " + recovered + " and the paused changes together. The old instructions to restore a base commit are obsolete. Preserve BOTH sets of changes. Run focused tests and reconcile duplicate test helpers before continuing."
		}
	}
	startRef := alloc.StartRef
	if earlier != nil {
		startRef = earlier.StartRef // Its worktree already holds the work of that try.
	}

	var meter *attemptMeter
	if taskSnapshot.project() && !att.ReusedSourceSession && !linked {
		meter = s.beginMeter(att.ID, settings.Limits.ProgressWindow)
		defer s.meters.Delete(att.ID)
		if node.Kind == "work" && alloc.TaskOwned && alloc.IsGit && !node.SideEffectRisk {
			meter.interrupt = true
			meter.lead = taskSnapshot.leadAnswers(settings)
			meter.fingerprint = func() string { return s.workFingerprint(runCtx, alloc.WorktreePath) }
		}
	}

	// For independent review nodes, assemble actual combined candidate evidence
	// AND unified diff, and ALWAYS include explicit verdict format instructions
	// for every executor (native and CLI — Round 3 Point 1).
	var ctxRefs map[string]string
	reviewInstructions := node.Instructions
	if node.Kind == "review" {
		node.Role = RoleReviewer
		if len(taskSnapshot.DoneWhen) > 0 {
			// Checks can end review before Start, including a new merge of unchanged inputs.
			if alloc.TaskOwned {
				s.recordAttemptHandle(scope, taskSnapshot.ID, att.ID, node.ID, "", alloc.WorktreePath, alloc.Branch, true, alloc.BaseRef, startRef, nil, false)
			}
			ref, ok := s.prepareReview(runCtx, &taskSnapshot, node, att, alloc)
			if !ok {
				releaseLease()
				if !s.disableAutoExec {
					s.PumpQueuedTasks(runCtx)
				}
				return
			}
			node.Checks = nil // Already checked before reviewer dispatch.
			ctxRefs = s.reviewContext(runCtx, taskSnapshot, node, alloc, ref)
			reviewInstructions += s.reviewCorrection(taskSnapshot, node, ref)
		} else {
			ctxRefs = s.collectReviewEvidence(runCtx, taskSnapshot, node, alloc)
		}
		if linked {
			for _, folder := range []string{"combined_worktree", "combined_branch", "worktrees", "evidence_paths"} {
				delete(ctxRefs, folder) // They are only on this laptop.
			}
		}
		if evText := formatReviewEvidence(ctxRefs); evText != "" {
			reviewInstructions = strings.TrimSpace(reviewInstructions + "\n\n" + evText)
		}
		// Keep the output contract and item IDs after the potentially large diff.
		if len(taskSnapshot.DoneWhen) > 0 {
			reviewInstructions += taskSnapshot.reviewPrompt()
		} else if !strings.Contains(reviewInstructions, "VERDICT:") {
			reviewInstructions = strings.TrimSpace(reviewInstructions + "\n\n" + ReviewVerdictPromptInstruction)
		}
	}

	if len(repos) > 0 && isolate {
		root := taskSnapshot.Workspace
		if linked {
			root = ""
		}
		reviewInstructions = strings.TrimSpace(reviewInstructions + "\n\n" + rootNote(root, stepRepos, repos))
	}

	reuseID := ""
	if att.ReusedSourceSession {
		reuseID = taskSnapshot.SourceSessionID
	}

	execReq := ExecutionRequest{
		meter:              meter,
		StructuredReview:   node.Kind == "review" && len(taskSnapshot.DoneWhen) > 0,
		Scope:              scope,
		TaskID:             taskSnapshot.ID,
		NodeID:             node.ID,
		AttemptID:          att.ID,
		DispatchKey:        att.DispatchKey,
		Role:               executionRole(node),
		ProfileID:          assignment.ProfileID,
		AgentName:          assignment.AgentName,
		ProviderID:         assignment.ProviderID,
		ModelID:            assignment.ModelID,
		Effort:             att.Effort,
		AccountRef:         assignment.AccountRef,
		AccountLabel:       assignment.AccountLabel,
		Paid:               assignment.Paid,
		DeviceID:           s.LocalDeviceID(),
		Title:              node.Title,
		Goal:               node.Goal,
		Instructions:       reviewInstructions,
		ScopePaths:         node.ScopePaths,
		ExpectedOutputs:    node.ExpectedOutputs,
		AcceptanceCriteria: node.AcceptanceCriteria,
		Workspace:          alloc.WorkspacePath,
		WorktreePath:       alloc.WorktreePath,
		BaseRef:            alloc.BaseRef,
		ReuseSessionID:     reuseID,
		AdoptedByCaller:    att.ReusedSourceSession && node.AdoptedCallerSession,
		PriorDiagnostic:    RedactSensitive(priorDiag),
		ContextRefs:        ctxRefs,
		PlanRevision:       att.PlanRevision,
		Inputs:             att.Inputs,
		Checkpoint:         node.ResumeRef,
	}
	if node.Kind == "work" && node.ResumeRef != "" && alloc.TaskOwned {
		execReq.Instructions += s.checkpointReport(runCtx, taskSnapshot, node, alloc)
	}
	if earlier != nil {
		execReq.ConversationID, execReq.ResumeSessionID = earlier.ConversationID, earlier.ConversationID
	} else if c, ok := adapter.(conversations); ok && c.ResumesConversation() && taskSnapshot.project() && node.Kind == "work" && !att.ReusedSourceSession {
		execReq.ConversationID = newConversationID()
	}
	if execReq.ConversationID != "" {
		s.recordConversation(scope, taskSnapshot.ID, att.ID, execReq.ConversationID)
	}

	if linked && !alloc.TaskOwned {
		releaseLease()
		s.completeAttempt(scope, taskSnapshot.ID, att.ID, node.ID, ExecutionStatus{State: "failed", Error: "a step on another laptop needs its own Git worktree", notStarted: true}, "", "")
		return
	}
	if node.leadOnly() && !linked {
		// The lead only reads. Proof comes from the work steps.
	} else if linked {
		// The other laptop collects the proof. A restart from here on finds the
		// worktree again and asks that laptop for the result.
		s.recordAttemptHandle(scope, taskSnapshot.ID, att.ID, node.ID, "", alloc.WorktreePath, alloc.Branch, alloc.TaskOwned, alloc.BaseRef, startRef, nil, false)
	} else if err := s.prepareEvidence(&execReq, taskSnapshot); err != nil {
		releaseLease()
		s.completeAttempt(scope, taskSnapshot.ID, att.ID, node.ID, ExecutionStatus{State: "failed", Error: err.Error(), notStarted: true}, alloc.WorktreePath, alloc.BaseRef)
		return
	}
	if runCtx.Err() != nil {
		return
	}
	s.beforeStep(runCtx, taskSnapshot, node, att, alloc, &execReq)
	closeLog := func() {}
	if !att.ReusedSourceSession {
		if log := s.evidence.newWorkerLog(att.ID); log != nil {
			execReq.Log = log
			log.seen = func(text string) {
				if p := readProgress(text, s.now().UTC()); p != nil {
					if prev, ok := s.progress.Swap(att.ID, p); meter != nil && p.Done > 0 && (!ok || p.Done > prev.(*StepProgress).Done) {
						meter.mu.Lock()
						meter.progress(p.At)
						meter.mu.Unlock()
					}
				}
			}
			defer s.progress.Delete(att.ID)
			closeLog = log.Close
			defer log.Close()
		}
	}
	handle, err := adapter.Start(runCtx, execReq)
	if err != nil {
		releaseLease()
		if linked && runCtx.Err() != nil {
			return // Lana stops. The next start continues the attempt.
		}
		s.completeAttempt(scope, taskSnapshot.ID, att.ID, node.ID, ExecutionStatus{
			State: "failed",
			Error: RedactSensitive(err.Error()),
		}, alloc.WorktreePath, alloc.BaseRef)
		return
	}

	// Record external session handle, persisted adopted baseline (Point 3),
	// and emit attempt.session_bound event BEFORE consuming progress.
	s.recordAttemptHandle(scope, taskSnapshot.ID, att.ID, node.ID, handle.ExternalSessionID, alloc.WorktreePath, alloc.Branch, alloc.TaskOwned, alloc.BaseRef, startRef, adoptedBaseline, hasAdoptedBaseline)

	live := &liveAttempt{
		attemptID:          att.ID,
		taskID:             taskSnapshot.ID,
		scopeKey:           scope.Key(),
		nodeID:             node.ID,
		adapter:            adapter,
		handle:             handle,
		cancel:             cancel,
		done:               make(chan struct{}),
		leaseKey:           leaseKey,
		alloc:              alloc,
		adoptedBaseline:    adoptedBaseline,
		hasAdoptedBaseline: hasAdoptedBaseline,
	}
	s.liveMu.Lock()
	if runCtx.Err() != nil {
		s.liveMu.Unlock()
		_ = adapter.Stop(context.Background(), handle)
		return
	}
	s.liveAttempts[att.ID] = live
	s.liveMu.Unlock()

	limit := settings.Limits.MaxRuntimeSeconds
	limited := limit > 0 && !linked && !att.ReusedSourceSession
	waitCtx := runCtx
	cancelWait := func() {}
	if limited {
		waitCtx, cancelWait = context.WithTimeout(runCtx, time.Duration(limit)*time.Second)
	}
	status, waitErr := adapter.Wait(waitCtx, handle)
	timedOut := limited && waitCtx.Err() == context.DeadlineExceeded
	cancelWait()
	closeLog() // Store the last line before the attempt shows as ended.
	if waitErr != nil {
		if runCtx.Err() != nil {
			// Check if task was canceled vs daemon shutdown.
			s.waitStopped(adapter, handle) // The slot stays taken until the process is gone.
			if cur, gerr := s.store.GetTask(context.Background(), scope.Key(), taskSnapshot.ID); gerr == nil && cur.State == TaskCanceled {
				return
			}
			// Daemon shutting down — leave attempt running for startup reconciliation!
			return
		}
		if timedOut {
			_ = adapter.Stop(context.Background(), handle)
			s.waitStopped(adapter, handle)
			message := fmt.Sprintf("Stopped after %s, the longest run of one step in the task settings", runtimeLimitWords(limit))
			if node.SideEffectRisk {
				status = ExecutionStatus{State: "uncertain", Uncertain: true, Code: CodeRunTimeLimit, Error: message}
			} else {
				status = ExecutionStatus{State: "failed", Code: CodeRunTimeLimit, Error: message}
			}
		} else if node.SideEffectRisk {
			status = ExecutionStatus{State: "uncertain", Uncertain: true, Error: RedactSensitive(waitErr.Error())}
		} else {
			status = ExecutionStatus{State: "failed", Error: RedactSensitive(waitErr.Error())}
		}
	}

	if taskSnapshot.project() && !alloc.IsGit {
		status.release = releaseLease // No other step may write here before the outputs are stored.
	} else {
		releaseLease()
	}
	s.verifyAndCompleteAttempt(scope, taskSnapshot.ID, att.ID, node, att.ReusedSourceSession, status, handle, alloc, adoptedBaseline, hasAdoptedBaseline)
}

// verifyAndCompleteAttempt runs candidate snapshotting, adopted-session diff
// extraction, scope enforcement, independent automated verification checks,
// and routes into completeAttempt (shared by normal runs, ReconcileOnStartup,
// and authenticated adopted-pane step reports — Round 2 Items C, E, F; Round 3 Points 3, 4, 6).
func (s *Service) verifyAndCompleteAttempt(
	scope Scope,
	taskID string,
	attemptID string,
	node PlanNode,
	reusedSource bool,
	status ExecutionStatus,
	handle ExecutionHandle,
	alloc WorktreeAllocation,
	adoptedBaseline map[string]string,
	hasAdoptedBaseline bool,
) {
	bgCtx := context.Background()
	workDir := alloc.WorktreePath
	if workDir == "" {
		workDir = handle.WorktreePath
	}
	workBranch := alloc.Branch
	origBaseRef := alloc.BaseRef
	bgCtx = s.collectLocalEvidence(bgCtx, scope, taskID, attemptID, node.ID, &status, workDir, alloc.WorkspacePath)
	s.afterStep(scope, taskID, node, alloc, workDir, &status)

	if status.State == "completed" {
		if workDir != "" && s.workspace != nil {
			// Git measures the change; a plain folder has only the worker's report.
			if alloc.IsGit {
				status.ChangedFiles = nil
			}
			status.CandidateRef = ""
			// Item C / Round 3 Points 3, 4, 6: Capture candidate commit cleanly and NEVER ignore errors!
			if reusedSource && !alloc.TaskOwned && node.Kind == "work" {
				// Only enforce baseline when workspace is actually a Git repo.
				if s.workspace.CommitSHA(bgCtx, workDir) != "" {
					if !hasAdoptedBaseline {
						// Missing persisted baseline after restart: NEVER sweep in all
						// uncommitted owner edits — surface an owner decision instead!
						s.completeAttempt(scope, taskID, attemptID, node.ID, ExecutionStatus{
							State:     "uncertain",
							Uncertain: true,
							Error:     "missing pre-step dirty baseline for adopted owner session; confirm which changes belong to this step before continuing",
						}, workDir, origBaseRef)
						return
					}
					candAlloc, candSHA, stepChanged, cerr := s.workspace.CaptureAdoptedSessionCandidate(bgCtx, workDir, taskID, node.ID, origBaseRef, adoptedBaseline)
					if cerr != nil {
						status.State = "failed"
						status.Error = "capture adopted session candidate failed: " + cerr.Error()
					} else {
						if candAlloc.TaskOwned {
							workDir = candAlloc.WorktreePath
							workBranch = candAlloc.Branch
							s.recordAttemptHandle(scope, taskID, attemptID, node.ID, handle.ExternalSessionID, workDir, workBranch, true, origBaseRef, "", adoptedBaseline, hasAdoptedBaseline)
						}
						if candSHA != "" {
							status.CandidateRef = candSHA
						}
						if len(stepChanged) > 0 {
							status.ChangedFiles = stepChanged
						}
					}
				}
			} else if alloc.TaskOwned && node.Kind == "work" {
				// Isolated task-owned worktree: commit candidate snapshot; never ignore error!
				snapSHA, serr := s.workspace.SnapshotTaskWorktree(bgCtx, workDir, taskID, node.ID)
				if serr != nil {
					status.State = "failed"
					status.Error = "snapshot task worktree failed: " + serr.Error()
				} else if snapSHA != "" {
					status.CandidateRef = snapSHA
				}
			}
			if status.State == "completed" {
				if status.CandidateRef == "" || (alloc.IsGit && !reusedSource && !alloc.TaskOwned) {
					status.CandidateRef = s.workspace.HeadSHA(bgCtx, workDir)
				}
				if len(status.ChangedFiles) == 0 {
					var cerr error
					if status.ChangedFiles, cerr = s.workspace.ChangedFiles(bgCtx, workDir, origBaseRef); cerr != nil {
						status.State = "failed" // Nobody can tell whether it stayed in its files.
						status.Error = "read the changed files failed: " + cerr.Error()
					}
				}
				if status.State == "completed" && alloc.TaskOwned && node.Kind == "work" {
					// A worker or an earlier checkpoint can commit a cache folder.
					// Take those files out of the candidate but leave them on disk.
					sha, changed, rerr := s.workspace.removeNewCacheArtifacts(bgCtx, workDir, origBaseRef, taskID, node.ID)
					if rerr != nil {
						s.logger.Warn("Could not take cache files out of the candidate", "task", taskID, "node", node.ID, "error", rerr)
					} else if sha != "" {
						status.CandidateRef = sha
						status.ChangedFiles = changed
					}
				}
				// Verify edits stayed within declared scope paths.
				outOfScope := InspectScope(status.ChangedFiles, node.ScopePaths)
				if len(outOfScope) > 0 {
					outOfScope = s.withoutInheritedFiles(bgCtx, scope, taskID, node, alloc, workDir, outOfScope)
				}
				if len(outOfScope) > 0 && status.confirmed && alloc.TaskOwned && s.leaveOut(bgCtx, scope, taskID, node, alloc, workDir, origBaseRef, outOfScope, &status) {
					status.accept("Lana left out " + limitedPathList(outOfScope) + ", which is outside the files of this step")
				} else if len(outOfScope) > 0 && status.confirmed {
					// The action stays done, but these files do not go into the project.
					status.CandidateRef, status.ChangedFiles = cmp.Or(origBaseRef, status.CandidateRef), nil
					status.accept("Lana left out its files, because it changed " + limitedPathList(outOfScope))
				} else if len(outOfScope) > 0 {
					status.State = "failed"
					status.Error = fmt.Sprintf("out-of-scope edits detected: %s", limitedPathList(outOfScope))
				}
			}
		} else if node.Kind == "review" {
			status.CandidateRef = ""
		}
		if status.collected != nil && workDir != "" {
			status.collected.diff(s.workspace, bgCtx, node.Kind, workDir, origBaseRef, alloc.StartRef)
		}
		_, asks := parseQuestion(status.Summary)
		asks = asks && node.Kind == "work" && !reusedSource
		if scope.Kind == ScopeProject && node.Kind == "work" && status.State == "completed" && !asks {
			s.checkStepResult(bgCtx, &status, node, alloc, workDir)
			if status.confirmed && status.State == "failed" {
				status.accept(status.Error)
			}
		}
		rejects := status.Result != nil && status.Result.Outcome == OutcomeInvalidInput
		// Run automated verification checks independently (never trust worker self-report alone!).
		// The work of a step that asks is not finished, so its checks come later.
		if status.State == "completed" && !asks && !rejects {
			for _, g := range node.Checks {
				if g.Kind == "automated_check" && strings.TrimSpace(g.Command) != "" {
					res := s.verify(bgCtx, nil, attemptID, workDir, g.Command, "")
					if status.collected != nil {
						status.collected.runtime(g.Name, res.evidenceOutput)
					}
					if !res.Passed && status.confirmed {
						status.accept(fmt.Sprintf("the check %q failed (exit %d)", g.Name, res.ExitCode))
					} else if !res.Passed {
						status.State = "failed"
						status.Error = fmt.Sprintf("verification check %q failed (exit %d): %s", g.Name, res.ExitCode, res.Output)
						break
					}
				}
			}
		}
	}
	_ = workBranch
	if scope.Kind == ScopeProject && (status.State == "canceled" || status.State == "failed" && errorCode(status, s.now()) != CodeOutOfScope) {
		status.checkpoint = s.checkpoint(bgCtx, taskID, node, workDir, origBaseRef, alloc.TaskOwned)
	}
	s.keepOutputs(scope, taskID, node, alloc, workDir, &status)
	if status.release != nil {
		status.release()
	}
	s.completeAttempt(scope, taskID, attemptID, node.ID, status, workDir, origBaseRef)
}

func (s *Service) runRemoteNodeAttempt(
	scope Scope,
	taskID string,
	node PlanNode,
	att Attempt,
	remoteWorkspace string,
	leaseKey string,
	priorDiag string,
) {
	var releaseOnce sync.Once
	releaseLease := func() { releaseOnce.Do(func() { s.admission.Release(leaseKey) }) }
	defer releaseLease()
	ctx := s.rootContext()

	// A cancel during preflight cannot get a receipt for an undispatched attempt.
	dispatched := false
	defer func() {
		if dispatched {
			return
		}
		mu := s.scopeMutex(scope.Key())
		mu.Lock()
		defer mu.Unlock()
		cur, err := s.store.GetTask(ctx, scope.Key(), taskID)
		if err == nil && slices.ContainsFunc(cur.Attempts, func(a Attempt) bool { return a.ID == att.ID && a.State == "canceling" }) {
			_, _ = s.settleRemoteCancel(ctx, scope, cur, att.ID, node.ID)
		}
	}()
	s.mu.RLock()
	peers := s.peers
	s.mu.RUnlock()
	if peers == nil {
		s.markRemoteDisconnectedOrFailed(scope, taskID, att.ID, node.ID, false, "peer transport unavailable")
		return
	}

	// 1. Check destination capabilities & online status first (REQ-OR-18, AC-OR-19).
	caps, err := peers.Capabilities(ctx, att.DeviceID)
	if err != nil || !caps.Online || !caps.AllowInbound {
		s.markRemoteDisconnectedOrFailed(scope, taskID, att.ID, node.ID, false, fmt.Sprintf("device %s is offline or not accepting inbound execution", att.DeviceID))
		return
	}
	if len(caps.Executors) > 0 && !slices.Contains(caps.Executors, att.Executor) {
		s.markRemoteDisconnectedOrFailed(scope, taskID, att.ID, node.ID, false, fmt.Sprintf("executor %s unavailable on device %s", att.Executor, att.DeviceID))
		return
	}

	// 2. Dispatch with generation fencing & durable receipt.
	req := RemoteDispatchRequest{
		StructuredReview:   node.Kind == "review" && strings.Contains(node.Instructions, "fenced lana-review"),
		AttemptID:          att.ID,
		TaskID:             taskID,
		Scope:              scope,
		NodeID:             node.ID,
		AuthorityDevice:    s.LocalDeviceID(),
		Role:               executionRole(node),
		DispatchKey:        att.DispatchKey,
		Generation:         att.LeaseGeneration,
		Executor:           att.Executor,
		ProfileID:          att.ProfileID,
		ProviderID:         att.ProviderID,
		ModelID:            att.ModelID,
		Effort:             att.Effort,
		WorkspacePath:      remoteWorkspace,
		BaseRef:            att.BaseRef,
		Title:              node.Title,
		Goal:               node.Goal,
		Instructions:       node.Instructions,
		ScopePaths:         node.ScopePaths,
		AcceptanceCriteria: node.AcceptanceCriteria,
	}
	s.addRemoteEvidence(ctx, &req, node)
	if priorDiag != "" {
		req.Instructions = strings.TrimSpace(req.Instructions + "\nPrior diagnostic: " + RedactSensitive(priorDiag))
	}
	cur, err := s.store.GetTask(ctx, scope.Key(), taskID)
	if err != nil || cur.State == TaskCanceling || cur.State == TaskCanceled || !slices.ContainsFunc(cur.Attempts, func(a Attempt) bool { return a.ID == att.ID && (a.State == "running" || a.State == "queued") }) {
		return
	}
	dispatched = true
	receipt, err := peers.Dispatch(ctx, att.DeviceID, req)
	if err != nil {
		// A refusal is an answer: nothing runs there, so a cancel can settle here.
		dispatched = !errors.Is(err, ErrForbidden)
		// Without an answer the laptop may already work, so Tick asks it first.
		unknown := dispatched && !errors.Is(err, ErrNotFound) && scope.Kind == ScopeProject
		s.markRemoteDisconnectedOrFailed(scope, taskID, att.ID, node.ID, unknown, err.Error())
		return
	}

	// A cancel sent before the laptop knew this attempt found nothing to stop.
	if cur, err := s.store.GetTask(ctx, scope.Key(), taskID); err == nil && slices.ContainsFunc(cur.Attempts, func(a Attempt) bool { return a.ID == att.ID && (a.State == "canceling" || a.State == "canceled") }) {
		_, _ = s.ReconcileRemoteAttempt(ctx, scope, taskID, att.ID)
	}

	s.followRemote(ctx, scope, taskID, node, att, remoteWorkspace, receipt, releaseLease)
}

// followRemote watches the receipt until completion, cancellation or
// disconnect (AC-OR-20).
func (s *Service) followRemote(ctx context.Context, scope Scope, taskID string, node PlanNode, att Attempt, remoteWorkspace string, receipt RemoteAttemptReceipt, releaseLease func()) {
	peers := s.peerTransport()
	if peers == nil {
		return
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if receipt.State == "completed" || receipt.State == "failed" || receipt.State == "canceled" {
			releaseLease()
			s.completeAttempt(scope, taskID, att.ID, node.ID, ExecutionStatus{
				collected:    s.receiveEvidence(ctx, peers, scope, att, receipt),
				ChangedFiles: receipt.ChangedFiles,
				State:        receipt.State,
				Summary:      RedactSensitive(receipt.Summary),
				Error:        RedactSensitive(receipt.Error),
				CandidateRef: receipt.CandidateRef,
				Outputs:      sanitizeOutputs(receipt.Outputs),
				Usage:        receipt.Usage,
			}, remoteWorkspace, att.BaseRef)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			st, perr := peers.AttemptStatus(ctx, att.DeviceID, att.ID)
			if perr != nil {
				// Peer disconnected mid-write: retain ownership, mark disconnected, DO NOT start a second writer (AC-OR-20)!
				s.markRemoteDisconnectedOrFailed(scope, taskID, att.ID, node.ID, true, fmt.Sprintf("device %s disconnected while attempt was active; waiting to reconcile", att.DeviceID))
				return
			}
			receipt = st
		}
	}
}

// ReconcileRemoteAttempt reconciles a disconnected remote attempt once the peer
// reconnects, enforcing cancellation finality and rejecting stale completions (AC-OR-20).
func (s *Service) ReconcileRemoteAttempt(ctx context.Context, scope Scope, taskID, attemptID string) (Task, error) {
	task, err := s.store.GetTask(ctx, scope.Key(), taskID)
	if err != nil {
		return Task{}, err
	}
	s.mu.RLock()
	peers := s.peers
	s.mu.RUnlock()
	if peers == nil {
		return task, codedErr(ErrDeviceOffline, "device_offline", "peer transport unavailable", nil)
	}
	var att *Attempt
	for i := range task.Attempts {
		if task.Attempts[i].ID == attemptID {
			att = &task.Attempts[i]
			break
		}
	}
	if att == nil {
		return task, ErrNotFound
	}
	// Stop attempt also requires a fenced cancel, even while the task awaits input.
	if task.State == TaskCanceling || task.State == TaskCanceled || att.State == "canceled" || att.State == "canceling" {
		receipt, err := peers.Cancel(ctx, att.DeviceID, RemoteCancelRequest{
			AttemptID:       att.ID,
			AuthorityDevice: s.LocalDeviceID(),
			Generation:      att.LeaseGeneration,
			Reason:          task.Reason,
		})
		if errors.Is(err, ErrNotFound) {
			return task, err
		}
		if err != nil {
			return task, codedErr(ErrDeviceOffline, "device_offline", err.Error(), nil)
		}
		if (receipt.State != "canceled" && receipt.State != "completed" && receipt.State != "failed") || receipt.Generation < att.LeaseGeneration {
			return task, codedErr(ErrControlConflict, "cancel_pending", "remote cancellation not confirmed", nil)
		}
		mu := s.scopeMutex(scope.Key())
		mu.Lock()
		defer mu.Unlock()
		cur, err := s.store.GetTask(ctx, scope.Key(), taskID)
		if err != nil {
			return Task{}, err
		}
		return s.settleRemoteCancel(ctx, scope, cur, attemptID, att.NodeID)
	}

	if att.TaskOwnedWorktree {
		return task, nil // Its own waiter asks until the laptop is back.
	}
	receipt, err := peers.AttemptStatus(ctx, att.DeviceID, att.ID)
	if errors.Is(err, ErrNotFound) && task.project() {
		// The step never reached the laptop, so another try cannot run twice.
		s.markRemoteDisconnectedOrFailed(scope, taskID, att.ID, att.NodeID, false, "The step did not arrive: the laptop is offline or lost the connection.")
		return s.GetTask(ctx, scope, taskID)
	}
	if err != nil {
		return task, codedErr(ErrDeviceOffline, "device_offline", err.Error(), nil)
	}
	if receipt.State == "running" || receipt.State == "accepted" {
		if i := findNodeIndex(task.Plan.Nodes, att.NodeID); i >= 0 && att.Disconnected && task.project() && s.markRemoteBack(scope, taskID, att.ID, att.NodeID) {
			node, back := task.Plan.Nodes[i], *att
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				s.adoptSlot(task, node, back)
				release := sync.OnceFunc(func() { s.admission.Release(attemptLease(scope, taskID, back.ID)) })
				defer release()
				s.followRemote(s.rootContext(), scope, taskID, node, back, receipt.WorkspacePath, receipt, release)
			}()
		}
		return task, nil
	}
	if receipt.Generation < att.LeaseGeneration {
		return task, codedErr(ErrStaleGeneration, "stale_generation", "remote receipt generation is stale", nil)
	}
	s.completeAttempt(scope, taskID, att.ID, att.NodeID, ExecutionStatus{
		collected:    s.receiveEvidence(ctx, peers, scope, *att, receipt),
		ChangedFiles: receipt.ChangedFiles,
		State:        receipt.State,
		Summary:      RedactSensitive(receipt.Summary),
		Error:        RedactSensitive(receipt.Error),
		CandidateRef: receipt.CandidateRef,
		Outputs:      sanitizeOutputs(receipt.Outputs),
		Usage:        receipt.Usage,
	}, receipt.WorkspacePath, att.BaseRef)
	return s.GetTask(ctx, scope, taskID)
}

// Caller holds the scope lock and has proof the remote attempt cannot still run.
func (s *Service) settleRemoteCancel(ctx context.Context, scope Scope, cur Task, attemptID, nodeID string) (Task, error) {
	prevRev := cur.Revision
	now := s.now().UTC()
	if i := slices.IndexFunc(cur.Attempts, func(a Attempt) bool { return a.ID == attemptID && a.State == "canceling" }); i >= 0 && cur.State != TaskCanceling && cur.State != TaskCanceled {
		// A pause stopped it, so its step goes on later.
		stages, _, _ := s.resolveStagesForScope(ctx, scope, cur.BoardID)
		var events []Event
		cur.stopConfirmed(i, "", stages, &events, now)
		cur.Revision++
		cur.UpdatedAt = now
		_, err := s.store.SaveTask(ctx, cur, prevRev, events, nil)
		cur.AllowedActions = s.computeAllowedActions(cur)
		cur.NormalizeSlices()
		return cur, err
	}
	for i := range cur.Attempts {
		if cur.Attempts[i].ID == attemptID {
			cur.Attempts[i].State = "canceled"
			cur.Attempts[i].Disconnected = false
			cur.Attempts[i].ReconciliationStatus = "reconciled"
			cur.Attempts[i].EndedAt = &now
		}
	}
	eventType := "attempt.canceled"
	if cur.State == TaskCanceling || cur.State == TaskCanceled {
		for i := range cur.Plan.Nodes {
			if cur.Plan.Nodes[i].ID == nodeID {
				cur.Plan.Nodes[i].State = NodeCanceled
				cur.Plan.Nodes[i].Disconnected = false
			}
		}
		if !slices.ContainsFunc(cur.Attempts, func(a Attempt) bool { return a.State == "canceling" || a.State == "running" || a.State == "queued" }) {
			cur.State = TaskCanceled
			cur.Outcome = "canceled"
			if cur.Reason == waitingForLaptopCancel {
				cur.Reason = "canceled by owner"
			}
			eventType = "task.canceled"
		}
	}
	cur.Revision++
	cur.UpdatedAt = now
	ev := taskEvent(scope, cur, eventType, "system", map[string]any{"reconciled_attempt": attemptID}, now)
	_, err := s.store.SaveTask(ctx, cur, prevRev, []Event{ev}, nil)
	cur.AllowedActions = s.computeAllowedActions(cur)
	cur.NormalizeSlices()
	return cur, err
}

func (s *Service) markRemoteDisconnectedOrFailed(scope Scope, taskID, attemptID, nodeID string, disconnected bool, reason string) {
	ctx := context.Background()
	mu := s.scopeMutex(scope.Key())
	mu.Lock()
	defer mu.Unlock()

	task, err := s.store.GetTask(ctx, scope.Key(), taskID)
	if err != nil {
		return
	}
	if task.State == TaskCanceled || task.State == TaskCanceling || !slices.ContainsFunc(task.Attempts, func(a Attempt) bool {
		return a.ID == attemptID && a.NodeID == nodeID && a.PlanRevision >= task.PlanRevision && (a.State == "running" || a.State == "queued")
	}) {
		return
	}
	prevRev := task.Revision
	now := s.now().UTC()
	for i := range task.Attempts {
		if task.Attempts[i].ID == attemptID {
			if disconnected {
				task.Attempts[i].Disconnected = true
				task.Attempts[i].ReconciliationStatus = "pending"
				task.Attempts[i].Error = reason
			} else {
				task.Attempts[i].State = "failed"
				task.Attempts[i].Error = reason
				task.Attempts[i].EndedAt = &now
			}
			break
		}
	}
	if nIdx := findNodeIndex(task.Plan.Nodes, nodeID); nIdx >= 0 {
		if disconnected {
			task.Plan.Nodes[nIdx].Disconnected = true
			task.Plan.Nodes[nIdx].Reason = reason
		} else {
			task.Plan.Nodes[nIdx].State = NodeFailed
			task.Plan.Nodes[nIdx].Reason = reason
		}
	}
	if task.project() && !disconnected {
		s.remoteUnavailable(ctx, &task, attemptID, nodeID, reason, prevRev, now)
		return
	}
	evType := "attempt.failed"
	if disconnected {
		evType = "attempt.disconnected"
	} else {
		stages, _, _ := s.resolveStagesForScope(ctx, scope, task.BoardID)
		task.State = TaskNeedsInput
		task.ReturnStageID = task.StageID
		task.StageID = findStageByKind(stages, StageNeedYou, StageNeedYou)
		task.Reason = reason
	}
	task.Revision++
	task.UpdatedAt = now
	ev := taskEvent(scope, task, evType, "system", map[string]any{"attempt_id": attemptID, "node_id": nodeID, "reason": reason}, now)
	_, _ = s.store.SaveTask(ctx, task, prevRev, []Event{ev}, nil)
}

func (s *Service) recordAttemptHandle(scope Scope, taskID, attemptID, nodeID, externalSessionID, worktreePath, worktreeBranch string, taskOwned bool, baseRef, startRef string, adoptedBaseline map[string]string, hasAdoptedBaseline bool) {
	ctx := context.Background()
	mu := s.scopeMutex(scope.Key())
	mu.Lock()
	defer mu.Unlock()
	task, err := s.store.GetTask(ctx, scope.Key(), taskID)
	if err != nil {
		return
	}
	prevRev := task.Revision
	now := s.now().UTC()
	for i := range task.Attempts {
		if task.Attempts[i].ID == attemptID {
			task.Attempts[i].ExternalSessionID = externalSessionID
			if worktreePath != "" {
				task.Attempts[i].WorktreePath = worktreePath
			}
			if worktreeBranch != "" {
				task.Attempts[i].WorktreeBranch = worktreeBranch
			}
			task.Attempts[i].TaskOwnedWorktree = taskOwned
			if baseRef != "" {
				task.Attempts[i].BaseRef = baseRef
			}
			if startRef != "" {
				task.Attempts[i].StartRef = startRef
			}
			if hasAdoptedBaseline {
				task.Attempts[i].HasAdoptedBaseline = true
				cp := make(map[string]string, len(adoptedBaseline))
				for k, v := range adoptedBaseline {
					cp[k] = v
				}
				task.Attempts[i].AdoptedBaseline = cp
			}
			break
		}
	}
	if nIdx := findNodeIndex(task.Plan.Nodes, nodeID); nIdx >= 0 {
		if worktreePath != "" {
			task.Plan.Nodes[nIdx].WorktreePath = worktreePath
		}
		if worktreeBranch != "" {
			task.Plan.Nodes[nIdx].WorktreeBranch = worktreeBranch
		}
		task.Plan.Nodes[nIdx].TaskOwnedWorktree = taskOwned
	}
	var events []Event
	if externalSessionID != "" {
		events = append(events, taskEvent(scope, task, "attempt.session_bound", "system", map[string]any{
			"attempt_id":          attemptID,
			"node_id":             nodeID,
			"external_session_id": externalSessionID,
			"worktree_path":       worktreePath,
			"worktree_branch":     worktreeBranch,
		}, now))
	}
	task.Revision++
	task.UpdatedAt = now
	_, _ = s.store.SaveTask(ctx, task, prevRev, events, nil)
}

func (s *Service) completeAttempt(scope Scope, taskID, attemptID, nodeID string, status ExecutionStatus, worktreePath, baseRef string) {
	ctx := context.Background()
	mu := s.scopeMutex(scope.Key())
	mu.Lock()

	task, err := s.store.GetTask(ctx, scope.Key(), taskID)
	if err != nil {
		mu.Unlock()
		return
	}
	prevRev := task.Revision
	now := s.now().UTC()
	var events []Event

	isStructuredReview := func() bool {
		if len(task.DoneWhen) == 0 {
			return false
		}
		idx := findNodeIndex(task.Plan.Nodes, nodeID)
		return idx >= 0 && task.Plan.Nodes[idx].Kind == "review"
	}

	// Confirmed cancellation can NEVER be overwritten by a delayed completion (REQ-OR-07, AC-OR-05, AC-OR-20)!
	if task.State == TaskCanceled || task.State == TaskCanceling {
		if (status.State == "completed" || status.State == "failed" || status.State == "canceled") && slices.ContainsFunc(task.Attempts, func(a Attempt) bool { return a.ID == attemptID && a.State == "canceling" }) {
			_, _ = s.settleRemoteCancel(ctx, scope, task, attemptID, nodeID)
			mu.Unlock()
			return
		}
		summary := RedactSensitive(status.Summary)
		if isStructuredReview() && lastReviewBlock(status.Summary) != "" {
			summary = "Review finished after the task was canceled."
		}
		for i := range task.Attempts {
			if task.Attempts[i].ID == attemptID {
				task.Attempts[i].ReconciliationStatus = "reconciled"
				task.Attempts[i].Summary = summary
				if task.Attempts[i].State == "running" || task.Attempts[i].State == "queued" || task.Attempts[i].State == "canceling" {
					task.Attempts[i].State = "canceled"
				}
				if task.Attempts[i].EndedAt == nil {
					task.Attempts[i].EndedAt = &now
				}
			}
		}
		events = append(events, taskEvent(scope, task, "attempt.late_result_ignored", "system", map[string]any{"attempt_id": attemptID, "state": status.State}, now))
		task.Revision++
		task.UpdatedAt = now
		if _, err := s.store.SaveTask(ctx, task, prevRev, events, nil); err == nil {
			s.evidence.cleanupAttempt(task.ID, attemptID)
		}
		mu.Unlock()
		return
	}

	attIdx := -1
	for i := range task.Attempts {
		if task.Attempts[i].ID == attemptID {
			attIdx = i
			break
		}
	}
	if attIdx < 0 {
		mu.Unlock()
		return
	}
	att := &task.Attempts[attIdx]
	s.observeAttempt(att)
	if p, ok := s.progress.Load(attemptID); ok {
		att.Progress = p.(*StepProgress)
	}
	// Superseded attempt from an older plan revision (or whose step changed) cannot silently advance the graph!
	if att.State == "superseded" || (att.PlanRevision < task.PlanRevision && (att.State == "running" || att.State == "queued" || att.State == "canceling" || att.State == "canceled")) {
		att.State = "superseded"
		att.ReconciliationStatus = "reconciled"
		summary := RedactSensitive(status.Summary)
		if isStructuredReview() && lastReviewBlock(status.Summary) != "" {
			summary = "Review superseded by a newer plan."
		}
		att.Summary = summary
		if att.EndedAt == nil {
			att.EndedAt = &now
		}
		dispatchNext := false
		if nIdx := findNodeIndex(task.Plan.Nodes, nodeID); nIdx >= 0 {
			node := &task.Plan.Nodes[nIdx]
			if (node.State == NodeRunning || node.State == NodeReviewing) && !nodeHasActiveAttempt(task.Attempts, node.ID) {
				node.State = NodePending
				node.Reason = "result superseded by newer plan"
				if task.State == TaskReviewing {
					task.State = TaskQueued
				}
				dispatchNext = true
			}
		}
		events = append(events, taskEvent(scope, task, "attempt.superseded_result", "system", map[string]any{"attempt_id": attemptID}, now))
		task.settlePause(&events, now)
		task.Revision++
		task.UpdatedAt = now
		task.Progress = ComputeProgress(task.Plan)
		task.AllowedActions = s.computeAllowedActions(task)
		if _, err := s.store.SaveTask(ctx, task, prevRev, events, nil); err != nil {
			mu.Unlock()
			s.logger.Error("Could not save superseded attempt result", "attempt", att.ID, "error", err)
			return
		}
		s.evidence.cleanupAttempt(task.ID, att.ID)
		mu.Unlock()
		if status.returned() {
			s.releaseRemoteEvidence(ctx, *att)
		}
		if dispatchNext && !s.disableAutoExec {
			s.DispatchReadyNodes(ctx, scope, task.ID)
		}
		if !s.disableAutoExec {
			s.PumpQueuedTasks(ctx)
		}
		return
	}
	// Enforce exactly-once completion: if this attempt already reached a
	// terminal state, ignore duplicate completions (Round 2 Item E).
	if att.State != "running" && att.State != "queued" && att.State != "canceling" {
		mu.Unlock()
		return
	}
	if att.State == "canceling" && (status.State != "completed" || att.stoppedByHand()) {
		// After a pause, a result that was already there still counts.
		stages, _, _ := s.resolveStagesForScope(ctx, scope, task.BoardID)
		att.Usage = status.Usage
		task.stopConfirmed(attIdx, status.checkpoint, stages, &events, now)
		task.Revision++
		task.UpdatedAt = now
		task.AllowedActions = s.computeAllowedActions(task)
		if _, err := s.store.SaveTask(ctx, task, prevRev, events, nil); err == nil {
			s.evidence.cleanupAttempt(task.ID, attemptID)
		}
		mu.Unlock()
		return
	}
	// A late result of a stopped attempt must not change a skipped node.
	if nIdx := findNodeIndex(task.Plan.Nodes, nodeID); nIdx >= 0 && task.Plan.Nodes[nIdx].State == NodeSkipped {
		att.State = "canceled"
		att.ReconciliationStatus = "reconciled"
		att.Summary = RedactSensitive(status.Summary)
		if att.EndedAt == nil {
			att.EndedAt = &now
		}
		events = append(events, taskEvent(scope, task, "attempt.late_result_ignored", "system", map[string]any{"attempt_id": attemptID, "state": status.State}, now))
		task.Revision++
		task.UpdatedAt = now
		if _, err := s.store.SaveTask(ctx, task, prevRev, events, nil); err == nil {
			s.evidence.cleanupAttempt(task.ID, attemptID)
		}
		mu.Unlock()
		return
	}

	task.recordOriginals(status.originals, now)
	task.acceptEvidence(att, &status, now)
	if status.collected != nil {
		events = append(events, taskEvent(scope, task, "evidence.collected", "system", map[string]any{"attempt_id": att.ID, "count": len(status.collected.Items), "errors": att.EvidenceErrors}, now))
	}
	if i := findNodeIndex(task.Plan.Nodes, nodeID); i >= 0 && task.project() && task.Plan.Nodes[i].Kind == "work" && status.State == "completed" && !status.checked {
		if _, asks := parseQuestion(status.Summary); !asks {
			// This result was checked elsewhere, so its files stay reported.
			s.checkStepResult(ctx, &status, task.Plan.Nodes[i], WorktreeAllocation{}, "")
		}
	}
	att.Usage = status.Usage
	att.Summary = RedactSensitive(status.Summary)
	att.Error = RedactSensitive(status.Error)
	att.Result, att.ErrorCode = status.Result, errorCode(status, now)
	if att.CandidateRef != "" && len(task.DoneWhen) > 0 && status.State == "completed" {
		if idx := findNodeIndex(task.Plan.Nodes, nodeID); idx >= 0 && task.Plan.Nodes[idx].Kind == "review" {
			if status.CandidateRef == "" || worktreePath == "" {
				status.CandidateRef = att.CandidateRef
			}
			if att.CandidateRef != status.CandidateRef {
				status.State = "uncertain"
				att.Error = "Candidate changed during review"
			}
		}
	}
	att.CandidateRef = status.CandidateRef
	if len(status.ChangedFiles) > 0 {
		att.ChangedFiles = slices.Clone(status.ChangedFiles)
		s.observeAttempt(att)
	}
	att.Disconnected = false
	if worktreePath != "" {
		att.WorktreePath = worktreePath
	}
	if baseRef != "" {
		att.BaseRef = baseRef
	}
	att.EndedAt = &now

	nIdx := findNodeIndex(task.Plan.Nodes, nodeID)
	stages, _, _ := s.resolveStagesForScope(ctx, scope, task.BoardID)
	settings, _ := s.loadOrDefaultSettings(ctx, scope)
	dispatchNext := false
	outcome := status.State
	if nIdx >= 0 && task.Plan.Nodes[nIdx].Kind == planNodeKind && (outcome == "completed" || outcome == "failed" && status.Error != restartInterruption) {
		outcome = "planned"
	}
	rejected := task.project() && task.State == TaskFailed
	stageID, reason, asked := task.StageID, task.Reason, len(task.Decisions)
	var question stepQuestion
	if nIdx >= 0 {
		switch n := task.Plan.Nodes[nIdx]; {
		case n.Kind == answerNodeKind && status.Error != restartInterruption:
			outcome = "answered"
		case n.Kind == "work" && outcome == "completed" && status.Result != nil && status.Result.Outcome == OutcomeInvalidInput:
			outcome = "input_rejected"
			att.NotActed = n.SideEffectRisk && status.Result.Acted != nil && !*status.Result.Acted
		case n.Kind == "work" && outcome == "completed" && !att.ReusedSourceSession && att.Executor != ownerExecutor:
			// An agent in the owner's own pane asks the owner there.
			if q, ok := parseQuestion(status.Summary); ok {
				question, outcome = q, "asked"
				att.NotActed = n.SideEffectRisk && q.Acted != nil && !*q.Acted
			}
		}
	}

	if nIdx >= 0 && task.project() && status.State == "failed" && transportFailure(*att) {
		// A review, a plan or an answer that lost its connection says nothing yet.
		n := &task.Plan.Nodes[nIdx]
		if n.Kind != "work" && !n.SideEffectRisk && s.recoverStep(ctx, &task, n, att, 0, settings, stages, &events, now) {
			outcome = "reconnect"
		}
	}

	switch outcome {
	case "reconnect":
		att.State, att.ReconciliationStatus = "failed", "reconciled"
		if task.State == TaskReviewing {
			task.State = TaskQueued
		}
		dispatchNext = true

	case "planned":
		dispatchNext = s.finishPlanning(ctx, scope, &task, attIdx, status, stages, &events, now)

	case "asked":
		s.askQuestion(ctx, &task, &task.Plan.Nodes[nIdx], att, question, settings, &events, now)
		dispatchNext, _ = s.finishTask(ctx, &task, nodeID, status.CandidateRef, stages, &events, now)

	case "input_rejected":
		s.rejectInput(ctx, &task, nIdx, att, *status.Result.InputProblem, settings, stages, &events, now)
		dispatchNext, _ = s.finishTask(ctx, &task, nodeID, status.CandidateRef, stages, &events, now)

	case "answered":
		task.finishAnswer(&task.Plan.Nodes[nIdx], att, status, stages, &events, now)
		dispatchNext, _ = s.finishTask(ctx, &task, nodeID, "", stages, &events, now)

	case "uncertain":
		if isStructuredReview() && lastReviewBlock(att.Summary) != "" {
			att.Summary = ""
		}
		att.State = "uncertain"
		att.ReconciliationStatus = "uncertain"
		if nIdx >= 0 {
			task.Plan.Nodes[nIdx].State = NodeNeedsInput
			task.Plan.Nodes[nIdx].Reason = "uncertain execution outcome; reconciliation required"
		}
		dec := Decision{
			ID:           newID("dec"),
			TaskID:       task.ID,
			NodeID:       nodeID,
			AttemptID:    attemptID,
			Kind:         "reconcile_uncertain",
			Action:       "reconcile_uncertain_effect",
			Reason:       "Execution ended with uncertain side effects; verify before retrying",
			CandidateRef: status.CandidateRef,
			Choices:      []string{"approve", "retry", "cancel"},
			Status:       "pending",
			CreatedAt:    now,
		}
		task.Decisions = append(task.Decisions, dec)
		task.State = TaskNeedsInput
		task.ReturnStageID = task.StageID
		task.StageID = findStageByKind(stages, StageNeedYou, StageNeedYou)
		events = append(events, taskEvent(scope, task, "attempt.uncertain", "system", map[string]any{"attempt_id": attemptID, "decision_id": dec.ID}, now))

	case "completed":
		if task.checkEvidence(nIdx, att, status, settings, stages, now, &events) {
			dispatchNext = task.State != TaskNeedsInput
			break
		}
		if task.deferStaleReview(nIdx, att) {
			if len(task.DoneWhen) > 0 && lastReviewBlock(att.Summary) != "" {
				att.Summary = "Review superseded by newer changes."
			}
			review := &task.Plan.Nodes[nIdx]
			if review.RetryCount >= max(1, task.ReviewLimit-1) {
				task.askReviewOwner(review, att, stages, now, "review_unclear", "Review inputs changed repeatedly. Retry with the latest candidate?", "retry", "cancel")
			} else {
				review.RetryCount++
				dispatchNext = true
			}
			break
		}
		// For independent review nodes, acceptance MUST be explicit (Round 3 Point 1):
		// vague output ("I looked around.") is "no clear verdict" (ask reviewer
		// once more within bounded retry, then owner decision); explicit rejection
		// always wins and returns work for bounded repair.
		if nIdx >= 0 && task.Plan.Nodes[nIdx].Kind == "review" && len(task.DoneWhen) > 0 {
			passed, dispatch := s.finishReview(ctx, &task, nIdx, att, settings, stages, now, &events)
			if !passed {
				dispatchNext = dispatch
				reason := task.Reason
				if att.Error != "" {
					reason = att.Error
				}
				if !task.leadHas(nodeID) {
					events = append(events, taskEvent(scope, task, "review.blocked", "system", map[string]any{"attempt_id": att.ID, "reason": reason, "review_round": task.ReviewRound}, now))
				}
				break
			}
		} else if nIdx >= 0 && task.Plan.Nodes[nIdx].Kind == "review" {
			verdict, rejectReason := EvaluateReviewVerdict(status.Summary, status.Outputs)
			if verdict == VerdictUnclear {
				att.State = "failed"
				att.ReconciliationStatus = "reconciled"
				att.Error = rejectReason
				node := &task.Plan.Nodes[nIdx]
				clarifyDiag := rejectReason + ". " + ReviewVerdictPromptInstruction
				task.Checks = append(task.Checks, CheckRecord{
					ID:           newID("chk"),
					TaskID:       task.ID,
					NodeID:       node.ID,
					AttemptID:    att.ID,
					GateID:       "independent_review",
					Kind:         "agent_review",
					Name:         node.Title,
					Reviewer:     node.Assignee,
					Status:       "failed",
					CandidateRef: status.CandidateRef,
					Observed:     RedactSensitive(status.Summary),
					Diagnostic:   clarifyDiag,
					CreatedAt:    now,
				})
				if node.RetryCount < 1 {
					// Ask the reviewer once more within bounded retry without discarding worker work.
					node.RetryCount++
					node.State = NodePending
					node.Reason = "no clear verdict; asking reviewer once more for explicit VERDICT line"
					task.State = TaskQueued
					task.StageID = findStageByKind(stages, StageReview, StageReview)
					dispatchNext = true
				} else {
					node.State = NodeNeedsInput
					node.Reason = rejectReason
					dec := Decision{
						ID:           newID("dec"),
						TaskID:       task.ID,
						NodeID:       node.ID,
						AttemptID:    att.ID,
						Kind:         "review_unclear",
						Action:       "resolve_review_verdict",
						Reason:       rejectReason,
						CandidateRef: status.CandidateRef,
						Choices:      []string{"approve", "retry", "reject", "cancel"},
						Status:       "pending",
						CreatedAt:    now,
					}
					task.Decisions = append(task.Decisions, dec)
					task.State = TaskNeedsInput
					task.ReturnStageID = task.StageID
					task.StageID = findStageByKind(stages, StageNeedYou, StageNeedYou)
					task.Reason = rejectReason
				}
				events = append(events, taskEvent(scope, task, "review.unclear", node.Assignee, map[string]any{
					"attempt_id": attemptID,
					"node_id":    nodeID,
					"reason":     rejectReason,
				}, now))
				break
			}
			if verdict == VerdictRejected && task.rejectEvidence(nIdx, att, rejectReason, settings, stages, now, &events) {
				dispatchNext = task.State != TaskNeedsInput
				break
			}
			if verdict == VerdictRejected {
				att.State = "failed"
				att.ReconciliationStatus = "reconciled"
				att.Error = rejectReason
				node := &task.Plan.Nodes[nIdx]
				task.Checks = append(task.Checks, CheckRecord{
					ID:           newID("chk"),
					TaskID:       task.ID,
					NodeID:       node.ID,
					AttemptID:    att.ID,
					GateID:       "independent_review",
					Kind:         "agent_review",
					Name:         node.Title,
					Reviewer:     node.Assignee,
					Status:       "failed",
					CandidateRef: status.CandidateRef,
					Observed:     RedactSensitive(status.Summary),
					Diagnostic:   rejectReason,
					CreatedAt:    now,
				})
				// Return the predecessor work node for bounded repair if within retry budget,
				// invalidating stale evidence and keeping skipped stages skipped.
				returnedToWork := false
				for _, depID := range node.DependsOn {
					if depIdx := findNodeIndex(task.Plan.Nodes, depID); depIdx >= 0 && task.Plan.Nodes[depIdx].Kind == "work" && task.Plan.Nodes[depIdx].State != NodeSkipped {
						workNode := &task.Plan.Nodes[depIdx]
						InvalidateEvidenceForNode(&task, workNode.ID, now)
						task.Checks = append(task.Checks, CheckRecord{
							ID:           newID("chk"),
							TaskID:       task.ID,
							NodeID:       workNode.ID,
							AttemptID:    att.ID,
							Kind:         "agent_review",
							Name:         "review_feedback",
							Reviewer:     node.Assignee,
							Status:       "failed",
							CandidateRef: workNode.CandidateRef,
							Diagnostic:   rejectReason,
							CreatedAt:    now,
						})
						limit := workNode.RetryLimit
						if limit <= 0 {
							limit = settings.Limits.DefaultRetryLimit
						}
						if limit <= 0 {
							limit = 1
						}
						if workNode.RetryCount < limit {
							workNode.RetryCount++
							workNode.State = NodePending
							workNode.Reason = "repair after review rejection: " + rejectReason
							node.State = NodePending
							node.Reason = "waiting for repaired candidate"
							task.State = TaskQueued
							task.StageID = findStageByKind(stages, StageInProgress, StageInProgress)
							dispatchNext = true
							returnedToWork = true
						}
					}
				}
				if !returnedToWork {
					node.State = NodeFailed
					node.Reason = rejectReason
					dec := Decision{
						ID:           newID("dec"),
						TaskID:       task.ID,
						NodeID:       node.ID,
						AttemptID:    att.ID,
						Kind:         "escalation",
						Action:       "resolve_review_rejection",
						Reason:       rejectReason,
						CandidateRef: status.CandidateRef,
						Choices:      []string{"retry", "reassign", "cancel"},
						Status:       "pending",
						CreatedAt:    now,
					}
					task.Decisions = append(task.Decisions, dec)
					task.State = TaskNeedsInput
					task.ReturnStageID = task.StageID
					task.StageID = findStageByKind(stages, StageNeedYou, StageNeedYou)
					task.Reason = rejectReason
				}
				events = append(events, taskEvent(scope, task, "review.rejected", node.Assignee, map[string]any{
					"attempt_id": attemptID,
					"node_id":    nodeID,
					"reason":     rejectReason,
				}, now))
				break
			}
		}

		att.State = "completed"
		att.ReconciliationStatus = "reconciled"
		if nIdx >= 0 {
			node := &task.Plan.Nodes[nIdx]
			node.State = NodePassed
			node.ResumeRef = ""
			node.RetryNote = ""
			node.Recovery = ""
			if task.staleInputs(*node, *att) && !task.reconciled(att.ID, "approve") {
				// The result is kept, but an input changed while it was made.
				node.State, node.Recheck = NodePending, true
			}
			if node.Kind == "review" && len(task.DoneWhen) > 0 {
				node.Reason = att.Summary
			} else {
				node.Reason = ""
			}
			node.WorktreePath = att.WorktreePath
			node.CandidateRef = status.CandidateRef
			node.Outputs = sanitizeOutputs(status.Outputs)

			if node.Kind == "work" || len(node.ExpectedOutputs) > 0 {
				task.recordOutputs(node, att, status, now)
			}
			// Record passing automated checks & independent review check records.
			reviewer, observed := "runtime", ""
			if status.confirmed && status.accepted != "" {
				reviewer, observed = "owner", RedactSensitive(att.Summary) // The owner's word counts, not the check.
			}
			for _, g := range node.Checks {
				if g.Kind == "automated_check" && (node.Kind != "review" || len(task.DoneWhen) == 0) {
					task.Checks = append(task.Checks, CheckRecord{
						ID:           newID("chk"),
						TaskID:       task.ID,
						NodeID:       node.ID,
						AttemptID:    att.ID,
						GateID:       g.ID,
						Kind:         g.Kind,
						Name:         g.Name,
						Reviewer:     reviewer,
						Status:       "passed",
						CandidateRef: status.CandidateRef,
						Observed:     observed,
						CreatedAt:    now,
					})
				}
			}
			if node.Kind == "review" {
				task.Checks = append(task.Checks, CheckRecord{
					ID:           newID("chk"),
					TaskID:       task.ID,
					NodeID:       node.ID,
					AttemptID:    att.ID,
					GateID:       "independent_review",
					Kind:         "agent_review",
					Name:         node.Title,
					Reviewer:     node.Assignee,
					Status:       "passed",
					CandidateRef: status.CandidateRef,
					Observed:     att.Summary,
					CreatedAt:    now,
				})
			}
		}
		events = append(events, taskEvent(scope, task, "attempt.completed", "system", map[string]any{
			"attempt_id":    attemptID,
			"node_id":       nodeID,
			"candidate_ref": status.CandidateRef,
		}, now))

		task.addProofStep(stages)
		dispatchNext, _ = s.finishTask(ctx, &task, nodeID, status.CandidateRef, stages, &events, now)

	default:
		// Failed attempt -> record check failure + bounded repair loop (REQ-OR-14, AC-OR-08).
		if isStructuredReview() && lastReviewBlock(att.Summary) != "" {
			att.Summary = ""
		}
		att.State = "failed"
		att.ReconciliationStatus = "reconciled"
		diag := RedactSensitive(status.Error)
		noQuota, quotaBack := quotaReached(diag, now)
		if !noQuota { // An empty plan says nothing about the work.
			task.Checks = append(task.Checks, CheckRecord{
				ID:           newID("chk"),
				TaskID:       task.ID,
				NodeID:       nodeID,
				AttemptID:    att.ID,
				Kind:         "automated_check",
				Name:         "execution_verification",
				Reviewer:     "runtime",
				Status:       "failed",
				CandidateRef: status.CandidateRef,
				Diagnostic:   diag,
				CreatedAt:    now,
			})
		}
		events = append(events, taskEvent(scope, task, "attempt.failed", "system", map[string]any{
			"attempt_id": attemptID,
			"node_id":    nodeID,
			"error":      diag,
		}, now))

		if nIdx >= 0 {
			node := &task.Plan.Nodes[nIdx]
			// Account fallback and waiting for quota must inherit work just like a retry.
			if task.project() && node.Kind == "work" && !node.SideEffectRisk && status.checkpoint != "" {
				att.Checkpoint, node.ResumeRef = status.checkpoint, status.checkpoint
			}
			retryLimit := node.RetryLimit
			if retryLimit <= 0 {
				retryLimit = settings.Limits.DefaultRetryLimit
			}
			if retryLimit <= 0 {
				retryLimit = 1
			}
			maxHandoffs := settings.Limits.MaxHandoffs
			if maxHandoffs <= 0 {
				maxHandoffs = 2
			}
			totalAttempts := 0
			for _, a := range task.Attempts {
				if ended, _ := quotaReached(a.Error, now); a.NodeID == node.ID && a.Error != restartInterruption && a.ErrorCode != CodeInvalidInput && !ended {
					totalAttempts++
				}
			}
			maxTotal := 1 + retryLimit + maxHandoffs

			att.NotActed = task.project() && node.SideEffectRisk && status.notStarted
			if node.SideEffectRisk && !att.NotActed {
				// Never auto-retry uncertain side effects (REQ-OR-14).
				node.State = NodeNeedsInput
				node.Reason = diag
				dec := Decision{
					ID:        newID("dec"),
					TaskID:    task.ID,
					NodeID:    node.ID,
					Kind:      "reconcile_uncertain",
					Action:    "reconcile_before_retry",
					Reason:    "Side-effect step failed; reconcile external state before retrying: " + diag,
					Choices:   []string{"retry", "cancel"},
					Status:    "pending",
					CreatedAt: now,
				}
				if task.project() { // The answer can be lost after the action went out.
					att.State, att.ReconciliationStatus = "uncertain", "uncertain"
					dec.AttemptID, dec.Choices = att.ID, []string{"approve", "retry", "cancel"}
				}
				task.Decisions = append(task.Decisions, dec)
				task.State = TaskNeedsInput
				task.ReturnStageID = task.StageID
				task.StageID = findStageByKind(stages, StageNeedYou, StageNeedYou)
			} else if noQuota && s.quotaAlternative(ctx, &task, node, att, quotaBack, stages, &events, now) {
				dispatchNext = true
			} else if noQuota {
				node.State = NodeNeedsInput
				dec := askQuota(&task, node, att.ID, diag, quotaBack, now)
				node.Reason = dec.Reason
				task.Decisions = append(task.Decisions, dec)
				task.State = TaskNeedsInput
				task.ReturnStageID = task.StageID
				task.StageID = findStageByKind(stages, StageNeedYou, StageNeedYou)
				task.Reason = dec.Reason
				events = append(events, taskEvent(scope, task, "decision.requested", "system", map[string]any{"decision_id": dec.ID, "node_id": node.ID}, now))
			} else if task.project() && node.Kind == "work" {
				if s.recoverStep(ctx, &task, node, att, retryLimit, settings, stages, &events, now) {
					dispatchNext = true
				} else {
					task.escalate(node.ID, att.ID, totalAttempts, diag, stages, &events, now)
					dispatchNext = true // Other branches go on.
				}
			} else if node.RetryCount < retryLimit {
				// Same-worker repair retry with exact redacted diagnostic (REQ-OR-14).
				node.RetryCount++
				node.State = NodePending
				node.Reason = "repair retry with diagnostic"
				dispatchNext = true
			} else if totalAttempts < maxTotal && !node.Pinned && node.Assignee != task.Coordinator {
				// Bounded handoff / coordinator takeover (AC-OR-08).
				node.Assignee = task.Coordinator
				node.ChoiceID = ""
				node.State = NodePending
				node.Reason = "coordinator takeover after worker retry exhausted"
				events = append(events, taskEvent(scope, task, "node.handoff", "system", map[string]any{"node_id": node.ID, "new_assignee": task.Coordinator}, now))
				dispatchNext = true
			} else {
				// Bounded attempts exhausted -> escalate to Need You (REQ-OR-14, AC-OR-08).
				node.State = NodeNeedsInput
				node.Reason = diag
				dec := Decision{
					ID:        newID("dec"),
					TaskID:    task.ID,
					NodeID:    node.ID,
					Kind:      "escalation",
					Action:    "resolve_failure",
					Reason:    fmt.Sprintf("Step %q failed after %d tries: %s", node.Title, totalAttempts, diag),
					Choices:   []string{"retry", "reassign", "cancel"},
					Status:    "pending",
					CreatedAt: now,
				}
				task.Decisions = append(task.Decisions, dec)
				task.State = TaskNeedsInput
				task.ReturnStageID = task.StageID
				task.StageID = findStageByKind(stages, StageNeedYou, StageNeedYou)
				task.Reason = dec.Reason
				events = append(events, taskEvent(scope, task, "decision.requested", "system", map[string]any{"decision_id": dec.ID, "node_id": node.ID}, now))
			}
		}
	}

	if rejected { // The owner ended the task. This late result only stays on its step.
		task.State, task.StageID, task.Reason, task.Decisions = TaskFailed, stageID, reason, task.Decisions[:asked]
	}
	task.settlePause(&events, now)
	task.syncQuestions(stages, now)
	if task.project() && task.State != TaskNeedsInput {
		dispatchNext = true // The other branches do not wait for this step.
	}
	task.trackUsage()
	task.Revision++
	task.UpdatedAt = now
	task.Progress = ComputeProgress(task.Plan)
	task.AllowedActions = s.computeAllowedActions(task)
	if _, err := s.store.SaveTask(ctx, task, prevRev, events, nil); err != nil {
		mu.Unlock()
		s.logger.Error("Could not save attempt result", "attempt", att.ID, "error", err)
		return
	}
	s.evidence.cleanupAttempt(task.ID, att.ID)
	mu.Unlock()
	if status.returned() {
		s.releaseRemoteEvidence(ctx, *att)
	}

	if task.State == TaskDone {
		s.maybeCaptureProjectLearning(ctx, task)
	}
	if dispatchNext && !s.disableAutoExec {
		s.DispatchReadyNodes(ctx, scope, task.ID)
	}
	if !s.disableAutoExec {
		s.PumpQueuedTasks(ctx)
	}
}

// releaseStrandedAttempt closes an attempt whose result was dropped by a plan
// change and makes its step runnable again. The worktree and branch stay, and
// a commit made there becomes the start of the next attempt.
func (s *Service) releaseStrandedAttempt(ctx context.Context, t *Task, idx int) {
	att := &t.Attempts[idx]
	att.State = "superseded"
	att.ReconciliationStatus = "reconciled"
	att.Disconnected = false
	n := findNodeIndex(t.Plan.Nodes, att.NodeID)
	if n < 0 {
		return
	}
	node := &t.Plan.Nodes[n]
	if (node.State != NodeRunning && node.State != NodeReviewing) || nodeHasActiveAttempt(t.Attempts, node.ID) {
		return
	}
	node.State = NodePending
	node.Reason = "result superseded by newer plan"
	node.Disconnected = false
	if t.State == TaskReviewing {
		t.State = TaskQueued
	}
	if node.Kind == "work" && att.TaskOwnedWorktree && att.WorktreePath != "" {
		if sha := s.workspace.CommitSHA(ctx, att.WorktreePath); sha != "" && sha != att.BaseRef {
			node.CandidateRef, node.ResumeRef = sha, sha
		}
	}
}

// ReconcileOnStartup inspects all active tasks persisted before daemon restart
// and reconciles in-flight attempts against real executors before resuming
// (REQ-OR-16, AC-OR-03, AC-OR-28, Round 2 Item E, Round 3 Point 2).
// Never leaves an attempt "running" without a live waiter, and never ignores
// SaveTask errors.
func (s *Service) ReconcileOnStartup(ctx context.Context) error {
	active, err := s.store.ListAllActiveTasks(ctx)
	if err != nil {
		return err
	}

	type completedWork struct {
		scope  Scope
		taskID string
		att    Attempt
		node   PlanNode
		status ExecutionStatus
		alloc  WorktreeAllocation
	}
	type runningWork struct {
		scope   Scope
		taskID  string
		att     Attempt
		node    PlanNode
		adapter Adapter
		handle  ExecutionHandle
		alloc   WorktreeAllocation
	}
	type dispatchTarget struct {
		scope  Scope
		taskID string
	}
	var toComplete []completedWork
	var toWatch []runningWork
	var toDispatch []dispatchTarget

	for _, task := range active {
		scope := task.Scope
		mu := s.scopeMutex(scope.Key())
		mu.Lock()
		cur, err := s.store.GetTask(ctx, scope.Key(), task.ID)
		if err != nil {
			mu.Unlock()
			continue
		}
		prevRev := cur.Revision
		now := s.now().UTC()
		changed := false
		var events []Event
		stages, _, _ := s.resolveStagesForScope(ctx, scope, cur.BoardID)

		var taskComplete []completedWork
		var taskWatch []runningWork
		var cleanupAttempts []string
		needsDispatch := false

		for i := range cur.Attempts {
			att := &cur.Attempts[i]
			if att.State != "running" && att.State != "canceling" {
				continue
			}
			// Older versions left an attempt running after its result arrived
			// behind a newer plan. Free the step and continue from its commit.
			if att.State == "running" && att.EndedAt != nil && att.PlanRevision < cur.PlanRevision {
				s.releaseStrandedAttempt(ctx, &cur, i)
				events = append(events, taskEvent(scope, cur, "attempt.superseded_result", "system", map[string]any{"attempt_id": att.ID, "node_id": att.NodeID}, now))
				changed = true
				needsDispatch = needsDispatch || cur.State == TaskRunning || cur.State == TaskQueued
				continue
			}
			// Reconcile remote attempt via peer transport.
			remote := att.DeviceID != "" && att.DeviceID != "local" && att.DeviceID != s.LocalDeviceID()
			sent := remote && att.TaskOwnedWorktree
			if remote && !sent {
				// Without a mapped folder nothing was sent yet: start it again.
				settings, _ := s.loadOrDefaultSettings(ctx, scope)
				if _, mapped := findDeviceMapping(settings.DeviceMappings, att.DeviceID); mapped {
					att.Disconnected = true
					att.ReconciliationStatus = "pending"
					changed = true
					continue
				}
			}
			att.Disconnected = false
			att.ReconciliationStatus = "reconciled"
			nIdx := findNodeIndex(cur.Plan.Nodes, att.NodeID)
			var node PlanNode
			if nIdx >= 0 {
				cur.Plan.Nodes[nIdx].Disconnected = false
				node = cur.Plan.Nodes[nIdx]
				if node.Kind == "review" && len(cur.DoneWhen) > 0 {
					node.Checks = nil
				}
			}
			alloc := WorktreeAllocation{
				WorkspacePath: cur.Workspace,
				IsGit:         att.TaskOwnedWorktree || s.workspace.CommitSHA(ctx, att.WorktreePath) != "",
				WorktreePath:  att.WorktreePath,
				Branch:        att.WorktreeBranch,
				BaseRef:       att.BaseRef,
				TaskOwned:     att.TaskOwnedWorktree,
				Isolated:      att.TaskOwnedWorktree,
			}
			if node.Kind == "review" && att.CandidateRef != "" {
				alloc.StartRef = att.CandidateRef
			}

			// Query real executor adapter by dispatch key or recorded session handle!
			adapter, ok := s.adapters.Get(att.Executor)
			if remote {
				adapter, ok = &linkedLaptop{svc: s, scope: scope, node: node, att: *att, sent: sent}, true
			}
			var st ExecutionStatus
			var found bool
			if result, saved := s.evidence.pending(att.ID); saved {
				st, found = result, true
			} else if !ok {
				st = ExecutionStatus{State: "uncertain", Uncertain: true}
			} else {
				st, found, _ = adapter.Reconcile(ctx, att.DispatchKey, att.ExternalSessionID)
			}

			switch {
			case found && (st.State == "completed" || st.State == "failed" || st.State == "canceled"):
				// Route through the EXACT same verification, gates, next-dispatch
				// and completion path outside the scope mutex!
				events = append(events, taskEvent(scope, cur, "attempt.reconciled", "system", map[string]any{"attempt_id": att.ID, "state": st.State}, now))
				changed = true
				taskComplete = append(taskComplete, completedWork{
					scope:  scope,
					taskID: cur.ID,
					att:    *att,
					node:   node,
					status: st,
					alloc:  alloc,
				})
			case found && st.State == "running":
				// Still alive on executor (e.g. Workbench pane alive in core):
				// reattach a single live waiter so it finishes cleanly!
				att.ReconciliationStatus = "reconciled"
				s.adoptSlot(cur, node, *att)
				events = append(events, taskEvent(scope, cur, "attempt.reattached", "system", map[string]any{"attempt_id": att.ID, "external_session_id": att.ExternalSessionID}, now))
				changed = true
				taskWatch = append(taskWatch, runningWork{
					scope:   scope,
					taskID:  cur.ID,
					att:     *att,
					node:    node,
					adapter: adapter,
					handle: ExecutionHandle{
						ExternalSessionID: att.ExternalSessionID,
						Workspace:         att.Workspace,
						WorktreePath:      att.WorktreePath,
						Reused:            att.ReusedSourceSession,
						TaskStarted:       !att.ReusedSourceSession,
					},
					alloc: alloc,
				})
			default:
				// Native agent turn unfinished, headless CLI process gone, or adapter
				// unavailable after restart: NEVER leave "running" without a live waiter!
				isSideEffect := nIdx >= 0 && cur.Plan.Nodes[nIdx].SideEffectRisk
				kept := ""
				if cur.project() && nIdx >= 0 {
					kept = s.checkpoint(ctx, cur.ID, cur.Plan.Nodes[nIdx], att.WorktreePath, att.BaseRef, att.TaskOwnedWorktree)
				}
				if att.State == "canceling" && cur.State != TaskCanceling && !st.Uncertain {
					cur.stopConfirmed(i, kept, stages, &events, now)
					cleanupAttempts = append(cleanupAttempts, att.ID)
					changed = true
				} else if isSideEffect || st.Uncertain {
					att.State = "uncertain"
					att.ReconciliationStatus = "uncertain"
					att.EndedAt = &now
					if nIdx >= 0 {
						cur.Plan.Nodes[nIdx].State = NodeNeedsInput
						cur.Plan.Nodes[nIdx].Reason = "daemon restarted while attempt was in flight; confirm status before continuing"
					}
					if d := cur.ownerQuestionAbout(att.NodeID); d == nil || d.Kind != "reconcile_uncertain" {
						dec := Decision{
							ID:        newID("dec"),
							TaskID:    cur.ID,
							NodeID:    att.NodeID,
							AttemptID: att.ID,
							Kind:      "reconcile_uncertain",
							Action:    "reconcile_after_restart",
							Reason:    "Daemon restarted before executor acknowledged completion; confirm whether the effect occurred before retrying",
							Choices:   []string{"approve", "retry", "cancel"},
							Status:    "pending",
							CreatedAt: now,
						}
						cur.Decisions = append(cur.Decisions, dec)
					}
					cur.State = TaskNeedsInput
					cur.ReturnStageID = cur.StageID
					cur.StageID = findStageByKind(stages, StageNeedYou, StageNeedYou)
					cur.Reason = "daemon restarted while attempt was in flight"
					events = append(events, taskEvent(scope, cur, "attempt.uncertain", "system", map[string]any{"attempt_id": att.ID}, now))
					changed = true
				} else {
					// No side-effect risk: mark orphaned attempt failed and start
					// ONE bounded new attempt, or escalate to an owner decision if
					// already retried!
					att.State = "failed"
					att.ReconciliationStatus = "reconciled"
					att.Error = restartInterruption
					att.EndedAt = &now
					cleanupAttempts = append(cleanupAttempts, att.ID)
					if nIdx >= 0 && cur.State != TaskCanceling && cur.State != TaskCanceled {
						n := &cur.Plan.Nodes[nIdx]
						// The worker did nothing wrong, so this uses no repair retry.
						interrupted := restartInterruptions(cur.Attempts, n.ID)
						if interrupted < maxRestartInterruptions {
							n.State = NodePending
							n.Reason = "restarting after daemon restart"
							if kept != "" {
								att.Checkpoint, n.ResumeRef = kept, kept
							}
							if cur.project() {
								n.Recovery = "Lana restarted while this step worked. " + goesOn(*n)
							}
							cur.State = TaskQueued
							needsDispatch = true
							events = append(events, taskEvent(scope, cur, "attempt.restarted_after_crash", "system", map[string]any{
								"attempt_id": att.ID,
								"node_id":    att.NodeID,
								"restart":    interrupted,
							}, now))
						} else {
							n.State = NodeNeedsInput
							n.Reason = "interrupted by too many daemon restarts"
							dec := Decision{
								ID:        newID("dec"),
								TaskID:    cur.ID,
								NodeID:    att.NodeID,
								AttemptID: att.ID,
								Kind:      "reconcile_uncertain",
								Action:    "resolve_restart_interruption",
								Reason:    fmt.Sprintf("Restarts of Lana interrupted this step %d times in a row", interrupted),
								Choices:   []string{"retry", "reassign", "cancel"},
								Status:    "pending",
								CreatedAt: now,
							}
							cur.Decisions = append(cur.Decisions, dec)
							cur.State = TaskNeedsInput
							cur.ReturnStageID = cur.StageID
							cur.StageID = findStageByKind(stages, StageNeedYou, StageNeedYou)
							cur.Reason = dec.Reason
							events = append(events, taskEvent(scope, cur, "decision.requested", "system", map[string]any{"decision_id": dec.ID, "attempt_id": att.ID}, now))
						}
					}
					changed = true
				}
			}
		}

		if changed {
			cur.settlePause(&events, now)
			cur.syncQuestions(stages, now)
			needsDispatch = needsDispatch || cur.project() && cur.State != TaskNeedsInput
			cur.Revision++
			cur.UpdatedAt = now
			cur.Progress = ComputeProgress(cur.Plan)
			cur.trackUsage()
			cur.AllowedActions = s.computeAllowedActions(cur)
			if _, serr := s.store.SaveTask(ctx, cur, prevRev, events, nil); serr != nil {
				mu.Unlock()
				return fmt.Errorf("reconcile save task %s: %w", cur.ID, serr)
			}
			for _, attID := range cleanupAttempts {
				s.evidence.cleanupAttempt(cur.ID, attID)
			}
		}
		mu.Unlock()

		toComplete = append(toComplete, taskComplete...)
		toWatch = append(toWatch, taskWatch...)
		if needsDispatch {
			toDispatch = append(toDispatch, dispatchTarget{scope: scope, taskID: cur.ID})
		}
	}

	// Process reconciled completed attempts through the exact same verification &
	// completion path as a normal run (exactly once via terminal-state guard).
	for _, item := range toComplete {
		s.verifyAndCompleteAttempt(item.scope, item.taskID, item.att.ID, item.node, item.att.ReusedSourceSession, item.status, ExecutionHandle{
			ExternalSessionID: item.att.ExternalSessionID,
			Workspace:         item.att.Workspace,
			WorktreePath:      item.att.WorktreePath,
			Reused:            item.att.ReusedSourceSession,
			TaskStarted:       !item.att.ReusedSourceSession,
		}, item.alloc, item.att.AdoptedBaseline, item.att.HasAdoptedBaseline)
	}

	// Attach live waiters for still-running attempts so they finish through the
	// exact same verification, gates and dispatch pipeline!
	for _, item := range toWatch {
		s.attachReconciledWaiter(item.scope, item.taskID, item.node, item.att, item.adapter, item.handle, item.alloc)
	}

	// Dispatch bounded restart retries when auto execution is enabled.
	if !s.disableAutoExec {
		for _, dt := range toDispatch {
			s.DispatchReadyNodes(ctx, dt.scope, dt.taskID)
		}
	}
	return nil
}

const (
	restartInterruption = "interrupted by daemon restart"
	// More interruptions in a row than this need the owner: the step itself may
	// be what stops the daemon.
	maxRestartInterruptions = 5
)

// restartInterruptions counts the latest attempts of a step, in a row, that a
// daemon restart ended.
func restartInterruptions(attempts []Attempt, nodeID string) int {
	n := 0
	for i := len(attempts) - 1; i >= 0; i-- {
		if attempts[i].NodeID != nodeID {
			continue
		}
		if attempts[i].Error != restartInterruption {
			break
		}
		n++
	}
	return n
}

func attemptLease(scope Scope, taskID, attemptID string) string {
	return fmt.Sprintf("att:%s:%s:%s", scope.Key(), taskID, attemptID)
}

func (s *Service) adoptSlot(t Task, n PlanNode, a Attempt) {
	lease := AdmissionLease{Key: attemptLease(t.Scope, t.ID, a.ID), ScopeKey: t.Scope.Key(), TaskID: t.ID, NodeID: n.ID, Role: executionRole(n)}
	if a.DeviceID != "" && a.DeviceID != s.LocalDeviceID() && t.project() {
		lease.Device = a.DeviceID
	}
	s.admission.Adopt(lease)
}

func (s *Service) attachReconciledWaiter(scope Scope, taskID string, node PlanNode, att Attempt, adapter Adapter, handle ExecutionHandle, alloc WorktreeAllocation) {
	s.liveMu.Lock()
	if _, exists := s.liveAttempts[att.ID]; exists {
		s.liveMu.Unlock()
		return
	}
	runCtx, cancel := context.WithCancel(s.rootContext())
	live := &liveAttempt{
		attemptID:          att.ID,
		taskID:             taskID,
		scopeKey:           scope.Key(),
		nodeID:             node.ID,
		adapter:            adapter,
		handle:             handle,
		cancel:             cancel,
		done:               make(chan struct{}),
		alloc:              alloc,
		adoptedBaseline:    att.AdoptedBaseline,
		hasAdoptedBaseline: att.HasAdoptedBaseline,
	}
	s.liveAttempts[att.ID] = live
	s.liveMu.Unlock()

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer cancel()
		defer func() {
			s.liveMu.Lock()
			delete(s.liveAttempts, att.ID)
			s.liveMu.Unlock()
			close(live.done)
			s.admission.Release(attemptLease(scope, taskID, att.ID))
		}()

		status, waitErr := adapter.Wait(runCtx, handle)
		if waitErr != nil {
			if runCtx.Err() != nil {
				s.waitStopped(adapter, handle)
				return
			}
			if node.SideEffectRisk {
				status = ExecutionStatus{State: "uncertain", Uncertain: true, Error: RedactSensitive(waitErr.Error())}
			} else {
				status = ExecutionStatus{State: "failed", Error: RedactSensitive(waitErr.Error())}
			}
		}
		s.admission.Release(attemptLease(scope, taskID, att.ID)) // The next step can use it at once.
		s.verifyAndCompleteAttempt(scope, taskID, att.ID, node, att.ReusedSourceSession, status, handle, alloc, att.AdoptedBaseline, att.HasAdoptedBaseline)
	}()
}

// ReportAdoptedAttemptResult accepts an authenticated result report from an
// adopted Workbench pane for THAT pane and THAT running attempt only, routing
// it through normal runtime verification and independent review (never passing
// on self-report alone — Round 2 Item F).
func (s *Service) ReportAdoptedAttemptResult(ctx context.Context, scope Scope, taskID, sourceSessionID string, req StepReportRequest) (Task, error) {
	if err := s.verifyScope(ctx, scope); err != nil {
		return Task{}, err
	}
	if strings.TrimSpace(sourceSessionID) == "" {
		return Task{}, codedErr(ErrForbidden, "unverified_pane", "verified workbench pane session is required", nil)
	}
	if strings.TrimSpace(req.Summary) == "" {
		return Task{}, codedErr(ErrInvalidInput, "invalid_request", "summary is required when reporting step results", nil)
	}
	task, err := s.store.GetTask(ctx, scope.Key(), taskID)
	if err != nil {
		return Task{}, err
	}
	if task.SourceSessionID != sourceSessionID {
		return Task{}, codedErr(ErrForbidden, "forbidden", "pane may only report results for tasks bound to its own session", nil)
	}

	var targetAtt *Attempt
	for i := len(task.Attempts) - 1; i >= 0; i-- {
		a := &task.Attempts[i]
		if a.State != "running" {
			continue
		}
		if req.AttemptID != "" && a.ID != req.AttemptID {
			continue
		}
		if req.NodeID != "" && a.NodeID != req.NodeID {
			continue
		}
		if a.ExternalSessionID == sourceSessionID && a.ReusedSourceSession {
			targetAtt = a
			break
		}
	}
	if targetAtt == nil {
		return Task{}, codedErr(ErrControlConflict, "not_running", "no running adopted attempt matches this pane and attempt_id", nil)
	}

	reported := ExecutionStatus{
		Evidence:     req.Evidence,
		State:        "completed",
		Summary:      RedactSensitive(strings.TrimSpace(req.Summary)),
		CandidateRef: strings.TrimSpace(req.CandidateRef),
		ChangedFiles: slices.Clone(req.ChangedFiles),
		Outputs:      sanitizeOutputs(req.Outputs),
	}

	s.liveMu.Lock()
	live := s.liveAttempts[targetAtt.ID]
	s.liveMu.Unlock()

	if live != nil {
		if cli, ok := live.adapter.(*BuiltinCLIAdapter); ok && cli.CompleteAdopted(sourceSessionID, targetAtt.ID, reported) {
			// Wait briefly for the live waiter to run verification & completeAttempt.
			select {
			case <-live.done:
			case <-ctx.Done():
			case <-time.After(10 * time.Second):
			}
			return s.GetTask(ctx, scope, taskID)
		}
	}

	// Fallback if attempt is running without an adapter channel (e.g., after
	// manual/test setup): still route through full verifyAndCompleteAttempt!
	nIdx := findNodeIndex(task.Plan.Nodes, targetAtt.NodeID)
	var node PlanNode
	if nIdx >= 0 {
		node = task.Plan.Nodes[nIdx]
	}
	baseline := targetAtt.AdoptedBaseline
	hasBaseline := targetAtt.HasAdoptedBaseline
	alloc := WorktreeAllocation{
		WorkspacePath: task.Workspace,
		WorktreePath:  targetAtt.WorktreePath,
		Branch:        targetAtt.WorktreeBranch,
		BaseRef:       targetAtt.BaseRef,
		TaskOwned:     targetAtt.TaskOwnedWorktree,
	}
	if live != nil {
		if live.hasAdoptedBaseline {
			baseline = live.adoptedBaseline
			hasBaseline = true
		}
		alloc = live.alloc
	}
	if alloc.WorktreePath == "" {
		alloc.WorktreePath = task.Workspace
	}
	s.verifyAndCompleteAttempt(scope, taskID, targetAtt.ID, node, true, reported, ExecutionHandle{
		ExternalSessionID: sourceSessionID,
		Workspace:         task.Workspace,
		WorktreePath:      alloc.WorktreePath,
		Reused:            true,
	}, alloc, baseline, hasBaseline)
	return s.GetTask(ctx, scope, taskID)
}

func (s *Service) steerLiveAttempt(ctx context.Context, attemptID, msg string) error {
	s.liveMu.Lock()
	live := s.liveAttempts[attemptID]
	s.liveMu.Unlock()
	if live == nil || live.done == nil {
		return codedErr(ErrControlConflict, "not_running", fmt.Sprintf("attempt %s is not currently running on this daemon", attemptID), map[string]any{"attempt_id": attemptID})
	}
	if !live.adapter.Capabilities().Steer {
		return codedErr(ErrForbidden, "unsupported_control", fmt.Sprintf("executor %s does not support steer", live.adapter.ID()), nil)
	}
	return live.adapter.Steer(ctx, live.handle, msg)
}

func (s *Service) takeOverLiveAttempt(ctx context.Context, attemptID string) error {
	s.liveMu.Lock()
	live := s.liveAttempts[attemptID]
	s.liveMu.Unlock()
	if live == nil || live.done == nil {
		return codedErr(ErrControlConflict, "not_running", fmt.Sprintf("attempt %s is not currently running on this daemon", attemptID), map[string]any{"attempt_id": attemptID})
	}
	if !live.adapter.Capabilities().ExclusiveInput {
		return codedErr(ErrForbidden, "unsupported_control", fmt.Sprintf("executor %s does not support take_over", live.adapter.ID()), nil)
	}
	return live.adapter.TakeOver(ctx, live.handle)
}

func (s *Service) giveBackLiveAttempt(ctx context.Context, attemptID string) error {
	s.liveMu.Lock()
	live := s.liveAttempts[attemptID]
	s.liveMu.Unlock()
	if live == nil || live.done == nil {
		return codedErr(ErrControlConflict, "not_running", fmt.Sprintf("attempt %s is not currently running on this daemon", attemptID), map[string]any{"attempt_id": attemptID})
	}
	if !live.adapter.Capabilities().ExclusiveInput {
		return codedErr(ErrForbidden, "unsupported_control", fmt.Sprintf("executor %s does not support give_back", live.adapter.ID()), nil)
	}
	return live.adapter.GiveBack(ctx, live.handle)
}

func (s *Service) stopLiveAttempt(ctx context.Context, attemptID string) {
	s.liveMu.Lock()
	live := s.liveAttempts[attemptID]
	if live != nil {
		live.cancel()
	}
	s.liveMu.Unlock()
	if live != nil && live.done != nil {
		_ = live.adapter.Stop(ctx, live.handle)
	}
}

// runtimeLimitWords writes a run limit in seconds as words for an error text.
func runtimeLimitWords(seconds int) string {
	count := func(n int, unit string) string {
		if n == 1 {
			return fmt.Sprintf("1 %s", unit)
		}
		return fmt.Sprintf("%d %ss", n, unit)
	}
	switch {
	case seconds%3600 == 0:
		return count(seconds/3600, "hour")
	case seconds%60 == 0:
		return count(seconds/60, "minute")
	default:
		return count(seconds, "second")
	}
}

// waitStopped waits for the end of a stopped run while Lana itself goes on.
func (s *Service) waitStopped(adapter Adapter, handle ExecutionHandle) {
	if a, ok := adapter.(interface {
		Stopped(context.Context, ExecutionHandle)
	}); ok {
		ctx, cancel := context.WithTimeout(s.rootContext(), 30*time.Second)
		defer cancel()
		a.Stopped(ctx, handle)
	}
}

func countNodeAttempts(attempts []Attempt, nodeID string) int {
	c := 0
	for _, a := range attempts {
		if a.NodeID == nodeID {
			c++
		}
	}
	return c
}

func latestFailedDiagnostic(checks []CheckRecord, nodeID string) string {
	for i := len(checks) - 1; i >= 0; i-- {
		if checks[i].NodeID == nodeID && checks[i].Status == "failed" && checks[i].Diagnostic != "" {
			return checks[i].Diagnostic
		}
	}
	return ""
}

func hasPendingDecision(decisions []Decision, kind string) bool {
	for _, d := range decisions {
		if d.Status == "pending" && (kind == "" || d.Kind == kind) {
			return true
		}
	}
	return false
}

func findDeviceMapping(mappings []DeviceWorkspaceMapping, deviceID string) (DeviceWorkspaceMapping, bool) {
	for _, m := range mappings {
		if m.DeviceID == deviceID {
			return m, true
		}
	}
	return DeviceWorkspaceMapping{}, false
}

// ReviewVerdict classifies the outcome of an independent review attempt
// (Round 3 Point 1).
type ReviewVerdict int

const (
	VerdictUnclear ReviewVerdict = iota
	VerdictRejected
	VerdictAccepted
)

// EvaluateReviewVerdict enforces explicit review acceptance (Round 3 Point 1):
//   - Explicit rejection ALWAYS wins (outputs approved=false, negative outputs verdict,
//     or an explicit non-quoted rejection verdict line).
//   - Acceptance MUST be explicit: outputs approved=true, outputs verdict
//     accept/accepted/approve/approved, or a non-quoted line of its own
//     "VERDICT: ACCEPTED" or "VERDICT: APPROVED".
//   - Negative phrases inside quoted lines ("> ...") or fenced code blocks do NOT
//     turn an explicit acceptance into a rejection.
//   - Anything else (e.g. "I looked around.") returns VerdictUnclear ("no clear verdict").
func EvaluateReviewVerdict(summary string, outputs map[string]any) (ReviewVerdict, string) {
	trimmed := strings.TrimSpace(summary)

	explicitReject := false
	explicitAccept := false
	rejectReason := ""

	if outputs != nil {
		if v, ok := outputs["approved"]; ok {
			if b, isBool := v.(bool); isBool {
				if !b {
					explicitReject = true
					rejectReason = trimmed
					if rejectReason == "" {
						rejectReason = "reviewer explicitly set approved=false"
					}
				} else {
					explicitAccept = true
				}
			}
		}
		if v, ok := outputs["verdict"]; ok {
			vs := strings.ToLower(strings.TrimSpace(fmt.Sprint(v)))
			switch vs {
			case "reject", "rejected", "fail", "failed", "changes_requested", "request_changes":
				explicitReject = true
				rejectReason = trimmed
				if rejectReason == "" {
					rejectReason = "reviewer verdict: " + vs
				}
			case "accept", "accepted", "approve", "approved":
				explicitAccept = true
			}
		}
	}

	// Scan non-quoted, non-code-block lines for explicit verdict lines so negative phrases
	// inside quoted evidence or fenced code never override an explicit acceptance.
	inCodeBlock := false
	for _, rawLine := range strings.Split(trimmed, "\n") {
		line := strings.TrimSpace(rawLine)
		if strings.HasPrefix(line, "```") {
			inCodeBlock = !inCodeBlock
			continue
		}
		if inCodeBlock || line == "" || strings.HasPrefix(line, ">") {
			continue
		}

		// A verdict marker line must start with "VERDICT:" after trimming
		// markdown decoration; ordinary text may follow the verdict word.
		if kind, ok := parseVerdictLine(line); ok {
			if kind == VerdictAccepted {
				explicitAccept = true
			} else {
				explicitReject = true
				rejectReason = trimmed
			}
			continue
		}

		// Strip optional markdown emphasis/code wrappers around a standalone verdict line.
		clean := strings.TrimSpace(strings.Trim(line, "*`_ "))
		lower := strings.ToLower(clean)
		if strings.HasPrefix(lower, "verdict:") {
			continue
		}

		// Explicit standalone rejection line prefixes (outside quotes & code blocks).
		for _, pref := range []string{
			"reject:", "rejected:", "changes requested:", "changes_requested:",
			"request changes:", "request_changes:", "not approved:", "review rejected:",
			"review failed:",
		} {
			if strings.HasPrefix(lower, pref) {
				explicitReject = true
				rejectReason = trimmed
				break
			}
		}
	}

	if explicitReject {
		if rejectReason == "" {
			rejectReason = "reviewer rejected the candidate"
		}
		return VerdictRejected, RedactSensitive(rejectReason)
	}
	if explicitAccept {
		return VerdictAccepted, ""
	}
	if trimmed == "" {
		return VerdictUnclear, "no clear verdict: reviewer returned empty output"
	}
	return VerdictUnclear, "no clear verdict: reviewer response did not include an explicit VERDICT: ACCEPTED or VERDICT: REJECTED line"
}

// verdictLineTrim lists the spaces and markdown decoration trimmed around a
// verdict marker line.
const verdictLineTrim = " \t*_`#-"

// verdictWords lists the verdict words the parser already knows; longer
// phrases come first so a word is matched as a whole.
var verdictWords = []struct {
	word    string
	verdict ReviewVerdict
}{
	{"changes requested", VerdictRejected},
	{"changes_requested", VerdictRejected},
	{"request changes", VerdictRejected},
	{"request_changes", VerdictRejected},
	{"accepted", VerdictAccepted},
	{"approved", VerdictAccepted},
	{"rejected", VerdictRejected},
	{"failed", VerdictRejected},
	{"accept", VerdictAccepted},
	{"approve", VerdictAccepted},
	{"reject", VerdictRejected},
	{"fail", VerdictRejected},
}

// parseVerdictLine checks whether a line starts with an explicit verdict
// marker after trimming markdown and returns its verdict when the line is
// unambiguous.
func parseVerdictLine(rawLine string) (ReviewVerdict, bool) {
	decorated := strings.Trim(strings.TrimSpace(rawLine), verdictLineTrim)
	lower := strings.ToLower(decorated)
	if !strings.HasPrefix(lower, "verdict:") {
		return VerdictUnclear, false
	}
	rest := strings.TrimLeft(lower[len("verdict:"):], verdictLineTrim)
	verdict, matched, ok := matchVerdictWord(rest)
	if !ok {
		return VerdictUnclear, false
	}
	if hasVerdictOption(rest[matched:]) {
		return VerdictUnclear, false
	}
	return verdict, true
}

// matchVerdictWord matches a known verdict word at the start of s and requires
// the word to end at the end of the string, a space, or punctuation.
func matchVerdictWord(s string) (ReviewVerdict, int, bool) {
	for _, entry := range verdictWords {
		if !strings.HasPrefix(s, entry.word) {
			continue
		}
		if isVerdictWordBoundary(s[len(entry.word):]) {
			return entry.verdict, len(entry.word), true
		}
	}
	return VerdictUnclear, 0, false
}

// isVerdictWordBoundary reports whether the text after a verdict word ends it.
func isVerdictWordBoundary(rest string) bool {
	if rest == "" {
		return true
	}
	for _, r := range rest {
		return unicode.IsSpace(r) || unicode.IsPunct(r)
	}
	return true
}

// hasVerdictOption reports whether an option word directly follows "or", "/"
// or "|" in the text after the leading verdict word.
func hasVerdictOption(rest string) bool {
	for i := 0; i < len(rest); {
		connectorLen := verdictOptionConnectorLen(rest, i)
		if connectorLen > 0 {
			after := strings.TrimLeft(rest[i+connectorLen:], verdictLineTrim)
			if strings.HasPrefix(after, "verdict:") {
				after = strings.TrimLeft(after[len("verdict:"):], verdictLineTrim)
			}
			if _, _, ok := matchVerdictWord(after); ok {
				return true
			}
			i += connectorLen
			continue
		}
		i++
	}
	return false
}

// verdictOptionConnectorLen returns the length of an option connector at i.
func verdictOptionConnectorLen(s string, i int) int {
	if i >= len(s) {
		return 0
	}
	if s[i] == '/' || s[i] == '|' {
		return 1
	}
	if !strings.HasPrefix(s[i:], "or") {
		return 0
	}
	if i > 0 {
		prev, _ := utf8.DecodeLastRuneInString(s[:i])
		if isVerdictWordRune(prev) {
			return 0
		}
	}
	if i+2 < len(s) {
		next, _ := utf8.DecodeRuneInString(s[i+2:])
		if isVerdictWordRune(next) {
			return 0
		}
	}
	return 2
}

// isVerdictWordRune reports whether r belongs to a word.
func isVerdictWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

// ReviewVerdictAccepted reports whether the independent reviewer explicitly
// accepted the candidate (Round 3 Point 1).
func ReviewVerdictAccepted(summary string, outputs map[string]any) (bool, string) {
	v, reason := EvaluateReviewVerdict(summary, outputs)
	return v == VerdictAccepted, reason
}

// collectReviewEvidence gathers observed worker diff, candidate refs, combined
// worktree path/branch, artifacts and check results for an independent review
// step (REQ-OR-12, Round 2 Item C).
func (s *Service) collectReviewEvidence(ctx context.Context, task Task, reviewNode PlanNode, combinedAlloc WorktreeAllocation) map[string]string {
	refs := map[string]string{}
	depSet := map[string]bool{}
	for _, d := range reviewNode.DependsOn {
		depSet[d] = true
	}
	var summaries, candidates, worktrees, changedAll []string
	for _, n := range task.Plan.Nodes {
		if n.ID == reviewNode.ID || n.State == NodeSkipped {
			continue
		}
		if len(depSet) > 0 && !depSet[n.ID] && n.Kind != "work" {
			continue
		}
		if n.CandidateRef != "" {
			candidates = append(candidates, n.ID+"="+n.CandidateRef)
		}
		if n.WorktreePath != "" {
			worktrees = append(worktrees, n.ID+"="+n.WorktreePath)
			if s.workspace != nil {
				base := ""
				for i := len(task.Attempts) - 1; i >= 0; i-- {
					if task.Attempts[i].NodeID == n.ID && task.Attempts[i].BaseRef != "" {
						base = task.Attempts[i].BaseRef
						break
					}
				}
				if files, err := s.workspace.ChangedFiles(ctx, n.WorktreePath, base); err == nil && len(files) > 0 {
					changedAll = append(changedAll, n.ID+":["+strings.Join(files, ",")+"]")
				}
			}
		} else {
			for i := len(task.Attempts) - 1; i >= 0; i-- {
				if task.Attempts[i].NodeID == n.ID && len(task.Attempts[i].ChangedFiles) > 0 {
					changedAll = append(changedAll, n.ID+":["+strings.Join(task.Attempts[i].ChangedFiles, ",")+"]")
					break
				}
			}
		}
		for i := len(task.Attempts) - 1; i >= 0; i-- {
			if task.Attempts[i].NodeID == n.ID && task.Attempts[i].Summary != "" {
				summaries = append(summaries, n.ID+": "+task.Attempts[i].Summary)
				break
			}
		}
	}
	if combinedAlloc.WorktreePath != "" {
		refs["combined_worktree"] = combinedAlloc.WorktreePath
		if combinedAlloc.Branch != "" {
			refs["combined_branch"] = combinedAlloc.Branch
		}
		if s.workspace != nil {
			if files, err := s.workspace.ChangedFiles(ctx, combinedAlloc.WorktreePath, combinedAlloc.BaseRef); err == nil && len(files) > 0 {
				refs["combined_changed_files"] = strings.Join(files, ", ")
				if len(changedAll) == 0 {
					changedAll = append(changedAll, strings.Join(files, ","))
				}
			}
			if diffText := s.workspace.UnifiedDiff(ctx, combinedAlloc.WorktreePath, combinedAlloc.BaseRef, 12000); diffText != "" {
				refs["diff"] = diffText
			}
		}
	}
	if len(candidates) > 0 {
		refs["candidate_refs"] = strings.Join(candidates, "; ")
	}
	if len(worktrees) > 0 {
		refs["worktrees"] = strings.Join(worktrees, "; ")
	}
	if len(changedAll) > 0 {
		refs["changed_files"] = strings.Join(changedAll, "; ")
	}
	if len(summaries) > 0 {
		refs["worker_summaries"] = strings.Join(summaries, " | ")
	}
	var arts []string
	for _, a := range task.Artifacts {
		if a.Valid && a.InvalidatedAt == nil {
			arts = append(arts, fmt.Sprintf("%s(v%d:%s)", a.Name, a.Version, a.Summary))
		}
	}
	if len(arts) > 0 {
		refs["artifacts"] = strings.Join(arts, "; ")
	}
	return refs
}

func formatReviewEvidence(refs map[string]string) string {
	if len(refs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Independent review evidence (inspect actual candidate changes and verify acceptance criteria):")
	for _, key := range []string{"combined_worktree", "combined_branch", "combined_changed_files", "candidate_refs", "changed_files", "worktrees", "artifacts", "worker_summaries", "diff", "diff_since_previous_candidate", "evidence_paths"} {
		if val, ok := refs[key]; ok && val != "" {
			fmt.Fprintf(&b, "\n- %s: %s", key, val)
		}
	}
	return b.String()
}

// canReuseSourceSession enforces Round 2 Item B: reuse task.SourceSessionID
// for at most ONE compatible work step (same executor, no conflicting pin).
// Review steps NEVER reuse the owner's pane.
func canReuseSourceSession(ctx context.Context, task Task, node PlanNode, resolved ResolvedAssignment, adapter Adapter, claimedBy string) bool {
	if strings.TrimSpace(task.SourceSessionID) == "" {
		return false
	}
	if node.ResumeRef != "" && task.Workspace != "" && !strings.HasPrefix(node.ResumeRef, "nogit-") && !strings.Contains(node.ResumeRef, "-dirty-") {
		// Evidence retries retain the pane's candidate. Reopen clears CandidateRef.
		if node.CandidateRef != node.ResumeRef || !slices.ContainsFunc(task.Attempts, func(a Attempt) bool {
			return a.NodeID == node.ID && a.ReusedSourceSession && a.ExternalSessionID == task.SourceSessionID && a.CandidateRef == node.ResumeRef
		}) {
			return false
		}
	}
	if node.Kind != "work" {
		return false
	}
	if claimedBy != "" && claimedBy != node.ID {
		return false
	}
	if node.Pinned && !node.AdoptedCallerSession {
		return false
	}
	if !node.AdoptedCallerSession && (node.ModelID != "" || node.Effort != "" || node.AccountRef != "") {
		return false
	}
	if cli, ok := adapter.(*BuiltinCLIAdapter); ok {
		if pane := cli.PaneControl(); pane != nil {
			info, err := pane.SessionState(ctx, task.SourceSessionID)
			if err != nil || !info.Exists {
				return false
			}
			if paneExec := paneAgentToExecutor(info.Agent, info.Program); paneExec != "" && paneExec != resolved.Executor {
				return false
			}
			return true
		}
	}
	if node.AdoptedCallerSession {
		return true
	}
	if adapter != nil && !adapter.Capabilities().Terminal {
		return false
	}
	if task.Coordinator != "" && resolved.Executor != "" && task.Coordinator != resolved.Executor && !strings.HasPrefix(task.Coordinator, resolved.Executor+"-") {
		return false
	}
	return true
}

func paneAgentToExecutor(agentName, program string) string {
	for _, raw := range []string{agentName, program} {
		v := strings.ToLower(strings.TrimSpace(raw))
		switch {
		case v == "":
		case strings.Contains(v, "claude"):
			return "claude-code"
		case strings.Contains(v, "codex"):
			return "codex"
		case v == "agy" || strings.Contains(v, "antigravity"):
			return "antigravity"
		case v == "cmd" || strings.Contains(v, "command-code"):
			return "command-code"
		case v == "omp":
			return "omp"
		case v == "dsh":
			return "dsh"
		}
	}
	return ""
}

// withoutInheritedFiles drops the files that this step only received from the
// steps before it. Changes are measured from the project's own commit, so they
// also hold the work of every prerequisite.
func (s *Service) withoutInheritedFiles(ctx context.Context, scope Scope, taskID string, node PlanNode, alloc WorktreeAllocation, workDir string, files []string) []string {
	task, err := s.GetTask(ctx, scope, taskID)
	if err != nil {
		return files
	}
	refs := collectInputCandidateRefs(task, node)
	// A continued step starts from its own earlier work, which stays in scope
	// of the check. A fresh one starts from the combined prerequisites.
	if len(refs) > 0 && node.ResumeRef == "" && alloc.StartRef != "" {
		refs = append(refs, alloc.StartRef)
	}
	for _, ref := range refs {
		differs, err := s.workspace.ChangedFiles(ctx, workDir, ref)
		if err != nil || s.workspace.CommitRef(ctx, workDir, ref) == "" {
			continue
		}
		files = slices.DeleteFunc(files, func(f string) bool { return !slices.Contains(differs, f) })
	}
	return files
}

// leaveOut takes files out of the result of a confirmed external step and keeps
// its other files. It reports false when that did not work.
func (s *Service) leaveOut(ctx context.Context, scope Scope, taskID string, node PlanNode, alloc WorktreeAllocation, workDir, base string, files []string, status *ExecutionStatus) bool {
	if alloc.StartRef == "" || s.workspace.restoreFiles(ctx, workDir, alloc.StartRef, files) != nil {
		return false
	}
	sha, err := s.workspace.SnapshotTaskWorktree(ctx, workDir, taskID, node.ID)
	if err != nil || sha == "" {
		return false
	}
	changed, err := s.workspace.ChangedFiles(ctx, workDir, base)
	if err != nil || len(s.withoutInheritedFiles(ctx, scope, taskID, node, alloc, workDir, InspectScope(changed, node.ScopePaths))) > 0 {
		return false
	}
	status.CandidateRef, status.ChangedFiles = sha, changed
	return true
}

// limitedPathList names at most 10 paths and counts the rest. The full list
// stays in the attempt's changed_files.
func limitedPathList(paths []string) string {
	const max = 10
	if len(paths) <= max {
		return strings.Join(paths, ", ")
	}
	return strings.Join(paths[:max], ", ") + fmt.Sprintf(", and %d more", len(paths)-max)
}

// collectInputCandidateRefs collects distinct candidate commits/branches from
// prerequisite nodes (or all passed work nodes for a review node) in
// deterministic node ID order (Round 2 Item C).
func collectInputCandidateRefs(task Task, node PlanNode) []string {
	nodeByID := make(map[string]PlanNode, len(task.Plan.Nodes))
	for _, n := range task.Plan.Nodes {
		nodeByID[n.ID] = n
	}
	var srcIDs []string
	if len(node.DependsOn) > 0 {
		srcIDs = append(srcIDs, node.DependsOn...)
	} else if node.Kind == "review" {
		for _, n := range task.Plan.Nodes {
			if n.Kind == "work" && n.State == NodePassed {
				srcIDs = append(srcIDs, n.ID)
			}
		}
	}
	slices.Sort(srcIDs)
	var refs []string
	seen := map[string]bool{}
	for _, id := range srcIDs {
		pred, ok := nodeByID[id]
		if !ok || pred.State == NodeSkipped {
			continue
		}
		ref := strings.TrimSpace(pred.CandidateRef)
		if ref == "" {
			ref = strings.TrimSpace(pred.WorktreeBranch)
		}
		if ref != "" && !seen[ref] {
			seen[ref] = true
			refs = append(refs, ref)
		}
	}
	return refs
}

// recordCandidateMergeConflict surfaces a parallel candidate merge conflict as
// a visible decision & event instead of silently dropping work (Round 2 Item C).
func (s *Service) recordCandidateMergeConflict(scope Scope, taskID, attemptID, nodeID, reason string, details map[string]any) {
	ctx := context.Background()
	mu := s.scopeMutex(scope.Key())
	mu.Lock()
	defer mu.Unlock()
	task, err := s.store.GetTask(ctx, scope.Key(), taskID)
	if err != nil {
		return
	}
	if task.State == TaskCanceled || task.State == TaskCanceling || !slices.ContainsFunc(task.Attempts, func(a Attempt) bool {
		return a.ID == attemptID && a.NodeID == nodeID && a.PlanRevision >= task.PlanRevision && (a.State == "running" || a.State == "queued")
	}) {
		return
	}
	prevRev := task.Revision
	now := s.now().UTC()
	stages, _, _ := s.resolveStagesForScope(ctx, scope, task.BoardID)
	for i := range task.Attempts {
		if task.Attempts[i].ID == attemptID {
			task.Attempts[i].State = "failed"
			task.Attempts[i].Error = RedactSensitive(reason)
			task.Attempts[i].EndedAt = &now
		}
	}
	if nIdx := findNodeIndex(task.Plan.Nodes, nodeID); nIdx >= 0 {
		task.Plan.Nodes[nIdx].State = NodeNeedsInput
		task.Plan.Nodes[nIdx].Reason = reason
	}
	dec := Decision{
		ID:        newID("dec"),
		TaskID:    task.ID,
		NodeID:    nodeID,
		AttemptID: attemptID,
		Kind:      "candidate_conflict",
		Action:    "resolve_candidate_conflict",
		Reason:    reason,
		Choices:   []string{"retry", "revise_plan", "cancel"},
		Status:    "pending",
		CreatedAt: now,
	}
	task.Decisions = append(task.Decisions, dec)
	task.State = TaskNeedsInput
	task.ReturnStageID = task.StageID
	task.StageID = findStageByKind(stages, StageNeedYou, StageNeedYou)
	task.Reason = reason
	task.Revision++
	task.UpdatedAt = now
	task.Progress = ComputeProgress(task.Plan)
	task.AllowedActions = s.computeAllowedActions(task)
	evData := map[string]any{"attempt_id": attemptID, "node_id": nodeID, "decision_id": dec.ID, "reason": reason}
	for k, v := range details {
		evData[k] = v
	}
	ev := taskEvent(scope, task, "git.merge_conflict", "system", evData, now)
	_, _ = s.store.SaveTask(ctx, task, prevRev, []Event{ev}, nil)
}

// maybeScheduleStageReviewNode appends and schedules an independent review node
// when all work nodes finished and a Review stage has a pending agent_review
// gate (Round 1 fix). Returns false only when no independent reviewer exists.
func (s *Service) maybeScheduleStageReviewNode(ctx context.Context, scope Scope, task *Task, stages []Stage, revStageID string, events *[]Event, now time.Time) bool {
	// Never append duplicate review nodes for the same stage.
	for _, n := range task.Plan.Nodes {
		if n.Kind == "review" && n.StageID == revStageID {
			return false
		}
	}
	workAssignees := map[string]bool{}
	var workIDs []string
	for _, n := range task.Plan.Nodes {
		if n.Kind == "work" && n.State != NodeSkipped {
			workIDs = append(workIDs, n.ID)
			if n.Assignee != "" {
				workAssignees[n.Assignee] = true
			}
			if n.ProfileID != "" {
				workAssignees[n.ProfileID] = true
			}
		}
	}
	if len(workIDs) == 0 {
		return false
	}

	// Pick an independent reviewer distinct from the work nodes' assignees.
	catalog, _ := s.ListChoices(ctx, scope, RoleReviewer, "")
	reviewerID := ""
	if task.Reviewer != "" && !workAssignees[task.Reviewer] {
		if m, ok := canonicalProfileMatch(catalog, task.Reviewer); ok && !workAssignees[m.ID] && !workAssignees[m.ProfileID] {
			reviewerID = m.ID
		} else if len(catalog) == 0 {
			reviewerID = task.Reviewer
		}
	}
	if reviewerID == "" {
		for _, ch := range catalog {
			if !ch.Available {
				continue
			}
			if !workAssignees[ch.ID] && !workAssignees[ch.ProfileID] && !workAssignees[ch.Name] {
				reviewerID = ch.ID
				break
			}
		}
	}
	if reviewerID == "" {
		return false
	}

	revNodeID := "review"
	if findNodeIndex(task.Plan.Nodes, revNodeID) >= 0 {
		revNodeID = fmt.Sprintf("review-%d", len(task.Plan.Nodes)+1)
	}
	revNode := PlanNode{
		ID:        revNodeID,
		Title:     "Review",
		Kind:      "review",
		StageID:   revStageID,
		State:     NodePending,
		Assignee:  reviewerID,
		ProfileID: reviewerID,
		Role:      RoleReviewer,
		Goal:      "Independently verify candidate changes and acceptance criteria for: " + task.Title,
		DependsOn: workIDs,
	}
	task.Plan.Nodes = append(task.Plan.Nodes, revNode)
	for _, wid := range workIDs {
		task.Plan.Edges = append(task.Plan.Edges, PlanEdge{From: wid, To: revNodeID, Kind: EdgeOrder, Required: true})
	}
	*events = append(*events, taskEvent(scope, *task, "node.review_scheduled", "system", map[string]any{
		"node_id":  revNodeID,
		"stage_id": revStageID,
		"reviewer": reviewerID,
	}, now))
	return true
}

// blockingQuestion returns the open question about a step that stopped, when no
// other step runs or can start.
func (t *Task) blockingQuestion() *Decision {
	own := *t
	own.DependsOnTasks = nil // They were done before the first step.
	var question *Decision
	for _, n := range t.Plan.Nodes {
		switch n.State {
		case NodeRunning:
			return nil
		case NodePending, NodeQueued:
			if ready, _ := EvaluateNodeReadiness(own, n.ID, nil); ready {
				return nil
			}
			if question == nil {
				question = t.waitsForPlanChange(n)
			}
		case NodeNeedsInput, NodeFailed:
			for i := range t.Decisions {
				if d := &t.Decisions[i]; question == nil && d.Status == "pending" && d.NodeID == n.ID {
					question = d
				}
			}
		}
	}
	return question
}

// finishTask advances remaining steps, enforces required gates, runs final Git
// integration, and declares TaskDone with a task.completed event. Shared by
// completeAttempt, ResolveDecision, resolveDoneWhen and waiveEvidence.
func (s *Service) finishTask(ctx context.Context, t *Task, nodeID, candidateRef string, stages []Stage, events *[]Event, now time.Time) (bool, error) {
	if t.project() && t.State == TaskFailed {
		return false, nil // The owner ended it. A late result of another branch is only kept.
	}
	allDone := true
	for _, n := range t.Plan.Nodes {
		if !n.State.IsTerminal() {
			allDone = false
			break
		}
	}
	if !allDone {
		if t.askStepApproval(stages, events, now) {
			return false, nil
		}
		if d := t.blockingQuestion(); d != nil {
			// Only the owner's answer moves the task on.
			needYou := findStageByKind(stages, StageNeedYou, StageNeedYou)
			if t.State != TaskNeedsInput && t.StageID != needYou {
				t.ReturnStageID = t.StageID
			}
			t.State = TaskNeedsInput
			t.StageID = needYou
			t.Reason = d.Reason
			return false, nil
		}
		if t.State == TaskNeedsInput || t.State == TaskTodo {
			t.State = TaskQueued
			if t.ReturnStageID != "" && stageExists(stages, t.ReturnStageID) {
				t.StageID = t.ReturnStageID
				t.ReturnStageID = ""
			} else {
				t.StageID = findStageByKind(stages, StageInProgress, StageInProgress)
			}
			t.Reason = ""
		}
		return true, nil
	}
	if t.Pause != nil {
		return false, nil // Resume finishes it.
	}
	if t.scheduleFinalReview(stages) {
		t.State = TaskQueued
		t.StageID = findStageByKind(stages, StageReview, StageReview)
		t.Reason = ""
		return true, nil
	}
	if ok, reason, gateDetails := CheckRequiredGates(*t, stages); !ok {
		if gateDetails != nil && gateDetails["kind"] == "agent_review" {
			revStageID, _ := gateDetails["stage_id"].(string)
			if revStageID == "" {
				revStageID = findStageByKind(stages, StageReview, StageReview)
			}
			if s.maybeScheduleStageReviewNode(ctx, t.Scope, t, stages, revStageID, events, now) {
				t.State = TaskQueued
				t.StageID = revStageID
				t.Reason = ""
				return true, nil
			}
		}
		t.State = TaskNeedsInput
		t.ReturnStageID = t.StageID
		t.StageID = findStageByKind(stages, StageNeedYou, StageNeedYou)
		t.Reason = reason
		if !hasPendingDecision(t.Decisions, "gate_approval") && !hasPendingDecision(t.Decisions, planChangeKind) {
			// The approval counts only for this gate and this output.
			gateID, _ := gateDetails["gate_id"].(string)
			gateStage, _ := gateDetails["stage_id"].(string)
			if id, _ := gateDetails["node_id"].(string); id != "" {
				if i := findNodeIndex(t.Plan.Nodes, id); i >= 0 {
					nodeID, candidateRef = id, t.Plan.Nodes[i].CandidateRef
				}
			} else if gateStage != "" {
				candidateRef = latestCandidate(t.Plan)
			}
			dec := Decision{
				GateID:       gateID,
				StageID:      gateStage,
				ID:           newID("dec"),
				TaskID:       t.ID,
				NodeID:       nodeID,
				Kind:         "gate_approval",
				Action:       "approve_gate",
				Reason:       reason,
				CandidateRef: candidateRef,
				Choices:      []string{"approve", "reject"},
				Status:       "pending",
				CreatedAt:    now,
			}
			t.Decisions = append(t.Decisions, dec)
			*events = append(*events, taskEvent(t.Scope, *t, "decision.requested", "system", map[string]any{"decision_id": dec.ID, "reason": reason}, now))
		}
		return false, nil
	}
	settings, err := s.loadOrDefaultSettings(ctx, t.Scope)
	if err != nil {
		return false, err
	}
	if gitErr := s.finalizeVerifiedChangesAndGit(ctx, t, settings, events, now); gitErr != nil {
		return s.holdResult(t, nodeID, gitErr, stages, events, now), nil
	}
	t.State = TaskDone
	t.markDone(now)
	t.StageID = findStageByKind(stages, StageDone, StageDone)
	t.ReturnStageID = ""
	t.Reason = ""
	t.ReopenReason = ""
	if t.Outcome == "" {
		t.Outcome = "completed"
	}
	*events = append(*events, taskEvent(t.Scope, *t, "task.completed", "system", map[string]any{
		"outcome":            t.Outcome,
		"candidate_worktree": t.CandidateWorktree,
		"candidate_branch":   t.CandidateBranch,
		"candidate_ref":      t.CandidateRef,
	}, now))
	return false, nil
}

// finalizeVerifiedChangesAndGit prepares the single verified combined candidate
// for owner inspection (REQ-OR-15, Round 2 Item C) and applies any configured
// final Git actions (AutoCommit, CleanupWorktrees) and puts the result in the
// project folder before finalizing TaskDone.
func (s *Service) finalizeVerifiedChangesAndGit(ctx context.Context, task *Task, settings ScopeSettings, events *[]Event, now time.Time) error {
	if s.workspace == nil || strings.TrimSpace(task.Workspace) == "" {
		return nil
	}

	if task.evidenceOnlyRevision() {
		return nil
	}
	ctx = s.evidence.gitContext(ctx, task.ID)
	// 1. Identify the authoritative verified candidate worktree/branch/ref so
	// even when no Git action is configured, the owner can find and open the
	// verified changes (REQ-OR-15: "keep verified changes for inspection").
	var candPath, candBranch, candRef, baseRef string
	var taskOwnedWorktrees []struct{ path, branch string }
	seenWT := map[string]bool{}
	var workRefs []string
	seenRef := map[string]bool{}

	for _, n := range task.Plan.Nodes {
		if n.State != NodePassed {
			continue
		}
		if n.TaskOwnedWorktree && n.WorktreePath != "" && !seenWT[n.WorktreePath] {
			seenWT[n.WorktreePath] = true
			taskOwnedWorktrees = append(taskOwnedWorktrees, struct{ path, branch string }{n.WorktreePath, n.WorktreeBranch})
		}
		if n.Kind == "work" {
			ref := strings.TrimSpace(n.CandidateRef)
			if ref == "" {
				ref = strings.TrimSpace(n.WorktreeBranch)
			}
			if ref != "" && !seenRef[ref] {
				seenRef[ref] = true
				workRefs = append(workRefs, ref)
			}
		}
		// A passed review node's task-owned worktree ALREADY holds the combined candidate!
		if n.Kind == "review" && n.TaskOwnedWorktree && n.WorktreePath != "" {
			candPath = n.WorktreePath
			candBranch = n.WorktreeBranch
			candRef = n.CandidateRef
			if candRef == "" {
				candRef = s.workspace.CommitSHA(ctx, n.WorktreePath)
			}
		}
	}
	for _, a := range task.Attempts {
		if a.BaseRef != "" {
			baseRef = a.BaseRef
			break
		}
	}

	// A retry must reuse the exact combined candidate recorded before the failed integration.
	if len(task.Decisions) > 0 {
		d := task.Decisions[len(task.Decisions)-1]
		if (d.Kind == gitIntegration || d.Kind == resultApproval || d.Kind == pushApproval) && d.Status == "resolved" && d.CandidateRef != "" && d.CandidateRef == task.CandidateRef {
			candPath, candBranch, candRef = task.CandidateWorktree, task.CandidateBranch, d.CandidateRef
		}
	}

	// If multiple parallel work candidates exist and no combined review worktree
	// already merged them, build a single combined candidate worktree now!
	if candPath == "" && len(workRefs) > 1 {
		combined, err := s.workspace.PrepareWorkspaceWithInputs(ctx, task.Workspace, task.ID, "verified", true, workRefs)
		if err != nil {
			return err
		}
		candPath = combined.WorktreePath
		candBranch = combined.Branch
		candRef = s.workspace.CommitSHA(ctx, combined.WorktreePath)
		if baseRef == "" {
			baseRef = combined.BaseRef
		}
		taskOwnedWorktrees = append(taskOwnedWorktrees, struct{ path, branch string }{candPath, candBranch})
	} else if candPath == "" {
		// Single work node (or non-Git workspace): point directly to its worktree/candidate.
		for i := len(task.Plan.Nodes) - 1; i >= 0; i-- {
			n := task.Plan.Nodes[i]
			if n.Kind == "work" && n.State == NodePassed {
				candPath = n.WorktreePath
				candBranch = n.WorktreeBranch
				candRef = n.CandidateRef
				break
			}
		}
	}

	if candPath != "" {
		task.CandidateWorktree = candPath
		task.CandidateBranch = candBranch
		if candRef == "" {
			candRef = s.workspace.HeadSHA(ctx, candPath)
		}
		task.CandidateRef = candRef
		if candBranch != "" {
			store := s.workspace.store(ctx, task.Workspace)
			branchSHA, err := s.workspace.gitCmd(ctx, store, "rev-parse", "--verify", "refs/heads/"+candBranch)
			want := s.workspace.commitOf(ctx, store, candRef)
			if want != "" && (err != nil || strings.TrimSpace(string(branchSHA)) != want || s.workspace.CommitSHA(ctx, candPath) != want) {
				for _, n := range task.Plan.Nodes {
					if n.WorktreePath == candPath || n.CandidateRef == candRef {
						InvalidateEvidenceForNode(task, n.ID, now)
					}
				}
				return fmt.Errorf("verified candidate changed: expected worktree and branch %s at %s; review required", candBranch, candRef)
			}
		}

		if files, err := s.workspace.ChangedFiles(ctx, candPath, baseRef); err == nil && len(files) > 0 {
			task.ChangedFiles = files
			if added, deleted, ok := s.workspace.DiffStat(ctx, candPath, baseRef); ok && (added > 0 || deleted > 0) {
				task.ChangedAdded = added
				task.ChangedDeleted = deleted
			}
		}
		// Record an inspectable verified_changes artifact so UI/API callers can
		// immediately locate and open the verified changes.
		hasVerifiedArt := false
		for _, a := range task.Artifacts {
			if a.Name == "verified_changes" && a.Valid && a.CandidateRef == candRef {
				hasVerifiedArt = true
				break
			}
		}
		if !hasVerifiedArt {
			task.Artifacts = append(task.Artifacts, Artifact{
				ID:           newID("art"),
				TaskID:       task.ID,
				ScopeKey:     task.Scope.Key(),
				Name:         "verified_changes",
				Kind:         "code",
				Version:      1,
				CandidateRef: candRef,
				Path:         candPath,
				Summary:      fmt.Sprintf("Verified changes preserved for inspection at %s (branch %s)", candPath, candBranch),
				Metadata: map[string]any{
					"worktree_path": candPath,
					"branch":        candBranch,
					"changed_files": task.ChangedFiles,
				},
				Valid:     true,
				CreatedAt: now,
			})
		}
	}

	// 2. Apply the configured final Git actions, then bring the result to the owner.
	if settings.Git.AutoCommit {
		if candPath != "" {
			sha, err := s.workspace.CommitChanges(ctx, candPath, "Lana task: "+task.Title)
			if err != nil {
				return err
			}
			task.CandidateRef = sha
			*events = append(*events, taskEvent(task.Scope, *task, "git.committed", "system", map[string]any{"dir": candPath, "candidate_ref": sha}, now))
		} else {
			sha, err := s.workspace.CommitChanges(ctx, task.Workspace, "Lana task: "+task.Title)
			if err != nil {
				return err
			}
			task.CandidateRef = sha
			*events = append(*events, taskEvent(task.Scope, *task, "git.committed", "system", map[string]any{"dir": task.Workspace, "candidate_ref": sha}, now))
		}
	}
	if err := s.deliverResult(ctx, task, settings.Git, task.checkCommands(), events, now); err != nil {
		return err
	}
	if err := s.pushResult(ctx, task, settings, false, events, now); err != nil {
		return err
	}
	if settings.Git.CleanupWorktrees && task.IntegratedRef != "" {
		for _, wt := range taskOwnedWorktrees {
			if err := s.workspace.CleanupWorktree(ctx, s.workspace.store(ctx, task.Workspace), wt.path, true, true); err != nil {
				return err
			}
			*events = append(*events, taskEvent(task.Scope, *task, "git.worktree_cleaned", "system", map[string]any{"worktree_path": wt.path}, now))
		}
	}
	return nil
}
