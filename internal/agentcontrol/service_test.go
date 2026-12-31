package agentcontrol

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/workbench"
)

func resolvedPath(t *testing.T, p string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatalf("EvalSymlinks(%s): %v", p, err)
	}
	return resolved
}

func TestStartRefusesAgent(t *testing.T) {
	coreClient := newFakeCore()
	cfg := newFakeConfig()
	folder := t.TempDir()
	cfg.setAgent("coder", wbConfig([]string{folder}, claudeRow("ask")))
	cfg.setAgent("off", &core.WorkbenchConfig{
		Enabled: false, MaxAgents: 3, Answers: core.WorkbenchAnswersLight,
		Folders: []string{folder}, Agents: []core.WorkbenchAgentConfig{claudeRow("ask")},
	})
	svc, _ := testService(t, cfg, coreClient, newFakeOwnerMessages(), nil)
	ctx := context.Background()
	call := Caller{Agent: "coder", Chat: "ses_1"}

	_, err := svc.Start(ctx, call, StartInput{
		Agent: core.WorkbenchAgentCodex, Name: "Bad tool", Folder: folder, Assignment: "do it",
	})
	wantRefusal(t, err, CodeAgentNotAllowed)
	if !strings.Contains(err.Error(), "codex") {
		t.Fatalf("refusal message %q does not name the coding agent", err.Error())
	}
	if got := len(coreClient.createCalls()); got != 0 {
		t.Fatalf("sessions created = %d, want 0", got)
	}

	_, err = svc.Start(ctx, Caller{Agent: "off", Chat: "ses_2"}, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Off", Folder: folder, Assignment: "do it",
	})
	wantRefusal(t, err, CodeWorkbenchOff)
}

func TestStartRefusesFolderAndSymlink(t *testing.T) {
	root := t.TempDir()
	allowed := filepath.Join(root, "allowed")
	proj := filepath.Join(allowed, "proj")
	outside := filepath.Join(root, "outside")
	for _, dir := range []string{proj, outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	escape := filepath.Join(allowed, "escape")
	if err := os.Symlink(outside, escape); err != nil {
		t.Fatal(err)
	}
	insideLink := filepath.Join(allowed, "inside-link")
	if err := os.Symlink(proj, insideLink); err != nil {
		t.Fatal(err)
	}

	cfg := newFakeConfig()
	cfg.setAgent("coder", wbConfig([]string{allowed}, claudeRow("ask")))
	owner := newFakeOwnerMessages()
	owner.add("ses_1", "work in the original folder please", time.Now())
	coreClient := newFakeCore()
	svc, _ := testService(t, cfg, coreClient, owner, nil)
	ctx := context.Background()
	call := Caller{Agent: "coder", Chat: "ses_1"}

	_, err := svc.Start(ctx, call, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Outside", Folder: outside,
		Assignment: "do it", InPlaceQuote: "work in the original folder",
	})
	wantRefusal(t, err, CodeFolderNotAllowed)

	_, err = svc.Start(ctx, call, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Symlink escape", Folder: escape,
		Assignment: "do it", InPlaceQuote: "work in the original folder",
	})
	wantRefusal(t, err, CodeFolderNotAllowed)
	if got := len(coreClient.createCalls()); got != 0 {
		t.Fatalf("sessions created = %d, want 0", got)
	}

	// A symlink that stays inside the allowed folder resolves to the allowed
	// real folder and is accepted.
	res := mustStart(t, svc, call, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Symlink inside", Folder: insideLink,
		Assignment: "do it", InPlaceQuote: "work in the original folder",
	})
	want := resolvedPath(t, proj)
	if res.Folder != want {
		t.Fatalf("Folder = %q, want resolved %q", res.Folder, want)
	}
	calls := coreClient.createCalls()
	if len(calls) != 1 || calls[0].Dir != want {
		t.Fatalf("Create Dir = %q, want %q", func() string {
			if len(calls) == 0 {
				return ""
			}
			return calls[0].Dir
		}(), want)
	}
}

