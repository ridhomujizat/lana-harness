package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	lana "github.com/ridhomujizat/lana-harness"
	"github.com/ridhomujizat/lana-harness/config"
	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/projects"
	"github.com/ridhomujizat/lana-harness/providers/mock"
	"github.com/ridhomujizat/lana-harness/store"
	"github.com/ridhomujizat/lana-harness/web"
)

func TestWebBackendProjects(t *testing.T) {
	ctx := context.Background()
	rt, home := webRuntime(t, mock.Script{})
	leases := newLeaseSet(rt)
	t.Cleanup(leases.releaseAll)
	backend := newWebBackend(rt, home, leases, ctx)

	if !backend.AgentExists("assistant") || backend.AgentExists("nope") {
		t.Fatalf("AgentExists assistant=%v nope=%v", backend.AgentExists("assistant"), backend.AgentExists("nope"))
	}
	if got := backend.DefaultAgent(); got != "assistant" {
		t.Fatalf("DefaultAgent = %q, want the first configured agent", got)
	}

	folder := filepath.Join(t.TempDir(), "alpha")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := rt.Projects().Create(projects.Project{Name: "Alpha", Folder: folder, Lead: "assistant"})
	if err != nil {
		t.Fatal(err)
	}
	info, err := backend.CreateProjectSession(ctx, "assistant", p.ID)
	if err != nil {
		t.Fatalf("CreateProjectSession: %v", err)
	}
	if info.Workspace != p.Folder || info.Project != p.ID || info.Channel != "web" || info.Address != "owner" {
		t.Fatalf("session = %+v", info)
	}

	sessions, err := backend.ProjectSessions(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || sessions[0].ID != info.ID {
		t.Fatalf("ProjectSessions = %+v", sessions)
	}

	// The default attach root keeps attachments under <home>/projects/<id>.
	saved, err := backend.SaveAttachment(ctx, info.ID, "note.txt", strings.NewReader("hello"))
	if err != nil {
		t.Fatal(err)
	}
	abs, err := backend.AttachmentPath(ctx, info.ID, saved.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(abs, canonicalPath(rt.Projects().Dir(p.ID))+string(filepath.Separator)) {
		t.Fatalf("attachment path = %q, want under %q", abs, canonicalPath(rt.Projects().Dir(p.ID)))
	}

	// attachments_in_folder moves the attach root into the project folder.
	if _, err := rt.Projects().Update(p.ID, func(p *projects.Project) error {
		p.AttachmentsInFolder = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	saved, err = backend.SaveAttachment(ctx, info.ID, "note2.txt", strings.NewReader("hello2"))
	if err != nil {
		t.Fatal(err)
	}
	abs, err = backend.AttachmentPath(ctx, info.ID, saved.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(abs, canonicalPath(p.Folder)+string(filepath.Separator)) {
		t.Fatalf("attachment path = %q, want under %q", abs, p.Folder)
	}

	// FolderSessions finds no-project top-level sessions in the folder.
	if err := backend.SetSessionProject(ctx, info.ID, ""); err != nil {
		t.Fatal(err)
	}
	found, err := backend.FolderSessions(ctx, folder)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0].ID != info.ID {
		t.Fatalf("FolderSessions = %+v", found)
	}
	if err := backend.SetSessionProject(ctx, info.ID, p.ID); err != nil {
		t.Fatal(err)
	}
	after, err := rt.SessionInfo(ctx, info.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Project != p.ID {
		t.Fatalf("project after SetSessionProject = %q, want %q", after.Project, p.ID)
	}
	if err := backend.SetSessionProject(ctx, "no-such-session", p.ID); !errors.Is(err, web.ErrSessionNotFound) {
		t.Fatalf("SetSessionProject unknown session = %v, want web.ErrSessionNotFound", err)
	}

	// Archived project: create and send are refused with the web sentinel.
	if _, err := rt.Projects().Update(p.ID, func(p *projects.Project) error {
		p.ArchivedAt = 1
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.CreateProjectSession(ctx, "assistant", p.ID); !errors.Is(err, web.ErrProjectArchived) || !errors.Is(err, lana.ErrProjectArchived) {
		t.Fatalf("archived create = %v, want web.ErrProjectArchived", err)
	}
	if _, err := backend.Send(ctx, info.ID, "hi", nil, 0); !errors.Is(err, web.ErrProjectArchived) {
		t.Fatalf("archived send = %v, want web.ErrProjectArchived", err)
	}
	if _, err := backend.SaveAttachment(ctx, info.ID, "blocked.txt", strings.NewReader("test")); !errors.Is(err, web.ErrProjectArchived) {
		t.Fatalf("archived upload = %v, want web.ErrProjectArchived", err)
	}
	if _, err := backend.AttachmentPath(ctx, info.ID, saved.Path); err != nil {
		t.Fatalf("reading previous attachment while archived: %v", err)
	}

	// Missing folder: create and send are refused with folder_missing.
	if _, err := rt.Projects().Update(p.ID, func(p *projects.Project) error {
		p.ArchivedAt = 0
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(p.Folder); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.CreateProjectSession(ctx, "assistant", p.ID); !errors.Is(err, web.ErrFolderMissing) || !errors.Is(err, lana.ErrFolderMissing) {
		t.Fatalf("missing folder create = %v, want web.ErrFolderMissing", err)
	}
	if _, err := backend.Send(ctx, info.ID, "hi", nil, 0); !errors.Is(err, web.ErrFolderMissing) {
		t.Fatalf("missing folder send = %v, want web.ErrFolderMissing", err)
	}
	if _, err := backend.SaveAttachment(ctx, info.ID, "blocked.txt", strings.NewReader("test")); !errors.Is(err, web.ErrFolderMissing) {
		t.Fatalf("missing folder upload = %v, want web.ErrFolderMissing", err)
	}
	if _, err := os.Stat(p.Folder); !os.IsNotExist(err) {
		t.Fatalf("upload recreated missing folder: %v", err)
	}

	// Unknown project maps to core.ErrNotFound.
	if _, err := backend.CreateProjectSession(ctx, "assistant", "missing"); !errors.Is(err, core.ErrNotFound) || !errors.Is(err, projects.ErrNotFound) {
		t.Fatalf("unknown project = %v, want core.ErrNotFound wrapping projects.ErrNotFound", err)
	}

	// Agent outside the project is refused with not_in_project.
	otherFolder := t.TempDir()
	other, err := rt.Projects().Create(projects.Project{Name: "Other", Folder: otherFolder, Lead: "someone-else"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := backend.CreateProjectSession(ctx, "assistant", other.ID); !errors.Is(err, web.ErrNotInProject) || !errors.Is(err, lana.ErrNotInProject) {
		t.Fatalf("not in project = %v, want web.ErrNotInProject", err)
	}
}

func TestWebBackendDefaultAgentOrder(t *testing.T) {
	provider := `[providers.mock]
kind = "openai_compat"
base_url = "mock://local"

`
	agent := func(name string) string {
		return "[agents." + name + "]\nprovider = \"mock\"\nmodel = \"m\"\n\n"
	}
	cases := []struct {
		name  string
		layer string
		want  string
	}{
		{
			name: "cli route wins",
			layer: provider + agent("assistant") + agent("default") + agent("lana") + `[[routes]]
channel = "cli"
agent = "assistant"
`,
			want: "assistant",
		},
		{
			name:  "web default agent",
			layer: provider + agent("assistant") + agent("default") + agent("lana"),
			want:  "default",
		},
		{
			name:  "lana fallback",
			layer: provider + agent("assistant") + agent("lana"),
			want:  "lana",
		},
		{
			name:  "first configured by name",
			layer: provider + agent("zeta") + agent("alpha") + agent("mid"),
			want:  "alpha",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			rt, err := lana.New(context.Background(), lana.Options{
				Home:      home,
				Layers:    []config.Layer{{Name: "test", TOML: []byte(tc.layer)}},
				Providers: map[string]core.Provider{"mock": mock.New(mock.Script{})},
			})
			if err != nil {
				t.Fatalf("lana.New: %v", err)
			}
			t.Cleanup(func() { _ = rt.Close() })
			backend := newWebBackend(rt, home, nil, context.Background())
			if got := backend.DefaultAgent(); got != tc.want {
				t.Fatalf("DefaultAgent = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestWebBackendAgentDesk(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(home, "lana.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	rt, err := lana.New(ctx, lana.Options{
		Home:      home,
		Store:     st,
		Layers:    []config.Layer{{Name: "test", TOML: []byte(webTestLayer)}},
		Providers: map[string]core.Provider{"mock": mock.New(mock.Script{})},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	backend := newWebBackend(rt, home, nil, ctx)

	desk := filepath.Join(home, "workspaces", "assistant")
	writeFile := func(rel, content string) {
		t.Helper()
		path := filepath.Join(desk, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("attachments/2026-01-01/a.txt", "abc")
	writeFile("attachments/b.txt", "hi")
	writeFile("tmp/x.bin", "abcd")

	repo := filepath.Join(desk, "myrepo")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(desk, "plain"), 0o755); err != nil {
		t.Fatal(err)
	}

	parent, err := st.Create(ctx, core.NewSession{Agent: "assistant", Channel: "web", Address: "owner", Workspace: repo})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Create(ctx, core.NewSession{Agent: "assistant", Channel: "web", Address: "owner", Workspace: repo, ParentSessionID: parent.ID}); err != nil {
		t.Fatal(err)
	}

	writeFile("myrepo/src/main.go", "package main")
	for _, extra := range []core.NewSession{
		{Agent: "assistant", Workspace: filepath.Join(repo, "src")},
		{Agent: "assistant", Workspace: repo, Project: "already-linked"},
	} {
		extra.Channel, extra.Address = "web", "owner"
		if _, err := st.Create(ctx, extra); err != nil {
			t.Fatal(err)
		}
	}
	result, err := backend.AgentDesk(ctx, "assistant")
	if err != nil {
		t.Fatalf("AgentDesk: %v", err)
	}
	if result.Path != canonicalPath(desk) {
		t.Fatalf("desk path = %q, want %q", result.Path, canonicalPath(desk))
	}
	wantItems := []web.DeskItem{
		{Kind: "attachments", Files: 2, Bytes: 5},
		{Kind: "tmp", Files: 1, Bytes: 4},
	}
	if len(result.Items) != len(wantItems) {
		t.Fatalf("items = %+v, want %+v", result.Items, wantItems)
	}
	for i, want := range wantItems {
		if result.Items[i] != want {
			t.Fatalf("item[%d] = %+v, want %+v", i, result.Items[i], want)
		}
	}
	if len(result.Detected) != 1 {
		t.Fatalf("detected = %+v, want one git folder", result.Detected)
	}
	detected := result.Detected[0]
	if detected.Name != "myrepo" || detected.Path != canonicalPath(repo) || detected.Branch != "main" || detected.Chats != 2 {
		t.Fatalf("detected = %+v", detected)
	}

	if _, err := rt.Projects().Create(projects.Project{Name: "My Repo", Folder: repo, Lead: "assistant"}); err != nil {
		t.Fatal(err)
	}
	result, err = backend.AgentDesk(ctx, "assistant")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Detected) != 0 {
		t.Fatalf("detected after linking = %+v, want none", result.Detected)
	}
	if _, err := backend.AgentDesk(ctx, "nope"); !errors.Is(err, web.ErrUnknownAgent) {
		t.Fatalf("unknown agent desk = %v, want web.ErrUnknownAgent", err)
	}
}

func TestWebBackendProjectSessionsExcludeHiddenChannels(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(home, "lana.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	rt, err := lana.New(ctx, lana.Options{
		Home:      home,
		Store:     st,
		Layers:    []config.Layer{{Name: "test", TOML: []byte(webTestLayer)}},
		Providers: map[string]core.Provider{"mock": mock.New(mock.Script{})},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	leases := newLeaseSet(rt)
	t.Cleanup(leases.releaseAll)
	backend := newWebBackend(rt, home, leases, ctx)

	folder := filepath.Join(t.TempDir(), "proj-hidden")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := rt.Projects().Create(projects.Project{Name: "Hidden", Folder: folder, Lead: "assistant"})
	if err != nil {
		t.Fatal(err)
	}
	webSess, err := backend.CreateProjectSession(ctx, "assistant", p.ID)
	if err != nil {
		t.Fatal(err)
	}
	orchSess, err := st.Create(ctx, core.NewSession{Agent: "assistant", Channel: "orchestration", Address: "project:" + p.ID + "/t1/w", Workspace: folder, Project: p.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Create(ctx, core.NewSession{Agent: "assistant", Channel: "workflow", Address: "wf1", Workspace: folder, Project: p.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Create(ctx, core.NewSession{Agent: "assistant", Channel: "orchestration", Address: "workbench:s1/t1/w", Workspace: folder}); err != nil {
		t.Fatal(err)
	}

	got, err := backend.ProjectSessions(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != webSess.ID {
		t.Fatalf("ProjectSessions = %+v, want only web session %s", got, webSess.ID)
	}
	folderGot, err := backend.FolderSessions(ctx, folder)
	if err != nil {
		t.Fatal(err)
	}
	if len(folderGot) != 0 {
		t.Fatalf("FolderSessions = %+v, want empty (orchestration excluded)", folderGot)
	}
	// Direct lookup by ID still works.
	opened, err := backend.Session(ctx, orchSess.ID)
	if err != nil || opened.ID != orchSess.ID {
		t.Fatalf("Session(%s) = %+v, err = %v", orchSess.ID, opened, err)
	}
}
