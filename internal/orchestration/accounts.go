package orchestration

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// restingFor is how long an account rests whose quota ran out without a time.
const restingFor = 15 * time.Minute

func accountKey(executor, account string) string { return executor + "|" + account }

// restAccount remembers that an account has no quota, for all tasks of projects.
func (s *Service) restAccount(key string, until time.Time) {
	s.restMu.Lock()
	defer s.restMu.Unlock()
	if s.resting == nil {
		s.resting = map[string]time.Time{}
	}
	if until.IsZero() {
		delete(s.resting, key)
	} else {
		s.resting[key] = until
	}
}

func (s *Service) restingUntil(key string) time.Time {
	s.restMu.Lock()
	defer s.restMu.Unlock()
	return s.resting[key]
}

// quotaKey names the plan that an attempt used.
func (a Attempt) quotaKey() string {
	if a.Executor == "lana" { // Its quota belongs to the agent's own provider.
		return accountKey(a.Executor, a.ProfileID)
	}
	return accountKey(a.Executor, a.AccountLabel)
}

func clockOf(at, now time.Time) string {
	if at.Local().Format(time.DateOnly) != now.Local().Format(time.DateOnly) {
		return at.Local().Format("15:04 on 2 January")
	}
	return at.Local().Format("15:04")
}

const quotaUntil = " has no quota until "

func noQuotaUntil(name string, at, now time.Time) string {
	return name + quotaUntil + clockOf(at, now)
}

// projectAccounts adds what the assignment in a project looks at: the quota,
// what costs money, and how much all open tasks use each account now.
func (s *Service) projectAccounts(ctx context.Context, choices []ChoiceCatalogItem) {
	now := s.now().UTC()
	type use struct {
		active int
		tokens int64
	}
	uses := map[string]use{}
	if slices.ContainsFunc(choices, func(c ChoiceCatalogItem) bool { return len(c.Accounts) > 0 }) {
		tasks, _ := s.store.ListAllActiveTasks(ctx)
		for _, t := range tasks {
			for _, a := range t.Attempts {
				u := uses[a.quotaKey()]
				if a.State == "running" {
					u.active++
				}
				u.tokens += a.Usage.InputTokens + a.Usage.OutputTokens
				uses[a.quotaKey()] = u
			}
		}
	}
	for i := range choices {
		c := &choices[i]
		key := accountKey(c.Executor, "")
		if c.Executor == "lana" {
			key = accountKey(c.Executor, c.ProfileID)
		}
		if at := s.restingUntil(key); at.After(now) && c.Available {
			c.Available, c.Reason, c.ResetAt = false, noQuotaUntil(c.Name, at, now), &at
		}
		c.Accounts = slices.Clone(c.Accounts)
		for j := range c.Accounts {
			a := &c.Accounts[j]
			key := accountKey(c.Executor, cmp.Or(a.Label, a.Ref))
			a.Active, a.Tokens = uses[key].active, uses[key].tokens
			at := s.restingUntil(key)
			if a.ResetAt != nil && a.ResetAt.After(at) {
				at = *a.ResetAt
			}
			a.ResetAt = nil
			if at.After(now) {
				a.ResetAt = &at
				if a.Available {
					a.Available, a.Reason = false, noQuotaUntil(cmp.Or(a.Label, a.Ref), at, now)
				}
			}
		}
	}
}

// startsOn counts a step that starts now, for the next step of the same round.
func startsOn(catalog []ChoiceCatalogItem, r ResolvedAssignment) {
	for i := range catalog {
		for j := range catalog[i].Accounts {
			if a := &catalog[i].Accounts[j]; catalog[i].Executor == r.Executor && r.AccountRef != "" && a.Ref == r.AccountRef {
				a.Active++
			}
		}
	}
}

// autoAccount picks the account for Auto: the first of the owner's order that
// has quota, and among equals the one that the fewest steps use. It never picks
// an account that costs money. The owner must choose that one.
func autoAccount(item ChoiceCatalogItem) (best ChoiceAccountInfo, unavailable string, resetAt *time.Time) {
	pool := slices.DeleteFunc(slices.Clone(item.Accounts), func(a ChoiceAccountInfo) bool { return !a.InPool || a.Paid })
	slices.SortFunc(pool, func(a, b ChoiceAccountInfo) int {
		return cmp.Or(cmp.Compare(a.Priority, b.Priority), cmp.Compare(a.Active, b.Active), cmp.Compare(a.Ref, b.Ref))
	})
	for _, a := range pool {
		switch {
		case a.Available:
			return a, "", nil
		case a.ResetAt != nil && (resetAt == nil || a.ResetAt.Before(*resetAt)):
			resetAt = a.ResetAt
		}
	}
	switch paid := item.paidAccount(); {
	case paid == nil:
		unavailable = fmt.Sprintf("no eligible pooled account is currently available for %s. Check account sign-in and pool settings", item.Name)
	case resetAt != nil:
		unavailable = fmt.Sprintf("no plan of %s has quota left. Lana does not switch to the paid account %s by itself", item.Name, paid.name())
	default:
		unavailable = fmt.Sprintf("%s can only use the paid account %s now, and each call costs money. Choose that account for the stage to allow it, or give the step to another agent", item.Name, paid.name())
	}
	return ChoiceAccountInfo{}, unavailable, resetAt
}

func (a ChoiceAccountInfo) name() string { return cmp.Or(a.Label, a.Ref) }

