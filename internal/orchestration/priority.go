package orchestration

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// agingStep is how long a waiting task needs to count as one priority higher,
// so that a low one also runs while others keep coming.
const agingStep = 15 * time.Minute

// priorityOf checks a priority from a chat or the UI.
func priorityOf(v string) (string, error) {
	switch v = strings.ToLower(strings.TrimSpace(v)); v {
	case "":
		return PriorityNormal, nil
	case PriorityHigh, PriorityNormal, PriorityLow:
		return v, nil
	}
	return "", codedErr(ErrInvalidInput, "invalid_priority", fmt.Sprintf("priority must be high, normal or low, got %q", v), nil)
}

// setPriority changes who gets the next free slots. Running work goes on.
func (t *Task) setPriority(v string) error {
	if !t.project() {
		return codedErr(ErrInvalidInput, "invalid_priority", "only a task of a project has a priority", nil)
	}
	if strings.TrimSpace(v) == "" {
		return codedErr(ErrInvalidInput, "invalid_priority", "priority must be high, normal or low", nil)
	}
	p, err := priorityOf(v)
	if err == nil {
		t.Priority = p
	}
	return err
}

// waitingSince is when the task began to wait for a slot, or got its last one.
func (t Task) waitingSince() (time.Time, bool) {
	var since time.Time
	waits := false
	for _, n := range t.Plan.Nodes {
		if n.State == NodeQueued && n.QueuedAt != nil && (!waits || n.QueuedAt.Before(since)) {
			since, waits = *n.QueuedAt, true
		}
	}
	for _, a := range t.Attempts {
		if a.StartedAt.After(since) {
			since = a.StartedAt
		}
	}
	return since, waits
}

// urgency is the priority after aging: 2 high, 1 normal, 0 low.
func (t Task) urgency(since, now time.Time) int {
	level := 1
	switch t.Priority {
	case PriorityHigh:
		level = 2
	case PriorityLow:
		level = 0
	}
	if !since.IsZero() && now.After(since) {
		level += int(now.Sub(since) / agingStep)
	}
	return min(level, 2)
}

// slotClaim is one task that waits for slots.
type slotClaim struct {
	task, scope string
	urgency     int
	since       time.Time
	steps       int // that wait
}

// nextSlots hands out the free slots one by one: to the most urgent task, then
// to the project and the task that use the fewest, then to the one that waits
// longest. It returns how many slots each task gets. scopeFree limits each
// project or space.
func nextSlots(claims []slotClaim, free int, scopeFree, scopeUses, taskUses map[string]int) map[string]int {
	got := map[string]int{}
	inScope := map[string]int{}
	for ; free > 0; free-- {
		best := -1
		for i, c := range claims {
			if got[c.task] >= c.steps || inScope[c.scope] >= scopeFree[c.scope] {
				continue
			}
			if best < 0 {
				best = i
				continue
			}
			b := claims[best]
			if cmp.Or(
				cmp.Compare(b.urgency, c.urgency),
				cmp.Compare(scopeUses[c.scope]+inScope[c.scope], scopeUses[b.scope]+inScope[b.scope]),
				cmp.Compare(taskUses[c.task]+got[c.task], taskUses[b.task]+got[b.task]),
				c.since.Compare(b.since),
				cmp.Compare(c.task, b.task),
			) < 0 {
				best = i
			}
		}
		if best < 0 {
			break
		}
		got[claims[best].task]++
		inScope[claims[best].scope]++
	}
	return got
}

const othersFirst = "queued: another task gets the next free slot"

// yields tells why a ready step leaves the free slots to other tasks.
func (s *Service) yields(ctx context.Context, t Task, now time.Time) string {
	scope := t.Scope.Key()
	if free, scopeFree, _, _ := s.admission.room([]slotClaim{{scope: scope}}); free <= 0 || scopeFree[scope] <= 0 {
		return "" // Without a free slot the limit itself is the reason, and reading all tasks is slow.
	}
	active, err := s.store.ListAllActiveTasks(ctx)
	if err != nil {
		return ""
	}
	since, waits := t.waitingSince()
	if !waits {
		since = now
	}
	me := slotClaim{task: t.ID, scope: t.Scope.Key(), urgency: t.queueUrgency(since, now), since: since, steps: 1}
	claims := []slotClaim{me}
	for _, o := range active {
		if o.ID == t.ID || o.Pause != nil || o.State != TaskQueued && o.State != TaskRunning && o.State != TaskReviewing {
			continue
		}
		since, waits := o.waitingSince()
		if !waits {
			continue
		}
		steps := 0
		for _, n := range o.Plan.Nodes {
			if n.State == NodeQueued && n.QueuedAt != nil {
				steps++
			}
		}
		claims = append(claims, slotClaim{task: o.ID, scope: o.Scope.Key(), urgency: o.queueUrgency(since, now), since: since, steps: steps})
	}
	if len(claims) == 1 {
		return ""
	}
	free, scopeFree, scopeUses, taskUses := s.admission.room(claims)
	if free <= 0 || scopeFree[me.scope] <= 0 || nextSlots(claims, free, scopeFree, scopeUses, taskUses)[t.ID] > 0 {
		return "" // Without a free slot the limit itself is the reason.
	}
	return othersFirst
}

