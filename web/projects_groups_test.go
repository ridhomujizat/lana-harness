package web

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/projects"
)

const projectGroupTestConfig = `version = 1

[agents.lana]
[agents.coder]
[agents.writer]
[agents.outsider]
`

func newProjectGroupTestServer(t *testing.T, raw string) (*Server, *fakeProjectBackend, *testConfigStore, *http.Cookie, string, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	store, err := projects.Open(home)
	if err != nil {
		t.Fatalf("projects.Open: %v", err)
	}
	backend := &fakeProjectBackend{
		fakeWebBackend: newFakeWebBackend(),
		store:          store,
		defaultAgent:   "lana",
		agents: map[string]bool{
			"lana": true, "coder": true, "writer": true, "outsider": true,
		},
		desks: map[string]Desk{},
	}
	configStore := newTestConfigStore(t, raw, 0o600, ConfigSettings{})
	s, token := newSessionTestServer(t, backend)
	s.SetConfigStore(configStore)
	cookie, csrf := loginAndSession(t, s, token)
	resolved, err := filepath.EvalSymlinks(home)
	if err != nil {
		t.Fatalf("EvalSymlinks(%s): %v", home, err)
	}
	return s, backend, configStore, cookie, csrf, filepath.Clean(resolved)
}

func TestProjectGroupCreate(t *testing.T) {
	s, _, configStore, cookie, csrf, _ := newProjectGroupTestServer(t, projectGroupTestConfig)
	p := createProjectForTest(t, s, cookie, csrf, map[string]any{
		"mode": "create", "name": "Alpha", "members": []string{"coder", "writer"},
	})
	if p.ID != "alpha" || p.Lead != "lana" {
		t.Fatalf("project = %+v", p)
	}

	// Default name, display name, project lead as group lead, members incl lead.
	resp := serveProject(t, s, http.MethodPost, "/v1/projects/"+p.ID+"/groups",
		projectJSONBody(t, map[string]any{"members": []string{"lana", "coder"}}), cookie, csrf)
	if resp.code != http.StatusCreated {
		t.Fatalf("create group status = %d, body = %s", resp.code, resp.body)
	}
	var created projectGroupCreatedResponse
	resp.json(t, &created)
	group := created.Group
	if group.Name != "alpha-team" || group.DisplayName != "Alpha team" || group.Lead != "lana" {
		t.Fatalf("group = %+v", group)
	}
	if !reflect.DeepEqual(group.Members, []string{"lana", "coder"}) || group.Chats != 0 {
		t.Fatalf("group members/chats = %+v", group)
	}
	if !reflect.DeepEqual(created.Project.Groups, []string{"alpha-team"}) {
		t.Fatalf("project groups = %v", created.Project.Groups)
	}
	if created.Project.ID != p.ID || created.Project.Lead != "lana" {
		t.Fatalf("project response = %+v", created.Project)
	}
	team := teamVersion(t, s, "alpha-team", cookie)
	if team.Lead != "lana" || !reflect.DeepEqual(team.Members, []string{"coder"}) || team.DisplayName != "Alpha team" || team.Mode != "group" {
		t.Fatalf("team = %+v", team)
	}
	written := string(readTeamFile(t, configStore.path))
	for _, want := range []string{"[teams.alpha-team]", "lead = 'lana'", "members = ['coder']", "display_name = 'Alpha team'"} {
		if !strings.Contains(written, want) {
			t.Fatalf("config lacks %q:\n%s", want, written)
		}
	}

	// A second group with the default name gets the -2 suffix.
	resp = serveProject(t, s, http.MethodPost, "/v1/projects/"+p.ID+"/groups",
		projectJSONBody(t, map[string]any{"members": []string{"lana", "coder"}}), cookie, csrf)
	if resp.code != http.StatusCreated {
		t.Fatalf("second create status = %d, body = %s", resp.code, resp.body)
	}
	var second projectGroupCreatedResponse
	resp.json(t, &second)
	if second.Group.Name != "alpha-team-2" {
		t.Fatalf("second group name = %q, want alpha-team-2", second.Group.Name)
	}

	// Explicit name and display name; project lead not a member -> first
	// member is the group lead.
	resp = serveProject(t, s, http.MethodPost, "/v1/projects/"+p.ID+"/groups",
		projectJSONBody(t, map[string]any{
			"name": "designers", "display_name": "Design Team", "members": []string{"coder", "writer"},
		}), cookie, csrf)
	if resp.code != http.StatusCreated {
		t.Fatalf("explicit create status = %d, body = %s", resp.code, resp.body)
	}
	var explicit projectGroupCreatedResponse
	resp.json(t, &explicit)
	if explicit.Group.Name != "designers" || explicit.Group.DisplayName != "Design Team" || explicit.Group.Lead != "coder" {
		t.Fatalf("explicit group = %+v", explicit.Group)
	}
	if !reflect.DeepEqual(explicit.Group.Members, []string{"coder", "writer"}) {
		t.Fatalf("explicit members = %v", explicit.Group.Members)
	}
	designers := teamVersion(t, s, "designers", cookie)
	if designers.Lead != "coder" || !reflect.DeepEqual(designers.Members, []string{"writer"}) || designers.DisplayName != "Design Team" {
		t.Fatalf("designers team = %+v", designers)
	}

	// Project lead is the group lead when listed, even if not first.
	resp = serveProject(t, s, http.MethodPost, "/v1/projects/"+p.ID+"/groups",
		projectJSONBody(t, map[string]any{
			"name": "mixed", "members": []string{"writer", "lana"},
		}), cookie, csrf)
	if resp.code != http.StatusCreated {
		t.Fatalf("mixed create status = %d, body = %s", resp.code, resp.body)
	}
	var mixed projectGroupCreatedResponse
	resp.json(t, &mixed)
	if mixed.Group.Lead != "lana" {
		t.Fatalf("mixed lead = %q, want lana", mixed.Group.Lead)
	}
	if !reflect.DeepEqual(mixed.Group.Members, []string{"lana", "writer"}) {
		t.Fatalf("mixed members = %v, want lead first", mixed.Group.Members)
	}
	if !reflect.DeepEqual(mixed.Project.Groups, []string{"alpha-team", "alpha-team-2", "designers", "mixed"}) {
		t.Fatalf("project groups = %v", mixed.Project.Groups)
	}
}