// paidAccount is the account that costs money and that the agent could use now.
func (c ChoiceCatalogItem) paidAccount() *ChoiceAccountInfo {
	var best *ChoiceAccountInfo
	for i := range c.Accounts {
		if a := &c.Accounts[i]; a.Paid && a.InPool && a.Available && (best == nil || a.Priority < best.Priority) {
			best = a
		}
	}
	return best
}

// needsPaid gives the paid account of an agent that has no plan here, not even
// an empty one. Such an agent works only when the owner agrees to pay.
func (c ChoiceCatalogItem) needsPaid() *ChoiceAccountInfo {
	if slices.ContainsFunc(c.Accounts, func(a ChoiceAccountInfo) bool { return !a.Paid && a.InPool && (a.Available || a.ResetAt != nil) }) {
		return nil
	}
	return c.paidAccount()
}

// waitForQuota keeps a step in the queue until the quota of its agent is back.
// It reports whether the step waits and whether that is new.
func (t *Task) waitForQuota(n *PlanNode, r ResolvedAssignment, events *[]Event, now time.Time) (waits, changed bool) {
	if !t.project() || r.Available || r.ResumeAt == nil {
		return false, false
	}
	reason := "queued: " + r.Unavailable
	if clock := clockOf(*r.ResumeAt, now); !strings.Contains(reason, clock) {
		reason += ". It can go on at " + clock
	}
	changed = n.State != NodeQueued || n.Reason != reason
	if changed {
		*events = append(*events, taskEvent(t.Scope, *t, "resource.queued", "system", map[string]any{"node_id": n.ID, "reason": reason, "resume_at": *r.ResumeAt}, now))
	}
	n.State, n.Reason, n.QueuedAt = NodeQueued, reason, nil
	return true, changed
}

// quotaAlternative continues a step whose plan ran out on another account or
// choice that the owner allowed for it. A pin is never replaced, and nothing
// that costs money takes over by itself. Without one the owner is asked.
func (s *Service) quotaAlternative(ctx context.Context, t *Task, n *PlanNode, att *Attempt, back time.Time, stages []Stage, events *[]Event, now time.Time) bool {
	if !t.project() {
		return false
	}
	until := back
	if until.After(now) {
		att.QuotaBack = &back
	} else {
		until = now.Add(restingFor)
	}
	key := att.quotaKey()
	// Nobody here knows the accounts of a linked laptop, so there only another
	// agent can help.
	here := att.DeviceID == "" || att.DeviceID == s.LocalDeviceID()
	if here {
		s.restAccount(key, until)
	}
	giveUp := func() bool {
		if back.IsZero() { // The owner may know better, so the next try is not held back.
			s.restAccount(key, time.Time{})
		}
		return false
	}
	catalog, err := s.ListChoices(ctx, t.Scope, "", "")
	if err != nil || n.leadOnly() {
		return giveUp()
	}
	role := executionRole(*n)
	st, rp := stagePolicy(stages, n.StageID, role)
	catalog = fitCatalog(catalog, st, role)
	next := ""
	if item, ok := canonicalProfileMatch(catalog, n.ProfileID); ok && here && n.AccountAuto && s.canStart(n, item) {
		next = item.Name + " on another account"
	} else if !n.Pinned && rp != nil && rp.Mode != StagePolicyFixed && slices.ContainsFunc(rp.Choices, func(ch StageChoice) bool { return ch.ID == n.ChoiceID }) {
		if r, _, err := ResolveStageAssignment(rp, catalog, s.LocalDeviceID(), t.Brief+" "+n.Goal, "", "", "", ""); err == nil && r.Available && (here || r.ProfileID != att.ProfileID) {
			next = cmp.Or(r.AgentName, r.ProfileID)
			n.release()
		}
	}
	if next == "" {
		return giveUp()
	}
	n.State, n.Reason = NodePending, noQuotaUntil(cmp.Or(att.AccountLabel, att.ProfileID), until, now)+". It goes on with "+next
	*events = append(*events, taskEvent(t.Scope, *t, "attempt.fallback", "system", map[string]any{"attempt_id": att.ID, "node_id": n.ID, "reason": n.Reason}, now))
	return true
}

// ownerRetries lets the owner try an agent again before its quota should be back.
func (s *Service) ownerRetries(t *Task, d *Decision, actor string) {
	if d.Kind != quotaDecision || !ownerAction(actor) {
		return
	}
	for _, a := range t.Attempts {
		if a.ID == d.AttemptID {
			s.restAccount(a.quotaKey(), time.Time{})
		}
	}
}

// Step accounts come from the local catalog. Never accept a path or a
// credential from a chat, or silently choose a different account.
func (item ChoiceCatalogItem) stepAccount(label, local string) (ChoiceAccountInfo, error) {
	var found ChoiceAccountInfo
	for _, a := range item.Accounts {
		if a.Label != label || (a.DeviceID != "" && a.DeviceID != local) {
			continue
		}
		if found.Ref != "" || a.Ref == "" || a.Paid || !a.InPool || !a.Available && a.ResetAt == nil {
			return ChoiceAccountInfo{}, codedErr(ErrIncompatibleChoice, "account_unavailable", "choose a unique, enabled subscription account from accounts", nil)
		}
		found = a
	}
	if found.Ref == "" {
		return found, codedErr(ErrIncompatibleChoice, "account_missing", "select a local account label from accounts", nil)
	}
	return found, nil
}
