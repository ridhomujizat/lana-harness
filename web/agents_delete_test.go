package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"reflect"
	"sync"
	"testing"

	"github.com/pelletier/go-toml/v2"

	"github.com/ridhomujizat/lana-harness/internal/agenthome"
	"github.com/ridhomujizat/lana-harness/internal/workflow"
)

// agentDeletePlainConfig has a comment before and after the deleted table, and
// a dotted sub-table that must go with it.
const agentDeletePlainConfig = `version = 1

[providers.mock]
kind = "openai_compat"
base_url = "mock://local"

# keep lana
[agents.lana]
provider = "mock"
model = "lana"

[agents.coder]
provider = "mock"
model = "coder"

[agents.coder.rules]
allow = ["bash"]

# after the agent
[web]
enabled = true
`

const agentDeletePlainExpected = `version = 1

[providers.mock]
kind = "openai_compat"
base_url = "mock://local"

# keep lana
[agents.lana]
provider = "mock"
model = "lana"

# after the agent
[web]
enabled = true
`

const agentDeleteRouteConfig = `version = 1

[providers.mock]
kind = "openai_compat"
base_url = "mock://local"

[agents.lana]
provider = "mock"
model = "lana"

[agents.coder]
provider = "mock"
model = "coder"

[[routes]]
channel = "cli"
agent = "coder"

[[routes]]
channel = "telegram"
agent = "coder"

[[routes]]
channel = "telegram"
agent = "lana"
`

const agentDeleteTeamMemberConfig = `version = 1

[providers.mock]
kind = "openai_compat"
base_url = "mock://local"

[agents.lead]
provider = "mock"
model = "lead"

[agents.coder]
provider = "mock"
model = "coder"

[agents.writer]
provider = "mock"
model = "writer"

[teams.research-squad]
lead = "lead"
members = ["coder", "writer"]
description = "A team"
`

const agentDeleteLeadPromotionConfig = `version = 1

[providers.mock]
kind = "openai_compat"
base_url = "mock://local"

[agents.coder]
provider = "mock"
model = "coder"

[agents.writer]
provider = "mock"
model = "writer"

[agents.reviewer]
provider = "mock"
model = "reviewer"

[teams.research-squad]
lead = "coder"
members = ["writer", "reviewer"]
`

const agentDeleteTeamDeleteConfig = `version = 1

[providers.mock]
kind = "openai_compat"
base_url = "mock://local"

[agents.coder]
provider = "mock"
model = "coder"

[agents.writer]
provider = "mock"
model = "writer"

[teams.research-squad]
lead = "coder"
members = ["writer"]

[[routes]]
channel = "telegram"
agent = "research-squad"
`

const agentDeleteSubagentConfig = `version = 1

[providers.mock]
kind = "openai_compat"
base_url = "mock://local"

[agents.lana]
provider = "mock"
model = "lana"
subagents = ["coder"]

[agents.coder]
provider = "mock"
model = "coder"
`

const agentDeleteKnowledgeConfig = `version = 1

[providers.mock]
kind = "openai_compat"
base_url = "mock://local"

[agents.lana]
provider = "mock"
model = "lana"

[agents.coder]
provider = "mock"
model = "coder"

[knowledge]
agent = "coder"
path = "/tmp/knowledge"
`

const agentDeleteWorkflowConfig = `version = 1

[providers.mock]
kind = "openai_compat"
base_url = "mock://local"

[agents.lana]
provider = "mock"
model = "lana"

[agents.coder]
provider = "mock"
model = "coder"
`

// recordingWorkflowBackend reuses fakeWorkflowBackend and records the guardian
// updates the delete handler sends.
type recordingWorkflowBackend struct {
	*fakeWorkflowBackend

	updateMu sync.Mutex
	updates  map[string]workflow.UpdateInput
}

func newRecordingWorkflowBackend(overview workflow.Overview) *recordingWorkflowBackend {
	backend := newFakeWorkflowBackend()
	backend.overview = overview
	return &recordingWorkflowBackend{fakeWorkflowBackend: backend, updates: map[string]workflow.UpdateInput{}}
}

func (r *recordingWorkflowBackend) Update(ctx context.Context, id string, in workflow.UpdateInput) (workflow.Detail, error) {
	r.updateMu.Lock()
	r.updates[id] = in
	r.updateMu.Unlock()
	return r.fakeWorkflowBackend.Update(ctx, id, in)
}

