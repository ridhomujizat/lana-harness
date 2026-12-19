package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/id"
)

// projectSessionFake is the room test backend with the optional
// ProjectSessionCreator port (spec 94). A plain fakeWebBackend lacks the
// method, so the 503 projects_unavailable path stays testable.
type projectSessionFake struct {
	*fakeWebBackend
	createProjectErr error
	projectCreates   []projectCreateCall
}

type projectCreateCall struct {
	agent   string
	project string
}

func newProjectSessionFake() *projectSessionFake {
	return &projectSessionFake{fakeWebBackend: newFakeWebBackend()}
}

func (f *projectSessionFake) CreateProjectSession(_ context.Context, agent, project string) (core.SessionInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.projectCreates = append(f.projectCreates, projectCreateCall{agent: agent, project: project})
	if f.createProjectErr != nil {
		return core.SessionInfo{}, f.createProjectErr
	}
	now := time.Now().UnixMilli()
	info := f.addSessionLocked(core.SessionInfo{
		Agent:     agent,
		Channel:   "web",
		Address:   "owner",
		Workspace: "/projects/" + project,
		Project:   project,
		CreatedAt: now,
		UpdatedAt: now,
	})
	return info, nil
}

func (f *projectSessionFake) projectCreateCalls() []projectCreateCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]projectCreateCall(nil), f.projectCreates...)
}

func fakeSessionInfo(backend *fakeWebBackend, sessionID string) (core.SessionInfo, bool) {
	backend.mu.Lock()
	defer backend.mu.Unlock()
	return backend.find(sessionID)
}

func sendRoomMessage(t *testing.T, s *Server, cookie *http.Cookie, csrf, room, body string) roomSendResponse {
	t.Helper()
	rr := serveAuth(s, sessionTestRequest(http.MethodPost, "/v1/rooms/"+room+"/messages", body, cookie, csrf))
	if rr.Code != http.StatusOK {
		t.Fatalf("POST /v1/rooms/%s/messages status = %d, body = %q", room, rr.Code, rr.Body.String())
	}
	var out roomSendResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("body %q: %v", rr.Body.String(), err)
	}
	return out
}

// REQ-PJ-008, REQ-PJ-013: a send with a project targets the newest top-level
// web/owner session of that project, "" targets a no-project session, and an
// unknown project creates a session through ProjectSessionCreator.
func TestRoomSendWithProjectSelectsSession(t *testing.T) {
	backend := newProjectSessionFake()
	backend.agentNames["dana"] = true
	backend.agents = []Agent{{Name: "dana", Kind: "agent"}}
	p1Old := backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", Project: "p1", CreatedAt: 1000, UpdatedAt: 1000})
	p1New := backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", Project: "p1", CreatedAt: 2000, UpdatedAt: 2000})
	p2 := backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", Project: "p2", CreatedAt: 3000, UpdatedAt: 3000})
	none := backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", CreatedAt: 4000, UpdatedAt: 4000})
	// A newer child session is never a room target.
	backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", Project: "p1", ParentSessionID: "parent", CreatedAt: 9000, UpdatedAt: 9000})

	s, cookie, csrf := newLoggedInSessionServer(t, backend)

	out := sendRoomMessage(t, s, cookie, csrf, "dana", `{"text":"in p1","project":"p1"}`)
	if out.Created || out.SessionID != p1New.ID {
		t.Fatalf("project p1 send = %+v, want existing %s", out, p1New.ID)
	}
	out = sendRoomMessage(t, s, cookie, csrf, "dana", `{"text":"in none","project":""}`)
	if out.Created || out.SessionID != none.ID {
		t.Fatalf("no-project send = %+v, want existing %s", out, none.ID)
	}
	out = sendRoomMessage(t, s, cookie, csrf, "dana", `{"text":"in p2","project":"p2"}`)
	if out.Created || out.SessionID != p2.ID {
		t.Fatalf("project p2 send = %+v, want existing %s", out, p2.ID)
	}

	out = sendRoomMessage(t, s, cookie, csrf, "dana", `{"text":"in p3","project":"p3"}`)
	if !out.Created || out.SessionID == "" {
		t.Fatalf("project p3 send = %+v, want created", out)
	}
	info, ok := fakeSessionInfo(backend.fakeWebBackend, out.SessionID)
	if !ok || info.Project != "p3" || info.Workspace != "/projects/p3" {
		t.Fatalf("created project session = %+v, ok = %v", info, ok)
	}
	calls := backend.projectCreateCalls()
	if len(calls) != 1 || calls[0] != (projectCreateCall{agent: "dana", project: "p3"}) {
		t.Fatalf("CreateProjectSession calls = %+v", calls)
	}
	backend.mu.Lock()
	p1Texts := append([]string(nil), backend.sentText[p1New.ID]...)
	oldTexts := append([]string(nil), backend.sentText[p1Old.ID]...)
	backend.mu.Unlock()
	if len(p1Texts) != 1 || p1Texts[0] != "in p1" || len(oldTexts) != 0 {
		t.Fatalf("p1 sends = %+v, p1Old = %+v", p1Texts, oldTexts)
	}

	body := fmt.Sprintf(`{"text":"older topic","project":"p1","session_id":%q}`, p1Old.ID)
	out = sendRoomMessage(t, s, cookie, csrf, "dana", body)
	if out.Created || out.SessionID != p1Old.ID {
		t.Fatalf("selected topic = %+v, want %s", out, p1Old.ID)
	}
	for _, invalid := range []core.SessionInfo{
		p2,
		backend.addSession(core.SessionInfo{Agent: "other", Channel: "web", Address: "owner", Project: "p1"}),
		backend.addSession(core.SessionInfo{Agent: "dana", Channel: "web", Address: "owner", Project: "p1", ParentSessionID: p1Old.ID}),
		backend.addSession(core.SessionInfo{Agent: "dana", Channel: "cli", Address: "owner", Project: "p1"}),
	} {
		body := fmt.Sprintf(`{"text":"wrong topic","project":"p1","session_id":%q}`, invalid.ID)
		rr := serveAuth(s, sessionTestRequest(http.MethodPost, "/v1/rooms/dana/messages", body, cookie, csrf))
		if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "topic_unavailable") {
			t.Fatalf("wrong topic %s: %d %s", invalid.ID, rr.Code, rr.Body.String())
		}
	}
}