func TestLimitAtStartAndSend(t *testing.T) {
	root := t.TempDir()
	dirA := filepath.Join(root, "a")
	dirB := filepath.Join(root, "b")
	for _, dir := range []string{dirA, dirB} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	wb := wbConfig([]string{root}, claudeRow("ask"))
	wb.MaxAgents = 1
	cfg := newFakeConfig()
	cfg.setAgent("coder", wb)
	owner := newFakeOwnerMessages()
	owner.add("ses_1", "work in the original folder", time.Now())
	owner.add("ses_2", "work in the original folder", time.Now())
	coreClient := newFakeCore()
	svc, _ := testService(t, cfg, coreClient, owner, nil)
	ctx := context.Background()
	caller1 := Caller{Agent: "coder", Chat: "ses_1"}
	caller2 := Caller{Agent: "coder", Chat: "ses_2"}

	a := mustStart(t, svc, caller1, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Agent A", Folder: dirA,
		Assignment: "first", InPlaceQuote: "work in the original folder",
	})

	_, err := svc.Start(ctx, caller2, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Agent B", Folder: dirB,
		Assignment: "second", InPlaceQuote: "work in the original folder",
	})
	wantRefusal(t, err, CodeLimitReached)
	if !strings.Contains(err.Error(), "1 of 1") || !strings.Contains(err.Error(), "Agent A") {
		t.Fatalf("limit message = %q", err.Error())
	}

	if err := svc.MarkDone(a.ID); err != nil {
		t.Fatal(err)
	}
	b := mustStart(t, svc, caller2, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Agent B", Folder: dirB,
		Assignment: "second", InPlaceQuote: "work in the original folder",
	})

	// Sending to the idle Agent A would wake it and exceed the limit.
	_, err = svc.Send(ctx, caller1, a.ID, SendInput{Text: "continue"})
	wantRefusal(t, err, CodeLimitReached)
	if !strings.Contains(err.Error(), "Agent B") {
		t.Fatalf("limit message = %q, want Agent B named", err.Error())
	}
	before := len(coreClient.sayCalls())

	// Sending to the already active Agent B does not add an active agent.
	if _, err := svc.Send(ctx, caller2, b.ID, SendInput{Text: "keep going"}); err != nil {
		t.Fatalf("Send to active: %v", err)
	}
	if got := len(coreClient.sayCalls()); got != before+1 {
		t.Fatalf("say calls after active send = %d, want %d", got, before+1)
	}

	// After B is done too, A can wake again.
	if err := svc.MarkDone(b.ID); err != nil {
		t.Fatal(err)
	}
	res, err := svc.Send(ctx, caller1, a.ID, SendInput{Text: "wake up"})
	if err != nil {
		t.Fatalf("Send after freeing a place: %v", err)
	}
	if res.State != StateWorking || res.EndedAt != nil {
		t.Fatalf("woken item = %+v", res.Item)
	}
	says := coreClient.sayCalls()
	if says[len(says)-1].Text != "wake up" {
		t.Fatalf("last say = %q, want wake up", says[len(says)-1].Text)
	}
}

func TestCannotReachOtherSessions(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, "proj")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := newFakeConfig()
	cfg.setAgent("alice", wbConfig([]string{root}, claudeRow("ask")))
	cfg.setAgent("bob", wbConfig([]string{root}, claudeRow("ask")))
	owner := newFakeOwnerMessages()
	owner.add("ses_a", "work in the original folder", time.Now())
	coreClient := newFakeCore()
	svc, _ := testService(t, cfg, coreClient, owner, nil)
	ctx := context.Background()

	alice := Caller{Agent: "alice", Chat: "ses_a"}
	bob := Caller{Agent: "bob", Chat: "ses_b"}
	a := mustStart(t, svc, alice, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Alice agent", Folder: folder,
		Assignment: "work", InPlaceQuote: "work in the original folder",
	})

	list, err := svc.List(ctx, bob)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 0 {
		t.Fatalf("bob sees %d items, want 0", len(list.Items))
	}
	_, err = svc.Read(ctx, bob, a.ID, 20)
	wantRefusal(t, err, CodeNotFound)
	_, err = svc.Send(ctx, bob, a.ID, SendInput{Text: "steer"})
	wantRefusal(t, err, CodeNotFound)
	_, err = svc.Answer(ctx, bob, a.ID, AnswerInput{AskID: "ask_x", Option: "1"})
	wantRefusal(t, err, CodeNotFound)
	_, err = svc.Stop(ctx, bob, a.ID)
	wantRefusal(t, err, CodeNotFound)
	_, err = svc.Resume(ctx, bob, a.ID)
	wantRefusal(t, err, CodeNotFound)

	_, unknownErr := svc.Read(ctx, bob, "ca_missing", 20)
	wantRefusal(t, unknownErr, CodeNotFound)
	if !strings.Contains(err.Error(), "was not found") || !strings.Contains(unknownErr.Error(), "was not found") {
		t.Fatalf("errors do not share the not-found answer: %v / %v", err, unknownErr)
	}

	detail, err := svc.Read(ctx, alice, a.ID, 20)
	if err != nil {
		t.Fatalf("alice Read own agent: %v", err)
	}
	if detail.ID != a.ID {
		t.Fatalf("detail id = %q, want %q", detail.ID, a.ID)
	}
}

func TestCopiedLabelsGiveNoAccess(t *testing.T) {
	root := t.TempDir()
	dirA := filepath.Join(root, "a")
	dirB := filepath.Join(root, "b")
	for _, dir := range []string{dirA, dirB} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg := newFakeConfig()
	cfg.setAgent("alice", wbConfig([]string{root}, claudeRow("ask")))
	cfg.setAgent("bob", wbConfig([]string{root}, claudeRow("ask")))
	owner := newFakeOwnerMessages()
	owner.add("ses_a", "work in the original folder", time.Now())
	owner.add("ses_b", "work in the original folder", time.Now())
	coreClient := newFakeCore()
	svc, _ := testService(t, cfg, coreClient, owner, nil)
	ctx := context.Background()
	alice := Caller{Agent: "alice", Chat: "ses_a"}
	bob := Caller{Agent: "bob", Chat: "ses_b"}

	a := mustStart(t, svc, alice, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Alice agent", Folder: dirA,
		Assignment: "work", InPlaceQuote: "work in the original folder",
	})
	b := mustStart(t, svc, bob, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Bob agent", Folder: dirB,
		Assignment: "work", InPlaceQuote: "work in the original folder",
	})

	// Copy Alice's labels onto Bob's Workbench session: labels prove nothing.
	coreClient.setSession(b.WorkbenchSession, func(s *workbench.Session) {
		s.Labels = map[string]string{
			"lana.agent":        "alice",
			"lana.coding_agent": a.ID,
		}
	})
	for _, action := range []func() error{
		func() error { _, err := svc.Read(ctx, alice, b.ID, 20); return err },
		func() error { _, err := svc.Send(ctx, alice, b.ID, SendInput{Text: "steer"}); return err },
		func() error { _, err := svc.Stop(ctx, alice, b.ID); return err },
		func() error {
			_, err := svc.Answer(ctx, alice, b.ID, AnswerInput{AskID: "ask_x", Option: "1"})
			return err
		},
	} {
		wantRefusal(t, action(), CodeNotFound)
	}

	// A rogue session with copied labels and no record is unreachable too.
	rogue := coreClient.injectSession(workbench.Session{
		State: "working", Agent: "claude",
		Labels: map[string]string{"lana.agent": "alice", "lana.coding_agent": a.ID},
	})
	_, err := svc.Read(ctx, alice, rogue, 20)
	wantRefusal(t, err, CodeNotFound)
	_, err = svc.Read(ctx, alice, b.WorkbenchSession, 20)
	wantRefusal(t, err, CodeNotFound)

	// Bob still reaches his own agent; the copied labels changed nothing.
	if _, err := svc.Read(ctx, bob, b.ID, 20); err != nil {
		t.Fatalf("bob Read own agent: %v", err)
	}
}

