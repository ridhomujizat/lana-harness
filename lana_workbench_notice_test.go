package lana

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/config"
	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/agentcontrol"
	"github.com/ridhomujizat/lana-harness/providers/mock"
)

// TestNoticeOnClaudeCodeRuntime covers AC-WBA-010: finish, ask and death each
// wake the owning chat once through the job notice path when the Lana agent
// runs on the Claude Code runtime, and a daemon restart before the heard mark
// sends nothing new.
func TestNoticeOnClaudeCodeRuntime(t *testing.T) {
	bin := buildFakeClaude(t)
	fixture, err := filepath.Abs(filepath.Join("runtime", "claudecode", "testdata", "hi.jsonl"))
	if err != nil {
		t.Fatal(err)
	}

	for _, event := range []string{agentcontrol.EventFinished, agentcontrol.EventAsk, agentcontrol.EventFailed} {
		t.Run(event, func(t *testing.T) {
			logPath := filepath.Join(t.TempDir(), "fake.jsonl")
			t.Setenv("FAKECLAUDE_LOG", logPath)
			t.Setenv("FAKECLAUDE_FIXTURE", fixture)

			home := t.TempDir()
			cfg := claudeAgentConfig(bin, t.TempDir(), "")
			st := openRouterTestStore(t)
			rt, err := New(context.Background(), Options{
				Home: home, Store: st, Layers: []config.Layer{{Name: "test", TOML: []byte(cfg)}},
			})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			if rt.agentNotices == nil {
				_ = rt.Close()
				t.Fatal("runtime has no coding agent notice layer")
			}
			ctx := context.Background()
			info, err := rt.CreateChannelSession(ctx, "web", "owner-"+event, "claude")
			if err != nil {
				_ = rt.Close()
				t.Fatalf("CreateChannelSession: %v", err)
			}
			askID := ""
			if event == agentcontrol.EventAsk {
				askID = "ask_1234"
			}
			notice := agentcontrol.Notice{
				Key: "ca_test|" + event + "|1", Chat: info.ID, AgentID: "ca_test", Name: "Import cURL",
				Agent: core.WorkbenchAgentClaudeCode, Event: event, AskID: askID,
				Label: "Import cURL needs you",
			}
			if !rt.agentNotices.AddNotice(notice) {
				_ = rt.Close()
				t.Fatal("notice was not saved")
			}
			rt.agentNotices.Flush(ctx)
			sent := rt.AgentControl().ChatFor(info.ID).OpenNotices
			if len(sent) != 1 {
				_ = rt.Close()
				t.Fatalf("open notices after flush = %d, want 1", len(sent))
			}
			var stored agentcontrol.Notice
			if err := json.Unmarshal(sent[0], &stored); err != nil {
				_ = rt.Close()
				t.Fatal(err)
			}
			noticeID := stored.ID

			// The Claude Code turn receives the job notice once.
			var got []core.JobNotice
			waitFor(t, "claude job notice", func() bool {
				events, herr := rt.History(ctx, info.ID)
				if herr != nil {
					return false
				}
				var ended, matched bool
				got = got[:0]
				for _, ev := range events {
					if ev.Kind == core.KindTurnEnd {
						ended = true
					}
					if ev.Kind != core.KindUserMessage {
						continue
					}
					var msg core.UserMessage
					if json.Unmarshal(ev.Payload, &msg) != nil || msg.Job == nil {
						continue
					}
					if msg.Job.Kind == agentcontrol.NoticeKindCodingAgent {
						got = append(got, *msg.Job)
						if len(msg.Job.Notices) == 1 && msg.Job.Notices[0] == noticeID {
							matched = true
						}
					}
				}
				return ended && matched
			})
			if len(got) != 1 {
				_ = rt.Close()
				t.Fatalf("stored coding agent notices = %d, want 1: %+v", len(got), got)
			}
			job := got[0]
			if len(job.Agents) != 1 || job.Agents[0].ID != "ca_test" || job.Agents[0].Event != event {
				_ = rt.Close()
				t.Fatalf("job = %+v", job)
			}
			if event == agentcontrol.EventAsk && job.Agents[0].AskID != askID {
				_ = rt.Close()
				t.Fatalf("ask_id = %q, want %q", job.Agents[0].AskID, askID)
			}
			if job.ID != "ca_test" || job.Command != "Import cURL" || job.Label == "" {
				_ = rt.Close()
				t.Fatalf("job identity = %+v", job)
			}
			beforeStarts := len(fakeClaudeStarts(t, logPath))
			if beforeStarts != 1 {
				_ = rt.Close()
				t.Fatalf("claude starts = %d, want 1", beforeStarts)
			}

			// A restart sees the notice in the log (heard) and sends nothing
			// again.
			if err := rt.Close(); err != nil {
				t.Fatal(err)
			}
			rt2, err := New(context.Background(), Options{
				Home: home, Store: st, Layers: []config.Layer{{Name: "test", TOML: []byte(cfg)}},
			})
			if err != nil {
				t.Fatalf("New restart: %v", err)
			}
			defer func() { _ = rt2.Close() }()
			if rt2.agentNotices == nil {
				t.Fatal("restarted runtime has no coding agent notice layer")
			}
			rt2.agentNotices.Flush(ctx)
			// Give a wrongly sent wake turn time to start.
			time.Sleep(150 * time.Millisecond)
			if after := len(fakeClaudeStarts(t, logPath)); after != beforeStarts {
				t.Fatalf("claude starts after restart = %d, want %d (notice sent twice)", after, beforeStarts)
			}
			if open := rt2.AgentControl().ChatFor(info.ID).OpenNotices; len(open) != 0 {
				t.Fatalf("open notices after heard check = %d, want 0", len(open))
			}
			// The heard check reads the stored job.notices proof.
			events, err := rt2.History(ctx, info.ID)
			if err != nil {
				t.Fatal(err)
			}
			foundProof := false
			for _, ev := range events {
				if ev.Kind != core.KindUserMessage {
					continue
				}
				var msg core.UserMessage
				if json.Unmarshal(ev.Payload, &msg) == nil && msg.Job != nil {
					for _, id := range msg.Job.Notices {
						if id == noticeID {
							foundProof = true
						}
					}
				}
			}
			if !foundProof {
				t.Fatal("the stored notice has no job.notices proof")
			}
		})
	}
}

