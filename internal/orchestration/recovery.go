package orchestration

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	// maxTransportTries counts the initial attempt and one connection retry.
	// The worker did nothing wrong, so these tries are not repairs.
	maxTransportTries = 2
	// maxStrategyChanges is how many times a step may get another worker or
	// approach, once for each new cause of failure.
	maxStrategyChanges = 2

	changeStrategy = "change_strategy"
)

// failureCause is the short identity of a failure: its error code and a hash of
// the words of its error. It is never the full error text.
func failureCause(a Attempt) string {
	sum := sha256.Sum256([]byte(a.ErrorCode + "\n" + plainWords(a.Error)))
	return a.ErrorCode + ":" + fmt.Sprintf("%x", sum[:6])
}

// resetStrategy lets the owner grant a step its strategy changes again.
func (n *PlanNode) resetStrategy() {
	n.StrategyChanges, n.StrategyCause = 0, ""
}

var transportWait = 30 * time.Second

func transportFailure(a Attempt) bool {
	return a.Result == nil && (a.ErrorCode == CodeConnectionLost || a.ErrorCode == CodeTimeout)
}

// lastTries counts the newest attempts of a step in a row that match.
func (t *Task) lastTries(nodeID string, match func(Attempt) bool) int {
	n := 0
	for i := len(t.Attempts) - 1; i >= 0; i-- {
		if t.Attempts[i].NodeID != nodeID {
			continue
		}
		if !match(t.Attempts[i]) {
			break
		}
		n++
	}
	return n
}

// noProgress reports whether the last two tries of a step failed in the same way
// and left the same files.
func (s *Service) noProgress(t *Task, nodeID string) bool {
	var last *Attempt
	for i := len(t.Attempts) - 1; i >= 0; i-- {
		a := &t.Attempts[i]
		if a.NodeID != nodeID {
			continue
		}
		if a.State != "failed" || a.Error == restartInterruption || transportFailure(*a) {
			return false
		}
		if last != nil {
			return a.ErrorCode == last.ErrorCode && plainWords(a.Error) == plainWords(last.Error) && a.ProfileID == last.ProfileID &&
				(a.Checkpoint == last.Checkpoint || s.workspace != nil && s.sameCandidate(last.WorktreePath, a.Checkpoint, last.Checkpoint))
		}
		last = a
	}
	return false
}