func TestParallelStartsGetOwnWorktrees(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	initGitRepo(t, repo)
	if err := os.WriteFile(filepath.Join(repo, "dirty.txt"), []byte("untracked\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := newFakeConfig()
	cfg.setAgent("coder", wbConfig([]string{root}, claudeRow("ask")))
	owner := newFakeOwnerMessages()
	coreClient := newFakeCore()
	svc, _ := testService(t, cfg, coreClient, owner, nil)
	ctx := context.Background()
	call := Caller{Agent: "coder", Chat: "ses_1"}

	names := []string{"One Task", "Two Task"}
	results := make([]Result, len(names))
	errs := make([]error, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		i, name := i, name
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = svc.Start(ctx, call, StartInput{
				Agent: core.WorkbenchAgentClaudeCode, Name: name, Folder: repo, Assignment: "do it",
			})
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("parallel Start %d: %v", i, err)
		}
	}
	if !results[0].Worktree || !results[1].Worktree {
		t.Fatalf("worktree flags = %v, %v", results[0].Worktree, results[1].Worktree)
	}
	if results[0].Folder == results[1].Folder {
		t.Fatalf("both starts share folder %q", results[0].Folder)
	}
	if results[0].Branch == "" || results[1].Branch == "" || results[0].Branch == results[1].Branch {
		t.Fatalf("branches = %q, %q; want two distinct branches", results[0].Branch, results[1].Branch)
	}
	for i, res := range results {
		if _, err := os.Stat(res.Folder); err != nil {
			t.Fatalf("worktree %d folder %q: %v", i, res.Folder, err)
		}
		if _, err := os.Stat(filepath.Join(res.Folder, "committed.txt")); err != nil {
			t.Fatalf("worktree %d is missing the committed file: %v", i, err)
		}
		if _, err := os.Stat(filepath.Join(res.Folder, "dirty.txt")); err == nil {
			t.Fatalf("worktree %d includes the uncommitted file of the original folder", i)
		}
		runGitT(t, repo, "rev-parse", "--verify", "refs/heads/"+res.Branch)
		if len(res.Notes) == 0 || !strings.Contains(strings.Join(res.Notes, " "), "uncommitted") {
			t.Fatalf("start notes = %v, want uncommitted changes note", res.Notes)
		}
	}
	listOut := runGitT(t, repo, "worktree", "list", "--porcelain")
	if strings.Count(listOut, "worktree ") < 3 {
		t.Fatalf("git worktree list:\n%s\nwant main and two worktrees", listOut)
	}
	if !strings.Contains(listOut, "refs/heads/"+results[0].Branch) || !strings.Contains(listOut, "refs/heads/"+results[1].Branch) {
		t.Fatalf("git worktree list lacks the two branches:\n%s", listOut)
	}

	// A stopped agent keeps its worktree (REQ-WBA-024).
	stopped, err := svc.Stop(ctx, call, results[0].ID)
	if err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if stopped.State != StateStopped {
		t.Fatalf("state = %q, want stopped", stopped.State)
	}
	if _, err := os.Stat(results[0].Folder); err != nil {
		t.Fatalf("worktree folder gone after Stop: %v", err)
	}
}

func TestInPlaceNeedsOwnerWords(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	initGitRepo(t, repo)
	plain := filepath.Join(root, "plain")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	newSvc := func(t *testing.T) (*Service, *fakeCore, *fakeOwnerMessages) {
		t.Helper()
		cfg := newFakeConfig()
		cfg.setAgent("coder", wbConfig([]string{root}, claudeRow("ask")))
		owner := newFakeOwnerMessages()
		coreClient := newFakeCore()
		svc, _ := testService(t, cfg, coreClient, owner, nil)
		return svc, coreClient, owner
	}

	t.Run("git repo uses a worktree by default", func(t *testing.T) {
		svc, coreClient, _ := newSvc(t)
		call := Caller{Agent: "coder", Chat: "ses_1"}
		res := mustStart(t, svc, call, StartInput{
			Agent: core.WorkbenchAgentClaudeCode, Name: "Default", Folder: repo, Assignment: "do it",
		})
		if !res.Worktree {
			t.Fatal("Worktree = false, want true")
		}
		wantRepo := resolvedPath(t, repo)
		if res.Folder == wantRepo {
			t.Fatalf("Folder = %q, want a separate worktree", res.Folder)
		}
		if calls := coreClient.createCalls(); len(calls) != 1 || calls[0].Dir != res.Folder {
			t.Fatalf("Create Dir does not match the worktree folder")
		}
	})

	t.Run("git repo in place with words that are not the owner's uses a worktree", func(t *testing.T) {
		svc, coreClient, owner := newSvc(t)
		owner.add("ses_1", "please work in the repo", time.Now())
		call := Caller{Agent: "coder", Chat: "ses_1"}
		res, err := svc.Start(context.Background(), call, StartInput{
			Agent: core.WorkbenchAgentClaudeCode, Name: "In place", Folder: repo,
			Assignment: "do it", InPlaceQuote: "do it directly in the folder",
		})
		if err != nil {
			t.Fatalf("Start should fall back to a worktree, not fail: %v", err)
		}
		if !res.Worktree {
			t.Fatalf("Worktree = false folder = %q, want a separate worktree", res.Folder)
		}
		if calls := coreClient.createCalls(); len(calls) != 1 || calls[0].Dir != res.Folder {
			t.Fatalf("Create Dir = %v, want worktree folder %q", calls, res.Folder)
		}
	})

	t.Run("git repo in place with owner words", func(t *testing.T) {
		svc, coreClient, owner := newSvc(t)
		owner.add("ses_1", "please work in the original folder for this one", time.Now())
		call := Caller{Agent: "coder", Chat: "ses_1"}
		res := mustStart(t, svc, call, StartInput{
			Agent: core.WorkbenchAgentClaudeCode, Name: "In place", Folder: repo,
			Assignment: "do it", InPlaceQuote: "work in   the original folder",
		})
		want := resolvedPath(t, repo)
		if res.Worktree || res.Folder != want {
			t.Fatalf("item = worktree %v folder %q, want in place %q", res.Worktree, res.Folder, want)
		}
		if calls := coreClient.createCalls(); len(calls) != 1 || calls[0].Dir != want {
			t.Fatalf("Create Dir = %v, want %q", calls, want)
		}
	})

	t.Run("plain folder without owner words is refused", func(t *testing.T) {
		svc, coreClient, _ := newSvc(t)
		call := Caller{Agent: "coder", Chat: "ses_1"}
		_, err := svc.Start(context.Background(), call, StartInput{
			Agent: core.WorkbenchAgentClaudeCode, Name: "Plain", Folder: plain, Assignment: "do it",
		})
		wantRefusal(t, err, CodeInPlaceRefused)
		if len(coreClient.createCalls()) != 0 {
			t.Fatal("a session was created in the plain folder without owner words")
		}
	})

	t.Run("plain folder with owner words", func(t *testing.T) {
		svc, coreClient, owner := newSvc(t)
		owner.add("ses_1", "work in the original folder please", time.Now())
		call := Caller{Agent: "coder", Chat: "ses_1"}
		res := mustStart(t, svc, call, StartInput{
			Agent: core.WorkbenchAgentClaudeCode, Name: "Plain", Folder: plain,
			Assignment: "do it", InPlaceQuote: "work in the original folder",
		})
		want := resolvedPath(t, plain)
		if res.Worktree || res.Folder != want {
			t.Fatalf("item = worktree %v folder %q, want in place %q", res.Worktree, res.Folder, want)
		}
		if calls := coreClient.createCalls(); len(calls) != 1 || calls[0].Dir != want {
			t.Fatalf("Create Dir = %v, want %q", calls, want)
		}
	})
}

func TestPlainFolderBusy(t *testing.T) {
	root := t.TempDir()
	plain := filepath.Join(root, "plain")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := newFakeConfig()
	cfg.setAgent("coder", wbConfig([]string{root}, claudeRow("ask")))
	owner := newFakeOwnerMessages()
	owner.add("ses_1", "work in the original folder", time.Now())
	coreClient := newFakeCore()
	svc, _ := testService(t, cfg, coreClient, owner, nil)
	ctx := context.Background()
	call := Caller{Agent: "coder", Chat: "ses_1"}

	a := mustStart(t, svc, call, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "First", Folder: plain,
		Assignment: "one", InPlaceQuote: "work in the original folder",
	})
	_, err := svc.Start(ctx, call, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Second", Folder: plain,
		Assignment: "two", InPlaceQuote: "work in the original folder",
	})
	wantRefusal(t, err, CodeFolderBusy)
	if got := len(coreClient.createCalls()); got != 1 {
		t.Fatalf("sessions created = %d, want 1", got)
	}

	if _, err := svc.Stop(ctx, call, a.ID); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if _, err := svc.Start(ctx, call, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Second", Folder: plain,
		Assignment: "two", InPlaceQuote: "work in the original folder",
	}); err != nil {
		t.Fatalf("Start after the first stopped: %v", err)
	}
	if got := len(coreClient.createCalls()); got != 2 {
		t.Fatalf("sessions created = %d, want 2", got)
	}
}

