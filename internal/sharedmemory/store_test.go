package sharedmemory

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T) Client {
	t.Helper()
	c := Client{Home: t.TempDir(), Workspace: t.TempDir(), Reader: "claude"}
	if err := Bind(c.Home, c.Workspace, Project{ID: "testing", Readers: []string{"claude", "codex", "agy"}, Writers: []string{"claude", "codex"}}); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestCrossClientEdits(t *testing.T) {
	c := fixture(t)
	body := strings.Repeat("界", 5000)
	expires := time.Now().UTC().AddDate(0, 1, 0).Format(time.DateOnly)
	created, err := c.Write(WriteInput{ID: "branch", Description: "Use development", Body: &body, Aliases: []string{"cabang"}, Expires: &expires})
	if err != nil {
		t.Fatal(err)
	}
	rev := strings.Fields(created)[2]
	agy := c
	agy.Reader = "agy"
	if _, err := agy.Write(WriteInput{ID: "branch", Revision: rev, Archive: true}); err == nil {
		t.Fatal("read-only client edited note")
	}
	if got, err := agy.Read(ReadInput{Query: "cabang"}); err != nil || !strings.Contains(got, "Use development") {
		t.Fatal(got, err)
	}
	if got, err := agy.Read(ReadInput{ID: "branch.md"}); err != nil || !strings.Contains(got, "[next offset 4000]") || !strings.Contains(got, rev) {
		t.Fatal("first page", err)
	}
	if got, err := agy.Read(ReadInput{ID: "branch", Offset: 4000}); err != nil || !strings.HasSuffix(got, "界") {
		t.Fatal("last page", err)
	}
	if _, err := c.Write(WriteInput{ID: "other", Description: "USE  development "}); !errors.Is(err, errDuplicate) {
		t.Fatal(err)
	}
	if _, err := c.Write(WriteInput{ID: "branch", Description: "Overwrite"}); !errors.Is(err, errConflict) {
		t.Fatal(err)
	}
	result := make(chan error, 2)
	for _, reader := range []string{"claude", "codex"} {
		go func(client Client) {
			client.Reader = reader
			_, err := client.Write(WriteInput{ID: "branch", Revision: rev, Description: "Use " + reader})
			result <- err
		}(c)
	}
	a, b := <-result, <-result
	if (a != nil || !errors.Is(b, errConflict)) && (b != nil || !errors.Is(a, errConflict)) {
		t.Fatalf("concurrent edit results %v %v", a, b)
	}
	got, err := agy.Read(ReadInput{ID: "branch"})
	if err != nil || !strings.Contains(got, expires) || !strings.Contains(got, "界") || !strings.Contains(got, "cabang") {
		t.Fatal("lost fields", err)
	}
	if _, err := c.Write(WriteInput{ID: "branch", Revision: strings.Fields(got)[2], Archive: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Read(ReadInput{ID: "branch"}); err == nil {
		t.Fatal("archived note was readable")
	}
}

func TestImport(t *testing.T) {
	c := fixture(t)
	c.Reader = Owner
	dir := t.TempDir()
	files := map[string]string{
		"a.md":       "---\nname: a\ndescription: branches: start at development\n---\nkeep body",
		"alias.md":   "---\ndescription: \"Branches: start at development\"\n---\n",
		"expired.md": "---\ndescription: defunct\nexpires: \"2001-01-01\"\n---\n",
		"secret.md":  "---\ndescription: sensitive\n---\napi_key=abcdefghijklmnop",
		"empty.md":   "missing metadata",
		"MEMORY.md":  "---\ndescription: skip me\n---\n",
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(dir, "a.md"), filepath.Join(dir, "link.md")); err != nil {
		t.Fatal(err)
	}
	r, err := c.Import(dir)
	if err != nil || r != (ImportResult{Imported: 2, Duplicate: 1, Invalid: 1, Sensitive: 1}) {
		t.Fatal(r, err)
	}
	if got, err := c.Read(ReadInput{Query: "defunct"}); err != nil || got != "No matching notes." {
		t.Fatal(got, err)
	}
	got, err := c.Read(ReadInput{ID: "a"})
	if err != nil || !strings.Contains(got, "keep body") {
		t.Fatal(got, err)
	}
	if _, err := c.Write(WriteInput{ID: "a", Revision: strings.Fields(got)[2], Archive: true}); err != nil {
		t.Fatal(err)
	}
	if r, err = c.Import(dir); err != nil || r.Imported != 0 || r.Duplicate != 3 {
		t.Fatal(r, err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "a.md")); err != nil || string(data) != files["a.md"] {
		t.Fatal("changed source", err)
	}
}

func TestScopeAndGuards(t *testing.T) {
	c := fixture(t)
	for _, in := range []WriteInput{
		{ID: "../escape", Description: "private"},
		{ID: "memory", Description: "private"},
		{ID: "secret", Description: "token=secret000"},
		{ID: "bad-alias", Description: "ok", Aliases: []string{"api_key=abcdefghijklmnop"}},
	} {
		if _, err := c.Write(in); err == nil {
			t.Fatal("accepted", in.ID)
		}
	}
	if err := os.WriteFile(filepath.Join(c.Home, "shared-memory", "preferences.md"), []byte("Always use Indonesian"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := Recall(c.Home, c.Workspace, c.Reader, "sip"); err != nil || !strings.Contains(got, "Indonesian") {
		t.Fatal(got, err)
	}
	for _, reader := range []string{"lana:other", ""} {
		if got, _ := Recall(c.Home, c.Workspace, reader, "sip"); got != "" {
			t.Fatal(got)
		}
	}
	if err := Bind(c.Home, c.Workspace, Project{ID: "also", Readers: []string{"codex"}}); err == nil {
		t.Fatal("workspace rebound")
	}
	if err := Bind(c.Home, t.TempDir(), Project{ID: "other", Readers: []string{"codex"}, Writers: []string{"agy"}}); err == nil {
		t.Fatal("writer without read access")
	}
}

func TestLinkedWorktree(t *testing.T) {
	home, root, tree, other := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	root, _ = filepath.EvalSymlinks(root)
	tree, _ = filepath.EvalSymlinks(tree)
	d := filepath.Join(root, ".git", "worktrees", "linked")
	if err := os.MkdirAll(d, 0700); err != nil {
		t.Fatal(err)
	}
	if err := Bind(home, root, Project{ID: "repo", Worktrees: true, Readers: []string{"codex"}}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "gitdir"), []byte(filepath.Join(tree, ".git")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, ws := range []string{tree, other} {
		if err := os.WriteFile(filepath.Join(ws, ".git"), []byte("gitdir: "+d+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		_, err := (Client{home, ws, "codex"}).Resolve()
		if (err == nil) != (ws == tree) {
			t.Fatal(ws, err)
		}
	}
}

func TestHookDedup(t *testing.T) {
	c := fixture(t)
	res, err := c.Write(WriteInput{ID: "branch", Description: "start at main"})
	if err != nil {
		t.Fatal(err)
	}
	check := func(session, want string) {
		t.Helper()
		got, err := c.Recall("branch", session)
		if err != nil || want == "" && got != "" || !strings.Contains(got, want) {
			t.Fatal(session, got, err)
		}
	}
	check("one", "main")
	check("one", "")
	check("two", "main")
	_, err = c.Write(WriteInput{ID: "branch", Revision: strings.Fields(res)[2], Description: "start at development"})
	if err != nil {
		t.Fatal(err)
	}
	check("one", "development")
}
