package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/orchestration"
	"github.com/ridhomujizat/lana-harness/internal/projects"
)

func TestReviewCPeerReceipt(t *testing.T) {
	s, _, _, _, home := newProjectTestServer(t)
	store := orchestration.NewMemStore()
	svc := orchestration.NewService(orchestration.ServiceOptions{Store: store, EvidenceHome: home})
	defer svc.Close()
	s.SetOrchestration(svc)
	mux := http.NewServeMux()
	s.registerPeerOrchestrationRoutes(mux)
	for _, tc := range []struct{ peer, method, suffix, body string }{
		{"B", "GET", "", ""},
		{"B", "POST", "/cancel", `{"authority_device":"A","generation":1}`},
		{"A", "POST", "/cancel", ""},
		{"A", "POST", "/cancel", `{"generation":2}`},
		{"A", "POST", "/cancel", `{"attempt_id":"other","generation":1}`},
	} {
		if err := store.SaveRemoteReceipt(t.Context(), orchestration.RemoteAttemptReceipt{AttemptID: "att", Generation: 1, AuthorityDevice: "A", State: "running"}); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(tc.method, "/v1/peer/orchestration/attempts/att"+tc.suffix, strings.NewReader(tc.body))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), peerContextKey, peerIdentity{ID: tc.peer})))
		if w.Code < 400 || w.Code >= 500 {
			t.Errorf("accepted %+v", tc)
		}
	}
}

func TestReviewCPeerPermissions(t *testing.T) {
	if isPeerAllowedRoute("PATCH", "workbench/spaces/s/orchestration/settings") {
		t.Error("peer may change task settings")
	}
	if !isPeerAllowedRoute("GET", "workbench/spaces/s/orchestration/settings") || !isPeerAllowedRoute("POST", "workbench/spaces/s/tasks") || !isPeerAllowedRoute("POST", "workbench/spaces/s/tasks/t/decisions") {
		t.Error("peer may not read settings, create a task or answer a plan approval")
	}
	var a orchestration.TaskActionRequest
	var p orchestration.SettingsPatch
	for _, dst := range []any{&a, &p} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(`{"caller_permissions":["git.commit"]}`))
		decodeFlexibleJSON(httptest.NewRecorder(), r, 1024, dst)
	}
	if len(a.CallerPermissions)+len(p.CallerPermissions) != 0 {
		t.Error("accepted HTTP permissions")
	}
}

func TestReviewCPeerFolders(t *testing.T) {
	s, backend, _, _, home := newProjectTestServer(t)
	svc := orchestration.NewService(orchestration.ServiceOptions{EvidenceHome: home})
	defer svc.Close()
	s.SetOrchestration(svc)
	s.SetDevicesConfig(core.DevicesConfig{AllowInbound: true})
	project, space := t.TempDir(), t.TempDir()
	if _, err := backend.store.Create(projects.Project{Name: "project", Folder: project, Lead: "lana"}); err != nil {
		t.Fatal(err)
	}
	layout, err := json.Marshal(wbLayoutDoc{Spaces: []wbLayoutSpace{{ID: "local", Dir: space}}})
	if err != nil {
		t.Fatal(err)
	}
	s.SetWorkbench(&fakeWorkbenchForOrch{layout: layout})
	for _, tc := range []struct{ dir, code string }{
		{t.TempDir(), "workspace_unmapped"},
		{project, "executor_unavailable"},
		{space, "executor_unavailable"},
	} {
		// An unavailable executor stops the request just after workspace validation.
		body := orchestration.RemoteDispatchRequest{AttemptID: "att", DispatchKey: "key", Generation: 1, Executor: "missing", WorkspacePath: tc.dir, Scope: orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: "remote"}}
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", "/v1/peer/orchestration/dispatch", strings.NewReader(string(raw)))
		w := httptest.NewRecorder()
		s.handlePeerOrchDispatch(w, r.WithContext(context.WithValue(r.Context(), peerContextKey, peerIdentity{ID: "A"})))
		if !strings.Contains(w.Body.String(), tc.code) {
			t.Errorf("folder %s: %s", tc.dir, w.Body.String())
		}
	}
}