func TestKilledAgentFailsAndResumes(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, "work")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := newFakeConfig()
	cfg.setAgent("coder", wbConfig([]string{root}, claudeRow("ask")))
	owner := newFakeOwnerMessages()
	owner.add("ses_1", "work in the original folder", time.Now())
	coreClient := newFakeCore()
	svc, clock := testService(t, cfg, coreClient, owner, nil)
	svc.opts.OwnerHome = svc.Home()
	ctx := context.Background()
	call := Caller{Agent: "coder", Chat: "ses_1"}

	a := mustStart(t, svc, call, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Killed", Folder: folder,
		Assignment: "do it", InPlaceQuote: "work in the original folder",
	})
	svc.mu.Lock()
	convID := svc.records[a.ID].ConversationID
	svc.mu.Unlock()
	if convID == "" {
		t.Fatal("claude launch has no chosen conversation id")
	}

	// The process ended: Reconcile finds it and marks Failed.
	coreClient.setSession(a.WorkbenchSession, func(sess *workbench.Session) {
		sess.State = "exited"
		sess.ExitCode = 9
		sess.Agent = ""
	})
	changed, err := svc.Reconcile(ctx)
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if changed.Core != "running" || len(changed.Failed) != 1 || changed.Failed[0] != a.ID {
		t.Fatalf("Reconcile = %+v, want Failed [%s]", changed, a.ID)
	}
	detail, err := svc.Read(ctx, call, a.ID, 20)
	if err != nil {
		t.Fatalf("Read after fail: %v", err)
	}
	if detail.State != StateFailed || !detail.CanResume || detail.Error == "" {
		t.Fatalf("failed item = %+v", detail.Item)
	}

	// Resume continues the conversation in the same folder.
	resumed, err := svc.Resume(ctx, call, a.ID)
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if resumed.State != StateWorking || resumed.CanResume || resumed.EndedAt != nil {
		t.Fatalf("resumed item = %+v", resumed.Item)
	}
	if resumed.WorkbenchSession == a.WorkbenchSession {
		t.Fatalf("resume reused Workbench session %q", resumed.WorkbenchSession)
	}
	calls := coreClient.createCalls()
	if len(calls) != 2 {
		t.Fatalf("Create calls = %d, want 2", len(calls))
	}
	resumeLine := calls[1].Input
	if !strings.Contains(resumeLine, "--resume") || !strings.Contains(resumeLine, convID) {
		t.Fatalf("resume line = %q, want --resume %s", resumeLine, convID)
	}
	if calls[1].Dir != calls[0].Dir {
		t.Fatalf("resume Dir = %q, want same folder %q", calls[1].Dir, calls[0].Dir)
	}

	// A daemon restart compares stored records with a core that lost the
	// session: it becomes Failed and can be resumed again.
	_ = clock
	fake2 := newFakeCore()
	svc2, err := NewService(Options{
		Home: svc.Home(), OwnerHome: svc.Home(), Core: fake2, Config: cfg, OwnerMessages: owner,
		Now: clock.Now, ReadyTimeout: 250 * time.Millisecond, ReadyPoll: time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewService restart: %v", err)
	}
	changed2, err := svc2.Reconcile(ctx)
	if err != nil {
		t.Fatalf("Reconcile restart: %v", err)
	}
	if changed2.Core != "running" || len(changed2.Failed) != 1 || changed2.Failed[0] != a.ID {
		t.Fatalf("restart Reconcile = %+v, want session gone Failed", changed2)
	}
	resumed2, err := svc2.Resume(ctx, call, a.ID)
	if err != nil {
		t.Fatalf("Resume after restart: %v", err)
	}
	if resumed2.State != StateWorking || len(fake2.createCalls()) != 1 {
		t.Fatalf("resumed after restart = %+v, create calls %d", resumed2.Item, len(fake2.createCalls()))
	}
	if line := fake2.createCalls()[0].Input; !strings.Contains(line, "--resume") || !strings.Contains(line, convID) {
		t.Fatalf("restart resume line = %q", line)
	}
}

