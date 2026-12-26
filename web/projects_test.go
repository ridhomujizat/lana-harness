package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/attach"
	"github.com/ridhomujizat/lana-harness/internal/id"
	"github.com/ridhomujizat/lana-harness/internal/projects"
)

type fakeProjectSession struct {
	info    core.SessionInfo
	project string
}

// fakeProjectBackend embeds fakeWebBackend for the core Backend methods and
// adds the optional ProjectBackend port.
type fakeProjectBackend struct {
	*fakeWebBackend
	store        *projects.Store
	defaultAgent string
	agents       map[string]bool

	mu        sync.Mutex
	psessions []fakeProjectSession
	desks     map[string]Desk
}

func (f *fakeProjectBackend) ProjectStore() *projects.Store { return f.store }

func (f *fakeProjectBackend) DefaultAgent() string { return f.defaultAgent }

func (f *fakeProjectBackend) AgentExists(name string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.agents[name]
}

func (f *fakeProjectBackend) ProjectSessions(_ context.Context, project string) ([]core.SessionInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]core.SessionInfo, 0)
	for _, s := range f.psessions {
		if s.project == project {
			out = append(out, s.info)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].UpdatedAt > out[j].UpdatedAt })
	return out, nil
}

func (f *fakeProjectBackend) FolderSessions(_ context.Context, folder string) ([]core.SessionInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	folder = filepath.Clean(folder)
	out := make([]core.SessionInfo, 0)
	for _, s := range f.psessions {
		if s.project != "" {
			continue
		}
		ws := filepath.Clean(s.info.Workspace)
		if ws == folder || strings.HasPrefix(ws, folder+string(filepath.Separator)) {
			out = append(out, s.info)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].UpdatedAt > out[j].UpdatedAt })
	return out, nil
}

func (f *fakeProjectBackend) SetSessionProject(_ context.Context, sessionID, project string) error {
	return f.SetSessionsProject(context.Background(), []string{sessionID}, project)
}

func (f *fakeProjectBackend) SetSessionsProject(_ context.Context, sessionIDs []string, project string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	indexes := make([]int, 0, len(sessionIDs))
	for _, sessionID := range sessionIDs {
		if sessionID == "" {
			continue
		}
		found := -1
		for i := range f.psessions {
			if f.psessions[i].info.ID == sessionID {
				found = i
				break
			}
		}
		if found < 0 {
			return core.ErrNotFound
		}
		indexes = append(indexes, found)
	}
	for _, idx := range indexes {
		f.psessions[idx].project = project
	}
	return nil
}

func (f *fakeProjectBackend) AgentDesk(_ context.Context, agent string) (Desk, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if desk, ok := f.desks[agent]; ok {
		return desk, nil
	}
	return Desk{}, nil
}

func (f *fakeProjectBackend) addProjectSession(info core.SessionInfo, project string) core.SessionInfo {
	f.mu.Lock()
	defer f.mu.Unlock()
	if info.ID == "" {
		info.ID = id.New()
	}
	f.psessions = append(f.psessions, fakeProjectSession{info: info, project: project})
	return info
}

func (f *fakeProjectBackend) sessionProject(sessionID string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.psessions {
		if s.info.ID == sessionID {
			return s.project, true
		}
	}
	return "", false
}

func newProjectTestServer(t *testing.T) (*Server, *fakeProjectBackend, *http.Cookie, string, string) {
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
		agents:         map[string]bool{"lana": true, "coder": true, "writer": true},
		desks:          map[string]Desk{},
	}
	s, cookie, csrf := newLoggedInSessionServer(t, backend)
	resolved, err := filepath.EvalSymlinks(home)
	if err != nil {
		t.Fatalf("EvalSymlinks(%s): %v", home, err)
	}
	return s, backend, cookie, csrf, filepath.Clean(resolved)
}

