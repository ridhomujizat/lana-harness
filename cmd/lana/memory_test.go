package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/sharedmemory"
)

// Exercise cmdRun all the way to the outgoing model request. A library
// session would omit both the recalled context and the two tools.
func TestRunSharedMemory(t *testing.T) {
	home, ws := t.TempDir(), t.TempDir()
	t.Setenv("LANA_HOME", home)
	var saw atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if skipModelList(w, r) {
			return
		}
		body, _ := io.ReadAll(r.Body)
		s := string(body)
		if strings.Contains(s, "test-marker-951") && strings.Contains(s, "shared_memory_read") && strings.Contains(s, "shared_memory_write") {
			saw.Store(true)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	cfg := fmt.Sprintf(`[providers.local]
kind = "openai_compat"
base_url = %q
[agents.helper]
provider = "local"
model = "m"
workspace = %q
toolset = "custom"
tools = []
defer_tools = false
memory_capture = false
`, server.URL, ws)
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	readers := []string{"lana:helper"}
	if err := sharedmemory.Bind(home, ws, sharedmemory.Project{ID: "demo", Readers: readers, Writers: readers}); err != nil {
		t.Fatal(err)
	}
	c := sharedmemory.Client{Home: home, Workspace: ws, Reader: sharedmemory.Owner}
	if _, err := c.Write(sharedmemory.WriteInput{ID: "tunjung", Description: "test-marker-951"}); err != nil {
		t.Fatal(err)
	}
	out, code := captureStdout(t, func() int { return cmdRun([]string{"--agent", "helper", "--output", "json", "Tunjung"}) })
	if code != 0 || !saw.Load() {
		t.Fatalf("shared context or tools missing, exit %d, output %s", code, out)
	}
}

func TestMemoryHook(t *testing.T) {
	home, dir, ws := t.TempDir(), t.TempDir(), t.TempDir()
	config := fmt.Sprintf(`[{"workspaces":[%q],"directory":%q,"readers":["claude","codex","agy"]}]`, ws, dir)
	if err := os.WriteFile(filepath.Join(home, "shared-memory.json"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "graph.md"), []byte("---\ndescription: Use Pele\n---\nprivate"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ reader, input, key string }{
		{"claude", `{"cwd":%q,"hook_event_name":"UserPromptSubmit","prompt":"graph"}`, "additionalContext"},
		{"codex", `{"cwd":%q,"hook_event_name":"UserPromptSubmit","prompt":"graph"}`, "additionalContext"},
		{"agy", `{"cwd":%q,"hookEventName":"PreInvocation","invocationNum":0,"lastUserInput":"graph"}`, "injectSteps"},
		{"agy", `{"cwd":%q,"hookEventName":"PreInvocation","invocationNum":1,"lastUserInput":"graph"}`, ""},
		{"agy", `{"cwd":%q,"hookEventName":"PreInvocation","invocationNum":0,"workspacePaths":["a","b"],"lastUserInput":"graph"}`, ""},
		{"codex", `{"cwd":%q,"hook_event_name":"SessionStart","prompt":"graph"}`, ""},
		{"claude", `{"cwd":%q,`, ""},
	} {
		got, err := json.Marshal(memoryHook(strings.NewReader(fmt.Sprintf(tc.input, ws)), home, tc.reader))
		if err != nil {
			t.Fatal(err)
		}
		text := string(got)
		if tc.key == "" {
			if text != "{}" {
				t.Error(text)
			}
		} else if !strings.Contains(text, tc.key) || !strings.Contains(text, "Use Pele") || strings.Contains(text, "private") {
			t.Error(text)
		}
	}
}
