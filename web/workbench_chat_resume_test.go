package web

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/workbench"
	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

const resumeConvID = "3f2a9c1e-0000-4000-8000-000000000001"

// writeResumeTranscript puts the basic transcript where configDir's claude
// keeps the conversation resumeConvID, and returns its path.
func writeResumeTranscript(t *testing.T, configDir string) string {
	t.Helper()
	dir := filepath.Join(configDir, "projects", "-work")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(chatTranscriptFile(t, chatTestdata(t, "basic.jsonl")))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, resumeConvID+".jsonl")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// resumingSession is a restored pane whose claude has not started yet.
func resumingSession() workbench.Session {
	return workbench.Session{
		ID: "abc", Cwd: "/work", State: "idle", Cols: 120, Rows: 40,
		ResumedAgent: "claude", ConversationAgent: "claude", ConversationID: resumeConvID,
	}
}

func TestWorkbenchChatResumingSnapshot(t *testing.T) {
	stubChatLocate(t, claudechat.Conversation{}, false)
	home, _ := chatHome()
	writeResumeTranscript(t, filepath.Join(home, ".claude"))
	account := t.TempDir()
	writeResumeTranscript(t, account)

	s, cookie, csrf := newWorkbenchServer(t)
	stopHubsAfter(t, s)

	cases := []struct {
		name      string
		edit      func(*workbench.Session)
		available bool
	}{
		{"typed resume", func(*workbench.Session) {}, true},
		{"pending resume", func(ss *workbench.Session) { ss.ResumePending = true }, true},
		{"named account", func(ss *workbench.Session) { ss.AgentConfigDir = account }, true},
		{"never resumed", func(ss *workbench.Session) { ss.ResumedAgent = "" }, false},
		{"exited", func(ss *workbench.Session) { ss.State = "exited" }, false},
		{"no transcript", func(ss *workbench.Session) { ss.AgentConfigDir = t.TempDir() }, false},
		{"bad id", func(ss *workbench.Session) { ss.ConversationID = "../*" }, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sess := resumingSession()
			tc.edit(&sess)
			fake := newFakeWorkbench()
			fake.sessions = []workbench.Session{sess}
			s.SetWorkbench(fake)

			rr := workbenchRequest(s, http.MethodGet, "/v1/workbench/sessions/abc/chat", "", cookie, csrf)
			var up ChatUpdate
			if err := json.Unmarshal(rr.Body.Bytes(), &up); err != nil {
				t.Fatal(err)
			}
			if up.Available != tc.available {
				t.Fatalf("update = %+v, want available %v", up, tc.available)
			}
			if tc.available && (up.Agent != "claude" || len(up.Items) == 0) {
				t.Fatalf("agent = %q, items = %d", up.Agent, len(up.Items))
			}
			if !tc.available && up.Reason != "no_agent" {
				t.Fatalf("reason = %q, want no_agent", up.Reason)
			}

			// Nothing can be sent before the agent runs.
			rr = workbenchRequest(s, http.MethodPost, "/v1/workbench/sessions/abc/chat/say", `{"text":"hi"}`, cookie, csrf)
			if rr.Code != http.StatusConflict {
				t.Fatalf("say status = %d, want 409", rr.Code)
			}
		})
	}
}

func TestChatHubResumeHandover(t *testing.T) {
	stubChatLocate(t, claudechat.Conversation{}, false)
	oldHold := chatResumeHold
	t.Cleanup(func() { chatResumeHold = oldHold })
	home, _ := chatHome()
	path := writeResumeTranscript(t, filepath.Join(home, ".claude"))

	s, _, _ := newWorkbenchServer(t)
	fake := newFakeWorkbench()
	s.SetWorkbench(fake)
	set := func(sess workbench.Session) {
		fake.mu.Lock()
		fake.sessions = []workbench.Session{sess}
		fake.mu.Unlock()
	}
	running := resumingSession()
	running.Agent, running.AgentState, running.ConversationAgent, running.ConversationID = "claude", "idle", "", ""

	hub := newChatHub(s, "abc")
	t.Cleanup(hub.cancel)
	set(resumingSession())
	hub.refresh(t.Context())
	if !hub.available || hub.live != nil {
		t.Fatalf("resuming: available = %v, live = %+v", hub.available, hub.live)
	}
	first := hub.transcript

	// The agent runs, but its conversation cannot be located yet.
	set(running)
	hub.refresh(t.Context())
	if !hub.available || hub.transcript != first || hub.live == nil {
		t.Fatalf("held: available = %v, same = %v, live = %+v", hub.available, hub.transcript == first, hub.live)
	}

	// Located: the same transcript goes on, with no new reader.
	chatLocate = func(int, string) (claudechat.Conversation, bool) {
		return claudechat.Conversation{SessionID: resumeConvID, Cwd: "/work", Path: path}, true
	}
	hub.refresh(t.Context())
	if !hub.available || hub.transcript != first {
		t.Fatalf("located: available = %v, same = %v", hub.available, hub.transcript == first)
	}

	// The hold ends: an agent that never names a conversation is waiting.
	chatLocate = func(int, string) (claudechat.Conversation, bool) { return claudechat.Conversation{}, false }
	set(resumingSession())
	hub.refresh(t.Context())
	chatResumeHold = 20 * time.Millisecond
	set(running)
	hub.refresh(t.Context())
	if !hub.available {
		t.Fatal("the hold ended at once")
	}
	time.Sleep(30 * time.Millisecond)
	hub.refresh(t.Context())
	if hub.available || hub.reason != "waiting" {
		t.Fatalf("after the hold: available = %v, reason = %q", hub.available, hub.reason)
	}
}
