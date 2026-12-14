package codexchat

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testCodexID = "01a27527-72a1-7c42-a542-f5c0a8e961e5"

// writeRollout writes a rollout file under sessions/<date>/ and returns its path.
func writeRollout(t *testing.T, home, date, name string) string {
	t.Helper()
	dir := filepath.Join(home, "sessions")
	for _, part := range strings.Split(date, "/") {
		dir = filepath.Join(dir, part)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("{\"type\":\"session_meta\"}\n"), 0o644); err != nil {
		t.Fatalf("write rollout: %v", err)
	}
	return path
}

func TestLocateNewestDate(t *testing.T) {
	home := t.TempDir()
	old := writeRollout(t, home, "2026/12/13", "rollout-2026-12-13T10-00-00-"+testCodexID+".jsonl")
	newest := writeRollout(t, home, "2026/12/14", "rollout-2026-12-14T15-24-09-"+testCodexID+".jsonl")

	got, ok := Locate(home, testCodexID)
	if !ok {
		t.Fatal("Locate: not found")
	}
	if got != newest {
		t.Errorf("Locate = %q, want newest %q (not %q)", got, newest, old)
	}
}

func TestLocateSkipsNewerUnrelatedDirs(t *testing.T) {
	home := t.TempDir()
	want := writeRollout(t, home, "2026/12/13", "rollout-2026-12-13T10-00-00-"+testCodexID+".jsonl")
	writeRollout(t, home, "2026/12/14", "rollout-2026-12-14T15-24-09-22222222-2222-2222-2222-222222222222.jsonl")

	got, ok := Locate(home, testCodexID)
	if !ok || got != want {
		t.Errorf("Locate = %q, %v; want %q", got, ok, want)
	}
}

func TestLocateMissingAndInvalid(t *testing.T) {
	home := t.TempDir()
	if _, ok := Locate(home, testCodexID); ok {
		t.Error("matched with no rollout")
	}
	if _, ok := Locate("", testCodexID); ok {
		t.Error("matched with no codex home")
	}
	for _, id := range []string{"not-a-uuid", "../../etc/passwd", "", "01a27527-72a1-7c42-a542-f5c0a8e961e"} {
		if _, ok := Locate(home, id); ok {
			t.Errorf("matched invalid id %q", id)
		}
	}
}

func TestValidID(t *testing.T) {
	for _, id := range []string{
		testCodexID,
		strings.ToUpper(testCodexID),
		"01234567-89ab-cdef-0123-456789abcdef",
	} {
		if !ValidID(id) {
			t.Errorf("ValidID(%q) = false", id)
		}
	}
	for _, id := range []string{
		"",
		"not-a-uuid",
		"01a27527-72a1-7c42-a542-f5c0a8e961e",
		"01a27527-72a1-7c42-a542-f5c0a8e961e55",
		"01a27527-72a1-7c42-a542-f5c0a8e961eg",
		"01a27527_72a1_7c42_a542_f5c0a8e961e5",
	} {
		if ValidID(id) {
			t.Errorf("ValidID(%q) = true", id)
		}
	}
}
