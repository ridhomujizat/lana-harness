package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/memoryagents"
)

func TestCodingAgentRoutes(t *testing.T) {
	s, cookie, csrf := newLoggedInSessionServer(t, newFakeKnowledgeBackend())
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }
	bin := at("lana")
	if err := os.WriteFile(bin, nil, 0700); err != nil {
		t.Fatal(err)
	}
	set := func(allowed bool) {
		s.SetAgentHook(AgentHookConfig{Binary: bin, Allowed: allowed, Folders: func() []AgentHookFolder {
			return []AgentHookFolder{{Dir: at("claude")}, {Dir: at("work"), Kind: AgentHookClaude}, {Dir: at("codex"), Kind: AgentHookCodex}}
		}})
		s.SetCodingAgents(CodingAgentsConfig{Binary: bin, Allowed: allowed, Agents: func() []memoryagents.Agent {
			return []memoryagents.Agent{
				{Reader: "claude", Found: true, Hooks: []string{at("claude/settings.json"), at("work/settings.json")}, MCP: at(".claude.json")},
				{Reader: "codex", Found: true, Hooks: []string{at("codex/hooks.json")}, MCP: at("codex/config.toml")},
				{Reader: "agy", MCP: at("agy.json")},
			}
		}})
	}
	call := func(method, path, body string, want int) string {
		t.Helper()
		rr := serveAuth(s, sessionTestRequest(method, path, body, cookie, csrf))
		if rr.Code != want {
			t.Fatalf("%s %s: %d %s", method, body, rr.Code, rr.Body)
		}
		var out struct {
			Agents []struct {
				ID, State, Error string
				Missing          []string
			}
		}
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		var got []string
		for _, a := range out.Agents {
			got = append(got, strings.TrimSpace(a.ID+"="+a.State+" "+strings.Join(a.Missing, "+")+a.Error))
		}
		return strings.Join(got, ", ")
	}
	const agents, hook = "/v1/coding-agents", "/v1/workbench/agent-hook"
	expect := func(got, want string) {
		t.Helper()
		if got != want {
			t.Fatalf("got  %s\nwant %s", got, want)
		}
	}

	set(false)
	call("PUT", agents, `{"id":"claude","install":true}`, http.StatusConflict)
	if _, err := os.Stat(at("claude")); err == nil {
		t.Fatal("a test daemon wrote the owner's settings")
	}
	set(true)
	expect(call("GET", agents, "", 200), "claude=none workbench+memory, codex=none workbench+memory, agy=absent")

	// Installing one agent leaves the others out, also on the next check of the
	// Workbench, which installs into every agent that is on.
	expect(call("PUT", agents, `{"id":"claude","install":true}`, 200), "claude=installed, codex=none workbench+memory, agy=absent")
	rr := serveAuth(s, sessionTestRequest("GET", hook, "", cookie, csrf))
	if a := decodeAgentHook(t, rr); a.State != "on" || a.NeedsInstall || len(a.Folders) != 2 {
		t.Fatalf("%+v", a)
	}
	if _, err := os.Stat(at("codex")); err == nil {
		t.Fatal("wrote an agent that the owner did not ask for")
	}

	// Without the memory part the agent needs an update.
	if err := os.Remove(at(".claude.json")); err != nil {
		t.Fatal(err)
	}
	expect(call("GET", agents, "", 200), "claude=outdated memory, codex=none workbench+memory, agy=absent")
	call("PUT", agents, `{"id":"codex","install":true}`, 200)
	expect(call("PUT", agents, `{"id":"claude","install":true}`, 200), "claude=installed, codex=installed, agy=absent")

	// Removing one agent keeps the other one. The last one turns the switch off.
	expect(call("PUT", agents, `{"id":"claude","install":false}`, 200), "claude=none workbench+memory, codex=installed, agy=absent")
	rr = serveAuth(s, sessionTestRequest("GET", hook, "", cookie, csrf))
	if a := decodeAgentHook(t, rr); a.State != "on" || len(a.Folders) != 1 {
		t.Fatalf("%+v", a)
	}
	expect(call("PUT", agents, `{"id":"codex","install":false}`, 200), "claude=none workbench+memory, codex=none workbench+memory, agy=absent")

	// The Workbench notice still installs its hooks into all of them.
	call("PUT", hook, `{"enabled":true}`, 200)
	expect(call("GET", agents, "", 200), "claude=outdated memory, codex=outdated memory, agy=absent")

	// A broken file is reported, and does not stop the other files.
	if err := os.WriteFile(at("work/settings.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := call("PUT", agents, `{"id":"claude","install":true}`, 200); !strings.Contains(got, "work: settings.json is not valid JSON") {
		t.Fatal(got)
	}
	if got := call("PUT", agents, `{"id":"agy","install":true}`, 200); !strings.HasSuffix(got, "agy=absent the agent is not on this laptop") {
		t.Fatal(got)
	}

	call("PUT", agents, `{"id":"claude"}`, 400)
	call("PUT", agents, `{"id":"vim","install":true}`, 404)
	rr = httptest.NewRecorder()
	s.Handler().ServeHTTP(rr, httptest.NewRequest("GET", "http://127.0.0.1:18300"+agents, nil))
	if rr.Code == 200 {
		t.Fatal("open without a sign-in")
	}
}
