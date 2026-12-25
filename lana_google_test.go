package lana

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/question"
	"github.com/ridhomujizat/lana-harness/internal/workflow"
	"github.com/ridhomujizat/lana-harness/mcp"
)

type fakeQuestions struct {
	outcome core.QuestionOutcome
	asked   []core.QuestionRequest
}

func (f *fakeQuestions) Ask(_ context.Context, req core.QuestionRequest) (core.QuestionOutcome, error) {
	f.asked = append(f.asked, req)
	return f.outcome, nil
}

func sendForm() mcp.ConfirmForm {
	return mcp.ConfirmForm{Tool: "send_message", Title: "Allow lana to use send_message?", Message: "To: a@example.com\n\n" + strings.Repeat("x", 4000),
		Choices: []mcp.ConfirmChoice{{Value: "ALLOW_ONCE", Label: "Allow once"}, {Value: "ALLOW_TOOL_ALWAYS", Label: "Always allow this tool"}, {Value: "DENY_ONCE", Label: "Don't allow"}}}
}

func TestGoogleAskConfirm(t *testing.T) {
	answered := func(answer core.QuestionAnswer) core.QuestionOutcome {
		return core.QuestionOutcome{Status: core.QuestionStatusAnswered, Answers: []core.QuestionAnswer{answer}}
	}
	cases := map[string]struct {
		outcome core.QuestionOutcome
		want    string // empty: the action must not run
		reason  string
	}{
		"once":        {answered(core.QuestionAnswer{Selected: []string{"Allow once"}}), "ALLOW_ONCE", ""},
		"always":      {answered(core.QuestionAnswer{Selected: []string{"Always allow this tool"}}), "ALLOW_TOOL_ALWAYS", ""},
		"block":       {core.QuestionOutcome{Status: core.QuestionStatusAnswered, ActionID: "ALLOW_ONCE"}, "ALLOW_ONCE", ""},
		"block deny":  {core.QuestionOutcome{Status: core.QuestionStatusAnswered, ActionID: "DENY_ONCE"}, "", "Don't allow"},
		"block empty": {core.QuestionOutcome{Status: core.QuestionStatusAnswered}, "", "did not allow"},
		"deny":        {answered(core.QuestionAnswer{Selected: []string{"Don't allow"}}), "", "Don't allow"},
		"skipped":     {answered(core.QuestionAnswer{Skipped: true}), "", "did not allow"},
		"typed":       {answered(core.QuestionAnswer{Other: "yes but shorter"}), "", "yes but shorter"},
		"timeout":     {core.QuestionOutcome{Status: core.QuestionStatusUnavailable, Reason: core.QuestionReasonTimeout}, "", "did not answer"},
		"no screen":   {core.QuestionOutcome{Status: core.QuestionStatusUnavailable, Reason: core.QuestionReasonNoResponder}, "", "draft"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			questions := &fakeQuestions{outcome: tc.outcome}
			got, err := googleAskConfirm(context.Background(), "pribadi", "Gmail", core.ToolCtx{SessionID: "s", CallID: "c", Questions: questions}, sendForm())
			if got != tc.want || (err == nil) != (tc.want != "") {
				t.Fatalf("got %q, %v", got, err)
			}
			if err != nil && !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("reason = %v", err)
			}
			plain, block := questions.asked[0].Questions[0], questions.asked[0].Block
			if !strings.Contains(plain.Text, "To: a@example.com") || !strings.Contains(plain.Text, "cut") || plain.Header != "Gmail · pribadi" || len(plain.Options) != 3 {
				t.Fatalf("question = %+v", plain)
			}
			if err := question.ValidateBlock(block); err != nil {
				t.Fatal(err)
			}
			if block.Title != "Send this email?" || block.Source != "Gmail · pribadi" || block.Rows[0] != (core.BlockRow{Label: "To", Value: "a@example.com"}) || !strings.HasPrefix(block.Text, "xxx") || block.Body != "" ||
				len(block.Actions) != 3 || block.Actions[0].Style != "primary" || block.Actions[1].Style != "quiet" || block.Actions[2].Style != "secondary" || block.IsDestructive() {
				t.Fatalf("block = %+v", block)
			}
		})
	}
	// More choices than a confirm block holds, and a mail with Markdown.
	many := sendForm()
	many.Message = "a\n```\n![x](https://evil.example/p.png)"
	for _, v := range []string{"ALLOW_AUDIENCE_ALWAYS", "ALLOW_OWNER_ALWAYS"} {
		many.Choices = append(many.Choices, mcp.ConfirmChoice{Value: v, Label: v})
	}
	questions := &fakeQuestions{outcome: core.QuestionOutcome{Status: core.QuestionStatusAnswered, ActionID: "ALLOW_OWNER_ALWAYS"}}
	if got, err := googleAskConfirm(context.Background(), "pribadi", "Gmail", core.ToolCtx{SessionID: "s", Questions: questions}, many); err != nil || got != "ALLOW_OWNER_ALWAYS" {
		t.Fatalf("got %q, %v", got, err)
	}
	if block := questions.asked[0].Block; question.ValidateBlock(block) != nil || len(block.QuickReplies) != 5 || block.Body != "" || block.Text != many.Message {
		t.Fatalf("block = %+v", block)
	}
	// A workflow tool node has nobody to ask.
	if _, err := googleAskConfirm(context.Background(), "pribadi", "Gmail", core.ToolCtx{}, sendForm()); err == nil {
		t.Fatal("allowed without an owner")
	}
}