func projectJSONBody(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func serveProject(t *testing.T, s *Server, method, target, body string, cookie *http.Cookie, csrf string) *httptestResponse {
	t.Helper()
	rr := serveAuth(s, settingsRequest(method, target, body, cookie, csrf))
	return &httptestResponse{code: rr.Code, body: rr.Body.Bytes()}
}

func createProjectForTest(t *testing.T, s *Server, cookie *http.Cookie, csrf string, body map[string]any) projectJSON {
	t.Helper()
	resp := serveProject(t, s, http.MethodPost, "/v1/projects", projectJSONBody(t, body), cookie, csrf)
	if resp.code != http.StatusCreated {
		t.Fatalf("POST /v1/projects status = %d, body = %s", resp.code, resp.body)
	}
	var out projectJSON
	resp.json(t, &out)
	return out
}

func TestProjectCreateDefaultFolderAndRules(t *testing.T) {
	s, _, cookie, csrf, home := newProjectTestServer(t)

	// Writes require CSRF.
	resp := serveProject(t, s, http.MethodPost, "/v1/projects", projectJSONBody(t, map[string]any{"mode": "create", "name": "No Csrf"}), cookie, "")
	if resp.code != http.StatusForbidden {
		t.Fatalf("missing CSRF status = %d, body = %s", resp.code, resp.body)
	}
	if env := decodeError(t, resp); env.Error.Code != "csrf_invalid" {
		t.Fatalf("missing CSRF code = %q", env.Error.Code)
	}

	// An existing empty folder at the default location is allowed.
	emptyFolder := filepath.Join(home, "Lana Projects", "empty-one")
	if err := os.MkdirAll(emptyFolder, 0o755); err != nil {
		t.Fatal(err)
	}
	empty := createProjectForTest(t, s, cookie, csrf, map[string]any{"mode": "create", "name": "Empty One"})
	if empty.Folder != emptyFolder {
		t.Fatalf("empty create folder = %q, want %q", empty.Folder, emptyFolder)
	}

	p := createProjectForTest(t, s, cookie, csrf, map[string]any{"mode": "create", "name": "My Project"})
	wantFolder := filepath.Join(home, "Lana Projects", "my-project")
	if p.ID != "my-project" || p.Folder != wantFolder {
		t.Fatalf("created = %+v, want id my-project folder %q", p, wantFolder)
	}
	if p.Icon != "folder" || p.Color != "gray" || p.Lead != "lana" || p.Linked {
		t.Fatalf("defaults = icon %q color %q lead %q linked %v", p.Icon, p.Color, p.Lead, p.Linked)
	}
	if p.Instructions.Source != "folder" {
		t.Fatalf("instructions source = %q, want folder", p.Instructions.Source)
	}
	if !p.FolderInfo.Exists {
		t.Fatal("folder_info.exists is false for a created project")
	}
	if p.AttachRoot != s.projectBackend.(*fakeProjectBackend).store.Dir(p.ID) {
		t.Fatalf("attach_root = %q, want store dir", p.AttachRoot)
	}
	if p.Stats.Chats != 0 || p.Stats.NeedsYou != 0 || p.Stats.Working != 0 || p.Stats.LastActive != 0 {
		t.Fatalf("stats = %+v, want zeros", p.Stats)
	}
	entries, err := os.ReadDir(wantFolder)
	if err != nil || len(entries) != 0 {
		t.Fatalf("created folder entries = %v, err = %v", entries, err)
	}

	// A non-empty existing folder is 409 folder_exists.
	if err := os.WriteFile(filepath.Join(wantFolder, "file.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	resp = serveProject(t, s, http.MethodPost, "/v1/projects", projectJSONBody(t, map[string]any{"mode": "create", "name": "My Project"}), cookie, csrf)
	if resp.code != http.StatusConflict {
		t.Fatalf("folder_exists status = %d, body = %s", resp.code, resp.body)
	}
	if env := decodeError(t, resp); env.Error.Code != "folder_exists" {
		t.Fatalf("folder_exists code = %q", env.Error.Code)
	}

	// Unknown lead/member is 400 unknown_agent.
	resp = serveProject(t, s, http.MethodPost, "/v1/projects", projectJSONBody(t, map[string]any{"mode": "create", "name": "Bad Lead", "lead": "ghost"}), cookie, csrf)
	assertProjectError(t, resp, http.StatusBadRequest, "unknown_agent")
	resp = serveProject(t, s, http.MethodPost, "/v1/projects", projectJSONBody(t, map[string]any{"mode": "create", "name": "Bad Member", "members": []string{"ghost"}}), cookie, csrf)
	assertProjectError(t, resp, http.StatusBadRequest, "unknown_agent")
}

func TestProjectCreateLeadFromDefaultAgent(t *testing.T) {
	s, backend, cookie, csrf, _ := newProjectTestServer(t)
	backend.defaultAgent = "coder"
	p := createProjectForTest(t, s, cookie, csrf, map[string]any{"mode": "create", "name": "Default Lead"})
	if p.Lead != "coder" {
		t.Fatalf("lead = %q, want coder", p.Lead)
	}

	backend.defaultAgent = ""
	resp := serveProject(t, s, http.MethodPost, "/v1/projects", projectJSONBody(t, map[string]any{"mode": "create", "name": "No Lead"}), cookie, csrf)
	if resp.code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", resp.code, resp.body)
	}
	env := decodeError(t, resp)
	if env.Error.Code != "unknown_agent" || env.Error.Message != "no agent to lead the project" {
		t.Fatalf("error = %+v, want unknown_agent no agent to lead the project", env.Error)
	}
}

func TestProjectCreateLinksSessions(t *testing.T) {
	s, backend, cookie, csrf, _ := newProjectTestServer(t)
	backend.addProjectSession(core.SessionInfo{ID: "s1", Agent: "lana", Status: "idle", UpdatedAt: 500}, "")

	p := createProjectForTest(t, s, cookie, csrf, map[string]any{
		"mode":     "create",
		"name":     "With Sessions",
		"sessions": []string{"s1"},
	})
	if p.Stats.Chats != 1 || p.Stats.LastActive != 500 {
		t.Fatalf("stats = %+v, want chats 1 last_active 500", p.Stats)
	}
	if got, _ := backend.sessionProject("s1"); got != p.ID {
		t.Fatalf("session project = %q, want %q", got, p.ID)
	}
}

func TestProjectLinkRules(t *testing.T) {
	s, _, cookie, csrf, home := newProjectTestServer(t)

	// missing folder
	resp := serveProject(t, s, http.MethodPost, "/v1/projects", projectJSONBody(t, map[string]any{
		"mode": "link", "name": "Missing", "folder": filepath.Join(home, "nope"),
	}), cookie, csrf)
	assertProjectError(t, resp, http.StatusNotFound, "folder_not_found")

	// a file is not a folder
	file := filepath.Join(home, "plain.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	resp = serveProject(t, s, http.MethodPost, "/v1/projects", projectJSONBody(t, map[string]any{
		"mode": "link", "name": "File", "folder": file,
	}), cookie, csrf)
	assertProjectError(t, resp, http.StatusBadRequest, "not_a_folder")

	// outside home
	outside := t.TempDir()
	resp = serveProject(t, s, http.MethodPost, "/v1/projects", projectJSONBody(t, map[string]any{
		"mode": "link", "name": "Outside", "folder": outside,
	}), cookie, csrf)
	assertProjectError(t, resp, http.StatusForbidden, "forbidden")

	// success
	dir := filepath.Join(home, "work", "alpha")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := createProjectForTest(t, s, cookie, csrf, map[string]any{
		"mode": "link", "name": "Alpha", "folder": dir,
	})
	wantFolder, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	if p.ID != "alpha" || !p.Linked || p.Folder != filepath.Clean(wantFolder) {
		t.Fatalf("linked project = %+v, want folder %q", p, wantFolder)
	}

	// folder already taken
	resp = serveProject(t, s, http.MethodPost, "/v1/projects", projectJSONBody(t, map[string]any{
		"mode": "link", "name": "Beta", "folder": dir,
	}), cookie, csrf)
	assertProjectError(t, resp, http.StatusConflict, "folder_taken")

	// ~ expansion on link
	tildeDir := filepath.Join(home, "work", "tilde")
	if err := os.MkdirAll(tildeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tilde := createProjectForTest(t, s, cookie, csrf, map[string]any{
		"mode": "link", "name": "Tilde", "folder": "~/work/tilde",
	})
	if tilde.Folder != tildeDir {
		t.Fatalf("tilde link folder = %q, want %q", tilde.Folder, tildeDir)
	}

	// home itself is allowed
	homeLink := createProjectForTest(t, s, cookie, csrf, map[string]any{
		"mode": "link", "name": "Home Link", "folder": home,
	})
	if !homeLink.Linked || homeLink.Folder != home {
		t.Fatalf("home link = %+v, want folder %q", homeLink, home)
	}
}

func TestProjectListOrderAndArchived(t *testing.T) {
	s, _, cookie, csrf, _ := newProjectTestServer(t)

	first := createProjectForTest(t, s, cookie, csrf, map[string]any{"mode": "create", "name": "First"})
	time.Sleep(1100 * time.Millisecond)
	second := createProjectForTest(t, s, cookie, csrf, map[string]any{"mode": "create", "name": "Second"})

	resp := serveProject(t, s, http.MethodGet, "/v1/projects", "", cookie, "")
	if resp.code != http.StatusOK {
		t.Fatalf("list status = %d, body = %s", resp.code, resp.body)
	}
	var list listProjectsResponse
	resp.json(t, &list)
	if len(list.Projects) != 2 || list.Projects[0].ID != second.ID || list.Projects[1].ID != first.ID {
		t.Fatalf("list order = %+v, want second then first", list.Projects)
	}

	// Pinning puts a project first.
	resp = serveProject(t, s, http.MethodPatch, "/v1/projects/"+first.ID, projectJSONBody(t, map[string]any{"pinned": true}), cookie, csrf)
	if resp.code != http.StatusOK {
		t.Fatalf("pin status = %d, body = %s", resp.code, resp.body)
	}
	resp = serveProject(t, s, http.MethodGet, "/v1/projects", "", cookie, "")
	resp.json(t, &list)
	if len(list.Projects) != 2 || list.Projects[0].ID != first.ID || list.Projects[1].ID != second.ID {
		t.Fatalf("pinned order = %+v, want first then second", list.Projects)
	}

	// Archive hides from the default list and shows with archived=1.
	resp = serveProject(t, s, http.MethodPatch, "/v1/projects/"+second.ID, projectJSONBody(t, map[string]any{"archived": true}), cookie, csrf)
	if resp.code != http.StatusOK {
		t.Fatalf("archive status = %d, body = %s", resp.code, resp.body)
	}
	var archived projectJSON
	resp.json(t, &archived)
	if archived.ArchivedAt <= 0 {
		t.Fatalf("archived_at = %d, want > 0", archived.ArchivedAt)
	}

	resp = serveProject(t, s, http.MethodGet, "/v1/projects", "", cookie, "")
	resp.json(t, &list)
	if len(list.Projects) != 1 || list.Projects[0].ID != first.ID {
		t.Fatalf("default list after archive = %+v", list.Projects)
	}
	resp = serveProject(t, s, http.MethodGet, "/v1/projects?archived=1", "", cookie, "")
	resp.json(t, &list)
	if len(list.Projects) != 1 || list.Projects[0].ID != second.ID {
		t.Fatalf("archived list = %+v", list.Projects)
	}

	// Restore clears archived_at.
	resp = serveProject(t, s, http.MethodPatch, "/v1/projects/"+second.ID, projectJSONBody(t, map[string]any{"archived": false}), cookie, csrf)
	if resp.code != http.StatusOK {
		t.Fatalf("restore status = %d, body = %s", resp.code, resp.body)
	}
	var restored projectJSON
	resp.json(t, &restored)
	if restored.ArchivedAt != 0 {
		t.Fatalf("restored archived_at = %d, want 0", restored.ArchivedAt)
	}
}

func TestProjectGetStatsAndUnknown(t *testing.T) {
	s, backend, cookie, csrf, _ := newProjectTestServer(t)
	p := createProjectForTest(t, s, cookie, csrf, map[string]any{"mode": "create", "name": "Stats"})
	backend.addProjectSession(core.SessionInfo{ID: "a", Agent: "lana", Status: "idle", UpdatedAt: 1000}, p.ID)
	backend.addProjectSession(core.SessionInfo{ID: "b", Agent: "lana", Status: "running", UpdatedAt: 2000}, p.ID)
	backend.addProjectSession(core.SessionInfo{ID: "c", Agent: "coder", Status: "waiting_input", UpdatedAt: 3000}, p.ID)
	backend.addProjectSession(core.SessionInfo{ID: "d", Agent: "lana", Status: "idle", UpdatedAt: 9999}, "")

	resp := serveProject(t, s, http.MethodGet, "/v1/projects/"+p.ID, "", cookie, "")
	if resp.code != http.StatusOK {
		t.Fatalf("get status = %d, body = %s", resp.code, resp.body)
	}
	var got projectJSON
	resp.json(t, &got)
	if got.Stats.Chats != 3 || got.Stats.NeedsYou != 1 || got.Stats.Working != 1 || got.Stats.LastActive != 3000 {
		t.Fatalf("stats = %+v, want chats 3 needs_you 1 working 1 last_active 3000", got.Stats)
	}

	resp = serveProject(t, s, http.MethodGet, "/v1/projects/missing", "", cookie, "")
	assertProjectError(t, resp, http.StatusNotFound, "project_not_found")
}

func TestProjectPatch(t *testing.T) {
	s, _, cookie, csrf, home := newProjectTestServer(t)
	p := createProjectForTest(t, s, cookie, csrf, map[string]any{"mode": "create", "name": "Patch Me"})

	// CSRF is required on PATCH.
	resp := serveProject(t, s, http.MethodPatch, "/v1/projects/"+p.ID, projectJSONBody(t, map[string]any{"name": "No Csrf"}), cookie, "")
	assertProjectError(t, resp, http.StatusForbidden, "csrf_invalid")

	resp = serveProject(t, s, http.MethodPatch, "/v1/projects/"+p.ID, projectJSONBody(t, map[string]any{
		"name":                  "Renamed",
		"description":           "Desc",
		"icon":                  "rocket",
		"color":                 "blue",
		"lead":                  "coder",
		"members":               []string{"lana", "writer", "coder", "lana"},
		"instructions":          map[string]any{"source": "lana", "text": "Do it", "notes": "note"},
		"attachments_in_folder": true,
		"pinned":                true,
	}), cookie, csrf)
	if resp.code != http.StatusOK {
		t.Fatalf("patch status = %d, body = %s", resp.code, resp.body)
	}
	var got projectJSON
	resp.json(t, &got)
	if got.Name != "Renamed" || got.Description != "Desc" || got.Icon != "rocket" || got.Color != "blue" {
		t.Fatalf("patched fields = %+v", got)
	}
	if got.Lead != "coder" || len(got.Members) != 2 || got.Members[0] != "lana" || got.Members[1] != "writer" {
		t.Fatalf("lead/members = %q / %v", got.Lead, got.Members)
	}
	if got.Instructions.Source != "lana" || got.Instructions.Text != "Do it" || got.Instructions.Notes != "note" {
		t.Fatalf("instructions = %+v", got.Instructions)
	}
	if !got.AttachmentsInFolder || !got.Pinned {
		t.Fatalf("toggles = in_folder %v pinned %v", got.AttachmentsInFolder, got.Pinned)
	}
	if got.AttachRoot != got.Folder {
		t.Fatalf("attach_root = %q, want project folder %q", got.AttachRoot, got.Folder)
	}

	// Unknown agent.
	resp = serveProject(t, s, http.MethodPatch, "/v1/projects/"+p.ID, projectJSONBody(t, map[string]any{"members": []string{"ghost"}}), cookie, csrf)
	assertProjectError(t, resp, http.StatusBadRequest, "unknown_agent")

	// Invalid icon fails validation.
	resp = serveProject(t, s, http.MethodPatch, "/v1/projects/"+p.ID, projectJSONBody(t, map[string]any{"icon": "bogus"}), cookie, csrf)
	assertProjectError(t, resp, http.StatusBadRequest, "invalid_request")

	// Relink to a new folder.
	relinked := filepath.Join(home, "relinked")
	if err := os.MkdirAll(relinked, 0o755); err != nil {
		t.Fatal(err)
	}
	resp = serveProject(t, s, http.MethodPatch, "/v1/projects/"+p.ID, projectJSONBody(t, map[string]any{"folder": relinked}), cookie, csrf)
	if resp.code != http.StatusOK {
		t.Fatalf("relink status = %d, body = %s", resp.code, resp.body)
	}
	resp.json(t, &got)
	if got.Folder != relinked {
		t.Fatalf("relinked folder = %q, want %q", got.Folder, relinked)
	}

	// Relink to a taken folder, outside home, and a missing folder.
	otherDir := filepath.Join(home, "other")
	if err := os.MkdirAll(otherDir, 0o755); err != nil {
		t.Fatal(err)
	}
	createProjectForTest(t, s, cookie, csrf, map[string]any{"mode": "link", "name": "Other", "folder": otherDir})

	resp = serveProject(t, s, http.MethodPatch, "/v1/projects/"+p.ID, projectJSONBody(t, map[string]any{"folder": otherDir}), cookie, csrf)
	assertProjectError(t, resp, http.StatusConflict, "folder_taken")

	resp = serveProject(t, s, http.MethodPatch, "/v1/projects/"+p.ID, projectJSONBody(t, map[string]any{"folder": t.TempDir()}), cookie, csrf)
	assertProjectError(t, resp, http.StatusForbidden, "forbidden")

	resp = serveProject(t, s, http.MethodPatch, "/v1/projects/"+p.ID, projectJSONBody(t, map[string]any{"folder": filepath.Join(home, "missing")}), cookie, csrf)
	assertProjectError(t, resp, http.StatusNotFound, "folder_not_found")

	// Unknown id.
	resp = serveProject(t, s, http.MethodPatch, "/v1/projects/missing", projectJSONBody(t, map[string]any{"pinned": true}), cookie, csrf)
	assertProjectError(t, resp, http.StatusNotFound, "project_not_found")
}

func TestProjectDeleteUnlinksSessions(t *testing.T) {
	s, backend, cookie, csrf, home := newProjectTestServer(t)
	dir := filepath.Join(home, "work", "keep")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := createProjectForTest(t, s, cookie, csrf, map[string]any{"mode": "link", "name": "Keep", "folder": dir})
	backend.addProjectSession(core.SessionInfo{ID: "s1", Agent: "lana", Status: "idle"}, p.ID)
	backend.addProjectSession(core.SessionInfo{ID: "s2", Agent: "lana", Status: "idle"}, p.ID)

	resp := serveProject(t, s, http.MethodDelete, "/v1/projects/"+p.ID, "", cookie, "")
	assertProjectError(t, resp, http.StatusForbidden, "csrf_invalid")

	resp = serveProject(t, s, http.MethodDelete, "/v1/projects/"+p.ID, "", cookie, csrf)
	if resp.code != http.StatusNoContent {
		t.Fatalf("delete status = %d, body = %s", resp.code, resp.body)
	}
	if len(resp.body) != 0 {
		t.Fatalf("delete body = %q, want empty", resp.body)
	}
	for _, sessionID := range []string{"s1", "s2"} {
		if got, ok := backend.sessionProject(sessionID); !ok || got != "" {
			t.Fatalf("session %s project = %q (found %v), want empty", sessionID, got, ok)
		}
	}
	resp = serveProject(t, s, http.MethodGet, "/v1/projects/"+p.ID, "", cookie, "")
	assertProjectError(t, resp, http.StatusNotFound, "project_not_found")
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("linked folder was removed: %v", err)
	}

	resp = serveProject(t, s, http.MethodDelete, "/v1/projects/missing", "", cookie, csrf)
	assertProjectError(t, resp, http.StatusNotFound, "project_not_found")
}

