package claudecode

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
)

const (
	tasksLine   = `{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1","task_type":"local_bash"}]}`
	noTasksLine = `{"type":"system","subtype":"background_tasks_changed","tasks":[]}`
)

func (h *harness) proc(sid string) *process {
	h.rt.mu.Lock()
	defer h.rt.mu.Unlock()
	return h.rt.procs[sid]
}

func texts(events []core.RuntimeEvent) string {
	var out []string
	for _, ev := range events {
		if ev.Kind == core.RuntimeAssistantMessage {
			out = append(out, ev.Text)
		}
	}
	return strings.Join(out, "|")
}

// AC-CCR-011: after a resume Claude Code first ends a turn of its own about
// the background task that was cut off. The owner's turn goes on.
func TestNotificationResultDoesNotEndTheTurn(t *testing.T) {
	h := newHarness(t, "notification_first.jsonl", Options{})
	events, err := h.run(context.Background(), h.turn("s1"))
	if err != nil {
		t.Fatal(err)
	}
	if got := texts(events); got != "the answer" {
		t.Fatalf("texts = %q", got)
	}
	usages := 0
	for _, ev := range events {
		if ev.Kind == core.RuntimeUsage {
			usages++
			if ev.Usage.InputTokens != 13 || ev.Usage.OutputTokens != 5 || ev.CostUSD < 0.00299 || ev.CostUSD > 0.00301 {
				t.Fatalf("usage = %+v, cost %v", ev.Usage, ev.CostUSD)
			}
		}
	}
	if usages != 1 {
		t.Fatalf("%d usage events", usages)
	}
	users := h.stdinOf("user")
	if len(users) != 1 || !isUUID(users[0]["uuid"].(string)) {
		t.Fatalf("user messages = %v", users)
	}
}

// AC-CCR-011: the result of an earlier message does not end the turn of a
// message that still waits, or every later answer would be one message late.
func TestEarlierResultDoesNotEndTheTurn(t *testing.T) {
	h := newHarness(t, "earlier_result.jsonl", Options{})
	events, err := h.run(context.Background(), h.turn("s1"))
	if err != nil {
		t.Fatal(err)
	}
	if got := texts(events); got != "the earlier answer|the answer" {
		t.Fatalf("texts = %q", got)
	}
}

// AC-CCR-011: Claude Code answers a message that arrives during a turn of its
// own inside that turn, so there is only the notification's result.
func TestNotificationResultWithTheMessageEndsTheTurn(t *testing.T) {
	h := newHarness(t, "notification_joined.jsonl", Options{})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	events, err := h.run(ctx, h.turn("s1"))
	if err != nil {
		t.Fatal(err)
	}
	if got := texts(events); got != "the server stopped|the answer" {
		t.Fatalf("texts = %q", got)
	}
	if end := endOf(t, events); end.StopReason != core.RuntimeStopEndTurn {
		t.Fatalf("end = %+v", end)
	}
}

// A cancel before Claude Code took the message up stops the process, or the
// message would still run later.
func TestCancelBeforeTheMessageIsReadStopsTheProcess(t *testing.T) {
	h := newHarness(t, "notification_unread.jsonl", Options{})
	rec := newRecorder()
	turn := h.turn("s1")
	turn.Emit = rec.emit
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errc := make(chan error, 1)
	go func() { errc <- h.rt.RunTurn(ctx, turn) }()
	rec.waitKind(t, core.RuntimeAssistantMessage)
	p := h.proc("s1")
	cancel()
	select {
	case err := <-errc:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("turn did not end")
	}
	if end := endOf(t, rec.all()); end.StopReason != core.RuntimeStopCancelled {
		t.Fatalf("end = %+v", end)
	}
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		t.Fatal("process still runs with the unread message")
	}
}

// AC-CCR-012: a permission request outside a turn is denied, not left open.
func TestControlRequestOutsideATurnIsRefused(t *testing.T) {
	h := newHarness(t, "hi.jsonl", Options{})
	if _, err := h.run(context.Background(), h.turn("s1")); err != nil {
		t.Fatal(err)
	}
	p := h.proc("s1")
	p.dispatch([]byte(`{"type":"control_request","request_id":"late-1","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"ls"}}}`))
	p.dispatch([]byte(`{"type":"control_request","request_id":"late-2","request":{"subtype":"hook_callback"}}`))
	deadline := time.Now().Add(5 * time.Second)
	for {
		answers := map[string]map[string]any{}
		for _, line := range h.stdinOf("control_response") {
			resp, _ := line["response"].(map[string]any)
			id, _ := resp["request_id"].(string)
			answers[id] = resp
		}
		if len(answers) == 2 {
			body, _ := answers["late-1"]["response"].(map[string]any)
			if body["behavior"] != "deny" || body["message"] != refusedOutsideTurn {
				t.Fatalf("permission answer = %v", answers["late-1"])
			}
			if answers["late-2"]["subtype"] != "error" {
				t.Fatalf("other answer = %v", answers["late-2"])
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("answers = %v", answers)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// AC-CCR-013: background tasks keep an idle process, up to a limit.
func TestBackgroundTasksKeepTheIdleProcess(t *testing.T) {
	run := func(t *testing.T, opts Options) (*harness, *process) {
		h := newHarness(t, "hi.jsonl", opts)
		if _, err := h.run(context.Background(), h.turn("s1")); err != nil {
			t.Fatal(err)
		}
		p := h.proc("s1")
		p.dispatch([]byte(tasksLine))
		return h, p
	}
	gone := func(t *testing.T, p *process) {
		t.Helper()
		select {
		case <-p.done:
		case <-time.After(5 * time.Second):
			t.Fatal("process did not exit")
		}
	}
	t.Run("until the task ends", func(t *testing.T) {
		_, p := run(t, Options{IdleTimeout: 200 * time.Millisecond})
		select {
		case <-p.done:
			t.Fatal("process stopped with a task running")
		case <-time.After(700 * time.Millisecond):
		}
		p.dispatch([]byte(noTasksLine))
		gone(t, p)
	})
	t.Run("until the limit", func(t *testing.T) {
		_, p := run(t, Options{IdleTimeout: 200 * time.Millisecond, BackgroundTimeout: 500 * time.Millisecond})
		gone(t, p)
	})
}

// AC-CCR-013: another chat does not stop a process with background tasks, and
// at most maxBackgroundProcs stay that way.
func TestBackgroundTasksSurviveOtherSessions(t *testing.T) {
	h := newHarness(t, "hi.jsonl", Options{MaxConcurrent: 1})
	var kept []*process
	for i := 0; i < maxBackgroundProcs+2; i++ {
		sid := "s" + string(rune('a'+i))
		if _, err := h.run(context.Background(), h.turn(sid)); err != nil {
			t.Fatal(err)
		}
		p := h.proc(sid)
		p.dispatch([]byte(tasksLine))
		kept = append(kept, p)
	}
	if _, err := h.run(context.Background(), h.turn("last")); err != nil {
		t.Fatal(err)
	}
	for i, p := range kept {
		p.mu.Lock()
		stopping := p.stopping
		p.mu.Unlock()
		if want := i < 2; stopping != want {
			t.Fatalf("process %d: stopping = %v, want %v", i, stopping, want)
		}
	}
}
