package cmdchat

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	testIDA = "ec135693-c64a-414c-b384-8997fa6fdf98"
	testIDB = "498130f1-7982-456c-9f7f-b2affc0098b9"
	testIDC = "33333333-3333-4333-8333-333333333333"
)

func writeSessionFile(t *testing.T, path, id, cwd, ts string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"session","version":3,"id":"` + id + `","timestamp":"` + ts + `","cwd":"` + cwd + `"}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestValidID(t *testing.T) {
	for _, good := range []string{testIDA, strings.ToUpper(testIDB)} {
		if !ValidID(good) {
			t.Errorf("ValidID(%q) = false, want true", good)
		}
	}
	for _, bad := range []string{"", "not-a-uuid", testIDA + ".checkpoints", "../" + testIDA} {
		if ValidID(bad) {
			t.Errorf("ValidID(%q) = true, want false", bad)
		}
	}
}

func TestSlug(t *testing.T) {
	cases := []struct {
		dir  string
		want string
	}{
		{"", ""},
		{"/", "root"},
		{"///", "root"},
		{"/work/project", "work-project"},
		{"/Users/owner/Lana Projects/.lana-worktrees/lana-harness", "users-owner-lana-projects-lana-worktrees-lana-harness"},
		{"/srv/myProjectDir", "srv-my-project-dir"},
		{"/srv/café-über", "srv-cafe-ueber"},
		{"/srv/R&D", "srv-r-and-d"},
	}
	for _, tc := range cases {
		if got := Slug(tc.dir); got != tc.want {
			t.Errorf("Slug(%q) = %q, want %q", tc.dir, got, tc.want)
		}
	}
}

func TestFindTranscriptAndFindByID(t *testing.T) {
	home := t.TempDir()
	realWork := filepath.Join(home, "real-work")
	if err := os.MkdirAll(realWork, 0o755); err != nil {
		t.Fatal(err)
	}
	linkWork := filepath.Join(home, "link-work")
	if err := os.Symlink(realWork, linkWork); err != nil {
		t.Skipf("symlink: %v", err)
	}

	t0 := time.Date(2026, 12, 29, 16, 0, 0, 0, time.UTC)
	t1 := t0.Add(10 * time.Minute)
	t2 := t0.Add(20 * time.Minute)

	pathA := TranscriptPath(home, realWork, testIDA)
	pathB := TranscriptPath(home, realWork, testIDB)
	writeSessionFile(t, pathA, testIDA, realWork, t1.Format(time.RFC3339Nano))
	writeSessionFile(t, pathB, testIDB, realWork, t2.Format(time.RFC3339Nano))
	_ = os.Chtimes(pathA, t1, t1)
	_ = os.Chtimes(pathB, t2, t2)

	// Sidecar checkpoint files must never be mistaken for session transcripts.
	checkpoint := strings.TrimSuffix(pathB, ".jsonl") + ".checkpoints.jsonl"
	if err := os.WriteFile(checkpoint, []byte(`{"type":"session","id":"`+testIDB+`","cwd":"`+realWork+`"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(checkpoint, t2.Add(time.Minute), t2.Add(time.Minute))

	// Symlinked cwd resolves to the same project transcript.
	found, ok := FindTranscript(home, linkWork, t0.Add(15*time.Minute))
	if !ok {
		t.Fatal("FindTranscript via symlinked cwd: not found")
	}
	if found.ID != testIDB || found.Path != pathB || !found.Started.Equal(t2) {
		t.Fatalf("FindTranscript = %+v, want ID=%s Path=%s", found, testIDB, pathB)
	}

	// since after newest returns not found.
	if _, ok := FindTranscript(home, realWork, t2.Add(time.Second)); ok {
		t.Fatal("FindTranscript matched transcript older than since")
	}

	// Fallback scan finds a transcript stored under a non-standard project slug
	// by matching its session header cwd and id.
	otherCwd := filepath.Join(home, "custom-folder")
	if err := os.MkdirAll(otherCwd, 0o755); err != nil {
		t.Fatal(err)
	}
	customSlugPath := filepath.Join(ProjectsRoot(home), "legacy-slug-dir", testIDC+".jsonl")
	writeSessionFile(t, customSlugPath, testIDC, otherCwd, t2.Format(time.RFC3339Nano))
	_ = os.Chtimes(customSlugPath, t2, t2)

	found, ok = FindTranscript(home, otherCwd, t1)
	if !ok || found.ID != testIDC || found.Path != customSlugPath {
		t.Fatalf("fallback FindTranscript = %+v, %v", found, ok)
	}
	byID, ok := FindByID(home, otherCwd, testIDC)
	if !ok || byID.ID != testIDC || byID.Path != customSlugPath {
		t.Fatalf("fallback FindByID = %+v, %v", byID, ok)
	}
}

func TestLaunchAndResumeLine(t *testing.T) {
	if got := LaunchLine("", ""); got != "cmd --trust --skip-onboarding --no-auto-update" {
		t.Fatalf("LaunchLine default = %q", got)
	}
	got := LaunchLine("deepseek/deepseek-v4.1-flash", "ask")
	want := "cmd --trust --skip-onboarding --no-auto-update -m 'deepseek/deepseek-v4.1-flash' --permission-mode 'default'"
	if got != want {
		t.Fatalf("LaunchLine = %q, want %q", got, want)
	}
	if r := ResumeLine(testIDA, "opus", "accept-edits"); !strings.HasSuffix(r, "--permission-mode 'accept-edits' --resume '"+testIDA+"'") {
		t.Fatalf("ResumeLine(valid) = %q", r)
	}
	if r := ResumeLine("bad-id", "", "plan"); !strings.HasSuffix(r, "--permission-mode 'plan' --continue") {
		t.Fatalf("ResumeLine(invalid) = %q", r)
	}
}
