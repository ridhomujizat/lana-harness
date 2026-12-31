package agentcontrol

import (
	"context"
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

type sentNotice struct {
	Chat string
	Job  core.JobNotice
	Text string
}

type fakeNoticeSender struct {
	mu     sync.Mutex
	sent   []sentNotice
	onSend func(chat string, job core.JobNotice)
	err    error
}

func (f *fakeNoticeSender) SendJobNotice(chat string, job core.JobNotice, text string) error {
	f.mu.Lock()
	if f.err != nil {
		err := f.err
		f.mu.Unlock()
		return err
	}
	copied := job
	copied.Notices = append([]string(nil), job.Notices...)
	copied.Agents = append([]core.CodingAgentNotice(nil), job.Agents...)
	f.sent = append(f.sent, sentNotice{Chat: chat, Job: copied, Text: text})
	hook := f.onSend
	f.mu.Unlock()
	if hook != nil {
		hook(chat, copied)
	}
	return nil
}

func (f *fakeNoticeSender) calls() []sentNotice {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sentNotice(nil), f.sent...)
}

type fakeNoticeHeard struct {
	mu      sync.Mutex
	heard   map[string]map[string]bool
	missing map[string]bool
	err     error
}

func newFakeNoticeHeard() *fakeNoticeHeard {
	return &fakeNoticeHeard{heard: map[string]map[string]bool{}, missing: map[string]bool{}}
}

func (h *fakeNoticeHeard) mark(chat string, ids ...string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.heard[chat] == nil {
		h.heard[chat] = map[string]bool{}
	}
	for _, id := range ids {
		h.heard[chat][id] = true
	}
}

func (h *fakeNoticeHeard) HeardNotices(_ context.Context, chat string, ids []string) ([]string, bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.err != nil {
		return nil, true, h.err
	}
	if h.missing[chat] {
		return nil, false, nil
	}
	var found []string
	for _, id := range ids {
		if h.heard[chat][id] {
			found = append(found, id)
		}
	}
	return found, true, nil
}

type noticeEnv struct {
	svc     *Service
	core    *fakeCore
	cfg     *fakeConfig
	owner   *fakeOwnerMessages
	clock   *fakeClock
	root    string
	call    Caller
	notices *Notices
	sender  *fakeNoticeSender
	heard   *fakeNoticeHeard
}

