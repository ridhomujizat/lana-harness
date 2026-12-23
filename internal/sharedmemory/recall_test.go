package sharedmemory

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestProject(t *testing.T) {
	home, dir, ws, other := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	query := "cabang"
	check := func(workspace, reader, want string) {
		t.Helper()
		text, err := Recall(home, workspace, reader, query)
		if err != nil || strings.Contains(text, "private") || (want == "" && text != "") || (want != "" && !strings.Contains(text, want)) {
			t.Fatalf("got %q, %v want %q", text, err, want)
		}
	}
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check(ws, "codex", "")
	config, err := json.Marshal([]Project{{Directory: dir, Workspaces: []string{ws}, Readers: []string{"codex", "claude"}}})
	if err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(home, "shared-memory.json"), string(config))
	note := filepath.Join(dir, "branch.md")
	write(note, "---\ndescription: Use development\naliases: [cabang]\n---\nprivate")
	for _, name := range []string{"MEMORY.md", ".hidden.md", "ignored.txt"} {
		write(filepath.Join(dir, name), "---\ndescription: cabang private\n---\n")
	}
	write(filepath.Join(dir, "body.md"), "No header\ndescription: private cabang")
	write(filepath.Join(other, "private.md"), "---\ndescription: private cabang\n---\n")
	if err := os.Symlink(filepath.Join(other, "private.md"), filepath.Join(dir, "linked.md")); err != nil {
		t.Fatal(err)
	}
	check(ws, "codex", "Use development")
	check(ws, "claude", "Use development")
	check(ws, "agy", "")
	check(other, "codex", "")
	write(note, "---\ndescription: cabang: release\n---\nprivate")
	check(ws, "codex", "release")
	if err := os.Remove(note); err != nil {
		t.Fatal(err)
	}
	check(ws, "codex", "")
}

func TestBudget(t *testing.T) {
	var notes []Note
	for range 4 {
		notes = append(notes, Note{Name: "mermaid.md", Description: strings.Repeat("界", 500)})
	}
	if got := Render(Rank("nasi goreng", notes)); got != "" {
		t.Fatal(got)
	}
	got := Render(Rank("mermaid", notes))
	if !utf8.ValidString(got) || utf8.RuneCountInString(got) > 930 || strings.Count(got, "\n- ") != 3 {
		t.Fatal(got)
	}
}
