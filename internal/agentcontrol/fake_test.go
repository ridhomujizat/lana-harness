package agentcontrol

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/workbench"
	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

// fakeCore is a fake Workbench core for the service tests.
type fakeCore struct {
	mu         sync.Mutex
	next       int
	sessions   map[string]*fakeSession
	createCall []workbench.CreateOptions
	kills      []string
	says       []fakeSay
	answers    []fakeAnswer
	createErr  error
	listErr    error
	screenErr  error
	sayErr     error
	answerErr  error
	killErr    error
	down       bool
	// enters counts Submit calls; onSubmit runs after each.
	enters   int
	onSubmit func(*fakeCore, *fakeSession)
	onCreate func(*fakeCore, *fakeSession)
	onScreen func(*fakeCore, string)
}

type fakeSession struct {
	workbench.Session
	screen PaneScreen
	noTurn bool // the tool does not take what is typed
}

type fakeSay struct {
	ID   string
	Text string
}

type fakeAnswer struct {
	ID    string
	Agent string
	Seqs  [][]byte
}

func newFakeCore() *fakeCore {
	return &fakeCore{sessions: map[string]*fakeSession{}}
}

func launchAgentName(input string) string {
	fields := strings.Fields(input)
	for _, f := range fields {
		switch f {
		case "claude":
			return "claude"
		case "codex":
			return "codex"
		case "agy":
			return "agy"
		case "cmd":
			return "cmd"
		case "omp":
			return "omp"
		case "dsh":
			return "dsh"
		}
	}
	if strings.Contains(input, "workbench dsh") {
		return "dsh"
	}
	return ""
}

func (f *fakeCore) Create(_ context.Context, opts workbench.CreateOptions) (workbench.Session, error) {
	f.mu.Lock()
	if f.down {
		f.mu.Unlock()
		return workbench.Session{}, ErrCoreUnavailable
	}
	if f.createErr != nil {
		err := f.createErr
		f.mu.Unlock()
		return workbench.Session{}, err
	}
	f.next++
	id := fmt.Sprintf("wb_%d", f.next)
	f.createCall = append(f.createCall, opts)
	sess := workbench.Session{
		ID: id, Dir: opts.Dir, Labels: opts.Labels, Title: opts.Title,
		State: "working", Agent: launchAgentName(opts.Input), Created: time.Now(),
	}
	labels := map[string]string{}
	for k, v := range opts.Labels {
		labels[k] = v
	}
	sess.Labels = labels
	fs := &fakeSession{
		Session: sess,
		screen: PaneScreen{
			Ready: true, InputEmpty: true, State: "working", Lines: []string{"ready"},
		},
	}
	f.sessions[id] = fs
	hook := f.onCreate
	f.mu.Unlock()
	if hook != nil {
		hook(f, fs)
	}
	return sess, nil
}

func (f *fakeCore) Get(_ context.Context, id string) (workbench.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return workbench.Session{}, ErrCoreUnavailable
	}
	fs := f.sessions[id]
	if fs == nil {
		return workbench.Session{}, workbench.ErrNotFound
	}
	return fs.Session, nil
}

func (f *fakeCore) List(_ context.Context) ([]workbench.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return nil, ErrCoreUnavailable
	}
	if f.listErr != nil {
		return nil, f.listErr
	}
	out := make([]workbench.Session, 0, len(f.sessions))
	ids := make([]string, 0, len(f.sessions))
	for id := range f.sessions {
		ids = append(ids, id)
	}
	for i := 0; i < len(ids); i++ {
		for j := i + 1; j < len(ids); j++ {
			if ids[j] < ids[i] {
				ids[i], ids[j] = ids[j], ids[i]
			}
		}
	}
	for _, id := range ids {
		out = append(out, f.sessions[id].Session)
	}
	return out, nil
}

func (f *fakeCore) Kill(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return ErrCoreUnavailable
	}
	if f.killErr != nil {
		return f.killErr
	}
	if f.sessions[id] == nil {
		return workbench.ErrNotFound
	}
	f.kills = append(f.kills, id)
	delete(f.sessions, id)
	return nil
}

func (f *fakeCore) Restart(_ context.Context, id string) (workbench.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return workbench.Session{}, ErrCoreUnavailable
	}
	fs := f.sessions[id]
	if fs == nil {
		return workbench.Session{}, workbench.ErrNotFound
	}
	return fs.Session, nil
}

