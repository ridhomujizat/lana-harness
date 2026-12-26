package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ridhomujizat/lana-harness/web"
)

func TestWorkbenchTaskMCPOutsidePaneOffersNoTools(t *testing.T) {
	ctx := context.Background()
	srv := newWorkbenchTaskMCPServer(t.TempDir(), "", false)
	ct, st := sdk.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, st, nil); err != nil {
		t.Fatalf("server connect: %v", err)
	}
	client := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	defer func() { _ = cs.Close() }()

	toolsRes, err := cs.ListTools(ctx, &sdk.ListToolsParams{})
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(toolsRes.Tools) != 0 {
		t.Fatalf("outside pane should advertise 0 task tools, got %d", len(toolsRes.Tools))
	}
}

type handlerRoundTripper struct {
	handler http.Handler
}

func (h handlerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	return rec.Result(), nil
}

func TestWorkbenchTaskMCPInsidePaneCallsAuthenticatedDaemon(t *testing.T) {
	ctx := context.Background()
	var gotSecret string
	var gotBody map[string]any

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSecret = r.Header.Get(web.LocalSecretHeader)
		if r.URL.Path != taskMCPActivatePath {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"task_id":"task_csv","scope":{"kind":"workbench","space_id":"space_notes"},"project_id":null,"board_id":null,"state":"running","plan_revision":1,"source_session_reused":true,"next_action":null}`))
	})

	oldSecret, oldClient := taskMCPSecret, taskMCPClient
	t.Cleanup(func() { taskMCPSecret, taskMCPClient = oldSecret, oldClient })
	taskMCPSecret = func(string) (daemonSecretFile, bool) {
		return daemonSecretFile{Addr: "127.0.0.1:18300", Secret: "secret-xyz"}, true
	}
	taskMCPClient = &http.Client{Transport: handlerRoundTripper{handler: handler}}

	srv := newWorkbenchTaskMCPServer(t.TempDir(), "pane-verified-7", true)
	ct, st := sdk.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, st, nil); err != nil {
		t.Fatalf("server connect: %v", err)
	}
	client := sdk.NewClient(&sdk.Implementation{Name: "claude-code", Version: "1"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	defer func() { _ = cs.Close() }()

	toolsRes, err := cs.ListTools(ctx, &sdk.ListToolsParams{})
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(toolsRes.Tools) != 5 {
		t.Fatalf("expected 5 workbench task tools, got %d", len(toolsRes.Tools))
	}

	callRes, err := cs.CallTool(ctx, &sdk.CallToolParams{
		Name: "lana_task_start",
		Arguments: map[string]any{
			"owner_message": "Pakai task Lana untuk ini.",
			"owner_turn_id": "turn-99",
			"goal":          "Implement filtered CSV export",
		},
	})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if callRes.IsError {
		t.Fatalf("CallTool returned error: %+v", callRes.Content)
	}
	if gotSecret != "secret-xyz" {
		t.Fatalf("daemon secret header = %q, want secret-xyz", gotSecret)
	}
	if gotBody["source_session_id"] != "pane-verified-7" {
		t.Fatalf("source_session_id = %v, want pane-verified-7", gotBody["source_session_id"])
	}

	// Verify lana_task_choices and lana_task_report_step wire through authenticated daemon!
	var gotChoicesPath, gotReportPath string
	var gotReportBody map[string]any
	handler2 := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(web.LocalSecretHeader) != "secret-xyz" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case taskMCPChoicesPath:
			gotChoicesPath = r.URL.RequestURI()
			_, _ = w.Write([]byte(`{"choices":[{"id":"lana-rina","name":"Rina","executor":"lana","available":true}]}`))
		case "/v1/local/workbench/orchestration/tasks/task_csv/report-step":
			gotReportPath = r.URL.Path
			_ = json.NewDecoder(r.Body).Decode(&gotReportBody)
			_, _ = w.Write([]byte(`{"id":"task_csv","state":"reviewing"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	taskMCPClient = &http.Client{Transport: handlerRoundTripper{handler: handler2}}

	chRes, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: "lana_task_choices", Arguments: map[string]any{"role": "worker"}})
	if err != nil || chRes.IsError || gotChoicesPath != taskMCPChoicesPath+"?source_session_id=pane-verified-7&role=worker" {
		t.Fatalf("lana_task_choices failed: err=%v isErr=%v path=%q", err, chRes.IsError, gotChoicesPath)
	}
	repRes, err := cs.CallTool(ctx, &sdk.CallToolParams{
		Name: "lana_task_report_step",
		Arguments: map[string]any{
			"task_id":    "task_csv",
			"attempt_id": "att_1",
			"summary":    "Implemented CSV writer",
		},
	})
	if err != nil || repRes.IsError || gotReportPath != "/v1/local/workbench/orchestration/tasks/task_csv/report-step" {
		t.Fatalf("lana_task_report_step failed: err=%v isErr=%v path=%q", err, repRes.IsError, gotReportPath)
	}
	if gotReportBody["source_session_id"] != "pane-verified-7" {
		t.Fatalf("report source_session_id = %v, want pane-verified-7", gotReportBody["source_session_id"])
	}

	// AC-OR-26: Unavailable daemon reports recovery error without claiming success!
	taskMCPSecret = func(string) (daemonSecretFile, bool) { return daemonSecretFile{}, false }
	errRes, err := cs.CallTool(ctx, &sdk.CallToolParams{
		Name: "lana_task_start",
		Arguments: map[string]any{
			"owner_message": "Pakai task Lana untuk ini.",
			"goal":          "Implement filtered CSV export",
		},
	})
	if err != nil {
		t.Fatalf("CallTool unavailable: %v", err)
	}
	if !errRes.IsError {
		t.Fatalf("expected IsError=true when daemon is unavailable")
	}
}

