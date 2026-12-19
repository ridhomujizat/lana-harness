package projects

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

func newStore(t *testing.T) (*Store, string) {
	t.Helper()
	home := t.TempDir()
	s, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	return s, home
}

// resolved returns the cleaned, symlink-resolved form of an existing path.
func resolved(t *testing.T, path string) string {
	t.Helper()
	out, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// writeRawProject writes p straight to <store dir>/<id>/project.json.
func writeRawProject(t *testing.T, s *Store, p Project) {
	t.Helper()
	dir := s.Dir(p.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "project.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// dirEntries returns the names in dir.
func dirEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestOpenCreatesProjectsDir(t *testing.T) {
	s, home := newStore(t)
	dir := filepath.Join(home, "projects")
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !info.IsDir() {
		t.Fatalf("%s is not a directory", dir)
	}
	if info.Mode().Perm() != 0o700 {
		t.Errorf("projects dir mode = %v, want 0700", info.Mode().Perm())
	}
	if got, want := s.Dir("abc"), filepath.Join(dir, "abc"); got != want {
		t.Errorf("Dir = %q, want %q", got, want)
	}
}

func TestCreateDefaultsAndFiles(t *testing.T) {
	s, _ := newStore(t)
	folder := filepath.Join(t.TempDir(), "work")

	p, err := s.Create(Project{Name: "My Project", Folder: folder})
	if err != nil {
		t.Fatal(err)
	}
	if p.ID != "my-project" {
		t.Errorf("ID = %q, want my-project", p.ID)
	}
	if p.Icon != "folder" {
		t.Errorf("Icon = %q, want folder", p.Icon)
	}
	if p.Color != "gray" {
		t.Errorf("Color = %q, want gray", p.Color)
	}
	if p.Instructions.Source != "folder" {
		t.Errorf("Instructions.Source = %q, want folder", p.Instructions.Source)
	}
	if p.Members == nil || len(p.Members) != 0 {
		t.Errorf("Members = %#v, want non-nil empty", p.Members)
	}
	if p.Groups == nil || len(p.Groups) != 0 {
		t.Errorf("Groups = %#v, want non-nil empty", p.Groups)
	}
	if want := cleanFolder(folder); p.Folder != want {
		t.Errorf("Folder = %q, want %q", p.Folder, want)
	}
	if p.CreatedAt <= 0 || p.UpdatedAt != p.CreatedAt {
		t.Errorf("timestamps = %d/%d, want equal and positive", p.CreatedAt, p.UpdatedAt)
	}

	dir := s.Dir(p.ID)
	di, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if di.Mode().Perm() != 0o700 {
		t.Errorf("project dir mode = %v, want 0700", di.Mode().Perm())
	}
	file := filepath.Join(dir, "project.json")
	fi, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("project.json mode = %v, want 0600", fi.Mode().Perm())
	}
	if names := dirEntries(t, dir); !reflect.DeepEqual(names, []string{"project.json"}) {
		t.Errorf("project dir entries = %v, want only project.json", names)
	}

	got, err := s.Get(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, p) {
		t.Errorf("Get = %#v, want %#v", got, p)
	}
}

func TestCreateResolvesSymlinks(t *testing.T) {
	s, _ := newStore(t)
	realDir := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(realDir, link); err != nil {
		t.Fatal(err)
	}
	p, err := s.Create(Project{Name: "Linked", Folder: link})
	if err != nil {
		t.Fatal(err)
	}
	if want := resolved(t, realDir); p.Folder != want {
		t.Errorf("Folder = %q, want %q", p.Folder, want)
	}
}

func TestCreateSlugClash(t *testing.T) {
	s, _ := newStore(t)
	var ids []string
	for i := 0; i < 3; i++ {
		folder := filepath.Join(t.TempDir(), "f")
		p, err := s.Create(Project{Name: "Skripsi Analisis Sentimen", Folder: folder})
		if err != nil {
			t.Fatalf("create %d: %v", i, err)
		}
		ids = append(ids, p.ID)
	}
	want := []string{"skripsi-analisis-sentimen", "skripsi-analisis-sentimen-2", "skripsi-analisis-sentimen-3"}
	if !reflect.DeepEqual(ids, want) {
		t.Errorf("IDs = %v, want %v", ids, want)
	}
}

func TestCreateFolderTaken(t *testing.T) {
	s, _ := newStore(t)
	folder := t.TempDir()
	if _, err := s.Create(Project{Name: "One", Folder: folder}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(Project{Name: "Two", Folder: folder}); !errors.Is(err, ErrFolderTaken) {
		t.Fatalf("second create err = %v, want ErrFolderTaken", err)
	}

	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(folder, link); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(Project{Name: "Three", Folder: link}); !errors.Is(err, ErrFolderTaken) {
		t.Fatalf("symlink create err = %v, want ErrFolderTaken", err)
	}

	list, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Errorf("List returned %d projects, want 1", len(list))
	}
}

func TestCreateMembersDedupe(t *testing.T) {
	s, _ := newStore(t)
	p, err := s.Create(Project{
		Name:    "Team",
		Folder:  filepath.Join(t.TempDir(), "f"),
		Lead:    "lead",
		Members: []string{"lead", "a", "b", "a", "b", "c"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"a", "b", "c"}; !reflect.DeepEqual(p.Members, want) {
		t.Errorf("Members = %v, want %v", p.Members, want)
	}
	if got, want := p.Agents(), []string{"lead", "a", "b", "c"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Agents = %v, want %v", got, want)
	}

	got, err := s.Get(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"a", "b", "c"}; !reflect.DeepEqual(got.Members, want) {
		t.Errorf("stored Members = %v, want %v", got.Members, want)
	}
}

func TestGetNotFound(t *testing.T) {
	s, _ := newStore(t)
	for _, id := range []string{"missing", "", ".", "..", "../escape", "a/b"} {
		if _, err := s.Get(id); !errors.Is(err, ErrNotFound) {
			t.Errorf("Get(%q) err = %v, want ErrNotFound", id, err)
		}
	}
}

func TestListSort(t *testing.T) {
	s, _ := newStore(t)
	base := t.TempDir()
	mk := func(id, name string, pinned bool, updated int64) Project {
		return Project{
			ID:           id,
			Name:         name,
			Icon:         "folder",
			Color:        "gray",
			Folder:       filepath.Join(base, id),
			Members:      []string{},
			Groups:       []string{},
			Instructions: Instructions{Source: "folder"},
			Pinned:       pinned,
			CreatedAt:    1,
			UpdatedAt:    updated,
		}
	}
	writeRawProject(t, s, mk("a", "Alpha", true, 100))
	writeRawProject(t, s, mk("b", "Beta", true, 200))
	writeRawProject(t, s, mk("c", "Gamma", false, 300))
	writeRawProject(t, s, mk("d", "Delta", false, 300))
	writeRawProject(t, s, mk("e", "Epsilon", false, 50))

	list, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, p := range list {
		ids = append(ids, p.ID)
	}
	want := []string{"b", "a", "d", "c", "e"}
	if !reflect.DeepEqual(ids, want) {
		t.Errorf("List IDs = %v, want %v", ids, want)
	}
}

func TestListSkipsBroken(t *testing.T) {
	s, _ := newStore(t)
	good, err := s.Create(Project{Name: "Good", Folder: filepath.Join(t.TempDir(), "good")})
	if err != nil {
		t.Fatal(err)
	}

	brokenDir := s.Dir("broken")
	if err := os.MkdirAll(brokenDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(brokenDir, "project.json"), []byte("{nope"), 0o600); err != nil {
		t.Fatal(err)
	}

	invalid := Project{
		ID:           "invalid",
		Name:         "",
		Icon:         "banana",
		Color:        "gray",
		Folder:       "/tmp/x",
		Instructions: Instructions{Source: "folder"},
	}
	writeRawProject(t, s, invalid)

	list, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != good.ID {
		t.Errorf("List = %+v, want only %q", list, good.ID)
	}
}

func TestUpdate(t *testing.T) {
	s, _ := newStore(t)
	folder := t.TempDir()
	p, err := s.Create(Project{Name: "Old", Folder: folder})
	if err != nil {
		t.Fatal(err)
	}

	// Move UpdatedAt back so the bump is observable.
	stored, err := s.Get(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	stored.UpdatedAt = 100
	stored.CreatedAt = 50
	writeRawProject(t, s, stored)

	updated, err := s.Update(p.ID, func(p *Project) error {
		p.Name = "Renamed"
		p.Pinned = true
		p.Description = "desc"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Name != "Renamed" || !updated.Pinned || updated.Description != "desc" {
		t.Errorf("updated = %+v", updated)
	}
	if updated.CreatedAt != 50 {
		t.Errorf("CreatedAt = %d, want 50", updated.CreatedAt)
	}
	if updated.UpdatedAt <= 100 {
		t.Errorf("UpdatedAt = %d, want > 100", updated.UpdatedAt)
	}

	got, err := s.Get(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, updated) {
		t.Errorf("Get = %#v, want %#v", got, updated)
	}
	if names := dirEntries(t, s.Dir(p.ID)); !reflect.DeepEqual(names, []string{"project.json"}) {
		t.Errorf("project dir entries = %v, want only project.json", names)
	}
}

func TestUpdateNormalizesAgents(t *testing.T) {
	s, _ := newStore(t)
	p, err := s.Create(Project{Name: "Team", Folder: t.TempDir(), Lead: "lead", Members: []string{"a", "b"}})
	if err != nil {
		t.Fatal(err)
	}
	updated, err := s.Update(p.ID, func(p *Project) error {
		p.Lead = "b"
		p.Members = []string{"a", "b", "b", "c"}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"a", "c"}; !reflect.DeepEqual(updated.Members, want) {
		t.Errorf("Members = %v, want %v", updated.Members, want)
	}
}

func TestUpdateRelinkFolderTaken(t *testing.T) {
	s, _ := newStore(t)
	f1 := t.TempDir()
	f2 := t.TempDir()
	p1, err := s.Create(Project{Name: "One", Folder: f1})
	if err != nil {
		t.Fatal(err)
	}
	p2, err := s.Create(Project{Name: "Two", Folder: f2})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.Update(p2.ID, func(p *Project) error {
		p.Folder = f1
		return nil
	}); !errors.Is(err, ErrFolderTaken) {
		t.Fatalf("relink to used folder err = %v, want ErrFolderTaken", err)
	}
	got, err := s.Get(p2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Folder != resolved(t, f2) {
		t.Errorf("stored Folder = %q, want unchanged %q", got.Folder, resolved(t, f2))
	}

	// Relinking to a folder already used by itself is fine.
	if _, err := s.Update(p2.ID, func(p *Project) error {
		p.Folder = f2
		return nil
	}); err != nil {
		t.Fatalf("relink to own folder: %v", err)
	}

	// p1 can take p2's folder once p2 moves away.
	if _, err := s.Update(p2.ID, func(p *Project) error {
		p.Folder = t.TempDir()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(p1.ID, func(p *Project) error {
		p.Folder = f2
		return nil
	}); err != nil {
		t.Fatalf("relink after folder freed: %v", err)
	}
}

func TestUpdateErrors(t *testing.T) {
	s, _ := newStore(t)
	p, err := s.Create(Project{Name: "Keep", Folder: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.Update("missing", func(p *Project) error { return nil }); !errors.Is(err, ErrNotFound) {
		t.Errorf("Update missing err = %v, want ErrNotFound", err)
	}

	sentinel := errors.New("stop")
	if _, err := s.Update(p.ID, func(p *Project) error {
		p.Name = "Changed"
		return sentinel
	}); !errors.Is(err, sentinel) {
		t.Errorf("Update fn err = %v, want sentinel", err)
	}

	if _, err := s.Update(p.ID, func(p *Project) error {
		p.Name = ""
		return nil
	}); !errors.Is(err, ErrInvalid) {
		t.Errorf("Update invalid err = %v, want ErrInvalid", err)
	}

	got, err := s.Get(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Keep" {
		t.Errorf("stored Name = %q, want Keep (no write on error)", got.Name)
	}
}

func TestDelete(t *testing.T) {
	s, _ := newStore(t)
	folder := t.TempDir()
	keep := filepath.Join(folder, "keep.txt")
	if err := os.WriteFile(keep, []byte("work"), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := s.Create(Project{Name: "Doomed", Folder: folder})
	if err != nil {
		t.Fatal(err)
	}

	if err := s.Delete(p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.Dir(p.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("project dir stat err = %v, want not exist", err)
	}
	if _, err := s.Get(p.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get after Delete err = %v, want ErrNotFound", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("project folder was touched: %v", err)
	}
	if err := s.Delete(p.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("Delete again err = %v, want ErrNotFound", err)
	}
	if err := s.Delete("../escape"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Delete traversal err = %v, want ErrNotFound", err)
	}
}

func TestByFolder(t *testing.T) {
	s, _ := newStore(t)
	folder := t.TempDir()
	p, err := s.Create(Project{Name: "Findable", Folder: folder})
	if err != nil {
		t.Fatal(err)
	}
	got, ok := s.ByFolder(folder)
	if !ok || got.ID != p.ID {
		t.Errorf("ByFolder = %+v, %v; want %q, true", got, ok, p.ID)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(folder, link); err != nil {
		t.Fatal(err)
	}
	if got, ok := s.ByFolder(link); !ok || got.ID != p.ID {
		t.Errorf("ByFolder(symlink) = %+v, %v; want %q, true", got, ok, p.ID)
	}
	if _, ok := s.ByFolder(t.TempDir()); ok {
		t.Error("ByFolder(unknown) = true, want false")
	}
}

func TestListIsSortedByIDSet(t *testing.T) {
	// Sanity check that the sort comparator is a strict weak ordering under
	// ties: same pinned, same UpdatedAt sorts by name.
	s, _ := newStore(t)
	base := t.TempDir()
	for _, name := range []string{"Zed", "Abe", "Mid"} {
		id := Slug(name)
		writeRawProject(t, s, Project{
			ID:           id,
			Name:         name,
			Icon:         "folder",
			Color:        "gray",
			Folder:       filepath.Join(base, id),
			Members:      []string{},
			Groups:       []string{},
			Instructions: Instructions{Source: "folder"},
			UpdatedAt:    10,
		})
	}
	list, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range list {
		names = append(names, p.Name)
	}
	if !sort.StringsAreSorted(names) {
		t.Errorf("names = %v, want sorted by name on tie", names)
	}
}
