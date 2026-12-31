package agentcontrol

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
)

const overlapOwnerWords = "work in the original folder"

func overlapService(t *testing.T, root string) (*Service, *fakeCore, *fakeOwnerMessages, Caller) {
	t.Helper()
	wb := wbConfig([]string{root}, claudeRow("ask"))
	wb.MaxAgents = 10
	cfg := newFakeConfig()
	cfg.setAgent("coder", wb)
	owner := newFakeOwnerMessages()
	owner.add("ses_1", overlapOwnerWords, time.Now())
	coreClient := newFakeCore()
	svc, _ := testService(t, cfg, coreClient, owner, nil)
	return svc, coreClient, owner, Caller{Agent: "coder", Chat: "ses_1"}
}

func startInPlaceAt(t *testing.T, svc *Service, call Caller, name, folder string) Result {
	t.Helper()
	return mustStart(t, svc, call, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: name, Folder: folder,
		Assignment: "do it", InPlaceQuote: overlapOwnerWords,
	})
}

func TestOverlapNestedFoldersRefused(t *testing.T) {
	ctx := context.Background()
	for _, order := range []string{"repo then web", "web then repo"} {
		t.Run(order, func(t *testing.T) {
			root := t.TempDir()
			repo := filepath.Join(root, "repo")
			initGitRepo(t, repo)
			web := filepath.Join(repo, "web")
			if err := os.MkdirAll(web, 0o755); err != nil {
				t.Fatal(err)
			}
			svc, coreClient, _, call := overlapService(t, root)
			first, second := repo, web
			if order == "web then repo" {
				first, second = web, repo
			}
			startInPlaceAt(t, svc, call, "First", first)
			_, err := svc.Start(ctx, call, StartInput{
				Agent: core.WorkbenchAgentClaudeCode, Name: "Second", Folder: second,
				Assignment: "do it", InPlaceQuote: overlapOwnerWords,
			})
			wantRefusal(t, err, CodeFolderBusy)
			if got := len(coreClient.createCalls()); got != 1 {
				t.Fatalf("Create calls = %d, want 1", got)
			}
		})
	}
}

