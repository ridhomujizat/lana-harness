package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/orchestration"
	"github.com/ridhomujizat/lana-harness/internal/projects"
)

func TestWorkbenchTaskFolders(t *testing.T) {
	s, backend, cookie, csrf, home := newProjectTestServer(t)
	proj, err := backend.store.Create(projects.Project{Name: "Demo", Folder: filepath.Join(home, "demo"), Lead: "lana"})
	if err != nil {
		t.Fatal(err)
	}
	svc := orchestration.NewService(orchestration.ServiceOptions{DisableAutoExec: true})
	defer svc.Close()
	s.SetOrchestration(svc)
	scope := orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: proj.ID}
	task, err := svc.CreateTask(t.Context(), scope, "owner", orchestration.CreateTaskRequest{Title: "Timer"})
	if err != nil {
		t.Fatal(err)
	}
	dir := "/p/.lana-worktrees/demo/" + strings.ToLower(task.ID)[:24] + "-owner-17"
	query := url.Values{"dir": {dir, "/p/demo", "/p/.lana-worktrees/demo/task_unknown-owner-1"}}.Encode()
	rec := doAuthOrchRequest(t, s, cookie, csrf, http.MethodGet, "/v1/workbench/task-folders?"+query, nil)
	var got struct{ Folders []taskFolder }
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatal(rec.Code, rec.Body.String())
	}
	want := taskFolder{Dir: dir, ProjectID: proj.ID, Project: "Demo", TaskID: task.ID, Key: task.Key, Title: "Timer"}
	if len(got.Folders) != 1 || got.Folders[0] != want {
		t.Fatalf("got %+v, want %+v", got.Folders, want)
	}
}