// REQ-PJ-013: an explicit empty project is the Desk; a new topic there uses the
// existing CreateSession path and leaves the desk workspace untouched.
func TestRoomSendEmptyProjectNewTopicUsesDesk(t *testing.T) {
	backend := newProjectSessionFake()
	backend.agentNames["dana"] = true
	backend.agents = []Agent{{Name: "dana", Kind: "agent"}}
	s, cookie, csrf := newLoggedInSessionServer(t, backend)

	out := sendRoomMessage(t, s, cookie, csrf, "dana", `{"text":"desk","project":"","new_topic":true}`)
	if !out.Created {
		t.Fatalf("empty-project new topic = %+v, want created", out)
	}
	info, ok := fakeSessionInfo(backend.fakeWebBackend, out.SessionID)
	if !ok || info.Workspace != "/tmp/workspaces/dana" || info.Project != "" {
		t.Fatalf("desk session = %+v, ok = %v", info, ok)
	}
	if calls := backend.projectCreateCalls(); len(calls) != 0 {
		t.Fatalf("CreateProjectSession calls = %+v, want none", calls)
	}
}

// When project is omitted the old behavior stays: the newest web/owner session
// of any project is reused, and a new topic creates via CreateSession.
func TestRoomSendOmittedProjectKeepsOldBehavior(t *testing.T) {
	backend := newFakeWebBackend()
	backend.agentNames["dana"] = true
	backend.agents = []Agent{{Name: "dana", Kind: "agent"}}
	older := backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", Project: "p1", CreatedAt: 1000, UpdatedAt: 1000})
	newest := backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", Project: "p2", CreatedAt: 2000, UpdatedAt: 2000})
	s, cookie, csrf := newLoggedInSessionServer(t, backend)

	out := sendRoomMessage(t, s, cookie, csrf, "dana", `{"text":"hi"}`)
	if out.Created || out.SessionID != newest.ID {
		t.Fatalf("omitted-project send = %+v, want newest %s", out, newest.ID)
	}
	if older.ID == newest.ID {
		t.Fatal("test setup has identical sessions")
	}

	out = sendRoomMessage(t, s, cookie, csrf, "dana", `{"text":"new","new_topic":true}`)
	if !out.Created {
		t.Fatalf("omitted-project new topic = %+v, want created", out)
	}
	info, ok := fakeSessionInfo(backend, out.SessionID)
	if !ok || info.Workspace != "/tmp/workspaces/dana" || info.Project != "" {
		t.Fatalf("new topic session = %+v, ok = %v", info, ok)
	}
}

