package livechat

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/workbench/cmdchat"
)

func openToolPathTranscript(t *testing.T, toolPath string) Transcript {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "transcript.jsonl")
	body := `{"type":"session","version":3,"id":"s-path","timestamp":"2026-12-31T10:00:00Z","cwd":"/work/project"}` + "\n" +
		`{"type":"message","id":"m1","timestamp":"2026-12-31T10:00:01Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"c1","name":"write_file","input":{"content":"hello","file_path":"` + toolPath + `"}}]}}` + "\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	tr := cmdchat.Open(path, "/work/project")
	if _, _, err := tr.Poll(); err != nil {
		t.Fatal(err)
	}
	return tr
}

func TestResolveScreenToolPathComparesTranscriptStructuredPath(t *testing.T) {
	tr := openToolPathTranscript(t, "/work/project/hello.txt")

	path, cut, ok := resolveScreenToolPath(tr, "/work/project", "Write", "/work/project/hello.txt", "", false)
	if !ok || path != "/work/project/hello.txt" || cut {
		t.Fatalf("matching full path = %q cut=%v ok=%v, want transcript path and not cut", path, cut, ok)
	}
	// The screen shows a different path than the transcript: mark cut off.
	path, cut, ok = resolveScreenToolPath(tr, "/work/project", "Write", "/work/project/other.txt", "", false)
	if !ok || !cut {
		t.Fatalf("different full path = %q cut=%v ok=%v, want cut=true", path, cut, ok)
	}
	// A one-character difference is still a difference.
	_, cut, _ = resolveScreenToolPath(tr, "/work/project", "Write", "/work/project/hellp.txt", "", false)
	if !cut {
		t.Fatal("one-character path difference was not marked cut off")
	}
	// Bare name matching still resolves from the transcript.
	path, cut, ok = resolveScreenToolPath(tr, "/work/project", "Write", "hello.txt", "hello.txt", false)
	if !ok || path != "/work/project/hello.txt" || cut {
		t.Fatalf("matching bare path = %q cut=%v ok=%v", path, cut, ok)
	}
	// A bare name that differs from the transcript path is a mismatch and cut off.
	path, cut, ok = resolveScreenToolPath(tr, "/work/project", "Write", "other.txt", "other.txt", false)
	if !ok || path != "" || !cut {
		t.Fatalf("mismatched bare path = %q cut=%v ok=%v, want empty path and cut=true", path, cut, ok)
	}
	// No structured transcript path: the screen path stays as it was.
	empty := openToolPathTranscript(t, "/work/project/unrelated.txt")
	path, cut, ok = resolveScreenToolPath(empty, "/work/project", "Edit", "/work/project/hello.txt", "", false)
	if !ok || path != "/work/project/hello.txt" || cut {
		t.Fatalf("no matching transcript tool = %q cut=%v ok=%v, want screen path", path, cut, ok)
	}
}