func (f *fakeCore) Screen(_ context.Context, sessionID string) (PaneScreen, error) {
	f.mu.Lock()
	if f.down {
		f.mu.Unlock()
		return PaneScreen{}, ErrCoreUnavailable
	}
	if f.screenErr != nil {
		err := f.screenErr
		f.mu.Unlock()
		return PaneScreen{}, err
	}
	fs := f.sessions[sessionID]
	if fs == nil {
		f.mu.Unlock()
		return PaneScreen{}, workbench.ErrNotFound
	}
	screen := fs.screen
	if screen.State == "" {
		screen.State = fs.State
	}
	if screen.TranscriptMarker == "" && !fs.noTurn {
		// A real tool writes each message it takes into its transcript.
		for _, say := range f.says {
			if say.ID == sessionID {
				screen.TranscriptMarker += "u"
			}
		}
	}
	if screen.ConversationID == "" {
		screen.ConversationID = fs.ConversationID
	}
	hook := f.onScreen
	f.mu.Unlock()
	if hook != nil {
		hook(f, sessionID)
	}
	return screen, nil
}

func (f *fakeCore) Say(_ context.Context, sessionID, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return ErrCoreUnavailable
	}
	if f.sayErr != nil {
		return f.sayErr
	}
	if f.sessions[sessionID] == nil {
		return workbench.ErrNotFound
	}
	f.says = append(f.says, fakeSay{ID: sessionID, Text: text})
	return nil
}

// Submit counts an Enter pressed alone.
func (f *fakeCore) Submit(_ context.Context, sessionID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	fs := f.sessions[sessionID]
	if fs == nil {
		return workbench.ErrNotFound
	}
	f.enters++
	if f.onSubmit != nil {
		f.onSubmit(f, fs)
	}
	return nil
}

func (f *fakeCore) WriteAnswer(_ context.Context, sessionID, agent string, seqs [][]byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return ErrCoreUnavailable
	}
	if f.answerErr != nil {
		return f.answerErr
	}
	fs := f.sessions[sessionID]
	if fs == nil {
		return workbench.ErrNotFound
	}
	copied := make([][]byte, len(seqs))
	for i, seq := range seqs {
		copied[i] = append([]byte(nil), seq...)
	}
	f.answers = append(f.answers, fakeAnswer{ID: sessionID, Agent: agent, Seqs: copied})
	return nil
}

// Helpers for the tests to drive the fake pane.

func (f *fakeCore) setDialog(sessionID string, d *claudechat.Dialog) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fs := f.sessions[sessionID]
	if fs == nil {
		return
	}
	fs.screen.Dialog = d
	fs.screen.Command = ""
	fs.screen.ToolName = ""
	fs.screen.Path = ""
	fs.screen.WorkingDir = ""
	fs.screen.CutOff = false
	fs.screen.Ready = false
	fs.screen.InputEmpty = false
}

func (f *fakeCore) setPermissionDialog(sessionID, command string, d *claudechat.Dialog) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fs := f.sessions[sessionID]
	if fs == nil {
		return
	}
	fs.screen.Dialog = d
	fs.screen.Command = command
	fs.screen.ToolName = ""
	fs.screen.Path = ""
	fs.screen.WorkingDir = ""
	fs.screen.CutOff = false
	fs.screen.Ready = false
	fs.screen.InputEmpty = false
}

func (f *fakeCore) clearDialog(sessionID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fs := f.sessions[sessionID]
	if fs == nil {
		return
	}
	fs.screen.Dialog = nil
	fs.screen.Command = ""
	fs.screen.ToolName = ""
	fs.screen.Path = ""
	fs.screen.WorkingDir = ""
	fs.screen.CutOff = false
	fs.screen.Ready = true
	fs.screen.InputEmpty = true
}

func (f *fakeCore) setScreen(sessionID string, screen PaneScreen) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if fs := f.sessions[sessionID]; fs != nil {
		fs.screen = screen
	}
}

func (f *fakeCore) setSession(sessionID string, fn func(*workbench.Session)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if fs := f.sessions[sessionID]; fs != nil {
		fn(&fs.Session)
	}
}

func (f *fakeCore) removeSession(sessionID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.sessions, sessionID)
}

func (f *fakeCore) injectSession(sess workbench.Session) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next++
	if sess.ID == "" {
		sess.ID = fmt.Sprintf("wb_%d", f.next)
	}
	f.sessions[sess.ID] = &fakeSession{
		Session: sess,
		screen:  PaneScreen{Ready: false, State: sess.State},
	}
	return sess.ID
}