// new_topic with a project always creates a new project session even when an
// existing one matches.
func TestRoomSendWithProjectNewTopicCreates(t *testing.T) {
	backend := newProjectSessionFake()
	backend.agentNames["dana"] = true
	backend.agents = []Agent{{Name: "dana", Kind: "agent"}}
	existing := backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", Project: "p1", CreatedAt: 1000, UpdatedAt: 1000})
	s, cookie, csrf := newLoggedInSessionServer(t, backend)

	out := sendRoomMessage(t, s, cookie, csrf, "dana", `{"text":"hi","new_topic":true,"project":"p1"}`)
	if !out.Created || out.SessionID == existing.ID || out.SessionID == "" {
		t.Fatalf("new topic with project = %+v, existing %s", out, existing.ID)
	}
	info, ok := fakeSessionInfo(backend.fakeWebBackend, out.SessionID)
	if !ok || info.Project != "p1" || info.Workspace != "/projects/p1" {
		t.Fatalf("created session = %+v, ok = %v", info, ok)
	}
	if calls := backend.projectCreateCalls(); len(calls) != 1 {
		t.Fatalf("CreateProjectSession calls = %+v, want 1", calls)
	}
}

// The project error mapping of spec 94: 404 project_not_found and 409
// project_archived / folder_missing / not_in_project, both wrapped sentinels
// and message-only errors.
func TestRoomSendProjectErrorMapping(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"not found", core.ErrNotFound, http.StatusNotFound, "project_not_found"},
		{"wrapped not found", fmt.Errorf("project p1: %w", core.ErrNotFound), http.StatusNotFound, "project_not_found"},
		{"archived", ErrProjectArchived, http.StatusConflict, "project_archived"},
		{"wrapped archived", fmt.Errorf("project p1: %w", ErrProjectArchived), http.StatusConflict, "project_archived"},
		{"folder missing", ErrFolderMissing, http.StatusConflict, "folder_missing"},
		{"wrapped folder missing", fmt.Errorf("project p1: %w", ErrFolderMissing), http.StatusConflict, "folder_missing"},
		{"not in project", ErrNotInProject, http.StatusConflict, "not_in_project"},
		{"wrapped not in project", fmt.Errorf("project p1: %w", ErrNotInProject), http.StatusConflict, "not_in_project"},
		{"message archived", errors.New("project is archived"), http.StatusConflict, "project_archived"},
		{"message folder missing", errors.New("project folder not found"), http.StatusConflict, "folder_missing"},
		{"message not in project", errors.New("agent is not in project"), http.StatusConflict, "not_in_project"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			backend := newProjectSessionFake()
			backend.agentNames["dana"] = true
			backend.agents = []Agent{{Name: "dana", Kind: "agent"}}
			backend.createProjectErr = tc.err
			s, cookie, csrf := newLoggedInSessionServer(t, backend)

			rr := serveAuth(s, sessionTestRequest(http.MethodPost, "/v1/rooms/dana/messages", `{"text":"hi","project":"p1"}`, cookie, csrf))
			assertAuthError(t, rr, tc.status, tc.code)
			if calls := backend.projectCreateCalls(); len(calls) != 1 {
				t.Fatalf("CreateProjectSession calls = %+v, want 1", calls)
			}
		})
	}
}

// Sending into an existing project session whose project became archived, lost
// its folder, or excludes the agent answers 409 (spec 94).
func TestRoomSendExistingProjectSessionProjectErrors(t *testing.T) {
	cases := []struct {
		name string
		err  error
		code string
	}{
		{"archived", fmt.Errorf("project p1: %w", ErrProjectArchived), "project_archived"},
		{"folder missing", fmt.Errorf("project p1: %w", ErrFolderMissing), "folder_missing"},
		{"not in project", fmt.Errorf("project p1: %w", ErrNotInProject), "not_in_project"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			backend := newProjectSessionFake()
			backend.agentNames["dana"] = true
			backend.agents = []Agent{{Name: "dana", Kind: "agent"}}
			existing := backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", Project: "p1", CreatedAt: 1000, UpdatedAt: 1000})
			backend.replyErr[existing.ID] = tc.err
			s, cookie, csrf := newLoggedInSessionServer(t, backend)

			rr := serveAuth(s, sessionTestRequest(http.MethodPost, "/v1/rooms/dana/messages", `{"text":"hi","project":"p1"}`, cookie, csrf))
			assertAuthError(t, rr, http.StatusConflict, tc.code)

			rr = serveAuth(s, sessionTestRequest(http.MethodPost, "/v1/sessions/"+existing.ID+"/messages", `{"text":"hi"}`, cookie, csrf))
			assertAuthError(t, rr, http.StatusConflict, tc.code)

			if calls := backend.projectCreateCalls(); len(calls) != 0 {
				t.Fatalf("CreateProjectSession calls = %+v, want none", calls)
			}
		})
	}
}

