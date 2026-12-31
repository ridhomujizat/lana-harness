package ompchat

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeFixtureSession(t *testing.T, sessions, name, fixture string) string {
	t.Helper()
	if err := os.MkdirAll(sessions, 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join("testdata", "transcripts", fixture))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(sessions, name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestValidID(t *testing.T) {
	if !ValidID("55555555-6666-4777-8888-999999999999") {
		t.Fatal("lowercase UUID invalid")
	}
	for _, id := range []string{"", "55555555", "55555555-6666-4777-8888-99999999999G",
		"55555555-6666-4777-8888-999999999999x", "../x", "55555555-6666-4777-8888-999999999999\n"} {
		if ValidID(id) {
			t.Errorf("ValidID(%q) = true, want false", id)
		}
	}
}

func TestLocateByID(t *testing.T) {
	home := t.TempDir()
	sessions := filepath.Join(home, ".omp", "agent", "sessions", "--work--")
	const id = "55555555-6666-4777-8888-999999999999"
	path := writeFixtureSession(t, sessions, "2026-12-29T16-39-25-306Z_"+id+".jsonl", "approval.jsonl")

	loc, ok := LocateByID("", home, id)
	if !ok {
		t.Fatal("LocateByID = false")
	}
	if loc.Path != path || loc.ID != id || loc.Cwd != "/work" ||
		loc.AgentDir != filepath.Join(home, ".omp", "agent") {
		t.Fatalf("loc = %+v", loc)
	}
	wantStart := time.Date(2026, 12, 29, 16, 39, 25, 306000000, time.UTC)
	if !loc.Started.Equal(wantStart) {
		t.Fatalf("started = %v, want %v", loc.Started, wantStart)
	}
	if _, ok := LocateByID("", home, "33333333-4444-4555-8666-777777777777"); ok {
		t.Fatal("LocateByID found a missing session")
	}
}

func TestLocateByIDProfileConfigDir(t *testing.T) {
	home := t.TempDir()
	const id = "55555555-6666-4777-8888-999999999999"
	// Default account has a session with the same id, but a named profile must
	// only read its own agent dir.
	writeFixtureSession(t, filepath.Join(home, ".omp", "agent", "sessions", "--work--"),
		"2026-12-29T16-39-25-306Z_"+id+".jsonl", "approval.jsonl")
	profileRoot := filepath.Join(home, ".omp", "profiles", "work")
	if _, ok := LocateByID(profileRoot, home, id); ok {
		t.Fatal("profile lookup read the default account's session")
	}
	profileAgent := filepath.Join(profileRoot, "agent")
	path := writeFixtureSession(t, filepath.Join(profileAgent, "sessions", "--work--"),
		"2026-12-29T16-39-25-306Z_"+id+".jsonl", "approval.jsonl")
	for _, configDir := range []string{profileAgent, profileRoot} {
		loc, ok := LocateByID(configDir, home, id)
		if !ok || loc.Path != path || loc.AgentDir != profileAgent {
			t.Fatalf("LocateByID(%q) = %+v, %v", configDir, loc, ok)
		}
	}
}

func TestLocateInFolderPicksNewestMatch(t *testing.T) {
	home := t.TempDir()
	base := filepath.Join(home, ".omp", "agent", "sessions")
	writeFixtureSession(t, filepath.Join(base, "--work--"),
		"2026-12-29T16-36-06-566Z_33333333-4444-4555-8666-777777777777.jsonl", "question.jsonl")
	writeFixtureSession(t, filepath.Join(base, "--other--"),
		"2026-12-29T16-45-00-000Z_99999999-8888-4777-8666-555555555555.jsonl", "approval.jsonl")
	path := writeFixtureSession(t, filepath.Join(base, "--work--"),
		"2026-12-29T16-42-07-755Z_66666666-7777-4888-8999-aaaaaaaaaaaa.jsonl", "tools.jsonl")
	// Give the other folder's file the newest mtime but a different header cwd.
	other := filepath.Join(base, "--other--", "2026-12-29T16-45-00-000Z_99999999-8888-4777-8666-555555555555.jsonl")
	data, err := os.ReadFile(other)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte(strings.Replace(string(data), `"cwd":"/work"`, `"cwd":"/other"`, 1)), 0o644); err != nil {
		t.Fatal(err)
	}

	loc, ok := LocateInFolder("", home, "/work", time.Time{})
	if !ok || loc.Path != path || loc.ID != "66666666-7777-4888-8999-aaaaaaaaaaaa" {
		t.Fatalf("LocateInFolder = %+v, %v; want %s", loc, ok, path)
	}
	since := time.Date(2026, 12, 29, 16, 40, 0, 0, time.UTC)
	loc, ok = LocateInFolder("", home, "/work", since)
	if !ok || loc.ID != "66666666-7777-4888-8999-aaaaaaaaaaaa" {
		t.Fatalf("LocateInFolder(since) = %+v, %v", loc, ok)
	}
	late := time.Date(2026, 12, 29, 16, 45, 0, 0, time.UTC)
	if _, ok := LocateInFolder("", home, "/work", late); ok {
		t.Fatal("LocateInFolder picked a session older than since")
	}
	if _, ok := LocateInFolder("", home, "", time.Time{}); ok {
		t.Fatal("LocateInFolder with empty cwd = true")
	}
}

func TestReadHeaderMalformedAndMissing(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.jsonl")
	if err := os.WriteFile(bad, []byte("not json\n{\"type\":\"title\",\"title\":\"x\"}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadHeader(bad); ok {
		t.Fatal("ReadHeader(bad) = true")
	}
	if _, ok := ReadHeader(filepath.Join(dir, "missing.jsonl")); ok {
		t.Fatal("ReadHeader(missing) = true")
	}
}

func TestSessionDirsHonorOmpEnv(t *testing.T) {
	home := t.TempDir()
	agentDir := filepath.Join(home, "custom-agent")
	sessions := filepath.Join(home, "custom-sessions")
	t.Setenv("PI_CODING_AGENT_DIR", agentDir)
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", sessions)
	dirs := SessionDirs("", "/owner/home")
	if len(dirs) != 1 || dirs[0].AgentDir != agentDir || dirs[0].Sessions != sessions {
		t.Fatalf("SessionDirs = %+v, want agent %q sessions %q", dirs, agentDir, sessions)
	}
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")
	dirs = SessionDirs("", "/owner/home")
	if len(dirs) != 1 || dirs[0].Sessions != filepath.Join(agentDir, "sessions") {
		t.Fatalf("SessionDirs without session dir = %+v", dirs)
	}
}