// TestStartLaunchLines covers the six allowed coding agents' launch lines and
// account environments (REQ-WBA-003, REQ-WBA-070).
func TestStartLaunchLines(t *testing.T) {
	root := t.TempDir()
	folders := make([]string, 0, 6)
	for i := 0; i < 6; i++ {
		dir := filepath.Join(root, fmt.Sprintf("p%d", i))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		folders = append(folders, dir)
	}
	rows := []core.WorkbenchAgentConfig{
		{ID: core.WorkbenchAgentClaudeCode, Account: "main", Model: "opus", Permission: "accept-edits"},
		{ID: core.WorkbenchAgentCodex, Account: "work", Model: "gpt-6.2-sol", Permission: "workspace-never"},
		{ID: core.WorkbenchAgentAntigravity, Account: "agy-work", Model: "gemini-4-neon", Permission: "plan"},
		{ID: core.WorkbenchAgentCommandCode, Model: "cc-model", Permission: "ask"},
		{ID: core.WorkbenchAgentOMP, Account: "profile-two", Model: "sonnet", Permission: "yolo"},
		{ID: core.WorkbenchAgentDSH},
	}
	wb := wbConfig([]string{root}, rows...)
	wb.Answers = core.WorkbenchAnswersFullAuto
	wb.MaxAgents = 6
	cfg := newFakeConfig()
	cfg.setAgent("coder", wb)
	owner := newFakeOwnerMessages()
	owner.add("ses_1", "work in the original folder", time.Now())
	coreClient := newFakeCore()
	svc, _ := testService(t, cfg, coreClient, owner, nil)
	call := Caller{Agent: "coder", Chat: "ses_1"}
	ctx := context.Background()

	for i, row := range rows {
		if _, err := svc.Start(ctx, call, StartInput{
			Agent: row.ID, Name: "Agent " + row.ID, Folder: folders[i],
			Assignment: "assignment " + row.ID, InPlaceQuote: "work in the original folder",
		}); err != nil {
			t.Fatalf("Start %s: %v", row.ID, err)
		}
	}
	calls := coreClient.createCalls()
	if len(calls) != len(rows) {
		t.Fatalf("Create calls = %d, want %d", len(calls), len(rows))
	}
	byDir := map[string]workbench.CreateOptions{}
	for _, c := range calls {
		byDir[c.Dir] = c
	}
	check := func(folder int, wantLine []string, wantEnv []string) {
		t.Helper()
		c, ok := byDir[resolvedPath(t, folders[folder])]
		if !ok {
			t.Fatalf("no Create call for folder %d", folder)
		}
		for _, part := range wantLine {
			if !strings.Contains(c.Input, part) {
				t.Errorf("input %q lacks %q", c.Input, part)
			}
		}
		env := strings.Join(c.Env, "\n")
		for _, part := range wantEnv {
			if !strings.Contains(env, part) {
				t.Errorf("env %q lacks %q", env, part)
			}
		}
		if c.Labels["lana.agent"] != "coder" || c.Labels["lana.coding_agent"] == "" {
			t.Errorf("labels = %v", c.Labels)
		}
		if c.Title == "" || c.Dir == "" {
			t.Errorf("title/dir = %q/%q", c.Title, c.Dir)
		}
	}
	check(0, []string{"claude", "--session-id", "--model", "'opus'", "--permission-mode", "'acceptEdits'"}, []string{"CLAUDE_CONFIG_DIR=", filepath.Join(svc.Home(), "claude", "main")})
	check(1, []string{"codex", "-m", "'gpt-6.2-sol'", "-s", "workspace-write", "-a", "never"}, []string{"CODEX_HOME=", filepath.Join(svc.Home(), "codex", "work")})
	check(2, []string{"agy", "--model", "'gemini-4-neon'", "--mode", "'plan'"}, []string{"HOME=", filepath.Join(svc.Home(), "antigravity", "agy-work")})
	check(3, []string{"cmd", "--trust", "--skip-onboarding", "--no-auto-update", "-m", "'cc-model'", "--permission-mode", "'default'"}, nil)
	check(4, []string{"omp", "--profile", "'profile-two'", "--session-id", "--model", "'sonnet'", "--approval-mode", "'yolo'"}, nil)
	check(5, []string{"lana", "workbench", "dsh", "--cwd", "--journal"}, nil)
}

