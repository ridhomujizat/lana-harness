package web

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/orchestration"
)

func TestEvidenceContent(t *testing.T) {
	server, _, cookie, csrf, home := newProjectTestServer(t)
	store := orchestration.NewMemStore()
	svc := orchestration.NewService(orchestration.ServiceOptions{EvidenceHome: home, Store: store, DisableAutoExec: true})
	defer svc.Close()
	server.SetOrchestration(svc)
	for _, tc := range []struct {
		base  string
		scope orchestration.Scope
	}{
		{"/v1/workbench/spaces/demo", orchestration.Scope{Kind: orchestration.ScopeWorkbench, SpaceID: "demo"}},
		{"/v1/projects/demo", orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: "demo"}},
	} {
		dir := filepath.Join(home, "orchestration", "evidence", "t")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		task := orchestration.Task{Scope: tc.scope, ID: "t", Revision: 1, State: orchestration.TaskDone}
		for _, media := range []string{"video/mp4", "image/png", "application/pdf", "text/plain", "text/html", "image/svg+xml", "application/octet-stream", "application/xml"} {
			id := strings.ReplaceAll(media, "/", "-")
			if err := os.WriteFile(filepath.Join(dir, id), []byte("0123456789"), 0600); err != nil {
				t.Fatal(err)
			}
			task.Evidence = append(task.Evidence, orchestration.Evidence{ID: id, Title: "capture", MediaType: media, Size: 10})
		}
		if _, err := store.SaveTask(t.Context(), task, 0, nil, nil); err != nil {
			t.Fatal(err)
		}
		for i, e := range task.Evidence {
			path := tc.base + "/tasks/t/evidence/" + e.ID
			if !isPeerAllowedRoute(http.MethodGet, strings.TrimPrefix(path, "/v1/")) {
				t.Fatal(path)
			}
			req := httptest.NewRequest("GET", "http://"+server.Addr()+path, nil)
			req.AddCookie(cookie)
			req.Header.Set("Range", "bytes=2-4")
			rec := httptest.NewRecorder()
			server.Handler().ServeHTTP(rec, req)
			if rec.Code != 206 || rec.Body.String() != "234" || rec.Header().Get("Content-Range") != "bytes 2-4/10" || rec.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(rec.Header().Get("Cache-Control"), "private") {
				t.Fatalf("%d %s %+v", rec.Code, rec.Body.String(), rec.Header())
			}
			if strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment") != (i >= 4) {
				t.Fatal(e.MediaType, rec.Header())
			}
			download := doAuthOrchRequest(t, server, cookie, csrf, "GET", path+"?download=1", nil)
			if !strings.HasPrefix(download.Header().Get("Content-Disposition"), "attachment") {
				t.Fatal(download.Header())
			}
			if wrong := doAuthOrchRequest(t, server, cookie, csrf, "GET", strings.Replace(path, "demo", "another", 1), nil); wrong.Code != 404 {
				t.Fatal(wrong.Code)
			}
		}
	}
}

