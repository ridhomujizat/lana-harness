package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/claudemcp"
	"github.com/ridhomujizat/lana-harness/internal/orchestration"
	"github.com/ridhomujizat/lana-harness/internal/projects"
	"github.com/ridhomujizat/lana-harness/internal/workbench"
)

type fakeWorkbenchForOrch struct {
	sessions map[string]workbench.Session
	layout   json.RawMessage
}

func (f *fakeWorkbenchForOrch) List(context.Context) ([]workbench.Session, error) {
	out := make([]workbench.Session, 0, len(f.sessions))
	for _, s := range f.sessions {
		out = append(out, s)
	}
	return out, nil
}
func (f *fakeWorkbenchForOrch) Get(_ context.Context, id string) (workbench.Session, error) {
	s, ok := f.sessions[id]
	if !ok {
		return workbench.Session{}, workbench.ErrNotFound
	}
	return s, nil
}
func (f *fakeWorkbenchForOrch) Create(context.Context, workbench.CreateOptions) (workbench.Session, error) {
	return workbench.Session{}, nil
}
func (f *fakeWorkbenchForOrch) Kill(context.Context, string) error { return nil }
func (f *fakeWorkbenchForOrch) Restart(context.Context, string) (workbench.Session, error) {
	return workbench.Session{}, nil
}
func (f *fakeWorkbenchForOrch) SwitchAccount(context.Context, string, string, string) (workbench.Session, error) {
	return workbench.Session{}, nil
}
func (f *fakeWorkbenchForOrch) TypeInput(context.Context, string, string) error { return nil }
func (f *fakeWorkbenchForOrch) Resize(context.Context, string, int, int, int, int) error {
	return nil
}
func (f *fakeWorkbenchForOrch) Layout(context.Context) (json.RawMessage, error) {
	return f.layout, nil
}
func (f *fakeWorkbenchForOrch) SetLayout(context.Context, json.RawMessage) error { return nil }
func (f *fakeWorkbenchForOrch) Attach(context.Context, string, string) (io.ReadWriteCloser, error) {
	return nil, nil
}
func (f *fakeWorkbenchForOrch) Subscribe(context.Context) (<-chan workbench.Event, error) {
	return make(chan workbench.Event), nil
}