func (f *fakeCore) createCalls() []workbench.CreateOptions {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]workbench.CreateOptions{}, f.createCall...)
}

func (f *fakeCore) answerCalls() []fakeAnswer {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeAnswer{}, f.answers...)
}

func (f *fakeCore) sayCalls() []fakeSay {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeSay{}, f.says...)
}

func (f *fakeCore) setDown(down bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.down = down
}

// fakeConfig holds the Lana agent and provider config of a test.
type fakeConfig struct {
	mu        sync.Mutex
	agents    map[string]core.AgentConfig
	providers map[string]core.ProviderConfig
}

func newFakeConfig() *fakeConfig {
	return &fakeConfig{agents: map[string]core.AgentConfig{}, providers: map[string]core.ProviderConfig{}}
}

func (c *fakeConfig) setAgent(name string, wb *core.WorkbenchConfig) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.agents[name] = core.AgentConfig{Model: "m", Workbench: wb}
}

func (c *fakeConfig) Agent(name string) (core.AgentConfig, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ac, ok := c.agents[name]
	return ac, ok
}

func (c *fakeConfig) Provider(name string) (core.ProviderConfig, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.providers[name]
	return p, ok
}

func wbConfig(folders []string, rows ...core.WorkbenchAgentConfig) *core.WorkbenchConfig {
	return &core.WorkbenchConfig{
		Enabled: true, MaxAgents: 3, Answers: core.WorkbenchAnswersLight,
		Folders: append([]string{}, folders...), Agents: append([]core.WorkbenchAgentConfig{}, rows...),
	}
}

func claudeRow(permission string) core.WorkbenchAgentConfig {
	return core.WorkbenchAgentConfig{ID: core.WorkbenchAgentClaudeCode, Permission: permission}
}

// fakeOwnerMessages is the owner's chat messages in a test.
type fakeOwnerMessages struct {
	mu   sync.Mutex
	msgs map[string][]OwnerMessage
	err  error
}

func newFakeOwnerMessages() *fakeOwnerMessages {
	return &fakeOwnerMessages{msgs: map[string][]OwnerMessage{}}
}

func (o *fakeOwnerMessages) add(chat, text string, at time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.msgs[chat] = append(o.msgs[chat], OwnerMessage{Text: text, At: at})
}

func (o *fakeOwnerMessages) OwnerMessages(_ context.Context, chat string) ([]OwnerMessage, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.err != nil {
		return nil, o.err
	}
	return append([]OwnerMessage{}, o.msgs[chat]...), nil
}

// fakeClock is the service clock of a test.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{t: time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// fakeNotifier records the events the service reports to the notice layer.
type fakeNotifier struct {
	mu     sync.Mutex
	events []Event
}

func (n *fakeNotifier) Notify(ev Event) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.events = append(n.events, ev)
}

func (n *fakeNotifier) count() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.events)
}

// testService builds a Service with a temporary LANA_HOME and a short ready
// wait.
func testService(t *testing.T, cfg Config, coreClient Core, owner OwnerMessages, notify *fakeNotifier) (*Service, *fakeClock) {
	t.Helper()
	home := t.TempDir()
	clock := newFakeClock()
	opts := Options{
		Home: home, OwnerHome: home, Core: coreClient, Config: cfg, OwnerMessages: owner,
		Now: clock.Now, ReadyTimeout: 250 * time.Millisecond, ReadyPoll: time.Millisecond,
	}
	if notify != nil {
		opts.Notify = notify.Notify
	}
	svc, err := NewService(opts)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return svc, clock
}

func mustStart(t *testing.T, svc *Service, call Caller, in StartInput) Result {
	t.Helper()
	res, err := svc.Start(context.Background(), call, in)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	return res
}

func wantRefusal(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil {
		t.Fatalf("error = nil, want refusal %q", code)
	}
	if got := RefusalCode(err); got != code {
		t.Fatalf("refusal code = %q (%v), want %q", got, err, code)
	}
}

// git test helpers.

func testGitEnv() []string {
	return append(os.Environ(),
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
	)
}

func runGitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = testGitEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

func initGitRepo(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitT(t, dir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "committed.txt"), []byte("committed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitT(t, dir, "add", "committed.txt")
	runGitT(t, dir, "commit", "-m", "init")
}
