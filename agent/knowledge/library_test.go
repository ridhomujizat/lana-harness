package knowledge

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
)

func TestLibraryReader(t *testing.T) {
	env := newTestEnv(t, &fakeProvider{text: `[{"op":"create","title":"Release notes","type":"topic","description":"Build a release","body":"Use a tag."}]`})
	env.svc.start()
	ctx := t.Context()
	text := "Use a tag."
	res, err := env.svc.Ingest(ctx, core.KnowledgeIngest{Title: "Tags", Ext: "md", Data: []byte(text), AgentName: env.agent})
	if err != nil {
		t.Fatal(err)
	}
	env.waitStatus(t, res.Path, "done")
	rows, err := env.svc.LibrarySources(ctx)
	if err != nil || len(rows) != 1 || rows[0].Path != res.Path || rows[0].Status != "done" {
		t.Fatalf("%+v %v", rows, err)
	}
	doc, err := env.svc.LibrarySource(ctx, res.Path, 0)
	if err != nil || doc.Text != text || len(doc.Pages) < 1 {
		t.Fatalf("%+v %v", doc, err)
	}
	found := false
	for _, page := range doc.Pages {
		if page.Title == "Release notes" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing linked page %+v", doc.Pages)
	}
	for _, bad := range []string{"../KNOWLEDGE.md", "sources/../KNOWLEDGE.md", "wiki/Release notes.md", "sources/missing.md"} {
		if _, err := env.svc.LibrarySource(ctx, bad, 0); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%q %v", bad, err)
		}
	}
	if _, err := env.svc.LibraryPDF(res.Path); err == nil {
		t.Fatal("Markdown served as PDF")
	}
	path := filepath.Join(env.svc.VaultPath(), res.Path)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(env.svc.VaultPath(), "KNOWLEDGE.md"), path); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.LibrarySource(ctx, res.Path, 0); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("source symlink followed")
	}
}

func TestLibraryChunkAndRules(t *testing.T) {
	env := newTestEnv(t, &fakeProvider{})
	s := env.svc
	ctx := t.Context()
	text := strings.Repeat("a", sourceChunk-2) + "🌏 selesai"
	res, err := s.Ingest(ctx, core.KnowledgeIngest{Title: "Long source", Ext: "txt", Data: []byte(text), AgentName: env.agent})
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.LibrarySource(ctx, res.Path, 0)
	if err != nil || first.Next != sourceChunk-2 {
		t.Fatalf("next %d %v", first.Next, err)
	}
	last, err := s.LibrarySource(ctx, res.Path, first.Next)
	if err != nil || first.Text+last.Text != text || last.Next != 0 {
		t.Fatal("lost text between sections", err)
	}
	original, err := s.WikiRules()
	if err != nil || original.Text == "" {
		t.Fatal(err)
	}
	for _, bad := range []string{" ", strings.Repeat("x", 33000), "password: not-a-real-secret"} {
		if _, err := s.SaveWikiRules(core.WikiRules{Revision: original.Revision, Text: bad}); !errors.Is(err, core.ErrInvalidRules) {
			t.Fatal("accepted invalid rules", err)
		}
	}
	newRules, err := s.SaveWikiRules(core.WikiRules{Revision: original.Revision, Text: "Write in Indonesian."})
	if err != nil || newRules.Revision == original.Revision {
		t.Fatal(err)
	}
	if _, err := s.SaveWikiRules(original); !errors.Is(err, core.ErrRulesChanged) {
		t.Fatal("lost concurrent edit", err)
	}
	got, err := s.WikiRules()
	if err != nil || got != newRules {
		t.Fatalf("%+v %v", got, err)
	}
}
