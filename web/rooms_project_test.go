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

// An omitted project targets the no-project chat: the newest no-project
// session is reused even when a project session is newer, and when only
// project sessions exist a no-project session is created.
func TestRoomSendOmittedProjectUsesNoProjectSession(t *testing.T) {
	backend := newFakeWebBackend()
	backend.agentNames["dana"] = true
	backend.agents = []Agent{{Name: "dana", Kind: "agent"}}
	none := backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", CreatedAt: 1000, UpdatedAt: 1000})
	backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", Project: "p1", CreatedAt: 2000, UpdatedAt: 2000})
	s, cookie, csrf := newLoggedInSessionServer(t, backend)

	out := sendRoomMessage(t, s, cookie, csrf, "dana", `{"text":"hi"}`)
	if out.Created || out.SessionID != none.ID {
		t.Fatalf("omitted-project send = %+v, want no-project %s", out, none.ID)
	}

	out = sendRoomMessage(t, s, cookie, csrf, "dana", `{"text":"new","new_topic":true}`)
	if !out.Created {
		t.Fatalf("omitted-project new topic = %+v, want created", out)
	}
	info, ok := fakeSessionInfo(backend, out.SessionID)
	if !ok || info.Workspace != "/tmp/workspaces/dana" || info.Project != "" {
		t.Fatalf("new topic session = %+v, ok = %v", info, ok)
	}

	// Only a project session exists: an omitted project creates a no-project
	// session instead of reusing it.
	only := newFakeWebBackend()
	only.agentNames["dana"] = true
	only.agents = []Agent{{Name: "dana", Kind: "agent"}}
	only.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", Project: "p1", CreatedAt: 2000, UpdatedAt: 2000})
	s2, cookie2, csrf2 := newLoggedInSessionServer(t, only)

	out = sendRoomMessage(t, s2, cookie2, csrf2, "dana", `{"text":"hi"}`)
	if !out.Created || out.SessionID == "" {
		t.Fatalf("omitted-project send with only a project session = %+v, want created", out)
	}
	info, ok = fakeSessionInfo(only, out.SessionID)
	if !ok || info.Project != "" || info.Workspace != "/tmp/workspaces/dana" {
		t.Fatalf("created no-project session = %+v, ok = %v", info, ok)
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

// GET /v1/rooms carries presence.project from the presence session (spec 94):
// waiting, working and problem on a project session report that project, a
// child session reports its root's project, a presence without a session has
// no project, and room rows have no top-level project key.
func TestRoomListProjectField(t *testing.T) {
	t.Run("working project", func(t *testing.T) {
		backend := newFakeWebBackend()
		backend.agents = []Agent{{Name: "dana", Kind: "agent"}}
		info := backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", Project: "p1", Status: "running", CreatedAt: 1000, UpdatedAt: 2000})
		s, cookie, _ := newLoggedInSessionServer(t, backend)
		row := roomRowForTest(t, s, cookie, "dana")
		if row.Presence.State != "working" || row.Presence.SessionID != info.ID || row.Presence.Project != "p1" ||
			row.Presence.ProjectAgent != "dana" || row.Presence.ProjectSessionID != info.ID {
			t.Fatalf("presence = %+v, want working on %s in p1", row.Presence, info.ID)
		}
	})

	t.Run("problem project", func(t *testing.T) {
		backend := newFakeWebBackend()
		backend.agents = []Agent{{Name: "dana", Kind: "agent"}}
		info := backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", Project: "p2", CreatedAt: 1000, UpdatedAt: 3000})
		addSessionEvent(t, backend, info.ID, core.KindTurnEnd, core.TurnEnd{V: 1, TurnID: "t1", Reason: "error", Error: &core.PayloadError{Class: "provider", Message: "boom"}})
		s, cookie, _ := newLoggedInSessionServer(t, backend)
		row := roomRowForTest(t, s, cookie, "dana")
		if row.Presence.State != "problem" || row.Presence.SessionID != info.ID || row.Presence.Project != "p2" ||
			row.Presence.ProjectAgent != "dana" || row.Presence.ProjectSessionID != info.ID {
			t.Fatalf("presence = %+v, want problem on %s in p2", row.Presence, info.ID)
		}
	})

	t.Run("waiting project", func(t *testing.T) {
		backend := newFakeWebBackend()
		backend.agents = []Agent{{Name: "dana", Kind: "agent"}}
		info := backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", Project: "p3", Status: "running", CreatedAt: 1000, UpdatedAt: 2000})
		s, cookie, _ := newLoggedInSessionServer(t, backend)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			_ = s.Approvals().Ask(ctx, core.ApprovalRequest{SessionID: info.ID, ToolName: "bash", Risk: core.RiskExec})
		}()
		waitForOpenApproval(t, s)
		row := roomRowForTest(t, s, cookie, "dana")
		if row.Presence.State != "waiting" || row.Presence.SessionID != info.ID || row.Presence.Project != "p3" ||
			row.Presence.ProjectAgent != "dana" || row.Presence.ProjectSessionID != info.ID {
			t.Fatalf("presence = %+v, want waiting on %s in p3", row.Presence, info.ID)
		}
		cancel()
		waitForNoApproval(t, s)
	})

	t.Run("child project", func(t *testing.T) {
		backend := newFakeWebBackend()
		backend.agents = []Agent{{Name: "dana", Kind: "agent"}, {Name: "lana", Kind: "agent"}}
		root := backend.addSession(core.SessionInfo{ID: id.New(), Agent: "lana", Channel: "web", Address: "owner", Project: "p4", CreatedAt: 1000, UpdatedAt: 2000})
		child := backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", ParentSessionID: root.ID, Status: "running", CreatedAt: 2000, UpdatedAt: 3000})
		s, cookie, _ := newLoggedInSessionServer(t, backend)
		row := roomRowForTest(t, s, cookie, "dana")
		if row.Presence.State != "working" || row.Presence.SessionID != child.ID || row.Presence.Project != "p4" ||
			row.Presence.ProjectAgent != root.Agent || row.Presence.ProjectSessionID != root.ID {
			t.Fatalf("presence = %+v, want working on child %s with root project p4", row.Presence, child.ID)
		}
	})

	t.Run("no session", func(t *testing.T) {
		backend := newFakeWebBackend()
		backend.agents = []Agent{{Name: "dana", Kind: "agent"}}
		s, cookie, _ := newLoggedInSessionServer(t, backend)
		row := roomRowForTest(t, s, cookie, "dana")
		if row.Presence.SessionID != "" || row.Presence.Project != "" ||
			row.Presence.ProjectAgent != "" || row.Presence.ProjectSessionID != "" {
			t.Fatalf("presence = %+v, want no session or project", row.Presence)
		}
	})

	// Raw JSON: no top-level project key on any row, and an empty presence
	// project is omitted.
	backend := newFakeWebBackend()
	backend.agents = []Agent{
		{Name: "dana", Kind: "agent"},
		{Name: "bobby", Kind: "agent"},
	}
	dana := backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", Project: "p1", Status: "running", CreatedAt: 1000, UpdatedAt: 2000})
	s, cookie, _ := newLoggedInSessionServer(t, backend)
	rr := serveAuth(s, sessionTestRequest(http.MethodGet, "/v1/rooms", "", cookie, ""))
	var raw struct {
		Rooms []map[string]any `json:"rooms"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &raw); err != nil {
		t.Fatalf("body %q: %v", rr.Body.String(), err)
	}
	for _, room := range raw.Rooms {
		if _, present := room["project"]; present {
			t.Fatalf("room %v has a top-level project key: %v", room["name"], room["project"])
		}
		name, _ := room["name"].(string)
		presence, _ := room["presence"].(map[string]any)
		switch name {
		case "dana":
			if presence["project"] != "p1" || presence["project_agent"] != "dana" || presence["project_session_id"] != dana.ID {
				t.Fatalf("dana raw presence = %v, want p1 on dana %s", presence, dana.ID)
			}
		case "bobby":
			for _, key := range []string{"project", "project_agent", "project_session_id"} {
				if _, present := presence[key]; present {
					t.Fatalf("bobby raw presence has %s: %v", key, presence[key])
				}
			}
		}
	}
}

// A newer project session changes neither the preview, unread, nor
// last_active_at of the room row, but presence still shows it as working with
// its project (spec 94).
func TestRoomRowIgnoresProjectSessionForTimeline(t *testing.T) {
	backend := newFakeWebBackend()
	backend.agents = []Agent{{Name: "dana", Kind: "agent"}}
	now := time.Now().UnixMilli()
	none := backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", CreatedAt: now - 10000, UpdatedAt: now - 10000})
	backend.appendEvent(none.ID, core.SessionEvent{Kind: core.KindAssistantMessage, CreatedAt: now - 10000, Payload: json.RawMessage(`{"v":1,"content":[{"type":"text","text":"chat reply"}]}`)})
	proj := backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", Project: "p1", Status: "running", CreatedAt: now - 1000, UpdatedAt: now - 1000})
	backend.appendEvent(proj.ID, core.SessionEvent{Kind: core.KindAssistantMessage, CreatedAt: now - 1000, Payload: json.RawMessage(`{"v":1,"content":[{"type":"text","text":"project reply"}]}`)})
	s, cookie, _ := newLoggedInSessionServer(t, backend)

	row := roomRowForTest(t, s, cookie, "dana")
	if row.LastActiveAt != none.UpdatedAt {
		t.Fatalf("last_active_at = %d, want no-project %d", row.LastActiveAt, none.UpdatedAt)
	}
	if row.LastMessage == nil || row.LastMessage.SessionID != none.ID || row.LastMessage.Preview != "chat reply" {
		t.Fatalf("last_message = %+v, want no-project session %s", row.LastMessage, none.ID)
	}
	if row.Unread != 1 {
		t.Fatalf("unread = %d, want 1 (project reply must not count)", row.Unread)
	}
	if row.Presence.State != "working" || row.Presence.SessionID != proj.ID || row.Presence.Project != "p1" {
		t.Fatalf("presence = %+v, want working on project session %s", row.Presence, proj.ID)
	}
}

// A cleared room still lists and accepts sends in its older project sessions,
// while its no-project sessions stay cleared (spec 94).
func TestRoomClearLeavesProjectSessions(t *testing.T) {
	backend := newProjectSessionFake()
	backend.agentNames["dana"] = true
	backend.agents = []Agent{{Name: "dana", Kind: "agent"}}
	proj := backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", Project: "p1", CreatedAt: 1000, UpdatedAt: 1500})
	oldNone := backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", CreatedAt: 1200, UpdatedAt: 1300})
	s, cookie, csrf := newLoggedInSessionServer(t, backend)
	backend.mu.Lock()
	backend.roomCleared["dana"] = 2000
	backend.mu.Unlock()

	page := segmentsForTest(t, s, cookie, "/v1/rooms/dana/segments?project=p1")
	if len(page.Segments) != 1 || page.Segments[0].SessionID != proj.ID {
		t.Fatalf("project segments after clear = %+v, want %s", page.Segments, proj.ID)
	}
	nonePage := segmentsForTest(t, s, cookie, "/v1/rooms/dana/segments?project=none")
	if len(nonePage.Segments) != 0 {
		t.Fatalf("no-project segments after clear = %+v, want none", nonePage.Segments)
	}
	all := segmentsForTest(t, s, cookie, "/v1/rooms/dana/segments")
	if len(all.Segments) != 0 {
		t.Fatalf("all segments after clear = %+v, want none", all.Segments)
	}

	body := fmt.Sprintf(`{"text":"older topic","project":"p1","session_id":%q}`, proj.ID)
	if out := sendRoomMessage(t, s, cookie, csrf, "dana", body); out.Created || out.SessionID != proj.ID {
		t.Fatalf("project topic send after clear = %+v, want %s", out, proj.ID)
	}
	if out := sendRoomMessage(t, s, cookie, csrf, "dana", `{"text":"in p1","project":"p1"}`); out.Created || out.SessionID != proj.ID {
		t.Fatalf("project send after clear = %+v, want %s", out, proj.ID)
	}

	// The no-project chat stays cleared: the next send creates a new session.
	out := sendRoomMessage(t, s, cookie, csrf, "dana", `{"text":"fresh"}`)
	if !out.Created || out.SessionID == oldNone.ID || out.SessionID == "" {
		t.Fatalf("no-project send after clear = %+v, want a new session", out)
	}
	if info, ok := fakeSessionInfo(backend.fakeWebBackend, out.SessionID); !ok || info.Project != "" {
		t.Fatalf("created session = %+v, ok = %v", info, ok)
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