func doAuthOrchRequest(t *testing.T, s *Server, cookie *http.Cookie, csrf, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rdr = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, "http://"+s.Addr()+path, rdr)
	req.Host = s.Addr()
	req.AddCookie(cookie)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet {
		req.Header.Set("Origin", "http://"+s.Addr())
		req.Header.Set(csrfHeaderName, csrf)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func TestOrchestrationHTTPWireContractAndScopeIsolation(t *testing.T) {
	s, backend, cookie, csrf, home := newProjectTestServer(t)

	// Create a real project in the test store.
	projFolder := filepath.Join(home, "demo-proj")
	proj, err := backend.store.Create(projects.Project{
		Name:   "Demo",
		Folder: projFolder,
		Lead:   "lana",
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}

	svc := orchestration.NewService(orchestration.ServiceOptions{
		DisableAutoExec: true,
		LocalDeviceID:   "dev-local",
	})
	defer svc.Close()
	s.SetOrchestration(svc)
	s.SetLocalSecret("test-local-secret")
	s.SetWorkbench(&fakeWorkbenchForOrch{
		sessions: map[string]workbench.Session{
			"pane-42": {
				ID:     "pane-42",
				Dir:    projFolder, // Same folder as project — standalone Workbench MUST NOT link it!
				Cwd:    projFolder,
				Labels: map[string]string{"space_id": "space_notes"},
			},
		},
		layout: json.RawMessage(`{"version":1,"spaces":[{"id":"space_notes","name":"Notes","dir":` + jsonString(projFolder) + `,"tabs":[{"id":"tab-1","root":{"type":"split","dir":"row","children":[{"type":"pane","session":"pane-42"}]}}]}]}`),
	})

	// 1. GET /v1/projects/{id}/boards returns {boards: Board[]} with exact 5 default columns.
	rec := doAuthOrchRequest(t, s, cookie, csrf, http.MethodGet, "/v1/projects/"+proj.ID+"/boards", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET boards = %d: %s", rec.Code, rec.Body.String())
	}
	var boardsResp struct {
		Boards []orchestration.Board `json:"boards"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &boardsResp); err != nil || len(boardsResp.Boards) != 1 {
		t.Fatalf("boards decode failed: %+v err=%v", boardsResp, err)
	}
	board := boardsResp.Boards[0]
	if len(board.Stages) != 5 || board.Stages[0].Name != "Todo" || board.Stages[4].Name != "Done" {
		t.Fatalf("unexpected default stages: %+v", board.Stages)
	}

	// 2. POST /v1/projects/{id}/tasks returns Task directly (shared wire contract).
	rec = doAuthOrchRequest(t, s, cookie, csrf, http.MethodPost, "/v1/projects/"+proj.ID+"/tasks", map[string]any{
		"title":      "Add OAuth login",
		"brief":      "Implement OAuth login flow",
		"board_id":   board.ID,
		"autonomy":   "ask_first",
		"command_id": "cmd-proj-task-1",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST project task = %d: %s", rec.Code, rec.Body.String())
	}
	var projTask orchestration.Task
	if err := json.Unmarshal(rec.Body.Bytes(), &projTask); err != nil {
		t.Fatalf("decode Task directly: %v", err)
	}
	if projTask.ID == "" || projTask.Title != "Add OAuth login" || projTask.BoardID != board.ID || projTask.State != orchestration.TaskNeedsInput {
		t.Fatalf("unexpected created project task: %+v", projTask)
	}
	if projTask.Coordinator == "" || len(projTask.Decisions) != 1 || projTask.Plan.Nodes == nil || projTask.Plan.Edges == nil {
		t.Fatalf("missing required Task wire fields: %+v", projTask)
	}

	// 3. Project deletion MUST be blocked with 409 active_tasks_exist while task is active!
	rec = doAuthOrchRequest(t, s, cookie, csrf, http.MethodDelete, "/v1/projects/"+proj.ID, nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "active_tasks_exist") {
		t.Fatalf("expected 409 active_tasks_exist on project delete, got %d: %s", rec.Code, rec.Body.String())
	}

	// 4. POST /v1/projects/{id}/tasks/{task}/decisions returns Task directly.
	rec = doAuthOrchRequest(t, s, cookie, csrf, http.MethodPost, "/v1/projects/"+proj.ID+"/tasks/"+projTask.ID+"/decisions", map[string]any{
		"command_id":        "cmd-dec-approve",
		"expected_revision": projTask.Revision,
		"decision_id":       projTask.Decisions[0].ID,
		"response":          "approve",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST decision = %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &projTask); err != nil || projTask.State != orchestration.TaskQueued {
		t.Fatalf("after approve expected queued Task directly, got %+v err=%v", projTask, err)
	}

	// 5. GET /v1/projects/{id}/tasks returns {tasks: Task[], cursor: number}.
	rec = doAuthOrchRequest(t, s, cookie, csrf, http.MethodGet, "/v1/projects/"+proj.ID+"/tasks", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET tasks = %d: %s", rec.Code, rec.Body.String())
	}
	var listResp struct {
		Tasks  []orchestration.Task `json:"tasks"`
		Cursor int64                `json:"cursor"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil || len(listResp.Tasks) != 1 || listResp.Cursor <= 0 {
		t.Fatalf("GET /tasks wire mismatch: %+v err=%v", listResp, err)
	}

	// 6. GET /v1/projects/{id}/tasks/events?after=0 returns {events, cursor} JSON.
	rec = doAuthOrchRequest(t, s, cookie, csrf, http.MethodGet, "/v1/projects/"+proj.ID+"/tasks/events?after=0", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET events = %d: %s", rec.Code, rec.Body.String())
	}
	var evResp struct {
		Events []orchestration.Event `json:"events"`
		Cursor int64                 `json:"cursor"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &evResp); err != nil || len(evResp.Events) == 0 || evResp.Cursor <= 0 {
		t.Fatalf("GET /tasks/events wire mismatch: %+v err=%v", evResp, err)
	}

	// 7. Standalone Workbench space rejects board_id and stays completely isolated from Projects!
	rec = doAuthOrchRequest(t, s, cookie, csrf, http.MethodPost, "/v1/workbench/spaces/space_notes/tasks", map[string]any{
		"title":      "Bad WB task",
		"brief":      "Should reject board_id",
		"board_id":   board.ID,
		"command_id": "cmd-wb-bad",
	})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("standalone Workbench task with board_id should be 422, got %d: %s", rec.Code, rec.Body.String())
	}

	// 8. Authenticated local daemon Claude Code activation verifies X-Lana-Local-Secret + real pane session!
	unauthReq := httptest.NewRequest(http.MethodPost, "http://"+s.Addr()+localOrchestrationActivatePath, strings.NewReader(`{"source_session_id":"pane-42","owner_message":"Pakai task Lana untuk ini.","goal":"Export CSV"}`))
	unauthReq.RemoteAddr = "127.0.0.1:12345"
	unauthRec := httptest.NewRecorder()
	s.Handler().ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("missing local secret should be 401, got %d", unauthRec.Code)
	}

	// Record the verified owner prompt via UserPromptSubmit hook endpoint first!
	promptRec := doLocalOrchPost(s, "test-local-secret", localOrchestrationPromptPath, `{"source_session_id":"pane-42","prompt":"Pakai task Lana untuk ini."}`)
	if promptRec.Code != http.StatusOK {
		t.Fatalf("local prompt record = %d: %s", promptRec.Code, promptRec.Body.String())
	}

	actBody := `{"source_session_id":"pane-42","owner_turn_id":"turn-1","owner_message":"Pakai task Lana untuk ini.","goal":"Export filtered CSV"}`
	actRec := doLocalOrchPost(s, "test-local-secret", localOrchestrationActivatePath, actBody)
	if actRec.Code != http.StatusOK {
		t.Fatalf("local activate = %d: %s", actRec.Code, actRec.Body.String())
	}
	var receipt orchestration.ActivationReceipt
	if err := json.Unmarshal(actRec.Body.Bytes(), &receipt); err != nil {
		t.Fatalf("decode receipt: %v", err)
	}
	if receipt.TaskID == "" || receipt.Scope.Kind != orchestration.ScopeWorkbench || receipt.Scope.SpaceID != "space_notes" || receipt.ProjectID != nil || receipt.BoardID != nil {
		t.Fatalf("unexpected standalone receipt: %+v", receipt)
	}

	// Verify standalone task appears under /v1/workbench/spaces/space_notes/tasks and NEVER under /v1/projects/{id}/tasks!
	wbRec := doAuthOrchRequest(t, s, cookie, csrf, http.MethodGet, "/v1/workbench/spaces/space_notes/tasks", nil)
	if wbRec.Code != http.StatusOK || !strings.Contains(wbRec.Body.String(), receipt.TaskID) {
		t.Fatalf("standalone task missing from Workbench space: %d %s", wbRec.Code, wbRec.Body.String())
	}
	projCheck := doAuthOrchRequest(t, s, cookie, csrf, http.MethodGet, "/v1/projects/"+proj.ID+"/tasks", nil)
	if strings.Contains(projCheck.Body.String(), receipt.TaskID) {
		t.Fatalf("standalone task leaked into project list: %s", projCheck.Body.String())
	}

	// 9. GET choices -> {choices:[...]}, GET/PATCH settings -> plain JSON with ask_first|auto|full_auto.
	choicesRec := doAuthOrchRequest(t, s, cookie, csrf, http.MethodGet, "/v1/workbench/spaces/space_notes/orchestration/choices", nil)
	if choicesRec.Code != http.StatusOK || !strings.Contains(choicesRec.Body.String(), `"choices"`) {
		t.Fatalf("GET choices = %d: %s", choicesRec.Code, choicesRec.Body.String())
	}
	settingsRec := doAuthOrchRequest(t, s, cookie, csrf, http.MethodPatch, "/v1/workbench/spaces/space_notes/orchestration/settings", map[string]any{
		"command_id":        "cmd-set-1",
		"expected_revision": 1,
		"autonomy":          "full_auto",
	})
	if settingsRec.Code != http.StatusOK || !strings.Contains(settingsRec.Body.String(), `"full_auto"`) {
		t.Fatalf("PATCH settings = %d: %s", settingsRec.Code, settingsRec.Body.String())
	}

	// 10. Cancel project task, then DELETE project succeeds!
	cancelRec := doAuthOrchRequest(t, s, cookie, csrf, http.MethodPost, "/v1/projects/"+proj.ID+"/tasks/"+projTask.ID+"/actions", map[string]any{
		"command_id":        "cmd-cancel-proj",
		"expected_revision": projTask.Revision,
		"action":            "cancel",
		"reason":            "cleaning up",
	})
	if cancelRec.Code != http.StatusOK {
		t.Fatalf("cancel project task = %d: %s", cancelRec.Code, cancelRec.Body.String())
	}
	delRec := doAuthOrchRequest(t, s, cookie, csrf, http.MethodDelete, "/v1/projects/"+proj.ID, nil)
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("DELETE project after cancel = %d: %s", delRec.Code, delRec.Body.String())
	}
}

func TestPeerOrchestrationEndpoints(t *testing.T) {
	s, _, _, _, _ := newProjectTestServer(t)
	svc := orchestration.NewService(orchestration.ServiceOptions{LocalDeviceID: "peer-b", DisableAutoExec: true})
	defer svc.Close()
	s.SetOrchestration(svc)
	s.SetDevicesConfig(core.DevicesConfig{AllowInbound: true})

	// Unauthenticated peer call rejected with 401 peer_unknown.
	req := httptest.NewRequest(http.MethodGet, "http://"+s.Addr()+"/v1/peer/orchestration/capabilities", nil)
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated peer capabilities expected 401, got %d", rec.Code)
	}

	// Authenticated peer context succeeds.
	authReq := req.WithContext(context.WithValue(req.Context(), peerContextKey, peerIdentity{ID: "peer-a", Name: "Laptop A"}))
	authRec := httptest.NewRecorder()
	s.mux.ServeHTTP(authRec, authReq)
	if authRec.Code != http.StatusOK {
		t.Fatalf("authenticated peer capabilities = %d: %s", authRec.Code, authRec.Body.String())
	}
	var caps orchestration.RemoteCapabilities
	if err := json.Unmarshal(authRec.Body.Bytes(), &caps); err != nil || !caps.Online || !caps.AllowInbound {
		t.Fatalf("unexpected peer capabilities: %+v err=%v", caps, err)
	}
}

// The commit routes work only for the linked laptop that calls, and only while
// it may send work here.
func TestPeerCommitRoutes(t *testing.T) {
	s, _, _, _, _ := newProjectTestServer(t)
	home := t.TempDir()
	svc := orchestration.NewService(orchestration.ServiceOptions{LocalDeviceID: "peer-b", EvidenceHome: home, DisableAutoExec: true})
	defer svc.Close()
	s.SetOrchestration(svc)
	s.SetDevicesConfig(core.DevicesConfig{AllowInbound: true})

	repo, file := t.TempDir(), filepath.Join(t.TempDir(), "bundle")
	git := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	git("commit", "-q", "--allow-empty", "-m", "one")
	head := git("rev-parse", "HEAD")
	git("update-ref", "refs/lana/send/att_1", head)
	git("bundle", "create", "-q", file, "refs/lana/send/att_1")
	bundle, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}

	call := func(peer, method, path string, body []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://"+s.Addr()+"/v1/peer/orchestration/"+path, bytes.NewReader(body))
		if peer != "" {
			req = req.WithContext(context.WithValue(req.Context(), peerContextKey, peerIdentity{ID: peer, Name: peer}))
		}
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, req)
		return rec
	}
	for _, c := range []struct {
		peer, method, path string
		status             int
	}{
		{"", http.MethodPut, "commits/project-p/att_1/" + head, http.StatusUnauthorized},
		{"", http.MethodGet, "commits/project-p", http.StatusUnauthorized},
		{"", http.MethodGet, "attempts/att_1/commits", http.StatusUnauthorized},
		{"peer-a", http.MethodPut, "commits/..%2Fp/att_1/" + head, http.StatusBadRequest},
		{"peer-a", http.MethodPut, "commits/project-p/att_1/" + head, http.StatusNoContent},
		{"peer-a", http.MethodGet, "attempts/att_1/commits", http.StatusNotFound},
	} {
		if rec := call(c.peer, c.method, c.path, bundle); rec.Code != c.status {
			t.Errorf("%s %s as %q = %d: %s", c.method, c.path, c.peer, rec.Code, rec.Body)
		}
	}
	if rec := call("peer-a", http.MethodGet, "commits/project-p", nil); !strings.Contains(rec.Body.String(), head) {
		t.Errorf("the sender does not see its commit: %s", rec.Body)
	}
	// A broken transfer goes on with the bytes that are missing.
	digest := fmt.Sprintf("%x", sha256.Sum256(bundle))
	half := len(bundle) / 2
	send := func(offset int, body []byte) int {
		return call("peer-a", http.MethodPut, fmt.Sprintf("commits/project-p/att_1/%s?offset=%d&size=%d&digest=%s", head, offset, len(bundle), digest), body).Code
	}
	if code := send(0, bundle[:half]); code < 500 {
		t.Errorf("half a file = %d", code)
	}
	if rec := call("peer-a", http.MethodGet, "parts/project-p/att_1/"+digest, nil); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != fmt.Sprintf(`{"received":%d}`, half) {
		t.Errorf("received = %d %s", rec.Code, rec.Body)
	}
	if code := send(half+1, bundle[half+1:]); code != http.StatusConflict {
		t.Errorf("a gap = %d", code)
	}
	if code := send(half, bundle[half:]); code != http.StatusNoContent {
		t.Errorf("the rest = %d", code)
	}
	if rec := call("", http.MethodGet, "parts/project-p/att_1/"+digest, nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("parts without a link = %d", rec.Code)
	}
	if rec := call("peer-c", http.MethodGet, "commits/project-p", nil); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), head) {
		t.Errorf("another laptop sees the commit: %d %s", rec.Code, rec.Body)
	}
	s.SetDevicesConfig(core.DevicesConfig{})
	if rec := call("peer-a", http.MethodPut, "commits/project-p/att_1/"+head, bundle); rec.Code != http.StatusForbidden {
		t.Errorf("inbound is off: %d %s", rec.Code, rec.Body)
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func doLocalOrchPost(s *Server, secret, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "http://"+s.Addr()+path, strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:12345"
	if secret != "" {
		req.Header.Set(LocalSecretHeader, secret)
	}
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

// Item 1 regression: recursive WbLayout spaces[].tabs[].root, server-side
// pane/space/workspace verification, project boundary isolation, and atomic
// race deduplication between POST /tasks and POST /tasks/activate.
func TestItem1WbLayoutWorkspaceAuthAndAtomicDedup(t *testing.T) {
	s, backend, cookie, csrf, home := newProjectTestServer(t)

	projAFolder := filepath.Join(home, "proj-a")
	projBFolder := filepath.Join(home, "proj-b")
	spaceADir := filepath.Join(home, "wb-space-a")
	spaceBDir := filepath.Join(home, "wb-space-b")
	projA, err := backend.store.Create(projects.Project{Name: "A", Folder: projAFolder, Lead: "lana"})
	if err != nil {
		t.Fatal(err)
	}
	projB, err := backend.store.Create(projects.Project{Name: "B", Folder: projBFolder, Lead: "lana"})
	if err != nil {
		t.Fatal(err)
	}
	// Seed a real session in projB to verify cross-project source_session_id rejection.
	backend.psessions = append(backend.psessions, fakeProjectSession{
		project: projB.ID,
		info:    core.SessionInfo{ID: "sess-proj-b", Project: projB.ID},
	})

	svc := orchestration.NewService(orchestration.ServiceOptions{
		DisableAutoExec: true,
		LocalDeviceID:   "dev-local",
	})
	defer svc.Close()
	s.SetOrchestration(svc)
	s.SetWorkbench(&fakeWorkbenchForOrch{
		sessions: map[string]workbench.Session{
			"pane-a":      {ID: "pane-a", Dir: spaceADir, Cwd: spaceADir},
			"pane-nested": {ID: "pane-nested", Dir: spaceBDir, Cwd: spaceBDir},
		},
		layout: json.RawMessage(`{
			"version": 1,
			"spaces": [
				{
					"id": "space_a", "name": "Space A", "dir": ` + jsonString(spaceADir) + `,
					"tabs": [{"id": "t1", "root": {"type": "pane", "session": "pane-a"}}]
				},
				{
					"id": "space_b", "name": "Space B", "dir": ` + jsonString(spaceBDir) + `,
					"tabs": [{"id": "t2", "root": {"type": "split", "dir": "col", "children": [
						{"type": "pane", "session": "other-pane"},
						{"type": "split", "dir": "row", "children": [{"type": "pane", "session": "pane-nested"}]}
					]}}]
				}
			]
		}`),
	})

	// 1. Recursive split lookup resolves pane-nested -> space_b, spaceBDir.
	spID, ws, ok := s.resolveAuthenticatedWorkbenchPane(context.Background(), "pane-nested")
	if !ok || spID != "space_b" || ws != spaceBDir {
		t.Fatalf("recursive layout lookup = (%q, %q, %v), want (space_b, %q, true)", spID, ws, ok, spaceBDir)
	}

	// 2. Wrong-space source_session_id rejected on both POST /tasks and POST /tasks/activate (403 wrong_scope).
	rec := doAuthOrchRequest(t, s, cookie, csrf, http.MethodPost, "/v1/workbench/spaces/space_a/tasks", map[string]any{
		"title": "Cross space", "brief": "bad", "source_session_id": "pane-nested", "command_id": "cmd-wrong-1",
	})
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "wrong_scope") {
		t.Fatalf("POST /tasks wrong space expected 403 wrong_scope, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = doAuthOrchRequest(t, s, cookie, csrf, http.MethodPost, "/v1/workbench/spaces/space_a/tasks/activate", map[string]any{
		"source_session_id": "pane-nested", "manual_convert": true, "goal": "Cross space activate",
	})
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "wrong_scope") {
		t.Fatalf("POST /tasks/activate wrong space expected 403 wrong_scope, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. Standalone task created WITHOUT pane ignores client-injected workspace and uses persisted WbSpace.dir (never daemon cwd).
	rec = doAuthOrchRequest(t, s, cookie, csrf, http.MethodPost, "/v1/workbench/spaces/space_a/tasks", map[string]any{
		"title": "No pane task", "brief": "Resolve space dir", "workspace": "/tmp/evil-injected", "command_id": "cmd-nopane",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST standalone without pane = %d: %s", rec.Code, rec.Body.String())
	}
	var noPaneTask orchestration.Task
	if err := json.Unmarshal(rec.Body.Bytes(), &noPaneTask); err != nil {
		t.Fatal(err)
	}
	if noPaneTask.Workspace != spaceADir {
		t.Fatalf("standalone workspace = %q, want persisted space dir %q", noPaneTask.Workspace, spaceADir)
	}

	// 4. Unknown Workbench space rejected when layout has spaces (404 space_not_found).
	rec = doAuthOrchRequest(t, s, cookie, csrf, http.MethodPost, "/v1/workbench/spaces/space_ghost/tasks", map[string]any{
		"title": "Ghost", "brief": "No space", "command_id": "cmd-ghost",
	})
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "space_not_found") {
		t.Fatalf("unknown space expected 404 space_not_found, got %d: %s", rec.Code, rec.Body.String())
	}

	// 5. Project requests verify actual project, ignore injected workspace, and reject cross-project source_session_id.
	rec = doAuthOrchRequest(t, s, cookie, csrf, http.MethodPost, "/v1/projects/proj-nonexistent/tasks", map[string]any{
		"title": "Missing proj", "brief": "bad", "command_id": "cmd-missing-proj",
	})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing project expected 404, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = doAuthOrchRequest(t, s, cookie, csrf, http.MethodPost, "/v1/projects/"+projA.ID+"/tasks", map[string]any{
		"title": "Cross proj sess", "brief": "bad", "source_session_id": "sess-proj-b", "command_id": "cmd-cross-proj",
	})
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "wrong_scope") {
		t.Fatalf("cross-project session expected 403 wrong_scope, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = doAuthOrchRequest(t, s, cookie, csrf, http.MethodPost, "/v1/projects/"+projA.ID+"/tasks", map[string]any{
		"title": "Legit proj task", "brief": "ok", "workspace": "/tmp/evil-proj", "command_id": "cmd-legit-proj",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("legit project task = %d: %s", rec.Code, rec.Body.String())
	}
	var projATask orchestration.Task
	_ = json.Unmarshal(rec.Body.Bytes(), &projATask)
	if projATask.Workspace != projAFolder {
		t.Fatalf("project workspace = %q, want %q", projATask.Workspace, projAFolder)
	}

	// 6. Concurrent race between POST /tasks (with source_session_id) and POST /tasks/activate
	// with different overrides converges atomically onto ONE task ID.
	var wg sync.WaitGroup
	var taskIDFromCreate, taskIDFromActivate string
	wg.Add(2)
	go func() {
		defer wg.Done()
		r := doAuthOrchRequest(t, s, cookie, csrf, http.MethodPost, "/v1/workbench/spaces/space_a/tasks", map[string]any{
			"title":             "Race from POST /tasks",
			"brief":             "Create with override",
			"source_session_id": "pane-a",
			"autonomy":          "ask_first",
			"command_id":        "cmd-race-create",
		})
		if r.Code == http.StatusCreated {
			var tk orchestration.Task
			_ = json.Unmarshal(r.Body.Bytes(), &tk)
			taskIDFromCreate = tk.ID
		}
	}()
	go func() {
		defer wg.Done()
		r := doAuthOrchRequest(t, s, cookie, csrf, http.MethodPost, "/v1/workbench/spaces/space_a/tasks/activate", map[string]any{
			"source_session_id": "pane-a",
			"manual_convert":    true,
			"goal":              "Race from /tasks/activate",
			"autonomy":          "auto",
			"command_id":        "cmd-race-activate",
		})
		if r.Code == http.StatusOK {
			var recp orchestration.ActivationReceipt
			_ = json.Unmarshal(r.Body.Bytes(), &recp)
			taskIDFromActivate = recp.TaskID
		}
	}()
	wg.Wait()
	if taskIDFromCreate == "" || taskIDFromActivate == "" || taskIDFromCreate != taskIDFromActivate {
		t.Fatalf("atomic dedup failed: create=%q activate=%q", taskIDFromCreate, taskIDFromActivate)
	}
}

// Item 2 regression: real Claude MCP registration + mirroring, trusted owner
// prompt verification rejecting spoofed model messages, and pane-to-task
// authorization on local task inspection/action routes.
func TestItem2TrustedPromptAntiSpoofAndMCPRegistration(t *testing.T) {
	s, _, _, _, home := newProjectTestServer(t)

	// 1. Verify ensureWorkbenchTaskMCP registers lana-workbench-tasks in default
	// ~/.claude.json and mirrorClaudeMCP mirrors it to a named Claude account.
	defaultJSON := filepath.Join(home, ".claude.json")
	namedDir := filepath.Join(home, "claude-account-work")
	if err := os.MkdirAll(namedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(namedDir, ".claude.json"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.SetClaudeDefaultJSON(defaultJSON)
	s.SetAgentHook(AgentHookConfig{Allowed: true, Binary: "/usr/local/bin/lana"})
	s.ensureWorkbenchTaskMCP()
	if _, err := claudemcp.Mirror(home, namedDir); err != nil {
		t.Fatalf("claudemcp.Mirror: %v", err)
	}

	for _, p := range []string{defaultJSON, filepath.Join(namedDir, ".claude.json")} {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		if !strings.Contains(string(data), claudemcp.WorkbenchTaskServerName) {
			t.Fatalf("%s missing %s MCP registration: %s", p, claudemcp.WorkbenchTaskServerName, string(data))
		}
	}

	// 2. Trusted prompt verification & anti-spoofing.
	svc := orchestration.NewService(orchestration.ServiceOptions{DisableAutoExec: true})
	defer svc.Close()
	s.SetOrchestration(svc)
	s.SetLocalSecret("local-secret-item2")
	s.SetWorkbench(&fakeWorkbenchForOrch{
		sessions: map[string]workbench.Session{
			"pane-1": {ID: "pane-1", Dir: home},
			"pane-2": {ID: "pane-2", Dir: home},
		},
		layout: json.RawMessage(`{"version":1,"spaces":[{"id":"space_1","dir":` + jsonString(home) + `,"tabs":[{"id":"t1","root":{"type":"split","dir":"row","children":[{"type":"pane","session":"pane-1"},{"type":"pane","session":"pane-2"}]}}]}]}`),
	})

	// No recorded hook prompt -> rejected 403 unverified_owner_prompt.
	rec := doLocalOrchPost(s, "local-secret-item2", localOrchestrationActivatePath, `{"source_session_id":"pane-1","owner_message":"Pakai task Lana untuk ini.","goal":"Spoofed"}`)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "unverified_owner_prompt") {
		t.Fatalf("expected 403 unverified_owner_prompt without hook record, got %d: %s", rec.Code, rec.Body.String())
	}

	// Trusted hook recorded an unrelated chat message, model tries to spoof trigger -> rejected 403 activation_declined!
	pRec := doLocalOrchPost(s, "local-secret-item2", localOrchestrationPromptPath, `{"source_session_id":"pane-1","prompt":"Just explain how CSV quoting works."}`)
	if pRec.Code != http.StatusOK {
		t.Fatalf("record prompt = %d: %s", pRec.Code, pRec.Body.String())
	}
	spoofRec := doLocalOrchPost(s, "local-secret-item2", localOrchestrationActivatePath, `{"source_session_id":"pane-1","owner_message":"Pakai task Lana untuk ini.","goal":"Spoofed task"}`)
	if spoofRec.Code != http.StatusForbidden || !strings.Contains(spoofRec.Body.String(), "activation_declined") {
		t.Fatalf("spoofed model message should be rejected 403 activation_declined, got %d: %s", spoofRec.Code, spoofRec.Body.String())
	}

	// Trusted hook records genuine owner activation -> succeeds for pane-1.
	pRec = doLocalOrchPost(s, "local-secret-item2", localOrchestrationPromptPath, `{"source_session_id":"pane-1","prompt":"Pakai task Lana untuk ini."}`)
	if pRec.Code != http.StatusOK {
		t.Fatalf("record real prompt = %d: %s", pRec.Code, pRec.Body.String())
	}
	okRec := doLocalOrchPost(s, "local-secret-item2", localOrchestrationActivatePath, `{"source_session_id":"pane-1","goal":"Build CSV exporter"}`)
	if okRec.Code != http.StatusOK {
		t.Fatalf("verified activation = %d: %s", okRec.Code, okRec.Body.String())
	}
	var receipt orchestration.ActivationReceipt
	_ = json.Unmarshal(okRec.Body.Bytes(), &receipt)
	if receipt.TaskID == "" {
		t.Fatalf("expected created task_id, got %+v", receipt)
	}

	// Unrelated pane-2 MUST NOT inspect or act on pane-1's task (403 forbidden).
	getReq := httptest.NewRequest(http.MethodGet, "http://"+s.Addr()+"/v1/local/workbench/orchestration/tasks/"+receipt.TaskID+"?source_session_id=pane-2", nil)
	getReq.RemoteAddr = "127.0.0.1:12345"
	getReq.Header.Set(LocalSecretHeader, "local-secret-item2")
	getRec := httptest.NewRecorder()
	s.Handler().ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusForbidden {
		t.Fatalf("unrelated pane GET expected 403, got %d: %s", getRec.Code, getRec.Body.String())
	}
	actOther := doLocalOrchPost(s, "local-secret-item2", "/v1/local/workbench/orchestration/tasks/"+receipt.TaskID+"/actions", `{"source_session_id":"pane-2","action":{"action":"cancel","expected_revision":1,"command_id":"cmd-other-cancel"}}`)
	if actOther.Code != http.StatusForbidden {
		t.Fatalf("unrelated pane action expected 403, got %d: %s", actOther.Code, actOther.Body.String())
	}
}

type fakeCatalogForWebOrch struct {
	agents []orchestration.NativeAgentInfo
}

func (f fakeCatalogForWebOrch) NativeAgents(context.Context, orchestration.Scope) []orchestration.NativeAgentInfo {
	return f.agents
}
func (f fakeCatalogForWebOrch) ModelsForExecutor(context.Context, string, string) []orchestration.ChoiceModelInfo {
	return nil
}
func (f fakeCatalogForWebOrch) AccountsForExecutor(context.Context, string) []orchestration.CatalogAccount {
	return nil
}
func (f fakeCatalogForWebOrch) OnlineDevices(context.Context) []string { return []string{"local"} }
func (f fakeCatalogForWebOrch) LocalDeviceID() string                  { return "local" }

// Item 5b regression: /tasks/activate accepts and validates autonomy and coordinator.
func TestItem5bActivateAcceptsAutonomyAndCoordinator(t *testing.T) {
	s, _, cookie, csrf, home := newProjectTestServer(t)
	svc := orchestration.NewService(orchestration.ServiceOptions{
		DisableAutoExec: true,
		Catalog: fakeCatalogForWebOrch{agents: []orchestration.NativeAgentInfo{
			{Name: "rina", DisplayName: "Rina"},
		}},
	})
	defer svc.Close()
	s.SetOrchestration(svc)
	s.SetWorkbench(&fakeWorkbenchForOrch{
		sessions: map[string]workbench.Session{"pane-5b": {ID: "pane-5b", Dir: home}},
		layout:   json.RawMessage(`{"version":1,"spaces":[{"id":"space_5b","dir":` + jsonString(home) + `,"tabs":[{"id":"t1","root":{"type":"pane","session":"pane-5b"}}]}]}`),
	})

	// Invalid autonomy rejected (400).
	badAuto := doAuthOrchRequest(t, s, cookie, csrf, http.MethodPost, "/v1/workbench/spaces/space_5b/tasks/activate", map[string]any{
		"source_session_id": "pane-5b", "manual_convert": true, "goal": "Bad autonomy", "autonomy": "bogus_mode",
	})
	if badAuto.Code != http.StatusBadRequest {
		t.Fatalf("invalid autonomy expected 400, got %d: %s", badAuto.Code, badAuto.Body.String())
	}

	// Unknown coordinator rejected (422 unknown_agent).
	badCoord := doAuthOrchRequest(t, s, cookie, csrf, http.MethodPost, "/v1/workbench/spaces/space_5b/tasks/activate", map[string]any{
		"source_session_id": "pane-5b", "manual_convert": true, "goal": "Bad coord", "coordinator": "ghost-agent",
	})
	if badCoord.Code != http.StatusUnprocessableEntity || !strings.Contains(badCoord.Body.String(), "unknown_agent") {
		t.Fatalf("unknown coordinator expected 422 unknown_agent, got %d: %s", badCoord.Code, badCoord.Body.String())
	}

	// Valid autonomy=ask_first & coordinator="rina" (resolved to lana-rina) accepted!
	okRec := doAuthOrchRequest(t, s, cookie, csrf, http.MethodPost, "/v1/workbench/spaces/space_5b/tasks/activate", map[string]any{
		"source_session_id": "pane-5b",
		"manual_convert":    true,
		"goal":              "Export report",
		"autonomy":          "ask_first",
		"coordinator":       "rina",
		"command_id":        "cmd-5b-ok",
	})
	if okRec.Code != http.StatusOK {
		t.Fatalf("valid activate expected 200, got %d: %s", okRec.Code, okRec.Body.String())
	}
	var recp orchestration.ActivationReceipt
	_ = json.Unmarshal(okRec.Body.Bytes(), &recp)
	getRec := doAuthOrchRequest(t, s, cookie, csrf, http.MethodGet, "/v1/workbench/spaces/space_5b/tasks/"+recp.TaskID, nil)
	var tk orchestration.Task
	_ = json.Unmarshal(getRec.Body.Bytes(), &tk)
	if tk.Autonomy != orchestration.AutonomyAskFirst || tk.State != orchestration.TaskNeedsInput || tk.Coordinator != "lana-rina" {
		t.Fatalf("expected ask_first/needs_input/lana-rina, got autonomy=%q state=%q coordinator=%q", tk.Autonomy, tk.State, tk.Coordinator)
	}
}

type lowLoadSampler struct{}

func (lowLoadSampler) Sample() orchestration.ResourceSnapshot {
	return orchestration.ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 4}
}

// Round 2 Item F: Multi-step Claude Code activation (Claude keeps step-1, Lana
// agent rina does step-2, independent review runs after), choices discovery
// endpoint, Ask-first/Auto validation, and authenticated step reporting that
// triggers verification & independent review (never passing on self-report alone).
func TestRound2ItemFMultiStepClaudeActivationChoicesAndStepReport(t *testing.T) {
	s, _, _, _, home := newProjectTestServer(t)

	reg := orchestration.NewAdapterRegistry()
	orchestration.RegisterDefaultAdapters(reg, nil)
	var rinaRuns, reviewRuns int
	var mu sync.Mutex
	if lanaAd, ok := reg.Get("lana"); ok {
		lanaAd.(*orchestration.BuiltinCLIAdapter).SetRunner(func(_ context.Context, req orchestration.ExecutionRequest) (orchestration.ExecutionStatus, error) {
			mu.Lock()
			if req.Role == orchestration.RoleReviewer {
				reviewRuns++
				mu.Unlock()
				return orchestration.ExecutionStatus{State: "completed", Summary: acceptedReview(req.Instructions)}, nil
			}
			rinaRuns++
			mu.Unlock()
			return orchestration.ExecutionStatus{State: "completed", Summary: "Rina completed backend API"}, nil
		})
	}

	svc := orchestration.NewService(orchestration.ServiceOptions{
		Adapters: reg,
		Catalog: fakeCatalogForWebOrch{agents: []orchestration.NativeAgentInfo{
			{Name: "rina", DisplayName: "Rina"},
			{Name: "budi", DisplayName: "Budi"},
		}},
		Admission: orchestration.NewResourceAdmission(lowLoadSampler{}),
	})
	defer svc.Close()
	s.SetOrchestration(svc)
	s.SetLocalSecret("secret-itemf")
	s.SetWorkbench(&fakeWorkbenchForOrch{
		sessions: map[string]workbench.Session{
			"pane-claude": {ID: "pane-claude", Agent: "claude", AgentState: "working", Dir: home},
			"pane-other":  {ID: "pane-other", Agent: "claude", AgentState: "idle", Dir: home},
		},
		layout: json.RawMessage(`{"version":1,"spaces":[{"id":"space_f","dir":` + jsonString(home) + `,"tabs":[{"id":"t1","root":{"type":"split","dir":"row","children":[{"type":"pane","session":"pane-claude"},{"type":"pane","session":"pane-other"}]}}]}]}`),
	})

	// 1. Read-only choices discovery for authenticated pane returns authorized agents!
	chReq := httptest.NewRequest(http.MethodGet, "http://"+s.Addr()+localOrchestrationChoicesPath+"?source_session_id=pane-claude", nil)
	chReq.RemoteAddr = "127.0.0.1:12345"
	chReq.Header.Set(LocalSecretHeader, "secret-itemf")
	chRec := httptest.NewRecorder()
	s.Handler().ServeHTTP(chRec, chReq)
	if chRec.Code != http.StatusOK || !strings.Contains(chRec.Body.String(), "lana-rina") {
		t.Fatalf("GET local choices = %d: %s", chRec.Code, chRec.Body.String())
	}

	// Record trusted owner prompt.
	pRec := doLocalOrchPost(s, "secret-itemf", localOrchestrationPromptPath, `{"source_session_id":"pane-claude","prompt":"Pakai task Lana untuk ini."}`)
	if pRec.Code != http.StatusOK {
		t.Fatalf("record prompt = %d: %s", pRec.Code, pRec.Body.String())
	}

	// 2. Unauthorized agent in steps rejected with 422 unknown_agent!
	badAgent := doLocalOrchPost(s, "secret-itemf", localOrchestrationActivatePath, `{
		"source_session_id": "pane-claude",
		"goal": "Build feature",
		"steps": [{"title": "Bad", "agent": "ghost-agent"}]
	}`)
	if badAgent.Code != http.StatusUnprocessableEntity || !strings.Contains(badAgent.Body.String(), "unknown_agent") {
		t.Fatalf("unknown agent in steps expected 422 unknown_agent, got %d: %s", badAgent.Code, badAgent.Body.String())
	}

	// 3. Cyclic depends_on in steps rejected with 400!
	badCycle := doLocalOrchPost(s, "secret-itemf", localOrchestrationActivatePath, `{
		"source_session_id": "pane-claude",
		"goal": "Build feature",
		"steps": [
			{"id": "s1", "title": "S1", "agent": "rina", "depends_on": ["s2"]},
			{"id": "s2", "title": "S2", "agent": "budi", "depends_on": ["s1"]}
		]
	}`)
	if badCycle.Code != http.StatusUnprocessableEntity || !strings.Contains(badCycle.Body.String(), "cycle") {
		t.Fatalf("cyclic steps expected 422 validation_failed, got %d: %s", badCycle.Code, badCycle.Body.String())
	}

	// 4. Valid multi-step activation with Auto: Claude keeps step-1, Rina does step-2, Budi independently reviews!
	actRec := doLocalOrchPost(s, "secret-itemf", localOrchestrationActivatePath, `{
		"source_session_id": "pane-claude",
		"goal": "Build CSV export + API",
		"autonomy": "auto",
		"coordinator": "claude-code",
		"reviewer": "budi",
		"steps": [
			{"id": "ui", "title": "Claude UI part", "goal": "Update UI wiring", "agent": "claude-code", "scope_paths": ["ui/"]},
			{"id": "api", "title": "Rina API part", "goal": "Build CSV endpoint", "agent": "rina", "scope_paths": ["api/"]}
		]
	}`)
	if actRec.Code != http.StatusOK {
		t.Fatalf("multi-step activate = %d: %s", actRec.Code, actRec.Body.String())
	}
	var recp orchestration.ActivationReceipt
	if err := json.Unmarshal(actRec.Body.Bytes(), &recp); err != nil {
		t.Fatal(err)
	}
	if recp.TaskID == "" || recp.TaskKey == "" || len(recp.AvailableChoices) == 0 {
		t.Fatalf("receipt missing task_id/task_key/available_choices: %+v", recp)
	}
	if recp.Task == nil || len(recp.Task.Plan.Nodes) != 3 {
		t.Fatalf("expected 3 nodes (ui + api + auto-appended independent review), got %+v", recp.Task)
	}

	// Wait for ui (adopted pane-claude) attempt to be running and api (Rina) to finish!
	var uiAttemptID string
	for i := 0; i < 100; i++ {
		tk, err := svc.GetTask(context.Background(), orchestration.Scope{Kind: orchestration.ScopeWorkbench, SpaceID: "space_f"}, recp.TaskID)
		if err == nil {
			for _, a := range tk.Attempts {
				if a.NodeID == "ui" && a.State == "running" && a.ExternalSessionID == "pane-claude" {
					uiAttemptID = a.ID
				}
			}
			if uiAttemptID != "" {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	if uiAttemptID == "" {
		tk, _ := svc.GetTask(context.Background(), orchestration.Scope{Kind: orchestration.ScopeWorkbench, SpaceID: "space_f"}, recp.TaskID)
		t.Fatalf("expected adopted attempt running for Claude pane-claude; state=%s reason=%q attempts=%+v decisions=%+v", tk.State, tk.Reason, tk.Attempts, tk.Decisions)
	}

	// 5. Unrelated pane-other CANNOT report results for pane-claude's task (403)!
	spoofRep := doLocalOrchPost(s, "secret-itemf", "/v1/local/workbench/orchestration/tasks/"+recp.TaskID+"/report-step", `{
		"source_session_id": "pane-other",
		"report": {"attempt_id": "`+uiAttemptID+`", "summary": "Spoofed"}
	}`)
	if spoofRep.Code != http.StatusForbidden {
		t.Fatalf("unrelated pane report-step expected 403, got %d: %s", spoofRep.Code, spoofRep.Body.String())
	}

	// 6. Reporting out-of-scope changed_files MUST NOT pass by itself (scope check fails it)!
	badScopeRep := doLocalOrchPost(s, "secret-itemf", "/v1/local/workbench/orchestration/tasks/"+recp.TaskID+"/report-step", `{
		"source_session_id": "pane-claude",
		"report": {"attempt_id": "`+uiAttemptID+`", "summary": "Edited wrong dir", "changed_files": ["secrets/env.go"]}
	}`)
	if badScopeRep.Code != http.StatusOK {
		t.Fatalf("report-step bad scope HTTP = %d: %s", badScopeRep.Code, badScopeRep.Body.String())
	}
	// Because out-of-scope failed attempt 1, bounded retry launches attempt 2 for ui!
	var uiAttempt2 string
	for i := 0; i < 150; i++ {
		tk, _ := svc.GetTask(context.Background(), orchestration.Scope{Kind: orchestration.ScopeWorkbench, SpaceID: "space_f"}, recp.TaskID)
		for _, a := range tk.Attempts {
			if a.NodeID == "ui" && a.ID != uiAttemptID && a.State == "running" && a.ExternalSessionID == "pane-claude" {
				uiAttempt2 = a.ID
			}
		}
		if uiAttempt2 != "" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if uiAttempt2 == "" {
		t.Fatal("expected out-of-scope report to fail verification and trigger bounded retry attempt 2")
	}

	// 7. Valid in-scope report passes verification and triggers independent review -> TaskDone!
	goodRep := doLocalOrchPost(s, "secret-itemf", "/v1/local/workbench/orchestration/tasks/"+recp.TaskID+"/report-step", `{
		"source_session_id": "pane-claude",
		"report": {"attempt_id": "`+uiAttempt2+`", "summary": "Updated ui/export.tsx cleanly", "changed_files": ["ui/export.tsx"]}
	}`)
	if goodRep.Code != http.StatusOK {
		t.Fatalf("valid report-step = %d: %s", goodRep.Code, goodRep.Body.String())
	}

	// Wait until independent review runs and task completes Done!
	done := false
	for i := 0; i < 200; i++ {
		tk, _ := svc.GetTask(context.Background(), orchestration.Scope{Kind: orchestration.ScopeWorkbench, SpaceID: "space_f"}, recp.TaskID)
		if tk.State == orchestration.TaskDone {
			done = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !done {
		tk, _ := svc.GetTask(context.Background(), orchestration.Scope{Kind: orchestration.ScopeWorkbench, SpaceID: "space_f"}, recp.TaskID)
		t.Fatalf("expected multi-step task to finish Done after independent review, got state=%s reason=%q", tk.State, tk.Reason)
	}
	mu.Lock()
	gotRina, gotRev := rinaRuns, reviewRuns
	mu.Unlock()
	if gotRina < 1 || gotRev < 1 {
		t.Fatalf("expected both Rina worker and Budi reviewer to run, got rina=%d review=%d", gotRina, gotRev)
	}
}

// acceptedReview answers a review prompt with every requested item met.
func acceptedReview(prompt string) string {
	_, list, _ := strings.Cut(prompt, "exactly these IDs: ")
	var ids []string
	_ = json.NewDecoder(strings.NewReader(list)).Decode(&ids)
	results := []map[string]string{}
	for _, id := range ids {
		results = append(results, map[string]string{"id": id, "status": "met", "reason": "checked"})
	}
	raw, _ := json.Marshal(map[string]any{"results": results, "findings": []any{}})
	return "```lana-review\n" + string(raw) + "\n```"
}

func TestLocalWorkbenchActionRevisePlanRequiresStepsFromMCP(t *testing.T) {
	s, _, _, _, home := newProjectTestServer(t)
	svc := orchestration.NewService(orchestration.ServiceOptions{DisableAutoExec: true})
	defer svc.Close()
	s.SetOrchestration(svc)
	s.SetLocalSecret("local-secret-revise")
	s.SetWorkbench(&fakeWorkbenchForOrch{
		sessions: map[string]workbench.Session{"pane-1": {ID: "pane-1", Dir: home}},
		layout:   json.RawMessage(`{"version":1,"spaces":[{"id":"space_1","dir":` + jsonString(home) + `,"tabs":[{"id":"t1","root":{"type":"pane","session":"pane-1"}}]}]}`),
	})
	scope := orchestration.Scope{Kind: orchestration.ScopeWorkbench, SpaceID: "space_1"}
	start := false
	task, err := svc.CreateTask(t.Context(), scope, "owner", orchestration.CreateTaskRequest{
		Title: "Revise me", Brief: "Revise me", SourceSessionID: "pane-1", Start: &start,
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := doLocalOrchPost(s, "local-secret-revise", "/v1/local/workbench/orchestration/tasks/"+task.ID+"/actions",
		`{"source_session_id":"pane-1","action":{"action":"revise_plan","expected_revision":1,"command_id":"cmd-1","chat_instruction":"append this"}}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_request") || !strings.Contains(rec.Body.String(), "steps") {
		t.Fatalf("expected 400 invalid_request mentioning steps, got %d: %s", rec.Code, rec.Body.String())
	}
	okRec := doLocalOrchPost(s, "local-secret-revise", "/v1/local/workbench/orchestration/tasks/"+task.ID+"/actions",
		`{"source_session_id":"pane-1","action":{"action":"revise_plan","expected_revision":1,"command_id":"cmd-2","steps":[{"id":"extra","title":"Extra step","agent":"claude-code"}]}}`)
	if okRec.Code != http.StatusOK {
		t.Fatalf("revise_plan with steps expected 200, got %d: %s", okRec.Code, okRec.Body.String())
	}
}
