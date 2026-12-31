package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/config"
	"github.com/ridhomujizat/lana-harness/core"
)

// workbenchConfigStore is the testConfigStore with ConfigSettings read from
// the saved file, like the daemon's GET /v1/config view.
type workbenchConfigStore struct {
	*testConfigStore
}

func (s *workbenchConfigStore) ConfigSettings(ctx context.Context) (ConfigSettings, error) {
	result, err := config.Load(ctx, config.Options{Home: s.home})
	if err != nil {
		return ConfigSettings{}, err
	}
	settings := ConfigSettings{Agents: map[string]ConfigAgent{}}
	for name, agent := range result.Config.Agents {
		var wb *core.WorkbenchConfig
		if agent.Workbench != nil {
			copy := agent.Workbench.Normalized()
			wb = &copy
		}
		settings.Agents[name] = ConfigAgent{Workbench: wb}
	}
	return settings, nil
}

func newWorkbenchAgentServer(t *testing.T, raw string) (*Server, *workbenchConfigStore, *http.Cookie, string) {
	t.Helper()
	store := &workbenchConfigStore{testConfigStore: newTestConfigStore(t, raw, 0o600, ConfigSettings{})}
	token := authTokenFor(t, store.home)
	s := newAuthServer(t, store.home, io.Discard)
	s.SetConfigStore(store)
	cookie, csrf := loginAndSession(t, s, token)
	return s, store, cookie, csrf
}

