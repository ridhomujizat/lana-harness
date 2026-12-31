package livechat

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/workbench"
	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

// The dialog shows a path relative to the session folder while the transcript
// holds the absolute one. Both name the same file.
func TestResolveScreenToolPathReadsRelativePathFromSessionFolder(t *testing.T) {
	home := t.TempDir()
	oldHome := Home
	Home = func() (string, error) { return home, nil }
	t.Cleanup(func() { Home = oldHome })
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, folder, transcript, screen string
		wantCut                          bool
	}{
		{"relative inside", "/work/project", "/work/project/src/app.go", "src/app.go", false},
		{"dot relative", "/work/project", "/work/project/src/app.go", "./src/app.go", false},
		{"relative above the folder", "/work/project", "/work/other/notes.txt", "../other/notes.txt", false},
		{"below home", "/work/project", filepath.Join(home, "notes/a.txt"), "~/notes/a.txt", false},
		{"session folder is a symlink", link, filepath.Join(real, "src/app.go"), "src/app.go", false},
		{"other relative file", "/work/project", "/work/project/src/app.go", "src/apq.go", true},
		{"same name in another folder", "/work/project", "/work/project/src/app.go", "lib/app.go", true},
		{"same tail outside the folder", "/work/project", "/etc/src/app.go", "src/app.go", true},
		{"unknown session folder", "", "/work/project/src/app.go", "src/app.go", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := openToolPathTranscript(t, tc.transcript)
			path, cut, ok := resolveScreenToolPath(tr, tc.folder, "Write", tc.screen, "", false)
			if !ok || path != tc.transcript || cut != tc.wantCut {
				t.Fatalf("path = %q cut=%v ok=%v, want %q cut=%v", path, cut, ok, tc.transcript, tc.wantCut)
			}
			// Text that was cut off on the screen stays cut off.
			if _, cut, _ = resolveScreenToolPath(tr, tc.folder, "Write", tc.screen, "", true); !cut {
				t.Fatal("a cut-off screen was not kept cut off")
			}
		})
	}
}

// TestHubReadsRealClaudeRelativeEditDialog runs the captured Claude Code edit
// dialog through the hub, as captured (outside the folder) and with a path
// inside it.
func TestHubReadsRealClaudeRelativeEditDialog(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "claudechat", "testdata", "screens", "edit-outside.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ shown, file, base string }{
		{"../other/notes.txt", "/work/other/notes.txt", "notes.txt"},
		{"src/app.go", "/work/project/src/app.go", "app.go"},
	} {
		t.Run(tc.shown, func(t *testing.T) {
			trPath := filepath.Join(t.TempDir(), "transcript.jsonl")
			line := `{"type":"assistant","uuid":"a1","timestamp":"2026-12-31T10:00:00Z","cwd":"/work/project","message":{"id":"m1","role":"assistant","model":"m","content":[{"type":"tool_use","id":"toolu_1","name":"Edit","input":{"file_path":"` + tc.file + `","old_string":"hello","new_string":"bye"}}]}}` + "\n"
			if err := os.WriteFile(trPath, []byte(line), 0o600); err != nil {
				t.Fatal(err)
			}
			tr := claudechat.Open(trPath, "/work/project")
			if _, _, err := tr.Poll(); err != nil {
				t.Fatal(err)
			}
			text := strings.ReplaceAll(string(raw), "../other/notes.txt", tc.shown)
			text = strings.ReplaceAll(text, "edit to notes.txt", "edit to "+tc.base)
			hub := newHub(nil, "claude-pane")
			hub.agent = "claude"
			hub.transcript = tr
			hub.mirror = claudechat.NewMirror(120, 50)
			t.Cleanup(hub.mirror.Close)
			if _, err := hub.mirror.Write([]byte(strings.ReplaceAll(strings.TrimRight(text, "\n"), "\n", "\r\n"))); err != nil {
				t.Fatal(err)
			}
			hub.updateLive(workbench.Session{ID: "claude-pane", Agent: "claude", AgentState: "blocked", Dir: "/work/project", Cols: 120, Rows: 50})
			_, tool, path, _, cut := hub.ScreenAsk()
			if tool != "Edit" || path != tc.file || cut {
				t.Fatalf("ScreenAsk = tool %q path %q cut=%v, want Edit %q not cut off", tool, path, cut, tc.file)
			}
		})
	}
}
