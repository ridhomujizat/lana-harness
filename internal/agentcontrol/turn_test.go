package agentcontrol

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
)

// An input box alone is not ready: Claude Code draws it before the core knows
// which agent runs in the pane, and a start that typed then was refused.
func TestStartWaitsForTheAgentLabel(t *testing.T) {
	svc, coreClient, call, folder := startFailureEnv(t)
	coreClient.onCreate = func(_ *fakeCore, fs *fakeSession) {
		fs.Agent = ""
		fs.screen = PaneScreen{InputEmpty: true, State: "idle"}
	}
	reads := 0
	coreClient.onScreen = func(f *fakeCore, id string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if reads++; reads == 5 {
			f.sessions[id].Agent = "claude"
			f.sessions[id].screen.Ready = true
		}
	}
	res := mustStart(t, svc, call, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Late label", Folder: folder,
		Assignment: "do it", InPlaceQuote: "work in the original folder",
	})
	if res.State != StateWorking || len(coreClient.sayCalls()) != 1 {
		t.Fatalf("state = %q, says = %v, want working with one message", res.State, coreClient.sayCalls())
	}
}

func TestStartFailureNamesTheScreen(t *testing.T) {
	if got := lastScreenLines([]string{"Do you trust?", "> Yes", "", "", "", "", "", "", ""}); got != "Do you trust? | > Yes" {
		t.Fatalf("lastScreenLines = %q", got)
	}
	if got := lastScreenLines(nil); got != "the screen is empty" {
		t.Fatalf("lastScreenLines(nil) = %q", got)
	}
}

// typedEnv starts a coding agent whose tool does not take what is typed.
func typedEnv(t *testing.T) (*noticeEnv, Result) {
	t.Helper()
	env := newNoticeEnv(t, wbConfig(nil, claudeRow("ask")))
	env.core.onCreate = func(_ *fakeCore, fs *fakeSession) { fs.noTurn = true }
	return env, env.start(t, "Typed")
}