// Without the ProjectSessionCreator port a non-empty project that needs a new
// session answers 503 projects_unavailable; reusing an existing project session
// still works.
func TestRoomSendProjectUnavailableWithoutPort(t *testing.T) {
	backend := newFakeWebBackend()
	backend.agentNames["dana"] = true
	backend.agents = []Agent{{Name: "dana", Kind: "agent"}}
	s, cookie, csrf := newLoggedInSessionServer(t, backend)

	rr := serveAuth(s, sessionTestRequest(http.MethodPost, "/v1/rooms/dana/messages", `{"text":"hi","project":"p1"}`, cookie, csrf))
	assertAuthError(t, rr, http.StatusServiceUnavailable, "projects_unavailable")

	existing := backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", Project: "p1", CreatedAt: 1000, UpdatedAt: 1000})
	out := sendRoomMessage(t, s, cookie, csrf, "dana", `{"text":"again","project":"p1"}`)
	if out.Created || out.SessionID != existing.ID {
		t.Fatalf("existing project session send = %+v, want %s", out, existing.ID)
	}
}

// GET /v1/rooms/{name}/segments filters by ?project=<id> and ?project=none and
// includes each segment's project (spec 94).
func TestRoomSegmentsProjectFilter(t *testing.T) {
	backend := newFakeWebBackend()
	backend.agents = []Agent{{Name: "dana", Kind: "agent"}}
	p1Old := backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", Project: "p1", CreatedAt: 1000, UpdatedAt: 1000})
	none := backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", CreatedAt: 2000, UpdatedAt: 3000})
	p2 := backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", Project: "p2", CreatedAt: 2000, UpdatedAt: 2000})
	p1New := backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", Project: "p1", CreatedAt: 4000, UpdatedAt: 4000})
	s, cookie, _ := newLoggedInSessionServer(t, backend)

	all := segmentsForTest(t, s, cookie, "/v1/rooms/dana/segments")
	if len(all.Segments) != 4 {
		t.Fatalf("all segments = %+v", all.Segments)
	}
	byID := map[string]segmentJSON{}
	for _, seg := range all.Segments {
		byID[seg.SessionID] = seg
	}
	if byID[p1Old.ID].Project != "p1" || byID[p1New.ID].Project != "p1" || byID[p2.ID].Project != "p2" || byID[none.ID].Project != "" {
		t.Fatalf("segment projects = %+v", all.Segments)
	}

	filtered := segmentsForTest(t, s, cookie, "/v1/rooms/dana/segments?project=p1")
	if len(filtered.Segments) != 2 || filtered.Segments[0].SessionID != p1Old.ID || filtered.Segments[1].SessionID != p1New.ID {
		t.Fatalf("project p1 segments = %+v", filtered.Segments)
	}
	if filtered.Segments[0].Project != "p1" || filtered.Segments[1].Project != "p1" {
		t.Fatalf("project field missing = %+v", filtered.Segments)
	}

	nonePage := segmentsForTest(t, s, cookie, "/v1/rooms/dana/segments?project=none")
	if len(nonePage.Segments) != 1 || nonePage.Segments[0].SessionID != none.ID {
		t.Fatalf("project none segments = %+v", nonePage.Segments)
	}

	rr := serveAuth(s, sessionTestRequest(http.MethodGet, "/v1/rooms/dana/segments?project=none", "", cookie, ""))
	var raw struct {
		Segments []map[string]any `json:"segments"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &raw); err != nil {
		t.Fatalf("body %q: %v", rr.Body.String(), err)
	}
	if len(raw.Segments) != 1 || raw.Segments[0]["project"] != nil {
		t.Fatalf("no-project segment raw JSON = %+v, want project omitted", raw.Segments)
	}
}

// GET /v1/rooms sets each item's project from the room's newest top-level web
// session, omitted when empty (spec 94).
func TestRoomListProjectField(t *testing.T) {
	backend := newFakeWebBackend()
	backend.agents = []Agent{
		{Name: "dana", Kind: "agent"},
		{Name: "bobby", Kind: "agent"},
	}
	backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", Project: "p2", CreatedAt: 1500, UpdatedAt: 1500})
	backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", Project: "p1", CreatedAt: 2000, UpdatedAt: 2000})
	// A newer non-web session does not decide the room's project.
	backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "telegram", Address: "1", Project: "p3", CreatedAt: 5000, UpdatedAt: 5000})
	backend.addSession(core.SessionInfo{ID: id.New(), Agent: "bobby", Channel: "web", Address: "owner", CreatedAt: 1000, UpdatedAt: 1000})
	s, cookie, _ := newLoggedInSessionServer(t, backend)

	if row := roomRowForTest(t, s, cookie, "dana"); row.Project != "p1" {
		t.Fatalf("dana project = %q, want p1", row.Project)
	}
	if row := roomRowForTest(t, s, cookie, "bobby"); row.Project != "" {
		t.Fatalf("bobby project = %q, want empty", row.Project)
	}

	rr := serveAuth(s, sessionTestRequest(http.MethodGet, "/v1/rooms", "", cookie, ""))
	var raw struct {
		Rooms []map[string]any `json:"rooms"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &raw); err != nil {
		t.Fatalf("body %q: %v", rr.Body.String(), err)
	}
	for _, room := range raw.Rooms {
		name, _ := room["name"].(string)
		_, present := room["project"]
		switch name {
		case "dana":
			if room["project"] != "p1" {
				t.Fatalf("dana raw project = %v, want p1", room["project"])
			}
		case "bobby":
			if present {
				t.Fatalf("bobby raw room has project: %v", room["project"])
			}
		}
	}
}

