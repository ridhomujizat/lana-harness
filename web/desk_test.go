package web

import (
	"net/http"
	"path/filepath"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/projects"
)

func mustCreateStoreProject(t *testing.T, store *projects.Store, p projects.Project) projects.Project {
	t.Helper()
	if p.Icon == "" {
		p.Icon = "folder"
	}
	if p.Color == "" {
		p.Color = "gray"
	}
	if p.Instructions.Source == "" {
		p.Instructions.Source = "folder"
	}
	created, err := store.Create(p)
	if err != nil {
		t.Fatalf("store.Create(%q): %v", p.Name, err)
	}
	return created
}

func TestAgentDeskReturnsProjectsAndDesk(t *testing.T) {
	s, backend, cookie, _, home := newProjectTestServer(t)

	lead := mustCreateStoreProject(t, backend.store, projects.Project{
		Name:    "Lead One",
		Folder:  filepath.Join(home, "lead-one"),
		Lead:    "lana",
		Members: []string{"coder"},
	})
	member := mustCreateStoreProject(t, backend.store, projects.Project{
		Name:    "Member One",
		Folder:  filepath.Join(home, "member-one"),
		Lead:    "coder",
		Members: []string{"lana", "writer"},
	})
	unrelated := mustCreateStoreProject(t, backend.store, projects.Project{
		Name:    "Other",
		Folder:  filepath.Join(home, "other-project"),
		Lead:    "writer",
		Members: []string{"coder"},
	})
	_ = unrelated

	backend.mu.Lock()
	backend.desks["lana"] = Desk{
		Path: "/desk/lana",
		Items: []DeskItem{
			{Kind: "attachments", Files: 2, Bytes: 30},
			{Kind: "tmp", Files: 1, Bytes: 5},
		},
		Detected: []DeskFolder{
			{Name: "app", Path: "/desk/lana/app", Branch: "main", Chats: 3},
		},
	}
	backend.mu.Unlock()

	resp := serveProject(t, s, http.MethodGet, "/v1/agents/lana/desk", "", cookie, "")
	if resp.code != http.StatusOK {
		t.Fatalf("desk status = %d, body = %s", resp.code, resp.body)
	}
	var got agentDeskResponse
	resp.json(t, &got)
	if got.Path != "/desk/lana" {
		t.Fatalf("desk path = %q", got.Path)
	}
	if len(got.Items) != 2 || got.Items[0].Kind != "attachments" || got.Items[0].Files != 2 || got.Items[0].Bytes != 30 {
		t.Fatalf("desk items = %+v", got.Items)
	}
	if len(got.Detected) != 1 || got.Detected[0].Name != "app" || got.Detected[0].Path != "/desk/lana/app" || got.Detected[0].Branch != "main" || got.Detected[0].Chats != 3 {
		t.Fatalf("desk detected = %+v", got.Detected)
	}

	roles := map[string]string{}
	for _, row := range got.Projects {
		roles[row.ID] = row.Role
	}
	if len(got.Projects) != 2 {
		t.Fatalf("desk projects = %+v, want 2", got.Projects)
	}
	if roles[lead.ID] != "lead" || roles[member.ID] != "member" {
		t.Fatalf("desk project roles = %+v, want lead=%s member=%s", roles, lead.ID, member.ID)
	}
	if _, ok := roles[unrelated.ID]; ok {
		t.Fatalf("unrelated project %s listed in desk", unrelated.ID)
	}
}

func TestAgentDeskUnknownAgent(t *testing.T) {
	s, _, cookie, _, _ := newProjectTestServer(t)
	resp := serveProject(t, s, http.MethodGet, "/v1/agents/ghost/desk", "", cookie, "")
	assertProjectError(t, resp, http.StatusNotFound, "agent_not_found")
}

func TestAgentDeskUnavailableWithoutPort(t *testing.T) {
	s, cookie, _ := newLoggedInSessionServer(t, newFakeWebBackend())
	resp := serveProject(t, s, http.MethodGet, "/v1/agents/lana/desk", "", cookie, "")
	assertProjectError(t, resp, http.StatusServiceUnavailable, "projects_unavailable")
}