func TestReconcileCoreStoppedKeepsStates(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, "work")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := newFakeConfig()
	cfg.setAgent("coder", wbConfig([]string{root}, claudeRow("ask")))
	owner := newFakeOwnerMessages()
	owner.add("ses_1", "work in the original folder", time.Now())
	coreClient := newFakeCore()
	svc, _ := testService(t, cfg, coreClient, owner, nil)
	ctx := context.Background()
	call := Caller{Agent: "coder", Chat: "ses_1"}
	a := mustStart(t, svc, call, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Kept", Folder: folder,
		Assignment: "do it", InPlaceQuote: "work in the original folder",
	})
	coreClient.setDown(true)
	res, err := svc.Reconcile(ctx)
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if res.Core != "stopped" {
		t.Fatalf("Core = %q, want stopped", res.Core)
	}
	list, err := svc.List(ctx, call)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if list.Core != "stopped" || len(list.Items) != 1 || list.Items[0].State != StateWorking {
		t.Fatalf("List while stopped = %+v", list)
	}
	if list.Items[0].ID != a.ID {
		t.Fatalf("item id = %q, want %q", list.Items[0].ID, a.ID)
	}
}

func TestStoreQuarantineAndPrune(t *testing.T) {
	t.Run("bad store is kept as .bad and starts empty", func(t *testing.T) {
		home := t.TempDir()
		path := storePath(home)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
			t.Fatal(err)
		}
		svc, err := NewService(Options{Home: home, Core: newFakeCore(), Config: newFakeConfig()})
		if err != nil {
			t.Fatal(err)
		}
		if svc.LoadError() == nil {
			t.Fatal("LoadError = nil, want the parse error")
		}
		if _, err := os.Stat(path + ".bad"); err != nil {
			t.Fatalf("bad store was not kept as .bad: %v", err)
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("bad store is still at its path: %v", err)
		}
		list, err := svc.List(context.Background(), Caller{Owner: true, Chat: "ses_1"})
		if err != nil {
			t.Fatal(err)
		}
		if len(list.Items) != 0 {
			t.Fatalf("items = %d, want 0 after quarantine", len(list.Items))
		}
	})

	t.Run("ended records are removed after 30 days", func(t *testing.T) {
		root := t.TempDir()
		folder := filepath.Join(root, "work")
		if err := os.MkdirAll(folder, 0o755); err != nil {
			t.Fatal(err)
		}
		cfg := newFakeConfig()
		cfg.setAgent("coder", wbConfig([]string{root}, claudeRow("ask")))
		owner := newFakeOwnerMessages()
		owner.add("ses_1", "work in the original folder", time.Now())
		coreClient := newFakeCore()
		svc, clock := testService(t, cfg, coreClient, owner, nil)
		ctx := context.Background()
		call := Caller{Agent: "coder", Chat: "ses_1"}
		a := mustStart(t, svc, call, StartInput{
			Agent: core.WorkbenchAgentClaudeCode, Name: "Old", Folder: folder,
			Assignment: "do it", InPlaceQuote: "work in the original folder",
		})
		if _, err := svc.Stop(ctx, call, a.ID); err != nil {
			t.Fatal(err)
		}
		clock.Advance(31 * 24 * time.Hour)
		res, err := svc.Reconcile(ctx)
		if err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		if len(res.Removed) != 1 || res.Removed[0] != a.ID {
			t.Fatalf("Removed = %v, want [%s]", res.Removed, a.ID)
		}
		list, err := svc.List(ctx, call)
		if err != nil {
			t.Fatal(err)
		}
		if len(list.Items) != 0 {
			t.Fatalf("pruned record still listed: %+v", list.Items)
		}
	})
}