func TestWorkbenchUserPromptHookPostsVerifiedPrompt(t *testing.T) {
	var gotSecret string
	var gotPath string
	var gotBody map[string]any

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSecret = r.Header.Get(web.LocalSecretHeader)
		gotPath = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.WriteHeader(http.StatusOK)
	})

	oldInPane, oldSecret, oldClient := hookInPane, taskMCPSecret, taskMCPClient
	t.Cleanup(func() {
		hookInPane, taskMCPSecret, taskMCPClient = oldInPane, oldSecret, oldClient
	})
	taskMCPSecret = func(string) (daemonSecretFile, bool) {
		return daemonSecretFile{Addr: "127.0.0.1:18300", Secret: "hook-secret"}, true
	}
	taskMCPClient = &http.Client{Transport: handlerRoundTripper{handler: handler}}

	// Outside pane -> sends nothing.
	hookInPane = func() (string, bool) { return "", false }
	if code := workbenchUserPrompt(jsonReader(`{"prompt":"Pakai task Lana untuk ini.","session_id":"cl-1"}`)); code != 0 {
		t.Fatalf("outside pane exit = %d, want 0", code)
	}
	if gotPath != "" {
		t.Fatalf("outside pane should not call daemon, called %q", gotPath)
	}

	// Inside pane -> posts verified prompt with X-Lana-Local-Secret!
	hookInPane = func() (string, bool) { return "pane-hook-9", true }
	if code := workbenchUserPrompt(jsonReader(`{"prompt":"Pakai task Lana untuk ini.","session_id":"cl-1"}`)); code != 0 {
		t.Fatalf("inside pane exit = %d, want 0", code)
	}
	if gotPath != "/v1/local/workbench/orchestration/prompt" || gotSecret != "hook-secret" {
		t.Fatalf("unexpected hook request path=%q secret=%q", gotPath, gotSecret)
	}
	if gotBody["source_session_id"] != "pane-hook-9" || gotBody["prompt"] != "Pakai task Lana untuk ini." {
		t.Fatalf("unexpected hook body: %+v", gotBody)
	}
}

func jsonReader(s string) *stringReader { return &stringReader{s: s} }

type stringReader struct {
	s string
	i int
}

func (r *stringReader) Read(p []byte) (int, error) {
	if r.i >= len(r.s) {
		return 0, context.Canceled
	}
	n := copy(p, r.s[r.i:])
	r.i += n
	return n, nil
}
