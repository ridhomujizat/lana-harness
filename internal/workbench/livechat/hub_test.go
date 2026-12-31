package livechat

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/workbench"
	"github.com/ridhomujizat/lana-harness/internal/workbench/agychat"
	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
	"github.com/ridhomujizat/lana-harness/internal/workbench/codexchat"
)

const agyTestID = "11111111-1111-1111-1111-111111111111"

func readFixture(t *testing.T, path string) []byte {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture %s: %v", path, err)
	}
	return body
}

// shortenTimers makes the hub poll and its waits fast, and restores them
// afterwards. The idle timers stay long: a loaded machine can pause a test
// longer than any short one, which would close the hub or its control stream in
// the middle of a request.
func shortenTimers(t *testing.T) {
	t.Helper()
	poll, idle, writer, enter, gap := PollInterval, IdleStop, WriterIdle, EnterDelay, KeyGap
	live, modeWait, modePoll, cmdGap := LiveInterval, ModeWait, ModePoll, CmdGap
	questionWait, questionPoll := QuestionOpenWait, QuestionPoll
	PollInterval = 5 * time.Millisecond
	IdleStop = time.Minute
	WriterIdle = time.Minute
	EnterDelay = time.Millisecond
	KeyGap = time.Millisecond
	LiveInterval = 0
	ModeWait = 25 * time.Millisecond
	ModePoll = 2 * time.Millisecond
	CmdGap = time.Millisecond
	QuestionOpenWait = time.Second
	QuestionPoll = 2 * time.Millisecond
	t.Cleanup(func() {
		PollInterval, IdleStop, WriterIdle, EnterDelay, KeyGap = poll, idle, writer, enter, gap
		LiveInterval, ModeWait, ModePoll, CmdGap = live, modeWait, modePoll, cmdGap
		QuestionOpenWait, QuestionPoll = questionWait, questionPoll
	})
}

func stubNoLocate(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	oldHome, oldLocate := Home, LocateClaude
	Home = func() (string, error) { return home, nil }
	LocateClaude = func(int, string) (claudechat.Conversation, bool) {
		return claudechat.Conversation{}, false
	}
	t.Cleanup(func() { Home, LocateClaude = oldHome, oldLocate })
}

func stopHubAfter(t *testing.T, hub *Hub) {
	t.Helper()
	t.Cleanup(func() {
		hub.Stop()
		select {
		case <-hub.LoopDone():
		case <-time.After(10 * time.Second):
			t.Error("chat hub poll loop did not end")
		}
	})
}

// TestChatHubHasDialog covers that hasDialog follows the hub's live state, the
// state the stream publishes: a parsed dialog the chat hides must not report an
// open dialog.
func TestChatHubHasDialog(t *testing.T) {
	hub := newHub(nil, "abc")
	mirror := claudechat.NewMirror(200, 40)
	defer mirror.Close()
	trust := readFixture(t, "../claudechat/testdata/screens/00-trust.txt")
	if _, err := mirror.Write([]byte(strings.ReplaceAll(string(trust), "\n", "\r\n"))); err != nil {
		t.Fatal(err)
	}
	hub.mirror = mirror

	// The trust prompt parses as a dialog, but the session is idle and its
	// kind is one the chat does not show, so the live state holds none.
	hub.updateLive(workbench.Session{ID: "abc", AgentState: "idle", Cols: 200, Rows: 40})
	if hub.HasDialog() {
		t.Fatal("hasDialog = true, want false for a dialog the live state hides")
	}

	// A blocked session keeps the dialog, and hasDialog follows it.
	hub.updateLive(workbench.Session{ID: "abc", AgentState: "blocked", Cols: 200, Rows: 40})
	if !hub.HasDialog() {
		t.Fatal("hasDialog = false, want true for a blocked session")
	}
}

