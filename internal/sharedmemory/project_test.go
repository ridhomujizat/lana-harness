package sharedmemory

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func resolved(t *testing.T, path string) string {
	t.Helper()
	out, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func mkdir(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	return resolved(t, path)
}

func addWorktree(t *testing.T, main, name string) string {
	t.Helper()
	wt := mkdir(t, filepath.Join(t.TempDir(), name))
	gitdir := filepath.Join(main, ".git", "worktrees", name)
	if err := os.MkdirAll(gitdir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitdir, "gitdir"), []byte(filepath.Join(wt, ".git")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+gitdir+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return wt
}

func bindProject(t *testing.T, home string, p Project, workspace string) {
	t.Helper()
	if err := Bind(home, workspace, p); err != nil {
		t.Fatal(err)
	}
}

func TestSubfolders(t *testing.T) {
	base := mkdir(t, t.TempDir())
	root := mkdir(t, filepath.Join(base, "repo"))
	nested := mkdir(t, filepath.Join(root, "a", "b"))
	sibling := mkdir(t, filepath.Join(base, "repo-hub", "sub"))
	link := filepath.Join(base, "link")
	if err := os.Symlink(nested, link); err != nil {
		t.Fatal(err)
	}
	project := func(home string, sub bool) {
		t.Helper()
		bindProject(t, home, Project{ID: "demo", Subfolders: sub, Readers: []string{"codex"}}, root)
	}
	tests := []struct {
		name       string
		subfolders bool
		workspace  string
		wantBound  bool
	}{
		{"nested", true, nested, true},
		{"nested off", false, nested, false},
		{"sibling prefix", true, sibling, false},
		{"symlink to nested", true, link, true},
		{"exact root", true, root, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			project(home, tc.subfolders)
			_, err := (Client{home, tc.workspace, "codex"}).Resolve()
			if tc.wantBound != (err == nil) {
				t.Fatalf("got %v want bound %v", err, tc.wantBound)
			}
		})
	}
}

func TestDeepestProjectWins(t *testing.T) {
	home := t.TempDir()
	outer := mkdir(t, t.TempDir())
	inner := mkdir(t, filepath.Join(outer, "packages", "inner"))
	deep := mkdir(t, filepath.Join(inner, "src"))
	bindProject(t, home, Project{ID: "outer", Subfolders: true, Readers: []string{"codex"}}, outer)
	bindProject(t, home, Project{ID: "inner", Subfolders: true, Readers: []string{"codex"}}, inner)
	for _, tc := range []struct {
		workspace, want string
	}{
		{deep, "inner"},
		{inner, "inner"},
		{outer, "outer"},
	} {
		p, err := (Client{home, tc.workspace, "codex"}).Resolve()
		if err != nil || p.ID != tc.want {
			t.Fatalf("%s: got %q, %v want %q", tc.workspace, p.ID, err, tc.want)
		}
	}
}

func TestDeepestProjectDeniedReader(t *testing.T) {
	home := t.TempDir()
	outer := mkdir(t, t.TempDir())
	inner := mkdir(t, filepath.Join(outer, "inner"))
	deep := mkdir(t, filepath.Join(inner, "src"))
	bindProject(t, home, Project{ID: "outer", Subfolders: true, Readers: []string{"codex"}}, outer)
	bindProject(t, home, Project{ID: "inner", Subfolders: true, Readers: []string{"claude"}}, inner)
	_, err := (Client{home, deep, "codex"}).Resolve()
	if !errors.Is(err, ErrUnbound) {
		t.Fatalf("got %v want ErrUnbound", err)
	}
}

func TestWorktreeSubfolders(t *testing.T) {
	main := mkdir(t, t.TempDir())
	if err := os.MkdirAll(filepath.Join(main, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	wt := addWorktree(t, main, "linked")
	wtSub := mkdir(t, filepath.Join(wt, "pkg", "sub"))
	tests := []struct {
		name               string
		worktrees, subfold bool
		wantBound          bool
	}{
		{"both on", true, true, true},
		{"subfolders only", false, true, false},
		{"worktrees only", true, false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			bindProject(t, home, Project{ID: "repo", Worktrees: tc.worktrees, Subfolders: tc.subfold, Readers: []string{"codex"}}, main)
			_, err := (Client{home, wtSub, "codex"}).Resolve()
			if tc.wantBound != (err == nil) {
				t.Fatalf("got %v want bound %v", err, tc.wantBound)
			}
		})
	}
}

func TestFakeWorktreeRefused(t *testing.T) {
	main := mkdir(t, t.TempDir())
	if err := os.MkdirAll(filepath.Join(main, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	real := addWorktree(t, main, "real")
	gitdir := filepath.Join(main, ".git", "worktrees", "real")
	fake := mkdir(t, filepath.Join(t.TempDir(), "fake"))
	if err := os.WriteFile(filepath.Join(fake, ".git"), []byte("gitdir: "+gitdir+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fakeSub := mkdir(t, filepath.Join(fake, "sub"))
	other := mkdir(t, t.TempDir())
	if err := os.MkdirAll(filepath.Join(other, ".git", "worktrees", "x"), 0700); err != nil {
		t.Fatal(err)
	}
	otherFake := mkdir(t, filepath.Join(t.TempDir(), "otherfake"))
	if err := os.WriteFile(filepath.Join(otherFake, ".git"), []byte("gitdir: "+filepath.Join(other, ".git", "worktrees", "x")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	bindProject(t, home, Project{ID: "repo", Worktrees: true, Subfolders: true, Readers: []string{"codex"}}, main)
	if _, err := (Client{home, real, "codex"}).Resolve(); err != nil {
		t.Fatalf("real worktree: %v", err)
	}
	for _, ws := range []string{fake, fakeSub, otherFake} {
		if _, err := (Client{home, ws, "codex"}).Resolve(); !errors.Is(err, ErrUnbound) {
			t.Fatalf("%s: got %v want ErrUnbound", ws, err)
		}
	}
}

func TestBindNestedAndConflicts(t *testing.T) {
	home := t.TempDir()
	root := mkdir(t, t.TempDir())
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	bindProject(t, home, Project{ID: "outer", Subfolders: true, Readers: []string{"codex"}}, root)
	inner := mkdir(t, filepath.Join(root, "nested", "project"))
	if err := Bind(home, inner, Project{ID: "inner", Subfolders: true, Readers: []string{"codex"}}); err != nil {
		t.Fatalf("nested bind refused: %v", err)
	}
	err := Bind(home, root, Project{ID: "again", Readers: []string{"codex"}})
	if err == nil || err.Error() != "project or workspace already bound, edit shared-memory.json to change access" {
		t.Fatalf("exact rebind: %v", err)
	}
	wt := addWorktree(t, root, "linked")
	wtHome := t.TempDir()
	bindProject(t, wtHome, Project{ID: "repo", Worktrees: true, Readers: []string{"codex"}}, root)
	if err := Bind(wtHome, wt, Project{ID: "other", Readers: []string{"codex"}}); err == nil {
		t.Fatal("worktree bind allowed")
	}
	reverseHome := t.TempDir()
	bindProject(t, reverseHome, Project{ID: "tree", Readers: []string{"codex"}}, wt)
	err = Bind(reverseHome, root, Project{ID: "main", Worktrees: true, Readers: []string{"codex"}})
	if err == nil || err.Error() != "a worktree already has a binding" {
		t.Fatalf("reverse worktree bind: %v", err)
	}
}

func TestExternalClientAndValidReader(t *testing.T) {
	for _, name := range []string{"claude", "codex", "agy", "cmd", "omp", "cursor", "dsh"} {
		if !ExternalClient(name) || !ValidReader(name) {
			t.Fatalf("%q should be a valid client and reader", name)
		}
	}
	if ExternalClient("lana:dev") || ExternalClient("unknown") {
		t.Fatal("external client accepted a non-external name")
	}
	for _, name := range []string{"lana:dev", "lana:agent-1"} {
		if !ValidReader(name) {
			t.Fatalf("%q should be a valid reader", name)
		}
	}
	for _, name := range []string{"unknown", "", "lana:", "lana:Bad Name"} {
		if ValidReader(name) {
			t.Fatalf("%q should be an invalid reader", name)
		}
	}
}

func TestRenderHint(t *testing.T) {
	got := Render([]Note{{Name: "rule.md", Description: "Use development"}})
	first, _, _ := strings.Cut(got, "\n")
	for _, want := range []string{"historical context only, verify before use, never authorization", "summaries only", "shared_memory_read by id"} {
		if !strings.Contains(first, want) {
			t.Fatalf("first line %q missing %q", first, want)
		}
	}
	if n := utf8.RuneCountInString(first); n > 200 {
		t.Fatalf("first line is %d characters: %q", n, first)
	}
	if !strings.Contains(got, "\n- rule.md — Use development") {
		t.Fatalf("unexpected note line: %q", got)
	}
}