func TestArtifactContent(t *testing.T) {
	server, _, cookie, csrf, home := newProjectTestServer(t)
	store := orchestration.NewMemStore()
	svc := orchestration.NewService(orchestration.ServiceOptions{EvidenceHome: home, Store: store, DisableAutoExec: true})
	defer svc.Close()
	server.SetOrchestration(svc)
	dir := filepath.Join(home, "orchestration", "artifacts", "t")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	task := orchestration.Task{Scope: orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: "demo"}, ID: "t", Revision: 1, State: orchestration.TaskDone}
	for name, text := range map[string]string{"notes.txt": "0123456789", "page.html": "<html><script>alert(1)</script></html>", "lost.txt": ""} {
		sum := fmt.Sprintf("%x", sha256.Sum256([]byte(name+text)))
		if text != "" {
			if err := os.WriteFile(filepath.Join(dir, sum), []byte(text), 0600); err != nil {
				t.Fatal(err)
			}
		}
		task.Artifacts = append(task.Artifacts, orchestration.Artifact{ID: name, Name: name, Path: "out/" + name, Digest: "sha256:" + sum, Version: 1, Validation: orchestration.ArtifactVerified})
	}
	if _, err := store.SaveTask(t.Context(), task, 0, nil, nil); err != nil {
		t.Fatal(err)
	}
	const base = "/v1/projects/demo/tasks/t/artifacts/"
	req := httptest.NewRequest("GET", "http://"+server.Addr()+base+"notes.txt", nil)
	req.AddCookie(cookie)
	req.Header.Set("Range", "bytes=2-4")
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	if rec.Code != 206 || rec.Body.String() != "234" || rec.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "inline") {
		t.Fatalf("%d %s %+v", rec.Code, rec.Body, rec.Header())
	}
	// A page of an agent never runs in the origin of the dashboard.
	for _, path := range []string{"page.html", "notes.txt?download=1"} {
		if rec := doAuthOrchRequest(t, server, cookie, csrf, "GET", base+path, nil); rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment") {
			t.Fatalf("%s: %d %+v", path, rec.Code, rec.Header())
		}
	}
	for _, path := range []string{base + "lost.txt", base + "other", "/v1/projects/another/tasks/t/artifacts/notes.txt", "/v1/workbench/spaces/demo/tasks/t/artifacts/notes.txt"} {
		if rec := doAuthOrchRequest(t, server, cookie, csrf, "GET", path, nil); rec.Code != 404 {
			t.Fatalf("%s: %d", path, rec.Code)
		}
	}
	rec = httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "http://"+server.Addr()+base+"notes.txt", nil))
	if rec.Code != 401 {
		t.Fatalf("without a sign-in: %d", rec.Code)
	}
}

// The dashboard offers a preview for exactly these types, see canPreview in
// web/ui/src/views/task-plan-model.ts.
func TestAgentFilePreview(t *testing.T) {
	for media, inline := range map[string]bool{
		"application/pdf": true, "image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true, "text/plain; charset=utf-8": true,
		"video/mp4": true, "video/webm": true, "video/quicktime": true, "audio/mpeg": true, "audio/mp4": true, "audio/wav": true,
		"text/html; charset=utf-8": false, "image/svg+xml": false, "application/xml": false, "application/zip": false, "application/octet-stream": false, "": false,
	} {
		rec := httptest.NewRecorder()
		serveAgentFile(rec, httptest.NewRequest("GET", "/", nil), strings.NewReader("x"), "id", "name", media, time.Time{})
		if got := strings.HasPrefix(rec.Header().Get("Content-Disposition"), "inline"); got != inline || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%q opens in the browser: %v", media, got)
		}
		if got := rec.Header().Get("Content-Security-Policy"); (got == pdfPolicy) != (media == "application/pdf") {
			t.Errorf("%q policy = %q", media, got)
		}
	}
}

