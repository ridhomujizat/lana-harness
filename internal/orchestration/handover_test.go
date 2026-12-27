package orchestration

import (
	"strings"
	"testing"
)

func TestWorkerStartsFromTheReportsBeforeIt(t *testing.T) {
	long := strings.Repeat("Long story. ", 400) + "\n```lana-result\n{\"delivered\":[\"accounts.go: Add(service, name)\"]}\n```"
	task := Task{
		Brief:    "The owner wants Telegram and Slack accounts.",
		DoneWhen: []DoneWhenItem{goalItem("ui")},
		Plan: Plan{Nodes: []PlanNode{
			{ID: "plan", Kind: planNodeKind, State: NodePassed},
			{ID: "design", Kind: "work", Title: "Design", State: NodePassed, DependsOn: []string{"plan"}},
			{ID: "core", Kind: "work", Title: "Core", State: NodePassed, DependsOn: []string{"design"}},
			{ID: "icon", Kind: "work", Title: "Icon", State: NodePassed, DependsOn: []string{"plan"}},
			{ID: "ui", Kind: "work", Title: "UI", Goal: "Build the menu", State: NodePending, DependsOn: []string{"core"}},
		}},
		Attempts: []Attempt{
			{NodeID: "plan", State: "completed", Summary: "Split in four"},
			{NodeID: "design", State: "completed", Summary: "Logo at the lower right " + strings.Repeat("x", 900)},
			{NodeID: "core", State: "completed", Summary: "The first core"},
			{NodeID: "core", State: "completed", Summary: long, ChangedFiles: []string{"accounts.go"}},
			{NodeID: "core", State: "failed", Summary: "The broken core"},
			{NodeID: "icon", State: "completed", Summary: "The icon is new"},
		},
	}
	n := task.Plan.Nodes[4]
	task.workerPrompt(&n)
	for _, want := range []string{"The owner wants Telegram", "do only your own step", "Add(service, name)", "changed files: accounts.go", "Logo at the lower right", "(shortened)"} {
		if !strings.Contains(n.Instructions, want) {
			t.Errorf("the worker does not get %q", want)
		}
	}
	for _, no := range []string{"Long story", "The first core", "The broken core", "The icon is new", "Split in four", "Build the menu"} {
		if strings.Contains(n.Instructions, no) {
			t.Errorf("the worker gets %q", no)
		}
	}
	if len(n.Instructions) > 4500 {
		t.Errorf("the prompt is long: %d", len(n.Instructions))
	}

	// A repair starts from the step's own report.
	task.RepairPending = true
	n = task.Plan.Nodes[2]
	task.workerPrompt(&n)
	if !strings.Contains(n.Instructions, "Your own step, an earlier try") || !strings.Contains(n.Instructions, "Add(service, name)") || strings.Contains(n.Instructions, "The owner wants") {
		t.Errorf("the repair starts from the wrong text: %s", n.Instructions)
	}

	// A review compares the reports itself and must not be told to trust them.
	r := PlanNode{ID: "review", Kind: "review", DependsOn: []string{"ui"}}
	task.workerPrompt(&r)
	if r.Instructions != "" {
		t.Errorf("the review gets a handover: %s", r.Instructions)
	}
}
