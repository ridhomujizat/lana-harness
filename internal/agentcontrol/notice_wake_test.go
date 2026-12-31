package agentcontrol

import (
	"context"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/workbench"
)

func setupDoneWithMarker(t *testing.T, marker string) (*noticeEnv, Result) {
	t.Helper()
	env := newNoticeEnv(t, wbConfig(nil, claudeRow("ask")))
	ctx := context.Background()
	res := env.start(t, "Revive")
	env.core.setScreen(res.WorkbenchSession, PaneScreen{
		Ready: true, InputEmpty: true, State: "idle", Lines: []string{"done"},
		TranscriptMarker: marker,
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

// A redraw of a Done agent's terminal (attach, resize, repaint) changes
// LastOutput and the screen rows but is not a new turn: it must not revive the
// agent or send another finished notice.
func TestDoneAgentRedrawDoesNotWakeAgain(t *testing.T) {
	ctx := context.Background()
	env, res := setupDoneWithMarker(t, "turn-1")

	env.clock.Advance(time.Second)
	now := env.clock.Now()
	env.core.setSession(res.WorkbenchSession, func(sess *workbench.Session) { sess.LastOutput = now })
	env.core.setScreen(res.WorkbenchSession, PaneScreen{
		Ready: true, InputEmpty: true, State: "idle",
		Lines:            []string{"done", "redrawn after attach", "status line late"},
		TranscriptMarker: "turn-1",
	})
	env.notices.Tick(ctx)
	detail, err := env.svc.Read(ctx, env.call, res.ID, 20)
	if err != nil || detail.State != StateDone {
		t.Fatalf("after redraw state = %q err=%v, want done", detail.State, err)
	}

	// A late status line alone is not a working state.
	env.clock.Advance(time.Second)
	now = env.clock.Now()
	env.core.setSession(res.WorkbenchSession, func(sess *workbench.Session) { sess.LastOutput = now })
	env.core.setScreen(res.WorkbenchSession, PaneScreen{
		Ready: true, InputEmpty: true, State: "idle", Status: "Working…",
		Lines:            []string{"done", "late status"},
		TranscriptMarker: "turn-1",
	})
	env.notices.Tick(ctx)
	env.clock.Advance(4 * time.Second)
	env.notices.Tick(ctx)
	env.notices.Flush(ctx)
	if calls := env.sender.calls(); len(calls) != 1 {
		t.Fatalf("notices after redraw/status = %d, want only the first finish", len(calls))
	}
	detail, err = env.svc.Read(ctx, env.call, res.ID, 20)
	if err != nil || detail.State != StateDone {
		t.Fatalf("after late status state = %q err=%v, want done", detail.State, err)
	}
}

func TestDoneAgentRevivesOnlyOnNewTurnProof(t *testing.T) {
	ctx := context.Background()

	t.Run("working state", func(t *testing.T) {
		env, res := setupDoneWithMarker(t, "turn-1")
		env.core.setScreen(res.WorkbenchSession, PaneScreen{
			State: "working", Lines: []string{"working"}, TranscriptMarker: "turn-1",
		})
		env.notices.Tick(ctx)
		detail, err := env.svc.Read(ctx, env.call, res.ID, 20)
		if err != nil || detail.State != StateWorking {
			t.Fatalf("after working state = %q err=%v, want working", detail.State, err)
		}
	})

	t.Run("new transcript turn", func(t *testing.T) {
		env, res := setupDoneWithMarker(t, "turn-1")
		env.core.setScreen(res.WorkbenchSession, PaneScreen{
			Ready: true, InputEmpty: true, State: "idle",
			Lines:            []string{"new owner message"},
			TranscriptMarker: "turn-2",
		})
		env.notices.Tick(ctx)
		detail, err := env.svc.Read(ctx, env.call, res.ID, 20)
		if err != nil || detail.State != StateWorking {
			t.Fatalf("after new transcript turn = %q err=%v, want working", detail.State, err)
		}
		// The new turn finishes once, with a new notice key.
		env.clock.Advance(3*time.Second + time.Millisecond)
		env.notices.Tick(ctx)
		env.notices.Flush(ctx)
		calls := env.sender.calls()
		if len(calls) != 2 || calls[1].Job.Agents[0].Event != EventFinished {
			t.Fatalf("notices after new turn finished = %+v, want a second finished notice", calls)
		}
		for _, nid := range calls[1].Job.Notices {
			env.heard.mark("ses_1", nid)
		}
		env.notices.Flush(ctx)
		// A redraw of the finished agent still does not wake it again.
		env.clock.Advance(time.Second)
		now := env.clock.Now()
		env.core.setSession(res.WorkbenchSession, func(sess *workbench.Session) { sess.LastOutput = now })
		env.core.setScreen(res.WorkbenchSession, PaneScreen{
			Ready: true, InputEmpty: true, State: "idle",
			Lines:            []string{"done", "redraw"},
			TranscriptMarker: "turn-2",
		})
		env.notices.Tick(ctx)
		env.clock.Advance(4 * time.Second)
		env.notices.Tick(ctx)
		env.notices.Flush(ctx)
		if calls2 := env.sender.calls(); len(calls2) != 2 {
			t.Fatalf("redraw after second finish woke again: %+v", calls2)
		}
	})

	t.Run("panel or terminal message is watched again", func(t *testing.T) {
		env, res := setupDoneWithMarker(t, "turn-1")
		env.core.setScreen(res.WorkbenchSession, PaneScreen{
			State: "working", Lines: []string{"working on new message"}, TranscriptMarker: "turn-2",
		})
		env.notices.Tick(ctx)
		env.core.setScreen(res.WorkbenchSession, PaneScreen{
			Ready: true, InputEmpty: true, State: "idle",
			Lines: []string{"answer to new message"}, TranscriptMarker: "turn-2",
		})
		env.notices.Tick(ctx)
		env.clock.Advance(3*time.Second + time.Millisecond)
		env.notices.Tick(ctx)
		env.notices.Flush(ctx)
		calls := env.sender.calls()
		if len(calls) != 2 || calls[1].Job.Agents[0].Event != EventFinished {
			t.Fatalf("notices after panel/terminal message = %+v, want second finish", calls)
		}
	})
}