func TestSendAndStartRefuseWhenAgentNotRunningInPane(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, "work")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := newFakeConfig()
	cfg.setAgent("coder", wbConfig([]string{root}, claudeRow("ask")))
	owner := newFakeOwnerMessages()
	owner.add("ses_1", "work in the original folder", time.Now())
	coreClient := newFakeCore()
	svc, _ := testService(t, cfg, coreClient, owner, nil)
	ctx := context.Background()
	call := Caller{Agent: "coder", Chat: "ses_1"}

	res := mustStart(t, svc, call, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Shell only", Folder: folder,
		Assignment: "do it", InPlaceQuote: "work in the original folder",
	})
	// The coding agent died or was killed while the shell stays open and ready.
	coreClient.setSession(res.WorkbenchSession, func(sess *workbench.Session) {
		sess.State = "idle"
		sess.Agent = ""
		sess.AgentState = ""
	})
	coreClient.setScreen(res.WorkbenchSession, PaneScreen{
		Ready: true, InputEmpty: true, State: "idle", Lines: []string{"$ "},
	})
	before := len(coreClient.sayCalls())
	_, err := svc.Send(ctx, call, res.ID, SendInput{Text: "echo hi"})
	if err == nil || !strings.Contains(err.Error(), "not running") {
		t.Fatalf("Send err = %v, want a clear not-running refusal", err)
	}
	if got := len(coreClient.sayCalls()); got != before {
		t.Fatalf("Say calls = %d, want %d: text was typed into the owner's shell", got, before)
	}

	// Start: the agent dies right after the pane is made; no assignment may be
	// typed into the shell.
	root2 := t.TempDir()
	folder2 := filepath.Join(root2, "work")
	if err := os.MkdirAll(folder2, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg2 := newFakeConfig()
	cfg2.setAgent("coder", wbConfig([]string{root2}, claudeRow("ask")))
	owner2 := newFakeOwnerMessages()
	owner2.add("ses_2", "work in the original folder", time.Now())
	core2 := newFakeCore()
	core2.onCreate = func(f *fakeCore, fs *fakeSession) {
		f.mu.Lock()
		fs.State = "idle"
		fs.Agent = ""
		fs.AgentState = ""
		fs.screen = PaneScreen{Ready: true, InputEmpty: true, State: "idle", Lines: []string{"$ "}}
		f.mu.Unlock()
	}
	svc2, _ := testService(t, cfg2, core2, owner2, nil)
	_, err = svc2.Start(ctx, Caller{Agent: "coder", Chat: "ses_2"}, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Died at start", Folder: folder2,
		Assignment: "do it", InPlaceQuote: "work in the original folder",
	})
	if err == nil || !strings.Contains(err.Error(), "not running") {
		t.Fatalf("Start err = %v, want a clear not-running refusal", err)
	}
	if got := len(core2.sayCalls()); got != 0 {
		t.Fatalf("Start typed the assignment into the shell: Say calls = %d", got)
	}
}

func TestWorktreeKeepsAllowedSubfolder(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	initGitRepo(t, repo)
	sub := filepath.Join(repo, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "inside.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitT(t, repo, "add", "sub")
	runGitT(t, repo, "commit", "-m", "add sub")

	cfg := newFakeConfig()
	cfg.setAgent("coder", wbConfig([]string{repo}, claudeRow("ask")))
	owner := newFakeOwnerMessages()
	coreClient := newFakeCore()
	svc, _ := testService(t, cfg, coreClient, owner, nil)
	call := Caller{Agent: "coder", Chat: "ses_1"}
	res := mustStart(t, svc, call, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Sub folder", Folder: sub, Assignment: "do it",
	})
	if !res.Worktree {
		t.Fatal("Worktree = false, want a worktree")
	}
	if filepath.Base(filepath.Clean(res.Folder)) != "sub" {
		t.Fatalf("assigned folder = %q, want the subfolder inside the worktree, not the worktree root", res.Folder)
	}
	if _, err := os.Stat(filepath.Join(res.Folder, "inside.txt")); err != nil {
		t.Fatalf("worktree subfolder file: %v", err)
	}
	calls := coreClient.createCalls()
	if len(calls) != 1 || calls[0].Dir != res.Folder {
		t.Fatalf("Create Dir = %q, want assigned subfolder %q", calls[0].Dir, res.Folder)
	}
}

