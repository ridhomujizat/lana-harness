package tools

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/workflow"
)

func TestToolMetaKnowledgeSearch(t *testing.T) {
	fk := &fakeKnowledge{
		searchHits: []core.KnowledgeHit{
			{
				Title:       "Design Guide",
				Path:        "wiki/Design Guide.md",
				Scope:       "shared",
				Type:        "topic",
				Description: "Token standards",
				Heading:     "Colors",
				Snippet:     "Use CSS vars.",
				StartLine:   12,
			},
		},
	}
	out, err := NewKnowledgeSearch().Call(context.Background(), core.ToolCtx{Knowledge: fk}, json.RawMessage(`{"query":"design"}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Status != core.ToolStatusSuccess {
		t.Fatalf("status = %s, want success (%s)", out.Status, out.Output)
	}
	if out.Meta["kind"] != "knowledge_search" {
		t.Fatalf("meta.kind = %v, want knowledge_search", out.Meta["kind"])
	}
	results, ok := out.Meta["results"].([]map[string]any)
	if !ok || len(results) != 1 {
		t.Fatalf("meta.results = %#v, want 1 item", out.Meta["results"])
	}
	if results[0]["path"] != "wiki/Design Guide.md" || results[0]["title"] != "Design Guide" {
		t.Fatalf("unexpected result meta: %#v", results[0])
	}
}

func TestToolMetaSessionSearch(t *testing.T) {
	fs := &fakeSessionSearcher{
		hits: []core.TextHit{
			{
				Session: core.SessionInfo{ID: "s-1", Agent: "ops", Channel: "web", Title: "Deploy"},
				Row:     core.TextRow{Seq: 5, Role: "user", CreatedAt: 1762876682000},
				Snippet: "run make web",
			},
		},
	}
	out, err := NewSessionSearch().Call(context.Background(), core.ToolCtx{Sessions: fs}, json.RawMessage(`{"query":"deploy"}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Meta["kind"] != "session_search" || out.Meta["mode"] != "search" {
		t.Fatalf("unexpected meta header: %#v", out.Meta)
	}
	results, ok := out.Meta["results"].([]map[string]any)
	if !ok || len(results) != 1 || results[0]["session_id"] != "s-1" {
		t.Fatalf("unexpected session_search meta results: %#v", out.Meta["results"])
	}
}

func TestToolMetaWorkflowRunAndList(t *testing.T) {
	svc := &fakeWorkflowService{
		overview: workflow.Overview{
			Workflows: []workflow.Summary{
				{ID: "wf-1", Name: "Daily", Status: workflow.StatusActive},
			},
		},
		runDetail: workflow.RunDetail{
			Run:   workflow.Run{ID: "r-1", Number: 3, Status: workflow.RunSucceeded, Trigger: "agent"},
			Graph: workflow.Graph{Nodes: []workflow.Node{{ID: "n1", Name: "Fetch"}}},
			Nodes: []workflow.NodeRun{{NodeID: "n1", Status: workflow.NodeSucceeded}},
		},
	}

	listOut, err := NewWorkflow(svc).Call(context.Background(), core.ToolCtx{}, json.RawMessage(`{"action":"list"}`))
	if err != nil {
		t.Fatalf("list error: %v", err)
	}
	if listOut.Meta["kind"] != "workflow_list" {
		t.Fatalf("list meta.kind = %v, want workflow_list", listOut.Meta["kind"])
	}

	runOut, err := NewWorkflow(svc).Call(context.Background(), core.ToolCtx{}, json.RawMessage(`{"action":"run","id":"wf-1","ref":"3"}`))
	if err != nil {
		t.Fatalf("run error: %v", err)
	}
	if runOut.Meta["kind"] != "workflow_run" || runOut.Meta["workflow_id"] != "wf-1" || runOut.Meta["status"] != "succeeded" {
		t.Fatalf("unexpected workflow run meta: %#v", runOut.Meta)
	}
}
