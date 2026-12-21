package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/attach"
	"github.com/ridhomujizat/lana-harness/internal/id"
)

func multipartRoomUploadOrdered(t *testing.T, fields, files [][2]string, filesFirst bool) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	writeFields := func() {
		for _, field := range fields {
			if err := writer.WriteField(field[0], field[1]); err != nil {
				t.Fatal(err)
			}
		}
	}
	writeFiles := func() {
		for _, file := range files {
			part, err := writer.CreateFormFile("files", file[0])
			if err != nil {
				t.Fatal(err)
			}
			if _, err := part.Write([]byte(file[1])); err != nil {
				t.Fatal(err)
			}
		}
	}
	if filesFirst {
		writeFiles()
		writeFields()
	} else {
		writeFields()
		writeFiles()
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes(), writer.FormDataContentType()
}

func multipartRoomUpload(t *testing.T, fields, files [][2]string) ([]byte, string) {
	t.Helper()
	return multipartRoomUploadOrdered(t, fields, files, false)
}

func roomUploadRequest(room string, body []byte, contentType string, cookie *http.Cookie, csrf string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/v1/rooms/"+room+"/attachments", bytes.NewReader(body))
	req.Host = authTestAddr
	req.Header.Set("Content-Type", contentType)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	if csrf != "" {
		req.Header.Set(csrfHeaderName, csrf)
	}
	return req
}

func roomSessionCount(backend *fakeWebBackend) int {
	backend.mu.Lock()
	defer backend.mu.Unlock()
	return len(backend.sessions)
}

// 1B: the first upload to a room with no web session creates one and returns
// created=true; a second upload reuses that session with created=false.
func TestRoomUploadAttachmentsCreatesAndReusesSession(t *testing.T) {
	backend := newFakeWebBackend()
	backend.agentNames["dana"] = true
	backend.agents = []Agent{{Name: "dana", Kind: "agent"}}
	s, cookie, csrf := newLoggedInSessionServer(t, backend)

	body, contentType := multipartRoomUpload(t, nil, [][2]string{{"a.pdf", "pdf-bytes"}})
	rr := serveAuth(s, roomUploadRequest("dana", body, contentType, cookie, csrf))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", rr.Code, rr.Body.String())
	}
	var first roomAttachmentsResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &first); err != nil {
		t.Fatalf("body %q: %v", rr.Body.String(), err)
	}
	if !first.Created || first.SessionID == "" {
		t.Fatalf("first upload = %+v, want a created session", first)
	}
	if len(first.Attachments) != 1 {
		t.Fatalf("attachments = %+v", first.Attachments)
	}
	item := first.Attachments[0]
	if item.Path != "attachments/2026-11-01/a.pdf" || item.Name != "a.pdf" ||
		item.MediaType != "application/pdf" || item.Size != int64(len("pdf-bytes")) {
		t.Fatalf("attachment = %+v", item)
	}
	if count := roomSessionCount(backend); count != 1 {
		t.Fatalf("sessions = %d, want 1", count)
	}
	info, ok := fakeSessionInfo(backend, first.SessionID)
	if !ok || info.Agent != "dana" || info.Channel != "web" || info.Address != "owner" || info.Project != "" {
		t.Fatalf("created session = %+v, ok = %v", info, ok)
	}

	body, contentType = multipartRoomUpload(t, nil, [][2]string{{"b.png", "png-bytes"}})
	rr = serveAuth(s, roomUploadRequest("dana", body, contentType, cookie, csrf))
	if rr.Code != http.StatusOK {
		t.Fatalf("second status = %d, body = %q", rr.Code, rr.Body.String())
	}
	var second roomAttachmentsResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &second); err != nil {
		t.Fatalf("body %q: %v", rr.Body.String(), err)
	}
	if second.Created || second.SessionID != first.SessionID {
		t.Fatalf("second upload = %+v, want reused session %s", second, first.SessionID)
	}
	if count := roomSessionCount(backend); count != 1 {
		t.Fatalf("sessions after second upload = %d, want 1", count)
	}
	backend.mu.Lock()
	saved := append([]attach.Info(nil), backend.savedAttachments...)
	backend.mu.Unlock()
	if len(saved) != 2 || saved[0].Name != "a.pdf" || saved[1].Name != "b.png" {
		t.Fatalf("saved = %+v", saved)
	}
}