func TestConcurrentResumeCannotPassLimitOrStartTwice(t *testing.T) {
	setup := func(t *testing.T) (*Service, *fakeCore, *fakeOwnerMessages, Caller, string, string) {
		t.Helper()
		root := t.TempDir()
		dirA := filepath.Join(root, "a")
		dirB := filepath.Join(root, "b")
		for _, dir := range []string{dirA, dirB} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		wb := wbConfig([]string{root}, claudeRow("ask"))
		wb.MaxAgents = 1
		cfg := newFakeConfig()
		cfg.setAgent("coder", wb)
		owner := newFakeOwnerMessages()
		owner.add("ses_1", "work in the original folder", time.Now())
		coreClient := newFakeCore()
		svc, _ := testService(t, cfg, coreClient, owner, nil)
		return svc, coreClient, owner, Caller{Agent: "coder", Chat: "ses_1"}, dirA, dirB
	}
	markFailed := func(t *testing.T, svc *Service, coreClient *fakeCore, id, session string) {
		t.Helper()
		coreClient.setSession(session, func(sess *workbench.Session) {
			sess.State = "exited"
			sess.ExitCode = 1
			sess.Agent = ""
		})
		if _, err := svc.Reconcile(context.Background()); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		detail, err := svc.Read(context.Background(), Caller{Owner: true, Agent: "coder", Chat: "ses_1"}, id, 20)
		if err != nil || detail.State != StateFailed {
			t.Fatalf("record state = %+v err=%v, want failed", detail.Item, err)
		}
	}

	t.Run("same record resumes once", func(t *testing.T) {
		svc, coreClient, _, call, dirA, _ := setup(t)
		ctx := context.Background()
		res := mustStart(t, svc, call, StartInput{
			Agent: core.WorkbenchAgentClaudeCode, Name: "One", Folder: dirA,
			Assignment: "do it", InPlaceQuote: "work in the original folder",
		})
		markFailed(t, svc, coreClient, res.ID, res.WorkbenchSession)

		entered := make(chan struct{}, 4)
		release := make(chan struct{})
		var mu sync.Mutex
		calls := 0
		coreClient.onCreate = func(_ *fakeCore, _ *fakeSession) {
			mu.Lock()
			calls++
			n := calls
			mu.Unlock()
			entered <- struct{}{}
			if n == 1 {
				<-release
			}
		}
		first := make(chan error, 1)
		go func() {
			_, err := svc.Resume(ctx, call, res.ID)
			first <- err
		}()
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("first Resume did not reach Create")
		}
		_, err := svc.Resume(ctx, call, res.ID)
		if err == nil {
			t.Fatal("second Resume of the same record succeeded")
		}
		if got := agentcontrolRefusalCode(err); got != CodeNotResumable {
			t.Fatalf("second Resume code = %q (%v), want not_resumable", got, err)
		}
		close(release)
		if err := <-first; err != nil {
			t.Fatalf("first Resume: %v", err)
		}
		mu.Lock()
		n := calls
		mu.Unlock()
		if n != 1 {
			t.Fatalf("Create calls = %d, want 1: one record started twice", n)
		}
	})

	t.Run("limit is reserved before Create", func(t *testing.T) {
		svc, coreClient, _, call, dirA, dirB := setup(t)
		ctx := context.Background()
		resA := mustStart(t, svc, call, StartInput{
			Agent: core.WorkbenchAgentClaudeCode, Name: "A", Folder: dirA,
			Assignment: "do it", InPlaceQuote: "work in the original folder",
		})
		markFailed(t, svc, coreClient, resA.ID, resA.WorkbenchSession)
		resB := mustStart(t, svc, call, StartInput{
			Agent: core.WorkbenchAgentClaudeCode, Name: "B", Folder: dirB,
			Assignment: "do it", InPlaceQuote: "work in the original folder",
		})
		markFailed(t, svc, coreClient, resB.ID, resB.WorkbenchSession)

		entered := make(chan struct{}, 4)
		release := make(chan struct{})
		var mu sync.Mutex
		calls := 0
		coreClient.onCreate = func(_ *fakeCore, _ *fakeSession) {
			mu.Lock()
			calls++
			n := calls
			mu.Unlock()
			entered <- struct{}{}
			if n == 1 {
				<-release
			}
		}
		first := make(chan error, 1)
		go func() {
			_, err := svc.Resume(ctx, call, resA.ID)
			first <- err
		}()
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("first Resume did not reach Create")
		}
		second := make(chan error, 1)
		go func() {
			_, err := svc.Resume(ctx, call, resB.ID)
			second <- err
		}()
		select {
		case err := <-second:
			if err == nil {
				close(release)
				if firstErr := <-first; firstErr != nil {
					t.Logf("first Resume: %v", firstErr)
				}
				t.Fatal("second Resume passed the agent limit")
			}
			if got := agentcontrolRefusalCode(err); got != CodeLimitReached {
				close(release)
				if firstErr := <-first; firstErr != nil {
					t.Logf("first Resume: %v", firstErr)
				}
				t.Fatalf("second Resume code = %q (%v), want limit_reached", got, err)
			}
		case <-entered:
			close(release)
			if firstErr := <-first; firstErr != nil {
				t.Logf("first Resume: %v", firstErr)
			}
			t.Fatal("second Resume started a Create while the limit was reserved")
		case <-time.After(2 * time.Second):
			close(release)
			t.Fatal("second Resume hung")
		}
		close(release)
		if err := <-first; err != nil {
			t.Fatalf("first Resume: %v", err)
		}
		mu.Lock()
		n := calls
		mu.Unlock()
		if n != 1 {
			t.Fatalf("Create calls = %d, want 1", n)
		}
	})
}

func agentcontrolRefusalCode(err error) string { return RefusalCode(err) }