func writeAgyTranscript(t *testing.T, home, id, fixture string) string {
	t.Helper()
	body := readFixture(t, filepath.Join("../agychat/testdata/transcripts", fixture))
	path := agychat.TranscriptPath(home, id)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestChatLiveAgyParser checks updateLive picks the agy screen parser and keeps
// the screen's version for the transcript meta.
func TestChatLiveAgyParser(t *testing.T) {
	hub := newHub(nil, "abc")
	hub.agent = "agy"
	mirror := claudechat.NewMirror(200, 40)
	defer mirror.Close()
	raw := readFixture(t, "../agychat/testdata/screens/idle-accept-edits.txt")
	if _, err := mirror.Write([]byte(strings.ReplaceAll(string(raw), "\n", "\r\n"))); err != nil {
		t.Fatal(err)
	}
	hub.mirror = mirror

	hub.updateLive(workbench.Session{ID: "abc", AgentState: "idle"})
	live := hub.CurrentLive()
	if live == nil {
		t.Fatal("live = nil")
	}
	if live.Mode != "acceptEdits" || live.Model != "Gemini 4 Neon" || live.Effort != "xhigh" {
		t.Fatalf("live = %+v, want the agy parse", live)
	}
	if !live.InputEmpty {
		t.Fatalf("input empty = false, want true")
	}

	hub.mu.Lock()
	version := hub.screenVersion
	hub.mu.Unlock()
	if version != "1.5.27" {
		t.Fatalf("screen version = %q, want 1.5.27", version)
	}

	// The transcript has no version, so metaLocked fills it from the screen.
	accountHome := t.TempDir()
	path := writeAgyTranscript(t, accountHome, agyTestID, "pong.jsonl")
	tr := agychat.Open(path, "/work")
	if _, _, err := tr.Poll(); err != nil {
		t.Fatal(err)
	}
	hub.mu.Lock()
	hub.transcript = tr
	meta := hub.metaLocked()
	hub.mu.Unlock()
	if meta == nil || meta.Version != "1.5.27" {
		t.Fatalf("meta = %+v, want version 1.5.27", meta)
	}
}

func TestChatLiveAgyWrappedPermissionDialog(t *testing.T) {
	hub := newHub(nil, "abc")
	hub.agent = "agy"
	mirror := claudechat.NewMirror(136, 30)
	defer mirror.Close()

	screen := strings.Join([]string{
		"Command",
		strings.Repeat("─", 100),
		"Requesting permission for:",
		"  git -C /Users/ridho/coding/project/self-tool/lana-harness-worktree/development commit -m \"feat\"",
		"",
		"Run this command?",
		"> 1. Yes, run command",
		"  2. Yes, and always allow in this conversation for commands that start with 'git -C /Users/ridho/coding/project/self-tool/lana-harness-worktree/development c...'",
		"  3. Yes, and always allow for commands that start with 'git -C /Users/ridho/coding/project/self-tool/lana-harness-worktree/development c...' (Persist to settings.json)",
		"  4. No, cancel",
		"",
		"  ↑/↓ Navigate · tab Amend · ctrl+g edit/expand command",
		"esc to cancel                                                                  Gemini 4 Neon · xhigh",
	}, "\r\n")
	if _, err := mirror.Write([]byte(screen)); err != nil {
		t.Fatal(err)
	}
	hub.mirror = mirror

	hub.updateLive(workbench.Session{ID: "abc", AgentState: "blocked"})
	live := hub.CurrentLive()
	if live == nil || live.Dialog == nil {
		t.Fatalf("live = %+v, want permission dialog", live)
	}
	want := []claudechat.DialogOption{
		{Key: "1", Label: "Yes, run command", Selected: true},
		{Key: "2", Label: "Yes, and always allow in this conversation for commands that start with 'git -C /Users/ridho/coding/project/self-tool/lana-harness-worktree/development c...'"},
		{Key: "3", Label: "Yes, and always allow for commands that start with 'git -C /Users/ridho/coding/project/self-tool/lana-harness-worktree/development c...' (Persist to settings.json)"},
		{Key: "4", Label: "No, cancel"},
	}
	if !reflect.DeepEqual(live.Dialog.Options, want) {
		t.Fatalf("Options =\n%+v\nwant:\n%+v", live.Dialog.Options, want)
	}
}

// TestWorkbenchChatCodexLive covers the screen state the chat reports for idle,
// working and an approval dialog (spec 88 REQ-WCX-005).
func TestWorkbenchChatCodexLive(t *testing.T) {
	cases := []struct {
		name   string
		state  string
		screen string
		check  func(*testing.T, *Live)
	}{
		{
			name: "idle", state: "idle", screen: "idle-start.txt",
			check: func(t *testing.T, live *Live) {
				if live.State != "idle" || !live.InputEmpty || live.Dialog != nil {
					t.Fatalf("live = %+v, want idle with an empty input", live)
				}
				if live.Model != "GPT-6.2-Astra" || live.Effort != "low" {
					t.Fatalf("footer = %q %q", live.Model, live.Effort)
				}
			},
		},
		{
			name: "working", state: "working", screen: "working.txt",
			check: func(t *testing.T, live *Live) {
				if live.State != "working" || !strings.Contains(live.Status, "Working") {
					t.Fatalf("live = %+v, want working", live)
				}
				if live.Model != "GPT-6.2-Astra" || live.Effort != "low" {
					t.Fatalf("footer = %q %q", live.Model, live.Effort)
				}
			},
		},
		{
			name: "approval", state: "blocked", screen: "approval.txt",
			check: func(t *testing.T, live *Live) {
				if live.State != "blocked" || live.Dialog == nil {
					t.Fatalf("live = %+v, want a blocked dialog", live)
				}
				if live.Dialog.Kind != "permission" || len(live.Dialog.Options) != 3 {
					t.Fatalf("dialog = %+v", live.Dialog)
				}
				if !strings.Contains(live.Dialog.Options[0].Label, "Yes, proceed") {
					t.Fatalf("first option = %+v", live.Dialog.Options[0])
				}
			},
		},
		{
			name: "plan", state: "idle", screen: "v177-plan-mode.txt",
			check: func(t *testing.T, live *Live) {
				if live.State != "idle" || live.Mode != codexchat.ModePlan {
					t.Fatalf("live = %+v, want idle + plan mode", live)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hub := newHub(nil, "abc")
			hub.agent = "codex"
			mirror := claudechat.NewMirror(200, 40)
			defer mirror.Close()
			raw := readFixture(t, filepath.Join("../codexchat/testdata/screens", tc.screen))
			if _, err := mirror.Write([]byte(strings.ReplaceAll(string(raw), "\n", "\r\n"))); err != nil {
				t.Fatal(err)
			}
			hub.mirror = mirror

			hub.updateLive(workbench.Session{ID: "abc", AgentState: tc.state})
			live := hub.CurrentLive()
			if live == nil {
				t.Fatal("live = nil")
			}
			wantMode := codexchat.ModeDefault
			if tc.name == "plan" {
				wantMode = codexchat.ModePlan
			}
			if live.Mode != wantMode {
				t.Fatalf("mode = %q, want %q", live.Mode, wantMode)
			}
			tc.check(t, live)
		})
	}
}

const resumeConvID = "3f2a9c1e-0000-4000-8000-000000000001"

// resumingSession is a restored pane whose claude has not started yet.
func resumingSession() workbench.Session {
	return workbench.Session{
		ID: "abc", Cwd: "/work", State: "idle", Cols: 120, Rows: 40,
		ResumedAgent: "claude", ConversationAgent: "claude", ConversationID: resumeConvID,
	}
}

// writeResumeTranscript puts the basic transcript where configDir's claude
// keeps the conversation resumeConvID, and returns its path.
func writeResumeTranscript(t *testing.T, configDir string) string {
	t.Helper()
	dir := filepath.Join(configDir, "projects", "-work")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	data := readFixture(t, "../claudechat/testdata/basic.jsonl")
	path := filepath.Join(dir, resumeConvID+".jsonl")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

type resumeCore struct {
	mu   sync.Mutex
	sess workbench.Session
}

func (c *resumeCore) set(sess workbench.Session) {
	c.mu.Lock()
	c.sess = sess
	c.mu.Unlock()
}

func (c *resumeCore) Get(context.Context, string) (workbench.Session, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sess, nil
}

func (c *resumeCore) Attach(context.Context, string, string) (io.ReadWriteCloser, error) {
	return nil, errors.New("no attach in this test")
}

func TestChatHubResumeHandover(t *testing.T) {
	stubNoLocate(t)
	oldHold := ResumeHold
	t.Cleanup(func() { ResumeHold = oldHold })
	home, _ := Home()
	path := writeResumeTranscript(t, filepath.Join(home, ".claude"))

	core := &resumeCore{}
	hubs := NewHubs(func() Core { return core }, nil)
	core.set(resumingSession())

	running := resumingSession()
	running.Agent, running.AgentState, running.ConversationAgent, running.ConversationID = "claude", "idle", "", ""

	hub := newHub(hubs, "abc")
	t.Cleanup(hub.cancel)
	core.set(resumingSession())
	hub.refresh(t.Context())
	if !hub.available || hub.live != nil {
		t.Fatalf("resuming: available = %v, live = %+v", hub.available, hub.live)
	}
	first := hub.transcript

	// The agent runs, but its conversation cannot be located yet.
	core.set(running)
	hub.refresh(t.Context())
	if !hub.available || hub.transcript != first || hub.live == nil {
		t.Fatalf("held: available = %v, same = %v, live = %+v", hub.available, hub.transcript == first, hub.live)
	}

	// Located: the same transcript goes on, with no new reader.
	LocateClaude = func(int, string) (claudechat.Conversation, bool) {
		return claudechat.Conversation{SessionID: resumeConvID, Cwd: "/work", Path: path}, true
	}
	hub.refresh(t.Context())
	if !hub.available || hub.transcript != first {
		t.Fatalf("located: available = %v, same = %v", hub.available, hub.transcript == first)
	}

	// The hold ends: an agent that never names a conversation is waiting.
	LocateClaude = func(int, string) (claudechat.Conversation, bool) { return claudechat.Conversation{}, false }
	core.set(resumingSession())
	hub.refresh(t.Context())
	ResumeHold = 20 * time.Millisecond
	core.set(running)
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

// testStream is a control attachment backed by a pipe, so a test can observe
// what the hub drains and writes into it.
type testStream struct {
	mu      sync.Mutex
	written []byte
	closed  bool
	outR    *io.PipeReader
	outW    *io.PipeWriter
}

func newTestStream() *testStream {
	r, w := io.Pipe()
	return &testStream{outR: r, outW: w}
}

func (s *testStream) Read(p []byte) (int, error) { return s.outR.Read(p) }

func (s *testStream) Write(p []byte) (int, error) {
	s.mu.Lock()
	s.written = append(s.written, p...)
	s.mu.Unlock()
	return len(p), nil
}

func (s *testStream) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	_ = s.outR.CloseWithError(io.EOF)
	_ = s.outW.CloseWithError(io.EOF)
	return nil
}

func (s *testStream) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

type observeControlStream struct {
	*testStream
	reads atomic.Int32
}

func (s *observeControlStream) Read(p []byte) (int, error) {
	s.reads.Add(1)
	return s.testStream.Read(p)
}

type brokenControlStream struct {
	*testStream
}

func (s *brokenControlStream) Write([]byte) (int, error) { return 0, syscall.EPIPE }

type observingControlCore struct {
	sess workbench.Session

	mu     sync.Mutex
	stream *observeControlStream
}

func (c *observingControlCore) Get(context.Context, string) (workbench.Session, error) {
	return c.sess, nil
}

func (c *observingControlCore) Attach(ctx context.Context, id, mode string) (io.ReadWriteCloser, error) {
	if mode == modeControl {
		c.mu.Lock()
		if c.stream == nil {
			c.stream = &observeControlStream{testStream: newTestStream()}
		}
		stream := c.stream
		c.mu.Unlock()
		return stream, nil
	}
	return nil, errors.New("unexpected attach mode " + mode)
}

func (c *observingControlCore) controlStream() *observeControlStream {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stream
}

type brokenControlCore struct {
	sess workbench.Session

	mu       sync.Mutex
	attaches int
	broken   []*brokenControlStream
}

func (c *brokenControlCore) Get(context.Context, string) (workbench.Session, error) {
	return c.sess, nil
}

func (c *brokenControlCore) Attach(ctx context.Context, id, mode string) (io.ReadWriteCloser, error) {
	if mode != modeControl {
		return nil, errors.New("unexpected attach mode " + mode)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.attaches++
	stream := &brokenControlStream{testStream: newTestStream()}
	c.broken = append(c.broken, stream)
	return stream, nil
}

func (c *brokenControlCore) controlAttaches() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.attaches
}

func (c *brokenControlCore) brokenStreams() []*brokenControlStream {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]*brokenControlStream(nil), c.broken...)
}

func waitStreamClosed(t *testing.T, stream *testStream, what string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !stream.isClosed() {
		if time.Now().After(deadline) {
			t.Fatal(what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestChatHubControlStreamDrained(t *testing.T) {
	shortenTimers(t)
	stubNoLocate(t)
	backend := &observingControlCore{sess: workbench.Session{ID: "abc", Agent: "claude"}}
	hubs := NewHubs(func() Core { return backend }, nil)
	hub := hubs.Get("abc")
	stopHubAfter(t, hub)

	if err := hub.Write([]byte("x")); err != nil {
		t.Fatalf("write: %v", err)
	}
	stream := backend.controlStream()
	if stream == nil {
		t.Fatal("no control stream")
	}
	deadline := time.Now().Add(2 * time.Second)
	for stream.reads.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("hub did not read its control stream")
		}
		time.Sleep(2 * time.Millisecond)
	}

	// A write into the stream must not block while nobody else reads it: the
	// hub's drain keeps the pipe moving.
	done := make(chan struct{})
	go func() {
		_, _ = stream.outW.Write([]byte("output"))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("control stream write blocked; the hub is not draining it")
	}
}

func TestChatHubControlRetryFails(t *testing.T) {
	shortenTimers(t)
	stubNoLocate(t)
	backend := &brokenControlCore{sess: workbench.Session{ID: "abc", Agent: "claude"}}
	hubs := NewHubs(func() Core { return backend }, nil)
	hub := hubs.Get("abc")
	stopHubAfter(t, hub)

	if err := hub.Write([]byte("x")); err == nil {
		t.Fatal("write succeeded with a failing control stream")
	}
	if got := backend.controlAttaches(); got != 2 {
		t.Fatalf("control attaches = %d, want 2", got)
	}
	broken := backend.brokenStreams()
	if len(broken) != 2 {
		t.Fatalf("broken streams = %d, want 2", len(broken))
	}
	for _, b := range broken {
		waitStreamClosed(t, b.testStream, "failed control stream was not closed")
	}
	hub.writeMu.Lock()
	ctrl := hub.control
	hub.writeMu.Unlock()
	if ctrl != nil {
		t.Fatal("hub kept a control stream after the retry failed")
	}
}

func TestChatHubControlClearedOnDrainEOF(t *testing.T) {
	shortenTimers(t)
	stubNoLocate(t)
	backend := &observingControlCore{sess: workbench.Session{ID: "abc", Agent: "codex"}}
	hubs := NewHubs(func() Core { return backend }, nil)
	hub := hubs.Get("abc")
	stopHubAfter(t, hub)

	if err := hub.Write([]byte("y")); err != nil {
		t.Fatalf("first write: %v", err)
	}
	stream := backend.controlStream()
	if stream == nil {
		t.Fatal("no control stream")
	}
	// Simulate the core closing the stream from its side; the drain goroutine
	// must proactively drop the cached reference before the next write.
	_ = stream.outW.Close()
	deadline := time.Now().Add(2 * time.Second)
	for {
		hub.writeMu.Lock()
		ctrl := hub.control
		hub.writeMu.Unlock()
		if ctrl == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("hub kept control stream after drain reached EOF")
		}
		time.Sleep(2 * time.Millisecond)
	}
}