func newNoticeEnv(t *testing.T, wb *core.WorkbenchConfig) *noticeEnv {
	t.Helper()
	root := t.TempDir()
	wb.Folders = []string{root}
	cfg := newFakeConfig()
	cfg.setAgent("coder", wb)
	coreClient := newFakeCore()
	clock := newFakeClock()
	owner := newFakeOwnerMessages()
	owner.add("ses_1", "work in the original folder", clock.Now())
	svc, err := NewService(Options{
		Home: t.TempDir(), OwnerHome: root, Core: coreClient, Config: cfg, OwnerMessages: owner,
		Now: clock.Now, ReadyTimeout: 250 * time.Millisecond, ReadyPoll: time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	sender := &fakeNoticeSender{}
	heard := newFakeNoticeHeard()
	notices := NewNotices(svc, NoticesOptions{
		Sender: sender, Heard: heard, Now: clock.Now, FinishIdle: 3 * time.Second,
	})
	return &noticeEnv{
		svc: svc, core: coreClient, cfg: cfg, owner: owner, clock: clock, root: root,
		call: Caller{Agent: "coder", Chat: "ses_1"}, notices: notices, sender: sender, heard: heard,
	}
}

func (e *noticeEnv) setAsk(t *testing.T, id, askID string) {
	t.Helper()
	e.svc.mu.Lock()
	defer e.svc.mu.Unlock()
	rec := e.svc.records[id]
	if rec == nil {
		t.Fatalf("record %q missing", id)
	}
	rec.Ask = &openAsk{Ask: Ask{AskID: askID}}
}

func (e *noticeEnv) start(t *testing.T, name string) Result {
	t.Helper()
	dir := filepath.Join(e.root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return mustStart(t, e.svc, e.call, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: name, Folder: dir,
		Assignment: "do it", InPlaceQuote: "work in the original folder",
	})
}

// restart builds a second service over the same LANA_HOME store, as a daemon
// restart does, and returns a fresh notice layer with its sender.
func (e *noticeEnv) restart(t *testing.T) (*Service, *fakeNoticeSender, *Notices) {
	t.Helper()
	svc2, err := NewService(Options{
		Home: e.svc.Home(), OwnerHome: e.root, Core: e.core, Config: e.cfg, OwnerMessages: e.owner,
		Now: e.clock.Now, ReadyTimeout: 250 * time.Millisecond, ReadyPoll: time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewService restart: %v", err)
	}
	sender2 := &fakeNoticeSender{}
	n2 := NewNotices(svc2, NoticesOptions{
		Sender: sender2, Heard: e.heard, Now: e.clock.Now, FinishIdle: 3 * time.Second,
	})
	return svc2, sender2, n2
}

// TestNoticeOnceAcrossRestart covers AC-WBA-008: finish, ask and death each
// make one saved notice, which is sent again after a restart until the chat log
// proves it was heard, and never twice.
func TestNoticeOnceAcrossRestart(t *testing.T) {
	for _, kind := range []string{"finish", "ask", "death"} {
		t.Run(kind, func(t *testing.T) {
			env := newNoticeEnv(t, wbConfig(nil, claudeRow("ask")))
			ctx := context.Background()
			res := env.start(t, "Task")

			var wantEvent, wantAsk string
			switch kind {
			case "ask":
				env.core.setDialog(res.WorkbenchSession, questionDialog("Which color should the header be?"))
				if _, err := env.svc.Observe(ctx, res.ID); err != nil {
					t.Fatalf("Observe: %v", err)
				}
				wantEvent = EventAsk
			case "finish":
				env.core.setScreen(res.WorkbenchSession, PaneScreen{
					Ready: true, InputEmpty: true, State: "idle", Lines: []string{"done"},
				})
				env.notices.Tick(ctx)
				env.clock.Advance(3*time.Second + time.Millisecond)
				env.notices.Tick(ctx)
				wantEvent = EventFinished
			case "death":
				env.core.removeSession(res.WorkbenchSession)
				env.notices.Tick(ctx)
				wantEvent = EventFailed
			}
			if detail, err := env.svc.Read(ctx, env.call, res.ID, 20); err == nil && detail.Ask != nil {
				wantAsk = detail.Ask.AskID
			}

			env.notices.Flush(ctx)
			calls := env.sender.calls()
			if len(calls) != 1 {
				t.Fatalf("sent %d notices before restart, want 1: %+v", len(calls), calls)
			}
			first := calls[0]
			if first.Chat != "ses_1" || first.Job.Kind != NoticeKindCodingAgent {
				t.Fatalf("job = %+v", first.Job)
			}
			if len(first.Job.Notices) != 1 || len(first.Job.Agents) != 1 {
				t.Fatalf("job notices/agents = %+v", first.Job)
			}
			if first.Job.Agents[0].ID != res.ID || first.Job.Agents[0].Event != wantEvent {
				t.Fatalf("agent entry = %+v, want %s", first.Job.Agents[0], wantEvent)
			}
			if wantAsk != "" && first.Job.Agents[0].AskID != wantAsk {
				t.Fatalf("ask_id = %q, want %q", first.Job.Agents[0].AskID, wantAsk)
			}
			if first.Job.ID != res.ID || first.Job.Command != "Task" {
				t.Fatalf("job identity = %+v", first.Job)
			}
			if strings.TrimSpace(first.Job.Label) == "" {
				t.Fatal("job label is empty")
			}
			noticeID := first.Job.Notices[0]

			// Restart before the notice is in the chat log: the same saved
			// notice is sent again, not a new one.
			svc2, sender2, n2 := env.restart(t)
			n2.Flush(ctx)
			resent := sender2.calls()
			if len(resent) != 1 {
				t.Fatalf("sent %d notices after restart, want 1: %+v", len(resent), resent)
			}
			if len(resent[0].Job.Notices) != 1 || resent[0].Job.Notices[0] != noticeID {
				t.Fatalf("resent notice ids = %v, want [%s]", resent[0].Job.Notices, noticeID)
			}
			if resent[0].Job.Agents[0].Event != wantEvent {
				t.Fatalf("resent event = %+v", resent[0].Job.Agents[0])
			}
			// The state of the record persisted: observing again/reconciling
			// makes no new notice.
			if kind == "ask" {
				if _, err := svc2.Observe(ctx, res.ID); err != nil {
					t.Fatalf("Observe after restart: %v", err)
				}
			}
			if kind == "death" {
				if _, err := svc2.Reconcile(ctx); err != nil {
					t.Fatalf("Reconcile after restart: %v", err)
				}
			}
			n2.Flush(ctx)
			if got := len(sender2.calls()); got != 1 {
				t.Fatalf("a second flush/event sent again: %d sends", got)
			}

			// Once the id is in the chat log the notice is heard and removed.
			env.heard.mark("ses_1", noticeID)
			n2.Flush(ctx)
			if got := len(sender2.calls()); got != 1 {
				t.Fatalf("heard notice sent again: %d sends", got)
			}
			if open := svc2.ChatFor("ses_1").OpenNotices; len(open) != 0 {
				t.Fatalf("open notices after heard = %d, want 0", len(open))
			}
			_, sender3, n3 := env.restart(t)
			n3.Flush(ctx)
			if got := len(sender3.calls()); got != 0 {
				t.Fatalf("heard notice sent after another restart: %+v", sender3.calls())
			}
		})
	}
}

// TestNoticeStepsAcrossRestart covers a restart in each step of a notice:
// saved before it is sent, failed before it is heard, and heard.
func TestNoticeStepsAcrossRestart(t *testing.T) {
	env := newNoticeEnv(t, wbConfig(nil, claudeRow("ask")))
	ctx := context.Background()
	res := env.start(t, "Steps")

	// Step 1: saved but never sent; the restart sends it once.
	if !env.notices.AddNotice(Notice{
		Key: res.ID + "|finished|before-send", Chat: "ses_1", AgentID: res.ID, Name: "Steps",
		Event: EventFinished, Label: "Steps finished",
	}) {
		t.Fatal("notice was not saved")
	}
	svc2, sender2, n2 := env.restart(t)
	if got := len(env.sender.calls()); got != 0 {
		t.Fatalf("sent %d before restart, want 0", got)
	}
	n2.Flush(ctx)
	calls := sender2.calls()
	if len(calls) != 1 || len(calls[0].Job.Notices) != 1 {
		t.Fatalf("after restart sent = %+v, want one notice", calls)
	}
	noticeID := calls[0].Job.Notices[0]

	// Step 2: a sender failure keeps it open and a restart tries again.
	env.heard.mark("ses_1") // still not heard
	sender3 := &fakeNoticeSender{err: fmt.Errorf("registry busy")}
	// Recreate a notice layer over svc2's open notice with the failing sender.
	svc2.opts.Notify = nil
	n3 := NewNotices(svc2, NoticesOptions{Sender: sender3, Heard: env.heard, Now: env.clock.Now})
	n3.Flush(ctx)
	if got := len(sender3.calls()); got != 0 {
		t.Fatalf("failed sender recorded %d calls", got)
	}
	if open := svc2.ChatFor("ses_1").OpenNotices; len(open) != 1 {
		t.Fatalf("open notices after failed send = %d, want 1", len(open))
	}
	svc4, sender4, n4 := env.restart(t)
	n4.Flush(ctx)
	calls4 := sender4.calls()
	if len(calls4) != 1 || len(calls4[0].Job.Notices) != 1 || calls4[0].Job.Notices[0] != noticeID {
		t.Fatalf("after failed send restart = %+v, want same notice %s", calls4, noticeID)
	}

	// Step 3: once heard, another restart sends nothing.
	env.heard.mark("ses_1", noticeID)
	n4.Flush(ctx)
	_, sender5, n5 := env.restart(t)
	n5.Flush(ctx)
	if got := len(sender5.calls()); got != 0 {
		t.Fatalf("heard notice sent after restart: %+v", sender5.calls())
	}
	_ = svc4
}

// TestNoticesJoin covers AC-WBA-009 REQ-WBA-032: close events join one wake,
// and events waiting while a notice is on its way join the next wake.
func TestNoticesJoin(t *testing.T) {
	env := newNoticeEnv(t, wbConfig(nil, claudeRow("ask")))
	ctx := context.Background()
	a := env.start(t, "Alpha")
	b := env.start(t, "Beta")

	env.core.setPermissionDialog(a.WorkbenchSession, "git push origin main", permissionDialog("git push origin main"))
	env.core.setPermissionDialog(b.WorkbenchSession, "git push origin release", permissionDialog("git push origin release"))
	if _, err := env.svc.Observe(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.Observe(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	env.notices.Flush(ctx)
	calls := env.sender.calls()
	if len(calls) != 1 {
		t.Fatalf("sent %d notices for two close events, want 1", len(calls))
	}
	if len(calls[0].Job.Agents) != 2 || len(calls[0].Job.Notices) != 2 {
		t.Fatalf("joined job = %+v, want 2 events and 2 notices", calls[0].Job)
	}
	seen := map[string]bool{}
	for _, entry := range calls[0].Job.Agents {
		seen[entry.ID] = true
		if entry.Event != EventAsk {
			t.Fatalf("event = %+v, want ask", entry)
		}
	}
	if !seen[a.ID] || !seen[b.ID] {
		t.Fatalf("agents = %+v, want both agents", calls[0].Job.Agents)
	}
	firstIDs := append([]string(nil), calls[0].Job.Notices...)

	// Two more events arrive while the first notice is still on its way.
	env.core.setPermissionDialog(a.WorkbenchSession, "git push origin second", permissionDialog("git push origin second"))
	env.core.setPermissionDialog(b.WorkbenchSession, "git push origin third", permissionDialog("git push origin third"))
	if _, err := env.svc.Observe(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.Observe(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	env.notices.Flush(ctx)
	if got := len(env.sender.calls()); got != 1 {
		t.Fatalf("sent %d notices while one was still on its way, want 1", got)
	}

	// Once the first is heard, the waiting events join the next wake.
	env.heard.mark("ses_1", firstIDs...)
	env.notices.Flush(ctx)
	calls = env.sender.calls()
	if len(calls) != 2 {
		t.Fatalf("sent %d notices, want 2", len(calls))
	}
	if len(calls[1].Job.Agents) != 2 || len(calls[1].Job.Notices) != 2 {
		t.Fatalf("next joined job = %+v, want 2 events and 2 notices", calls[1].Job)
	}
	for _, id := range calls[1].Job.Notices {
		for _, old := range firstIDs {
			if id == old {
				t.Fatalf("new notice reused id %q", id)
			}
		}
	}
}

// TestOwnStopIsQuiet covers AC-WBA-009 REQ-WBA-033: a stop by the Lana agent
// or the owner makes no notice and wakes nobody.
func TestOwnStopIsQuiet(t *testing.T) {
	env := newNoticeEnv(t, wbConfig(nil, claudeRow("ask")))
	ctx := context.Background()
	a := env.start(t, "Own stop")
	if _, err := env.svc.Stop(ctx, env.call, a.ID); err != nil {
		t.Fatalf("Stop by agent: %v", err)
	}
	// The core session is gone after the stop; neither Reconcile nor the
	// watcher may turn it into a death notice.
	env.core.removeSession(a.WorkbenchSession)
	if _, err := env.svc.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	env.notices.Tick(ctx)
	env.notices.Flush(ctx)
	if calls := env.sender.calls(); len(calls) != 0 {
		t.Fatalf("own stop made notices: %+v", calls)
	}

	b := env.start(t, "Owner stop")
	ownerCall := Caller{Owner: true, Chat: "ses_1"}
	if _, err := env.svc.Stop(ctx, ownerCall, b.ID); err != nil {
		t.Fatalf("Stop by owner: %v", err)
	}
	env.core.removeSession(b.WorkbenchSession)
	env.notices.Tick(ctx)
	env.svc.Reconcile(ctx) //nolint:errcheck
	env.notices.Flush(ctx)
	if calls := env.sender.calls(); len(calls) != 0 {
		t.Fatalf("owner stop made notices: %+v", calls)
	}
	if open := env.svc.ChatFor("ses_1").OpenNotices; len(open) != 0 {
		t.Fatalf("open notices after quiet stops = %d", len(open))
	}
}

// TestWakeLimit covers AC-WBA-009 REQ-WBA-034: after 20 wakes without a new
// owner message the chat gets one wake limit card and stays quiet, and a new
// owner message resets the counter.
func TestWakeLimit(t *testing.T) {
	env := newNoticeEnv(t, wbConfig(nil, claudeRow("ask")))
	ctx := context.Background()
	res := env.start(t, "Busy")

	// The fake log records every sent notice at once, as an idle turn does.
	env.sender.onSend = func(chat string, job core.JobNotice) {
		env.heard.mark(chat, job.Notices...)
	}
	for i := 0; i < WakeLimit; i++ {
		askID := fmt.Sprintf("ask_wake_%d", i)
		env.setAsk(t, res.ID, askID)
		if !env.notices.AddNotice(Notice{
			Key: res.ID + "|ask|" + askID, Chat: "ses_1", AgentID: res.ID, Name: "Busy",
			Agent: core.WorkbenchAgentClaudeCode, Event: EventAsk, AskID: askID, Label: "Busy needs you",
		}) {
			t.Fatalf("notice %d was not saved", i)
		}
		env.notices.Flush(ctx)
	}
	calls := env.sender.calls()
	if len(calls) != WakeLimit {
		t.Fatalf("sent %d wakes, want %d", len(calls), WakeLimit)
	}
	if env.svc.ChatFor("ses_1").WakeCounter != WakeLimit {
		t.Fatalf("wake counter = %d, want %d", env.svc.ChatFor("ses_1").WakeCounter, WakeLimit)
	}

	// Wake 21 gives one card that says so instead of a normal wake.
	env.setAsk(t, res.ID, "ask_wake_21")
	if !env.notices.AddNotice(Notice{
		Key: res.ID + "|ask|ask_wake_21", Chat: "ses_1", AgentID: res.ID, Name: "Busy",
		Agent: core.WorkbenchAgentClaudeCode, Event: EventAsk, AskID: "ask_wake_21", Label: "Busy needs you",
	}) {
		t.Fatal("21st notice was not saved")
	}
	env.notices.Flush(ctx)
	calls = env.sender.calls()
	if len(calls) != WakeLimit+1 {
		t.Fatalf("sent %d wakes after 21 events, want %d", len(calls), WakeLimit+1)
	}
	card := calls[WakeLimit]
	if len(card.Job.Agents) != 1 || card.Job.Agents[0].Event != EventWakeLimit {
		t.Fatalf("21st job = %+v, want one wake_limit card", card.Job)
	}
	if !strings.Contains(strings.ToLower(card.Job.Label), "20 wakes") {
		t.Fatalf("card label = %q, want it to say the wake limit was reached", card.Job.Label)
	}
	if !strings.Contains(card.Text, "coding agent") {
		t.Fatalf("card text = %q", card.Text)
	}

	// Events after the card stay quiet.
	env.setAsk(t, res.ID, "ask_wake_22")
	if !env.notices.AddNotice(Notice{
		Key: res.ID + "|ask|ask_wake_22", Chat: "ses_1", AgentID: res.ID, Name: "Busy",
		Event: EventAsk, AskID: "ask_wake_22", Label: "Busy needs you",
	}) {
		t.Fatal("22nd notice was not saved")
	}
	env.notices.Flush(ctx)
	if got := len(env.sender.calls()); got != WakeLimit+1 {
		t.Fatalf("sent %d wakes after the limit card, want %d", got, WakeLimit+1)
	}

	// A new owner message resets the counter.
	env.owner.add("ses_1", "go on then", env.clock.Now().Add(time.Second))
	env.notices.Flush(ctx)
	if env.svc.ChatFor("ses_1").WakeCounter != 0 {
		t.Fatalf("wake counter after owner message = %d, want 0", env.svc.ChatFor("ses_1").WakeCounter)
	}
	env.setAsk(t, res.ID, "ask_wake_23")
	if !env.notices.AddNotice(Notice{
		Key: res.ID + "|ask|ask_wake_23", Chat: "ses_1", AgentID: res.ID, Name: "Busy",
		Event: EventAsk, AskID: "ask_wake_23", Label: "Busy needs you",
	}) {
		t.Fatal("notice after owner message was not saved")
	}
	env.notices.Flush(ctx)
	if got := len(env.sender.calls()); got != WakeLimit+2 {
		t.Fatalf("sent %d wakes after owner reset, want %d", got, WakeLimit+2)
	}
}

func TestNoticeTextDataAndLimit(t *testing.T) {
	long := strings.Repeat("x", noticeOutputLimit+500)
	job, text := buildNoticeJob("ses_1", []Notice{{
		ID: "ntc_1", Chat: "ses_1", AgentID: "ca_1", Name: "Import cURL",
		Event: EventFinished, Label: "Import cURL finished", Output: long,
	}}, false)
	if job.Kind != NoticeKindCodingAgent || len(job.Notices) != 1 || len(job.Agents) != 1 {
		t.Fatalf("job = %+v", job)
	}
	if len(job.Tail) > noticeOutputLimit {
		t.Fatalf("tail length = %d, want at most %d", len(job.Tail), noticeOutputLimit)
	}
	if strings.Contains(text, long) {
		t.Fatal("notice text carried more than 2 KiB of output")
	}
	if !strings.Contains(text, "data from a coding agent") || !strings.Contains(text, "<coding-agent-data>") {
		t.Fatalf("notice text does not mark output as data: %q", text)
	}
}

func TestNoticeKilledAgentWithShellAliveIsFailed(t *testing.T) {
	env := newNoticeEnv(t, wbConfig(nil, claudeRow("ask")))
	ctx := context.Background()
	res := env.start(t, "Killed")

	// The coding agent process was killed while the pane's shell stays open:
	// the pane is not exited, but no agent runs in it any more.
	env.core.setScreen(res.WorkbenchSession, PaneScreen{
		Ready: true, InputEmpty: true, State: "idle", Lines: []string{"$ "},
	})
	env.core.setSession(res.WorkbenchSession, func(sess *workbench.Session) {
		sess.State = "idle"
		sess.Agent = ""
		sess.AgentState = ""
	})

	env.notices.Tick(ctx)
	detail, err := env.svc.Read(ctx, env.call, res.ID, 20)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if detail.State != StateFailed {
		t.Fatalf("state after killed agent = %q (error %q), want failed", detail.State, detail.Error)
	}
	if !strings.Contains(detail.Error, "exited") {
		t.Fatalf("error = %q, want the agent exited message", detail.Error)
	}

	// Advancing past FinishIdle must not turn it into Done or send a finished notice.
	env.clock.Advance(3*time.Second + time.Millisecond)
	env.notices.Tick(ctx)
	env.notices.Flush(ctx)
	calls := env.sender.calls()
	if len(calls) != 1 {
		t.Fatalf("sent %d notices, want 1 failed notice: %+v", len(calls), calls)
	}
	if len(calls[0].Job.Agents) != 1 || calls[0].Job.Agents[0].Event != EventFailed {
		t.Fatalf("notice event = %+v, want failed (died)", calls[0].Job.Agents)
	}
	if !strings.Contains(strings.ToLower(calls[0].Job.Label), "failed") {
		t.Fatalf("notice label = %q, want a failed/died label", calls[0].Job.Label)
	}
}

func setupDoneAgent(t *testing.T) (*noticeEnv, Result) {
	t.Helper()
	env := newNoticeEnv(t, wbConfig(nil, claudeRow("ask")))
	ctx := context.Background()
	res := env.start(t, "Revive")
	env.core.setScreen(res.WorkbenchSession, PaneScreen{
		Ready: true, InputEmpty: true, State: "idle", Lines: []string{"done"},
	})
	env.notices.Tick(ctx)
	env.clock.Advance(3*time.Second + time.Millisecond)
	env.notices.Tick(ctx)
	env.notices.Flush(ctx)
	calls := env.sender.calls()
	if len(calls) != 1 {
		t.Fatalf("finish notices = %d, want 1", len(calls))
	}
	for _, nid := range calls[0].Job.Notices {
		env.heard.mark("ses_1", nid)
	}
	env.notices.Flush(ctx)
	return env, res
}

func TestDoneAgentMessageRevivesAndIsWatched(t *testing.T) {
	ctx := context.Background()
	t.Run("ask is seen", func(t *testing.T) {
		env, res := setupDoneAgent(t)
		dlg := questionDialog("Which color should the header be?")
		env.core.setScreen(res.WorkbenchSession, PaneScreen{State: StateWorking, Dialog: dlg})
		env.notices.Tick(ctx)
		env.notices.Flush(ctx)
		calls := env.sender.calls()
		if len(calls) != 2 || len(calls[1].Job.Agents) != 1 || calls[1].Job.Agents[0].Event != EventAsk {
			t.Fatalf("notices after Done message = %+v, want an ask notice", calls)
		}
	})
	t.Run("finish is seen", func(t *testing.T) {
		env, res := setupDoneAgent(t)
		env.clock.Advance(time.Second)
		now := env.clock.Now()
		env.core.setSession(res.WorkbenchSession, func(sess *workbench.Session) { sess.LastOutput = now })
		env.core.setScreen(res.WorkbenchSession, PaneScreen{State: "working", Lines: []string{"working"}})
		env.notices.Tick(ctx)
		detail, err := env.svc.Read(ctx, env.call, res.ID, 20)
		if err != nil || detail.State != StateWorking {
			t.Fatalf("after message state = %q err=%v, want working", detail.State, err)
		}
		env.core.setScreen(res.WorkbenchSession, PaneScreen{
			Ready: true, InputEmpty: true, State: "idle", Lines: []string{"done again"},
			TranscriptMarker: "second turn",
		})
		env.notices.Tick(ctx)
		env.clock.Advance(3*time.Second + time.Millisecond)
		env.notices.Tick(ctx)
		env.notices.Flush(ctx)
		calls := env.sender.calls()
		if len(calls) != 2 || len(calls[1].Job.Agents) != 1 || calls[1].Job.Agents[0].Event != EventFinished {
			t.Fatalf("notices after second finish = %+v, want a finished notice", calls)
		}
		// The finished agent stays done: stale working screens and old output
		// must not wake it again in a loop.
		env.core.setScreen(res.WorkbenchSession, PaneScreen{State: "working", Lines: []string{"stale"}})
		env.notices.Tick(ctx)
		env.notices.Tick(ctx)
		env.notices.Flush(ctx)
		if calls2 := env.sender.calls(); len(calls2) != 2 {
			t.Fatalf("finished agent woke again: %+v", calls2)
		}
	})
	t.Run("death is seen", func(t *testing.T) {
		env, res := setupDoneAgent(t)
		env.clock.Advance(time.Second)
		now := env.clock.Now()
		env.core.setSession(res.WorkbenchSession, func(sess *workbench.Session) { sess.LastOutput = now })
		env.core.setScreen(res.WorkbenchSession, PaneScreen{State: "working", Lines: []string{"working"}})
		env.notices.Tick(ctx)
		env.core.setSession(res.WorkbenchSession, func(sess *workbench.Session) {
			sess.State = "exited"
			sess.ExitCode = 2
			sess.Agent = ""
		})
		env.notices.Tick(ctx)
		env.notices.Flush(ctx)
		calls := env.sender.calls()
		if len(calls) != 2 || len(calls[1].Job.Agents) != 1 || calls[1].Job.Agents[0].Event != EventFailed {
			t.Fatalf("notices after death = %+v, want a failed notice", calls)
		}
	})
}
