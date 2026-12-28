package orchestration

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBestPlace(t *testing.T) {
	local := placeOption{ID: "here", Local: true, Inputs: true}
	studio := placeOption{ID: "studio", Name: "Studio", Free: 2, Load: 0.5}
	linux := placeOption{ID: "linux", Name: "Linux", Free: 2, Load: 0.1}
	busy := func(o placeOption) placeOption { o.Busy = true; return o }
	refused := func(o placeOption) placeOption { o.Refused = o.ID + " cannot"; return o }
	inputs := func(o placeOption) placeOption { o.Inputs = true; return o }
	for name, c := range map[string]struct {
		in   []placeOption
		want string
	}{
		"nothing travels without a need":      {[]placeOption{studio, local, linux}, "here"},
		"a busy laptop gives the work away":   {[]placeOption{busy(local), studio, linux}, "linux"},
		"the one with the inputs comes first": {[]placeOption{busy(local), inputs(studio), linux}, "studio"},
		"room counts more than the inputs":    {[]placeOption{busy(local), busy(inputs(studio)), linux}, "linux"},
		"all busy: it waits here":             {[]placeOption{busy(studio), busy(local)}, "here"},
		"this laptop has no such agent":       {[]placeOption{refused(local), busy(studio)}, "studio"},
	} {
		if got, reason, ok := bestPlace(c.in); !ok || got.ID != c.want || reason == "" {
			t.Errorf("%s: got %s (%s)", name, got.ID, reason)
		}
	}
	if _, reason, ok := bestPlace([]placeOption{refused(local), refused(studio)}); ok || !strings.Contains(reason, "studio cannot") {
		t.Fatalf("reason %q", reason)
	}
}

func TestRemoteRoomCountsWhatWasJustSent(t *testing.T) {
	c := RemoteCapabilities{MaxConcurrent: 2, ActiveSlots: 0}
	if free, busy := c.busy(1); free != 1 || busy {
		t.Fatalf("free %d busy %v", free, busy)
	}
	if _, busy := c.busy(2); !busy {
		t.Fatal("two steps were sent, so it is full")
	}
	c.Resources.CPULoadRatio = 0.95
	if _, busy := c.busy(0); !busy {
		t.Fatal("its CPU is full")
	}
}

func TestInputsAreWhereTheyWereMade(t *testing.T) {
	task := Task{Attempts: []Attempt{
		{NodeID: "a", State: "completed", DeviceID: "studio", StartedAt: time.Now()},
		{NodeID: "b", State: "completed", DeviceID: "linux"},
	}}
	if !task.madeOn([]string{"a"}, "studio") || task.madeOn([]string{"a", "b"}, "studio") || task.madeOn(nil, "studio") {
		t.Fatal("wrong place of the inputs")
	}
}

// The device is Auto. While this laptop is full the step goes to the linked
// one, and the next try can come back.
func TestAutoDeviceUsesALinkedLaptopAndComesBack(t *testing.T) {
	repo := initTempGitRepo(t)
	l := newLinkedRun(t, repo, func(wt string, _ ExecutionRequest) { putFile(t, filepath.Join(wt, "src", "a.txt"), "made there\n") })
	l.svc.admission.SetDeviceLimits(ResourceLimits{MaxDeviceConcurrent: 1, MaxScopeConcurrent: 4})
	if ok, why := l.svc.admission.TryAdmit(AdmissionLease{Key: "other", ScopeKey: "project:other"}); !ok {
		t.Fatal(why)
	}
	task, err := l.svc.CreateTask(t.Context(), l.scope, "owner", CreateTaskRequest{
		Title: "Result", Brief: "Make it", Workspace: repo, Autonomy: AutonomyAuto,
		Plan: &Plan{Nodes: []PlanNode{{ID: "w", Title: "Work", Kind: "work", Role: RoleWorker, Assignee: "worker", DeviceID: deviceAuto, StageID: StageInProgress}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	task = waitForTaskState(t, l.svc, l.scope, task.ID, func(v Task) bool { return len(v.Attempts) > 0 && v.Attempts[0].State == "completed" })
	a := task.Attempts[0]
	if a.DeviceID != "there" || !slices.Contains(a.Auto, "device") || !strings.Contains(a.AssignmentReason, "Studio") {
		t.Fatalf("device %s auto %v reason %q", a.DeviceID, a.Auto, a.AssignmentReason)
	}
	l.svc.admission.Release("other")
	n := task.Plan.Nodes[findNodeIndex(task.Plan.Nodes, "w")]
	place := func(t *testing.T, r ResolvedAssignment) string {
		l.svc.stepCatalog(&task, &n, nil, nil)
		l.svc.placeStep(t.Context(), &task, &n, &r)
		return r.DeviceID
	}
	worker := ResolvedAssignment{ProfileID: "worker", Executor: "worker", DeviceID: "here", Available: true}
	if got := place(t, worker); got != "here" {
		t.Fatalf("with room here the next try goes to %s", got)
	}
	l.svc.admission.SetDeviceLimits(ResourceLimits{MaxDeviceConcurrent: 1, MaxScopeConcurrent: 4})
	_, _ = l.svc.admission.TryAdmit(AdmissionLease{Key: "other", ScopeKey: "project:other"})
	defer l.svc.admission.Release("other")
	if got := place(t, worker); got != "there" {
		t.Fatalf("got %s", got)
	}
	// The other laptop does not tell whether its account costs money, so an
	// empty plan here is no reason to go there.
	back := time.Now().Add(time.Hour)
	empty := worker
	empty.Available, empty.Unavailable, empty.ResumeAt = false, "worker has no quota", &back
	if got := place(t, empty); got != "here" {
		t.Fatalf("without quota here it went to %s", got)
	}
	onlyPaid := worker
	onlyPaid.Available, onlyPaid.Unavailable, onlyPaid.noPlan = false, "worker has only a paid account", true
	if got := place(t, onlyPaid); got != "here" {
		t.Fatalf("without a plan here it went to %s", got)
	}
	// An agent of Lana and a pinned account exist only here.
	pinned := worker
	pinned.AccountMode = AccountModePinned
	if got := place(t, pinned); got != "here" {
		t.Fatalf("a pinned account went to %s", got)
	}
	native := worker
	native.Executor = "lana"
	if got := place(t, native); got != "here" {
		t.Fatalf("an agent of Lana went to %s", got)
	}
	// A laptop that the owner chose stays.
	n.DeviceAuto, n.DeviceID = false, "there"
	l.svc.admission.Release("other")
	r := worker
	l.svc.placeStep(t.Context(), &task, &n, &r)
	if n.DeviceID != "there" {
		t.Fatalf("the chosen laptop became %s", n.DeviceID)
	}
}
