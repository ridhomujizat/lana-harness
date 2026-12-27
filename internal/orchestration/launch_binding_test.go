package orchestration

import (
	"context"
	"testing"
	"time"
)

func TestLaunchAccountAfterSnapshot(t *testing.T) {
	node := cloneJSON(PlanNode{AccountRef: "work", AccountLabel: "Work", DeviceID: "this"})
	if node.AccountRef != "" {
		t.Fatal("snapshot exposed account")
	}
	account := ChoiceAccountInfo{Ref: "work", Label: "Work", DeviceID: "this"}
	item := ChoiceCatalogItem{Name: "Antigravity", Accounts: []ChoiceAccountInfo{account, {Ref: "other", Label: "Work", DeviceID: "peer"}}}
	if err := restoreLaunchAccount(&node, item, "this"); err != nil || node.AccountRef != "work" {
		t.Fatalf("account = %s, err = %v", node.AccountRef, err)
	}
	node.AccountRef = ""
	item.Accounts = append(item.Accounts, account)
	if err := restoreLaunchAccount(&node, item, "this"); err == nil {
		t.Fatal("ambiguous label accepted")
	}
	item.Accounts = nil
	if err := restoreLaunchAccount(&node, item, "this"); err == nil {
		t.Fatal("missing account accepted")
	}
}

func TestLaunchRemoteReviewPermissions(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	fakePrintClient(t, dir, "codex", `printf '%s %s %s' "$1" "$2" "$3"`)
	sampler := &testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 8192, CPUs: 4}}
	s := NewService(ServiceOptions{Admission: NewResourceAdmission(sampler)})
	defer s.Close()
	req := RemoteDispatchRequest{AttemptID: "a", DispatchKey: "dk", Generation: 1, WorkspacePath: dir, Executor: "codex", Role: executionRole(PlanNode{Kind: "review"}), Scope: Scope{Kind: ScopeWorkbench, SpaceID: "s"}}
	result, err := s.Remote().HandleDispatch(ctx, req, true, []string{dir})
	for err == nil && result.State == "running" {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
			result, err = s.Remote().HandleStatus(ctx, req.AttemptID)
		}
	}
	if err != nil || result.State != "completed" || result.Summary != "exec --sandbox read-only" {
		t.Fatalf("receipt=%+v err=%v", result, err)
	}
}