func (r *recordingWorkflowBackend) updateCount() int {
	r.updateMu.Lock()
	defer r.updateMu.Unlock()
	return len(r.updates)
}

func (r *recordingWorkflowBackend) guardian(id string) string {
	r.updateMu.Lock()
	defer r.updateMu.Unlock()
	update, ok := r.updates[id]
	if !ok || update.Guardian == nil {
		return ""
	}
	return *update.Guardian
}

func deleteAgentCall(t *testing.T, s *Server, name, query string, cookie *http.Cookie, csrf string) *httptestResponse {
	t.Helper()
	target := "/v1/agents/" + name
	if query != "" {
		target += "?" + query
	}
	rr := serveAuth(s, settingsRequest(http.MethodDelete, target, "", cookie, csrf))
	return &httptestResponse{code: rr.Code, body: rr.Body.Bytes()}
}

func readConfigFile(t *testing.T, store *testConfigStore) []byte {
	t.Helper()
	data, err := os.ReadFile(store.path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func makeAgentHome(t *testing.T, home, name string) string {
	t.Helper()
	dir := agenthome.Paths(home, name).Dir
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agenthome.Paths(home, name).Agent, []byte("persona\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func requireAgentDeleteOK(t *testing.T, response *httptestResponse) agentDeleteResponse {
	t.Helper()
	if response.code != http.StatusOK {
		t.Fatalf("delete status = %d, body = %q", response.code, response.body)
	}
	var body agentDeleteResponse
	response.json(t, &body)
	return body
}

// TestAgentDeleteKeepsOtherBytes covers the plain delete: the table and its
// dotted sub-table go, the home folder goes, and every other byte stays.
func TestAgentDeleteKeepsOtherBytes(t *testing.T) {
	s, store, cookie, csrf := newT016AgentsServer(t, agentDeletePlainConfig)
	dir := makeAgentHome(t, store.home, "coder")

	response := deleteAgentCall(t, s, "coder", "expected_version="+shaHex([]byte(agentDeletePlainConfig)), cookie, csrf)
	body := requireAgentDeleteOK(t, response)

	if body.Name != "coder" || !body.Deleted || !body.RestartRequired {
		t.Fatalf("response = %+v", body)
	}
	after := readConfigFile(t, store)
	if string(after) != agentDeletePlainExpected {
		t.Fatalf("config after delete:\n got %q\nwant %q", after, agentDeletePlainExpected)
	}
	if body.Version != shaHex(after) {
		t.Fatalf("version = %q, want %q", body.Version, shaHex(after))
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("home folder still exists: %v", err)
	}
	tables, err := parseAgentTables(after)
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := tables["coder"]; exists {
		t.Fatalf("agent coder is still configured")
	}
}

func TestAgentDeleteUnknownAgent(t *testing.T) {
	const raw = agentDeletePlainConfig
	s, store, cookie, csrf := newT016AgentsServer(t, raw)

	response := deleteAgentCall(t, s, "ghost", "expected_version="+shaHex([]byte(raw)), cookie, csrf)
	if response.code != http.StatusNotFound {
		t.Fatalf("status = %d, body = %q", response.code, response.body)
	}
	if code := decodeError(t, response).Error.Code; code != "not_found" {
		t.Fatalf("error code = %q", code)
	}
	if got := readConfigFile(t, store); !bytes.Equal(got, []byte(raw)) {
		t.Fatalf("unknown agent changed the config")
	}
}

func TestAgentDeleteProtectedLana(t *testing.T) {
	const raw = agentDeletePlainConfig
	s, store, cookie, csrf := newT016AgentsServer(t, raw)
	dir := makeAgentHome(t, store.home, "lana")

	response := deleteAgentCall(t, s, "lana", "expected_version="+shaHex([]byte(raw)), cookie, csrf)
	if response.code != http.StatusConflict {
		t.Fatalf("status = %d, body = %q", response.code, response.body)
	}
	envelope := decodeError(t, response)
	if envelope.Error.Code != "protected_agent" || envelope.Error.Message != "the lana agent cannot be deleted" {
		t.Fatalf("error = %+v", envelope.Error)
	}
	if got := readConfigFile(t, store); !bytes.Equal(got, []byte(raw)) {
		t.Fatalf("protected delete changed the config")
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("lana home folder is gone: %v", err)
	}
}

func TestAgentDeleteRequiresExpectedVersion(t *testing.T) {
	const raw = agentDeletePlainConfig
	s, store, cookie, csrf := newT016AgentsServer(t, raw)

	response := deleteAgentCall(t, s, "coder", "", cookie, csrf)
	if response.code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %q", response.code, response.body)
	}
	if code := decodeError(t, response).Error.Code; code != "invalid_request" {
		t.Fatalf("error code = %q", code)
	}
	if got := readConfigFile(t, store); !bytes.Equal(got, []byte(raw)) {
		t.Fatalf("missing expected_version changed the config")
	}
}

func TestAgentDeleteStaleVersion(t *testing.T) {
	const raw = agentDeletePlainConfig
	s, store, cookie, csrf := newT016AgentsServer(t, raw)

	response := deleteAgentCall(t, s, "coder", "expected_version=not-the-version", cookie, csrf)
	if response.code != http.StatusConflict {
		t.Fatalf("status = %d, body = %q", response.code, response.body)
	}
	if code := decodeError(t, response).Error.Code; code != "stale_version" {
		t.Fatalf("error code = %q", code)
	}
	if got := readConfigFile(t, store); !bytes.Equal(got, []byte(raw)) {
		t.Fatalf("stale delete changed the config")
	}
}

// TestAgentDeleteDryRunWritesNothing covers dry_run: the plan is reported, the
// config, home folder, and workflow port stay untouched, and the detached
// summary matches the real delete.
func TestAgentDeleteDryRunWritesNothing(t *testing.T) {
	const raw = agentDeleteSubagentConfig + `
[teams.squad]
lead = "lana"
members = ["coder"]

[[routes]]
channel = "cli"
agent = "coder"

[knowledge]
agent = "coder"
`
	overview := workflow.Overview{Workflows: []workflow.Summary{
		{ID: "wf-1", Name: "One", Guardian: "coder"},
	}}

	dryServer, dryStore, dryCookie, dryCSRF := newT016AgentsServer(t, raw)
	dryWorkflows := newRecordingWorkflowBackend(overview)
	dryServer.SetWorkflows(dryWorkflows)
	dryHome := makeAgentHome(t, dryStore.home, "coder")

	dryResponse := deleteAgentCall(t, dryServer, "coder", "dry_run=1", dryCookie, dryCSRF)
	dryBody := requireAgentDeleteOK(t, dryResponse)
	if dryBody.Deleted || dryBody.RestartRequired {
		t.Fatalf("dry run response = %+v", dryBody)
	}
	if dryBody.Version != shaHex([]byte(raw)) {
		t.Fatalf("dry run version = %q, want %q", dryBody.Version, shaHex([]byte(raw)))
	}
	if got := readConfigFile(t, dryStore); !bytes.Equal(got, []byte(raw)) {
		t.Fatalf("dry run changed the config")
	}
	if _, err := os.Stat(dryHome); err != nil {
		t.Fatalf("dry run removed the home folder: %v", err)
	}
	if dryWorkflows.updateCount() != 0 {
		t.Fatalf("dry run changed workflows: %+v", dryWorkflows.updates)
	}
	if len(dryBody.Detached.Workflows) != 1 || dryBody.Detached.Workflows[0].ID != "wf-1" {
		t.Fatalf("dry run workflows = %+v", dryBody.Detached.Workflows)
	}

	realServer, realStore, realCookie, realCSRF := newT016AgentsServer(t, raw)
	realWorkflows := newRecordingWorkflowBackend(overview)
	realServer.SetWorkflows(realWorkflows)
	makeAgentHome(t, realStore.home, "coder")

	realResponse := deleteAgentCall(t, realServer, "coder", "expected_version="+shaHex([]byte(raw)), realCookie, realCSRF)
	realBody := requireAgentDeleteOK(t, realResponse)
	if !realBody.Deleted {
		t.Fatalf("real delete response = %+v", realBody)
	}
	if !reflect.DeepEqual(dryBody.Detached, realBody.Detached) {
		t.Fatalf("detached mismatch:\n dry = %+v\nreal = %+v", dryBody.Detached, realBody.Detached)
	}
}

func TestAgentDeleteRemovesRoutes(t *testing.T) {
	const raw = agentDeleteRouteConfig
	s, store, cookie, csrf := newT016AgentsServer(t, raw)

	response := deleteAgentCall(t, s, "coder", "expected_version="+shaHex([]byte(raw)), cookie, csrf)
	body := requireAgentDeleteOK(t, response)
	if body.Detached.Routes != 2 {
		t.Fatalf("detached routes = %d, want 2", body.Detached.Routes)
	}
	routes := parseRouteAgents(t, readConfigFile(t, store))
	if len(routes) != 1 || routes[0] != "lana" {
		t.Fatalf("routes after delete = %v, want [lana]", routes)
	}
}

func TestAgentDeleteUpdatesTeamMember(t *testing.T) {
	const raw = agentDeleteTeamMemberConfig
	s, store, cookie, csrf := newT016AgentsServer(t, raw)

	response := deleteAgentCall(t, s, "coder", "expected_version="+shaHex([]byte(raw)), cookie, csrf)
	body := requireAgentDeleteOK(t, response)
	if !reflect.DeepEqual(body.Detached.TeamsUpdated, []string{"research-squad"}) {
		t.Fatalf("teams_updated = %v", body.Detached.TeamsUpdated)
	}
	if len(body.Detached.TeamsDeleted) != 0 {
		t.Fatalf("teams_deleted = %v", body.Detached.TeamsDeleted)
	}
	team := parseTeam(t, readConfigFile(t, store), "research-squad")
	if team.Lead != "lead" || !reflect.DeepEqual(team.Members, []string{"writer"}) {
		t.Fatalf("team = %+v", team)
	}
}

func TestAgentDeletePromotesLead(t *testing.T) {
	const raw = agentDeleteLeadPromotionConfig
	s, store, cookie, csrf := newT016AgentsServer(t, raw)

	response := deleteAgentCall(t, s, "coder", "expected_version="+shaHex([]byte(raw)), cookie, csrf)
	body := requireAgentDeleteOK(t, response)
	if !reflect.DeepEqual(body.Detached.TeamsUpdated, []string{"research-squad"}) {
		t.Fatalf("teams_updated = %v", body.Detached.TeamsUpdated)
	}
	team := parseTeam(t, readConfigFile(t, store), "research-squad")
	if team.Lead != "writer" || !reflect.DeepEqual(team.Members, []string{"reviewer"}) {
		t.Fatalf("team = %+v", team)
	}
}

func TestAgentDeleteRemovesEmptyTeamAndItsRoutes(t *testing.T) {
	const raw = agentDeleteTeamDeleteConfig
	s, store, cookie, csrf := newT016AgentsServer(t, raw)

	response := deleteAgentCall(t, s, "writer", "expected_version="+shaHex([]byte(raw)), cookie, csrf)
	body := requireAgentDeleteOK(t, response)
	if !reflect.DeepEqual(body.Detached.TeamsDeleted, []string{"research-squad"}) {
		t.Fatalf("teams_deleted = %v", body.Detached.TeamsDeleted)
	}
	if len(body.Detached.TeamsUpdated) != 0 {
		t.Fatalf("teams_updated = %v", body.Detached.TeamsUpdated)
	}
	if body.Detached.Routes != 0 {
		t.Fatalf("detached routes = %d, want 0 (the route named the team, not the agent)", body.Detached.Routes)
	}
	after := readConfigFile(t, store)
	document, err := parseTeamDocument(after)
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := document.Teams["research-squad"]; exists {
		t.Fatalf("team research-squad is still configured")
	}
	if routes := parseRouteAgents(t, after); len(routes) != 0 {
		t.Fatalf("routes after delete = %v, want none", routes)
	}
}

func TestAgentDeleteRemovesSubagent(t *testing.T) {
	const raw = agentDeleteSubagentConfig
	s, store, cookie, csrf := newT016AgentsServer(t, raw)

	response := deleteAgentCall(t, s, "coder", "expected_version="+shaHex([]byte(raw)), cookie, csrf)
	body := requireAgentDeleteOK(t, response)
	if !reflect.DeepEqual(body.Detached.SubagentOf, []string{"lana"}) {
		t.Fatalf("subagent_of = %v", body.Detached.SubagentOf)
	}
	tables, err := parseAgentTables(readConfigFile(t, store))
	if err != nil {
		t.Fatal(err)
	}
	record := agentRecordFromMap(tables["lana"])
	if len(record.Subagents) != 0 {
		t.Fatalf("lana subagents = %v, want none", record.Subagents)
	}
}

func TestAgentDeleteRemovesKnowledgeAgent(t *testing.T) {
	const raw = agentDeleteKnowledgeConfig
	s, store, cookie, csrf := newT016AgentsServer(t, raw)

	response := deleteAgentCall(t, s, "coder", "expected_version="+shaHex([]byte(raw)), cookie, csrf)
	body := requireAgentDeleteOK(t, response)
	if !body.Detached.KnowledgeAgent {
		t.Fatalf("knowledge_agent = false")
	}
	knowledge, err := parseKnowledgeTable(readConfigFile(t, store))
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := knowledge["agent"]; exists {
		t.Fatalf("knowledge.agent is still configured: %v", knowledge)
	}
	if got, _ := knowledge["path"].(string); got != "/tmp/knowledge" {
		t.Fatalf("knowledge.path = %q", got)
	}
}

func TestAgentDeleteReassignsWorkflowGuardian(t *testing.T) {
	const raw = agentDeleteWorkflowConfig
	s, _, cookie, csrf := newT016AgentsServer(t, raw)
	workflows := newRecordingWorkflowBackend(workflow.Overview{Workflows: []workflow.Summary{
		{ID: "wf-b", Name: "Beta", Guardian: "coder"},
		{ID: "wf-a", Name: "Alpha", Guardian: "coder"},
		{ID: "wf-x", Name: "Other", Guardian: "lana"},
	}})
	s.SetWorkflows(workflows)

	response := deleteAgentCall(t, s, "coder", "expected_version="+shaHex([]byte(raw)), cookie, csrf)
	body := requireAgentDeleteOK(t, response)
	want := []agentDeleteWorkflow{{ID: "wf-a", Name: "Alpha"}, {ID: "wf-b", Name: "Beta"}}
	if !reflect.DeepEqual(body.Detached.Workflows, want) {
		t.Fatalf("workflows = %+v, want %+v", body.Detached.Workflows, want)
	}
	if workflows.updateCount() != 2 {
		t.Fatalf("update count = %d, want 2", workflows.updateCount())
	}
	if got := workflows.guardian("wf-a"); got != "lana" {
		t.Fatalf("wf-a guardian = %q, want lana", got)
	}
	if got := workflows.guardian("wf-b"); got != "lana" {
		t.Fatalf("wf-b guardian = %q, want lana", got)
	}
	if _, ok := workflows.updates["wf-x"]; ok {
		t.Fatalf("wf-x was changed")
	}
}

func TestAgentDeleteEmptyDetachedArrays(t *testing.T) {
	const raw = agentDeleteWorkflowConfig
	s, _, cookie, csrf := newT016AgentsServer(t, raw)

	response := deleteAgentCall(t, s, "coder", "expected_version="+shaHex([]byte(raw)), cookie, csrf)
	body := requireAgentDeleteOK(t, response)
	if body.Detached.Routes != 0 || body.Detached.KnowledgeAgent {
		t.Fatalf("detached = %+v", body.Detached)
	}
	if body.Detached.TeamsUpdated == nil || body.Detached.TeamsDeleted == nil ||
		body.Detached.SubagentOf == nil || body.Detached.Workflows == nil {
		t.Fatalf("detached arrays are null: %+v", body.Detached)
	}
	var envelope map[string]any
	if err := json.Unmarshal(response.body, &envelope); err != nil {
		t.Fatal(err)
	}
	detached := envelope["detached"].(map[string]any)
	if detached["teams_updated"] == nil || detached["teams_deleted"] == nil ||
		detached["subagent_of"] == nil || detached["workflows"] == nil {
		t.Fatalf("detached JSON has null arrays: %s", response.body)
	}
}

func parseRouteAgents(t *testing.T, raw []byte) []string {
	t.Helper()
	var document struct {
		Routes []struct {
			Agent string `toml:"agent"`
		} `toml:"routes"`
	}
	if err := toml.Unmarshal(raw, &document); err != nil {
		t.Fatalf("parse routes: %v", err)
	}
	agents := make([]string, 0, len(document.Routes))
	for _, route := range document.Routes {
		agents = append(agents, route.Agent)
	}
	return agents
}

func parseTeam(t *testing.T, raw []byte, name string) teamRecord {
	t.Helper()
	document, err := parseTeamDocument(raw)
	if err != nil {
		t.Fatalf("parse teams: %v", err)
	}
	table, exists := document.Teams[name]
	if !exists {
		t.Fatalf("team %q is not configured: %s", name, raw)
	}
	return teamRecordFromMap(table)
}

// ensure the embedded fake still satisfies the port through the wrapper.
var _ WorkflowBackend = (*recordingWorkflowBackend)(nil)
