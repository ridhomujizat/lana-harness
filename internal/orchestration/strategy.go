package orchestration

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
)

const maxTaskWorkers = 64

// workerSlots is the most attempts of the task that may run at once. Zero leaves
// it to the limits of the project and the device.
func (t Task) workerSlots() int {
	if t.Strategy == StrategySingle {
		return 1
	}
	return max(t.Workers, 0)
}

// checkedStrategy reads the owner's choice. Auto is saved as empty, the default.
func checkedStrategy(strategy string, workers int, exact bool) (string, error) {
	bad := func(format string, args ...any) (string, error) {
		return "", codedErr(ErrInvalidInput, "invalid_strategy", fmt.Sprintf(format, args...), nil)
	}
	strategy = strings.ToLower(strings.TrimSpace(strategy))
	if !slices.Contains([]string{"", StrategyAuto, StrategySingle, StrategySwarm}, strategy) {
		return bad("unknown strategy %q; use auto, single or swarm", strategy)
	}
	if workers < 0 || workers > maxTaskWorkers {
		return bad("workers must be 0 to %d", maxTaskWorkers)
	}
	if strategy == StrategySingle && workers > 1 {
		return bad("single uses one worker, not %d", workers)
	}
	if exact && workers == 0 {
		return bad("say how many workers you want exactly")
	}
	if strategy == StrategyAuto {
		strategy = ""
	}
	return strategy, nil
}

// feasibleWorkers refuses an exact number that the limits here never allow.
func feasibleWorkers(workers int, exact bool, l ResourceLimits) error {
	for _, limit := range []int{l.MaxScopeConcurrent, l.MaxDeviceConcurrent} {
		if exact && limit > 0 && workers > limit {
			return codedErr(ErrInvalidInput, "workers_over_limit", fmt.Sprintf("you asked for exactly %d workers, but the limit here is %d at once; raise the limit or ask for fewer", workers, limit), map[string]any{"limit": limit})
		}
	}
	return nil
}

func (s *Service) setStrategy(ctx context.Context, t *Task, actor, strategy string, workers int, exact bool) error {
	if !t.project() {
		return codedErr(ErrInvalidInput, "unknown_action", "only a project task has a strategy", nil)
	}
	if !ownerAction(actor) {
		return codedErr(ErrForbidden, "forbidden", "only the owner chooses the strategy and the number of workers", nil)
	}
	if t.State.IsTerminal() {
		return codedErr(ErrControlConflict, "task_ended", fmt.Sprintf("this task is %s", t.State), nil)
	}
	strategy, err := checkedStrategy(strategy, workers, exact)
	if err != nil {
		return err
	}
	settings, err := s.loadOrDefaultSettings(ctx, t.Scope)
	if err != nil {
		return err
	}
	if err := feasibleWorkers(workers, exact, settings.Limits); err != nil {
		return err
	}
	t.Strategy, t.Workers, t.WorkersExact = strategy, workers, exact
	return nil
}

// checkStrategy refuses new parallel work in a task that the owner wants done by
// one worker. ids are the new steps and the ones with other dependencies. Steps
// that were parallel before run one after the other.
func (t *Task) checkStrategy(p Plan, ids []string) error {
	if t.Strategy != StrategySingle {
		return nil
	}
	open := func(n PlanNode) bool { return n.Kind == "work" && !n.State.IsTerminal() }
	for _, a := range p.Nodes {
		if !open(a) || !slices.Contains(ids, a.ID) {
			continue
		}
		before := ancestorNodes(p, a.ID)
		for _, b := range p.Nodes {
			if b.ID != a.ID && open(b) && !before[b.ID] && !ancestorNodes(p, b.ID)[a.ID] {
				return codedErr(ErrInvalidInput, "strategy_single", fmt.Sprintf("this task uses a single worker, so %q and %q cannot run in parallel; put one after the other, or choose auto or swarm first", cmp.Or(a.Title, a.ID), cmp.Or(b.Title, b.ID)), map[string]any{"node_id": a.ID})
			}
		}
	}
	return nil
}

// planWidth is the most work steps that sit at the same depth of a plan, which
// is how many workers it can keep busy.
func planWidth(p Plan) int {
	depth, count, widest := map[string]int{}, map[int]int{}, 0
	var level func(n PlanNode) int
	level = func(n PlanNode) int {
		if d, ok := depth[n.ID]; ok {
			return d
		}
		d := 0
		for _, dep := range n.DependsOn {
			d = max(d, level(findPlanNodeByID(p, dep))+1)
		}
		depth[n.ID] = d
		return d
	}
	for _, n := range p.Nodes {
		if n.Kind == "work" && n.State != NodeSkipped {
			count[level(n)]++
			widest = max(widest, count[level(n)])
		}
	}
	return widest
}

// missingWorkers says that the plan cannot keep as many workers busy as the
// owner explicitly asked for. No idle job fills the gap.
func (t *Task) missingWorkers() string {
	if !t.WorkersExact {
		return ""
	}
	width := planWidth(t.Plan)
	if width >= t.Workers {
		return ""
	}
	return fmt.Sprintf("The owner asked for exactly %d workers, but this plan has work for only %d at the same time", t.Workers, width)
}