func TestEvidencePeerTransferAndScopeCleanup(t *testing.T) {
	server, _, _, _, home := newProjectTestServer(t)
	store := orchestration.NewMemStore()
	svc := orchestration.NewService(orchestration.ServiceOptions{EvidenceHome: home, Store: store, DisableAutoExec: true})
	defer svc.Close()
	server.SetOrchestration(svc)

	// Peer evidence GET (with range), wrong peer 404, and DELETE cleanup.
	attDir := filepath.Join(home, "orchestration", "attempts", "att_peer", "orchestration", "evidence", "task_p")
	if err := os.MkdirAll(attDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(attDir, "evd_1"), []byte("abcdefghij"), 0600); err != nil {
		t.Fatal(err)
	}
	rec := orchestration.RemoteAttemptReceipt{
		AttemptID:       "att_peer",
		TaskID:          "task_p",
		AuthorityDevice: "peer-auth",
		State:           "completed",
		Evidence:        []orchestration.Evidence{{ID: "evd_1", Title: "clip.mp4", Kind: "video", MediaType: "video/mp4", Size: 10}},
	}
	if err := store.SaveRemoteReceipt(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
	peerMux := http.NewServeMux()
	server.registerPeerOrchestrationRoutes(peerMux)

	req := httptest.NewRequest(http.MethodGet, "/v1/peer/orchestration/attempts/att_peer/evidence/evd_1", nil)
	req = req.WithContext(context.WithValue(req.Context(), peerContextKey, peerIdentity{ID: "peer-wrong"}))
	w := httptest.NewRecorder()
	peerMux.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("wrong peer status=%d", w.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/v1/peer/orchestration/attempts/att_peer/evidence/evd_1", nil)
	req = req.WithContext(context.WithValue(req.Context(), peerContextKey, peerIdentity{ID: "peer-auth"}))
	req.Header.Set("Range", "bytes=1-3")
	w = httptest.NewRecorder()
	peerMux.ServeHTTP(w, req)
	if w.Code != http.StatusPartialContent || w.Body.String() != "bcd" {
		t.Fatalf("peer range status=%d body=%q", w.Code, w.Body.String())
	}

	req = httptest.NewRequest(http.MethodDelete, "/v1/peer/orchestration/attempts/att_peer/evidence", nil)
	req = req.WithContext(context.WithValue(req.Context(), peerContextKey, peerIdentity{ID: "peer-auth"}))
	w = httptest.NewRecorder()
	peerMux.ServeHTTP(w, req)
	if w.Code != http.StatusNoContent {
		t.Fatalf("peer delete status=%d", w.Code)
	}
	if _, err := os.Stat(filepath.Join(home, "orchestration", "attempts", "att_peer")); !os.IsNotExist(err) {
		t.Fatalf("expected peer attempt dir removed, err=%v", err)
	}

	// Scope cleanup on project deletion and removed Workbench space.
	for _, tc := range []struct {
		scope  orchestration.Scope
		taskID string
		evID   string
	}{
		{orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: "proj_del"}, "t_proj", "evd_proj"},
		{orchestration.Scope{Kind: orchestration.ScopeWorkbench, SpaceID: "sp_del"}, "t_del", "evd_del"},
		{orchestration.Scope{Kind: orchestration.ScopeWorkbench, SpaceID: "sp_keep"}, "t_keep", "evd_keep"},
	} {
		dir := filepath.Join(home, "orchestration", "evidence", tc.taskID)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, tc.evID), []byte("data"), 0600); err != nil {
			t.Fatal(err)
		}
		task := orchestration.Task{
			Scope: tc.scope, ID: tc.taskID, Revision: 1, State: orchestration.TaskDone,
			Evidence: []orchestration.Evidence{{ID: tc.evID, Kind: "file", Size: 4}},
		}
		if _, err := store.SaveTask(t.Context(), task, 0, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	server.cleanupProjectEvidence(t.Context(), "proj_del")
	if _, err := os.Stat(filepath.Join(home, "orchestration", "evidence", "t_proj", "evd_proj")); !os.IsNotExist(err) {
		t.Fatalf("expected project evidence deleted, err=%v", err)
	}
	server.cleanupRemovedSpaceEvidence(t.Context(),
		[]byte(`{"spaces":[{"id":"sp_del"},{"id":"sp_keep"}]}`),
		[]byte(`{"spaces":[{"id":"sp_keep"}]}`),
	)
	if _, err := os.Stat(filepath.Join(home, "orchestration", "evidence", "t_del", "evd_del")); !os.IsNotExist(err) {
		t.Fatalf("expected removed space evidence deleted, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "orchestration", "evidence", "t_keep", "evd_keep")); err != nil {
		t.Fatalf("expected kept space evidence preserved, err=%v", err)
	}
}
