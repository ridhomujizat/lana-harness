package orchestration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAttemptMeterStreams(t *testing.T) {
	s := &Service{}
	m := s.beginMeter("a", 0)
	r := eventReader{meter: m}
	for _, line := range []string{
		`{"type":"event","event":{"type":"tool_queued","toolName":"read_file","input":{"path":"sensitive"}}}`,
		`{"type":"event","event":{"type":"tool_completed","result":"sensitive"}}`,
		`{"event":"step_update","step_update":{"state":"ACTIVE","step_type":"tool","tool_info":{"name":"run_command","parameters":{"CommandLine":"sensitive"}}}}`,
		`{"event":"step_update","step_update":{"state":"DONE","step_type":"tool","tool_info":{"output":"sensitive"}}}`,
		`{"type":"assistant","message":{"usage":{"input_tokens":21,"cache_read_input_tokens":9},"content":[]}}`,
	} {
		r.line([]byte(line))
	}
	task := Task{Attempts: []Attempt{{ID: "a", State: "running"}}}
	s.showProgress(&task)
	d := task.Attempts[0].Metrics
	if d == nil || d.Turns != 2 || d.Reads != 1 || d.UniqueReads != 1 || d.Commands != 1 || d.Context != 30 {
		t.Fatalf("%+v", d)
	}
	b, err := json.Marshal(d)
	if err != nil || strings.Contains(string(b), "sensitive") {
		t.Fatal("unsafe metrics")
	}
}

func TestAttemptMeterRepeatedRounds(t *testing.T) {
	for _, lead := range []bool{true, false} {
		s := &Service{}
		m := s.beginMeter("id", 2)
		m.interrupt, m.lead = true, lead
		head := "a"
		m.fingerprint = func() string { return head }
		stopped := false
		now := time.Now()
		m.start(now, func(string) { stopped = true })
		round := func(tool, output string) {
			m.tool(now, tool, map[string]any{"path": "a"})
			now = now.Add(time.Second)
			m.result(now, output)
		}
		for range 12 {
			round("command_status", "waiting")
		}
		if snap := m.snapshot(now); snap.WaitRounds != 12 || snap.WaitMS != 12000 || snap.LastProgress != nil {
			t.Fatal(snap)
		}
		for range 3 {
			round("Read", "same")
		}
		if stopped || m.snapshot(now).Warning == "" {
			t.Fatal("expected warning only")
		}
		head = "b"
		for range 2 {
			round("Read", "same")
		}
		if stopped || m.snapshot(now).Stalled != 0 {
			t.Fatal("file changes must reset")
		}
		round("Read", "changed")
		limit := 6
		if lead {
			limit = 4
		}
		for range limit - 1 {
			round("Read", "changed")
		}
		if stopped {
			t.Fatal("early stop")
		}
		round("Read", "changed")
		if !stopped {
			t.Fatal("missing intervention")
		}
	}
}

func TestAttemptMeterOverlappingTools(t *testing.T) {
	m := (&Service{}).beginMeter("a", 1)
	now := time.Now()
	m.start(now, nil)
	m.tool(now.Add(time.Second), "Read", nil)
	m.tool(now.Add(2*time.Second), "Read", nil)
	m.result(now.Add(3*time.Second), "")
	d := m.snapshot(now.Add(time.Hour))
	if d.Turns != 1 || d.ToolMS != 3599000 || d.ModelMS != 1000 || d.Stalled != 0 {
		t.Fatal(d)
	}
	m.result(now.Add(time.Hour), "")
	m.finish(now.Add(time.Hour))
	if m.snapshot(now.Add(2*time.Hour)).ToolMS != d.ToolMS {
		t.Fatal("clock still running")
	}
}

