package web

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// fakeCodexBackend is the Codex part of the fake router backend (spec 87).
type fakeCodexBackend struct {
	*fakeRouterBackend
	installed bool

	mu      sync.Mutex
	started []CodexAccountRef
	states  map[string]CodexSignInStatus
	forgot  []string
	status  CodexStatus
	usage   map[string]CodexAccountStatus
}

func (f *fakeCodexBackend) CodexInstalled(context.Context) bool { return f.installed }

func (f *fakeCodexBackend) CodexStatus(context.Context) (CodexStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	status := f.status
	status.Accounts = append([]CodexAccountStatus(nil), f.status.Accounts...)
	return status, nil
}

func (f *fakeCodexBackend) StartCodexSignIn(ref CodexAccountRef) (CodexSignInStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.states[ref.Name].State == CodexSignInRunning {
		return f.states[ref.Name], ErrCodexSignInRunning
	}
	f.started = append(f.started, ref)
	state := CodexSignInStatus{
		State: CodexSignInRunning,
		URL:   "https://auth.openai.com/codex/device",
		Code:  "ABCD-EFGH1",
	}
	f.states[ref.Name] = state
	return state, nil
}

func (f *fakeCodexBackend) CodexSignInState(name string) CodexSignInStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	if state, ok := f.states[name]; ok {
		return state
	}
	return CodexSignInStatus{State: CodexSignInIdle}
}

func (f *fakeCodexBackend) CancelCodexSignIn(name string) CodexSignInStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	state := f.states[name]
	if state.State == CodexSignInRunning {
		state = CodexSignInStatus{State: CodexSignInIdle}
		f.states[name] = state
	}
	if state.State == "" {
		state.State = CodexSignInIdle
	}
	return state
}

func (f *fakeCodexBackend) ForgetCodexAccount(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.forgot = append(f.forgot, name)
	delete(f.states, name)
}

func (f *fakeCodexBackend) RefreshCodexUsage(_ context.Context, ref CodexAccountRef) (CodexAccountStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if row, ok := f.usage[ref.Name]; ok {
		return row, nil
	}
	return CodexAccountStatus{Name: ref.Name, Home: ref.Home}, nil
}

// sandboxCodex keeps every Codex path inside a temporary folder: tests never
// read the real ~/.codex.
func sandboxCodex(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("LANA_SHARE_HISTORY", "")
}

func newCodexServer(t *testing.T, raw string) (*Server, *testLiveConfigStore, *fakeCodexBackend, *http.Cookie, string) {
	t.Helper()
	s, store, fake, cookie, csrf := newRouterTestServer(t, raw)
	cb := &fakeCodexBackend{fakeRouterBackend: fake, installed: true, states: map[string]CodexSignInStatus{}}
	s.SetRouterBackend(cb)
	return s, store, cb, cookie, csrf
}

// API: POST /v1/router/codex/accounts creates codex-2, then codex-3, with its
// folder (0700) and table; the label follows the agy rules.
func TestCodexAccountCreateAndLabel(t *testing.T) {
	sandboxCodex(t)
	s, store, _, cookie, csrf := newCodexServer(t, routerTestConfig)

	created := serveMCP(t, s, http.MethodPost, "/v1/router/codex/accounts", `{"label":"Work"}`, cookie, csrf)
	if created.code != http.StatusAccepted {
		t.Fatalf("create = %d %s", created.code, created.body)
	}
	var response codexAccountCreateResponse
	created.json(t, &response)
	home := filepath.Join(store.home, "codex", "codex-2")
	if response.Name != "codex-2" || response.Home != home || response.Label != "Work" ||
		response.Priority != codexAccountPoolPriority || !response.Pool || response.Windows == nil || response.Version == "" {
		t.Fatalf("response = %+v", response)
	}
	if info, err := os.Stat(home); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("home = %v %v", info, err)
	}
	if !strings.Contains(string(mustRead(t, store.path)), "[providers.codex-2]\nkind = 'codex'\nlabel = 'Work'\n") {
		t.Fatalf("config:\n%s", mustRead(t, store.path))
	}

	second := serveMCP(t, s, http.MethodPost, "/v1/router/codex/accounts", "", cookie, csrf)
	second.json(t, &response)
	if second.code != http.StatusAccepted || response.Name != "codex-3" {
		t.Fatalf("second = %d %+v", second.code, response)
	}

	for body, code := range map[string]int{
		`{"label":"` + strings.Repeat("x", 61) + `"}`: http.StatusUnprocessableEntity,
		`{"label":"a\nb"}`:                            http.StatusUnprocessableEntity,
		`{"name":"codex-9"}`:                          http.StatusBadRequest,
	} {
		if got := serveMCP(t, s, http.MethodPost, "/v1/router/codex/accounts", body, cookie, csrf); got.code != code {
			t.Fatalf("create %s = %d %s", body, got.code, got.body)
		}
	}
	// Writes need the CSRF token.
	if got := serveMCP(t, s, http.MethodPost, "/v1/router/codex/accounts", "", cookie, ""); got.code != http.StatusForbidden {
		t.Fatalf("no csrf = %d %s", got.code, got.body)
	}
}

