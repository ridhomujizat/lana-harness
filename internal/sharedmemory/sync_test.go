package sharedmemory

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func syncBind(t *testing.T, imports ...string) (string, string) {
	t.Helper()
	home, ws := t.TempDir(), t.TempDir()
	if err := Bind(home, ws, Project{ID: "testing", Readers: []string{"claude", "codex", "agy"}, Writers: []string{"claude", "codex"}, Imports: imports}); err != nil {
		t.Fatal(err)
	}
	return home, ws
}

func writeNote(t *testing.T, dir, name, data string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func catalogNotePath(home, id string) string {
	return filepath.Join(home, "shared-memory", "testing", id+".md")
}

func catalogNote(t *testing.T, home, id string) (header, string, []byte) {
	t.Helper()
	data, err := os.ReadFile(catalogNotePath(home, id))
	if err != nil {
		t.Fatal(err)
	}
	h, body, err := parseCatalogNote(id+".md", data)
	if err != nil {
		t.Fatal(err)
	}
	return h, body, data
}

func TestSyncNewNote(t *testing.T) {
	src := t.TempDir()
	writeNote(t, src, "branch.md", "---\ndescription: Use branches\n---\nkeep body")
	home, _ := syncBind(t, src)
	r, err := Sync(context.Background(), home)
	if err != nil || r != (SyncResult{Imported: 1}) {
		t.Fatal(r, err)
	}
	h, body, _ := catalogNote(t, home, "branch")
	if h.Source != "import" || h.Description != "Use branches" || body != "keep body" {
		t.Fatal(h, body)
	}
}

func TestSyncChangedNote(t *testing.T) {
	src := t.TempDir()
	writeNote(t, src, "branch.md", "---\ndescription: Old summary\naliases: [a]\n---\nold body")
	home, _ := syncBind(t, src)
	if _, err := Sync(context.Background(), home); err != nil {
		t.Fatal(err)
	}
	before, _, _ := catalogNote(t, home, "branch")
	time.Sleep(time.Millisecond)
	writeNote(t, src, "branch.md", "---\ndescription: New summary\naliases: [b, a]\n---\nnew body")
	r, err := Sync(context.Background(), home)
	if err != nil || r != (SyncResult{Updated: 1}) {
		t.Fatal(r, err)
	}
	h, body, _ := catalogNote(t, home, "branch")
	if h.Source != "import" || h.Description != "New summary" || body != "new body" || h.Updated == before.Updated || strings.Join(h.Aliases, ",") != "a,b" {
		t.Fatal(h, body)
	}
}

func TestSyncUnchangedNotRewritten(t *testing.T) {
	src := t.TempDir()
	writeNote(t, src, "branch.md", "---\ndescription: Use branches\naliases: [a]\nexpires: \"2999-01-01\"\n---\nkeep body")
	home, _ := syncBind(t, src)
	if r, err := Sync(context.Background(), home); err != nil || r != (SyncResult{Imported: 1}) {
		t.Fatal(r, err)
	}
	path := catalogNotePath(home, "branch")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	beforeData, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	r, err := Sync(context.Background(), home)
	if err != nil || r != (SyncResult{Unchanged: 1}) {
		t.Fatal(r, err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	afterData, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !before.ModTime().Equal(after.ModTime()) || !bytes.Equal(beforeData, afterData) {
		t.Fatal("unchanged note was rewritten")
	}
}

func TestSyncKeepsClientEdit(t *testing.T) {
	src := t.TempDir()
	writeNote(t, src, "branch.md", "---\ndescription: Source summary\n---\nsource body")
	home, _ := syncBind(t, src)
	if _, err := Sync(context.Background(), home); err != nil {
		t.Fatal(err)
	}
	path := catalogNotePath(home, "branch")
	edited := []byte("---\ndescription: Codex summary\nsource: codex\nupdated: 2026-01-01T00:00:00Z\n---\ncodex body")
	if err := os.WriteFile(path, edited, 0600); err != nil {
		t.Fatal(err)
	}
	writeNote(t, src, "branch.md", "---\ndescription: Changed source\n---\nchanged body")
	r, err := Sync(context.Background(), home)
	if err != nil || r != (SyncResult{Kept: 1}) {
		t.Fatal(r, err)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, edited) {
		t.Fatal("client edit was changed", err)
	}
}

func TestSyncArchivedNotResurrected(t *testing.T) {
	src := t.TempDir()
	writeNote(t, src, "branch.md", "---\ndescription: Use branches\n---\nbody")
	home, _ := syncBind(t, src)
	archive := filepath.Join(home, "shared-memory", "testing", ".archive")
	writeNote(t, archive, "branch.md", "---\ndescription: Archived note\n---\nold")
	r, err := Sync(context.Background(), home)
	if err != nil || r != (SyncResult{Kept: 1}) {
		t.Fatal(r, err)
	}
	if _, err := os.Stat(catalogNotePath(home, "branch")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestSyncCredential(t *testing.T) {
	src := t.TempDir()
	writeNote(t, src, "branch.md", "---\ndescription: Use branches\n---\nkeep body")
	home, _ := syncBind(t, src)
	if _, err := Sync(context.Background(), home); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(catalogNotePath(home, "branch"))
	if err != nil {
		t.Fatal(err)
	}
	writeNote(t, src, "branch.md", "---\ndescription: Use branches\n---\napi_key=abcdefghijklmnop")
	r, err := Sync(context.Background(), home)
	if err != nil || r != (SyncResult{Sensitive: 1}) {
		t.Fatal(r, err)
	}
	after, err := os.ReadFile(catalogNotePath(home, "branch"))
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("sensitive update changed the catalog", err)
	}
}

func TestSyncSkipsMissingFolder(t *testing.T) {
	src := t.TempDir()
	writeNote(t, src, "branch.md", "---\ndescription: Use branches\n---\nbody")
	home, _ := syncBind(t, filepath.Join(t.TempDir(), "missing"), src)
	r, err := Sync(context.Background(), home)
	if err != nil || r != (SyncResult{Imported: 1}) {
		t.Fatal(r, err)
	}
}

func TestSyncOwnsIDByImportOrder(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	writeNote(t, a, "x.md", "---\ndescription: From A\n---\na body")
	writeNote(t, b, "x.md", "---\ndescription: From B\n---\nb body")
	home, _ := syncBind(t, a, b)
	r, err := Sync(context.Background(), home)
	if err != nil || r != (SyncResult{Imported: 1, Kept: 1}) {
		t.Fatal(r, err)
	}
	if _, body, _ := catalogNote(t, home, "x"); body != "a body" {
		t.Fatal(body)
	}
	r, err = Sync(context.Background(), home)
	if err != nil || r != (SyncResult{Unchanged: 1, Kept: 1}) {
		t.Fatal(r, err)
	}
	writeNote(t, b, "x.md", "---\ndescription: Changed B\n---\nchanged b body")
	r, err = Sync(context.Background(), home)
	if err != nil || r != (SyncResult{Unchanged: 1, Kept: 1}) {
		t.Fatal(r, err)
	}
	if _, body, _ := catalogNote(t, home, "x"); body != "a body" {
		t.Fatal(body)
	}
	writeNote(t, a, "x.md", "---\ndescription: Changed A\n---\nchanged a body")
	r, err = Sync(context.Background(), home)
	if err != nil || r != (SyncResult{Updated: 1, Kept: 1}) {
		t.Fatal(r, err)
	}
	if _, body, _ := catalogNote(t, home, "x"); body != "changed a body" {
		t.Fatal(body)
	}
}

type fileSnapshot struct {
	content []byte
	mode    os.FileMode
	modTime time.Time
}

func snapshotTree(t *testing.T, dirs ...string) map[string]fileSnapshot {
	t.Helper()
	snap := map[string]fileSnapshot{}
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			snap[path] = fileSnapshot{content: data, mode: info.Mode(), modTime: info.ModTime()}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return snap
}

func TestSyncLeavesSourcesUnchanged(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	writeNote(t, a, "x.md", "---\ndescription: From A\naliases: [aa]\n---\na body")
	writeNote(t, b, "x.md", "---\ndescription: From B\n---\nb body")
	writeNote(t, b, "y.md", "---\ndescription: Only B\n---\nbbody")
	home, _ := syncBind(t, a, b)
	if _, err := Sync(context.Background(), home); err != nil {
		t.Fatal(err)
	}
	writeNote(t, a, "x.md", "---\ndescription: Changed A\naliases: [aa, bb]\n---\nchanged a body")
	before := snapshotTree(t, a, b)
	if _, err := Sync(context.Background(), home); err != nil {
		t.Fatal(err)
	}
	after := snapshotTree(t, a, b)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("source folders changed")
	}
}

func TestSyncCancelled(t *testing.T) {
	src := t.TempDir()
	writeNote(t, src, "branch.md", "---\ndescription: Use branches\n---\nbody")
	home, _ := syncBind(t, src)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r, err := Sync(ctx, home)
	if !errors.Is(err, context.Canceled) || r != (SyncResult{}) {
		t.Fatal(r, err)
	}
	if _, err := os.Stat(catalogNotePath(home, "branch")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestSyncUnboundHome(t *testing.T) {
	if _, err := Sync(context.Background(), "relative"); !errors.Is(err, ErrUnbound) {
		t.Fatal(err)
	}
}

func TestAddImportResolvesSymlinkOnce(t *testing.T) {
	home, ws := t.TempDir(), t.TempDir()
	if err := Bind(home, ws, Project{ID: "testing", Readers: []string{"claude"}}); err != nil {
		t.Fatal(err)
	}
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if err := AddImport(home, ws, link); err != nil {
		t.Fatal(err)
	}
	if err := AddImport(home, ws, real); err != nil {
		t.Fatal(err)
	}
	p, err := (Client{home, ws, Owner}).Resolve()
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(real)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Imports) != 1 || p.Imports[0] != resolved {
		t.Fatal(p.Imports, resolved)
	}
	if err := AddImport(home, t.TempDir(), real); !errors.Is(err, ErrUnbound) {
		t.Fatal(err)
	}
}