func TestVerificationReuseAndInvalidation(t *testing.T) {
	s := NewService(ServiceOptions{DisableAutoExec: true})
	defer s.Close()
	dir := initTempGitRepo(t)
	m := s.beginMeter("a", 0)
	task := Task{}
	run := func(cmd, key string) CheckExecutionResult {
		r := s.verify(t.Context(), &task, "a", dir, cmd, key)
		status := "failed"
		if r.Passed {
			status = "passed"
		}
		task.Checks = append(task.Checks, CheckRecord{Reviewer: "runtime", Kind: "automated_check", Status: status, Observed: r.Output, Details: r.details()})
		return r
	}
	const cmd = "cat README.md"
	if run(cmd, "v1").reused || !run(cmd, "v1").reused || run(cmd, "v2").reused || run(cmd, "").reused || run("false", "v1").Passed || run("false", "v1").reused {
		t.Fatal(task.Checks)
	}
	t.Setenv("LANA_TEST_RUNTIME", "changed")
	if run(cmd, "v1").reused {
		t.Fatal("environment")
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if r := run(cmd, "v1"); r.reused || r.Output != "changed" {
		t.Fatal(r)
	}
	if d := m.snapshot(time.Now()); d.Checks != 8 || d.Reused != 1 {
		t.Fatal(d)
	}
}

func TestDiagnosticRepairOwner(t *testing.T) {
	task := Task{Plan: Plan{Nodes: []PlanNode{
		{ID: "one", Kind: "work", State: NodePassed, ScopePaths: []string{"api"}},
		{ID: "two", Kind: "work", State: NodePassed, ScopePaths: []string{"ui"}},
	}}}
	review := &PlanNode{DependsOn: []string{"one", "two"}}
	for msg, id := range map[string]string{"failed ./api/foo.go:12:3": "one", "api/foo.go:12 ui/bar.ts:1": "", "api/../ui/bar.ts:2": "", "no file": ""} {
		if got := task.diagnosticOwner(review, []string{msg}); got != id {
			t.Fatalf("%q got %q", msg, got)
		}
	}
}

func TestAttemptMeterFreshCheckpoint(t *testing.T) {
	g, _ := claudeRun(t, noteArgs+`
if [ -e saved.txt ]; then
  case "$*" in *--resume*) exit 3;; esac
  done_ok
fi
echo saved >saved.txt
i=0; while [ "$i" -lt 40 ]; do
  i=$((i+1))
  echo '{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Read","input":{"file_path":"saved.txt"}}]}}'
  echo '{"type":"user","message":{"content":[{"type":"tool_result","content":"saved"}]}}'
  sleep 0.03
done`)
	who := QuestionsOwner
	if _, err := g.PatchSettings(t.Context(), g.scope, "owner", SettingsPatch{Questions: &who, Limits: &ResourceLimits{ProgressWindow: 2}}); err != nil {
		t.Fatal(err)
	}
	g.start(t, []PlanNode{claudeStep("loop"), workStep("other", "loop")})
	got := g.wait(t, settled)
	tries := attemptsOf(got, "loop")
	if len(tries) != 2 || tries[0].ErrorCode != CodeNoProgress || tries[0].Checkpoint == "" || tries[0].Metrics == nil || tries[0].Metrics.Stalled != 6 || nodeState(got, "loop") != NodePassed {
		for _, a := range tries {
			t.Logf("attempt %s %s %+v %s", a.NodeID, a.State, a.Metrics, a.Error)
		}
		t.Fatalf("state=%s", got.State)
	}
}

func TestAttemptMeterAfterWorkGate(t *testing.T) {
	g := newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
		value := "broken"
		if try == 2 {
			value = "fixed"
		}
		write(t, filepath.Join(r.WorktreePath, "result.txt"), value)
		return ExecutionStatus{State: "completed", Summary: "All tests passed."}, nil
	})
	step := workStep("edit")
	step.ExpectedOutputs = []string{"result.txt"}
	step.Checks = []StageGate{{Kind: "automated_check", Required: true, Name: "regression", Command: "grep -qx fixed result.txt"}}
	g.start(t, []PlanNode{step})
	got := g.wait(t, over)
	tries := attemptsOf(got, "edit")
	if got.State != TaskDone || len(tries) != 2 || !strings.Contains(tries[0].Error, "regression") {
		t.Fatalf("task %s attempts=%d reason=%s", got.State, len(tries), got.Reason)
	}
	for _, a := range tries {
		if a.Metrics == nil || a.Metrics.Checks != 1 || a.Metrics.Reused != 0 {
			t.Fatalf("%+v", a.Metrics)
		}
	}
}

func TestVerificationDoneWhenAndReviewGate(t *testing.T) {
	s := NewService(ServiceOptions{DisableAutoExec: true})
	defer s.Close()
	dir := initTempGitRepo(t)
	ctx := t.Context()
	ref := s.workspace.HeadSHA(ctx, dir)
	item := goalItem("a")
	item.Check = DoneWhenCheck{Kind: "command", Command: "test -s README.md", CacheKey: "local-v1"}
	task := Task{ID: "a", DoneWhen: []DoneWhenItem{item}}
	node := PlanNode{ID: "review", Checks: []StageGate{{ID: "gate", Kind: "automated_check", Required: true, Command: item.Check.Command, CacheKey: item.Check.CacheKey}}}
	a := Attempt{ID: "review-1"}
	s.beginMeter(a.ID, 0)
	if !s.checkItems(ctx, &task, node, a, dir, ref) || !s.reviewGates(ctx, &task, node, a, dir, ref) {
		t.Fatal(task.Checks)
	}
	s.observeAttempt(&a)
	if a.Metrics.Checks != 2 || a.Metrics.Reused != 1 || task.Checks[1].Details["reused"] != true {
		t.Fatal(task.Checks)
	}
}