// Session JSON gains "project" and omits it when empty (spec 94).
func TestSessionJSONProjectField(t *testing.T) {
	backend := newFakeWebBackend()
	withProject := backend.addSession(core.SessionInfo{ID: id.New(), Agent: "coder", Channel: "web", Address: "owner", Project: "p1", Title: "proj chat", CreatedAt: 1000, UpdatedAt: 1000})
	noProject := backend.addSession(core.SessionInfo{ID: id.New(), Agent: "coder", Channel: "cli", Address: "/w", Title: "desk chat", CreatedAt: 2000, UpdatedAt: 2000})
	s, cookie, _ := newLoggedInSessionServer(t, backend)

	rr := serveAuth(s, sessionTestRequest(http.MethodGet, "/v1/sessions", "", cookie, ""))
	if rr.Code != http.StatusOK {
		t.Fatalf("list status = %d, body = %q", rr.Code, rr.Body.String())
	}
	var list listSessionsResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &list); err != nil {
		t.Fatalf("body %q: %v", rr.Body.String(), err)
	}
	projects := map[string]string{}
	for _, session := range list.Sessions {
		projects[session.ID] = session.Project
	}
	if projects[withProject.ID] != "p1" || projects[noProject.ID] != "" {
		t.Fatalf("session projects = %+v", projects)
	}

	rr = serveAuth(s, sessionTestRequest(http.MethodGet, "/v1/sessions/"+withProject.ID, "", cookie, ""))
	if rr.Code != http.StatusOK {
		t.Fatalf("detail status = %d, body = %q", rr.Code, rr.Body.String())
	}
	var detail sessionDetailJSON
	if err := json.Unmarshal(rr.Body.Bytes(), &detail); err != nil {
		t.Fatalf("body %q: %v", rr.Body.String(), err)
	}
	if detail.Project != "p1" {
		t.Fatalf("detail project = %q, want p1", detail.Project)
	}

	rr = serveAuth(s, sessionTestRequest(http.MethodGet, "/v1/sessions/"+noProject.ID, "", cookie, ""))
	if rr.Code != http.StatusOK {
		t.Fatalf("detail status = %d, body = %q", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), `"project"`) {
		t.Fatalf("empty project is not omitted: %q", rr.Body.String())
	}
}
