package sharedmemory

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOwnerCatalog(t *testing.T) {
	c := fixture(t)
	body := "Only in body. [[Branch]]"
	if _, err := c.Write(WriteInput{ID: "branch-rule", Description: "Use development", Body: &body}); err != nil {
		t.Fatal(err)
	}
	p, err := c.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"expired.md": "---\ndescription: Old rule\nexpires: 2000-01-01\n---\nold",
		"invalid.md": "no metadata",
		"private.md": "---\ndescription: old\n---\npassword: not-a-real-one",
		"large.md":   strings.Repeat("a", maxBytes+1),
	} {
		if err := os.WriteFile(filepath.Join(p.Directory, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("branch-rule.md", filepath.Join(p.Directory, "alias.md")); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"../branch-rule", "branch-rule.md", "alias", "invalid", "private", "large"} {
		if _, err := ReadOwnerNote(c.Home, p.ID, id); err == nil {
			t.Fatalf("read %s", id)
		}
	}
	for _, project := range []string{"..", "other", "testing/."} {
		if _, err := ReadOwnerNote(c.Home, project, "branch-rule"); err == nil {
			t.Fatalf("read project %s", project)
		}
	}
	notes, err := OwnerNotes(t.Context(), c.Home, p.ID, "")
	if err != nil || len(notes) != 2 {
		t.Fatalf("catalog %#v: %v", notes, err)
	}
	notes, err = OwnerNotes(t.Context(), c.Home, p.ID, "only IN body")
	if err != nil || len(notes) != 1 || notes[0].Body != "" || notes[0].Preview != "" {
		t.Fatalf("search %#v: %v", notes, err)
	}
	n, err := ReadOwnerNote(c.Home, p.ID, "branch-rule")
	if err != nil || n.Source != "claude" || n.Body != body || n.Revision != notes[0].Revision || n.Preview != Render([]Note{{Name: "branch-rule.md", Description: n.Description}}) {
		t.Fatalf("%+v: %v", n, err)
	}
	n, err = ReadOwnerNote(c.Home, p.ID, "expired")
	if err != nil || n.Active || n.Preview != "" || n.Body != "old" {
		t.Fatalf("%+v: %v", n, err)
	}
	if err := os.Rename(p.Directory, p.Directory+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(p.Directory+"-old", p.Directory); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadOwnerNote(c.Home, p.ID, "branch-rule"); err == nil {
		t.Fatal("followed project symlink")
	}
}

// Owner operations are on demand, independently of the agent recall hook.
func BenchmarkOwnerCatalog(b *testing.B) {
	home := b.TempDir()
	if err := Bind(home, b.TempDir(), Project{ID: "demo", Readers: []string{"codex"}}); err != nil {
		b.Fatal(err)
	}
	for i := range 100 {
		path := filepath.Join(home, "shared-memory", "demo", fmt.Sprintf("rule-%03d.md", i))
		text := fmt.Sprintf("---\ndescription: Rule %d\nsource: codex\n---\n\n%s", i, strings.Repeat("Project notes. ", 128))
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			b.Fatal(err)
		}
	}
	b.Run("search100", func(b *testing.B) {
		for b.Loop() {
			if notes, err := OwnerNotes(b.Context(), home, "demo", "project"); err != nil || len(notes) != 100 {
				b.Fatalf("%d: %v", len(notes), err)
			}
		}
	})
	b.Run("readOne", func(b *testing.B) {
		for b.Loop() {
			if _, err := ReadOwnerNote(home, "demo", "rule-001"); err != nil {
				b.Fatal(err)
			}
		}
	})
}