// recoverStep decides how a failed work step of a Project goes on: a lost
// connection is tried again later, then the same worker repairs up to the retry
// limit (once by default), then the approach changes up to maxStrategyChanges
// times, each time for a cause that differs from the last one, and then the
// owner decides. The lead never does the work itself. It reports whether the
// step goes on without the owner.
func (s *Service) recoverStep(ctx context.Context, t *Task, n *PlanNode, att *Attempt, retryLimit int, settings ScopeSettings, stages []Stage, events *[]Event, now time.Time) bool {
	diag := att.Error
	if transportFailure(*att) {
		if tries := t.lastTries(n.ID, transportFailure); tries < maxTransportTries {
			at := now.Add(transportWait << (tries - 1))
			n.State, n.RetryAt = NodePending, &at
			n.Reason = "The connection was lost. Lana tries again at " + at.Local().Format("15:04:05")
			n.Recovery = "The last try lost its connection. " + goesOn(*n)
			*events = append(*events, taskEvent(t.Scope, *t, "attempt.recovered", "system", map[string]any{"node_id": n.ID, "attempt_id": att.ID, "reason": n.Reason, "error_code": att.ErrorCode}, now))
			return true
		}
		return false
	}
	if n.RetryCount < retryLimit && att.ErrorCode != CodeNoProgress && !s.noProgress(t, n.ID) {
		n.RetryCount++
		n.State = NodePending
		n.Reason = "Repairs its last try"
		n.Recovery = "Repairs the last try. " + goesOn(*n)
		return true
	}
	cause := failureCause(*att)
	if n.StrategyChanges >= maxStrategyChanges || n.StrategyChanges > 0 && n.StrategyCause == cause {
		return false
	}
	later := n.StrategyChanges > 0
	why := fmt.Sprintf("%s failed %d times: %s", n.Assignee, t.lastTries(n.ID, func(a Attempt) bool { return a.State == "failed" }), capRunes(diag, 1500))
	question := why + "\n\nWhat must the worker do differently? Identify the cause from the failed attempt, give concrete repair steps within scope and a check that proves the fix. Keep working changes. Do not weaken checks or permissions."
	if att.ErrorCode == CodeOutOfScope && strings.Contains(diag, ".npm-cache/") {
		question += " Check whether npm artifacts came from an earlier checkpoint. Keep source edits, exclude only newly generated cache files from the candidate, preserve project files and use npm_config_cache outside the repository. Verify the diff against the project base."
	}
	if later {
		question += "\n\nThis is a new failure after an earlier strategy change: the step failed again for a different reason. You may give exact commands for the worker to run in the step's own folder."
	}
	if att.ErrorCode == CodeNoProgress && att.Metrics != nil && att.Metrics.Warning != "" && !t.leadAnswers(settings) {
		if later || n.SideEffectRisk {
			return false
		}
		n.StrategyChanges++
		n.StrategyCause = cause
		n.State = NodePending
		n.Reason = "Restarting a repeated tool loop in a fresh session"
		n.Recovery = n.Reason + ". Keep the checkpoint, inspect the diff and try a different approach. " + goesOn(*n)
		*events = append(*events, taskEvent(t.Scope, *t, "step.strategy_changed", "system", map[string]any{"node_id": n.ID, "attempt_id": att.ID, "reason": why, "to": "fresh_session"}, now))
		return true
	}
	if !later && (att.ErrorCode != CodeNoProgress || !t.leadAnswers(settings)) {
		if other, choice, ok := s.otherWorker(ctx, t, *n, stages); ok {
			s.changeWorker(t, n, att, other, choice, why, cause, stages, events, now)
			return true
		}
	} else if n.SideEffectRisk {
		return false
	}
	if t.leadAnswers(settings) {
		before := *n
		summary, inputKey := att.Summary, att.InputKey
		state, code := att.State, att.ErrorCode
		eventsBefore := len(*events)
		s.askQuestion(ctx, t, n, att, stepQuestion{Question: question}, settings, events, now)
		att.State, att.ErrorCode = state, code
		d := &t.Decisions[len(t.Decisions)-1]
		if d.Status == withLead {
			d.Action = changeStrategy
			n = &t.Plan.Nodes[findNodeIndex(t.Plan.Nodes, d.NodeID)] // askLead added a step.
			n.StrategyChanges++
			n.StrategyCause = cause
			n.Recovery = "The lead changes the approach. " + goesOn(*n)
			*events = append(*events, taskEvent(t.Scope, *t, "step.strategy_changed", "system", map[string]any{"node_id": n.ID, "attempt_id": att.ID, "to": "lead", "reason": why}, now))
			return true
		}
		t.Decisions = t.Decisions[:len(t.Decisions)-1]
		*events = (*events)[:eventsBefore]
		if !later {
			return false
		}
		*n, att.Summary, att.InputKey = before, summary, inputKey
	} else if !later {
		return false
	}
	if n.SideEffectRisk {
		return false
	}
	if other, choice, ok := s.otherWorker(ctx, t, *n, stages); ok {
		s.changeWorker(t, n, att, other, choice, why, cause, stages, events, now)
		return true
	}
	return false
}

// changeWorker gives a failed step to another allowed worker for a strategy
// change and keeps the pin that the owner set.
func (s *Service) changeWorker(t *Task, n *PlanNode, att *Attempt, other ChoiceCatalogItem, choice StageChoice, why, cause string, stages []Stage, events *[]Event, now time.Time) {
	from := n.Assignee
	pinned := n.Pinned
	n.reassign(other.ProfileID, stages)
	n.Pinned, n.ProfileID, n.Assignee, n.AccountAuto = pinned, other.ProfileID, other.Name, false
	n.use(choice)
	n.AssignmentReason = "Took over after " + capRunes(why, 300)
	n.StrategyChanges++
	n.StrategyCause = cause
	n.State, n.Reason = NodePending, other.Name+" takes over from "+from
	n.Recovery = "Another worker takes over: " + why + "\nDo not repeat the same approach. " + goesOn(*n)
	*events = append(*events, taskEvent(t.Scope, *t, "step.strategy_changed", "system", map[string]any{"node_id": n.ID, "attempt_id": att.ID, "from": from, "to": other.Name, "reason": why}, now))
}

