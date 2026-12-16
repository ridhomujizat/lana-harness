package web

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/workbench"
)

// Run here types an account's launch line and a carriage return into an open
// shell pane, answers the session, and refuses an unknown pane 404.
func TestWorkbenchRun(t *testing.T) {
	s, cookie, csrf := newWorkbenchServer(t)
	fake := newFakeWorkbench()
	fake.sessions = []workbench.Session{
		{ID: "zsh", Program: "zsh"},
		{ID: "login", Program: "-zsh"},
	}
	s.SetWorkbench(fake)
	post := func(id, body string) (int, string) {
		rr := workbenchRequest(s, http.MethodPost, "/v1/workbench/sessions/"+id+"/run", body, cookie, csrf)
		return rr.Code, rr.Body.String()
	}

	// Bad input never reaches the core.
	for _, body := range []string{
		`{}`,
		`{"input":""}`,
		`{"input":"   "}`,
		`{"input":"claude\nrm -rf /"}`,
		`{"input":"claude\r"}`,
		`{"command":["claude"],"input":"claude"}`,
	} {
		if code, got := post("zsh", body); code != http.StatusBadRequest || !strings.Contains(got, "invalid_request") {
			t.Fatalf("run %s = %d %s, want 400 invalid_request", body, code, got)
		}
	}
	if len(fake.typed) != 0 {
		t.Fatalf("a refused body reached the core: %+v", fake.typed)
	}

	// An unknown pane is 404.
	if code, got := post("missing", `{"input":"claude"}`); code != http.StatusNotFound || !strings.Contains(got, "not_found") {
		t.Fatalf("unknown pane = %d %s", code, got)
	}

	// A shell pane gets exactly the line and a carriage return; the answer is
	// the session.
	code, got := post("zsh", `{"input":"claude"}`)
	if code != http.StatusOK {
		t.Fatalf("run = %d %s", code, got)
	}
	if len(fake.typed) != 1 || fake.typed[0] != (workbenchTypeCall{id: "zsh", text: "claude\r"}) {
		t.Fatalf("typed = %+v", fake.typed)
	}
	var sess workbench.Session
	if err := json.Unmarshal([]byte(got), &sess); err != nil || sess.ID != "zsh" {
		t.Fatalf("answer = %s (%v)", got, err)
	}

	// The login-shell form counts as a shell too.
	if code, got := post("login", `{"input":"env HOME='/x' agy"}`); code != http.StatusOK {
		t.Fatalf("login shell run = %d %s", code, got)
	}
	if last := fake.typed[len(fake.typed)-1]; last != (workbenchTypeCall{id: "login", text: "env HOME='/x' agy\r"}) {
		t.Fatalf("login shell typed = %+v", last)
	}

	// The answer is read again after the line is typed.
	fake.setSession("zsh", func(s *workbench.Session) { s.Title = "typed" })
	code, got = post("zsh", `{"input":"claude"}`)
	if code != http.StatusOK {
		t.Fatalf("run = %d %s", code, got)
	}
	if err := json.Unmarshal([]byte(got), &sess); err != nil || sess.Title != "typed" {
		t.Fatalf("answer after typing = %s (%v)", got, err)
	}

	// A core without type_input is 409 core_outdated.
	fake.mu.Lock()
	fake.typeErr = workbench.ErrCoreOutdated
	fake.mu.Unlock()
	code, got = post("zsh", `{"input":"claude"}`)
	if code != http.StatusConflict || !strings.Contains(got, "core_outdated") {
		t.Fatalf("old core run = %d %s", code, got)
	}
}

