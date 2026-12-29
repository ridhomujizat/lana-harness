package orchestration

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

// A graph of 121 steps in many branches runs every step once, never before its
// inputs, and one failed step delays only the steps behind it.
func TestLargeGraphRunsEveryStepOnce(t *testing.T) {
	branches, depth := 24, 5
	if raceDetector {
		branches = 8 // Its checks make every step about ten times as slow.
	}
	var mu sync.Mutex
	finished := map[string]bool{}
	deps := map[string][]string{}
	g := newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
		mu.Lock()
		defer mu.Unlock()
		for _, d := range deps[r.NodeID] {
			if !finished[d] {
				t.Errorf("%s started before %s was done", r.NodeID, d)
			}
		}
		if r.NodeID == "s3-1" && try == 1 {
			return ExecutionStatus{State: "failed", Error: "broken"}, nil
		}
		finished[r.NodeID] = true
		return passed(r)
	})
	var nodes []PlanNode
	var last []string
	add := func(id string, on ...string) {
		deps[id] = on
		nodes = append(nodes, workStep(id, on...))
	}
	for b := range branches {
		for d := range depth {
			id := fmt.Sprintf("s%d-%d", b, d)
			if d == 0 {
				add(id)
			} else {
				add(id, fmt.Sprintf("s%d-%d", b, d-1))
			}
		}
		last = append(last, fmt.Sprintf("s%d-%d", b, depth-1))
	}
	add("end", last...)
	started := time.Now()
	g.startIn(t, "", nodes)
	done := g.wait(t, settled)
	if done.State != TaskDone || len(done.Attempts) != len(nodes)+1 {
		t.Fatalf("%s %q attempts=%d of %d steps", done.State, done.Reason, len(done.Attempts), len(nodes))
	}
	if d := time.Since(started); d > 20*time.Second {
		t.Errorf("Lana itself needed %s for %d instant steps", d, len(nodes))
	}
}