func (e *noticeEnv) state(t *testing.T, id string) Detail {
	t.Helper()
	d, err := e.svc.Read(context.Background(), e.call, id, 20)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func (e *noticeEnv) run(step time.Duration, times int) {
	for i := 0; i < times; i++ {
		e.notices.Tick(context.Background())
		e.notices.Flush(context.Background())
		e.clock.Advance(step)
	}
}

func unsentScreen() PaneScreen {
	return PaneScreen{State: "idle", Lines: []string{"loaded", "╰─ do it"}, Draft: "do it"}
}

// The lead saw OMP marked Done with the assignment still in its input box.
func TestUnsentAssignmentIsSentAgainAndThenFinishesOnce(t *testing.T) {
	env, res := typedEnv(t)
	env.core.setScreen(res.WorkbenchSession, unsentScreen())
	env.core.onSubmit = func(f *fakeCore, fs *fakeSession) {
		if f.enters == 2 { // the first Enter is lost too
			fs.screen = PaneScreen{State: "working", Lines: []string{"working"}}
		}
	}
	env.run(time.Second, 4)
	if env.core.enters != 2 {
		t.Fatalf("Enter pressed %d times, want 2", env.core.enters)
	}
	if d := env.state(t, res.ID); d.State != StateWorking || len(env.sender.calls()) != 0 {
		t.Fatalf("state = %q, notices = %d, want working and no wake", d.State, len(env.sender.calls()))
	}
	env.run(time.Second, 2)
	env.core.setScreen(res.WorkbenchSession, PaneScreen{Ready: true, InputEmpty: true, State: "idle", Lines: []string{"DONE"}})
	env.run(time.Second, 8)
	calls := env.sender.calls()
	if d := env.state(t, res.ID); d.State != StateDone || len(calls) != 1 || calls[0].Job.Agents[0].Event != EventFinished {
		t.Fatalf("state = %q, notices = %+v, want done with one finished wake", d.State, calls)
	}
	if len(env.core.sayCalls()) != 1 || env.core.enters != 2 {
		t.Fatalf("says = %d, enters = %d; the text must not be typed twice", len(env.core.sayCalls()), env.core.enters)
	}
}

func TestAssignmentThatCannotBeSentFailsOnce(t *testing.T) {
	env, res := typedEnv(t)
	env.core.setScreen(res.WorkbenchSession, unsentScreen())
	env.run(time.Second, 20)
	d := env.state(t, res.ID)
	calls := env.sender.calls()
	if d.State != StateFailed || !strings.Contains(d.Error, "was not sent") || len(calls) != 1 || calls[0].Job.Agents[0].Event != EventFailed {
		t.Fatalf("state = %q, error = %q, notices = %+v, want one failed wake", d.State, d.Error, calls)
	}
	if env.core.enters != maxEnters || len(fakeKills(env.core)) != 1 {
		t.Fatalf("enters = %d, kills = %v, want %d and the session stopped", env.core.enters, fakeKills(env.core), maxEnters)
	}
}

func TestNoTurnIsNeverDone(t *testing.T) {
	env, res := typedEnv(t)
	env.core.setScreen(res.WorkbenchSession, PaneScreen{Ready: true, InputEmpty: true, State: "idle", Lines: []string{"welcome"}})
	env.run(5*time.Second, 10)
	if d := env.state(t, res.ID); d.State != StateWorking || len(env.sender.calls()) != 0 {
		t.Fatalf("after 50 s state = %q, notices = %d, want working and no wake", d.State, len(env.sender.calls()))
	}
	env.run(5*time.Second, 6)
	d := env.state(t, res.ID)
	if d.State != StateFailed || !strings.Contains(d.Error, "no turn started") || !strings.Contains(d.Error, "welcome") || len(env.sender.calls()) != 1 {
		t.Fatalf("state = %q, error = %q, notices = %d, want one failed wake", d.State, d.Error, len(env.sender.calls()))
	}
}

// Command Code without credits ends a turn faster than one screen read. The
// agent finished; it did not ignore the message.
func TestTurnThatEndsBetweenTwoReadsIsFinished(t *testing.T) {
	const text = "Reply with exactly PONG."
	setup := func(t *testing.T) (*noticeEnv, Result) {
		env, res := typedEnv(t)
		env.svc.mu.Lock()
		env.svc.records[res.ID].Turn = env.svc.newTypedTurn(text, PaneScreen{Lines: []string{"welcome"}})
		env.svc.mu.Unlock()
		return env, res
	}
	finished := PaneScreen{InputEmpty: true, State: "idle", Lines: []string{"❯ Reply with exactly", "PONG.", "Error: no credits", "❯"}}

	t.Run("the text is in the conversation", func(t *testing.T) {
		env, res := setup(t)
		env.core.setScreen(res.WorkbenchSession, finished)
		env.run(time.Second, 8)
		if d := env.state(t, res.ID); d.State != StateDone || len(env.sender.calls()) != 1 {
			t.Fatalf("state = %q, error = %q, want done with one wake", d.State, d.Error)
		}
	})
	t.Run("the text left the input box", func(t *testing.T) {
		env, res := setup(t)
		env.core.setScreen(res.WorkbenchSession, PaneScreen{State: "idle", Draft: text})
		env.core.onSubmit = func(_ *fakeCore, fs *fakeSession) {
			fs.screen = PaneScreen{InputEmpty: true, State: "idle", Lines: []string{"Error: no credits"}}
		}
		env.run(time.Second, 8)
		if d := env.state(t, res.ID); d.State != StateDone || env.core.enters != 1 {
			t.Fatalf("state = %q, enters = %d, want done after one Enter", d.State, env.core.enters)
		}
	})
	t.Run("a text in a box Lana cannot read is no proof", func(t *testing.T) {
		env, res := setup(t)
		unread := finished
		unread.InputEmpty = false
		env.core.setScreen(res.WorkbenchSession, unread)
		env.run(5*time.Second, 10)
		if d := env.state(t, res.ID); d.State != StateWorking {
			t.Fatalf("state = %q, want working", d.State)
		}
	})
}

// Enter must not reach a working agent: a permission question could open.
func TestEnterWaitsUntilTheAgentIsIdle(t *testing.T) {
	env, res := typedEnv(t)
	screen := unsentScreen()
	screen.State = "working"
	env.core.setScreen(res.WorkbenchSession, screen)
	env.run(time.Second, 10)
	if env.core.enters != 0 {
		t.Fatalf("Enter pressed %d times while the agent works", env.core.enters)
	}
	env.core.setScreen(res.WorkbenchSession, unsentScreen())
	env.run(time.Second, 1)
	if env.core.enters != 1 {
		t.Fatalf("Enter pressed %d times when idle, want 1", env.core.enters)
	}
}

// A draft the owner writes in the terminal is never sent and does not keep a
// finished agent from being reported.
func TestOwnerDraftIsLeftAlone(t *testing.T) {
	env, res := typedEnv(t)
	env.core.setScreen(res.WorkbenchSession, PaneScreen{State: "working"})
	env.run(time.Second, 2)
	env.core.setScreen(res.WorkbenchSession, PaneScreen{State: "idle", Draft: "wait, I want to add", Lines: []string{"wait"}})
	env.run(time.Second, 8)
	if d := env.state(t, res.ID); d.State != StateDone || env.core.enters != 0 {
		t.Fatalf("state = %q, enters = %d, want done and no Enter", d.State, env.core.enters)
	}
}

// A follow-up message is watched like the assignment, also over a restart.
func TestSentMessageIsWatchedAndSaved(t *testing.T) {
	ctx := context.Background()
	env, res := setupDoneWithMarker(t, "turn-1")
	if _, err := env.svc.Send(ctx, env.call, res.ID, SendInput{Text: "now run the tests"}); err != nil {
		t.Fatal(err)
	}
	env.run(time.Second, 8)
	if d := env.state(t, res.ID); d.State != StateWorking {
		t.Fatalf("state = %q before the follow-up turn, want working", d.State)
	}
	raw, err := os.ReadFile(filepath.Join(env.svc.home, "workbench", "coding-agents.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(raw) || !strings.Contains(string(raw), `"text": "now run the tests"`) && !strings.Contains(string(raw), `"text":"now run the tests"`) {
		t.Fatal("the typed message is not in the store")
	}
	env.core.setScreen(res.WorkbenchSession, PaneScreen{
		Ready: true, InputEmpty: true, State: "idle", Lines: []string{"ok"}, TranscriptMarker: "turn-2",
	})
	env.run(time.Second, 8)
	if d := env.state(t, res.ID); d.State != StateDone || len(env.sender.calls()) != 2 {
		t.Fatalf("state = %q, notices = %d, want done and a second wake", d.State, len(env.sender.calls()))
	}
}

// A wake goes out with the check that found it, also when screen reads are slow
// and the flush timer does not get its turn.
func TestRunSendsTheWakeRightAfterTheCheck(t *testing.T) {
	env, res := typedEnv(t)
	env.notices = NewNotices(env.svc, NoticesOptions{
		Sender: env.sender, Heard: env.heard, Now: env.clock.Now,
		FinishIdle: 3 * time.Second, Poll: time.Millisecond, FlushInterval: time.Hour,
	})
	env.core.setScreen(res.WorkbenchSession, PaneScreen{InputEmpty: true, State: "idle", TranscriptMarker: "turn-1"})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); env.notices.Run(ctx) }()
	defer func() { cancel(); <-done }()
	for end := time.Now().Add(5 * time.Second); len(env.sender.calls()) == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no wake was sent")
		}
		env.clock.Advance(time.Second)
	}
	if n := len(env.sender.calls()); n != 1 {
		t.Fatalf("wakes = %d, want 1", n)
	}
}
