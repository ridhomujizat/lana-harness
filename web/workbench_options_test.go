package web

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// workbenchOptionsBackend is a RouterBackend that also supplies the Claude
// Code, Codex and Antigravity status parts of the options handler.
type workbenchOptionsBackend struct {
	*fakeRouterBackend
	claudeInstalled bool
	claudeStatus    ClaudeAgentStatus
	codexInstalled  bool
	codexStatus     CodexStatus
	agyInstalled    bool
	agyStatus       AntigravityStatus
}

func (b *workbenchOptionsBackend) ClaudeCodeInstalled(context.Context) bool { return b.claudeInstalled }

func (b *workbenchOptionsBackend) ClaudeAgentStatus(context.Context) (ClaudeAgentStatus, error) {
	return b.claudeStatus, nil
}

func (b *workbenchOptionsBackend) CodexInstalled(context.Context) bool { return b.codexInstalled }

func (b *workbenchOptionsBackend) CodexStatus(context.Context) (CodexStatus, error) {
	return b.codexStatus, nil
}

func (b *workbenchOptionsBackend) StartCodexSignIn(CodexAccountRef) (CodexSignInStatus, error) {
	return CodexSignInStatus{State: CodexSignInIdle}, nil
}

func (b *workbenchOptionsBackend) CodexSignInState(string) CodexSignInStatus {
	return CodexSignInStatus{State: CodexSignInIdle}
}

func (b *workbenchOptionsBackend) CancelCodexSignIn(string) CodexSignInStatus {
	return CodexSignInStatus{State: CodexSignInIdle}
}

func (b *workbenchOptionsBackend) ForgetCodexAccount(string) {}

func (b *workbenchOptionsBackend) RefreshCodexUsage(context.Context, CodexAccountRef) (CodexAccountStatus, error) {
	return CodexAccountStatus{}, nil
}

func (b *workbenchOptionsBackend) AntigravityInstalled(context.Context) bool {
	return b.agyInstalled
}

func (b *workbenchOptionsBackend) AntigravityStatus(context.Context) (AntigravityStatus, error) {
	return b.agyStatus, nil
}

func (b *workbenchOptionsBackend) StartAntigravitySignIn(AntigravityAccountRef) (AntigravitySignInStatus, error) {
	return AntigravitySignInStatus{State: AntigravitySignInIdle}, nil
}

func (b *workbenchOptionsBackend) AntigravitySignInState(string) AntigravitySignInStatus {
	return AntigravitySignInStatus{State: AntigravitySignInIdle}
}

func (b *workbenchOptionsBackend) SubmitAntigravityCode(string, string) (AntigravitySignInStatus, error) {
	return AntigravitySignInStatus{State: AntigravitySignInIdle}, nil
}

func (b *workbenchOptionsBackend) CancelAntigravitySignIn(string) AntigravitySignInStatus {
	return AntigravitySignInStatus{State: AntigravitySignInIdle}
}

func (b *workbenchOptionsBackend) ForgetAntigravityAccount(string) {}

func clearWorkbenchOptionEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		"DEEPSEEK_API_KEY", "COMMAND_CODE_API_KEY", "ANTHROPIC_API_KEY", "ANTHROPIC_OAUTH_TOKEN",
		"OPENAI_API_KEY", "GEMINI_API_KEY", "OPENROUTER_API_KEY", "GROQ_API_KEY", "XAI_API_KEY",
		"CODEX_HOME",
	} {
		t.Setenv(name, "")
	}
}

