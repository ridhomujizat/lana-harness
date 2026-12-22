package web

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/knowledge"
	"github.com/ridhomujizat/lana-harness/internal/sharedmemory"
)

type testPublisher struct {
	*fakeKnowledgeBackend
	vault *knowledge.Vault
}

func (b *testPublisher) PublishSource(_ context.Context, agent, title string, data []byte) (core.KnowledgeIngestResult, error) {
	if agent != "assistant" {
		return core.KnowledgeIngestResult{}, fmt.Errorf("wrong agent")
	}
	path, dup, err := b.vault.SaveSource(title, "md", data)
	return core.KnowledgeIngestResult{Path: path, Duplicate: dup, Queued: !dup}, err
}

func TestMemoryPublication(t *testing.T) {
	v, err := knowledge.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b := &testPublisher{newFakeKnowledgeBackend(), v}
	b.status = core.KnowledgeStatus{Available: true, Agent: "assistant"}
	s, cookie, csrf := newLoggedInSessionServer(t, b)
	const base = "/v1/knowledge/memory/"
	c := sharedmemory.Client{Home: s.agentHome(), Workspace: t.TempDir(), Reader: "claude"}
	if err := sharedmemory.Bind(c.Home, c.Workspace, sharedmemory.Project{ID: "demo", Readers: []string{"claude"}, Writers: []string{"claude"}}); err != nil {
		t.Fatal(err)
	}
	body := "Use a clean worktree."
	if _, err := c.Write(sharedmemory.WriteInput{ID: "branch", Description: "Branch policy", Body: &body}); err != nil {
		t.Fatal(err)
	}
	if rr := serveAuth(s, sessionTestRequest("GET", base+"projects", "", nil, "")); rr.Code == 200 {
		t.Fatal("anonymous access")
	}
	get := func(path string) string {
		rr := serveAuth(s, sessionTestRequest("GET", base+path, "", cookie, ""))
		if rr.Code != 200 || rr.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("get %d %s", rr.Code, rr.Body)
		}
		return rr.Body.String()
	}
	if ps := get("projects"); strings.Contains(ps, c.Workspace) || !strings.Contains(ps, "demo") {
		t.Fatal(ps)
	}
	if notes := get("notes?project=demo&q=clean"); strings.Contains(notes, body) || !strings.Contains(notes, "branch") {
		t.Fatal(notes)
	}
	var n sharedmemory.OwnerNote
	if err := json.Unmarshal([]byte(get("note?project=demo&id=branch")), &n); err != nil || n.Body != body {
		t.Fatalf("%+v %v", n, err)
	}
	in := fmt.Sprintf(`{"project":"demo","id":"branch","revision":%q}`, n.Revision)
	post := func(token string, code int) string {
		rr := serveAuth(s, sessionTestRequest("POST", base+"publish", in, cookie, token))
		if rr.Code != code {
			t.Fatalf("got %d want %d %s", rr.Code, code, rr.Body)
		}
		return rr.Body.String()
	}
	post("", 403)
	if got := post(csrf, 200); !strings.Contains(got, `"queued":true`) {
		t.Fatal(got)
	}
	if got := post(csrf, 200); !strings.Contains(got, `"duplicate":true`) {
		t.Fatal(got)
	}
	if _, err := c.Write(sharedmemory.WriteInput{ID: n.ID, Revision: n.Revision, Description: "Edited policy"}); err != nil {
		t.Fatal(err)
	}
	post(csrf, 409)
}