func TestProjectChatsCandidatesAndLink(t *testing.T) {
	s, backend, cookie, csrf, home := newProjectTestServer(t)
	p := createProjectForTest(t, s, cookie, csrf, map[string]any{"mode": "create", "name": "Chat Project"})

	backend.addProjectSession(core.SessionInfo{ID: "c1", Agent: "lana", Title: "One", Status: "idle", UpdatedAt: 100, CreatedAt: 10}, p.ID)
	backend.addProjectSession(core.SessionInfo{ID: "c2", Agent: "coder", Title: "Two", Status: "running", UpdatedAt: 200, CreatedAt: 20}, p.ID)

	resp := serveProject(t, s, http.MethodGet, "/v1/projects/"+p.ID+"/chats", "", cookie, "")
	if resp.code != http.StatusOK {
		t.Fatalf("chats status = %d, body = %s", resp.code, resp.body)
	}
	var chats listProjectChatsResponse
	resp.json(t, &chats)
	if len(chats.Chats) != 2 || chats.Chats[0].SessionID != "c2" || chats.Chats[1].SessionID != "c1" {
		t.Fatalf("chats = %+v, want newest first", chats.Chats)
	}
	if chats.Chats[0].Project != p.ID || chats.Chats[0].Title != "Two" || chats.Chats[0].Agent != "coder" || chats.Chats[0].Status != "running" {
		t.Fatalf("chat row = %+v", chats.Chats[0])
	}

	// Candidates: earlier no-project chats whose workspace is the folder or inside it.
	folder := filepath.Join(home, "work", "legacy")
	if err := os.MkdirAll(filepath.Join(folder, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	backend.addProjectSession(core.SessionInfo{ID: "f1", Agent: "lana", Title: "Legacy", Status: "idle", Workspace: folder, UpdatedAt: 50}, "")
	backend.addProjectSession(core.SessionInfo{ID: "f2", Agent: "lana", Title: "Sub", Status: "idle", Workspace: filepath.Join(folder, "sub"), UpdatedAt: 60}, "")
	backend.addProjectSession(core.SessionInfo{ID: "f3", Agent: "lana", Title: "Other", Status: "idle", Workspace: filepath.Join(home, "work", "other"), UpdatedAt: 70}, "")
	backend.addProjectSession(core.SessionInfo{ID: "f4", Agent: "lana", Title: "In project", Status: "idle", Workspace: folder, UpdatedAt: 80}, p.ID)

	resp = serveProject(t, s, http.MethodGet, "/v1/projects/candidates?folder="+url.QueryEscape("~/work/legacy"), "", cookie, "")
	if resp.code != http.StatusOK {
		t.Fatalf("candidates status = %d, body = %s", resp.code, resp.body)
	}
	resp.json(t, &chats)
	if len(chats.Chats) != 2 || chats.Chats[0].SessionID != "f2" || chats.Chats[1].SessionID != "f1" {
		t.Fatalf("candidates = %+v, want f2 then f1", chats.Chats)
	}
	for _, chat := range chats.Chats {
		if chat.Project != "" {
			t.Fatalf("candidate project = %q, want empty", chat.Project)
		}
	}

	// Link earlier chats.
	resp = serveProject(t, s, http.MethodPost, "/v1/projects/"+p.ID+"/chats/link", projectJSONBody(t, map[string]any{
		"session_ids": []string{"f1", "f3"},
	}), cookie, csrf)
	if resp.code != http.StatusOK {
		t.Fatalf("link status = %d, body = %s", resp.code, resp.body)
	}
	var linked linkProjectChatsResponse
	resp.json(t, &linked)
	if linked.Linked != 2 {
		t.Fatalf("linked = %d, want 2", linked.Linked)
	}
	for _, sessionID := range []string{"f1", "f3"} {
		if got, _ := backend.sessionProject(sessionID); got != p.ID {
			t.Fatalf("session %s project = %q, want %q", sessionID, got, p.ID)
		}
	}

	// Unknown session id is mapped to not found.
	resp = serveProject(t, s, http.MethodPost, "/v1/projects/"+p.ID+"/chats/link", projectJSONBody(t, map[string]any{
		"session_ids": []string{"missing"},
	}), cookie, csrf)
	assertProjectError(t, resp, http.StatusNotFound, "not_found")
}

func TestProjectAttachmentsListFetchAndEscape(t *testing.T) {
	s, backend, cookie, csrf, _ := newProjectTestServer(t)
	p := createProjectForTest(t, s, cookie, csrf, map[string]any{"mode": "create", "name": "Files"})

	root := backend.store.Dir(p.ID)
	attachDir := filepath.Join(root, attach.Dir)
	oldPath := filepath.Join(attachDir, "2026-12-18", "old.txt")
	newPath := filepath.Join(attachDir, "2026-12-19", "new.txt")
	if err := os.MkdirAll(filepath.Dir(oldPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(newPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldPath, []byte("old-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newPath, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Unix(1700000000, 0)
	newTime := time.Unix(1700000100, 0)
	if err := os.Chtimes(oldPath, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(newPath, newTime, newTime); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(attachDir, "2026-12-19", "subdir"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "secret.txt"), []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	resp := serveProject(t, s, http.MethodGet, "/v1/projects/"+p.ID+"/attachments", "", cookie, "")
	if resp.code != http.StatusOK {
		t.Fatalf("attachments status = %d, body = %s", resp.code, resp.body)
	}
	var list listProjectAttachmentsResponse
	resp.json(t, &list)
	if len(list.Files) != 2 {
		t.Fatalf("files = %+v, want 2 regular files", list.Files)
	}
	newest := list.Files[0]
	if newest.Path != "attachments/2026-12-19/new.txt" || newest.Name != "new.txt" || newest.Size != 5 || newest.ModTime != newTime.UnixMilli() {
		t.Fatalf("newest = %+v", newest)
	}
	oldest := list.Files[1]
	if oldest.Path != "attachments/2026-12-18/old.txt" || oldest.Name != "old.txt" || oldest.Size != int64(len("old-bytes")) || oldest.ModTime != oldTime.UnixMilli() {
		t.Fatalf("oldest = %+v", oldest)
	}

	rr := serveAuth(s, settingsRequest(http.MethodGet, "/v1/projects/"+p.ID+"/attachments/2026-12-19/new.txt", "", cookie, ""))
	if rr.Code != http.StatusOK {
		t.Fatalf("fetch status = %d, body = %q", rr.Code, rr.Body.String())
	}
	if rr.Body.String() != "hello" {
		t.Fatalf("fetch body = %q, want hello", rr.Body.String())
	}
	if ct := rr.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Fatalf("Content-Type = %q, want text/plain", ct)
	}

	// Path escape is rejected (encoded dot segments survive mux cleaning).
	rr = serveAuth(s, settingsRequest(http.MethodGet, "/v1/projects/"+p.ID+"/attachments/%2e%2e/secret.txt", "", cookie, ""))
	if rr.Code == http.StatusOK || strings.Contains(rr.Body.String(), "top-secret") {
		t.Fatalf("escape status = %d, body = %q", rr.Code, rr.Body.String())
	}

	// attachments_in_folder moves the attachment root to the project folder.
	inFolder := filepath.Join(p.Folder, attach.Dir, "2026-12-19")
	if err := os.MkdirAll(inFolder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(inFolder, "inside.txt"), []byte("inside"), 0o600); err != nil {
		t.Fatal(err)
	}
	resp = serveProject(t, s, http.MethodPatch, "/v1/projects/"+p.ID, projectJSONBody(t, map[string]any{"attachments_in_folder": true}), cookie, csrf)
	if resp.code != http.StatusOK {
		t.Fatalf("enable attachments_in_folder status = %d, body = %s", resp.code, resp.body)
	}
	resp = serveProject(t, s, http.MethodGet, "/v1/projects/"+p.ID+"/attachments", "", cookie, "")
	resp.json(t, &list)
	if len(list.Files) != 1 || list.Files[0].Path != "attachments/2026-12-19/inside.txt" {
		t.Fatalf("in-folder attachments = %+v", list.Files)
	}

	// Unknown project id.
	resp = serveProject(t, s, http.MethodGet, "/v1/projects/missing/attachments", "", cookie, "")
	assertProjectError(t, resp, http.StatusNotFound, "project_not_found")
}

func TestProjectFolderInfo(t *testing.T) {
	s, _, cookie, csrf, home := newProjectTestServer(t)
	folder := filepath.Join(home, "facts")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "AGENTS.md"), []byte("# agents\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	resp := serveProject(t, s, http.MethodGet, "/v1/projects/folder-info?folder="+url.QueryEscape("~/facts"), "", cookie, "")
	if resp.code != http.StatusOK {
		t.Fatalf("folder-info status = %d, body = %s", resp.code, resp.body)
	}
	var info folderInfoJSON
	resp.json(t, &info)
	if !info.Exists || !info.AgentsMD || info.ProjectMD || info.ClaudeMD || info.Git {
		t.Fatalf("folder info = %+v", info)
	}
	if info.TakenBy != "" {
		t.Fatalf("taken_by = %q, want empty", info.TakenBy)
	}

	p := createProjectForTest(t, s, cookie, csrf, map[string]any{"mode": "link", "name": "Facts", "folder": folder})
	resp = serveProject(t, s, http.MethodGet, "/v1/projects/folder-info?folder="+url.QueryEscape(folder), "", cookie, "")
	resp.json(t, &info)
	if info.TakenBy != p.ID {
		t.Fatalf("taken_by = %q, want %q", info.TakenBy, p.ID)
	}

	// Missing folder answers exists=false.
	resp = serveProject(t, s, http.MethodGet, "/v1/projects/folder-info?folder="+url.QueryEscape(filepath.Join(home, "nope")), "", cookie, "")
	resp.json(t, &info)
	if info.Exists {
		t.Fatalf("missing folder info = %+v, want exists false", info)
	}

	resp = serveProject(t, s, http.MethodGet, "/v1/projects/folder-info", "", cookie, "")
	assertProjectError(t, resp, http.StatusBadRequest, "invalid_request")
}

func TestProjectInstructionsReadOrder(t *testing.T) {
	s, _, cookie, csrf, _ := newProjectTestServer(t)
	p := createProjectForTest(t, s, cookie, csrf, map[string]any{"mode": "create", "name": "Guides"})

	if err := os.WriteFile(filepath.Join(p.Folder, "PROJECT.md"), []byte("# project\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.Folder, "CLAUDE.md"), []byte("# claude\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	resp := serveProject(t, s, http.MethodGet, "/v1/projects/"+p.ID+"/instructions", "", cookie, "")
	if resp.code != http.StatusOK {
		t.Fatalf("GET instructions status = %d, body = %s", resp.code, resp.body)
	}
	var got projectInstructionsJSON
	resp.json(t, &got)
	if got.File != "CLAUDE.md" || !got.Exists || got.Text != "# claude\n" || got.Size != int64(len("# claude\n")) || got.ModTime <= 0 {
		t.Fatalf("instructions = %+v, want CLAUDE.md", got)
	}

	if err := os.WriteFile(filepath.Join(p.Folder, "AGENTS.md"), []byte("# agents\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	resp = serveProject(t, s, http.MethodGet, "/v1/projects/"+p.ID+"/instructions", "", cookie, "")
	if resp.code != http.StatusOK {
		t.Fatalf("GET instructions status = %d, body = %s", resp.code, resp.body)
	}
	resp.json(t, &got)
	if got.File != "AGENTS.md" || !got.Exists || got.Text != "# agents\n" || got.Size != int64(len("# agents\n")) {
		t.Fatalf("instructions = %+v, want AGENTS.md first", got)
	}
}

func TestProjectInstructionsMissing(t *testing.T) {
	s, _, cookie, csrf, _ := newProjectTestServer(t)
	p := createProjectForTest(t, s, cookie, csrf, map[string]any{"mode": "create", "name": "Empty"})

	resp := serveProject(t, s, http.MethodGet, "/v1/projects/"+p.ID+"/instructions", "", cookie, "")
	if resp.code != http.StatusOK {
		t.Fatalf("GET instructions status = %d, body = %s", resp.code, resp.body)
	}
	var got projectInstructionsJSON
	resp.json(t, &got)
	if got.File != "AGENTS.md" || got.Exists || got.Text != "" || got.Size != 0 || got.ModTime != 0 {
		t.Fatalf("missing instructions = %+v, want empty AGENTS.md", got)
	}

	if err := os.RemoveAll(p.Folder); err != nil {
		t.Fatal(err)
	}
	resp = serveProject(t, s, http.MethodGet, "/v1/projects/"+p.ID+"/instructions", "", cookie, "")
	assertProjectError(t, resp, http.StatusConflict, "folder_missing")
	resp = serveProject(t, s, http.MethodPut, "/v1/projects/"+p.ID+"/instructions", projectJSONBody(t, map[string]any{"text": "x"}), cookie, csrf)
	assertProjectError(t, resp, http.StatusConflict, "folder_missing")

	resp = serveProject(t, s, http.MethodGet, "/v1/projects/missing/instructions", "", cookie, "")
	assertProjectError(t, resp, http.StatusNotFound, "project_not_found")
}

func TestProjectInstructionsWrite(t *testing.T) {
	s, _, cookie, csrf, _ := newProjectTestServer(t)
	p := createProjectForTest(t, s, cookie, csrf, map[string]any{"mode": "create", "name": "Writable"})
	path := "/v1/projects/" + p.ID + "/instructions"

	// A new file defaults to AGENTS.md with mode 0644.
	resp := serveProject(t, s, http.MethodPut, path, projectJSONBody(t, map[string]any{"text": "# Guide\n"}), cookie, csrf)
	if resp.code != http.StatusOK {
		t.Fatalf("PUT instructions status = %d, body = %s", resp.code, resp.body)
	}
	var got projectInstructionsJSON
	resp.json(t, &got)
	if got.File != "AGENTS.md" || !got.Exists || got.Text != "# Guide\n" || got.Size != int64(len("# Guide\n")) || got.ModTime <= 0 {
		t.Fatalf("PUT instructions = %+v", got)
	}
	target := filepath.Join(p.Folder, "AGENTS.md")
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "# Guide\n" {
		t.Fatalf("file on disk = %q, err = %v", data, err)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Fatalf("new file mode = %o, want 0644", info.Mode().Perm())
	}

	// An existing file keeps its mode and requires the current content hash.
	if err := os.Chmod(target, 0o600); err != nil {
		t.Fatal(err)
	}
	resp = serveProject(t, s, http.MethodPut, path, projectJSONBody(t, map[string]any{
		"file": "AGENTS.md", "text": "# New\n", "expected_mod_time": got.ModTime,
		"expected_sha256": got.SHA256, "expected_exists": true,
	}), cookie, csrf)
	if resp.code != http.StatusOK {
		t.Fatalf("PUT existing status = %d, body = %s", resp.code, resp.body)
	}
	resp.json(t, &got)
	if got.Text != "# New\n" || got.Size != int64(len("# New\n")) {
		t.Fatalf("PUT existing = %+v", got)
	}
	data, err = os.ReadFile(target)
	if err != nil || string(data) != "# New\n" {
		t.Fatalf("updated file on disk = %q, err = %v", data, err)
	}
	info, err = os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("existing file mode = %o, want 0600", info.Mode().Perm())
	}

	// Another accepted name writes that file.
	resp = serveProject(t, s, http.MethodPut, path, projectJSONBody(t, map[string]any{
		"file": "PROJECT.md", "text": "project notes", "expected_mod_time": 0,
	}), cookie, csrf)
	if resp.code != http.StatusOK {
		t.Fatalf("PUT PROJECT.md status = %d, body = %s", resp.code, resp.body)
	}
	resp.json(t, &got)
	if got.File != "PROJECT.md" || got.Text != "project notes" {
		t.Fatalf("PUT PROJECT.md = %+v", got)
	}

	// Writes require CSRF.
	resp = serveProject(t, s, http.MethodPut, path, projectJSONBody(t, map[string]any{"text": "no csrf"}), cookie, "")
	assertProjectError(t, resp, http.StatusForbidden, "csrf_invalid")
}

func TestProjectInstructionsStale(t *testing.T) {
	s, _, cookie, csrf, _ := newProjectTestServer(t)
	p := createProjectForTest(t, s, cookie, csrf, map[string]any{"mode": "create", "name": "Stale"})
	target := filepath.Join(p.Folder, "AGENTS.md")
	if err := os.WriteFile(target, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	resp := serveProject(t, s, http.MethodGet, "/v1/projects/"+p.ID+"/instructions", "", cookie, "")
	if resp.code != http.StatusOK {
		t.Fatalf("GET instructions status = %d, body = %s", resp.code, resp.body)
	}
	var got projectInstructionsJSON
	resp.json(t, &got)

	resp = serveProject(t, s, http.MethodPut, "/v1/projects/"+p.ID+"/instructions", projectJSONBody(t, map[string]any{
		"file": "AGENTS.md", "text": "mine", "expected_mod_time": got.ModTime,
	}), cookie, csrf)
	assertProjectError(t, resp, http.StatusConflict, "stale_file")
	if data, err := os.ReadFile(target); err != nil || string(data) != "old" {
		t.Fatalf("legacy write without sha256 changed the file: %q, err = %v", data, err)
	}

	resp = serveProject(t, s, http.MethodPut, "/v1/projects/"+p.ID+"/instructions", projectJSONBody(t, map[string]any{
		"file": "AGENTS.md", "text": "mine", "expected_mod_time": got.ModTime, "expected_sha256": "deadbeef", "expected_exists": true,
	}), cookie, csrf)
	assertProjectError(t, resp, http.StatusConflict, "stale_file")
	if data, err := os.ReadFile(target); err != nil || string(data) != "old" {
		t.Fatalf("stale write changed the file: %q, err = %v", data, err)
	}

	resp = serveProject(t, s, http.MethodPut, "/v1/projects/"+p.ID+"/instructions", projectJSONBody(t, map[string]any{
		"file": "AGENTS.md", "text": "mine", "expected_mod_time": got.ModTime, "expected_sha256": got.SHA256, "expected_exists": true,
	}), cookie, csrf)
	if resp.code != http.StatusOK {
		t.Fatalf("PUT current status = %d, body = %s", resp.code, resp.body)
	}
	resp.json(t, &got)
	if got.Text != "mine" {
		t.Fatalf("PUT current text = %q, want mine", got.Text)
	}
}

func TestProjectInstructionsSameSecondEditAndDelete(t *testing.T) {
	s, _, cookie, csrf, _ := newProjectTestServer(t)
	p := createProjectForTest(t, s, cookie, csrf, map[string]any{"mode": "create", "name": "Conflict"})
	target := filepath.Join(p.Folder, "AGENTS.md")
	if err := os.WriteFile(target, []byte("initial"), 0o644); err != nil {
		t.Fatal(err)
	}
	resp := serveProject(t, s, http.MethodGet, "/v1/projects/"+p.ID+"/instructions", "", cookie, "")
	if resp.code != http.StatusOK {
		t.Fatalf("GET instructions status = %d, body = %s", resp.code, resp.body)
	}
	var got projectInstructionsJSON
	resp.json(t, &got)
	if got.SHA256 == "" {
		t.Fatal("GET instructions missing sha256")
	}
	origInfo, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate an external edit within the exact same second.
	if err := os.WriteFile(target, []byte("external-edit"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(target, origInfo.ModTime(), origInfo.ModTime()); err != nil {
		t.Fatal(err)
	}
	existsTrue := true
	resp = serveProject(t, s, http.MethodPut, "/v1/projects/"+p.ID+"/instructions", projectJSONBody(t, map[string]any{
		"file":              "AGENTS.md",
		"text":              "mine",
		"expected_mod_time": got.ModTime,
		"expected_sha256":   got.SHA256,
		"expected_exists":   existsTrue,
	}), cookie, csrf)
	assertProjectError(t, resp, http.StatusConflict, "stale_file")
	if data, err := os.ReadFile(target); err != nil || string(data) != "external-edit" {
		t.Fatalf("same-second conflict overwrote file: %q, err = %v", data, err)
	}

	// Legacy client sending only expected_mod_time on the same second also gets 409.
	resp = serveProject(t, s, http.MethodPut, "/v1/projects/"+p.ID+"/instructions", projectJSONBody(t, map[string]any{
		"file":              "AGENTS.md",
		"text":              "legacy-overwrite",
		"expected_mod_time": got.ModTime,
	}), cookie, csrf)
	assertProjectError(t, resp, http.StatusConflict, "stale_file")
	if data, err := os.ReadFile(target); err != nil || string(data) != "external-edit" {
		t.Fatalf("legacy same-second write overwrote file: %q, err = %v", data, err)
	}

	// Simulate the file being deleted after the editor opened.
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	resp = serveProject(t, s, http.MethodPut, "/v1/projects/"+p.ID+"/instructions", projectJSONBody(t, map[string]any{
		"file":              "AGENTS.md",
		"text":              "resurrected",
		"expected_mod_time": got.ModTime,
		"expected_sha256":   got.SHA256,
		"expected_exists":   existsTrue,
	}), cookie, csrf)
	assertProjectError(t, resp, http.StatusConflict, "stale_file")
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted file was recreated: err = %v", err)
	}

	// Legacy client sending only expected_mod_time > 0 also gets 409 on delete.
	resp = serveProject(t, s, http.MethodPut, "/v1/projects/"+p.ID+"/instructions", projectJSONBody(t, map[string]any{
		"file":              "AGENTS.md",
		"text":              "resurrected-legacy",
		"expected_mod_time": got.ModTime,
	}), cookie, csrf)
	assertProjectError(t, resp, http.StatusConflict, "stale_file")
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted file was recreated by legacy client: err = %v", err)
	}
}

func TestLinkProjectChatsAtomic(t *testing.T) {
	s, backend, cookie, csrf, _ := newProjectTestServer(t)
	p := createProjectForTest(t, s, cookie, csrf, map[string]any{"mode": "create", "name": "Atomic"})
	s1 := backend.addProjectSession(core.SessionInfo{ID: "f1", Agent: "alpha", Workspace: p.Folder}, "")

	resp := serveProject(t, s, http.MethodPost, "/v1/projects/"+p.ID+"/chats/link", projectJSONBody(t, map[string]any{
		"session_ids": []string{s1.ID, "missing"},
	}), cookie, csrf)
	if resp.code != http.StatusNotFound {
		t.Fatalf("link status = %d, want 404, body = %s", resp.code, resp.body)
	}
	sessions, err := backend.ProjectSessions(context.Background(), p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 0 {
		t.Fatalf("project sessions after failed link = %+v, want empty", sessions)
	}
}

func TestCreateProjectRollsBackOnLinkFailure(t *testing.T) {
	s, backend, cookie, csrf, _ := newProjectTestServer(t)
	store := backend.ProjectStore()
	folder := filepath.Join(t.TempDir(), "rollback-proj")
	s1 := backend.addProjectSession(core.SessionInfo{ID: "c1", Agent: "alpha", Workspace: folder}, "")

	resp := serveProject(t, s, http.MethodPost, "/v1/projects", projectJSONBody(t, map[string]any{
		"mode":     "create",
		"name":     "Rollback",
		"folder":   folder,
		"sessions": []string{s1.ID, "missing"},
	}), cookie, csrf)
	if resp.code != http.StatusNotFound {
		t.Fatalf("create status = %d, want 404, body = %s", resp.code, resp.body)
	}
	list, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("projects after rollback = %+v, want empty", list)
	}
	if _, err := os.Stat(folder); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("created folder was not removed on rollback: err = %v", err)
	}
	if got := backend.psessions[0].project; got != "" {
		t.Fatalf("session c1 moved despite failed create: project = %q", got)
	}
}

func TestProjectInstructionsInvalidNames(t *testing.T) {
	s, _, cookie, csrf, _ := newProjectTestServer(t)
	p := createProjectForTest(t, s, cookie, csrf, map[string]any{"mode": "create", "name": "Names"})

	for _, name := range []string{
		"README.md",
		"agents.md",
		"../AGENTS.md",
		"sub/AGENTS.md",
		`..\AGENTS.md`,
		"AGENTS.md/..",
	} {
		resp := serveProject(t, s, http.MethodPut, "/v1/projects/"+p.ID+"/instructions", projectJSONBody(t, map[string]any{
			"file": name, "text": "x",
		}), cookie, csrf)
		assertProjectError(t, resp, http.StatusBadRequest, "invalid_file")
	}
	entries, err := os.ReadDir(p.Folder)
	if err != nil || len(entries) != 0 {
		t.Fatalf("folder entries = %v, err = %v, want none", entries, err)
	}
}

func TestProjectInstructionsArchived(t *testing.T) {
	s, _, cookie, csrf, _ := newProjectTestServer(t)
	p := createProjectForTest(t, s, cookie, csrf, map[string]any{"mode": "create", "name": "Archived"})

	resp := serveProject(t, s, http.MethodPatch, "/v1/projects/"+p.ID, projectJSONBody(t, map[string]any{
		"archived": true,
	}), cookie, csrf)
	if resp.code != http.StatusOK {
		t.Fatalf("archive status = %d, body = %s", resp.code, resp.body)
	}
	resp = serveProject(t, s, http.MethodPut, "/v1/projects/"+p.ID+"/instructions", projectJSONBody(t, map[string]any{
		"text": "x",
	}), cookie, csrf)
	assertProjectError(t, resp, http.StatusConflict, "project_archived")
	if _, err := os.Stat(filepath.Join(p.Folder, "AGENTS.md")); !os.IsNotExist(err) {
		t.Fatalf("archived write touched the folder: %v", err)
	}
}

func TestProjectInstructionsTooLarge(t *testing.T) {
	s, _, cookie, csrf, _ := newProjectTestServer(t)
	p := createProjectForTest(t, s, cookie, csrf, map[string]any{"mode": "create", "name": "Big"})
	target := filepath.Join(p.Folder, "AGENTS.md")
	big := strings.Repeat("a", projectInstructionsLimit+1)
	if err := os.WriteFile(target, []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}

	resp := serveProject(t, s, http.MethodGet, "/v1/projects/"+p.ID+"/instructions", "", cookie, "")
	assertProjectError(t, resp, http.StatusRequestEntityTooLarge, "too_large")

	resp = serveProject(t, s, http.MethodPut, "/v1/projects/"+p.ID+"/instructions", projectJSONBody(t, map[string]any{
		"text": big,
	}), cookie, csrf)
	assertProjectError(t, resp, http.StatusRequestEntityTooLarge, "too_large")

	// Exactly 256 KB is accepted.
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	exact := strings.Repeat("b", projectInstructionsLimit)
	resp = serveProject(t, s, http.MethodPut, "/v1/projects/"+p.ID+"/instructions", projectJSONBody(t, map[string]any{
		"text": exact,
	}), cookie, csrf)
	if resp.code != http.StatusOK {
		t.Fatalf("PUT exact limit status = %d, body = %s", resp.code, resp.body)
	}
	var got projectInstructionsJSON
	resp.json(t, &got)
	if got.Size != int64(projectInstructionsLimit) {
		t.Fatalf("size = %d, want %d", got.Size, projectInstructionsLimit)
	}
}

func TestProjectWriteRoutesRequireCSRF(t *testing.T) {
	s, _, cookie, csrf, _ := newProjectTestServer(t)
	p := createProjectForTest(t, s, cookie, csrf, map[string]any{"mode": "create", "name": "Csrf"})
	cases := []struct {
		method string
		target string
		body   string
	}{
		{http.MethodPost, "/v1/projects", projectJSONBody(t, map[string]any{"mode": "create", "name": "No"})},
		{http.MethodPatch, "/v1/projects/" + p.ID, projectJSONBody(t, map[string]any{"name": "No"})},
		{http.MethodDelete, "/v1/projects/" + p.ID, ""},
		{http.MethodPost, "/v1/projects/" + p.ID + "/chats/link", projectJSONBody(t, map[string]any{"session_ids": []string{}})},
		{http.MethodPut, "/v1/projects/" + p.ID + "/instructions", projectJSONBody(t, map[string]any{"text": "x"})},
	}
	for _, tc := range cases {
		resp := serveProject(t, s, tc.method, tc.target, tc.body, cookie, "")
		assertProjectError(t, resp, http.StatusForbidden, "csrf_invalid")
	}
}

func TestProjectRoutesUnavailableWithoutPort(t *testing.T) {
	s, cookie, csrf := newLoggedInSessionServer(t, newFakeWebBackend())
	cases := []struct {
		method string
		target string
		body   string
		csrf   string
	}{
		{http.MethodGet, "/v1/projects", "", ""},
		{http.MethodPost, "/v1/projects", "{}", csrf},
		{http.MethodGet, "/v1/projects/x", "", ""},
		{http.MethodPatch, "/v1/projects/x", "{}", csrf},
		{http.MethodDelete, "/v1/projects/x", "", csrf},
		{http.MethodGet, "/v1/projects/x/chats", "", ""},
		{http.MethodGet, "/v1/projects/candidates?folder=/tmp", "", ""},
		{http.MethodPost, "/v1/projects/x/chats/link", "{}", csrf},
		{http.MethodGet, "/v1/projects/x/attachments", "", ""},
		{http.MethodGet, "/v1/projects/x/attachments/a.txt", "", ""},
		{http.MethodGet, "/v1/projects/x/instructions", "", ""},
		{http.MethodPut, "/v1/projects/x/instructions", "{}", csrf},
		{http.MethodGet, "/v1/projects/folder-info?folder=/tmp", "", ""},
		{http.MethodGet, "/v1/agents/lana/desk", "", ""},
	}
	for _, tc := range cases {
		resp := serveProject(t, s, tc.method, tc.target, tc.body, cookie, tc.csrf)
		assertProjectError(t, resp, http.StatusServiceUnavailable, "projects_unavailable")
	}
}

func assertProjectError(t *testing.T, resp *httptestResponse, status int, code string) {
	t.Helper()
	if resp.code != status {
		t.Fatalf("status = %d, want %d; body = %s", resp.code, status, resp.body)
	}
	env := decodeError(t, resp)
	if env.Error.Code != code {
		t.Fatalf("code = %q, want %q; body = %s", env.Error.Code, code, resp.body)
	}
}

func TestProjectChatsExcludeHiddenChannels(t *testing.T) {
	s, backend, cookie, csrf, _ := newProjectTestServer(t)
	p := createProjectForTest(t, s, cookie, csrf, map[string]any{"mode": "create", "name": "Hidden Channels"})

	webSess := backend.addProjectSession(core.SessionInfo{
		ID: "chat-web", Agent: "alpha", Channel: "web", Workspace: p.Folder, Status: SessionStatusIdle, UpdatedAt: 1000,
	}, p.ID)
	backend.addProjectSession(core.SessionInfo{
		ID: "chat-orch", Agent: "alpha", Channel: "orchestration", Workspace: p.Folder, Status: SessionStatusRunning, UpdatedAt: 2000,
	}, p.ID)
	backend.addProjectSession(core.SessionInfo{
		ID: "chat-wf", Agent: "alpha", Channel: "workflow", Workspace: p.Folder, Status: SessionStatusWaitingInput, UpdatedAt: 3000,
	}, p.ID)
	// Also add an unlinked orchestration session in the project folder to verify candidates exclude it.
	backend.addProjectSession(core.SessionInfo{
		ID: "cand-web", Agent: "alpha", Channel: "web", Workspace: p.Folder, UpdatedAt: 1500,
	}, "")
	backend.addProjectSession(core.SessionInfo{
		ID: "cand-orch", Agent: "alpha", Channel: "orchestration", Workspace: p.Folder, UpdatedAt: 2500,
	}, "")

	// Project stats count only visible chat sessions.
	resp := serveProject(t, s, http.MethodGet, "/v1/projects/"+p.ID, "", cookie, "")
	if resp.code != http.StatusOK {
		t.Fatalf("GET project status = %d, body = %s", resp.code, resp.body)
	}
	var proj projectJSON
	resp.json(t, &proj)
	if proj.Stats.Chats != 1 || proj.Stats.Working != 0 || proj.Stats.NeedsYou != 0 || proj.Stats.LastActive != 1000 {
		t.Fatalf("project stats leaked hidden channels: %+v", proj.Stats)
	}

	// Project Chats tab list excludes orchestration and workflow sessions.
	resp = serveProject(t, s, http.MethodGet, "/v1/projects/"+p.ID+"/chats", "", cookie, "")
	if resp.code != http.StatusOK {
		t.Fatalf("GET project chats status = %d, body = %s", resp.code, resp.body)
	}
	var chats listProjectChatsResponse
	resp.json(t, &chats)
	if len(chats.Chats) != 1 || chats.Chats[0].SessionID != webSess.ID {
		t.Fatalf("project chats = %+v, want only %s", chats.Chats, webSess.ID)
	}

	// Folder candidates exclude hidden channels too.
	resp = serveProject(t, s, http.MethodGet, "/v1/projects/candidates?folder="+url.QueryEscape(p.Folder), "", cookie, "")
	if resp.code != http.StatusOK {
		t.Fatalf("GET candidates status = %d, body = %s", resp.code, resp.body)
	}
	var cands listProjectChatsResponse
	resp.json(t, &cands)
	if len(cands.Chats) != 1 || cands.Chats[0].SessionID != "cand-web" {
		t.Fatalf("candidates = %+v, want only cand-web", cands.Chats)
	}
}
