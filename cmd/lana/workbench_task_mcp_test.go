package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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
	if len(toolsRes.Tools) != 7 {
		t.Fatalf("expected 7 workbench task tools, got %d", len(toolsRes.Tools))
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

func TestWorkbenchTaskMCPActionForwardsStepsAndRemoveSteps(t *testing.T) {
	ctx := context.Background()
	var gotBody map[string]any
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/local/workbench/orchestration/tasks/task_1/actions" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"task_1","state":"running"}`))
	})
	oldSecret, oldClient := taskMCPSecret, taskMCPClient
	t.Cleanup(func() { taskMCPSecret, taskMCPClient = oldSecret, oldClient })
	taskMCPSecret = func(string) (daemonSecretFile, bool) {
		return daemonSecretFile{Addr: "127.0.0.1:18300", Secret: "secret-action"}, true
	}
	taskMCPClient = &http.Client{Transport: handlerRoundTripper{handler: handler}}

	srv := newWorkbenchTaskMCPServer(t.TempDir(), "pane-action", true)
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
	var schemaJSON []byte
	for _, tool := range toolsRes.Tools {
		if tool.Name == "lana_task_action" {
			schemaJSON, err = json.Marshal(tool.InputSchema)
			if err != nil {
				t.Fatalf("marshal schema: %v", err)
			}
		}
	}
	if !strings.Contains(string(schemaJSON), `"steps"`) || !strings.Contains(string(schemaJSON), `"remove_steps"`) {
		t.Fatalf("lana_task_action schema missing steps/remove_steps: %s", schemaJSON)
	}

	callRes, err := cs.CallTool(ctx, &sdk.CallToolParams{
		Name: "lana_task_action",
		Arguments: map[string]any{
			"task_id":           "task_1",
			"action":            "revise_plan",
			"expected_revision": 3,
			"command_id":        "cmd-1",
			"steps":             []any{map[string]any{"id": "w", "title": "Updated"}},
			"remove_steps":      []any{"old"},
		},
	})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if callRes.IsError {
		t.Fatalf("CallTool returned error: %+v", callRes.Content)
	}
	action, _ := gotBody["action"].(map[string]any)
	steps, _ := action["steps"].([]any)
	if len(steps) != 1 {
		t.Fatalf("steps not forwarded: %#v", action["steps"])
	}
	step0, _ := steps[0].(map[string]any)
	if step0["id"] != "w" || step0["title"] != "Updated" {
		t.Fatalf("step not forwarded: %#v", steps[0])
	}
	remove, _ := action["remove_steps"].([]any)
	if len(remove) != 1 || remove[0] != "old" {
		t.Fatalf("remove_steps not forwarded: %#v", action["remove_steps"])
	}
}

func TestWorkbenchTaskMCPActionStepSchemaOmitsTitleRequirement(t *testing.T) {
	ctx := context.Background()
	srv := newWorkbenchTaskMCPServer(t.TempDir(), "pane-schema", true)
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
	schemaFor := func(name string) map[string]any {
		for _, tool := range toolsRes.Tools {
			if tool.Name != name {
				continue
			}
			raw, err := json.Marshal(tool.InputSchema)
			if err != nil {
				t.Fatalf("marshal %s schema: %v", name, err)
			}
			var schema map[string]any
			if err := json.Unmarshal(raw, &schema); err != nil {
				t.Fatalf("unmarshal %s schema: %v", name, err)
			}
			return schema
		}
		t.Fatalf("tool %s missing", name)
		return nil
	}
	requiredTitle := func(schema map[string]any) bool {
		props, _ := schema["properties"].(map[string]any)
		steps, _ := props["steps"].(map[string]any)
		items, _ := steps["items"].(map[string]any)
		required, _ := items["required"].([]any)
		for _, r := range required {
			if r == "title" {
				return true
			}
		}
		return false
	}
	for _, name := range []string{"lana_task_start", "lana_task_action"} {
		raw, _ := json.Marshal(schemaFor(name))
		for _, field := range []string{`"model":`, `"effort":`} {
			if !strings.Contains(string(raw), field) {
				t.Errorf("%s steps cannot name %s", name, field)
			}
		}
	}
	if !requiredTitle(schemaFor("lana_task_start")) {
		t.Fatal("lana_task_start steps must require title")
	}
	actionSchema := schemaFor("lana_task_action")
	if requiredTitle(actionSchema) {
		t.Fatalf("lana_task_action steps must not require title: %+v", actionSchema)
	}
	props, _ := actionSchema["properties"].(map[string]any)
	steps, _ := props["steps"].(map[string]any)
	desc, _ := steps["description"].(string)
	for _, phrase := range []string{"omitted", "empty array", "required checks always stay", "back to pending"} {
		if !strings.Contains(strings.ToLower(desc), phrase) {
			t.Fatalf("steps description missing %q: %q", phrase, desc)
		}
	}
}

// The agent of a pane hears about its task through task-wait.
func TestTaskWait(t *testing.T) {
	oldSecret, oldClient := taskMCPSecret, taskMCPClient
	t.Cleanup(func() { taskMCPSecret, taskMCPClient = oldSecret, oldClient })
	taskMCPSecret = func(string) (daemonSecretFile, bool) {
		return daemonSecretFile{Addr: "127.0.0.1:18300", Secret: "s"}, true
	}
	const asks = `{"id":"task_1","key":"T-1","state":"running","decisions":[{"id":"dec_1","kind":"worker_question","status":"pending","reason":"Which bank?","choices":["BCA"]}]}`
	for name, c := range map[string]struct {
		replies []string // "" is a daemon that is away
		want    string
		fails   bool
	}{
		"a question while it runs": {[]string{`{"state":"running"}`, "", asks}, "Which bank?", false},
		"done":                     {[]string{`{"key":"T-1","state":"done"}`}, "state: done", false},
		"canceled":                 {[]string{`{"state":"canceled"}`}, "canceled", false},
		"not its task":             {[]string{"403"}, "", true},
	} {
		n := 0
		taskMCPClient = &http.Client{Transport: handlerRoundTripper{handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			reply := c.replies[min(n, len(c.replies)-1)]
			n++
			switch reply {
			case "":
				w.WriteHeader(http.StatusServiceUnavailable)
			case "403":
				w.WriteHeader(http.StatusForbidden)
			default:
				_, _ = w.Write([]byte(reply))
			}
		})}}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		text, err := waitForTask(ctx, t.TempDir(), "pane", "task_1", time.Millisecond, time.Minute)
		cancel()
		if (err != nil) != c.fails || !strings.Contains(text, c.want) {
			t.Errorf("%s: %q %v", name, text, err)
		}
	}
	taskMCPClient = &http.Client{Transport: handlerRoundTripper{handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })}}
	if _, err := waitForTask(t.Context(), t.TempDir(), "pane", "task_1", time.Millisecond, 20*time.Millisecond); err == nil {
		t.Error("a daemon that stays away must end the wait")
	}
}
