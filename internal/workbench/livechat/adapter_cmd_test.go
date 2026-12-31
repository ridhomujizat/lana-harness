package livechat

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/workbench"
	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
	"github.com/ridhomujizat/lana-harness/internal/workbench/cmdchat"
)

const cmdTestID = "ec135693-c64a-414c-b384-8997fa6fdf98"

func writeCmdTranscriptFixture(t *testing.T, home, cwd, id, fixture string) string {
	t.Helper()
	raw := string(readFixture(t, filepath.Join("..", "cmdchat", "testdata", "transcripts", fixture)))
	raw = strings.ReplaceAll(raw, `"/work/project`, `"`+cwd)
	path := cmdchat.TranscriptPath(home, cwd, id)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCmdAdapterRegistered(t *testing.T) {
	if !Supported("cmd") {
		t.Fatal("Supported(\"cmd\") = false, want true")
	}
	adapter, ok := AdapterFor("cmd")
	if !ok || adapter.Agent() != "cmd" {
		t.Fatalf("AdapterFor(\"cmd\") = %v, %v", adapter, ok)
	}
	if !HasOptionAnswers("cmd") {
		t.Fatal("HasOptionAnswers(\"cmd\") = false, want true")
	}
}

func TestCmdSnapshotPageAndResuming(t *testing.T) {
	home := t.TempDir()
	cwd := filepath.Join(home, "work", "project")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	created := time.Now().Add(-time.Minute)
	writeCmdTranscriptFixture(t, home, cwd, cmdTestID, "transcript-basic.jsonl")

	sess := workbench.Session{
		ID:      "wb-cmd-1",
		Agent:   "cmd",
		Cwd:     cwd,
		Created: created,
	}
	snap := Snapshot(sess, home)
	if !snap.Available || snap.Agent != "cmd" || snap.Conversation == nil || snap.Conversation.ID != cmdTestID {
		t.Fatalf("Snapshot = %+v", snap)
	}
	if !strings.HasPrefix(snap.Conversation.Path, "~/.commandcode/projects/") {
		t.Errorf("Conversation.Path = %q, want ~ prefix", snap.Conversation.Path)
	}
	if len(snap.Items) != 8 {
		t.Fatalf("len(Items) = %d, want 8", len(snap.Items))
	}
	if snap.Meta == nil || snap.Meta.Model != "deepseek/deepseek-v4.1-flash" || snap.Meta.Effort != "max" {
		t.Errorf("Meta = %+v", snap.Meta)
	}

	page := Page(sess, home, "6f1bbbaa:0")
	if !page.Available || len(page.Items) != 5 {
		t.Fatalf("Page = %+v (len=%d), want 5 items before 6f1bbbaa:0", page, len(page.Items))
	}

	// Restored pane before cmd starts (Agent == "", ResumedAgent == "cmd").
	resuming := workbench.Session{
		ID:                "wb-cmd-1",
		Dir:               cwd,
		ResumedAgent:      "cmd",
		ConversationAgent: "cmd",
		ConversationID:    cmdTestID,
	}
	resSnap := Snapshot(resuming, home)
	if !resSnap.Available || resSnap.Agent != "cmd" || len(resSnap.Items) != 8 {
		t.Fatalf("Resuming Snapshot = %+v", resSnap)
	}
}

func TestCmdLiveHubScreenDialogsAndThisOnce(t *testing.T) {
	hub := newHub(nil, "cmd-pane")
	hub.agent = "cmd"
	mirror := claudechat.NewMirror(120, 40)
	defer mirror.Close()
	hub.mirror = mirror

	writeScreen := func(name string) []string {
		t.Helper()
		raw := readFixture(t, filepath.Join("..", "cmdchat", "testdata", "screens", name))
		_, _ = mirror.Write([]byte("\x1b[2J\x1b[H"))
		if _, err := mirror.Write([]byte(strings.ReplaceAll(string(raw), "\n", "\r\n"))); err != nil {
			t.Fatal(err)
		}
		return mirror.Lines()
	}

	// 1. Idle accept-edits screen populates mode, model, effort, version, input_empty.
	idleLines := writeScreen("idle-accept-edits.txt")
	hub.updateLive(workbench.Session{ID: "cmd-pane", Agent: "cmd", AgentState: "idle"})
	live := hub.CurrentLive()
	if live == nil {
		t.Fatal("live = nil")
	}
	if live.State != "idle" || live.Mode != "accept-edits" || live.Model != "deepseek-v4.1-flash-(latest)" ||
		live.Effort != "max" || !live.InputEmpty || live.Dialog != nil {
		t.Fatalf("idle live = %+v", live)
	}
	if got := ScreenModel("cmd", idleLines); got != "deepseek-v4.1-flash-(latest)" {
		t.Errorf("ScreenModel = %q", got)
	}

	// 2. Edit permission dialog preserves remembered mode while footer is hidden,
	// exposes the dialog, and ThisOnce picks "1" ("Yes"), never option 2.
	writeScreen("dialog-edit-permission.txt")
	hub.updateLive(workbench.Session{ID: "cmd-pane", Agent: "cmd", AgentState: "blocked"})
	live = hub.CurrentLive()
	if live == nil || live.Dialog == nil {
		t.Fatalf("blocked live = %+v, want open dialog", live)
	}
	if live.Mode != "accept-edits" {
		t.Errorf("remembered Mode = %q, want accept-edits", live.Mode)
	}
	if !hub.HasDialog() {
		t.Error("HasDialog = false, want true")
	}
	if key, ok := ThisOnce("cmd", live.Dialog); !ok || key != "1" {
		t.Errorf("ThisOnce(permission) = %q, %v, want 1, true", key, ok)
	}
	seqs, ok := AnswerKeys("cmd", live.Dialog, 2)
	if !ok || len(seqs) != 3 || string(seqs[2]) != "\r" {
		t.Errorf("AnswerKeys(option 2) = %q, %v", seqs, ok)
	}

	// 3. Question dialog is exposed and ThisOnce refuses it (questions require quotes/owner).
	writeScreen("dialog-question.txt")
	hub.updateLive(workbench.Session{ID: "cmd-pane", Agent: "cmd", AgentState: "blocked"})
	live = hub.CurrentLive()
	if live == nil || live.Dialog == nil || live.Dialog.Kind != "question" {
		t.Fatalf("question live = %+v", live)
	}
	if key, ok := ThisOnce("cmd", live.Dialog); ok || key != "" {
		t.Errorf("ThisOnce(question) = %q, %v, want empty, false", key, ok)
	}

	// 4. Working screen overrides state to "working" with status line.
	writeScreen("working-crafting.txt")
	hub.updateLive(workbench.Session{ID: "cmd-pane", Agent: "cmd", AgentState: "idle"})
	live = hub.CurrentLive()
	if live == nil || live.State != "working" || live.Status != "◇ Crafting…" {
		t.Fatalf("working live = %+v", live)
	}

	// 5. A shell dialog names its working directory, and ScreenAsk carries it.
	writeScreen("dialog-shell-working-dir.txt")
	hub.updateLive(workbench.Session{ID: "cmd-pane", Agent: "cmd", AgentState: "blocked"})
	command, toolName, path, workingDir, cutOff := hub.ScreenAsk()
	if command != "go test ./..." || toolName != "" || path != "" || workingDir != "/tmp/other-project" || cutOff {
		t.Fatalf("ScreenAsk = %q, %q, %q, %q, %v", command, toolName, path, workingDir, cutOff)
	}
}