func TestOverlapSameGitCheckoutDisjointFolders(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	initGitRepo(t, repo)
	for _, name := range []string{"a", "b"} {
		if err := os.MkdirAll(filepath.Join(repo, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	svc, coreClient, _, call := overlapService(t, root)
	startInPlaceAt(t, svc, call, "A", filepath.Join(repo, "a"))
	_, err := svc.Start(context.Background(), call, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "B", Folder: filepath.Join(repo, "b"),
		Assignment: "do it", InPlaceQuote: overlapOwnerWords,
	})
	wantRefusal(t, err, CodeFolderBusy)
	if got := len(coreClient.createCalls()); got != 1 {
		t.Fatalf("Create calls = %d, want 1", got)
	}
}

func TestOverlapWorktreeStartsDoNotOverlap(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	initGitRepo(t, repo)
	svc, _, _, call := overlapService(t, root)
	startInPlaceAt(t, svc, call, "In place", repo)
	res := mustStart(t, svc, call, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Worktree", Folder: repo,
		Assignment: "do it",
	})
	if !res.Worktree {
		t.Fatal("second start without in-place quote did not use a worktree")
	}
}

func TestOverlapResumeAfterAnotherStarted(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	folder := filepath.Join(root, "plain")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	svc, coreClient, _, call := overlapService(t, root)
	a := startInPlaceAt(t, svc, call, "A", folder)
	if _, err := svc.Stop(ctx, call, a.ID); err != nil {
		t.Fatalf("Stop A: %v", err)
	}
	b := startInPlaceAt(t, svc, call, "B", folder)
	before := len(coreClient.createCalls())
	_, err := svc.Resume(ctx, call, a.ID)
	wantRefusal(t, err, CodeFolderBusy)
	if got := len(coreClient.createCalls()); got != before {
		t.Fatalf("Resume created a session despite overlap: calls=%d want %d", got, before)
	}
	detail, err := svc.Read(ctx, call, a.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if detail.State != StateStopped {
		t.Fatalf("A state = %q, want stopped after refused resume", detail.State)
	}
	if b.State == "" {
		t.Fatal("B record lost")
	}
}

func TestOverlapSendToDoneAgentRefusedAndPanelWakeShowsOverlap(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	folder := filepath.Join(root, "plain")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	svc, coreClient, _, call := overlapService(t, root)
	a := startInPlaceAt(t, svc, call, "Done A", folder)
	if err := svc.MarkDone(a.ID); err != nil {
		t.Fatalf("MarkDone A: %v", err)
	}
	b := startInPlaceAt(t, svc, call, "Active B", folder)

	before := len(coreClient.sayCalls())
	_, err := svc.Send(ctx, call, a.ID, SendInput{Text: "wake up"})
	wantRefusal(t, err, CodeFolderBusy)
	if !strings.Contains(err.Error(), "Active B") {
		t.Fatalf("busy refusal %q does not name the other agent", err.Error())
	}
	if got := len(coreClient.sayCalls()); got != before {
		t.Fatalf("Say calls after refused send to Done agent = %d, want %d", got, before)
	}
	detail, err := svc.Read(ctx, call, a.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if detail.State != StateDone {
		t.Fatalf("A state after refused send = %q, want done", detail.State)
	}

	// The owner wakes the Done agent from the panel or terminal: do not block;
	// keep it Working and show the overlap in its item.
	notices := NewNotices(svc, NoticesOptions{Now: svc.now})
	coreClient.setScreen(a.WorkbenchSession, PaneScreen{
		State: StateWorking, Status: "Working…", Lines: []string{"working on new message"},
	})
	if !notices.reviveDone(ctx, a.ID, a.WorkbenchSession) {
		t.Fatal("reviveDone returned false for a working Done agent")
	}
	detail, err = svc.Read(ctx, call, a.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if detail.State != StateWorking {
		t.Fatalf("A state after panel wake = %q, want working", detail.State)
	}
	if !strings.Contains(detail.Error, "Active B") || !strings.Contains(strings.ToLower(detail.Error), "work") {
		t.Fatalf("A error after panel wake = %q, want the overlap shown to the owner", detail.Error)
	}
	if b.State == "" {
		t.Fatal("B record lost")
	}
}

func TestOverlapPlainFolderNestedAndSymlink(t *testing.T) {
	root := t.TempDir()
	plain := filepath.Join(root, "plain")
	sub := filepath.Join(plain, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "plain-link")
	if err := os.Symlink(plain, link); err != nil {
		t.Fatal(err)
	}
	svc, _, _, call := overlapService(t, root)
	startInPlaceAt(t, svc, call, "Plain", plain)
	_, err := svc.Start(context.Background(), call, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Nested", Folder: sub,
		Assignment: "do it", InPlaceQuote: overlapOwnerWords,
	})
	wantRefusal(t, err, CodeFolderBusy)
	_, err = svc.Start(context.Background(), call, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Symlink", Folder: link,
		Assignment: "do it", InPlaceQuote: overlapOwnerWords,
	})
	wantRefusal(t, err, CodeFolderBusy)
}

func TestOverlapSymlinkToRepo(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	initGitRepo(t, repo)
	link := filepath.Join(root, "repo-link")
	if err := os.Symlink(repo, link); err != nil {
		t.Fatal(err)
	}
	svc, _, _, call := overlapService(t, root)
	startInPlaceAt(t, svc, call, "Real", repo)
	_, err := svc.Start(context.Background(), call, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Link", Folder: link,
		Assignment: "do it", InPlaceQuote: overlapOwnerWords,
	})
	wantRefusal(t, err, CodeFolderBusy)
}

func TestOverlapTwoConcurrentInPlaceStartsOneWins(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, "plain")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	svc, coreClient, _, call := overlapService(t, root)
	ctx := context.Background()
	type result struct {
		res Result
		err error
	}
	results := make([]result, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i].res, results[i].err = svc.Start(ctx, call, StartInput{
				Agent: core.WorkbenchAgentClaudeCode, Name: "Concurrent", Folder: folder,
				Assignment: "do it", InPlaceQuote: overlapOwnerWords,
			})
		}()
	}
	wg.Wait()
	okCount := 0
	busyCount := 0
	for _, r := range results {
		switch {
		case r.err == nil:
			okCount++
		case RefusalCode(r.err) == CodeFolderBusy:
			busyCount++
		default:
			t.Fatalf("unexpected concurrent result: %+v err=%v", r.res, r.err)
		}
	}
	if okCount != 1 || busyCount != 1 {
		t.Fatalf("concurrent starts: ok=%d busy=%d, want 1 and 1", okCount, busyCount)
	}
	if got := len(coreClient.createCalls()); got != 1 {
		t.Fatalf("sessions created = %d, want 1", got)
	}
}
