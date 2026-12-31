package livechat

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/workbench"
	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
	"github.com/ridhomujizat/lana-harness/internal/workbench/cmdchat"
)

func setupBareWriteHub(t *testing.T, screenTitle string) *Hub {
	t.Helper()
	dir := t.TempDir()
	trPath := filepath.Join(dir, "transcript.jsonl")
	body := strings.Join([]string{
		`{"type":"session","version":3,"id":"s-bare","timestamp":"2026-12-29T16:34:15.627Z","cwd":"/work/project"}`,
		`{"type":"message","id":"m1","timestamp":"2026-12-29T16:34:24.370Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"call_1","name":"write_file","input":{"content":"hello","file_path":"/work/project/hello.txt"}}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(trPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	tr := cmdchat.Open(trPath, "/work/project")
	if _, _, err := tr.Poll(); err != nil {
		t.Fatalf("transcript Poll: %v", err)
	}
	hub := newHub(nil, "bare-pane")
	hub.agent = "cmd"
	hub.transcript = tr
	mirror := claudechat.NewMirror(120, 20)
	screen := strings.Join([]string{
		strings.Repeat("─", 80),
		"Create File",
		"",
		screenTitle,
		"",
		"❯ 1. Yes",
		"  2. No, or tell Command Code what to do instead…",
		"↑/↓ navigate · enter select",
	}, "\n")
	if _, err := mirror.Write([]byte(strings.ReplaceAll(screen, "\n", "\r\n"))); err != nil {
		t.Fatalf("mirror Write: %v", err)
	}
	t.Cleanup(mirror.Close)
	hub.mirror = mirror
	hub.updateLive(workbench.Session{ID: "bare-pane", Agent: "cmd", AgentState: "blocked", Cols: 120, Rows: 20})
	return hub
}

func TestHubResolvesBareToolPathFromTranscript(t *testing.T) {
	hub := setupBareWriteHub(t, "Do you want to create hello.txt?")
	_, tool, path, _, cut := hub.ScreenAsk()
	if tool != "Write" || path != "/work/project/hello.txt" || cut {
		t.Fatalf("ScreenAsk = tool %q path %q cut=%v, want Write /work/project/hello.txt", tool, path, cut)
	}

	// When the transcript's path does not match the bare name on screen, the
	// path stays unknown so the ask is heavy.
	other := setupBareWriteHub(t, "Do you want to create other.txt?")
	_, tool, path, _, _ = other.ScreenAsk()
	if tool != "Write" || path != "" {
		t.Fatalf("mismatched ScreenAsk = tool %q path %q, want Write with unknown path", tool, path)
	}
}

func TestExtractShellToolCommandShapes(t *testing.T) {
	// Verify transcript shell extraction for claude, codex, agy, omp and dsh shapes.
	shapes := []struct {
		name  string
		input string
		want  string
	}{
		{"Bash", `{"command":"go test ./..."}`, "go test ./..."},
		{"Bash", `{"CommandLine":"git status"}`, "git status"},
		{"exec_command", `{"cmd":"cargo check","workdir":"/work/project"}`, "cargo check"},
		{"exec", `{"input":"await tools.exec_command({ cmd: \"pytest -q\" })"}`, "pytest -q"},
		{"bash", `{"command":"ls -la"}`, "ls -la"},
		{"shell_command", `{"command":"git","args":["diff","--stat"]}`, "git diff --stat"},
	}
	for _, sh := range shapes {
		got, _, ok := extractShellToolCommand(sh.name, []byte(sh.input))
		if !ok || got != sh.want {
			t.Fatalf("extractShellToolCommand(%q, %s) = %q, %v; want %q", sh.name, sh.input, got, ok, sh.want)
		}
	}
}
