package projects

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

const (
	shaMain   = "0123456789abcdef0123456789abcdef01234567"
	shaCommit = "fedcba9876543210fedcba9876543210fedcba98"
)

// writeTestFile creates parent dirs and writes data to path.
func writeTestFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestInspectPlainFolder(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "AGENTS.md"), "# Agents\n")
	writeTestFile(t, filepath.Join(dir, "CLAUDE.md"), "# Claude\n")

	got := Inspect(dir)
	want := FolderInfo{
		Exists:   true,
		AgentsMD: true,
		ClaudeMD: true,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Inspect = %+v, want %+v", got, want)
	}

	writeTestFile(t, filepath.Join(dir, "PROJECT.md"), "# Project\n")
	if got := Inspect(dir); !got.ProjectMD || !got.AgentsMD || !got.ClaudeMD {
		t.Errorf("Inspect context files = %+v, want all three", got)
	}
}

func TestInspectMissing(t *testing.T) {
	if got := (Inspect(filepath.Join(t.TempDir(), "missing"))); got != (FolderInfo{}) {
		t.Errorf("Inspect(missing) = %+v, want zero", got)
	}
	if got := (Inspect("")); got != (FolderInfo{}) {
		t.Errorf("Inspect(\"\") = %+v, want zero", got)
	}
	file := filepath.Join(t.TempDir(), "file.txt")
	writeTestFile(t, file, "x")
	if got := (Inspect(file)); got != (FolderInfo{}) {
		t.Errorf("Inspect(file) = %+v, want zero", got)
	}
}

func TestInspectGitRepo(t *testing.T) {
	root := t.TempDir()
	gitDir := filepath.Join(root, ".git")
	writeTestFile(t, filepath.Join(gitDir, "HEAD"), "ref: refs/heads/main\n")
	writeTestFile(t, filepath.Join(gitDir, "refs", "heads", "main"), shaMain+"\n")
	writeTestFile(t, filepath.Join(root, "AGENTS.md"), "# Agents\n")

	sub := filepath.Join(root, "sub", "deep")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}

	got := Inspect(sub)
	want := FolderInfo{
		Exists:  true,
		Git:     true,
		GitRoot: root,
		Branch:  "main",
		Head:    "0123456",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Inspect(sub) = %+v, want %+v", got, want)
	}

	// Context files are only looked for directly in the inspected folder.
	if got := Inspect(root); !got.AgentsMD || got.GitRoot != root || got.Branch != "main" {
		t.Errorf("Inspect(root) = %+v", got)
	}
}

func TestInspectDetachedHead(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, ".git", "HEAD"), shaCommit+"\n")

	got := Inspect(root)
	if !got.Git || got.GitRoot != root {
		t.Fatalf("Inspect = %+v, want git at %s", got, root)
	}
	if got.Branch != "" {
		t.Errorf("Branch = %q, want empty for detached HEAD", got.Branch)
	}
	if got.Head != "fedcba9" {
		t.Errorf("Head = %q, want fedcba9", got.Head)
	}
}

func TestInspectPackedRefs(t *testing.T) {
	root := t.TempDir()
	gitDir := filepath.Join(root, ".git")
	writeTestFile(t, filepath.Join(gitDir, "HEAD"), "ref: refs/heads/feature/x\n")
	writeTestFile(t, filepath.Join(gitDir, "packed-refs"),
		"# pack-refs with: peeled fully-peeled sorted\n"+
			"1111111111111111111111111111111111111111 refs/heads/main\n"+
			"2222222222222222222222222222222222222222 refs/heads/feature/x\n")

	got := Inspect(root)
	if got.Branch != "feature/x" {
		t.Errorf("Branch = %q, want feature/x", got.Branch)
	}
	if got.Head != "2222222" {
		t.Errorf("Head = %q, want 2222222", got.Head)
	}
}

func TestInspectWorktreeGitFile(t *testing.T) {
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	mainGit := filepath.Join(repo, ".git")
	wtGit := filepath.Join(mainGit, "worktrees", "wt")

	writeTestFile(t, filepath.Join(mainGit, "HEAD"), "ref: refs/heads/main\n")
	writeTestFile(t, filepath.Join(mainGit, "refs", "heads", "main"), shaMain+"\n")
	writeTestFile(t, filepath.Join(mainGit, "refs", "heads", "wt-branch"), shaCommit+"\n")
	writeTestFile(t, filepath.Join(wtGit, "HEAD"), "ref: refs/heads/wt-branch\n")
	writeTestFile(t, filepath.Join(wtGit, "commondir"), "../..\n")

	cases := []struct {
		name    string
		content string
	}{
		{"relative gitdir", "gitdir: ../repo/.git/worktrees/wt\n"},
		{"absolute gitdir", "gitdir: " + wtGit + "\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			wt := filepath.Join(base, c.name)
			writeTestFile(t, filepath.Join(wt, ".git"), c.content)

			got := Inspect(wt)
			if !got.Git {
				t.Fatalf("Inspect = %+v, want git", got)
			}
			if got.GitRoot != wt {
				t.Errorf("GitRoot = %q, want %q", got.GitRoot, wt)
			}
			if got.Branch != "wt-branch" {
				t.Errorf("Branch = %q, want wt-branch", got.Branch)
			}
			if got.Head != "fedcba9" {
				t.Errorf("Head = %q, want fedcba9", got.Head)
			}
		})
	}
}