func goesOn(n PlanNode) string {
	if n.ResumeRef != "" {
		return "The files of the last try are in the work folder. Keep what is right and go on from there."
	}
	return "Look at what is already in the work folder before you start."
}

// otherWorker finds another agent that may do the step: one that the stage
// allows, or one that already works in this plan. A pin is never replaced. The
// stage choice comes with it: it holds the owner's model and account.
func (s *Service) otherWorker(ctx context.Context, t *Task, n PlanNode, stages []Stage) (ChoiceCatalogItem, StageChoice, bool) {
	if n.Pinned || n.DeviceID != "" && n.DeviceID != "local" && n.DeviceID != s.LocalDeviceID() {
		return ChoiceCatalogItem{}, StageChoice{}, false
	}
	catalog, err := s.ListChoices(ctx, t.Scope, "", "")
	if err != nil {
		return ChoiceCatalogItem{}, StageChoice{}, false
	}
	role := executionRole(n)
	st, rp := stagePolicy(stages, n.StageID, role)
	var refs []StageChoice
	if rp != nil {
		refs = rp.Choices
	}
	if len(refs) == 0 {
		for _, o := range t.Plan.Nodes {
			if o.Kind == "work" && o.ID != n.ID {
				refs = append(refs, StageChoice{ProfileID: o.ProfileID})
			}
		}
	}
	tried := map[string]bool{n.ProfileID: true}
	if lead, ok := canonicalProfileMatch(catalog, t.Coordinator); ok {
		tried[lead.ProfileID] = true
	}
	for _, a := range t.Attempts {
		if a.NodeID == n.ID {
			tried[a.ProfileID] = true
		}
	}
	for _, ref := range refs {
		item, ok := canonicalProfileMatch(catalog, ref.ProfileID)
		if !ok || tried[item.ProfileID] || item.Paid || item.canTake(st, role) != "" {
			continue
		}
		probe := n
		probe.release()
		probe.ProfileID = item.ProfileID
		probe.use(ref)
		if item.Available && s.canStart(&probe, item) {
			return item, ref, true
		}
	}
	return ChoiceCatalogItem{}, StageChoice{}, false
}

// use takes the model and the account that the owner set for a stage choice.
func (n *PlanNode) use(c StageChoice) {
	n.ProviderID, n.ModelID, n.Effort = c.ProviderID, c.ModelID, c.Effort
	if c.Account != nil && c.Account.Mode == AccountModePinned {
		n.AccountRef, n.AccountLabel = c.Account.Ref, c.Account.Label
	}
}

// checkpoint keeps the files of a try that did not finish, so that the next one
// goes on from them. It returns nothing when there is nothing new to keep.
func (s *Service) checkpoint(ctx context.Context, taskID string, node PlanNode, dir, base string, owned bool) string {
	if s.workspace == nil || !owned || dir == "" || node.Kind != "work" {
		return ""
	}
	sha, err := s.workspace.SnapshotTaskWorktree(ctx, dir, taskID, node.ID)
	if err != nil || sha == "" || sha == base {
		return ""
	}
	return sha
}

// waits reports whether a step must not start yet after a lost connection.
func (n PlanNode) waits(now time.Time) bool { return n.RetryAt != nil && now.Before(*n.RetryAt) }