func TestProjectGroupCreateArchived(t *testing.T) {
	s, backend, configStore, cookie, csrf, _ := newProjectGroupTestServer(t, projectGroupTestConfig)
	p := createProjectForTest(t, s, cookie, csrf, map[string]any{
		"mode": "create", "name": "Alpha", "members": []string{"coder"},
	})
	if _, err := backend.store.Update(p.ID, func(p *projects.Project) error {
		p.ArchivedAt = 1
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	resp := serveProject(t, s, http.MethodPost, "/v1/projects/"+p.ID+"/groups",
		projectJSONBody(t, map[string]any{"members": []string{"lana", "coder"}}), cookie, csrf)
	if resp.code != http.StatusConflict || !strings.Contains(string(resp.body), "project_archived") {
		t.Fatalf("create archived group: %d %s", resp.code, resp.body)
	}
	if strings.Contains(string(readTeamFile(t, configStore.path)), "alpha-team") {
		t.Fatal("archived project created a team")
	}
}

func TestProjectGroupCreateErrors(t *testing.T) {
	s, _, _, cookie, csrf, _ := newProjectGroupTestServer(t, projectGroupTestConfig)
	p := createProjectForTest(t, s, cookie, csrf, map[string]any{
		"mode": "create", "name": "Alpha", "members": []string{"coder", "writer"},
	})

	// A known agent that is not part of the project is 400 not_in_project.
	resp := serveProject(t, s, http.MethodPost, "/v1/projects/"+p.ID+"/groups",
		projectJSONBody(t, map[string]any{"members": []string{"lana", "outsider"}}), cookie, csrf)
	assertProjectError(t, resp, http.StatusBadRequest, "not_in_project")

	// Unknown agent is also not in the project.
	resp = serveProject(t, s, http.MethodPost, "/v1/projects/"+p.ID+"/groups",
		projectJSONBody(t, map[string]any{"members": []string{"lana", "ghost"}}), cookie, csrf)
	assertProjectError(t, resp, http.StatusBadRequest, "not_in_project")

	// Fewer than two members.
	resp = serveProject(t, s, http.MethodPost, "/v1/projects/"+p.ID+"/groups",
		projectJSONBody(t, map[string]any{"members": []string{"lana"}}), cookie, csrf)
	assertProjectError(t, resp, http.StatusBadRequest, "invalid_request")

	// A bad name fails the team name rule.
	resp = serveProject(t, s, http.MethodPost, "/v1/projects/"+p.ID+"/groups",
		projectJSONBody(t, map[string]any{"name": "Bad Name", "members": []string{"lana", "coder"}}), cookie, csrf)
	assertProjectError(t, resp, http.StatusBadRequest, "invalid_request")

	// A name already used by an agent is name_taken.
	resp = serveProject(t, s, http.MethodPost, "/v1/projects/"+p.ID+"/groups",
		projectJSONBody(t, map[string]any{"name": "coder", "members": []string{"lana", "coder"}}), cookie, csrf)
	assertProjectError(t, resp, http.StatusConflict, "name_taken")

	// A default name that collides with an existing team picks the next suffix.
	rawVersion := shaHex([]byte(projectGroupTestConfig))
	resp = serveTeam(t, s, http.MethodPost, "/v1/teams", teamJSONBody(t, map[string]any{
		"name": "alpha-team", "lead": "lana", "members": []string{"coder"}, "expected_version": rawVersion,
	}), cookie, csrf)
	if resp.code != http.StatusCreated {
		t.Fatalf("seed team status = %d, body = %s", resp.code, resp.body)
	}
	resp = serveProject(t, s, http.MethodPost, "/v1/projects/"+p.ID+"/groups",
		projectJSONBody(t, map[string]any{"members": []string{"lana", "coder"}}), cookie, csrf)
	if resp.code != http.StatusCreated {
		t.Fatalf("create after seed team status = %d, body = %s", resp.code, resp.body)
	}
	var created projectGroupCreatedResponse
	resp.json(t, &created)
	if created.Group.Name != "alpha-team-2" {
		t.Fatalf("colliding default name = %q, want alpha-team-2", created.Group.Name)
	}

	// An explicit name already used by a team is name_taken.
	resp = serveProject(t, s, http.MethodPost, "/v1/projects/"+p.ID+"/groups",
		projectJSONBody(t, map[string]any{"name": "alpha-team", "members": []string{"lana", "coder"}}), cookie, csrf)
	assertProjectError(t, resp, http.StatusConflict, "name_taken")

	// Unknown project.
	resp = serveProject(t, s, http.MethodPost, "/v1/projects/missing/groups",
		projectJSONBody(t, map[string]any{"members": []string{"lana", "coder"}}), cookie, csrf)
	assertProjectError(t, resp, http.StatusNotFound, "project_not_found")

	// CSRF is required.
	resp = serveProject(t, s, http.MethodPost, "/v1/projects/"+p.ID+"/groups",
		projectJSONBody(t, map[string]any{"members": []string{"lana", "coder"}}), cookie, "")
	assertProjectError(t, resp, http.StatusForbidden, "csrf_invalid")
}

func TestProjectGroupListChats(t *testing.T) {
	s, backend, _, cookie, csrf, _ := newProjectGroupTestServer(t, projectGroupTestConfig)
	p := createProjectForTest(t, s, cookie, csrf, map[string]any{
		"mode": "create", "name": "Alpha", "members": []string{"coder", "writer"},
	})
	for _, body := range []map[string]any{
		{"members": []string{"lana", "coder"}},
		{"name": "designers", "display_name": "Design Team", "members": []string{"coder", "writer"}},
	} {
		resp := serveProject(t, s, http.MethodPost, "/v1/projects/"+p.ID+"/groups", projectJSONBody(t, body), cookie, csrf)
		if resp.code != http.StatusCreated {
			t.Fatalf("create group status = %d, body = %s", resp.code, resp.body)
		}
	}
	// Two top-level chats for alpha-team, one child that must not count.
	backend.addProjectSession(core.SessionInfo{ID: "t1", Agent: "alpha-team", Status: "idle", UpdatedAt: 100}, p.ID)
	backend.addProjectSession(core.SessionInfo{ID: "t2", Agent: "alpha-team", Status: "idle", UpdatedAt: 200}, p.ID)
	backend.addProjectSession(core.SessionInfo{ID: "t3", Agent: "alpha-team", ParentSessionID: "t1", Status: "idle", UpdatedAt: 300}, p.ID)
	// A chat of another agent in the project, one chat for designers, and two
	// chats outside this project.
	backend.addProjectSession(core.SessionInfo{ID: "t4", Agent: "lana", Status: "idle", UpdatedAt: 400}, p.ID)
	backend.addProjectSession(core.SessionInfo{ID: "t5", Agent: "designers", Status: "idle", UpdatedAt: 500}, p.ID)
	backend.addProjectSession(core.SessionInfo{ID: "t6", Agent: "alpha-team", Status: "idle", UpdatedAt: 600}, "")
	backend.addProjectSession(core.SessionInfo{ID: "t7", Agent: "alpha-team", Status: "idle", UpdatedAt: 700}, "other")

	resp := serveProject(t, s, http.MethodGet, "/v1/projects/"+p.ID+"/groups", "", cookie, "")
	if resp.code != http.StatusOK {
		t.Fatalf("list groups status = %d, body = %s", resp.code, resp.body)
	}
	var list listProjectGroupsResponse
	resp.json(t, &list)
	if len(list.Groups) != 2 {
		t.Fatalf("groups = %+v, want 2", list.Groups)
	}
	first := list.Groups[0]
	if first.Name != "alpha-team" || first.DisplayName != "Alpha team" || first.Lead != "lana" ||
		!reflect.DeepEqual(first.Members, []string{"lana", "coder"}) || first.Chats != 2 {
		t.Fatalf("first group = %+v", first)
	}
	second := list.Groups[1]
	if second.Name != "designers" || second.DisplayName != "Design Team" || second.Lead != "coder" ||
		!reflect.DeepEqual(second.Members, []string{"coder", "writer"}) || second.Chats != 1 {
		t.Fatalf("second group = %+v", second)
	}

	// Unknown project is 404.
	resp = serveProject(t, s, http.MethodGet, "/v1/projects/missing/groups", "", cookie, "")
	assertProjectError(t, resp, http.StatusNotFound, "project_not_found")
}

func TestProjectGroupDelete(t *testing.T) {
	s, backend, configStore, cookie, csrf, _ := newProjectGroupTestServer(t, projectGroupTestConfig)
	p := createProjectForTest(t, s, cookie, csrf, map[string]any{
		"mode": "create", "name": "Alpha", "members": []string{"coder", "writer"},
	})
	resp := serveProject(t, s, http.MethodPost, "/v1/projects/"+p.ID+"/groups",
		projectJSONBody(t, map[string]any{"members": []string{"lana", "coder"}}), cookie, csrf)
	if resp.code != http.StatusCreated {
		t.Fatalf("create group status = %d, body = %s", resp.code, resp.body)
	}
	backend.addProjectSession(core.SessionInfo{ID: "chat-1", Agent: "alpha-team", Status: "idle", UpdatedAt: 100}, p.ID)

	// CSRF is required.
	resp = serveProject(t, s, http.MethodDelete, "/v1/projects/"+p.ID+"/groups/alpha-team", "", cookie, "")
	assertProjectError(t, resp, http.StatusForbidden, "csrf_invalid")

	resp = serveProject(t, s, http.MethodDelete, "/v1/projects/"+p.ID+"/groups/alpha-team", "", cookie, csrf)
	if resp.code != http.StatusNoContent || len(resp.body) != 0 {
		t.Fatalf("delete group status = %d, body = %s", resp.code, resp.body)
	}
	written := string(readTeamFile(t, configStore.path))
	if strings.Contains(written, "[teams.alpha-team]") {
		t.Fatalf("config still has the deleted team:\n%s", written)
	}
	resp = serveProject(t, s, http.MethodGet, "/v1/projects/"+p.ID, "", cookie, "")
	if resp.code != http.StatusOK {
		t.Fatalf("get project status = %d, body = %s", resp.code, resp.body)
	}
	var project projectJSON
	resp.json(t, &project)
	if len(project.Groups) != 0 {
		t.Fatalf("project groups = %v, want empty", project.Groups)
	}
	if got, ok := backend.sessionProject("chat-1"); !ok || got != p.ID {
		t.Fatalf("chat project = %q (found %v), want %q", got, ok, p.ID)
	}
	resp = serveTeam(t, s, http.MethodGet, "/v1/teams/alpha-team", "", cookie, "")
	if resp.code != http.StatusNotFound {
		t.Fatalf("deleted team GET status = %d, body = %s", resp.code, resp.body)
	}

	// Deleting a group that is not in the project is 404.
	resp = serveProject(t, s, http.MethodDelete, "/v1/projects/"+p.ID+"/groups/alpha-team", "", cookie, csrf)
	assertProjectError(t, resp, http.StatusNotFound, "not_found")
	resp = serveProject(t, s, http.MethodDelete, "/v1/projects/missing/groups/alpha-team", "", cookie, csrf)
	assertProjectError(t, resp, http.StatusNotFound, "project_not_found")
}

func TestProjectGroupRoutesUnavailableWithoutPort(t *testing.T) {
	s, cookie, csrf := newLoggedInSessionServer(t, newFakeWebBackend())
	for _, tc := range []struct {
		method string
		target string
		body   string
		csrf   string
	}{
		{http.MethodGet, "/v1/projects/x/groups", "", ""},
		{http.MethodPost, "/v1/projects/x/groups", "{}", csrf},
		{http.MethodDelete, "/v1/projects/x/groups/alpha-team", "", csrf},
	} {
		resp := serveProject(t, s, tc.method, tc.target, tc.body, cookie, tc.csrf)
		assertProjectError(t, resp, http.StatusServiceUnavailable, "projects_unavailable")
	}
}

func TestProjectGroupLiveFrameForwarding(t *testing.T) {
	frame := frameJSONFromLive(core.LiveFrame{
		SessionID: "root", TurnID: "t1", Kind: "queue", Queue: []string{"lana", "coder"},
	}, "root", nil)
	if frame.Kind != "queue" || !reflect.DeepEqual(frame.Queue, []string{"lana", "coder"}) {
		t.Fatalf("queue frame = %+v", frame)
	}
	data, err := json.Marshal(frame)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"queue":["lana","coder"]`) {
		t.Fatalf("queue frame JSON = %s", data)
	}
	end := frameJSONFromLive(core.LiveFrame{SessionID: "root", TurnID: "t1", Kind: "speaker_end", Name: "lana"}, "root", nil)
	if end.Kind != "speaker_end" || end.Name != "lana" {
		t.Fatalf("speaker_end frame = %+v", end)
	}
	empty := frameJSONFromLive(core.LiveFrame{SessionID: "root", Kind: "queue"}, "root", nil)
	data, err = json.Marshal(empty)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"queue":`) {
		t.Fatalf("empty queue is not omitted: %s", data)
	}
}