func writeWorkbenchTestBins(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"cmd", "omp", "dsh"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func requestWorkbenchOptions(t *testing.T, s *Server, cookie *http.Cookie) workbenchOptionsResponse {
	t.Helper()
	response := serveMCP(t, s, http.MethodGet, "/v1/agents/workbench-options", "", cookie, "")
	if response.code != http.StatusOK {
		t.Fatalf("GET /v1/agents/workbench-options status = %d, body = %q", response.code, response.body)
	}
	var body workbenchOptionsResponse
	response.json(t, &body)
	return body
}

func workbenchOptionByID(t *testing.T, body workbenchOptionsResponse, id string) workbenchOptionAgent {
	t.Helper()
	for _, row := range body.Agents {
		if row.ID == id {
			return row
		}
	}
	t.Fatalf("coding agent %q is not in the options: %+v", id, body.Agents)
	return workbenchOptionAgent{}
}

// TestWorkbenchOptionsShape covers API-WBA-002: the six coding agents, their
// permission modes (with needs_full_auto), fixed account text and limits.
func TestWorkbenchOptionsShape(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	clearWorkbenchOptionEnv(t)

	store := newTestConfigStore(t, "[agents.coder]\nmodel = \"m\"\n", 0o600, ConfigSettings{})
	s, cookie, _ := newConfigTestServer(t, store)
	body := requestWorkbenchOptions(t, s, cookie)

	wantOrder := []string{"claude-code", "codex", "antigravity", "command-code", "omp", "dsh"}
	if len(body.Agents) != len(wantOrder) {
		t.Fatalf("agents = %d, want %d: %+v", len(body.Agents), len(wantOrder), body.Agents)
	}
	for i, id := range wantOrder {
		if body.Agents[i].ID != id {
			t.Fatalf("agents[%d].id = %q, want %q", i, body.Agents[i].ID, id)
		}
	}
	wantNames := map[string]string{
		"claude-code": "Claude Code", "codex": "Codex", "antigravity": "Antigravity",
		"command-code": "Command Code", "omp": "OMP", "dsh": "dsh",
	}
	wantFixed := map[string]string{
		"command-code": "Own sign-in", "dsh": "API key",
	}
	wantPermissions := map[string]map[string]bool{
		"claude-code": {
			"ask": false, "accept-edits": false, "plan": false, "auto": true, "bypass": true,
		},
		"codex": {
			"workspace": false, "read-only": false, "workspace-never": true, "bypass": true,
		},
		"antigravity": {
			"accept-edits": false, "plan": false, "auto": true, "bypass": true,
		},
		"command-code": {
			"ask": false, "accept-edits": false, "plan": false, "dont-ask": true, "yolo": true,
		},
		"omp": {
			"ask-to-run": false, "ask": false, "yolo": true,
		},
		"dsh": {"ask": false},
	}
	validReady := map[string]bool{
		"signed_in": true, "signed_out": true, "key_set": true, "key_missing": true, "unknown": true,
	}
	for _, row := range body.Agents {
		if row.Name != wantNames[row.ID] {
			t.Fatalf("%s name = %q, want %q", row.ID, row.Name, wantNames[row.ID])
		}
		if !validReady[row.Ready] {
			t.Fatalf("%s ready = %q", row.ID, row.Ready)
		}
		if row.Accounts == nil || row.Models == nil || row.Permissions == nil || row.Limits == nil {
			t.Fatalf("%s has a nil list: %+v", row.ID, row)
		}
		if row.Fixed.Account != wantFixed[row.ID] {
			t.Fatalf("%s fixed.account = %q, want %q", row.ID, row.Fixed.Account, wantFixed[row.ID])
		}
		gotPermissions := map[string]bool{}
		for _, permission := range row.Permissions {
			if permission.ID == "" || permission.Label == "" {
				t.Fatalf("%s permission = %+v", row.ID, permission)
			}
			gotPermissions[permission.ID] = permission.NeedsFullAuto
		}
		if !reflect.DeepEqual(gotPermissions, wantPermissions[row.ID]) {
			t.Fatalf("%s permissions = %v, want %v", row.ID, gotPermissions, wantPermissions[row.ID])
		}
	}
	wantLimitText := map[string][]string{
		"command-code": {"own sign-in", "terminal"},
		"omp":          {"terminal"},
		"dsh":          {"simple view", "asks in text", "API key", "always asks", "Images"},
	}
	for id, phrases := range wantLimitText {
		row := workbenchOptionByID(t, body, id)
		if len(row.Limits) == 0 {
			t.Fatalf("%s limits are empty", id)
		}
		joined := strings.Join(row.Limits, " ")
		for _, phrase := range phrases {
			if !strings.Contains(joined, phrase) {
				t.Fatalf("%s limits = %v, want phrase %q", id, row.Limits, phrase)
			}
		}
	}
	for _, id := range []string{"claude-code", "codex", "antigravity"} {
		if row := workbenchOptionByID(t, body, id); len(row.Limits) != 0 {
			t.Fatalf("%s limits = %v, want none", id, row.Limits)
		}
	}
	// Claude Code lists its model aliases (API-WBA-002 example: opus/Opus).
	claude := workbenchOptionByID(t, body, "claude-code")
	opus := false
	for _, model := range claude.Models {
		if model.ID == "opus" && model.Label == "Opus" {
			opus = true
		}
	}
	if !opus {
		t.Fatalf("claude-code models = %+v, want opus/Opus", claude.Models)
	}
}

// TestWorkbenchOptionsAccountsAndReady covers API-WBA-002 with configured
// accounts and live backend state.
func TestWorkbenchOptionsAccountsAndReady(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", writeWorkbenchTestBins(t))
	clearWorkbenchOptionEnv(t)
	t.Setenv("DEEPSEEK_API_KEY", "sk-test")

	const raw = `[providers.main]
kind = "claude-code"
label = "Main"

[providers.work-claude]
kind = "claude-code"
disabled = true

[providers.work]
kind = "codex"
label = "Work"

[providers.agy-2]
kind = "antigravity"
label = "Agy"

[router]
claude_code_models = ["my-model"]

[agents.coder]
model = "m"
`
	store := newTestConfigStore(t, raw, 0o600, ConfigSettings{})
	s, cookie, _ := newConfigTestServer(t, store)
	backend := &workbenchOptionsBackend{
		fakeRouterBackend: &fakeRouterBackend{},
		claudeInstalled:   true,
		claudeStatus: ClaudeAgentStatus{
			LoggedIn: true,
			Accounts: []ClaudeCodeAccountStatus{{Name: "claude-code", Builtin: true, LoggedIn: true}},
		},
		codexInstalled: true,
		codexStatus: CodexStatus{Installed: true, Accounts: []CodexAccountStatus{
			{Name: "codex", Builtin: true, SignedIn: false},
			{Name: "work", SignedIn: true},
		}},
		agyInstalled: true,
		agyStatus: AntigravityStatus{Installed: true, Accounts: []AntigravityAccountStatus{
			{Name: "antigravity", Builtin: true, SignedIn: true},
		}},
	}
	s.SetRouterBackend(backend)
	writeFileAt(t, filepath.Join(home, ".commandcode", "auth.json"), `{"token":"x"}`)
	if err := os.MkdirAll(filepath.Join(home, ".omp", "profiles", "work"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFileAt(t, filepath.Join(home, ".omp", "agent", "agent.db"), "sqlite")
	writeFileAt(t, filepath.Join(home, ".omp", "agent", "config.yml"), "theme: dark\n")

	body := requestWorkbenchOptions(t, s, cookie)
	assertChoices := func(id string, want []workbenchOptionChoice, got []workbenchOptionChoice) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s accounts = %+v, want %+v", id, got, want)
		}
	}
	assertChoices("claude-code", []workbenchOptionChoice{{ID: "main", Label: "Main"}}, workbenchOptionByID(t, body, "claude-code").Accounts)
	assertChoices("codex", []workbenchOptionChoice{{ID: "work", Label: "Work"}}, workbenchOptionByID(t, body, "codex").Accounts)
	assertChoices("antigravity", []workbenchOptionChoice{{ID: "agy-2", Label: "Agy"}}, workbenchOptionByID(t, body, "antigravity").Accounts)
	assertChoices("omp", []workbenchOptionChoice{{ID: "work", Label: "work"}}, workbenchOptionByID(t, body, "omp").Accounts)
	assertChoices("command-code", []workbenchOptionChoice{}, workbenchOptionByID(t, body, "command-code").Accounts)
	assertChoices("dsh", []workbenchOptionChoice{}, workbenchOptionByID(t, body, "dsh").Accounts)

	wantReady := map[string]string{
		"claude-code": "signed_in", "codex": "signed_in", "antigravity": "signed_in",
		"command-code": "signed_in", "omp": "signed_in", "dsh": "key_set",
	}
	for id, want := range wantReady {
		row := workbenchOptionByID(t, body, id)
		if row.Ready != want {
			t.Fatalf("%s ready = %q, want %q", id, row.Ready, want)
		}
		if !row.Installed {
			t.Fatalf("%s installed = false, want true", id)
		}
	}
	models := workbenchOptionByID(t, body, "claude-code").Models
	hasOpus, hasCustom := false, false
	for _, model := range models {
		switch model.ID {
		case "opus":
			hasOpus = true
		case "my-model":
			hasCustom = true
		}
	}
	if !hasOpus || !hasCustom {
		t.Fatalf("claude-code models = %+v", models)
	}
	if codexModels := workbenchOptionByID(t, body, "codex").Models; len(codexModels) == 0 {
		t.Fatal("codex models are empty")
	}
}

// TestWorkbenchOptionsSignedOutStates covers the signed_out and key_missing
// readiness values.
func TestWorkbenchOptionsSignedOutStates(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	clearWorkbenchOptionEnv(t)
	store := newTestConfigStore(t, "[agents.coder]\nmodel = \"m\"\n", 0o600, ConfigSettings{})
	s, cookie, _ := newConfigTestServer(t, store)
	backend := &workbenchOptionsBackend{
		fakeRouterBackend: &fakeRouterBackend{},
		claudeInstalled:   true,
		claudeStatus:      ClaudeAgentStatus{LoggedIn: false},
		codexInstalled:    true,
		codexStatus: CodexStatus{Installed: true, Accounts: []CodexAccountStatus{
			{Name: "codex", Builtin: true, SignedIn: false},
		}},
		agyInstalled: true,
		agyStatus: AntigravityStatus{Installed: true, Accounts: []AntigravityAccountStatus{
			{Name: "antigravity", Builtin: true, SignedIn: false},
		}},
	}
	s.SetRouterBackend(backend)
	body := requestWorkbenchOptions(t, s, cookie)
	want := map[string]string{
		"claude-code": "signed_out", "codex": "signed_out", "antigravity": "signed_out",
		"command-code": "signed_out", "omp": "signed_out", "dsh": "key_missing",
	}
	for id, ready := range want {
		row := workbenchOptionByID(t, body, id)
		if row.Ready != ready {
			t.Fatalf("%s ready = %q, want %q", id, row.Ready, ready)
		}
	}
}

// TestWorkbenchOptionsWithoutBackend covers the route with no router/account
// port: it still answers the six rows with unknown readiness.
func TestWorkbenchOptionsWithoutBackend(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	clearWorkbenchOptionEnv(t)
	store := newTestConfigStore(t, "", 0o600, ConfigSettings{})
	s, cookie, _ := newConfigTestServer(t, store)
	body := requestWorkbenchOptions(t, s, cookie)
	if len(body.Agents) != 6 {
		t.Fatalf("agents = %d, want 6", len(body.Agents))
	}
	wantReady := map[string]string{
		"claude-code": "unknown", "codex": "unknown", "antigravity": "unknown",
		"command-code": "signed_out", "omp": "signed_out", "dsh": "key_missing",
	}
	for _, row := range body.Agents {
		if row.Ready != wantReady[row.ID] {
			t.Fatalf("%s ready = %q, want %q", row.ID, row.Ready, wantReady[row.ID])
		}
		if row.Installed {
			t.Fatalf("%s installed = true without a binary or backend", row.ID)
		}
	}
}

// TestWorkbenchOptionsNeedsSignIn covers that the route uses the normal web
// sign-in.
func TestWorkbenchOptionsNeedsSignIn(t *testing.T) {
	store := newTestConfigStore(t, "", 0o600, ConfigSettings{})
	s, _, _ := newConfigTestServer(t, store)
	req := authRequest(http.MethodGet, "/v1/agents/workbench-options", "")
	rr := serveAuth(s, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rr.Code)
	}
}

func writeFileAt(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
