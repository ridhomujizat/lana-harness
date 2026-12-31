package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/agentcontrol"
)

type fakeWorkbenchAgentService struct {
	enabled bool
	calls   int
}

func (f *fakeWorkbenchAgentService) off() error {
	f.calls++
	if !f.enabled {
		return agentcontrol.Refuse(agentcontrol.CodeWorkbenchOff, "the Workbench feature is off")
	}
	return nil
}

func (f *fakeWorkbenchAgentService) List(context.Context, agentcontrol.Caller) (agentcontrol.ListResult, error) {
	if err := f.off(); err != nil {
		return agentcontrol.ListResult{}, err
	}
	return agentcontrol.ListResult{Core: "running", MaxAgents: 3, CanControl: true, Items: []agentcontrol.Item{}}, nil
}

func (f *fakeWorkbenchAgentService) Read(context.Context, agentcontrol.Caller, string, int) (agentcontrol.Detail, error) {
	if err := f.off(); err != nil {
		return agentcontrol.Detail{}, err
	}
	return agentcontrol.Detail{}, nil
}

func (f *fakeWorkbenchAgentService) Start(context.Context, agentcontrol.Caller, agentcontrol.StartInput) (agentcontrol.Result, error) {
	if err := f.off(); err != nil {
		return agentcontrol.Result{}, err
	}
	return agentcontrol.Result{}, nil
}

func (f *fakeWorkbenchAgentService) Send(context.Context, agentcontrol.Caller, string, agentcontrol.SendInput) (agentcontrol.Result, error) {
	if err := f.off(); err != nil {
		return agentcontrol.Result{}, err
	}
	return agentcontrol.Result{}, nil
}

func (f *fakeWorkbenchAgentService) Answer(context.Context, agentcontrol.Caller, string, agentcontrol.AnswerInput) (agentcontrol.Result, error) {
	if err := f.off(); err != nil {
		return agentcontrol.Result{}, err
	}
	return agentcontrol.Result{}, nil
}

func (f *fakeWorkbenchAgentService) Stop(context.Context, agentcontrol.Caller, string) (agentcontrol.Result, error) {
	if err := f.off(); err != nil {
		return agentcontrol.Result{}, err
	}
	return agentcontrol.Result{}, nil
}

// TestDirectCallRefusedWhenOff covers AC-WBA-003: a Lana agent whose Workbench
// tab is off gets workbench_off from every action, and a non-owner chat cannot
// use the tool even when it is on.
func TestDirectCallRefusedWhenOff(t *testing.T) {
	svc := &fakeWorkbenchAgentService{enabled: false}
	tool := NewWorkbenchAgent(svc)
	tc := core.ToolCtx{SessionID: "ses_1", TurnID: "t1", AgentName: "coder"}
	cases := []string{
		`{"action":"list"}`,
		`{"action":"start","agent":"claude-code","name":"Task","folder":"/tmp","assignment":"do it"}`,
		`{"action":"read","id":"ca_1"}`,
		`{"action":"send","id":"ca_1","text":"go"}`,
		`{"action":"answer","id":"ca_1","ask_id":"ask_1","option":"1"}`,
		`{"action":"stop","id":"ca_1"}`,
	}
	for _, input := range cases {
		out, err := tool.Call(context.Background(), tc, json.RawMessage(input))
		if err != nil {
			t.Fatalf("%s: err=%v", input, err)
		}
		if out.Status != core.ToolStatusError || !strings.Contains(out.Output, agentcontrol.CodeWorkbenchOff) {
			t.Fatalf("%s: out=%+v, want workbench_off", input, out)
		}
	}
	if svc.calls != len(cases) {
		t.Fatalf("service calls = %d, want %d", svc.calls, len(cases))
	}

	// With the feature on the list passes; a child or gated chat is refused
	// before the service is called.
	on := &fakeWorkbenchAgentService{enabled: true}
	gated := NewWorkbenchAgent(on, func(context.Context, core.ToolCtx) bool { return false })
	child := core.ToolCtx{SessionID: "ses_1", AgentName: "coder", Depth: 1}
	out, err := gated.Call(context.Background(), child, json.RawMessage(`{"action":"list"}`))
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != core.ToolStatusError || !strings.Contains(out.Output, agentcontrol.CodeWorkbenchOff) {
		t.Fatalf("depth>0 out=%+v, want workbench_off", out)
	}
	if on.calls != 0 {
		t.Fatalf("gated tool reached the service %d times", on.calls)
	}
	out, err = gated.Call(context.Background(), tc, json.RawMessage(`{"action":"list"}`))
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != core.ToolStatusError || !strings.Contains(out.Output, agentcontrol.CodeWorkbenchOff) {
		t.Fatalf("gate out=%+v, want workbench_off", out)
	}
}

// TestWorkbenchAgentSpecAndCaller covers API-WBA-003: the description text,
// the input schema fields, and that the caller is read from the tool context.
func TestWorkbenchAgentSpecAndCaller(t *testing.T) {
	tool := NewWorkbenchAgent(&fakeWorkbenchAgentService{enabled: true})
	spec := tool.Spec()
	if spec.Name != "workbench_agent" || spec.Description != workbenchAgentDescription {
		t.Fatalf("spec = %+v", spec)
	}
	for _, want := range []string{"`orchestration_task`", "Do not poll", "you reach only the coding agents you started"} {
		if !strings.Contains(strings.ToLower(spec.Description), strings.ToLower(want)) {
			t.Fatalf("description lacks %q: %s", want, spec.Description)
		}
	}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(spec.InputSchema, &schema); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"action", "id", "agent", "name", "folder", "assignment", "branch", "in_place_quote", "full_auto_quote", "text", "ask_id", "option", "owner_quote", "to_owner", "lines"} {
		if _, ok := schema.Properties[field]; !ok {
			t.Fatalf("schema lacks %q", field)
		}
	}
	out, err := tool.Call(context.Background(), core.ToolCtx{SessionID: "s", AgentName: "a"}, json.RawMessage(`{"action":"list","unknown":true}`))
	if err != nil || out.Status != core.ToolStatusError || !strings.Contains(out.Output, "invalid input") {
		t.Fatalf("unknown input field: out=%+v err=%v", out, err)
	}
}

func TestWorkbenchAgentRisk(t *testing.T) {
	tool := NewWorkbenchAgent(&fakeWorkbenchAgentService{enabled: true})
	if got := tool.Risk(json.RawMessage(`{"action":"list"}`)); got != core.RiskRead {
		t.Fatalf("list risk = %s, want read", got)
	}
	if got := tool.Risk(json.RawMessage(`{"action":"read"}`)); got != core.RiskRead {
		t.Fatalf("read risk = %s, want read", got)
	}
	for _, action := range []string{"start", "send", "answer", "stop"} {
		if got := tool.Risk(json.RawMessage(`{"action":"` + action + `"}`)); got != core.RiskExec {
			t.Fatalf("%s risk = %s, want exec", action, got)
		}
	}
}
