package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/ridhomujizat/lana-harness/internal/sharedmemory"
)

func TestMemoryInstructions(t *testing.T) {
	if got := memoryInstructions(false); got != "" {
		t.Fatalf("unbound instructions: %q", got)
	}
	got := memoryInstructions(true)
	if got == "" || !strings.Contains(got, "shared_memory_read") {
		t.Fatalf("bound instructions: %q", got)
	}
	if n := strings.Count(got, "."); n > 3 {
		t.Fatalf("instructions have %d sentences: %q", n, got)
	}
}

func TestMemoryMCP(t *testing.T) {
	home, ws := t.TempDir(), t.TempDir()
	if err := sharedmemory.Bind(home, ws, sharedmemory.Project{ID: "test", Readers: []string{"claude", "codex", "agy"}, Writers: []string{"claude", "codex"}}); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	connect := func(dir, name string, want int) *sdk.ClientSession {
		t.Helper()
		cmd := exec.Command(exe, "-test.run=^TestMCPProxyProcess$", "--", "memory", "mcp", name)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "LANA_TEST_PROXY=1", "LANA_HOME="+home)
		cmd.Stderr = os.Stderr
		client := sdk.NewClient(&sdk.Implementation{Name: name, Version: "1"}, nil)
		s, err := client.Connect(ctx, &sdk.CommandTransport{Command: cmd}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		list, err := s.ListTools(ctx, nil)
		if err != nil || len(list.Tools) != want {
			t.Fatalf("%s tools %v err %v", name, list, err)
		}
		return s
	}
	claude, codex, agy := connect(ws, "claude", 2), connect(ws, "codex", 2), connect(ws, "agy", 1)
	connect(t.TempDir(), "codex", 0)
	call := func(s *sdk.ClientSession, name string, args map[string]any, wantErr bool) string {
		t.Helper()
		r, err := s.CallTool(ctx, &sdk.CallToolParams{Name: "shared_memory_" + name, Arguments: args})
		if err != nil || r.IsError != wantErr {
			t.Fatalf("call %s result %v error %v", name, r, err)
		}
		return r.Content[0].(*sdk.TextContent).Text
	}
	call(claude, "write", map[string]any{"id": "branch", "description": "base on development"}, false)
	read := call(codex, "read", map[string]any{"id": "branch"}, false)
	if !strings.Contains(read, "base on development") {
		t.Fatal(read)
	}
	update := map[string]any{"id": "branch", "description": "base on main", "revision": strings.Fields(read)[2]}
	call(codex, "write", update, false)
	call(claude, "write", update, true)
	if got := call(agy, "read", map[string]any{"query": "branch"}, false); !strings.Contains(got, "base on main") {
		t.Fatal(got)
	}
	if err := os.Remove(filepath.Join(home, "shared-memory.json")); err != nil {
		t.Fatal(err)
	}
	call(codex, "read", map[string]any{"id": "branch"}, true)
}
