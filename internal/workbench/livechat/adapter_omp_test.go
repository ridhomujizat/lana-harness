package livechat

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/workbench"
)

func ompScreen(t *testing.T, name string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "ompchat", "testdata", "screens", name))
	if err != nil {
		t.Fatal(err)
	}
	text := strings.TrimSuffix(string(b), "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func writeOOMPFixtureSession(t *testing.T, sessions string) string {
	t.Helper()
	if err := os.MkdirAll(sessions, 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join("..", "ompchat", "testdata", "transcripts", "approval.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(sessions, "2026-12-29T16-39-25-306Z_55555555-6666-4777-8888-999999999999.jsonl")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestOMPAdapterRegistered(t *testing.T) {
	a, ok := AdapterFor("omp")
	if !ok || a.Agent() != "omp" || !Supported("omp") {
		t.Fatalf("AdapterFor(omp) = %+v, %v supported=%v", a, ok, Supported("omp"))
	}
	if _, ok := a.(AnswerKeyer); !ok {
		t.Fatal("omp adapter does not answer dialog options")
	}
	if _, ok := a.(ScreenModeler); !ok {
		t.Fatal("omp adapter does not read the screen model")
	}
	if got := ScreenModel("omp", ompScreen(t, "working.txt")); got != "DeepSeek V4.1 Flash Uncensored" {
		t.Fatalf("ScreenModel(omp) = %q", got)
	}
}

func TestOMPAdapterScreen(t *testing.T) {
	a, ok := AdapterFor("omp")
	if !ok {
		t.Fatal("omp adapter missing")
	}
	approval := a.Screen(ScreenContext{}, ompScreen(t, "approval.txt"))
	if approval.Dialog == nil || approval.Dialog.Kind != "permission" || !approval.ShowDialog {
		t.Fatalf("approval screen = %+v dialog=%+v", approval, approval.Dialog)
	}
	if approval.State != "" || approval.Status != "Writing and reading approval note" ||
		approval.Model != "DeepSeek V4.1 Flash Uncensored" || !approval.InputEmpty {
		t.Fatalf("approval screen = %+v", approval)
	}
	if key, ok := ThisOnce("omp", approval.Dialog); !ok || key != "1" {
		t.Fatalf("ThisOnce = %q %v, want 1 true", key, ok)
	}
	if !HasOptionAnswers("omp") {
		t.Fatal("HasOptionAnswers(omp) = false")
	}
	seqs, ok := AnswerKeys("omp", approval.Dialog, 2)
	if !ok || len(seqs) != 3 || string(seqs[0]) != "\x1b[B" || string(seqs[1]) != "\x1b[B" || string(seqs[2]) != "\r" {
		t.Fatalf("AnswerKeys(2) = %q %v", seqs, ok)
	}

	question := a.Screen(ScreenContext{}, ompScreen(t, "question.txt"))
	if question.Dialog == nil || question.Dialog.Kind != "question" || !question.ShowDialog || question.State != "" {
		t.Fatalf("question screen = %+v dialog=%+v", question, question.Dialog)
	}

	working := a.Screen(ScreenContext{}, ompScreen(t, "working.txt"))
	if working.State != "working" || working.Dialog != nil || working.Status != "Working…" ||
		working.Model != "DeepSeek V4.1 Flash Uncensored" {
		t.Fatalf("working screen = %+v", working)
	}

	idle := a.Screen(ScreenContext{}, ompScreen(t, "idle-start.txt"))
	if idle.State != "idle" || idle.Dialog != nil || !idle.InputEmpty {
		t.Fatalf("idle screen = %+v", idle)
	}
}

func TestOMPAdapterSnapshot(t *testing.T) {
	home := t.TempDir()
	sessions := filepath.Join(home, ".omp", "agent", "sessions", "--work--")
	path := writeOOMPFixtureSession(t, sessions)
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	created := time.Date(2026, 12, 29, 16, 39, 0, 0, time.UTC)
	up := Snapshot(workbench.Session{
		ID: "abc", Agent: "omp", Cwd: "/work", Created: created,
	}, home)
	if !up.Available || up.Agent != "omp" || up.Conversation == nil {
		t.Fatalf("snapshot = %+v", up)
	}
	if up.Conversation.ID != "55555555-6666-4777-8888-999999999999" {
		t.Fatalf("conversation = %+v", up.Conversation)
	}
	if !strings.HasPrefix(up.Conversation.Path, "~/.omp/agent/sessions/") {
		t.Fatalf("conversation path = %q", up.Conversation.Path)
	}
	if len(up.Items) != 4 || up.Meta == nil || up.Meta.Model != "fixture/deepseek-v4.1-flash-uncensored" {
		t.Fatalf("snapshot items=%d meta=%+v", len(up.Items), up.Meta)
	}

	// A named profile's account dir is searched instead of the default.
	profileAgent := filepath.Join(home, ".omp", "profiles", "work", "agent")
	profileSessions := filepath.Join(profileAgent, "sessions", "--profile--")
	profilePath := filepath.Join(profileSessions, "2026-12-29T16-39-25-306Z_55555555-6666-4777-8888-999999999999.jsonl")
	if err := os.MkdirAll(profileSessions, 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data = []byte(strings.Replace(string(data), `"cwd":"/work"`, `"cwd":"/profile"`, 1))
	if err := os.WriteFile(profilePath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	up = Snapshot(workbench.Session{
		ID: "abc", Agent: "omp", Cwd: "/profile", AgentConfigDir: profileAgent, Created: created,
	}, home)
	if !up.Available || up.Conversation == nil || !strings.Contains(up.Conversation.Path, ".omp/profiles/work/agent/sessions/") {
		t.Fatalf("profile snapshot = %+v conversation=%+v", up, up.Conversation)
	}

	// A working session whose transcript does not exist yet waits.
	waiting := Snapshot(workbench.Session{
		ID: "abc", Agent: "omp", Cwd: "/elsewhere", Created: created,
	}, home)
	if waiting.Available || waiting.Reason != "waiting" {
		t.Fatalf("waiting snapshot = %+v", waiting)
	}
}

func TestOMPProfileWithoutConfigDirHasChatView(t *testing.T) {
	home := t.TempDir()
	profileAgent := filepath.Join(home, ".omp", "profiles", "work", "agent")
	profileSessions := filepath.Join(profileAgent, "sessions", "--profile--")
	writeOOMPFixtureSession(t, profileSessions)
	created := time.Date(2026, 12, 29, 16, 39, 0, 0, time.UTC)

	// An OMP profile launch does not set AgentConfigDir; the chat view must
	// still find the profile's session instead of searching only ~/.omp/agent.
	up := Snapshot(workbench.Session{
		ID: "abc", Agent: "omp", Cwd: "/work", Created: created,
	}, home)
	if !up.Available || up.Conversation == nil {
		t.Fatalf("profile snapshot without AgentConfigDir = %+v", up)
	}
	if !strings.Contains(up.Conversation.Path, ".omp/profiles/work/agent/sessions/") {
		t.Fatalf("profile conversation path = %q, want the profile folder", up.Conversation.Path)
	}

	// A known conversation id also finds the profile file without AgentConfigDir.
	byID := Snapshot(workbench.Session{
		ID: "abc", Agent: "omp", Cwd: "/work",
		ConversationID: "55555555-6666-4777-8888-999999999999", Created: created,
	}, home)
	if byID.Conversation == nil || !strings.Contains(byID.Conversation.Path, ".omp/profiles/work/agent/sessions/") {
		t.Fatalf("profile by-id snapshot = %+v", byID)
	}
}