// TestNoticeStepsBuiltInRuntime covers the T-006 verify line for the built-in
// runtime: a notice saved before a restart is sent once after it, and once the
// chat log proves it was heard no later restart sends it again.
func TestNoticeStepsBuiltInRuntime(t *testing.T) {
	home := t.TempDir()
	st := openRouterTestStore(t)
	text, end := "done", "end_turn"
	cfg := `
[providers.mock]
kind = "openai_compat"
base_url = "mock://local"

[agents.coder]
toolset = "custom"
provider = "mock"
model = "m"

[[routes]]
channel = "web"
agent = "coder"
`
	newRuntime := func() *Runtime {
		rt, err := New(context.Background(), Options{
			Home: home, Store: st, Layers: []config.Layer{{Name: "test", TOML: []byte(cfg)}},
			Providers: map[string]core.Provider{"mock": mock.New(mock.Script{Responses: []mock.Response{
				{Events: []mock.Event{{Text: &text}, {Stop: &end}}},
			}})},
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		return rt
	}
	ctx := context.Background()
	rt := newRuntime()
	info := titledSession(t, rt, "web", "Work")
	if rt.agentNotices == nil {
		_ = rt.Close()
		t.Fatal("runtime has no coding agent notice layer")
	}
	if !rt.agentNotices.AddNotice(agentcontrol.Notice{
		Key: "ca_steps|finished|1", Chat: info.ID, AgentID: "ca_steps", Name: "Task",
		Agent: core.WorkbenchAgentClaudeCode, Event: agentcontrol.EventFinished, Label: "Task finished",
	}) {
		_ = rt.Close()
		t.Fatal("notice was not saved")
	}

	// Step 1: saved but never sent; the restart after it sends it once.
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	rt2 := newRuntime()
	rt2.agentNotices.Flush(ctx)
	waitFor(t, "built-in job notice", func() bool {
		return codingAgentJobCount(rt2, info.ID) == 1
	})
	// Wait for the notice turn to end before the next restart.
	waitFor(t, "built-in turn end", func() bool {
		events, err := rt2.History(ctx, info.ID)
		if err != nil {
			return false
		}
		for _, ev := range events {
			if ev.Kind == core.KindTurnEnd {
				return true
			}
		}
		return false
	})
	if err := rt2.Close(); err != nil {
		t.Fatal(err)
	}

	// Step 2: heard in the chat log; a restart sends nothing and keeps no open
	// notice.
	rt3 := newRuntime()
	defer func() { _ = rt3.Close() }()
	rt3.agentNotices.Flush(ctx)
	time.Sleep(150 * time.Millisecond)
	if got := codingAgentJobCount(rt3, info.ID); got != 1 {
		t.Fatalf("coding agent notices after heard restart = %d, want 1", got)
	}
	if open := rt3.AgentControl().ChatFor(info.ID).OpenNotices; len(open) != 0 {
		t.Fatalf("open notices after heard check = %d, want 0", len(open))
	}
}

func codingAgentJobCount(rt *Runtime, chatID string) int {
	events, err := rt.History(context.Background(), chatID)
	if err != nil {
		return -1
	}
	count := 0
	for _, ev := range events {
		if ev.Kind != core.KindUserMessage {
			continue
		}
		var msg core.UserMessage
		if json.Unmarshal(ev.Payload, &msg) == nil && msg.Job != nil && msg.Job.Kind == agentcontrol.NoticeKindCodingAgent {
			count++
		}
	}
	return count
}
