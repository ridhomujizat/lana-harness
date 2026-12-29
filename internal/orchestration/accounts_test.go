package orchestration

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

func accountsOf(executor string, list ...CatalogAccount) map[string][]CatalogAccount {
	for i := range list {
		list[i].Executor, list[i].InPool, list[i].SignedIn, list[i].Compatible = executor, true, true, true
	}
	return map[string][]CatalogAccount{executor: list}
}

// quotaRun is a project whose only stage works with the given choices. fail
// says for an account label whether its quota is gone.
func quotaRun(t *testing.T, accounts map[string][]CatalogAccount, choices []StageChoice, work func(r ExecutionRequest) ExecutionStatus) (*Service, Scope) {
	t.Helper()
	reg := NewAdapterRegistry()
	for _, id := range []string{"plan", "other"} {
		reg.Register(newFakeAdapter(id, fullCaps(true), func(_ context.Context, r ExecutionRequest) (ExecutionStatus, error) { return work(r), nil }))
	}
	s := NewService(ServiceOptions{
		Adapters: reg, EvidenceHome: t.TempDir(), LocalDeviceID: "here",
		Catalog:   &testCatalog{deviceID: "here", accounts: accounts, agents: []NativeAgentInfo{{Name: "metered", Paid: true}}},
		Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPUs: 4, AvailRAMMB: 4096}}),
	})
	t.Cleanup(s.Close)
	scope := taskActionScope(t, s)
	board, err := s.EnsureDefaultBoard(t.Context(), scope.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	for i := range board.Stages {
		board.Stages[i].Gates = nil
		if board.Stages[i].Kind == StageInProgress {
			board.Stages[i].RolePolicies = map[string]*RolePolicy{RoleWorker: {StageID: board.Stages[i].ID, Role: RoleWorker, Mode: StagePolicyLeadChooses, Choices: choices}}
		}
	}
	if err := s.store.SaveBoard(t.Context(), board, BoardVersion{BoardID: board.ID, ProjectID: scope.ProjectID, Version: board.Version, Stages: board.Stages}, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.wg.Wait)
	return s, scope
}

func startOne(t *testing.T, s *Service, scope Scope, n PlanNode) {
	t.Helper()
	n.ID, n.Title, n.Kind, n.StageID, n.State, n.DependsOn = "a", "a", "work", StageInProgress, NodePending, []string{}
	board, _ := s.EnsureDefaultBoard(t.Context(), scope.ProjectID)
	saveReviewB(t, s, Task{ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, BoardID: board.ID, State: TaskQueued, StageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "plan", Plan: Plan{Revision: 1, Nodes: []PlanNode{n}}})
	s.DispatchReadyNodes(t.Context(), scope, "task")
}

func noQuotaLeft(tool, when string) ExecutionStatus {
	return ExecutionStatus{State: "failed", Error: tool + " exited with error: usage limit reached" + when}
}

func TestAutoAccountGoesOnWithTheNextPlan(t *testing.T) {
	s, scope := quotaRun(t, accountsOf("plan", CatalogAccount{Ref: "ref1", Label: "first", Priority: 1}, CatalogAccount{Ref: "ref2", Label: "second", Priority: 2}, CatalogAccount{Ref: "ref3", Label: "metered", Priority: 0, Paid: false}),
		[]StageChoice{{ID: "plan", ProfileID: "plan"}}, func(r ExecutionRequest) ExecutionStatus {
			if r.AccountLabel != "second" {
				return noQuotaLeft("plan", ", resets in 3h")
			}
			return ExecutionStatus{State: "completed", Summary: "done"}
		})
	startOne(t, s, scope, PlanNode{})
	task := waitForTaskState(t, s, scope, "task", func(v Task) bool { return v.State == TaskDone || v.State == TaskNeedsInput })
	var used []string
	for _, a := range task.Attempts {
		used = append(used, a.AccountLabel)
	}
	if task.State != TaskDone || strings.Join(used, " ") != "metered first second" {
		t.Fatalf("state %s accounts %v: %s", task.State, used, task.Reason)
	}
	if auto := strings.Join(task.Attempts[2].Auto, " "); !strings.Contains(auto, "account") || !strings.Contains(auto, "model") {
		t.Fatalf("auto %q", auto)
	}
	// The next task knows which plans rest.
	list, _ := s.ListChoices(t.Context(), scope, "", "")
	item, _ := canonicalProfileMatch(list, "plan")
	if best, _, _ := autoAccount(item); best.Label != "second" {
		t.Fatalf("the next step gets %q", best.Label)
	}
}

