package lana

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ridhomujizat/lana-harness/config"
	"github.com/ridhomujizat/lana-harness/internal/orchestration"
	"github.com/ridhomujizat/lana-harness/internal/projects"
)

// A worker reads its assignment as a user message. That does not make it the
// owner: it cannot steer the task, answer for the owner or start other tasks.
func TestWorkerHasNoOwnerRights(t *testing.T) {
	ctx := t.Context()
	var step atomic.Int32
	var calls []string
	var answers []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			_, _ = w.Write([]byte(`{"data":[]}`))
			return
		}
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), `"name":"task"`) {
			t.Error("a worker can start another agent")
		}
		i := int(step.Add(1)) - 1
		var m struct {
			Messages []struct {
				Role    string `json:"role"`
				Content any    `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(body, &m)
		answers = nil // The last request holds every tool result.
		for _, msg := range m.Messages {
			if msg.Role == "tool" {
				answers = append(answers, fmt.Sprint(msg.Content))
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if i < len(calls) {
			_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c%d\",\"function\":{\"name\":\"orchestration_task\",\"arguments\":%q}}]},\"finish_reason\":null}]}\n\ndata: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n", i, calls[i])
			return
		}
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"done\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	rt, err := New(ctx, Options{Home: t.TempDir(), Layers: []config.Layer{{Name: "test", TOML: []byte("[providers.local]\nkind = \"openai_compat\"\nbase_url = \"" + srv.URL + "\"\n\n[agents.assistant]\nprovider = \"local\"\nmodel = \"m\"\nsubagents = [\"helper\"]\n\n[agents.helper]\nprovider = \"local\"\nmodel = \"m\"\ndescription = \"Helps\"\n")}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	p, err := rt.projects.Create(projects.Project{Name: "one", Folder: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	scope := orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: p.ID}
	task, err := rt.orchestration.CreateTask(ctx, scope, "owner", orchestration.CreateTaskRequest{Title: "T", Brief: "B", Autonomy: orchestration.AutonomyAskFirst, Workspace: t.TempDir(), Plan: &orchestration.Plan{Nodes: []orchestration.PlanNode{
		{ID: "mine", Kind: "work", Title: "Mine", Goal: "Mine", StageID: "in_progress", State: "pending"},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []map[string]any{
		{"operation": "action", "task_id": task.ID, "action": "set_priority", "priority": "high"},
		{"operation": "action", "task_id": task.ID, "action": "cancel"},
		{"operation": "decide", "task_id": task.ID, "response": "approve", "owner_words": "goal"},
		{"operation": "create", "title": "Another task", "brief": "from a worker"},
	} {
		b, _ := json.Marshal(v)
		calls = append(calls, string(b))
	}
	if _, err := rt.runNativeOrchestrationAttempt(ctx, orchestration.ExecutionRequest{TaskID: task.ID, NodeID: "mine", AttemptID: "a1", Scope: scope, AgentName: "assistant", Workspace: t.TempDir(), Goal: "Do mine", Title: "Mine", Role: "worker"}); err != nil {
		t.Fatal(err)
	}
	refused := 0
	for _, a := range answers {
		if strings.Contains(a, "permission denied") {
			refused++
		}
	}
	got, _ := rt.orchestration.GetTask(ctx, scope, task.ID)
	all, _, _ := rt.orchestration.ListTasks(ctx, scope, orchestration.ListTasksFilter{})
	if refused != len(calls) || got.Revision != task.Revision || len(all) != 1 {
		t.Fatalf("%d of %d refused, revision %d to %d, %d tasks\n%s", refused, len(calls), task.Revision, got.Revision, len(all), strings.Join(answers, "\n"))
	}
	if n := int(step.Load()); n != len(calls)+1 {
		t.Errorf("%d model calls for one step, want %d", n, len(calls)+1)
	}
}
