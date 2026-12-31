package livechat

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/workbench"
	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
	"github.com/ridhomujizat/lana-harness/internal/workbench/dshchat"
)

func writeDshJournal(t *testing.T, path string) {
	t.Helper()
	j, err := dshchat.OpenJournal(path)
	if err != nil {
		t.Fatalf("OpenJournal: %v", err)
	}
	defer func() { _ = j.Close() }()
	at := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC).Format(time.RFC3339Nano)
	records := []dshchat.Record{
		{Type: dshchat.RecordSession, SessionID: "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", Cwd: "/work/repo", Model: "deepseek-v4-flash", At: at},
		{Type: dshchat.RecordUser, ID: "u1", Text: "fix it", At: at},
		{Type: dshchat.RecordAssistant, ID: "m1", Text: "done", At: at},
		{Type: dshchat.RecordUsage, Used: 100, Size: 1000, At: at},
	}
	for _, rec := range records {
		if err := j.Write(rec); err != nil {
			t.Fatalf("Write: %v", err)
		}
	}
}

func TestDshAdapterRegistered(t *testing.T) {
	if !Supported("dsh") {
		t.Fatal("Supported(dsh) = false")
	}
	a, ok := AdapterFor("dsh")
	if !ok || a.Agent() != "dsh" {
		t.Fatalf("AdapterFor(dsh) = %v, %v", a, ok)
	}
	if HasOptionAnswers("dsh") {
		t.Fatal("dsh reports option answers, want plain keys")
	}
}

func TestDshLocateFromLabelAndOpen(t *testing.T) {
	journal := filepath.Join(t.TempDir(), "dsh.jsonl")
	writeDshJournal(t, journal)
	sess := workbench.Session{
		ID: "wbsess", Agent: "dsh", Cwd: "/other",
		Labels: map[string]string{DshJournalLabel: journal},
	}
	conv, ok := LocateDsh(sess, "/home")
	if !ok || conv.Path != journal {
		t.Fatalf("Locate = %+v, %v", conv, ok)
	}
	if conv.SessionID != "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee" || conv.Cwd != "/work/repo" {
		t.Fatalf("conv = %+v", conv)
	}
	if conv.Started.IsZero() {
		t.Fatal("conv.Started is zero")
	}

	snap := Snapshot(workbench.Session{
		ID: "wbsess", Agent: "dsh", Cwd: "/work/repo",
		Labels: map[string]string{DshJournalLabel: journal},
	}, "/home")
	if !snap.Available || snap.Reason != "" || snap.Agent != "dsh" || len(snap.Items) != 2 {
		t.Fatalf("Snapshot = %+v", snap)
	}
	if snap.Items[0].Kind != "user" || snap.Items[1].Kind != "assistant" {
		t.Fatalf("items = %+v", snap.Items)
	}
	if snap.Meta == nil || snap.Meta.Model != "deepseek-v4-flash" || snap.Meta.Context.Used != 100 {
		t.Fatalf("meta = %+v", snap.Meta)
	}

	adapter, ok := AdapterFor("dsh")
	if !ok {
		t.Fatal("no dsh adapter")
	}
	open := adapter.Open(conv.Path, conv.Cwd)
	if _, _, err := open.Poll(); err != nil {
		t.Fatalf("Poll: %v", err)
	}
	items, _ := open.Snapshot(10)
	if len(items) != 2 {
		t.Fatalf("reader items = %+v", items)
	}
}

func TestDshLocateFromCommandAndFallback(t *testing.T) {
	dir := t.TempDir()
	journal := filepath.Join(dir, "cmd.jsonl")
	writeDshJournal(t, journal)
	sess := workbench.Session{
		ID: "wbsess", Agent: "dsh",
		Command: []string{"lana", "workbench", "dsh", "--cwd", dir, "--journal", journal},
	}
	conv, ok := LocateDsh(sess, dir)
	if !ok || conv.Path != journal {
		t.Fatalf("command Locate = %+v, %v", conv, ok)
	}

	// ~/ in a label is expanded against the home passed in.
	tildeSess := workbench.Session{Agent: "dsh", Labels: map[string]string{DshJournalLabel: "~/j.jsonl"}}
	got := dshJournalPath(tildeSess, "/home/owner")
	if got != "/home/owner/j.jsonl" {
		t.Fatalf("tilde path = %q", got)
	}

	// The conventional fallback lives under LANA_HOME/workbench/dsh and waits
	// for the journal before answering available.
	home := t.TempDir()
	t.Setenv("LANA_HOME", home)
	fallback := filepath.Join(home, "workbench", "dsh", "wbfallback.jsonl")
	fallbackSess := workbench.Session{ID: "wbfallback", Agent: "dsh"}
	conv, ok = LocateDsh(fallbackSess, "")
	if !ok || conv.Path != "" {
		t.Fatalf("missing journal Locate = %+v, %v; want waiting", conv, ok)
	}
	if err := os.MkdirAll(filepath.Dir(fallback), 0o755); err != nil {
		t.Fatal(err)
	}
	writeDshJournal(t, fallback)
	conv, ok = LocateDsh(fallbackSess, "")
	if !ok || conv.Path != fallback {
		t.Fatalf("fallback Locate = %+v, %v", conv, ok)
	}

	// No journal path at all is not found.
	if _, ok := LocateDsh(workbench.Session{Agent: "dsh"}, ""); ok {
		t.Fatal("Locate with no journal path = true")
	}
}

func TestDshAdapterScreenAndThisOnce(t *testing.T) {
	a, _ := AdapterFor("dsh")
	idle := a.Screen(ScreenContext{}, []string{"you> hi", "[dsh] > "})
	if idle.State != "idle" || !idle.InputEmpty {
		t.Fatalf("idle screen = %+v", idle)
	}
	working := a.Screen(ScreenContext{}, []string{"[dsh] working"})
	if working.State != "working" {
		t.Fatalf("working screen = %+v", working)
	}
	exited := a.Screen(ScreenContext{}, []string{"[dsh] exited 0"})
	if exited.State != "exited" {
		t.Fatalf("exited screen = %+v", exited)
	}
	perm := a.Screen(ScreenContext{}, []string{
		"Permission requested: bash",
		"  input: ls",
		"  1. Allow once",
		"  2. Reject",
		"[dsh] permission wait",
	})
	if perm.Dialog == nil || !perm.ShowDialog || perm.Dialog.Kind != "permission" || len(perm.Dialog.Options) != 2 {
		t.Fatalf("permission screen = %+v (dialog %+v)", perm, perm.Dialog)
	}
	if key, ok := ThisOnce("dsh", perm.Dialog); !ok || key != "1" {
		t.Fatalf("ThisOnce = %q, %v", key, ok)
	}
	always := &claudechat.Dialog{Kind: "permission", Options: []claudechat.DialogOption{
		{Key: "1", Label: "Yes, always allow"},
		{Key: "2", Label: "Reject"},
	}}
	if key, ok := ThisOnce("dsh", always); ok {
		t.Fatalf("ThisOnce(always) = %q, want none", key)
	}
	if !strings.Contains(dshchat.Agent, "dsh") {
		t.Fatal("agent constant changed")
	}
}