// API: PUT …/label renames an account and the built-in one; both use the agy
// label rules.
func TestCodexAccountLabel(t *testing.T) {
	sandboxCodex(t)
	s, store, _, cookie, csrf := newCodexServer(t, routerTestConfig+`
[providers.codex-2]
kind = "codex"
priority = 30
`)
	path := "/v1/router/codex/accounts/codex-2/label"
	saved := serveMCP(t, s, http.MethodPut, path, `{"label":"  Second  ","expected_version":"`+configVersion(t, store)+`"}`, cookie, csrf)
	if saved.code != http.StatusOK || !strings.Contains(string(saved.body), `"label":"Second"`) {
		t.Fatalf("save = %d %s", saved.code, saved.body)
	}
	if !strings.Contains(string(mustRead(t, store.path)), "[providers.codex-2]\nkind = 'codex'\nlabel = 'Second'\npriority = 30\n") {
		t.Fatalf("config:\n%s", mustRead(t, store.path))
	}

	builtin := serveMCP(t, s, http.MethodPut, "/v1/router/codex/accounts/codex/label", `{"label":"Mine"}`, cookie, csrf)
	if builtin.code != http.StatusOK || !strings.Contains(string(mustRead(t, store.path)), "[providers.codex]\nkind = 'codex'\nlabel = 'Mine'\n") {
		t.Fatalf("built-in = %d %s\n%s", builtin.code, builtin.body, mustRead(t, store.path))
	}

	for body, code := range map[string]int{
		`{"label":"` + strings.Repeat("x", 61) + `"}`: http.StatusUnprocessableEntity,
		`{"label":"a\nb"}`:                            http.StatusUnprocessableEntity,
		`{}`:                                          http.StatusUnprocessableEntity,
		`{"label":"x","expected_version":"stale"}`: http.StatusConflict,
	} {
		if got := serveMCP(t, s, http.MethodPut, path, body, cookie, csrf); got.code != code {
			t.Fatalf("label %s = %d %s", body, got.code, got.body)
		}
	}
	if got := serveMCP(t, s, http.MethodPut, "/v1/router/codex/accounts/deepseek/label", `{"label":"x"}`, cookie, csrf); got.code != http.StatusNotFound {
		t.Fatalf("other kind = %d %s", got.code, got.body)
	}
}

// API: the built-in codex account cannot be deleted.
func TestCodexBuiltinDeleteRefused(t *testing.T) {
	sandboxCodex(t)
	s, store, _, cookie, csrf := newCodexServer(t, routerTestConfig)
	before := string(mustRead(t, store.path))
	got := serveMCP(t, s, http.MethodDelete, "/v1/providers/codex", `{"expected_version":"`+configVersion(t, store)+`"}`, cookie, csrf)
	if got.code != http.StatusConflict || !strings.Contains(string(got.body), "builtin") {
		t.Fatalf("delete built-in = %d %s", got.code, got.body)
	}
	if string(mustRead(t, store.path)) != before {
		t.Fatal("a refused delete changed the config")
	}
}

