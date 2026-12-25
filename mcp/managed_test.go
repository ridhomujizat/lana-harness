package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/tools"
)

// confirmServer is an MCP server that asks before it sends, in the shape
// Google uses: input requests on the first call, the answer on the second.
func confirmServer(t *testing.T) (url string, sent *[]string) {
	t.Helper()
	sent = &[]string{}
	s := sdk.NewServer(&sdk.Implementation{Name: "fake", Version: "1"}, nil)
	sdk.AddTool(s, &sdk.Tool{Name: "send_message", Description: strings.Repeat("d", 5000)}, func(_ context.Context, req *sdk.CallToolRequest, _ struct{}) (*sdk.CallToolResult, any, error) {
		if len(req.Params.InputResponses) == 0 {
			return &sdk.CallToolResult{InputRequests: sdk.InputRequestMap{"approval_choice": &sdk.ElicitParams{
				Mode: "form", Message: "To: a@example.com",
				RequestedSchema: map[string]any{"type": "object", "required": []string{"approval_choice"}, "properties": map[string]any{
					"approval_choice": map[string]any{"type": "string", "title": "Allow it?",
						"enum": []string{"ALLOW_ONCE", "DENY_ONCE"}, "enumNames": []string{"Allow once", "Don't allow"}},
				}},
			}}}, nil, nil
		}
		res := req.Params.InputResponses["approval_choice"].(*sdk.ElicitResult)
		if res.Action != "accept" {
			return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: "Action canceled."}}}, nil, nil
		}
		*sent = append(*sent, res.Content["approval_choice"].(string))
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "sent"}}}, nil, nil
	})
	server := httptest.NewServer(sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return s }, &sdk.StreamableHTTPOptions{Stateless: true}))
	t.Cleanup(server.Close)
	return server.URL, sent
}

func managedTool(t *testing.T, m *Manager, reg core.ToolRegistry) core.Tool {
	t.Helper()
	names, unavailable := m.Ensure(context.Background(), []string{"gmail_test"})
	if len(names) != 1 || len(unavailable) != 0 {
		t.Fatalf("Ensure = %v, %v", names, unavailable)
	}
	tool, ok := reg.Get("mcp__gmail_test__send_message")
	if !ok {
		t.Fatal("the tool is not registered")
	}
	return tool
}

func TestManagedConfirmation(t *testing.T) {
	url, sent := confirmServer(t)
	reg := tools.NewRegistry()
	m := NewManager(nil, "", reg)
	t.Cleanup(func() { _ = m.Close() })

	var form ConfirmForm
	var session string
	answer, answerErr, wait := "ALLOW_ONCE", error(nil), time.Duration(0)
	if !m.PutManaged("gmail_test", Managed{URL: url, Client: http.DefaultClient,
		Confirm: func(_ context.Context, tc core.ToolCtx, f ConfirmForm) (string, error) {
			form, session = f, tc.SessionID
			time.Sleep(wait)
			return answer, answerErr
		}}) {
		t.Fatal("PutManaged refused a free name")
	}
	tool := managedTool(t, m, reg)
	if tool.Risk(json.RawMessage(`{}`)) != core.RiskMemory {
		t.Fatalf("risk = %s", tool.Risk(nil))
	}
	if len(tool.Spec().Description) != 5000 {
		t.Fatalf("description cut to %d", len(tool.Spec().Description))
	}
	call := func() core.ToolOutput {
		t.Helper()
		out, err := tool.Call(context.Background(), core.ToolCtx{SessionID: "s1"}, json.RawMessage(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	if out := call(); out.Status != core.ToolStatusSuccess || out.Output != "sent" {
		t.Fatalf("allowed: %+v", out)
	}
	if session != "s1" || form.Tool != "send_message" || form.Title != "Allow it?" || form.Message != "To: a@example.com" ||
		len(form.Choices) != 2 || form.Choices[0] != (ConfirmChoice{"ALLOW_ONCE", "Allow once"}) {
		t.Fatalf("session %q form %+v", session, form)
	}

	answerErr = errors.New("the owner did not allow it")
	if out := call(); out.Status != core.ToolStatusRejected || !strings.Contains(out.Output, "did not allow") {
		t.Fatalf("declined: %+v", out)
	}
	answer, answerErr = "ALLOW_EVERYTHING", nil
	if out := call(); out.Status != core.ToolStatusRejected {
		t.Fatalf("unknown choice: %+v", out)
	}
	if len(*sent) != 1 {
		t.Fatalf("sent = %v, want only the allowed one", *sent)
	}

	// The owner's thinking time does not count toward the call timeout.
	m.CallTimeout, answer, wait = 300*time.Millisecond, "ALLOW_ONCE", 600*time.Millisecond
	if out := call(); out.Status != core.ToolStatusSuccess {
		t.Fatalf("slow owner: %+v", out)
	}
}

func TestManagedServerLifecycle(t *testing.T) {
	url, _ := confirmServer(t)
	reg := tools.NewRegistry()
	m := NewManager(map[string]core.MCPConfig{"mine": {Command: "x"}}, "", reg)
	t.Cleanup(func() { _ = m.Close() })
	now := time.Now()
	m.now = func() time.Time { return now }

	if m.PutManaged("mine", Managed{URL: url}) {
		t.Fatal("a managed server replaced a configured one")
	}
	m.RemoveManaged("mine")
	if _, ok := m.lookupServer("mine"); !ok {
		t.Fatal("RemoveManaged removed a configured server")
	}

	// A failed connect is not repeated on every turn.
	hits := 0
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer down.Close()
	m.PutManaged("gmail_test", Managed{URL: down.URL, Client: http.DefaultClient})
	m.Ensure(context.Background(), []string{"gmail_test"})
	first := hits
	if _, unavailable := m.Ensure(context.Background(), []string{"gmail_test"}); unavailable["gmail_test"] == "" || hits != first {
		t.Fatalf("unavailable %v, hits %d then %d", unavailable, first, hits)
	}
	now = now.Add(managedRetry)
	if m.Ensure(context.Background(), []string{"gmail_test"}); hits == first {
		t.Fatal("no retry after the wait")
	}

	m.PutManaged("gmail_test", Managed{URL: url, Client: http.DefaultClient})
	managedTool(t, m, reg)
	now = now.Add(time.Hour)
	m.ReapIdle()
	if got := m.Status([]string{"gmail_test"})[0].State; got != stateRunning {
		t.Fatalf("state after an idle hour = %s", got)
	}
	m.RemoveManaged("gmail_test")
	if len(m.ManagedServers()) != 0 {
		t.Fatal("still listed")
	}
}
