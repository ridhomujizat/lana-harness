package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/agentcontrol"
	"github.com/ridhomujizat/lana-harness/internal/workbench"
	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
	"github.com/ridhomujizat/lana-harness/tools"
)

type webAgentSession struct {
	sess   workbench.Session
	screen agentcontrol.PaneScreen
}

type webAgentCore struct {
	mu       sync.Mutex
	next     int
	sessions map[string]*webAgentSession
}

func newWebAgentCore() *webAgentCore {
	return &webAgentCore{sessions: map[string]*webAgentSession{}}
}

func (c *webAgentCore) Create(_ context.Context, opts workbench.CreateOptions) (workbench.Session, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.next++
	id := fmt.Sprintf("wb_%d", c.next)
	sess := workbench.Session{ID: id, Dir: opts.Dir, Title: opts.Title, Labels: opts.Labels, State: "working", Agent: "claude"}
	c.sessions[id] = &webAgentSession{
		sess: sess,
		screen: agentcontrol.PaneScreen{
			Ready: true, InputEmpty: true, State: "working", Lines: []string{"ready"},
		},
	}
	return sess, nil
}

func (c *webAgentCore) Get(_ context.Context, id string) (workbench.Session, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	item := c.sessions[id]
	if item == nil {
		return workbench.Session{}, workbench.ErrNotFound
	}
	return item.sess, nil
}

func (c *webAgentCore) List(_ context.Context) ([]workbench.Session, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]workbench.Session, 0, len(c.sessions))
	for _, item := range c.sessions {
		out = append(out, item.sess)
	}
	return out, nil
}

func (c *webAgentCore) Kill(_ context.Context, id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sessions[id] == nil {
		return workbench.ErrNotFound
	}
	delete(c.sessions, id)
	return nil
}

func (c *webAgentCore) Restart(_ context.Context, id string) (workbench.Session, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	item := c.sessions[id]
	if item == nil {
		return workbench.Session{}, workbench.ErrNotFound
	}
	return item.sess, nil
}

func (c *webAgentCore) Screen(_ context.Context, id string) (agentcontrol.PaneScreen, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	item := c.sessions[id]
	if item == nil {
		return agentcontrol.PaneScreen{}, workbench.ErrNotFound
	}
	return item.screen, nil
}

func (c *webAgentCore) Say(_ context.Context, id, text string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sessions[id] == nil {
		return workbench.ErrNotFound
	}
	return nil
}

func (c *webAgentCore) Submit(_ context.Context, _ string) error { return nil }

func (c *webAgentCore) WriteAnswer(_ context.Context, id, _ string, _ [][]byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	item := c.sessions[id]
	if item == nil {
		return workbench.ErrNotFound
	}
	item.screen.Dialog = nil
	item.screen.Ready = true
	item.screen.InputEmpty = true
	return nil
}

func (c *webAgentCore) setPermissionDialog(id, command string, dialog *claudechat.Dialog) {
	c.mu.Lock()
	defer c.mu.Unlock()
	item := c.sessions[id]
	if item == nil {
		return
	}
	item.screen.Dialog = dialog
	item.screen.Command = command
	item.screen.ToolName = ""
	item.screen.Path = ""
	item.screen.CutOff = false
	item.screen.Ready = false
	item.screen.InputEmpty = false
}

type webAgentConfig struct {
	agent core.AgentConfig
}

func (c webAgentConfig) Agent(name string) (core.AgentConfig, bool) {
	if name != "coder" {
		return core.AgentConfig{}, false
	}
	return c.agent, true
}
func (c webAgentConfig) Provider(string) (core.ProviderConfig, bool) {
	return core.ProviderConfig{}, false
}

type codingAgentEnv struct {
	svc    *agentcontrol.Service
	core   *webAgentCore
	root   string
	folder string
	res    agentcontrol.Result
}