// REQ-CDX-001: PUT /v1/providers/{name} saves a Codex account's label,
// disabled, priority, and pool; the built-in account takes no home.
func TestCodexProviderPut(t *testing.T) {
	sandboxCodex(t)
	s, store, _, cookie, csrf := newCodexServer(t, routerTestConfig+`
[providers.codex-2]
kind = "codex"
`)
	saved := serveMCP(t, s, http.MethodPut, "/v1/providers/codex-2",
		`{"kind":"codex","label":"Work","disabled":true,"priority":5,"pool":false,"expected_version":"`+configVersion(t, store)+`"}`, cookie, csrf)
	if saved.code != http.StatusOK || !strings.Contains(string(saved.body), `"home":"`+filepath.Join(store.home, "codex", "codex-2")+`"`) {
		t.Fatalf("save = %d %s", saved.code, saved.body)
	}
	if !strings.Contains(string(mustRead(t, store.path)), "[providers.codex-2]\nkind = 'codex'\nlabel = 'Work'\ndisabled = true\npriority = 5\npool = false\n") {
		t.Fatalf("config:\n%s", mustRead(t, store.path))
	}
	builtin := serveMCP(t, s, http.MethodPut, "/v1/providers/codex",
		`{"kind":"codex","label":"Owner","priority":10,"expected_version":"`+configVersion(t, store)+`"}`, cookie, csrf)
	if builtin.code != http.StatusOK || !strings.Contains(string(mustRead(t, store.path)), "[providers.codex]\nkind = 'codex'\nlabel = 'Owner'\npriority = 10\n") {
		t.Fatalf("built-in = %d %s\n%s", builtin.code, builtin.body, mustRead(t, store.path))
	}
	for path, body := range map[string]string{
		"/v1/providers/codex":   `{"kind":"codex","home":"/tmp/x","expected_version":"v"}`,
		"/v1/providers/codex-2": `{"kind":"codex","api_key_env":"X","expected_version":"v"}`,
		"/v1/providers/codex-9": `{"kind":"codex","label":"` + strings.Repeat("y", 61) + `","expected_version":"v"}`,
	} {
		if got := serveMCP(t, s, http.MethodPut, path, body, cookie, csrf); got.code != http.StatusUnprocessableEntity {
			t.Fatalf("%s %s = %d %s", path, body, got.code, got.body)
		}
	}
}

// REQ-CDX-001: DELETE …?remove_folder=1 deletes a named account's folder only
// when it lies inside $LANA_HOME/codex/.
func TestCodexAccountRemoveFolder(t *testing.T) {
	sandboxCodex(t)
	s, store, cb, cookie, csrf := newCodexServer(t, routerTestConfig+`
[providers.codex-2]
kind = "codex"
`)
	home := filepath.Join(store.home, "codex", "codex-2")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "auth.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	removed := serveMCP(t, s, http.MethodDelete, "/v1/providers/codex-2?remove_folder=1", `{"expected_version":"`+configVersion(t, store)+`"}`, cookie, csrf)
	var response providerSaveResponse
	removed.json(t, &response)
	if removed.code != http.StatusOK || !response.FolderRemoved || response.Home != home {
		t.Fatalf("remove = %d %s", removed.code, removed.body)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatalf("home still there: %v", err)
	}
	if len(cb.forgot) != 1 || cb.forgot[0] != "codex-2" {
		t.Fatalf("forgot = %v", cb.forgot)
	}

	outside := t.TempDir()
	saved := serveMCP(t, s, http.MethodPut, "/v1/providers/codex-x",
		`{"kind":"codex","home":"`+outside+`","expected_version":"`+configVersion(t, store)+`"}`, cookie, csrf)
	if saved.code != http.StatusOK {
		t.Fatalf("save outside = %d %s", saved.code, saved.body)
	}
	refused := serveMCP(t, s, http.MethodDelete, "/v1/providers/codex-x?remove_folder=1", `{"expected_version":"`+configVersion(t, store)+`"}`, cookie, csrf)
	if refused.code != http.StatusConflict || !strings.Contains(string(refused.body), "folder_outside_home") {
		t.Fatalf("outside = %d %s", refused.code, refused.body)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("outside folder: %v", err)
	}
}

// REQ-PAF-006: PUT /v1/router/pool-order orders the Codex pool, the built-in
// account included, and marks the unpooled ones.
func TestCodexPoolOrder(t *testing.T) {
	sandboxCodex(t)
	s, store, _, cookie, csrf := newCodexServer(t, routerTestConfig+`
[providers.codex-2]
kind = "codex"
label = "Work"
`)
	saved := serveMCP(t, s, http.MethodPut, "/v1/router/pool-order",
		`{"runtime":"codex","order":["codex-2","codex"],"unpooled":[],"expected_version":"`+configVersion(t, store)+`"}`, cookie, csrf)
	if saved.code != http.StatusOK {
		t.Fatalf("order = %d %s", saved.code, saved.body)
	}
	config := string(mustRead(t, store.path))
	for _, want := range []string{
		"[providers.codex-2]\nkind = 'codex'\nlabel = 'Work'\npriority = 10\n",
		"[providers.codex]\nkind = 'codex'\npriority = 20\n",
	} {
		if !strings.Contains(config, want) {
			t.Fatalf("config lacks %q:\n%s", want, config)
		}
	}
	saved = serveMCP(t, s, http.MethodPut, "/v1/router/pool-order",
		`{"runtime":"codex","order":["codex"],"unpooled":["codex-2"]}`, cookie, csrf)
	if saved.code != http.StatusOK || !strings.Contains(string(mustRead(t, store.path)),
		"[providers.codex-2]\nkind = 'codex'\nlabel = 'Work'\npriority = 20\npool = false\n") {
		t.Fatalf("unpool = %d %s\n%s", saved.code, saved.body, mustRead(t, store.path))
	}
}

