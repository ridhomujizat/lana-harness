package lana

import (
	"context"
	"errors"
	"testing"

	"github.com/ridhomujizat/lana-harness/config"
	"github.com/ridhomujizat/lana-harness/internal/orchestration"
	"github.com/ridhomujizat/lana-harness/internal/projects"
	"github.com/ridhomujizat/lana-harness/internal/sharedmemory"
)

// The knowledge of a project is in its shared memory. Another project cannot
// read it, and a deleted note stays known as deleted.
func TestKnowledgeStaysInItsProject(t *testing.T) {
	home := t.TempDir()
	rt, err := New(t.Context(), Options{Home: home, Layers: []config.Layer{{Name: "test", TOML: []byte("[providers.local]\nkind = \"openai_compat\"\nbase_url = \"http://127.0.0.1:1\"\n\n[agents.assistant]\nprovider = \"local\"\nmodel = \"m\"\n")}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	ids, folder1 := map[string]string{}, ""
	for _, name := range []string{"one", "two", "unbound"} {
		folder := t.TempDir()
		p, err := rt.projects.Create(projects.Project{Name: name, Folder: folder})
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = p.ID
		if name == "one" {
			folder1 = folder
		}
		if name != "unbound" {
			if err := sharedmemory.Bind(home, folder, sharedmemory.Project{ID: name, Readers: []string{"claude"}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	k, ctx := &runtimeKnowledgeSink{rt: rt}, context.Background()
	if err := k.SaveKnowledge(ctx, ids["one"], orchestration.KnowledgeNote{ID: "project-colour", Description: "The main colour", Body: "Blue."}); err != nil {
		t.Fatal(err)
	}
	n, err := k.KnowledgeNote(ctx, ids["one"], "project-colour")
	if err != nil || !n.Active || n.Revision == "" {
		t.Fatalf("%v %+v", err, n)
	}
	n.Body = "Green."
	if err := k.SaveKnowledge(ctx, ids["one"], n); err != nil {
		t.Fatal(err)
	}
	if err := k.SaveKnowledge(ctx, ids["one"], n); err == nil {
		t.Fatal("an old revision overwrote the note")
	}
	list, err := k.KnowledgeNotes(ctx, ids["one"])
	if err != nil || len(list) != 1 || list[0].ID != "project-colour" {
		t.Fatalf("%v %+v", err, list)
	}
	for _, other := range []string{"two", "unbound"} {
		if list, err := k.KnowledgeNotes(ctx, ids[other]); err != nil || len(list) != 0 {
			t.Errorf("%s: %v %+v", other, err, list)
		}
		if _, err := k.KnowledgeNote(ctx, ids[other], "project-colour"); err == nil {
			t.Errorf("%s reads the note of one", other)
		}
	}
	n, _ = k.KnowledgeNote(ctx, ids["one"], "project-colour")
	if _, err := (sharedmemory.Client{Home: home, Workspace: folder1, Reader: sharedmemory.Owner}).Write(sharedmemory.WriteInput{ID: n.ID, Revision: n.Revision, Archive: true}); err != nil {
		t.Fatal(err)
	}
	if n, err := k.KnowledgeNote(ctx, ids["one"], "project-colour"); err != nil || n.Active {
		t.Fatalf("deleted note: %v %+v", err, n)
	}
	if _, err := k.KnowledgeNote(ctx, ids["one"], "project-none"); !errors.Is(err, orchestration.ErrNotFound) {
		t.Fatalf("unknown note: %v", err)
	}
}