func newCodingAgentEnv(t *testing.T) *codingAgentEnv {
	t.Helper()
	root := t.TempDir()
	folder := filepath.Join(root, "project")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	wb := &core.WorkbenchConfig{
		Enabled: true, MaxAgents: 3, Answers: core.WorkbenchAnswersLight,
		Folders: []string{root},
		Agents:  []core.WorkbenchAgentConfig{{ID: core.WorkbenchAgentClaudeCode, Permission: "ask"}},
	}
	cfg := webAgentConfig{agent: core.AgentConfig{Model: "m", Workbench: wb}}
	coreClient := newWebAgentCore()
	owner := agentcontrol.OwnerMessagesFunc(func(_ context.Context, chat string) ([]agentcontrol.OwnerMessage, error) {
		if chat != "ses_1" {
			return nil, nil
		}
		return []agentcontrol.OwnerMessage{{Text: "work in the original folder", At: time.Now()}}, nil
	})
	svc, err := agentcontrol.NewService(agentcontrol.Options{
		Home: t.TempDir(), OwnerHome: root, Core: coreClient, Config: cfg, OwnerMessages: owner,
		ReadyTimeout: 200 * time.Millisecond, ReadyPoll: time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	res, err := svc.Start(context.Background(), agentcontrol.Caller{Agent: "coder", Chat: "ses_1"}, agentcontrol.StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Import cURL", Folder: folder,
		Assignment: "do it", InPlaceQuote: "work in the original folder",
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	return &codingAgentEnv{svc: svc, core: coreClient, root: root, folder: folder, res: res}
}

func (e *codingAgentEnv) secondFolder(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(e.root, "second")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func permDialog(command string) *claudechat.Dialog {
	return &claudechat.Dialog{
		Kind: "permission", Title: "Do you want to proceed?",
		Lines: []string{"Bash(" + command + ")"},
		Options: []claudechat.DialogOption{
			{Key: "1", Label: "Yes", Selected: true},
			{Key: "2", Label: "No"},
		},
	}
}

// TestLockedRemoteChatCannotSteer covers AC-WBA-015 and REQ-WBA-050/051: a
// locked remote chat cannot start, message, answer, stop or resume directly or
// in a later wake turn, and the HTTP routes answer 403 control_locked.
func TestLockedRemoteChatCannotSteer(t *testing.T) {
	env := newCodingAgentEnv(t)
	ctx := context.Background()
	if err := env.svc.SetLocked("ses_1", true); err != nil {
		t.Fatal(err)
	}
	agentCall := agentcontrol.Caller{Agent: "coder", Chat: "ses_1"}
	wantLocked := func(name string, err error) {
		t.Helper()
		if got := agentcontrol.RefusalCode(err); got != agentcontrol.CodeControlLocked {
			t.Fatalf("%s err = %v (code %q), want control_locked", name, err, got)
		}
	}
	_, err := env.svc.Start(ctx, agentCall, agentcontrol.StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Locked", Folder: env.secondFolder(t),
		Assignment: "do it", InPlaceQuote: "work in the original folder",
	})
	wantLocked("start", err)
	_, err = env.svc.Send(ctx, agentCall, env.res.ID, agentcontrol.SendInput{Text: "steer"})
	wantLocked("send", err)
	_, err = env.svc.Answer(ctx, agentCall, env.res.ID, agentcontrol.AnswerInput{AskID: "ask_1", Option: "1"})
	wantLocked("answer", err)
	_, err = env.svc.Stop(ctx, agentCall, env.res.ID)
	wantLocked("stop", err)
	_, err = env.svc.Resume(ctx, agentCall, env.res.ID)
	wantLocked("resume", err)

	// The same refusals apply in a later wake turn: the caller comes from the
	// tool context of the wake turn, not from the input.
	tool := tools.NewWorkbenchAgent(env.svc)
	wakeCtx := core.ToolCtx{SessionID: "ses_1", TurnID: "wake-turn", AgentName: "coder"}
	for _, input := range []string{
		fmt.Sprintf(`{"action":"start","agent":"claude-code","name":"Locked","folder":%q,"assignment":"do it","in_place_quote":"work in the original folder"}`, env.secondFolder(t)),
		fmt.Sprintf(`{"action":"send","id":%q,"text":"steer"}`, env.res.ID),
		fmt.Sprintf(`{"action":"answer","id":%q,"ask_id":"ask_1","option":"1"}`, env.res.ID),
		fmt.Sprintf(`{"action":"stop","id":%q}`, env.res.ID),
	} {
		out, callErr := tool.Call(ctx, wakeCtx, json.RawMessage(input))
		if callErr != nil {
			t.Fatalf("wake tool %s: %v", input, callErr)
		}
		if out.Status != core.ToolStatusError || !strings.Contains(out.Output, agentcontrol.CodeControlLocked) {
			t.Fatalf("wake tool %s: out=%+v, want control_locked", input, out)
		}
	}

	// The HTTP routes answer 403 control_locked for a locked remote device.
	s, token, _ := newRemoteTestServer(t, remoteEnabledConfig())
	cookie, csrf := remoteTokenLogin(t, s, token)
	backend := newFakeWebBackend()
	backend.addSession(core.SessionInfo{ID: "ses_1", Agent: "coder", Channel: "web", Address: "owner"})
	s.SetBackend(backend)
	s.SetAgentControl(env.svc)

	rr := serveAuth(s, remoteControlRequest(http.MethodGet, "/v1/sessions/ses_1/coding-agents", "", cookie, csrf))
	if rr.Code != http.StatusOK {
		t.Fatalf("locked remote list status = %d, body = %q", rr.Code, rr.Body.String())
	}
	var list agentcontrol.ListResult
	if err := json.Unmarshal(rr.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if list.CanControl {
		t.Fatal("can_control = true for a locked remote device")
	}
	for _, tc := range []struct {
		path string
		body string
	}{
		{"/v1/sessions/ses_1/coding-agents/" + env.res.ID + "/answer", `{"ask_id":"ask_1","option":"1"}`},
		{"/v1/sessions/ses_1/coding-agents/" + env.res.ID + "/stop", ""},
		{"/v1/sessions/ses_1/coding-agents/" + env.res.ID + "/resume", ""},
		{"/v1/sessions/ses_1/continue", ""},
	} {
		rr := serveAuth(s, remoteControlRequest(http.MethodPost, tc.path, tc.body, cookie, csrf))
		assertAuthError(t, rr, http.StatusForbidden, "control_locked")
	}
}

// TestSessionCodingAgentRoutes covers API-WBA-004, 005, 006 and 007 through
// the HTTP handlers, and that an owner message updates the chat lock and wake
// counter.
func TestSessionCodingAgentRoutes(t *testing.T) {
	env := newCodingAgentEnv(t)
	s, cookie, csrf := newWorkbenchServer(t)
	backend := newFakeWebBackend()
	backend.addSession(core.SessionInfo{ID: "ses_1", Agent: "coder", Channel: "web", Address: "owner"})
	s.SetBackend(backend)
	s.SetAgentControl(env.svc)

	rr := workbenchRequest(s, http.MethodGet, "/v1/sessions/ses_1/coding-agents", "", cookie, csrf)
	if rr.Code != http.StatusOK {
		t.Fatalf("list status = %d, body = %q", rr.Code, rr.Body.String())
	}
	var list agentcontrol.ListResult
	if err := json.Unmarshal(rr.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if list.Core != "running" || list.MaxAgents != 3 || list.Active != 1 || !list.CanControl {
		t.Fatalf("list = %+v", list)
	}
	if len(list.Items) != 1 || list.Items[0].ID != env.res.ID || list.Items[0].Name != "Import cURL" ||
		list.Items[0].Agent != core.WorkbenchAgentClaudeCode || list.Items[0].WorkbenchSession == "" ||
		list.Items[0].Chat != "ses_1" || list.Items[0].State != agentcontrol.StateWorking {
		t.Fatalf("item = %+v", list.Items)
	}
	itemID := env.res.ID
	sessionID := env.res.WorkbenchSession

	rr = workbenchRequest(s, http.MethodGet, "/v1/sessions/ses_1/coding-agents/"+itemID, "", cookie, csrf)
	if rr.Code != http.StatusOK {
		t.Fatalf("get status = %d, body = %q", rr.Code, rr.Body.String())
	}
	var detail agentcontrol.Detail
	if err := json.Unmarshal(rr.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Assignment != "do it" || detail.Log == nil || detail.Messages != nil {
		t.Fatalf("detail = %+v", detail)
	}

	rr = workbenchRequest(s, http.MethodGet, "/v1/sessions/ses_missing/coding-agents", "", cookie, csrf)
	assertAuthError(t, rr, http.StatusNotFound, "not_found")
	rr = workbenchRequest(s, http.MethodGet, "/v1/sessions/ses_1/coding-agents/ca_missing", "", cookie, csrf)
	assertAuthError(t, rr, http.StatusNotFound, "not_found")

	// A heavy ask appears in the item; the owner answers it through the route.
	env.core.setPermissionDialog(sessionID, "git push origin main", permDialog("git push origin main"))
	rr = workbenchRequest(s, http.MethodGet, "/v1/sessions/ses_1/coding-agents/"+itemID, "", cookie, csrf)
	if rr.Code != http.StatusOK {
		t.Fatalf("get ask status = %d, body = %q", rr.Code, rr.Body.String())
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Ask == nil || detail.Ask.AskID == "" || detail.Ask.Class != agentcontrol.ClassHeavy {
		t.Fatalf("ask = %+v, want heavy ask", detail.Ask)
	}
	askID := detail.Ask.AskID
	rr = workbenchRequest(s, http.MethodPost, "/v1/sessions/ses_1/coding-agents/"+itemID+"/answer",
		fmt.Sprintf(`{"ask_id":%q,"option":"1"}`, askID), cookie, csrf)
	if rr.Code != http.StatusOK {
		t.Fatalf("answer status = %d, body = %q", rr.Code, rr.Body.String())
	}
	var answered agentcontrol.Item
	if err := json.Unmarshal(rr.Body.Bytes(), &answered); err != nil {
		t.Fatal(err)
	}
	if answered.State != agentcontrol.StateWorking || answered.Ask != nil || answered.Answers != 1 {
		t.Fatalf("answered item = %+v", answered)
	}
	// The same ask_id again is 409 ask_gone.
	rr = workbenchRequest(s, http.MethodPost, "/v1/sessions/ses_1/coding-agents/"+itemID+"/answer",
		fmt.Sprintf(`{"ask_id":%q,"option":"1"}`, askID), cookie, csrf)
	assertAuthError(t, rr, http.StatusConflict, "ask_gone")

	// Stop and resume.
	rr = workbenchRequest(s, http.MethodPost, "/v1/sessions/ses_1/coding-agents/"+itemID+"/stop", "", cookie, csrf)
	if rr.Code != http.StatusOK {
		t.Fatalf("stop status = %d, body = %q", rr.Code, rr.Body.String())
	}
	var stopped agentcontrol.Item
	if err := json.Unmarshal(rr.Body.Bytes(), &stopped); err != nil {
		t.Fatal(err)
	}
	if stopped.State != agentcontrol.StateStopped || stopped.CanResume != true {
		t.Fatalf("stopped item = %+v", stopped)
	}
	rr = workbenchRequest(s, http.MethodPost, "/v1/sessions/ses_1/coding-agents/"+itemID+"/stop", "", cookie, csrf)
	if rr.Code != http.StatusOK {
		t.Fatalf("repeat stop status = %d, body = %q", rr.Code, rr.Body.String())
	}
	rr = workbenchRequest(s, http.MethodPost, "/v1/sessions/ses_1/coding-agents/"+itemID+"/resume", "", cookie, csrf)
	if rr.Code != http.StatusOK {
		t.Fatalf("resume status = %d, body = %q", rr.Code, rr.Body.String())
	}
	var resumed agentcontrol.Item
	if err := json.Unmarshal(rr.Body.Bytes(), &resumed); err != nil {
		t.Fatal(err)
	}
	if resumed.State != agentcontrol.StateWorking || resumed.CanResume {
		t.Fatalf("resumed item = %+v", resumed)
	}

	// An owner message from a device with control lifts the chat lock and
	// resets the wake counter.
	if err := env.svc.SetLocked("ses_1", true); err != nil {
		t.Fatal(err)
	}
	rr = workbenchRequest(s, http.MethodPost, "/v1/sessions/ses_1/messages", `{"text":"hello"}`, cookie, csrf)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("message status = %d, body = %q", rr.Code, rr.Body.String())
	}
	if env.svc.ChatLocked("ses_1") {
		t.Fatal("a message from a controlled device did not lift the chat lock")
	}
	if env.svc.ChatFor("ses_1").WakeCounter != 0 {
		t.Fatalf("wake counter = %d, want 0 after owner message", env.svc.ChatFor("ses_1").WakeCounter)
	}
}

// TestCodingAgentsEventTopic covers API-WBA-008: the coding_agents:<chat id>
// topic sends the full API-WBA-004 body first and again when it changes.
func TestCodingAgentsEventTopic(t *testing.T) {
	env := newCodingAgentEnv(t)
	s := newAuthServer(t, t.TempDir(), io.Discard)
	backend := newFakeWebBackend()
	backend.addSession(core.SessionInfo{ID: "ses_1", Agent: "coder", Channel: "web", Address: "owner"})
	s.SetBackend(backend)
	s.SetAgentControl(env.svc)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	s.cfg.Addr = addr
	cookie := workbenchSessionCookie(t, s)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	headers := http.Header{
		"Origin": {"http://" + addr},
		"Cookie": {cookie.Name + "=" + cookie.Value},
	}
	conn, _, err := websocket.Dial(ctx, "ws://"+addr+"/v1/events/ws", &websocket.DialOptions{HTTPHeader: headers})
	if err != nil {
		t.Fatalf("dial events ws: %v", err)
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()

	sub, _ := json.Marshal(eventWSCommand{Op: "sub", ID: "ca", Topic: "coding_agents:ses_1"})
	if err := conn.Write(ctx, websocket.MessageText, sub); err != nil {
		t.Fatal(err)
	}
	readBody := func() agentcontrol.ListResult {
		t.Helper()
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				t.Fatalf("read frame: %v", err)
			}
			var frame struct {
				Event string          `json:"event"`
				Data  json.RawMessage `json:"data"`
			}
			if err := json.Unmarshal(data, &frame); err != nil {
				t.Fatal(err)
			}
			if frame.Event != "coding_agents" {
				continue
			}
			var body agentcontrol.ListResult
			if err := json.Unmarshal(frame.Data, &body); err != nil {
				t.Fatalf("payload %s: %v", frame.Data, err)
			}
			return body
		}
	}
	first := readBody()
	if first.Core != "running" || len(first.Items) != 1 || first.Items[0].ID != env.res.ID || !first.CanControl {
		t.Fatalf("first body = %+v", first)
	}
	// Locking the chat changes can_control, so the topic sends a new body.
	if err := env.svc.SetLocked("ses_1", true); err != nil {
		t.Fatal(err)
	}
	second := readBody()
	if second.CanControl {
		t.Fatalf("body after lock = %+v, want can_control false", second)
	}
}

type lockedFlagBackend struct {
	*fakeWebBackend
	mu     sync.Mutex
	locked []bool
}

func (b *lockedFlagBackend) Send(ctx context.Context, id, text string, attachments []string, replyTo int64) (SendResult, error) {
	b.mu.Lock()
	b.locked = append(b.locked, core.IsLockedOwnerMessage(ctx))
	b.mu.Unlock()
	return b.fakeWebBackend.Send(ctx, id, text, attachments, replyTo)
}

func TestLockedRemoteMessageIsMarkedLocked(t *testing.T) {
	s, token, _ := newRemoteTestServer(t, remoteEnabledConfig())
	cookie, csrf := remoteTokenLogin(t, s, token)
	backend := &lockedFlagBackend{fakeWebBackend: newFakeWebBackend()}
	backend.addSession(core.SessionInfo{ID: "ses_1", Agent: "coder", Channel: "web", Address: "owner"})
	s.SetBackend(backend)

	rr := serveAuth(s, remoteControlRequest(http.MethodPost, "/v1/sessions/ses_1/messages", `{"text":"from locked device"}`, cookie, csrf))
	if rr.Code != http.StatusAccepted {
		t.Fatalf("locked remote message status = %d, body = %q", rr.Code, rr.Body.String())
	}
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if len(backend.locked) != 1 || !backend.locked[0] {
		t.Fatalf("message from locked remote device marked locked = %v, want [true]", backend.locked)
	}
}
