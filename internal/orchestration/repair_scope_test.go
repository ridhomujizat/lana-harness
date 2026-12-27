package orchestration

import (
	"slices"
	"testing"
	"time"
)

func TestRepairReachesTheFilesOfEarlierSteps(t *testing.T) {
	step := func(id string, scope []string, deps ...string) PlanNode {
		return PlanNode{ID: id, Kind: "work", Role: RoleWorker, State: NodePassed, ScopePaths: scope, DependsOn: deps}
	}
	for name, c := range map[string]struct {
		nodes []PlanNode
		deps  []string
		file  string
		want  string
		scope []string
	}{
		"a file of an earlier step": {
			[]PlanNode{step("discount", []string{"src/discount.js"}), step("other", []string{"x"}), step("last", []string{"README.md"}, "discount")},
			[]string{"last"}, "src/discount.js", "last", []string{"README.md", "src/discount.js"},
		},
		"the parallel step that owns the file": {
			[]PlanNode{step("a", []string{"a/"}), step("b", []string{"b/"}), step("c", []string{"c/"})},
			[]string{"a", "b", "c"}, "a/x.js", "a", []string{"a/"},
		},
		"an earlier step without limits": {
			[]PlanNode{step("free", nil), step("last", []string{"README.md"}, "free")},
			[]string{"last"}, "", "last", nil,
		},
	} {
		t.Run(name, func(t *testing.T) {
			review := PlanNode{ID: "review", Kind: "review", Role: RoleReviewer, State: NodeReviewing, DependsOn: c.deps}
			task := Task{ID: "t", Plan: Plan{Nodes: append(c.nodes, review)}, DoneWhen: []DoneWhenItem{{ID: "k", Text: "Right", Status: "not_met", Reason: "wrong"}}}
			if err := ValidatePlan(&task.Plan); err != nil {
				t.Fatal(err)
			}
			if c.file != "" {
				task.Findings = []Finding{{ID: "f", Kind: "bug", Status: "open", DoneWhenID: "k", Title: "wrong", File: c.file, Severity: "medium"}}
				if len(task.blockers()) != 1 {
					t.Fatal("the finding does not block")
				}
			}
			if !task.queueRepair(&task.Plan.Nodes[len(task.Plan.Nodes)-1], nil, time.Now()) {
				t.Fatal("no repair")
			}
			for _, n := range task.Plan.Nodes {
				if n.Kind == "work" && (n.State == NodePending) != (n.ID == c.want) {
					t.Errorf("%s is %s", n.ID, n.State)
				}
			}
			if got := findPlanNode(task.Plan.Nodes, c.want).ScopePaths; !slices.Equal(got, c.scope) {
				t.Errorf("scope = %v", got)
			}
		})
	}
}
