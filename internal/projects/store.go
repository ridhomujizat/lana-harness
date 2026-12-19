package projects

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// Store keeps one project.json per project under <home>/projects/<id>/.
type Store struct {
	dir string
	mu  sync.Mutex
}

// Open opens the project store under home, creating <home>/projects (0700).
func Open(home string) (*Store, error) {
	dir := filepath.Join(home, "projects")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &Store{dir: dir}, nil
}

// Dir returns <home>/projects/<id>.
func (s *Store) Dir(id string) string {
	return filepath.Join(s.dir, id)
}

// List returns every valid project, sorted pinned first, then UpdatedAt
// descending, then Name ascending. Unreadable or invalid project files are
// logged and skipped.
func (s *Store) List() ([]Project, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	out := make([]Project, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		p, err := s.load(entry.Name())
		if err != nil {
			slog.Warn("projects: skipping unreadable project", "id", entry.Name(), "error", err)
			continue
		}
		if err := Validate(p); err != nil {
			slog.Warn("projects: skipping invalid project", "id", entry.Name(), "error", err)
			continue
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Pinned != b.Pinned {
			return a.Pinned
		}
		if a.UpdatedAt != b.UpdatedAt {
			return a.UpdatedAt > b.UpdatedAt
		}
		return a.Name < b.Name
	})
	return out, nil
}

// Get returns the project with the given id, or ErrNotFound.
func (s *Store) Get(id string) (Project, error) {
	if !validID(id) {
		return Project{}, fmt.Errorf("projects: %s: %w", id, ErrNotFound)
	}
	return s.load(id)
}

// Create stores a new project. It fills defaults, cleans the folder, assigns
// an ID from the name (unique with -2, -3, ...) and sets both timestamps.
func (s *Store) Create(p Project) (Project, error) {
	applyDefaults(&p)
	normalizeMembers(&p)
	p.Folder = cleanFolder(p.Folder)
	if err := Validate(p); err != nil {
		return Project{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	existing, err := s.List()
	if err != nil {
		return Project{}, err
	}
	used := make(map[string]bool, len(existing))
	for _, other := range existing {
		used[other.ID] = true
		if other.Folder == p.Folder {
			return Project{}, fmt.Errorf("%w: %s", ErrFolderTaken, p.Folder)
		}
	}

	base := Slug(p.Name)
	id := base
	for n := 2; used[id] || pathExists(s.Dir(id)); n++ {
		id = fmt.Sprintf("%s-%d", base, n)
	}
	p.ID = id

	now := time.Now().Unix()
	p.CreatedAt = now
	p.UpdatedAt = now
	if err := s.write(p); err != nil {
		return Project{}, err
	}
	return p, nil
}

// Update loads id, lets fn change it, re-validates and writes it back with a
// new UpdatedAt. A folder already used by another project is ErrFolderTaken.
func (s *Store) Update(id string, fn func(*Project) error) (Project, error) {
	if !validID(id) {
		return Project{}, fmt.Errorf("projects: %s: %w", id, ErrNotFound)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	p, err := s.load(id)
	if err != nil {
		return Project{}, err
	}
	p.ID = id
	if err := fn(&p); err != nil {
		return Project{}, err
	}
	p.ID = id
	normalizeMembers(&p)
	p.Folder = cleanFolder(p.Folder)
	if err := Validate(p); err != nil {
		return Project{}, err
	}

	existing, err := s.List()
	if err != nil {
		return Project{}, err
	}
	for _, other := range existing {
		if other.ID != id && other.Folder == p.Folder {
			return Project{}, fmt.Errorf("%w: %s", ErrFolderTaken, p.Folder)
		}
	}

	p.UpdatedAt = time.Now().Unix()
	if err := s.write(p); err != nil {
		return Project{}, err
	}
	return p, nil
}

// Delete removes <home>/projects/<id>/ only, never the project folder.
func (s *Store) Delete(id string) error {
	if !validID(id) {
		return fmt.Errorf("projects: %s: %w", id, ErrNotFound)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	dir := s.Dir(id)
	if _, err := os.Stat(dir); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("projects: %s: %w", id, ErrNotFound)
		}
		return err
	}
	return os.RemoveAll(dir)
}

// ByFolder returns the project whose folder is folder.
func (s *Store) ByFolder(folder string) (Project, bool) {
	folder = cleanFolder(folder)
	if folder == "" {
		return Project{}, false
	}
	list, err := s.List()
	if err != nil {
		return Project{}, false
	}
	for _, p := range list {
		if p.Folder == folder {
			return p, true
		}
	}
	return Project{}, false
}

// validID reports whether id is safe to use as a single directory name.
func validID(id string) bool {
	if id == "" || id == "." || id == ".." {
		return false
	}
	for _, r := range id {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
	}
	return true
}

// projectFile returns <store dir>/<id>/project.json.
func (s *Store) projectFile(id string) string {
	return filepath.Join(s.Dir(id), "project.json")
}

// load reads and decodes one project file.
func (s *Store) load(id string) (Project, error) {
	path := s.projectFile(id)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Project{}, fmt.Errorf("projects: %s: %w", id, ErrNotFound)
		}
		return Project{}, err
	}
	var p Project
	if err := json.Unmarshal(data, &p); err != nil {
		return Project{}, fmt.Errorf("projects: parse %s: %w", path, err)
	}
	if p.Members == nil {
		p.Members = []string{}
	}
	if p.Groups == nil {
		p.Groups = []string{}
	}
	return p, nil
}

// write stores p atomically: JSON into a temp file in the project directory,
// then rename over project.json. The directory is 0700 and the file 0600.
func (s *Store) write(p Project) error {
	dir := s.Dir(p.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, ".project-*.json")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	remove := func() { _ = os.Remove(tmpName) }

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		remove()
		return err
	}
	if err := tmp.Close(); err != nil {
		remove()
		return err
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		remove()
		return err
	}
	if err := os.Rename(tmpName, filepath.Join(dir, "project.json")); err != nil {
		remove()
		return err
	}
	return nil
}

// pathExists reports whether path exists on disk.
func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
