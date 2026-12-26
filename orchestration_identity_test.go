package lana

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/devices"
	"github.com/ridhomujizat/lana-harness/internal/orchestration"
)

func TestOrchestrationStartupBeforePeerTransport(t *testing.T) {
	ctx := context.Background()
	rt := newRepairRuntime(t, 0, 0)
	path := filepath.Join(rt.home, "devices.json")
	first, err := devices.OpenPersistentStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if rt.Orchestration().LocalDeviceID() != "local" {
		t.Fatal("expected startup without transport")
	}
	st := rt.store.(orchestration.Store)
	scope := orchestration.Scope{Kind: orchestration.ScopeWorkbench, SpaceID: "space"}
	// Only a laptop with a folder for this space can still hold older work.
	settings := orchestration.ScopeSettings{ScopeKey: scope.Key(), Revision: 1, DeviceMappings: []orchestration.DeviceWorkspaceMapping{{DeviceID: "d_deadbeef", WorkspacePath: "/there"}}}
	if err := st.SaveSettings(ctx, settings, 0, nil, nil); err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{"own": first.SelfID(), "legacy": "local", "pending": first.SelfID(), "peer": "d_deadbeef"}
	for key, id := range ids {
		// The fifth restart in a row makes recovery synchronous and prevents any
		// model call.
		task := orchestration.Task{ID: key, Revision: 1, Scope: scope, State: orchestration.TaskRunning,
			Plan:     orchestration.Plan{Nodes: []orchestration.PlanNode{{ID: "work", State: orchestration.NodeRunning, RetryCount: 1, RetryLimit: 1, Disconnected: key == "pending"}}},
			Attempts: []orchestration.Attempt{{ID: "a-" + key, NodeID: "work", Executor: "lana", DispatchKey: key, State: "running", DeviceID: id}},
		}
		for i := range 4 {
			task.Attempts = append(task.Attempts, orchestration.Attempt{ID: fmt.Sprintf("a-%s-%d", key, i), NodeID: "work", Executor: "lana", State: "failed", DeviceID: id, Error: "interrupted by daemon restart"})
		}
		if key == "pending" {
			task.Attempts[0].Disconnected = true
			task.Attempts[0].ReconciliationStatus = "pending"
		}
		if _, err := st.SaveTask(ctx, task, 0, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	rt.StartOrchestration(ctx)
	if got := rt.Orchestration().LocalDeviceID(); got != first.SelfID() {
		t.Fatalf("device = %s, want %s", got, first.SelfID())
	}
	for key := range ids {
		task, err := st.GetTask(ctx, scope.Key(), key)
		if err != nil {
			t.Fatal(err)
		}
		a := task.Attempts[0]
		if key == "peer" {
			if !a.Disconnected || a.State != "running" || a.ReconciliationStatus != "pending" {
				t.Errorf("remote attempt = %+v", a)
			}
		} else if a.Disconnected || task.Plan.Nodes[0].Disconnected || a.State != "failed" || a.ReconciliationStatus != "reconciled" || task.State != orchestration.TaskNeedsInput {
			t.Errorf("%s recovery = %s, %+v", key, task.State, a)
		}
	}
}