func workbenchAgentVersion(t *testing.T, store *workbenchConfigStore) string {
	t.Helper()
	file, err := store.ConfigFile(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return file.Version
}

func workbenchPutBody(t *testing.T, expected string, workbench any) string {
	t.Helper()
	payload := map[string]any{"expected_version": expected, "workbench": workbench}
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// TestWorkbenchConfigRoundTrip covers API-WBA-001, AC-WBA-001: PUT
// /v1/agents/{name} accepts workbench, stores [agents.<name>.workbench], GET
// /v1/config returns the same object, and a request without workbench leaves it
// unchanged.
func TestWorkbenchConfigRoundTrip(t *testing.T) {
	const raw = "[agents.coder]\nmodel = \"m\"\n"
	s, store, cookie, csrf := newWorkbenchAgentServer(t, raw)
	folder := t.TempDir()
	want := core.WorkbenchConfig{
		Enabled:   true,
		MaxAgents: 5,
		Answers:   core.WorkbenchAnswersFullAuto,
		Folders:   []string{folder},
		Agents: []core.WorkbenchAgentConfig{
			{ID: "claude-code", Account: "main", Model: "opus", Permission: "bypass"},
			{ID: "command-code", Account: "", Model: "", Permission: "yolo"},
		},
	}

	response := serveMCP(t, s, http.MethodPut, "/v1/agents/coder",
		workbenchPutBody(t, workbenchAgentVersion(t, store), want), cookie, csrf)
	if response.code != http.StatusOK {
		t.Fatalf("PUT status = %d, body = %q", response.code, response.body)
	}
	var saved putAgentResponse
	response.json(t, &saved)

	data, err := os.ReadFile(store.path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, wantText := range []string{
		"[agents.coder.workbench]",
		"max_agents = 5",
		"[[agents.coder.workbench.agents]]",
		"id = 'claude-code'",
		"account = 'main'",
		"model = 'opus'",
		"permission = 'bypass'",
	} {
		if !strings.Contains(text, wantText) {
			t.Fatalf("config.toml missing %q:\n%s", wantText, text)
		}
	}

	// GET /v1/config returns the same workbench object.
	getConfig := serveMCP(t, s, http.MethodGet, "/v1/config", "", cookie, "")
	if getConfig.code != http.StatusOK {
		t.Fatalf("GET /v1/config status = %d, body = %q", getConfig.code, getConfig.body)
	}
	var body struct {
		Settings struct {
			Agents map[string]struct {
				Workbench *core.WorkbenchConfig `json:"workbench"`
			} `json:"agents"`
		} `json:"settings"`
	}
	getConfig.json(t, &body)
	got := body.Settings.Agents["coder"].Workbench
	if got == nil {
		t.Fatalf("GET /v1/config has no workbench: %s", getConfig.body)
	}
	if !workbenchEqual(*got, want.Normalized()) {
		t.Fatalf("GET /v1/config workbench = %+v, want %+v", *got, want.Normalized())
	}

	// The loaded config decodes the same values.
	loaded, err := config.Load(context.Background(), config.Options{Home: store.home})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	loadedWB := loaded.Config.Agents["coder"].Workbench
	if loadedWB == nil || !workbenchEqual(*loadedWB, want.Normalized()) {
		t.Fatalf("loaded workbench = %+v, want %+v", loadedWB, want.Normalized())
	}

	// A request without workbench leaves the table unchanged.
	payload, _ := json.Marshal(map[string]any{
		"expected_version": saved.Version,
		"description":      "Changed description",
	})
	response = serveMCP(t, s, http.MethodPut, "/v1/agents/coder", string(payload), cookie, csrf)
	if response.code != http.StatusOK {
		t.Fatalf("PUT description status = %d, body = %q", response.code, response.body)
	}
	response.json(t, &saved)
	response = serveMCP(t, s, http.MethodGet, "/v1/config", "", cookie, "")
	if response.code != http.StatusOK {
		t.Fatalf("GET /v1/config after description status = %d, body = %q", response.code, response.body)
	}
	response.json(t, &body)
	if got := body.Settings.Agents["coder"].Workbench; got == nil || !workbenchEqual(*got, want.Normalized()) {
		t.Fatalf("workbench changed by request without it: %+v", got)
	}
	if !strings.Contains(string(mustReadFile(t, store.path)), "description = 'Changed description'") {
		t.Fatal("description was not saved")
	}
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func workbenchEqual(a, b core.WorkbenchConfig) bool {
	if a.Enabled != b.Enabled || a.MaxAgents != b.MaxAgents || a.Answers != b.Answers {
		return false
	}
	if len(a.Folders) != len(b.Folders) || len(a.Agents) != len(b.Agents) {
		return false
	}
	for i := range a.Folders {
		if a.Folders[i] != b.Folders[i] {
			return false
		}
	}
	for i := range a.Agents {
		if a.Agents[i] != b.Agents[i] {
			return false
		}
	}
	return true
}

// TestWorkbenchConfigValidationErrors covers API-WBA-001: invalid workbench
// values answer 400 invalid_config with the field path and write nothing.
func TestWorkbenchConfigValidationErrors(t *testing.T) {
	const raw = "[agents.coder]\nmodel = \"m\"\n"
	home := t.TempDir()
	t.Setenv("HOME", home)
	missing := filepath.Join(home, "does-not-exist")
	cases := []struct {
		name      string
		workbench any
		field     string
	}{
		{
			name:      "max agents low",
			workbench: map[string]any{"max_agents": 0},
			field:     "agents.coder.workbench.max_agents",
		},
		{
			name:      "max agents high",
			workbench: map[string]any{"max_agents": 11},
			field:     "agents.coder.workbench.max_agents",
		},
		{
			name:      "max agents type",
			workbench: map[string]any{"max_agents": "three"},
			field:     "agents.coder.workbench.max_agents",
		},
		{
			name:      "answers",
			workbench: map[string]any{"answers": "sometimes"},
			field:     "agents.coder.workbench.answers",
		},
		{
			name:      "unknown key",
			workbench: map[string]any{"wat": true},
			field:     "agents.coder.workbench.wat",
		},
		{
			name:      "folder relative",
			workbench: map[string]any{"folders": []string{"relative/folder"}},
			field:     "agents.coder.workbench.folders.0",
		},
		{
			name:      "folder root",
			workbench: map[string]any{"folders": []string{"/"}},
			field:     "agents.coder.workbench.folders.0",
		},
		{
			name:      "folder missing",
			workbench: map[string]any{"folders": []string{missing}},
			field:     "agents.coder.workbench.folders.0",
		},
		{
			name:      "folder home",
			workbench: map[string]any{"folders": []string{home}},
			field:     "agents.coder.workbench.folders.0",
		},
		{
			name:      "folder tilde home",
			workbench: map[string]any{"folders": []string{"~/"}},
			field:     "agents.coder.workbench.folders.0",
		},
		{
			name:      "unknown coding agent",
			workbench: map[string]any{"agents": []any{map[string]any{"id": "nope"}}},
			field:     "agents.coder.workbench.agents.0.id",
		},
		{
			name:      "duplicate coding agent",
			workbench: map[string]any{"agents": []any{map[string]any{"id": "claude-code"}, map[string]any{"id": "claude-code"}}},
			field:     "agents.coder.workbench.agents.1.id",
		},
		{
			name:      "command-code account",
			workbench: map[string]any{"agents": []any{map[string]any{"id": "command-code", "account": "main"}}},
			field:     "agents.coder.workbench.agents.0.account",
		},
		{
			name:      "dsh account",
			workbench: map[string]any{"agents": []any{map[string]any{"id": "dsh", "account": "main"}}},
			field:     "agents.coder.workbench.agents.0.account",
		},
		{
			name:      "permission not for tool",
			workbench: map[string]any{"agents": []any{map[string]any{"id": "claude-code", "permission": "read-only"}}},
			field:     "agents.coder.workbench.agents.0.permission",
		},
		{
			name: "never ask without full auto",
			workbench: map[string]any{
				"answers": "light",
				"agents":  []any{map[string]any{"id": "claude-code", "permission": "bypass"}},
			},
			field: "agents.coder.workbench.agents.0.permission",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, store, cookie, csrf := newWorkbenchAgentServer(t, raw)
			before := mustReadFile(t, store.path)
			response := serveMCP(t, s, http.MethodPut, "/v1/agents/coder",
				workbenchPutBody(t, workbenchAgentVersion(t, store), tc.workbench), cookie, csrf)
			if response.code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body = %q", response.code, response.body)
			}
			envelope := decodeError(t, response)
			if envelope.Error.Code != "invalid_config" {
				t.Fatalf("code = %q, want invalid_config", envelope.Error.Code)
			}
			found := false
			for _, detail := range envelope.Error.Details {
				if detail["key"] == tc.field || detail["field"] == tc.field || detail["path"] == tc.field {
					found = true
				}
			}
			if !found {
				t.Fatalf("details = %v, want field %q", envelope.Error.Details, tc.field)
			}
			if after := mustReadFile(t, store.path); string(after) != string(before) {
				t.Fatalf("config changed after invalid save:\n%s", after)
			}
		})
	}
}

// TestWorkbenchFullAutoNeverAskAccepted covers that the same never-ask mode
// saves when answers is full_auto.
func TestWorkbenchFullAutoNeverAskAccepted(t *testing.T) {
	const raw = "[agents.coder]\nmodel = \"m\"\n"
	s, store, cookie, csrf := newWorkbenchAgentServer(t, raw)
	workbench := map[string]any{
		"enabled":    true,
		"max_agents": 3,
		"answers":    "full_auto",
		"folders":    []any{},
		"agents": []any{
			map[string]any{"id": "claude-code", "account": "", "model": "", "permission": "bypass"},
			map[string]any{"id": "dsh", "account": "", "model": "", "permission": "ask"},
		},
	}
	response := serveMCP(t, s, http.MethodPut, "/v1/agents/coder",
		workbenchPutBody(t, workbenchAgentVersion(t, store), workbench), cookie, csrf)
	if response.code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", response.code, response.body)
	}
	loaded, err := config.Load(context.Background(), config.Options{Home: store.home})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	wb := loaded.Config.Agents["coder"].Workbench
	if wb == nil || wb.Answers != "full_auto" || len(wb.Agents) != 2 || wb.Agents[0].Permission != "bypass" {
		t.Fatalf("workbench = %+v", wb)
	}
}

// TestWorkbenchDefaultsThroughAPI covers that saving only enabled fills the
// API-WBA-001 defaults and GET /v1/config shows them.
func TestWorkbenchDefaultsThroughAPI(t *testing.T) {
	const raw = "[agents.coder]\nmodel = \"m\"\n"
	s, store, cookie, csrf := newWorkbenchAgentServer(t, raw)
	response := serveMCP(t, s, http.MethodPut, "/v1/agents/coder",
		workbenchPutBody(t, workbenchAgentVersion(t, store), map[string]any{"enabled": true}), cookie, csrf)
	if response.code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", response.code, response.body)
	}
	getConfig := serveMCP(t, s, http.MethodGet, "/v1/config", "", cookie, "")
	var body struct {
		Settings struct {
			Agents map[string]struct {
				Workbench *core.WorkbenchConfig `json:"workbench"`
			} `json:"agents"`
		} `json:"settings"`
	}
	getConfig.json(t, &body)
	got := body.Settings.Agents["coder"].Workbench
	want := core.DefaultWorkbenchConfig()
	want.Enabled = true
	if got == nil || !workbenchEqual(*got, want) {
		t.Fatalf("workbench = %+v, want %+v", got, want)
	}
	if text := string(mustReadFile(t, store.path)); !strings.Contains(text, "max_agents = 3") {
		t.Fatalf("defaults not written:\n%s", text)
	}
}

// TestWorkbenchConfigKeptByOtherWriters covers that another agent-table
// rewrite (for example a toolbox toggle) keeps the workbench table.
func TestWorkbenchConfigKeptByOtherWriters(t *testing.T) {
	raw := "[agents.coder]\nmodel = \"m\"\n\n[agents.coder.workbench]\nenabled = true\nmax_agents = 4\nanswers = 'light'\nfolders = []\n"
	_, store, _, _ := newWorkbenchAgentServer(t, raw)
	table := agentRecordFromMap(t016ReadAgentTables(t, store.path)["coder"])
	if table.Workbench == nil || !table.Workbench.Enabled || table.Workbench.MaxAgents != 4 {
		t.Fatalf("parsed workbench = %+v", table.Workbench)
	}
	rendered := renderAgentTable("coder", table)
	if !strings.Contains(rendered, "[agents.coder.workbench]") || !strings.Contains(rendered, "max_agents = 4") {
		t.Fatalf("rendered table lost workbench:\n%s", rendered)
	}
}