// admit reserves a slot for a step, or gives the reason why it waits.
func (s *Service) admit(ctx context.Context, t *Task, n *PlanNode, lease AdmissionLease) (ok bool, reason string) {
	now := s.now().UTC()
	if t.project() {
		if slots := t.workerSlots(); slots > 0 && lease.Role == RoleWorker {
			running := 0
			for _, o := range t.Plan.Nodes {
				if o.Kind == "work" && o.State == NodeRunning {
					running++
				}
			}
			if running >= slots {
				n.QueuedAt = nil
				return false, fmt.Sprintf("queued: this task runs at most %d at once", slots)
			}
		}
		if lease.Device == "" {
			reason = s.yields(ctx, *t, now)
		}
	}
	if reason == "" {
		ok, reason = s.admission.TryAdmit(lease)
	}
	// Only a wait for a slot counts for the order. Others cannot help a step
	// that waits for the files of a running one.
	if ok || strings.HasPrefix(reason, writeConflict) {
		n.QueuedAt = nil
	} else if n.QueuedAt == nil {
		n.QueuedAt = &now
	}
	return ok, reason
}

// queueOrder puts the most urgent tasks first and keeps the order otherwise.
func queueOrder(tasks []Task, now time.Time) []Task {
	levels := make(map[string]int, len(tasks))
	for _, t := range tasks {
		since, waits := t.waitingSince()
		if !waits {
			since = time.Time{}
		}
		levels[t.ID] = t.queueUrgency(since, now)
	}
	slices.SortStableFunc(tasks, func(a, b Task) int { return cmp.Compare(levels[b.ID], levels[a.ID]) })
	return tasks
}

// readyOrder gives the indexes of the steps, those first that most other steps
// wait for. With few slots that opens up parallel work sooner.
func readyOrder(p Plan) []int {
	after := map[string][]string{}
	for _, n := range p.Nodes {
		for _, d := range n.DependsOn {
			after[d] = append(after[d], n.ID)
		}
	}
	for _, e := range p.Edges {
		if !slices.Contains(after[e.From], e.To) {
			after[e.From] = append(after[e.From], e.To)
		}
	}
	open := map[string]bool{}
	for _, n := range p.Nodes {
		open[n.ID] = !n.State.IsTerminal()
	}
	unlocks := make([]int, len(p.Nodes))
	order := make([]int, len(p.Nodes))
	for i, n := range p.Nodes {
		order[i] = i
		seen := map[string]bool{n.ID: true}
		for next := slices.Clone(after[n.ID]); len(next) > 0; next = next[1:] {
			id := next[0]
			if seen[id] {
				continue
			}
			seen[id] = true
			if open[id] {
				unlocks[i]++
			}
			next = append(next, after[id]...)
		}
	}
	slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(unlocks[b], unlocks[a]) })
	return order
}

// startOrder is the order in which a dispatch looks at the steps.
func (t *Task) startOrder() []int {
	if t.project() {
		order := readyOrder(t.Plan)
		ranks := map[string]int{}
		for _, d := range t.Decisions {
			if d.Status == withLead {
				ranks[answerNodeID(d.ID)] = t.questionRank(d)
			}
		}
		if len(ranks) > 0 {
			slices.SortStableFunc(order, func(i, j int) int { return cmp.Compare(ranks[t.Plan.Nodes[j].ID], ranks[t.Plan.Nodes[i].ID]) })
		}
		return order
	}
	order := make([]int, len(t.Plan.Nodes))
	for i := range order {
		order[i] = i
	}
	return order
}