// 1B: optional fields new_topic and project select the session; validation and
// error codes match the session upload endpoint.
func TestRoomUploadAttachmentsOptions(t *testing.T) {
	cases := []struct {
		name          string
		room          string
		setup         func(*fakeWebBackend)
		fields        [][2]string
		files         [][2]string
		filesFirst    bool
		attachmentErr map[string]error
		wantStatus    int
		wantCode      string
		wantContains  []string
		check         func(t *testing.T, backend *fakeWebBackend, before int, response roomAttachmentsResponse)
	}{
		{
			name: "new topic creates a new session",
			setup: func(backend *fakeWebBackend) {
				backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", CreatedAt: 1000, UpdatedAt: 1000})
			},
			fields:     [][2]string{{"new_topic", "true"}},
			files:      [][2]string{{"a.pdf", "x"}},
			wantStatus: http.StatusOK,
			check: func(t *testing.T, backend *fakeWebBackend, before int, response roomAttachmentsResponse) {
				if !response.Created || response.SessionID == "" {
					t.Fatalf("response = %+v, want created", response)
				}
				if roomSessionCount(backend) != before+1 {
					t.Fatalf("sessions = %d, want %d", roomSessionCount(backend), before+1)
				}
			},
		},
		{
			name: "fields after files still select the session",
			setup: func(backend *fakeWebBackend) {
				backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", CreatedAt: 1000, UpdatedAt: 1000})
			},
			fields:     [][2]string{{"new_topic", "true"}},
			files:      [][2]string{{"a.pdf", "x"}},
			filesFirst: true,
			wantStatus: http.StatusOK,
			check: func(t *testing.T, backend *fakeWebBackend, before int, response roomAttachmentsResponse) {
				if !response.Created || roomSessionCount(backend) != before+1 {
					t.Fatalf("response = %+v, sessions = %d, want created and %d", response, roomSessionCount(backend), before+1)
				}
			},
		},
		{
			name: "empty project creates a no-project session",
			setup: func(backend *fakeWebBackend) {
				backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", Project: "p1", CreatedAt: 1000, UpdatedAt: 1000})
			},
			fields:     [][2]string{{"project", ""}},
			files:      [][2]string{{"a.pdf", "x"}},
			wantStatus: http.StatusOK,
			check: func(t *testing.T, backend *fakeWebBackend, before int, response roomAttachmentsResponse) {
				if !response.Created || roomSessionCount(backend) != before+1 {
					t.Fatalf("response = %+v, sessions = %d, want created and %d", response, roomSessionCount(backend), before+1)
				}
				info, ok := fakeSessionInfo(backend, response.SessionID)
				if !ok || info.Project != "" {
					t.Fatalf("created session = %+v, ok = %v, want no project", info, ok)
				}
			},
		},
		{
			name: "project selects that project session",
			setup: func(backend *fakeWebBackend) {
				backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", Project: "p1", CreatedAt: 1000, UpdatedAt: 1000})
			},
			fields:     [][2]string{{"project", "p1"}},
			files:      [][2]string{{"a.pdf", "x"}},
			wantStatus: http.StatusOK,
			check: func(t *testing.T, backend *fakeWebBackend, before int, response roomAttachmentsResponse) {
				if response.Created || roomSessionCount(backend) != before {
					t.Fatalf("response = %+v, sessions = %d, want reused", response, roomSessionCount(backend))
				}
				info, ok := fakeSessionInfo(backend, response.SessionID)
				if !ok || info.Project != "p1" {
					t.Fatalf("session = %+v, ok = %v, want project p1", info, ok)
				}
			},
		},
		{
			name:       "missing room is not found",
			room:       "missing",
			wantStatus: http.StatusNotFound,
			wantCode:   "room_not_found",
			fields:     nil,
			files:      [][2]string{{"a.pdf", "x"}},
		},
		{
			name:       "unknown field is rejected",
			fields:     [][2]string{{"other", "x"}},
			files:      [][2]string{{"a.pdf", "x"}},
			wantStatus: http.StatusBadRequest,
			wantCode:   "invalid_request",
		},
		{
			name:       "no files part is invalid",
			files:      nil,
			wantStatus: http.StatusBadRequest,
			wantCode:   "invalid_request",
		},
		{
			name:          "oversize file is rejected",
			files:         [][2]string{{"big.bin", "x"}},
			attachmentErr: map[string]error{"big.bin": fmt.Errorf("big.bin: %w", attach.ErrTooLarge)},
			wantStatus:    http.StatusRequestEntityTooLarge,
			wantCode:      "file_too_large",
			wantContains:  []string{"big.bin", "20 MB"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			backend := newFakeWebBackend()
			backend.agentNames["dana"] = true
			backend.agents = []Agent{{Name: "dana", Kind: "agent"}}
			if tc.setup != nil {
				tc.setup(backend)
			}
			for name, err := range tc.attachmentErr {
				backend.attachmentErr[name] = err
			}
			s, cookie, csrf := newLoggedInSessionServer(t, backend)
			room := tc.room
			if room == "" {
				room = "dana"
			}
			body, contentType := multipartRoomUploadOrdered(t, tc.fields, tc.files, tc.filesFirst)
			before := roomSessionCount(backend)
			rr := serveAuth(s, roomUploadRequest(room, body, contentType, cookie, csrf))
			if rr.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d, body = %q", rr.Code, tc.wantStatus, rr.Body.String())
			}
			if tc.wantCode != "" {
				envelope := decodeError(t, &httptestResponse{code: rr.Code, body: rr.Body.Bytes()})
				if envelope.Error.Code != tc.wantCode {
					t.Fatalf("code = %q, want %q", envelope.Error.Code, tc.wantCode)
				}
				for _, part := range tc.wantContains {
					if !strings.Contains(envelope.Error.Message, part) {
						t.Fatalf("message = %q, want %q", envelope.Error.Message, part)
					}
				}
				return
			}
			var response roomAttachmentsResponse
			if err := json.Unmarshal(rr.Body.Bytes(), &response); err != nil {
				t.Fatalf("body %q: %v", rr.Body.String(), err)
			}
			if tc.check != nil {
				tc.check(t, backend, before, response)
			}
		})
	}
}

