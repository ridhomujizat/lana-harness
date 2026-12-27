package agychat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	uuidA = "11111111-1111-1111-1111-111111111111"
	uuidB = "22222222-2222-2222-2222-222222222222"
	uuidC = "33333333-3333-3333-3333-333333333333"
)

// historyLine builds one history.jsonl line.
func historyLine(t *testing.T, display, workspace string, timestamp int64, conversationID string) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"display":        display,
		"timestamp":      timestamp,
		"workspace":      workspace,
		"conversationId": conversationID,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// writeHistory writes a history.jsonl under home and returns its directory.
func writeHistory(t *testing.T, home string, lines ...string) {
	t.Helper()
	dir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir history dir: %v", err)
	}
	content := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "history.jsonl"), []byte(content), 0o644); err != nil {
		t.Fatalf("write history: %v", err)
	}
}

func TestLocateFromHistoryNewest(t *testing.T) {
	home := t.TempDir()
	cwd := filepath.Join(home, "work")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	writeHistory(t, home,
		historyLine(t, "old", cwd, 1000, uuidA),
		historyLine(t, "other", "/elsewhere", 2000, uuidB),
		historyLine(t, "new", cwd, 3000, uuidC),
		historyLine(t, "bad id", cwd, 4000, "not-a-uuid"),
	)

	got, ok := LocateFromHistory(home, cwd, time.UnixMilli(2000))
	if !ok {
		t.Fatalf("LocateFromHistory: not found")
	}
	if want := TranscriptPath(home, uuidC); got != want {
		t.Errorf("path = %q, want %q", got, want)
	}

	if _, ok := LocateFromHistory(home, filepath.Join(home, "nope"), time.UnixMilli(2000)); ok {
		t.Errorf("matched a different workspace")
	}
	if _, ok := LocateFromHistory(home, cwd, time.UnixMilli(5000)); ok {
		t.Errorf("matched an entry older than since")
	}
}

func TestLocateFromHistorySkipsBadLines(t *testing.T) {
	home := t.TempDir()
	cwd := filepath.Join(home, "work")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	writeHistory(t, home,
		"this is not json",
		historyLine(t, "bad id", cwd, 5000, "not-a-uuid"),
		historyLine(t, "good", cwd, 6000, uuidA),
	)
	got, ok := LocateFromHistory(home, cwd, time.Time{})
	if !ok || got != TranscriptPath(home, uuidA) {
		t.Errorf("LocateFromHistory = %q, %v", got, ok)
	}
}

func TestLocateFromHistorySymlinkedCwd(t *testing.T) {
	home := t.TempDir()
	real := filepath.Join(home, "real")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlink: %v", err)
	}
	writeHistory(t, home, historyLine(t, "real", real, 1000, uuidA))

	got, ok := LocateFromHistory(home, link, time.UnixMilli(0))
	if !ok {
		t.Fatalf("LocateFromHistory: symlinked cwd not matched")
	}
	if want := TranscriptPath(home, uuidA); got != want {
		t.Errorf("path = %q, want %q", got, want)
	}
}

func TestLocateFromHistoryMissing(t *testing.T) {
	if _, ok := LocateFromHistory(t.TempDir(), "/work", time.Time{}); ok {
		t.Errorf("matched with no history.jsonl")
	}
	if _, ok := LocateFromHistory("", "/work", time.Time{}); ok {
		t.Errorf("matched with no home")
	}
}

func TestTranscriptPath(t *testing.T) {
	got := TranscriptPath("/h", uuidA)
	want := filepath.Join("/h", ".gemini", "antigravity-cli", "brain", uuidA,
		".system_generated", "logs", "transcript.jsonl")
	if got != want {
		t.Errorf("TranscriptPath = %q, want %q", got, want)
	}
	if TranscriptPath("", uuidA) != "" || TranscriptPath("/h", "") != "" {
		t.Errorf("TranscriptPath should be empty for missing inputs")
	}
}

func TestTranscriptPathPrefersFull(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".gemini", "antigravity-cli", "brain", uuidA,
		".system_generated", "logs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	plain := filepath.Join(dir, "transcript.jsonl")
	if err := os.WriteFile(plain, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := TranscriptPath(home, uuidA); got != plain {
		t.Errorf("TranscriptPath without full = %q, want %q", got, plain)
	}

	full := filepath.Join(dir, "transcript_full.jsonl")
	if err := os.WriteFile(full, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := TranscriptPath(home, uuidA); got != full {
		t.Errorf("TranscriptPath with full = %q, want %q", got, full)
	}

	// A directory named transcript_full.jsonl is not a regular file.
	dirHome := t.TempDir()
	dirFull := filepath.Join(dirHome, ".gemini", "antigravity-cli", "brain", uuidB,
		".system_generated", "logs", "transcript_full.jsonl")
	if err := os.MkdirAll(dirFull, 0o755); err != nil {
		t.Fatal(err)
	}
	wantPlain := filepath.Join(dirHome, ".gemini", "antigravity-cli", "brain", uuidB,
		".system_generated", "logs", "transcript.jsonl")
	if got := TranscriptPath(dirHome, uuidB); got != wantPlain {
		t.Errorf("TranscriptPath with directory full = %q, want %q", got, wantPlain)
	}
}

func TestValidID(t *testing.T) {
	for _, id := range []string{
		uuidA,
		strings.ToUpper(uuidB),
		"01234567-89ab-cdef-0123-456789abcdef",
	} {
		if !ValidID(id) {
			t.Errorf("ValidID(%q) = false", id)
		}
	}
	for _, id := range []string{
		"",
		"not-a-uuid",
		"11111111-1111-1111-1111-11111111111",
		"11111111-1111-1111-1111-1111111111111",
		"1111111g-1111-1111-1111-111111111111",
		"11111111_1111_1111_1111_111111111111",
	} {
		if ValidID(id) {
			t.Errorf("ValidID(%q) = true", id)
		}
	}
}