func TestCodexFolderRemovable(t *testing.T) {
	sandboxCodex(t)
	s, store, _, _, _ := newCodexServer(t, routerTestConfig)
	root := filepath.Join(store.home, "codex")
	cases := map[string]bool{
		filepath.Join(root, "codex-2"):           true,
		root:                                     false,
		filepath.Join(root, "..", "x"):           false,
		filepath.Join(store.home, "codexX", "y"): false,
		"relative/codex-2":                       false,
		"":                                       false,
		filepath.Join(t.TempDir(), "codex", "a-2"): false,
	}
	for dir, want := range cases {
		if got := s.codexFolderRemovable(dir); got != want {
			t.Errorf("removable(%q) = %v, want %v", dir, got, want)
		}
	}
}

// API: GET /v1/router/codex lists the built-in account first, decorates
// labels from config.toml, and never answers a token or an account id.
func TestCodexStatus(t *testing.T) {
	sandboxCodex(t)
	s, _, cb, cookie, csrf := newCodexServer(t, routerTestConfig+`
[providers.codex-2]
kind = "codex"
label = "Work"
`)
	cb.status = CodexStatus{Accounts: []CodexAccountStatus{
		{Name: "codex-2", SignedIn: true, Email: "second@example.com", Plan: "plus", Priority: 10, Pool: true},
		{Name: "codex", Builtin: true, Priority: 20, Pool: true},
	}}
	got := serveMCP(t, s, http.MethodGet, "/v1/router/codex", "", cookie, csrf)
	if got.code != http.StatusOK {
		t.Fatalf("status = %d %s", got.code, got.body)
	}
	var body CodexStatus
	got.json(t, &body)
	if !body.Installed || len(body.Accounts) != 2 {
		t.Fatalf("body = %s", got.body)
	}
	builtin, work := body.Accounts[0], body.Accounts[1]
	if !builtin.Builtin || builtin.Name != "codex" || builtin.Windows == nil {
		t.Fatalf("built-in = %+v", builtin)
	}
	if work.Name != "codex-2" || work.Label != "Work" || work.Email != "second@example.com" || work.Plan != "plus" || work.Windows == nil {
		t.Fatalf("codex-2 = %+v", work)
	}
	for _, bad := range []string{"access_token", "refresh_token", "id_token", "account_id", "second-secret"} {
		if strings.Contains(string(got.body), bad) {
			t.Fatalf("body contains %q: %s", bad, got.body)
		}
	}
}

// API: the sign-in routes start, poll, and cancel a sign-in; the built-in
// account signs in too.
func TestCodexSignInEndpoints(t *testing.T) {
	sandboxCodex(t)
	s, store, cb, cookie, csrf := newCodexServer(t, routerTestConfig+`
[providers.codex-2]
kind = "codex"
`)
	base := "/v1/router/codex/accounts/codex-2/sign-in"
	started := serveMCP(t, s, http.MethodPost, base, "", cookie, csrf)
	if started.code != http.StatusAccepted || !strings.Contains(string(started.body), `"state":"running"`) {
		t.Fatalf("start = %d %s", started.code, started.body)
	}
	if len(cb.started) != 1 || cb.started[0] != (CodexAccountRef{Name: "codex-2", Home: filepath.Join(store.home, "codex", "codex-2")}) {
		t.Fatalf("started = %+v", cb.started)
	}
	busy := serveMCP(t, s, http.MethodPost, base, "", cookie, csrf)
	if busy.code != http.StatusConflict || !strings.Contains(string(busy.body), "sign_in_running") {
		t.Fatalf("second start = %d %s", busy.code, busy.body)
	}
	polled := serveMCP(t, s, http.MethodGet, base, "", cookie, csrf)
	if polled.code != http.StatusOK || !strings.Contains(string(polled.body), `"url":"https://auth.openai.com/codex/device"`) ||
		!strings.Contains(string(polled.body), `"code":"ABCD-EFGH1"`) {
		t.Fatalf("poll = %d %s", polled.code, polled.body)
	}
	cancelled := serveMCP(t, s, http.MethodDelete, base, "", cookie, csrf)
	if cancelled.code != http.StatusOK || !strings.Contains(string(cancelled.body), `"state":"idle"`) {
		t.Fatalf("cancel = %d %s", cancelled.code, cancelled.body)
	}

	builtin := serveMCP(t, s, http.MethodPost, "/v1/router/codex/accounts/codex/sign-in", "", cookie, csrf)
	if builtin.code != http.StatusAccepted || len(cb.started) != 2 || cb.started[1].Name != "codex" ||
		cb.started[1].Home != os.Getenv("CODEX_HOME") {
		t.Fatalf("built-in = %d %s (%+v)", builtin.code, builtin.body, cb.started)
	}
	if got := serveMCP(t, s, http.MethodGet, "/v1/router/codex/accounts/nobody/sign-in", "", cookie, csrf); got.code != http.StatusNotFound {
		t.Fatalf("unknown = %d %s", got.code, got.body)
	}
}