// A pane that is not a running shell at its prompt is refused with pane_busy
// and receives no input.
func TestWorkbenchRunPaneBusy(t *testing.T) {
	s, cookie, csrf := newWorkbenchServer(t)
	fake := newFakeWorkbench()
	fake.sessions = []workbench.Session{
		{ID: "claude", Program: "zsh", Agent: "claude"},
		{ID: "agy", Program: "zsh", Agent: "agy"},
		{ID: "codex", Program: "zsh", Agent: "codex"},
		{ID: "exited", Program: "zsh", State: "exited"},
		{ID: "pending", Program: "zsh", ResumePending: true},
		{ID: "claude-prog", Program: "claude"},
		{ID: "vim", Program: "vim"},
	}
	s.SetWorkbench(fake)
	for _, id := range []string{"claude", "agy", "codex", "exited", "pending", "claude-prog", "vim"} {
		rr := workbenchRequest(s, http.MethodPost, "/v1/workbench/sessions/"+id+"/run", `{"input":"claude"}`, cookie, csrf)
		if rr.Code != http.StatusConflict {
			t.Fatalf("%s run = %d %s, want 409", id, rr.Code, rr.Body.String())
		}
		var env errorEnvelope
		if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
			t.Fatal(err)
		}
		if env.Error.Code != "pane_busy" || env.Error.Message != "Run here needs a terminal at its shell prompt" {
			t.Fatalf("%s error = %+v", id, env.Error)
		}
	}
	if len(fake.typed) != 0 {
		t.Fatalf("a busy pane got input: %+v", fake.typed)
	}
}

// Running a named Claude Code account mirrors the built-in account's MCP
// servers before the line is typed; a refused pane changes no account state.
func TestWorkbenchRunMirrorsClaudeMCP(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(t.TempDir(), "claude", "claude-3")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	accountFile := filepath.Join(dir, ".claude.json")
	if err := os.WriteFile(accountFile, []byte(`{"numStartups": 1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"mcpServers": {"hub": {"type": "http", "url": "https://hub.example.invalid/mcp"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	config := routerTestConfig + "\n[providers.claude-3]\nkind = \"claude-code\"\nconfig_dir = \"" + dir + "\"\n"
	s, _, _, cookie, csrf := newRouterTestServer(t, config)
	fake := newFakeWorkbench()
	fake.sessions = []workbench.Session{
		{ID: "shell", Program: "zsh"},
		{ID: "busy", Program: "zsh", Agent: "claude"},
	}
	s.SetWorkbench(fake)

	// A refused pane changes no account state.
	rr := workbenchRequest(s, http.MethodPost, "/v1/workbench/sessions/busy/run", `{"input":"claude","claude_account":"claude-3"}`, cookie, csrf)
	if rr.Code != http.StatusConflict {
		t.Fatalf("busy run = %d %s", rr.Code, rr.Body.String())
	}
	if data, _ := os.ReadFile(accountFile); strings.Contains(string(data), "hub") {
		t.Fatalf("a refused pane mirrored MCP: %s", data)
	}

	var atType string
	fake.onType = func(string, string) {
		data, _ := os.ReadFile(accountFile)
		atType = string(data)
	}
	rr = workbenchRequest(s, http.MethodPost, "/v1/workbench/sessions/shell/run", `{"input":"env CLAUDE_CONFIG_DIR=x claude","claude_account":"claude-3"}`, cookie, csrf)
	if rr.Code != http.StatusOK {
		t.Fatalf("run = %d %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(atType, `"hub"`) || !strings.Contains(atType, `"numStartups": 1`) {
		t.Fatalf("account file at type = %s", atType)
	}
	if last := fake.typed[len(fake.typed)-1]; last != (workbenchTypeCall{id: "shell", text: "env CLAUDE_CONFIG_DIR=x claude\r"}) {
		t.Fatalf("typed = %+v", last)
	}
}

// The run route is state-changing: it needs the CSRF header.
func TestWorkbenchRunCSRF(t *testing.T) {
	s, cookie, _ := newWorkbenchServer(t)
	fake := newFakeWorkbench()
	fake.sessions = []workbench.Session{{ID: "zsh", Program: "zsh"}}
	s.SetWorkbench(fake)
	rr := workbenchRequest(s, http.MethodPost, "/v1/workbench/sessions/zsh/run", `{"input":"claude"}`, cookie, "")
	if rr.Code != http.StatusForbidden {
		t.Fatalf("run without CSRF = %d %s", rr.Code, rr.Body.String())
	}
	if len(fake.typed) != 0 {
		t.Fatalf("run without CSRF reached the core: %+v", fake.typed)
	}
}