// answeredBefore finds the answer to a question that another step already asked
// in this task. A step that asks the same again did not understand the answer.
func (t *Task) answeredBefore(nodeID, question string) *Decision {
	q := plainWords(question)
	if strings.TrimSpace(q) == "" {
		return nil
	}
	var found *Decision
	for i := range t.Decisions {
		d := &t.Decisions[i]
		first, _, _ := strings.Cut(d.Reason, "\n\n")
		if d.Kind != workerQuestion || d.Status != "resolved" || d.Action == changeStrategy || plainWords(first) != q {
			continue
		}
		if d.NodeID == nodeID {
			return nil
		}
		found = d
	}
	return found
}

// escalate gives a failed step to the owner. The other branches go on.
func (t *Task) escalate(nodeID, attemptID string, tries int, diag string, stages []Stage, events *[]Event, now time.Time) {
	n := &t.Plan.Nodes[findNodeIndex(t.Plan.Nodes, nodeID)]
	n.State, n.Reason = NodeNeedsInput, diag
	d := Decision{
		ID: newID("dec"), TaskID: t.ID, NodeID: nodeID, AttemptID: attemptID, Kind: "escalation", Action: "resolve_failure",
		Reason:  fmt.Sprintf("Step %q failed after %d tries: %s", n.Title, tries, diag),
		Choices: []string{"retry", "reassign", "cancel"}, Status: "pending", CreatedAt: now,
	}
	t.Decisions = append(t.Decisions, d)
	t.holdFor(stages, d.Reason)
	*events = append(*events, taskEvent(t.Scope, *t, "decision.requested", "system", map[string]any{"decision_id": d.ID, "node_id": nodeID, "reason": d.Reason}, now))
}

// remoteUnavailable handles a step that another laptop could not take. Nothing
// ran there, so it is tried again later before the owner is asked.
func (s *Service) remoteUnavailable(ctx context.Context, t *Task, attemptID, nodeID, reason string, revision int, now time.Time) {
	stages, _, _ := s.resolveStagesForScope(ctx, t.Scope, t.BoardID)
	settings, _ := s.loadOrDefaultSettings(ctx, t.Scope)
	i := slices.IndexFunc(t.Attempts, func(a Attempt) bool { return a.ID == attemptID })
	j := findNodeIndex(t.Plan.Nodes, nodeID)
	if i < 0 || j < 0 {
		return
	}
	att := &t.Attempts[i]
	att.ErrorCode, att.ReconciliationStatus, att.Disconnected = errorCode(ExecutionStatus{State: "failed", Error: reason}, now), "reconciled", false
	t.Plan.Nodes[j].Disconnected = false
	events := []Event{taskEvent(t.Scope, *t, "attempt.failed", "system", map[string]any{"attempt_id": attemptID, "node_id": nodeID, "reason": reason}, now)}
	if !transportFailure(*att) || !s.recoverStep(ctx, t, &t.Plan.Nodes[j], att, 0, settings, stages, &events, now) {
		t.escalate(nodeID, attemptID, max(1, t.lastTries(nodeID, transportFailure)), reason, stages, &events, now)
	}
	t.syncQuestions(stages, now)
	t.Revision++
	t.UpdatedAt = now
	t.AllowedActions = s.computeAllowedActions(*t)
	_, _ = s.store.SaveTask(ctx, *t, revision, events, nil)
}

// reconcileRemotes asks the laptops about attempts whose connection was lost.
// A linked laptop has its own waiter, which does this itself.
func (s *Service) reconcileRemotes(ctx context.Context) {
	tasks, err := s.store.ListAllActiveTasks(ctx)
	if err != nil || s.peerTransport() == nil {
		return
	}
	for _, t := range tasks {
		if !t.project() || t.State == TaskCanceling {
			continue
		}
		for _, a := range t.Attempts {
			if a.State != "running" || !a.Disconnected || a.TaskOwnedWorktree || a.DeviceID == "" || a.DeviceID == "local" || a.DeviceID == s.LocalDeviceID() {
				continue
			}
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				_, _ = s.ReconcileRemoteAttempt(ctx, t.Scope, t.ID, a.ID)
			}()
		}
	}
}

func (s *Service) peerTransport() PeerTransport {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.peers
}
