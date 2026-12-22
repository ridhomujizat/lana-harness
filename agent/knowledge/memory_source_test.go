package knowledge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/sharedmemory"
)

func TestMemorySourceCompilesWithProvenance(t *testing.T) {
	env := newTestEnv(t, &fakeProvider{text: `[
		{"op":"create","title":"Branch policy","type":"topic","description":"Demo repository","body":"Start from development. See [[Demo]]."},
		{"op":"create","title":"Demo","type":"project","description":"Demo project","body":"See [[Branch policy]]."}
	]`})
	env.svc.start()
	client := sharedmemory.Client{Home: env.home, Workspace: t.TempDir(), Reader: "codex"}
	if err := sharedmemory.Bind(env.home, client.Workspace, sharedmemory.Project{ID: "demo", Readers: []string{"codex"}, Writers: []string{"codex"}}); err != nil {
		t.Fatal(err)
	}
	body := "Start from development. See [[Demo]]."
	if _, err := client.Write(sharedmemory.WriteInput{ID: "branch", Description: "Branch policy", Body: &body}); err != nil {
		t.Fatal(err)
	}
	n, err := sharedmemory.ReadOwnerNote(env.home, "demo", "branch")
	if err != nil {
		t.Fatal(err)
	}
	title, data := n.WikiSource("demo")
	in := core.KnowledgeIngest{Title: title, Data: data, Ext: "md", AgentName: env.agent}
	res, err := env.svc.Ingest(t.Context(), in)
	if err != nil || !res.Queued {
		t.Fatalf("ingest %+v: %v", res, err)
	}
	env.waitStatus(t, res.Path, "done")
	vault, _, err := env.svc.open()
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{res.Path: "Revision: " + n.Revision, "index.md": "Branch policy", "log.md": "Branch policy"} {
		content, err := os.ReadFile(filepath.Join(vault.Root(), path))
		if err != nil || !strings.Contains(string(content), want) {
			t.Fatalf("%s lacks %q: %s %v", path, want, content, err)
		}
	}
	page := env.page(t, "Branch policy")
	if !contains(page.Meta.Sources, "[["+res.Path+"]]") || !strings.Contains(page.Body, "[[Demo]]") {
		t.Fatalf("missing provenance %+v", page)
	}
	again, err := env.svc.Ingest(t.Context(), in)
	if err != nil || !again.Duplicate || again.Queued || again.Path != res.Path {
		t.Fatalf("duplicate %+v: %v", again, err)
	}
}
