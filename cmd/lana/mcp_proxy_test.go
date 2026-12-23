package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMCPProxyProcess(t *testing.T) {
	if os.Getenv("LANA_TEST_PROXY") == "1" {
		setupTerminalLogging()
		os.Exit(run(os.Args[3:]))
	}
}

func startMCPProxy(t *testing.T, names ...string) *sdk.ClientSession {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, append([]string{"-test.run=^TestMCPProxyProcess$", "--", "mcp", "proxy"}, names...)...)
	cmd.Env = append(os.Environ(), "LANA_TEST_PROXY=1")
	cmd.Stderr = os.Stderr
	client := sdk.NewClient(&sdk.Implementation{Name: "harness", Version: "1"}, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	session, err := client.Connect(ctx, &sdk.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func TestMCPProxy(t *testing.T) {
	home := initHome(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	upstream := sdk.NewServer(&sdk.Implementation{Name: "remote", Version: "1"}, nil)
	upstream.AddTool(&sdk.Tool{Name: "echo", InputSchema: map[string]any{"type": "object"}},
		func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			return &sdk.CallToolResult{
				Content:           []sdk.Content{&sdk.ImageContent{MIMEType: "image/png", Data: []byte("png")}},
				StructuredContent: map[string]any{"source": "remote"},
			}, nil
		})
	handler := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return upstream }, &sdk.StreamableHTTPOptions{Stateless: true})
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer remote.Close()
	appendConfig(t, home, fmt.Sprintf(`
[mcp.local]
command = %q
env = { LANA_MCP_TEST_SERVER = "1" }
[mcp.remote]
url = %q
headers = { Authorization = "Bearer test" }
[mcp.broken]
command = "missing-lana-test-command"
`, exe, remote.URL))

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	client := startMCPProxy(t)
	list, err := client.ListTools(ctx, nil)
	if err != nil || len(list.Tools) != 2 || list.Tools[0].Name != "mcp__local__echo" || list.Tools[1].Name != "mcp__remote__echo" {
		t.Fatalf("list = %+v, err = %v", list, err)
	}
	if a := list.Tools[0].Annotations; a == nil || !a.ReadOnlyHint {
		t.Fatal("missing read-only hint")
	}
	local, err := client.CallTool(ctx, &sdk.CallToolParams{Name: "mcp__local__echo", Arguments: map[string]any{"text": "ok"}})
	if err != nil || local.IsError || local.Content[0].(*sdk.TextContent).Text != "ok" {
		t.Fatalf("local = %+v, err = %v", local, err)
	}
	result, err := client.CallTool(ctx, &sdk.CallToolParams{Name: "mcp__remote__echo"})
	if err != nil || result.IsError || string(result.Content[0].(*sdk.ImageContent).Data) != "png" || result.StructuredContent.(map[string]any)["source"] != "remote" {
		t.Fatalf("remote = %+v, err = %v", result, err)
	}

	limited := startMCPProxy(t, "local")
	list, err = limited.ListTools(ctx, nil)
	if err != nil || len(list.Tools) != 1 || list.Tools[0].Name != "mcp__local__echo" {
		t.Fatalf("limited list = %+v, err = %v", list, err)
	}
	if _, err := limited.CallTool(ctx, &sdk.CallToolParams{Name: "mcp__remote__echo"}); err == nil {
		t.Fatal("excluded server reachable")
	}
}

func TestMCPProxyUnknown(t *testing.T) {
	initHome(t)
	stderr, code := captureStderr(t, func() int { return cmdMCP([]string{"proxy", "unknown"}) })
	if code != 2 || !strings.Contains(stderr, "unknown MCP server") {
		t.Fatalf("exit = %d, stderr = %q", code, stderr)
	}
}

func TestMCPProxyCollision(t *testing.T) {
	home := initHome(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.b", "a_b"} {
		appendConfig(t, home, fmt.Sprintf("[mcp.%q]\ncommand = %q\nenv = { LANA_MCP_TEST_SERVER = \"1\" }\n", name, exe))
	}
	client := startMCPProxy(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	list, err := client.ListTools(ctx, nil)
	if err != nil || len(list.Tools) != 0 {
		t.Fatalf("ambiguous tools = %+v, err = %v", list, err)
	}
}