// REQ-CDX-007: POST …/usage refreshes through the backend and answers the row.
func TestCodexUsageRefresh(t *testing.T) {
	sandboxCodex(t)
	s, _, cb, cookie, csrf := newCodexServer(t, routerTestConfig+`
[providers.codex-2]
kind = "codex"
`)
	used := 42.0
	cb.usage = map[string]CodexAccountStatus{
		"codex-2": {Name: "codex-2", SignedIn: true, Windows: []CodexWindow{{Label: "5h", UsedPercent: &used}}},
	}
	got := serveMCP(t, s, http.MethodPost, "/v1/router/codex/accounts/codex-2/usage", "", cookie, csrf)
	if got.code != http.StatusOK || !strings.Contains(string(got.body), `"label":"5h"`) || !strings.Contains(string(got.body), `"used_percent":42`) {
		t.Fatalf("usage = %d %s", got.code, got.body)
	}
}

// REQ-CDX-009: Codex models appear in the ChatGPT picker group; the built-in
// account's models are listed when codex is installed or its auth.json exists,
// a named account's only when it is signed in.
func TestRouterCodexChoices(t *testing.T) {
	sandboxCodex(t)
	builtinModels := RouterModelList{Provider: "codex", Models: []RouterModel{
		{ID: "gpt-6.2-sol", Address: "codex/gpt-6.2-sol", Name: "ChatGPT · GPT-6.2 Sol", Source: "provider",
			Efforts: []string{"low", "medium", "high"}, DefaultEffort: "medium"},
	}}
	work := RouterModelList{Provider: "codex-2", Models: []RouterModel{
		{ID: "gpt-6.2-astra", Address: "codex-2/gpt-6.2-astra", Name: "ChatGPT · GPT-6.2 Astra", Source: "provider"},
	}}
	choices := func(t *testing.T, installed, builtinSignedIn, namedSignedIn bool) []routerChoiceJSON {
		t.Helper()
		s, _, cb, cookie, csrf := newCodexServer(t, routerTestConfig+`
[providers.codex-2]
kind = "codex"
`)
		cb.installed = installed
		cb.status = CodexStatus{Accounts: []CodexAccountStatus{
			{Name: "codex", Builtin: true, SignedIn: builtinSignedIn},
			{Name: "codex-2", SignedIn: namedSignedIn},
		}}
		cb.lists["codex"] = builtinModels
		cb.lists["codex-2"] = work
		response := serveMCP(t, s, http.MethodGet, "/v1/router", "", cookie, csrf)
		if response.code != http.StatusOK {
			t.Fatalf("status = %d %s", response.code, response.body)
		}
		var body routerOverviewResponse
		response.json(t, &body)
		var out []routerChoiceJSON
		for _, choice := range body.Choices {
			if choice.Group == codexChoiceGroup {
				out = append(out, choice)
			}
		}
		return out
	}

	both := choices(t, true, true, true)
	if len(both) != 2 || both[0].Value != "codex/gpt-6.2-sol" || both[0].Label != "ChatGPT · GPT-6.2 Sol" ||
		strings.Join(both[0].Efforts, ",") != "low,medium,high" || both[0].DefaultEffort != "medium" ||
		both[1].Value != "codex-2/gpt-6.2-astra" {
		t.Fatalf("both = %+v", both)
	}
	installedOnly := choices(t, true, false, false)
	if len(installedOnly) != 1 || installedOnly[0].Value != "codex/gpt-6.2-sol" {
		t.Fatalf("installed only = %+v", installedOnly)
	}
	namedOnly := choices(t, false, false, true)
	if len(namedOnly) != 1 || namedOnly[0].Value != "codex-2/gpt-6.2-astra" {
		t.Fatalf("named only = %+v", namedOnly)
	}
	if none := choices(t, false, false, false); len(none) != 0 {
		t.Fatalf("none = %+v", none)
	}
}