// 1B: project errors map through writeRoomProjectError like handleRoomSend.
func TestRoomUploadAttachmentsProjectErrors(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"not found", core.ErrNotFound, http.StatusNotFound, "project_not_found"},
		{"archived", ErrProjectArchived, http.StatusConflict, "project_archived"},
		{"folder missing", ErrFolderMissing, http.StatusConflict, "folder_missing"},
		{"not in project", ErrNotInProject, http.StatusConflict, "not_in_project"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			backend := newProjectSessionFake()
			backend.agentNames["dana"] = true
			backend.agents = []Agent{{Name: "dana", Kind: "agent"}}
			backend.createProjectErr = tc.err
			s, cookie, csrf := newLoggedInSessionServer(t, backend)

			body, contentType := multipartRoomUpload(t, [][2]string{{"project", "p1"}}, [][2]string{{"a.pdf", "x"}})
			rr := serveAuth(s, roomUploadRequest("dana", body, contentType, cookie, csrf))
			assertAuthError(t, rr, tc.status, tc.code)
			if calls := backend.projectCreateCalls(); len(calls) != 1 {
				t.Fatalf("CreateProjectSession calls = %+v, want 1", calls)
			}
		})
	}
}

// 1B: a send with the session_id returned by a room upload lands in that
// session.
func TestRoomUploadThenSendWithSessionID(t *testing.T) {
	backend := newFakeWebBackend()
	backend.agentNames["dana"] = true
	backend.agents = []Agent{{Name: "dana", Kind: "agent"}}
	s, cookie, csrf := newLoggedInSessionServer(t, backend)

	body, contentType := multipartRoomUpload(t, nil, [][2]string{{"a.pdf", "pdf-bytes"}})
	rr := serveAuth(s, roomUploadRequest("dana", body, contentType, cookie, csrf))
	if rr.Code != http.StatusOK {
		t.Fatalf("upload status = %d, body = %q", rr.Code, rr.Body.String())
	}
	var uploaded roomAttachmentsResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &uploaded); err != nil {
		t.Fatalf("body %q: %v", rr.Body.String(), err)
	}
	path := uploaded.Attachments[0].Path
	backend.attachmentPaths[path] = "/tmp/a.pdf"

	payload, err := json.Marshal(map[string]any{
		"text":        "please read this",
		"attachments": []string{path},
		"session_id":  uploaded.SessionID,
	})
	if err != nil {
		t.Fatal(err)
	}
	out := sendRoomMessage(t, s, cookie, csrf, "dana", string(payload))
	if out.Created || out.SessionID != uploaded.SessionID {
		t.Fatalf("send = %+v, want session %s", out, uploaded.SessionID)
	}
	backend.mu.Lock()
	texts := append([]string(nil), backend.sentText[uploaded.SessionID]...)
	attachments := append([]string(nil), backend.sentAttachments[uploaded.SessionID]...)
	backend.mu.Unlock()
	if len(texts) != 1 || texts[0] != "please read this" {
		t.Fatalf("sent texts = %+v", texts)
	}
	if len(attachments) != 1 || attachments[0] != path {
		t.Fatalf("sent attachments = %+v", attachments)
	}
	if count := roomSessionCount(backend); count != 1 {
		t.Fatalf("sessions = %d, want 1", count)
	}
}