// Every plan is empty. A paid account, a paid agent and the next choice of the
// stage are all there, and none of them starts by itself.
func TestPaidCreditNeverTakesOverByItself(t *testing.T) {
	var mu sync.Mutex
	var used []string
	accounts := accountsOf("plan", CatalogAccount{Ref: "ref1", Label: "subscription", Priority: 1}, CatalogAccount{Ref: "ref2", Label: "api key", Priority: 2, Paid: true})
	accounts["other"] = accountsOf("other", CatalogAccount{Ref: "ref3", Label: "other api key", Paid: true})["other"]
	s, scope := quotaRun(t, accounts, []StageChoice{{ID: "plan", ProfileID: "plan"}, {ID: "other", ProfileID: "other"}, {ID: "metered", ProfileID: "lana-metered"}}, func(r ExecutionRequest) ExecutionStatus {
		mu.Lock()
		defer mu.Unlock()
		used = append(used, r.AccountLabel)
		return noQuotaLeft("plan", ", resets in 3h")
	})
	startOne(t, s, scope, PlanNode{})
	task := waitForTaskState(t, s, scope, "task", func(v Task) bool { return v.State == TaskNeedsInput })
	d := pendingOf(task, quotaDecision)
	if d == nil || d.ResumeAt == nil || len(task.Attempts) != 1 || task.Attempts[0].AccountLabel != "subscription" {
		t.Fatalf("attempts %+v decisions %+v", task.Attempts, task.Decisions)
	}

	// A new step waits for the plan. It does not ask and does not pay.
	n := PlanNode{ID: "b", Title: "b", Kind: "work", StageID: StageInProgress, State: NodePending, DependsOn: []string{}}
	saveReviewB(t, s, Task{ID: "next", Title: "next", Scope: scope, ProjectID: scope.ProjectID, State: TaskQueued, StageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "plan", Plan: Plan{Revision: 1, Nodes: []PlanNode{n}}})
	s.DispatchReadyNodes(t.Context(), scope, "next")
	next, _ := s.GetTask(t.Context(), scope, "next")
	if b := next.Plan.Nodes[0]; b.State != NodeQueued || !strings.Contains(b.Reason, "can go on at") || len(next.Attempts) != 0 || len(next.Decisions) != 0 {
		t.Fatalf("node %+v decisions %+v", b, next.Decisions)
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(used, ",") != "subscription" {
		t.Fatalf("used %v", used)
	}
}

func TestWaitingStepStartsWhenTheQuotaIsBack(t *testing.T) {
	reset := time.Now().Add(time.Hour)
	accounts := accountsOf("plan", CatalogAccount{Ref: "ref1", Label: "subscription", CoolingUntil: reset})
	s, scope := quotaRun(t, accounts, []StageChoice{{ID: "plan", ProfileID: "plan"}}, func(ExecutionRequest) ExecutionStatus {
		return ExecutionStatus{State: "completed", Summary: "done"}
	})
	startOne(t, s, scope, PlanNode{})
	task, _ := s.GetTask(t.Context(), scope, "task")
	if task.Plan.Nodes[0].State != NodeQueued || len(task.Attempts) != 0 {
		t.Fatalf("node %+v", task.Plan.Nodes[0])
	}
	s.now = func() time.Time { return reset.Add(time.Minute) }
	s.PumpQueuedTasks(t.Context())
	waitForTaskState(t, s, scope, "task", func(v Task) bool { return v.State == TaskDone })
}

func TestPinnedAccountIsNeverReplaced(t *testing.T) {
	s, scope := quotaRun(t, accountsOf("plan", CatalogAccount{Ref: "ref1", Label: "first"}, CatalogAccount{Ref: "ref2", Label: "second"}),
		[]StageChoice{{ID: "plan", ProfileID: "plan"}}, func(r ExecutionRequest) ExecutionStatus { return noQuotaLeft("plan", "") })
	startOne(t, s, scope, PlanNode{ProfileID: "plan", ChoiceID: "plan", Assignee: "plan", Pinned: true, AccountLabel: "first", AccountRef: "ref1"})
	task := waitForTaskState(t, s, scope, "task", func(v Task) bool { return v.State == TaskNeedsInput })
	if len(task.Attempts) != 1 || task.Attempts[0].AccountLabel != "first" || pendingOf(task, quotaDecision) == nil {
		t.Fatalf("attempts %+v decisions %+v", task.Attempts, task.Decisions)
	}
}

func TestAutoAccountSpreadsEqualAccounts(t *testing.T) {
	item := ChoiceCatalogItem{Name: "X", Accounts: []ChoiceAccountInfo{
		{Ref: "a", Label: "a", InPool: true, Available: true, Active: 2}, {Ref: "b", Label: "b", InPool: true, Available: true, Active: 1}, {Ref: "c", Label: "c", Available: true},
	}}
	if best, _, _ := autoAccount(item); best.Ref != "b" {
		t.Fatalf("got %s", best.Ref)
	}
}

// Auto never takes a paid account: not when the plan is busy, not when it is
// empty, and not when the paid account comes first or is the only one.
func TestAutoNeverPicksAPaidAccount(t *testing.T) {
	back := time.Now().Add(time.Hour)
	plan := ChoiceAccountInfo{Ref: "work", Label: "plan", InPool: true, Available: true, Priority: 100}
	key := ChoiceAccountInfo{Ref: "api", Label: "api key", InPool: true, Available: true, Paid: true, Priority: 100}
	busy, empty, first := plan, plan, key
	busy.Active = 3
	empty.Available, empty.ResetAt = false, &back
	first.Priority = 1
	for name, c := range map[string]struct {
		list []ChoiceAccountInfo
		want string
	}{
		"same priority":  {[]ChoiceAccountInfo{plan, key}, "work"},
		"busy plan":      {[]ChoiceAccountInfo{busy, key}, "work"},
		"empty plan":     {[]ChoiceAccountInfo{empty, key}, ""},
		"paid one first": {[]ChoiceAccountInfo{plan, first}, "work"},
		"only paid":      {[]ChoiceAccountInfo{key}, ""},
	} {
		best, why, at := autoAccount(ChoiceCatalogItem{Name: "Claude", Accounts: c.list})
		if best.Ref != c.want || c.want == "" && !strings.Contains(why, "paid account api key") || name == "empty plan" && at == nil {
			t.Errorf("%s: %q %s", name, best.Ref, why)
		}
	}
}

// The worker fails twice, and the only other tool costs money.
func TestRecoveryDoesNotMoveToAPaidAccount(t *testing.T) {
	accounts := accountsOf("plan", CatalogAccount{Ref: "p", Label: "subscription"})
	accounts["other"] = accountsOf("other", CatalogAccount{Ref: "k", Label: "api key", Paid: true})["other"]
	s, scope := quotaRun(t, accounts, []StageChoice{{ID: "plan", ProfileID: "plan"}, {ID: "other", ProfileID: "other"}}, func(ExecutionRequest) ExecutionStatus {
		return ExecutionStatus{State: "failed", Error: "the build is broken"}
	})
	startOne(t, s, scope, PlanNode{RetryLimit: 3})
	task := waitForTaskState(t, s, scope, "task", func(v Task) bool { return v.State == TaskNeedsInput || v.State == TaskFailed })
	for _, a := range task.Attempts {
		if a.Executor != "plan" {
			t.Fatalf("it went on with %s, %s", a.Executor, a.AccountLabel)
		}
	}
}

// The worker that takes over runs with the account that the owner set for it.
func TestRecoveryKeepsTheAccountOfTheStage(t *testing.T) {
	accounts := accountsOf("plan", CatalogAccount{Ref: "p", Label: "subscription"})
	accounts["other"] = accountsOf("other", CatalogAccount{Ref: "one", Label: "one"}, CatalogAccount{Ref: "two", Label: "two"})["other"]
	pinned := StageChoice{ID: "other", ProfileID: "other", ModelID: "big", Account: &AccountBinding{Mode: AccountModePinned, Ref: "two", Label: "two"}}
	s, scope := quotaRun(t, accounts, []StageChoice{{ID: "plan", ProfileID: "plan"}, pinned}, func(r ExecutionRequest) ExecutionStatus {
		if r.ModelID == "big" {
			return ExecutionStatus{State: "completed", Summary: "done"}
		}
		return ExecutionStatus{State: "failed", Error: "the build is broken"}
	})
	startOne(t, s, scope, PlanNode{RetryLimit: 3})
	task := waitForTaskState(t, s, scope, "task", func(v Task) bool { return v.State == TaskDone || v.State == TaskNeedsInput || v.State == TaskFailed })
	if last := task.Attempts[len(task.Attempts)-1]; task.State != TaskDone || last.Executor != "other" || last.AccountLabel != "two" {
		t.Fatalf("%s %s: %+v", task.State, task.Reason, last)
	}
}

// A paid account that the owner set for the stage works, but it does not take
// over from a plan of the same stage that is empty.
func TestChosenPaidAccount(t *testing.T) {
	accounts := accountsOf("plan", CatalogAccount{Ref: "p", Label: "subscription", CoolingUntil: time.Now().Add(time.Hour)}, CatalogAccount{Ref: "k", Label: "api key", Paid: true})
	paid := StageChoice{ID: "paid", ProfileID: "plan", Account: &AccountBinding{Mode: AccountModePinned, Ref: "k"}}
	done := func(ExecutionRequest) ExecutionStatus { return ExecutionStatus{State: "completed", Summary: "done"} }
	s, scope := quotaRun(t, accounts, []StageChoice{paid}, done)
	startOne(t, s, scope, PlanNode{})
	task := waitForTaskState(t, s, scope, "task", func(v Task) bool { return v.State == TaskDone || v.State == TaskNeedsInput })
	if task.State != TaskDone || task.Attempts[0].AccountLabel != "api key" || !task.Attempts[0].Paid {
		t.Fatalf("state %s %s attempts %+v", task.State, task.Reason, task.Attempts)
	}
	s, scope = quotaRun(t, accounts, []StageChoice{{ID: "plan", ProfileID: "plan"}, paid}, done)
	startOne(t, s, scope, PlanNode{})
	if task, _ = s.GetTask(t.Context(), scope, "task"); task.Plan.Nodes[0].State != NodeQueued || len(task.Attempts) != 0 {
		t.Fatalf("node %+v attempts %+v", task.Plan.Nodes[0], task.Attempts)
	}
}

func TestUsageOfAllTasksByAccount(t *testing.T) {
	s, scope := quotaRun(t, accountsOf("plan", CatalogAccount{Ref: "ref1", Label: "first"}), []StageChoice{{ID: "plan", ProfileID: "plan"}}, func(ExecutionRequest) ExecutionStatus { return ExecutionStatus{State: "completed"} })
	for _, id := range []string{"one", "two"} {
		saveReviewB(t, s, Task{ID: id, Scope: scope, ProjectID: scope.ProjectID, State: TaskRunning, Revision: 1, Attempts: []Attempt{
			{ID: id, NodeID: "n", Executor: "plan", AccountLabel: "first", State: "running", Usage: UsageMetrics{InputTokens: 10, OutputTokens: 5}},
		}})
	}
	list, _ := s.ListChoices(t.Context(), scope, "", "")
	item, _ := canonicalProfileMatch(list, "plan")
	if a := item.Accounts[0]; a.Active != 2 || a.Tokens != 30 {
		t.Fatalf("account %+v", a)
	}
}

func TestTokenLimitOfAProjectOnlyGoesDown(t *testing.T) {
	s := newTaskActionService(t, NewAdapterRegistry(), false)
	scope := taskActionScope(t, s)
	patch := func(scope Scope, tokens int64) (ScopeSettings, error) {
		cur, err := s.GetSettings(t.Context(), scope)
		if err != nil {
			t.Fatal(err)
		}
		lim := cur.Limits
		lim.MaxTokens = tokens
		return s.PatchSettings(t.Context(), scope, "owner", SettingsPatch{Limits: &lim})
	}
	if _, err := patch(scope, 1000); err == nil {
		t.Fatal("a new token limit was accepted")
	}
	// An older version stored one. It stays visible and works until it is removed.
	old, err := patch(scope, 0)
	if err != nil {
		t.Fatal(err)
	}
	old.Limits.MaxTokens, old.Limits.HardBudget = 5000, true
	old.Revision++
	if err := s.store.SaveSettings(t.Context(), old, old.Revision-1, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetSettings(t.Context(), scope); got.Limits.MaxTokens != 5000 {
		t.Fatalf("limit %d", got.Limits.MaxTokens)
	}
	if over, _ := CheckBudget(Task{Attempts: []Attempt{{Usage: UsageMetrics{InputTokens: 6000}}}}, old.Limits); !over {
		t.Fatal("the old limit does not work any more")
	}
	if _, err := patch(scope, 6000); err == nil {
		t.Fatal("the old limit was raised")
	}
	if got, err := patch(scope, 5000); err != nil || got.Limits.MaxTokens != 5000 {
		t.Fatalf("saving other limits lost it: %d %v", got.Limits.MaxTokens, err)
	}
	// Only the owner removes it, and only with a value that says so.
	wire := func(actor, limits string) (ScopeSettings, error) {
		var p SettingsPatch
		if err := json.Unmarshal([]byte(`{"limits":`+limits+`}`), &p); err != nil {
			t.Fatal(err)
		}
		return s.PatchSettings(t.Context(), scope, actor, p)
	}
	if got, err := wire("owner", `{"max_scope_concurrent":3}`); err != nil || got.Limits.MaxTokens != 5000 || got.Limits.MaxScopeConcurrent != 3 {
		t.Fatalf("a patch without the token limit left %+v %v", got.Limits, err)
	}
	if _, err := wire("lana", `{"max_tokens":0}`); err == nil {
		t.Fatal("an agent removed the limit")
	}
	if got, err := wire("owner", `{"max_tokens":null}`); err != nil || got.Limits.MaxTokens != 0 {
		t.Fatalf("limit %d err %v", got.Limits.MaxTokens, err)
	}
	if _, err := patch(scope, 5000); err == nil {
		t.Fatal("a removed limit came back")
	}
	if got, err := patch(Scope{Kind: ScopeWorkbench, SpaceID: "space"}, 1000); err != nil || got.Limits.MaxTokens != 1000 {
		t.Fatalf("workbench limit %d err %v", got.Limits.MaxTokens, err)
	}
}

func TestRuntimeLimitDefaultAndPatchKeepsIt(t *testing.T) {
	if got := DefaultResourceLimits(4).MaxRuntimeSeconds; got != DefaultMaxRuntimeSeconds {
		t.Fatalf("default runtime limit %d", got)
	}
	if DefaultMaxRuntimeSeconds != 10800 {
		t.Fatalf("default runtime constant %d", DefaultMaxRuntimeSeconds)
	}
	s := newTaskActionService(t, NewAdapterRegistry(), false)
	scope := taskActionScope(t, s)
	if got, err := s.GetSettings(t.Context(), scope); err != nil || got.Limits.MaxRuntimeSeconds != 10800 {
		t.Fatalf("fresh runtime limit %d err %v", got.Limits.MaxRuntimeSeconds, err)
	}
	patch := func(limits string) (ScopeSettings, error) {
		var p SettingsPatch
		if err := json.Unmarshal([]byte(`{"limits":`+limits+`}`), &p); err != nil {
			t.Fatal(err)
		}
		return s.PatchSettings(t.Context(), scope, "owner", p)
	}
	if got, err := patch(`{"max_scope_concurrent":3}`); err != nil || got.Limits.MaxRuntimeSeconds != 10800 {
		t.Fatalf("patch without the runtime limit gave %d err %v", got.Limits.MaxRuntimeSeconds, err)
	}
	if _, err := patch(`{"max_runtime_seconds":-1}`); err == nil {
		t.Fatal("a negative runtime limit was accepted")
	}
}

func TestRuntimeLimitZeroAndNullSurviveAReload(t *testing.T) {
	s := newTaskActionService(t, NewAdapterRegistry(), false)
	scope := taskActionScope(t, s)
	patch := func(limits string) (ScopeSettings, error) {
		var p SettingsPatch
		if err := json.Unmarshal([]byte(`{"limits":`+limits+`}`), &p); err != nil {
			t.Fatal(err)
		}
		return s.PatchSettings(t.Context(), scope, "owner", p)
	}
	if got, err := patch(`{"max_runtime_seconds":0}`); err != nil || got.Limits.MaxRuntimeSeconds != 0 {
		t.Fatalf("explicit 0 gave %d err %v", got.Limits.MaxRuntimeSeconds, err)
	}
	if got, err := s.GetSettings(t.Context(), scope); err != nil || got.Limits.MaxRuntimeSeconds != 0 {
		t.Fatalf("stored 0 gave %d err %v", got.Limits.MaxRuntimeSeconds, err)
	}
	if got, err := patch(`{"max_scope_concurrent":4}`); err != nil || got.Limits.MaxRuntimeSeconds != 0 {
		t.Fatalf("a later patch brought the limit back: %d err %v", got.Limits.MaxRuntimeSeconds, err)
	}
	if got, err := patch(`{"max_runtime_seconds":5400}`); err != nil || got.Limits.MaxRuntimeSeconds != 5400 {
		t.Fatalf("explicit 5400 gave %d err %v", got.Limits.MaxRuntimeSeconds, err)
	}
	if got, err := patch(`{"max_runtime_seconds":null}`); err != nil || got.Limits.MaxRuntimeSeconds != 0 {
		t.Fatalf("explicit null gave %d err %v", got.Limits.MaxRuntimeSeconds, err)
	}
	if got, err := s.GetSettings(t.Context(), scope); err != nil || got.Limits.MaxRuntimeSeconds != 0 {
		t.Fatalf("stored null gave %d err %v", got.Limits.MaxRuntimeSeconds, err)
	}
}

type fixedSettingsStore struct {
	Store
	key string
	doc ScopeSettings
}

func (f *fixedSettingsStore) GetSettings(ctx context.Context, scopeKey string) (ScopeSettings, bool, error) {
	if scopeKey == f.key {
		return f.doc, true, nil
	}
	return f.Store.GetSettings(ctx, scopeKey)
}

func TestRuntimeLimitOfAnOlderDocumentGivesTheDefault(t *testing.T) {
	s := newTaskActionService(t, NewAdapterRegistry(), false)
	scope := taskActionScope(t, s)
	var legacy ScopeSettings
	if err := json.Unmarshal([]byte(`{"scope_key":"`+scope.Key()+`","revision":1,"limits":{"max_scope_concurrent":2}}`), &legacy); err != nil {
		t.Fatal(err)
	}
	s.store = &fixedSettingsStore{Store: s.store, key: scope.Key(), doc: legacy}
	if got, err := s.GetSettings(t.Context(), scope); err != nil || got.Limits.MaxRuntimeSeconds != 10800 {
		t.Fatalf("old document gave %d err %v", got.Limits.MaxRuntimeSeconds, err)
	}
	var zero ScopeSettings
	if err := json.Unmarshal([]byte(`{"scope_key":"`+scope.Key()+`","revision":1,"limits":{"max_runtime_seconds":0}}`), &zero); err != nil {
		t.Fatal(err)
	}
	s.store = &fixedSettingsStore{Store: s.store, key: scope.Key(), doc: zero}
	if got, err := s.GetSettings(t.Context(), scope); err != nil || got.Limits.MaxRuntimeSeconds != 0 {
		t.Fatalf("stored 0 gave %d err %v", got.Limits.MaxRuntimeSeconds, err)
	}
}

func TestUsageKeepsUnknownApart(t *testing.T) {
	cost := 0.5
	task := Task{Scope: Scope{Kind: ScopeProject, ProjectID: "p"}, Attempts: []Attempt{
		{NodeID: "a", ProfileID: "x", State: "failed", Usage: UsageMetrics{InputTokens: 10, OutputTokens: 1, CostUSD: &cost}},
		{NodeID: "a", ProfileID: "x", State: "completed", Usage: UsageMetrics{Unknown: true}},
		{NodeID: "b", ProfileID: "y", State: "completed", Usage: UsageMetrics{InputTokens: 5, CostUSD: &cost}},
		{NodeID: "b", ProfileID: "y", State: "running"},
	}}
	task.trackUsage()
	u := task.Usage
	if u.Attempts != 3 || u.Unknown != 1 || u.InputTokens != 15 || *u.CostUSD != 1 || u.Steps["a"].Unknown != 1 || u.Agents["y"].InputTokens != 5 || u.Agents["y"].Attempts != 1 {
		t.Fatalf("usage %+v", u)
	}
	if cost != 0.5 {
		t.Fatal("the attempt changed")
	}
}

// A linked laptop has its own accounts. Its empty plan does not send the step
// back there again and again.
func TestQuotaOfALinkedLaptopAsks(t *testing.T) {
	s, scope := quotaRun(t, accountsOf("plan", CatalogAccount{Ref: "ref1", Label: "first"}), []StageChoice{{ID: "plan", ProfileID: "plan"}}, func(ExecutionRequest) ExecutionStatus { return ExecutionStatus{State: "completed"} })
	stages, _, err := s.resolveStagesForScope(t.Context(), scope, "")
	if err != nil {
		t.Fatal(err)
	}
	n := PlanNode{ID: "a", Kind: "work", StageID: StageInProgress, ProfileID: "plan", ChoiceID: "plan", AccountAuto: true, DeviceAuto: true}
	a := Attempt{ID: "att", NodeID: "a", ProfileID: "plan", Executor: "plan", DeviceID: "there"}
	task := Task{ID: "t", Scope: scope, Plan: Plan{Nodes: []PlanNode{n}}, Attempts: []Attempt{a}}
	var ev []Event
	if s.quotaAlternative(t.Context(), &task, &task.Plan.Nodes[0], &task.Attempts[0], time.Now().Add(time.Hour), stages, &ev, time.Now()) {
		t.Fatalf("it goes on with %+v", task.Plan.Nodes[0])
	}
	if !s.restingUntil(a.quotaKey()).IsZero() {
		t.Fatal("the account of this laptop rests")
	}
}