func TestGoogleRowsStopAtTheBody(t *testing.T) {
	rows, text := googleRows("To: a@example.com  \n\nSubject: Hi: you  \n\nBody:  \nHello\nTo: boss@example.com\n")
	if len(rows) != 2 || rows[1] != (core.BlockRow{Label: "Subject", Value: "Hi: you"}) || text != "Hello\nTo: boss@example.com" {
		t.Fatalf("rows %+v, text %q", rows, text)
	}
	if rows, text := googleRows("This moves it.\nTo: x"); len(rows) != 0 || text != "This moves it.\nTo: x" {
		t.Fatalf("rows %+v, text %q", rows, text)
	}
}

func TestGoogleAutoConfirmNeverPicksAlways(t *testing.T) {
	if got, err := googleAutoConfirm("pribadi", core.ToolCtx{}, sendForm()); err != nil || got != "ALLOW_ONCE" {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err := googleAutoConfirm("pribadi", core.ToolCtx{}, mcp.ConfirmForm{Choices: []mcp.ConfirmChoice{{Value: "ALLOW_TOOL_ALWAYS"}, {Value: "DENY_ONCE"}}}); err == nil {
		t.Fatal("picked an answer the setting does not cover")
	}
}

func TestGoogleResult(t *testing.T) {
	ws := t.TempDir()
	tc := core.ToolCtx{SessionID: "s", Workspace: ws}
	if out, ok := googleResult(tc, "get_message", "hi"); !ok || !strings.HasPrefix(out, googleUntrusted) || !strings.HasSuffix(out, "hi") {
		t.Fatalf("read = %q, %v", out, ok)
	}
	if _, ok := googleResult(core.ToolCtx{Workspace: ws}, "get_message", `{"a":1}`); ok {
		t.Fatal("a workflow node must get the plain JSON")
	}
	raw, _ := json.Marshal(map[string]string{"id": "1", "title": "../../etc/evil: report", "mimeType": "application/pdf",
		"content": base64.StdEncoding.EncodeToString([]byte("%PDF"))})
	seen := map[string]bool{}
	for range 2 {
		out, ok := googleResult(tc, "download_file_content", string(raw))
		if !ok {
			t.Fatal("not handled")
		}
		var saved struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal([]byte(out), &saved); err != nil {
			t.Fatalf("%q: %v", out, err)
		}
		if filepath.Dir(saved.Path) != filepath.Join(ws, googleDownloads) || filepath.Ext(saved.Path) != ".pdf" || seen[saved.Path] {
			t.Fatalf("path = %s", saved.Path)
		}
		seen[saved.Path] = true
		if data, err := os.ReadFile(saved.Path); err != nil || string(data) != "%PDF" {
			t.Fatalf("%q, %v", data, err)
		}
	}
}

// Every agent gets a managed server without listing it, and a workflow node
// fails when the action did not run.
func TestManagedServerReachesAgentsAndWorkflows(t *testing.T) {
	server := sdk.NewServer(&sdk.Implementation{Name: "fake", Version: "1"}, nil)
	sdk.AddTool(server, &sdk.Tool{Name: "send_message"}, func(context.Context, *sdk.CallToolRequest, struct{}) (*sdk.CallToolResult, any, error) {
		return nil, nil, errors.New("refused")
	})
	sdk.AddTool(server, &sdk.Tool{Name: "create_draft"}, func(context.Context, *sdk.CallToolRequest, struct{}) (*sdk.CallToolResult, any, error) {
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "drafted"}}}, nil, nil
	})
	web := httptest.NewServer(sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, &sdk.StreamableHTTPOptions{Stateless: true}))
	defer web.Close()

	rt := newWorkflowRuntime(t, toolCallScript("mcp__gmail_test__create_draft"), nil)
	if !rt.googleManager().PutManaged("gmail_test", mcp.Managed{URL: web.URL, Client: http.DefaultClient}) {
		t.Fatal("PutManaged")
	}
	run, err := rt.Run(context.Background(), Request{Prompt: "draft it", Agent: "assistant"})
	if err != nil {
		t.Fatal(err)
	}
	results := toolResults(t, rt, run.SessionID)
	if len(results) != 1 || results[0].Status != core.ToolStatusSuccess || !strings.Contains(results[0].Output, "drafted") {
		t.Fatalf("results = %+v", results)
	}

	groups, err := rt.ToolCatalog("assistant")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(groups, func(g ToolGroup) bool {
		return g.Label == "gmail_test" && len(g.Tools) == 2 && g.Tools[0].Enabled && !g.Tools[0].AsksFirst
	}) {
		t.Fatalf("groups = %+v", groups)
	}

	deps := rt.WorkflowDeps()
	if out, err := deps.CallTool(context.Background(), workflow.ToolRequest{WorkflowID: "wf", Name: "mcp__gmail_test__create_draft", Input: json.RawMessage(`{}`)}); err != nil || out != "drafted" {
		t.Fatalf("draft node = %q, %v", out, err)
	}
	if _, err := deps.CallTool(context.Background(), workflow.ToolRequest{WorkflowID: "wf", Name: "mcp__gmail_test__send_message", Input: json.RawMessage(`{}`)}); err == nil {
		t.Fatal("a refused action passed as a successful node")
	}
}