// 1B: session_id is accepted for a no-project conversation when the session is
// a top-level web/owner session of this room created after the clear time with
// a matching project; other sessions are rejected.
func TestRoomSendSessionIDForNoProject(t *testing.T) {
	backend := newFakeWebBackend()
	backend.agentNames["dana"] = true
	backend.agentNames["other"] = true
	backend.agents = []Agent{{Name: "dana", Kind: "agent"}, {Name: "other", Kind: "agent"}}
	backend.roomCleared["dana"] = 2000
	current := backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", CreatedAt: 5000, UpdatedAt: 5000})
	withProject := backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", Project: "p1", CreatedAt: 5000, UpdatedAt: 5000})
	other := backend.addSession(core.SessionInfo{ID: id.New(), Agent: "other", Channel: "web", Address: "owner", CreatedAt: 5000, UpdatedAt: 5000})
	cli := backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "cli", Address: "/w", CreatedAt: 5000, UpdatedAt: 5000})
	child := backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", ParentSessionID: current.ID, CreatedAt: 5000, UpdatedAt: 5000})
	cleared := backend.addSession(core.SessionInfo{ID: id.New(), Agent: "dana", Channel: "web", Address: "owner", CreatedAt: 1000, UpdatedAt: 1000})
	s, cookie, csrf := newLoggedInSessionServer(t, backend)

	cases := []struct {
		name        string
		body        string
		wantStatus  int
		wantCode    string
		wantSession string
	}{
		{
			name:        "no project field",
			body:        fmt.Sprintf(`{"text":"hi","session_id":%q}`, current.ID),
			wantStatus:  http.StatusOK,
			wantSession: current.ID,
		},
		{
			name:        "empty project field",
			body:        fmt.Sprintf(`{"text":"hi","project":"","session_id":%q}`, current.ID),
			wantStatus:  http.StatusOK,
			wantSession: current.ID,
		},
		{
			name:        "project topic keeps its rule",
			body:        fmt.Sprintf(`{"text":"hi","project":"p1","session_id":%q}`, withProject.ID),
			wantStatus:  http.StatusOK,
			wantSession: withProject.ID,
		},
		{
			name:       "new topic with session_id is bad request",
			body:       fmt.Sprintf(`{"text":"hi","new_topic":true,"session_id":%q}`, current.ID),
			wantStatus: http.StatusBadRequest,
			wantCode:   "invalid_request",
		},
		{
			name:       "session of another room",
			body:       fmt.Sprintf(`{"text":"hi","session_id":%q}`, other.ID),
			wantStatus: http.StatusConflict,
			wantCode:   "topic_unavailable",
		},
		{
			name:       "project session without project",
			body:       fmt.Sprintf(`{"text":"hi","session_id":%q}`, withProject.ID),
			wantStatus: http.StatusConflict,
			wantCode:   "topic_unavailable",
		},
		{
			name:       "session of another channel",
			body:       fmt.Sprintf(`{"text":"hi","session_id":%q}`, cli.ID),
			wantStatus: http.StatusConflict,
			wantCode:   "topic_unavailable",
		},
		{
			name:       "child session",
			body:       fmt.Sprintf(`{"text":"hi","session_id":%q}`, child.ID),
			wantStatus: http.StatusConflict,
			wantCode:   "topic_unavailable",
		},
		{
			name:       "cleared session",
			body:       fmt.Sprintf(`{"text":"hi","session_id":%q}`, cleared.ID),
			wantStatus: http.StatusConflict,
			wantCode:   "topic_unavailable",
		},
		{
			name:       "missing session",
			body:       `{"text":"hi","session_id":"missing"}`,
			wantStatus: http.StatusNotFound,
			wantCode:   "not_found",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rr := serveAuth(s, sessionTestRequest(http.MethodPost, "/v1/rooms/dana/messages", tc.body, cookie, csrf))
			if rr.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d, body = %q", rr.Code, tc.wantStatus, rr.Body.String())
			}
			if tc.wantCode != "" {
				envelope := decodeError(t, &httptestResponse{code: rr.Code, body: rr.Body.Bytes()})
				if envelope.Error.Code != tc.wantCode {
					t.Fatalf("code = %q, want %q", envelope.Error.Code, tc.wantCode)
				}
				return
			}
			var out roomSendResponse
			if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
				t.Fatalf("body %q: %v", rr.Body.String(), err)
			}
			if out.Created || out.SessionID != tc.wantSession {
				t.Fatalf("send = %+v, want session %s", out, tc.wantSession)
			}
		})
	}

	backend.mu.Lock()
	currentTexts := append([]string(nil), backend.sentText[current.ID]...)
	projectTexts := append([]string(nil), backend.sentText[withProject.ID]...)
	backend.mu.Unlock()
	if len(currentTexts) != 2 || len(projectTexts) != 1 {
		t.Fatalf("sent texts = %+v, project = %+v", currentTexts, projectTexts)
	}
}
