package projects

import (
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSlug(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"simple", "My Project", "my-project"},
		{"already slug", "my-project", "my-project"},
		{"spaces and punctuation", "  !! Hello -- World !!  ", "hello-world"},
		{"accents", "Café Déjà Vu", "cafe-deja-vu"},
		{"more accents", "Crème brûlée", "creme-brulee"},
		{"sharp s and ligature", "Straße Æther", "strasse-aether"},
		{"spanish", "Español", "espanol"},
		{"digits", "A1 B2", "a1-b2"},
		{"underscore", "A_B", "a-b"},
		{"symbols", "rocket!!!ship", "rocket-ship"},
		{"empty", "", "project"},
		{"only separators", "---", "project"},
		{"non latin", "日本語", "project"},
		{"long", strings.Repeat("a", 60), strings.Repeat("a", 48)},
		{"truncated trailing dash", strings.Repeat("a", 47) + " bc", strings.Repeat("a", 47)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Slug(c.in); got != c.want {
				t.Errorf("Slug(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestValidate(t *testing.T) {
	valid := func() Project {
		return Project{
			Name:         "Project",
			Icon:         "folder",
			Color:        "gray",
			Folder:       "/tmp/project",
			Instructions: Instructions{Source: "folder"},
		}
	}
	cases := []struct {
		name  string
		mut   func(*Project)
		valid bool
	}{
		{"minimal", func(*Project) {}, true},
		{"lana source", func(p *Project) { p.Instructions.Source = "lana" }, true},
		{"80 runes", func(p *Project) { p.Name = strings.Repeat("a", 80) }, true},
		{"empty name", func(p *Project) { p.Name = "" }, false},
		{"blank name", func(p *Project) { p.Name = "   " }, false},
		{"81 runes", func(p *Project) { p.Name = strings.Repeat("a", 81) }, false},
		{"empty icon", func(p *Project) { p.Icon = "" }, false},
		{"unknown icon", func(p *Project) { p.Icon = "banana" }, false},
		{"empty color", func(p *Project) { p.Color = "" }, false},
		{"unknown color", func(p *Project) { p.Color = "pink" }, false},
		{"relative folder", func(p *Project) { p.Folder = "work/project" }, false},
		{"empty folder", func(p *Project) { p.Folder = "" }, false},
		{"empty source", func(p *Project) { p.Instructions.Source = "" }, false},
		{"unknown source", func(p *Project) { p.Instructions.Source = "web" }, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := valid()
			c.mut(&p)
			err := Validate(p)
			if c.valid && err != nil {
				t.Fatalf("Validate() = %v, want nil", err)
			}
			if !c.valid && !errors.Is(err, ErrInvalid) {
				t.Fatalf("Validate() = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestAgentsAndHasAgent(t *testing.T) {
	p := Project{Lead: "lead", Members: []string{"a", "b"}}
	if got, want := p.Agents(), []string{"lead", "a", "b"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Agents() = %v, want %v", got, want)
	}
	for _, name := range []string{"lead", "a", "b"} {
		if !p.HasAgent(name) {
			t.Errorf("HasAgent(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"", "c"} {
		if p.HasAgent(name) {
			t.Errorf("HasAgent(%q) = true, want false", name)
		}
	}

	noLead := Project{Members: []string{"a"}}
	if got, want := noLead.Agents(), []string{"a"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Agents() without lead = %v, want %v", got, want)
	}
	if noLead.HasAgent("") {
		t.Error("HasAgent(\"\") = true, want false")
	}
}

func TestAttachRoot(t *testing.T) {
	s := &Store{dir: filepath.Join("/home", "projects")}
	p := Project{ID: "p1", Folder: "/work/p1"}
	want := filepath.Join("/home", "projects", "p1")
	if got := AttachRoot(s, p); got != want {
		t.Errorf("AttachRoot = %q, want %q", got, want)
	}
	p.AttachmentsInFolder = true
	if got := AttachRoot(s, p); got != "/work/p1" {
		t.Errorf("AttachRoot in folder = %q, want /work/p1", got)
	}
}
