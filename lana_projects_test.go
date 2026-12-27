package lana

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/agent"
	"github.com/ridhomujizat/lana-harness/config"
	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/orchestration"
	"github.com/ridhomujizat/lana-harness/internal/projects"
	"github.com/ridhomujizat/lana-harness/providers/mock"
)

func newProjectsTestRuntime(t *testing.T) (*Runtime, string) {
	t.Helper()
	home := t.TempDir()
	cfg := "[providers.local]\nkind = \"openai_compat\"\nbase_url = \"http://127.0.0.1:1\"\n\n[agents.assistant]\ntoolset = \"custom\"\nprovider = \"local\"\nmodel = \"m\"\n\n[agents.member]\ntoolset = \"custom\"\nprovider = \"local\"\nmodel = \"m\"\n\n[agents.outsider]\ntoolset = \"custom\"\nprovider = \"local\"\nmodel = \"m\"\n\n[[routes]]\nchannel = \"library\"\nagent = \"assistant\"\n"
	rt, err := New(context.Background(), Options{Home: home, Layers: []config.Layer{{Name: "test", TOML: []byte(cfg)}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	return rt, home
}

func makeTestProject(t *testing.T, rt *Runtime, fields projects.Project) projects.Project {
	t.Helper()
	if fields.Name == "" {
		fields.Name = "Alpha"
	}
	if fields.Lead == "" {
		fields.Lead = "assistant"
	}
	if fields.Folder == "" {
		folder := filepath.Join(t.TempDir(), "work")
		if err := os.MkdirAll(folder, 0o755); err != nil {
			t.Fatal(err)
		}
		fields.Folder = folder
	}
	if rt.Projects() == nil {
		t.Fatal("project store not opened by the runtime")
	}
	p, err := rt.Projects().Create(fields)
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	return p
}

func TestCreateProjectSession(t *testing.T) {
	rt, _ := newProjectsTestRuntime(t)
	ctx := context.Background()
	p := makeTestProject(t, rt, projects.Project{Members: []string{"member"}})

	info, err := rt.CreateProjectSession(ctx, "web", "owner", "assistant", p.ID)
	if err != nil {
		t.Fatalf("CreateProjectSession: %v", err)
	}
	if info.Workspace != p.Folder || info.Project != p.ID {
		t.Fatalf("session = %+v, want workspace %q project %q", info, p.Folder, p.ID)
	}
	if info.Channel != "web" || info.Address != "owner" || info.Agent != "assistant" {
		t.Fatalf("session = %+v", info)
	}
	if _, err := rt.CreateProjectSession(ctx, "web", "owner", "member", p.ID); err != nil {
		t.Fatalf("member session: %v", err)
	}
}

func TestProjectGroupSessionAndChildrenInheritProject(t *testing.T) {
	leadText, memberText, end := "Lead answer.", "Member answer.", "end_turn"
	cfg := `
[providers.mock]
kind = "openai_compat"
base_url = "mock://local"

[agents.lead]
toolset = "custom"
provider = "mock"
model = "m"

[agents.member]
toolset = "custom"
provider = "mock"
model = "m"

[teams.squad]
lead = "lead"
members = ["member"]

[[routes]]
channel = "library"
agent = "lead"
`
	rt, err := New(context.Background(), Options{
		Home:   t.TempDir(),
		Layers: []config.Layer{{Name: "test", TOML: []byte(cfg)}},
		Providers: map[string]core.Provider{"mock": mock.New(mock.Script{Responses: []mock.Response{
			{Events: []mock.Event{{Text: &leadText}, {Stop: &end}}},
			{Events: []mock.Event{{Text: &memberText}, {Stop: &end}}},
		}})},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	ctx := context.Background()

	folder := filepath.Join(t.TempDir(), "squad")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := rt.Projects().Create(projects.Project{
		Name:    "Squad Work",
		Lead:    "lead",
		Members: []string{"member"},
		Folder:  folder,
		Groups:  []string{"squad"},
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}

	info, err := rt.CreateProjectSession(ctx, "web", "owner", "squad", p.ID)
	if err != nil {
		t.Fatalf("CreateProjectSession: %v", err)
	}
	if info.Agent != "squad" || info.Workspace != p.Folder || info.Project != p.ID {
		t.Fatalf("team room session = %+v, want agent squad workspace %q project %q", info, p.Folder, p.ID)
	}

	if _, err := rt.Run(ctx, Request{Prompt: "hello squad", SessionID: info.ID}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	all, err := rt.ListAllSessions(ctx, core.SessionFilter{})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, session := range all {
		if session.ParentSessionID != info.ID {
			continue
		}
		if session.Workspace != p.Folder || session.Project != p.ID {
			t.Fatalf("child session = %+v, want workspace %q project %q", session, p.Folder, p.ID)
		}
		seen[session.Agent] = true
	}
	if len(seen) != 2 || !seen["lead"] || !seen["member"] {
		t.Fatalf("children agents = %v, want lead and member", seen)
	}
	if _, err := rt.Projects().Update(p.ID, func(p *projects.Project) error {
		p.Members = nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := rt.CheckProjectSend(info); !errors.Is(err, ErrNotInProject) {
		t.Fatalf("existing group after removing member: %v", err)
	}
	if _, err := rt.CreateProjectSession(ctx, "web", "owner", "squad", p.ID); !errors.Is(err, ErrNotInProject) {
		t.Fatalf("new group topic after removing member: %v", err)
	}
}

func TestProjectMemberRemovedAndRestored(t *testing.T) {
	rt, _ := newProjectsTestRuntime(t)
	ctx := context.Background()
	p := makeTestProject(t, rt, projects.Project{Members: []string{"member"}})
	info, err := rt.CreateProjectSession(ctx, "web", "owner", "member", p.ID)
	if err != nil {
		t.Fatal(err)
	}
	setMembers := func(members ...string) {
		t.Helper()
		if _, err := rt.Projects().Update(p.ID, func(p *projects.Project) error {
			p.Members = members
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	setMembers()
	if err := rt.Send(ctx, info.ID, "hello"); !errors.Is(err, ErrNotInProject) {
		t.Fatalf("send after removal: %v", err)
	}
	setMembers("member")
	if err := rt.CheckProjectSend(info); err != nil {
		t.Fatalf("restored membership: %v", err)
	}
}

func TestCreateProjectSessionErrors(t *testing.T) {
	ctx := context.Background()
	t.Run("unknown project", func(t *testing.T) {
		rt, _ := newProjectsTestRuntime(t)
		_, err := rt.CreateProjectSession(ctx, "web", "owner", "assistant", "missing")
		if !errors.Is(err, projects.ErrNotFound) {
			t.Fatalf("err = %v, want projects.ErrNotFound", err)
		}
	})
	t.Run("archived", func(t *testing.T) {
		rt, _ := newProjectsTestRuntime(t)
		p := makeTestProject(t, rt, projects.Project{})
		if _, err := rt.Projects().Update(p.ID, func(p *projects.Project) error {
			p.ArchivedAt = 1
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		_, err := rt.CreateProjectSession(ctx, "web", "owner", "assistant", p.ID)
		if !errors.Is(err, ErrProjectArchived) {
			t.Fatalf("err = %v, want ErrProjectArchived", err)
		}
	})
	t.Run("folder missing", func(t *testing.T) {
		rt, _ := newProjectsTestRuntime(t)
		p := makeTestProject(t, rt, projects.Project{})
		if err := os.RemoveAll(p.Folder); err != nil {
			t.Fatal(err)
		}
		_, err := rt.CreateProjectSession(ctx, "web", "owner", "assistant", p.ID)
		if !errors.Is(err, ErrFolderMissing) {
			t.Fatalf("err = %v, want ErrFolderMissing", err)
		}
	})
	t.Run("not in project", func(t *testing.T) {
		rt, _ := newProjectsTestRuntime(t)
		p := makeTestProject(t, rt, projects.Project{})
		_, err := rt.CreateProjectSession(ctx, "web", "owner", "outsider", p.ID)
		if !errors.Is(err, ErrNotInProject) {
			t.Fatalf("err = %v, want ErrNotInProject", err)
		}
	})
}

func TestAttachRoot(t *testing.T) {
	rt, _ := newProjectsTestRuntime(t)
	ctx := context.Background()

	plain := core.SessionInfo{Workspace: "/plain/workspace"}
	if got := rt.attachRoot(plain); got != plain.Workspace {
		t.Fatalf("plain attachRoot = %q, want %q", got, plain.Workspace)
	}

	p := makeTestProject(t, rt, projects.Project{})
	info, err := rt.CreateProjectSession(ctx, "web", "owner", "assistant", p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := rt.attachRoot(info), rt.Projects().Dir(p.ID); got != want {
		t.Fatalf("attachRoot = %q, want %q", got, want)
	}

	updated, err := rt.Projects().Update(p.ID, func(p *projects.Project) error {
		p.AttachmentsInFolder = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := rt.attachRoot(info), updated.Folder; got != want {
		t.Fatalf("attachRoot in folder = %q, want %q", got, want)
	}
}

// A new project chat hears about the project's other chats and its tasks.
func TestProjectPromptRecentWork(t *testing.T) {
	rt, _ := newProjectsTestRuntime(t)
	ctx := context.Background()
	p := makeTestProject(t, rt, projects.Project{Members: []string{"member"}})
	older, err := rt.CreateProjectSession(ctx, "web", "owner", "assistant", p.ID)
	if err != nil {
		t.Fatal(err)
	}
	titles, ok := rt.store.(core.SessionTitleStore)
	if !ok {
		t.Fatal("no title store")
	}
	if _, err := titles.SetSessionTitle(ctx, older.ID, "Daily\ndashboard", core.TitleSourceOwner, false); err != nil {
		t.Fatal(err)
	}
	info, err := rt.CreateProjectSession(ctx, "web", "owner", "assistant", p.ID)
	if err != nil {
		t.Fatal(err)
	}
	store, ok := rt.store.(orchestration.Store)
	if !ok {
		t.Fatal("no task store")
	}
	scope := orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: p.ID}
	for i, task := range []orchestration.Task{
		{ID: "t1", Key: "AL-1", Title: "Kept apart", State: orchestration.TaskDone, CandidateWorktree: "/work/al-1"},
		{ID: "t2", Key: "AL-2", Title: "Merged", State: orchestration.TaskDone, CandidateWorktree: "/work/al-2", IntegratedRef: "abc"},
		{ID: "t3", Key: "AL-3", Title: "No Git", State: orchestration.TaskDone, Workspace: "/work/al", CandidateWorktree: "/work/al"},
	} {
		task.Scope, task.Revision, task.UpdatedAt = scope, 1, time.Now().Add(time.Duration(i)*time.Second)
		if _, err := store.SaveTask(ctx, task, 0, nil, nil); err != nil {
			t.Fatal(err)
		}
	}

	got := rt.projectPrompt(ctx, info).Recent
	for _, want := range []string{
		`task AL-1 "Kept apart": done; the result is not in the project folder yet, it is in /work/al-1`,
		`task AL-2 "Merged": done; the result is in the project folder`,
		`task AL-3 "No Git": done; the result is in the project folder`,
		`chat "Daily dashboard" with assistant: session_search session_id ` + older.ID,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("recent work lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, info.ID) {
		t.Fatalf("recent work lists the chat itself:\n%s", got)
	}
	info.Channel = "orchestration"
	if got := rt.projectPrompt(ctx, info).Recent; got != "" {
		t.Fatalf("a task worker got recent work: %q", got)
	}
}

func TestProjectPrompt(t *testing.T) {
	rt, _ := newProjectsTestRuntime(t)
	ctx := context.Background()

	p := makeTestProject(t, rt, projects.Project{
		Members:      []string{"member"},
		Instructions: projects.Instructions{Source: "folder", Notes: "Remember the tests."},
	})
	info, err := rt.CreateProjectSession(ctx, "web", "owner", "assistant", p.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := rt.projectPrompt(ctx, info)
	if got.DisableContextFiles {
		t.Fatal("folder source disabled context files")
	}
	root := rt.Projects().Dir(p.ID)
	for _, want := range []string{
		"# Project: Alpha",
		`You are working in the project "Alpha" (folder ` + p.Folder + `).`,
		"Lead: assistant. Members: member.",
		"Files the owner sends in this project are saved under " + root + "/attachments/.",
		"## Notes from the owner\nRemember the tests.",
	} {
		if !strings.Contains(got.Section, want) {
			t.Fatalf("section lacks %q:\n%s", want, got.Section)
		}
	}
	if strings.Contains(got.Section, "## Instructions") {
		t.Fatalf("folder source rendered instructions:\n%s", got.Section)
	}
	if zero := rt.projectPrompt(ctx, core.SessionInfo{}); zero != (agent.ProjectPrompt{}) {
		t.Fatalf("session without a project got %+v", zero)
	}

	lanaProject := makeTestProject(t, rt, projects.Project{
		Name:         "Biscuits",
		Instructions: projects.Instructions{Source: "lana", Text: "Use Go.", Notes: "Keep it small."},
	})
	lanaInfo, err := rt.CreateProjectSession(ctx, "web", "owner", "assistant", lanaProject.ID)
	if err != nil {
		t.Fatal(err)
	}
	lanaPrompt := rt.projectPrompt(ctx, lanaInfo)
	if !lanaPrompt.DisableContextFiles {
		t.Fatal("lana source did not disable context files")
	}
	for _, want := range []string{
		"# Project: Biscuits",
		"Lead: assistant. Members: none.",
		"## Instructions\nUse Go.",
		"## Notes from the owner\nKeep it small.",
	} {
		if !strings.Contains(lanaPrompt.Section, want) {
			t.Fatalf("lana section lacks %q:\n%s", want, lanaPrompt.Section)
		}
	}
}

func TestProjectSendGuard(t *testing.T) {
	rt, _ := newProjectsTestRuntime(t)
	ctx := context.Background()
	p := makeTestProject(t, rt, projects.Project{})
	info, err := rt.CreateProjectSession(ctx, "web", "owner", "assistant", p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rt.Projects().Update(p.ID, func(p *projects.Project) error {
		p.ArchivedAt = 1
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := rt.Send(ctx, info.ID, "hi"); !errors.Is(err, ErrProjectArchived) {
		t.Fatalf("Send archived = %v, want ErrProjectArchived", err)
	}
	if err := rt.SendReply(ctx, info.ID, "hi", 0); !errors.Is(err, ErrProjectArchived) {
		t.Fatalf("SendReply archived = %v, want ErrProjectArchived", err)
	}

	if _, err := rt.Projects().Update(p.ID, func(p *projects.Project) error {
		p.ArchivedAt = 0
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(p.Folder); err != nil {
		t.Fatal(err)
	}
	if err := rt.Send(ctx, info.ID, "hi"); !errors.Is(err, ErrFolderMissing) {
		t.Fatalf("Send missing folder = %v, want ErrFolderMissing", err)
	}
}
