package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/workbench"
	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
	"github.com/ridhomujizat/lana-harness/internal/workbench/codexchat"
)

// Spec 88 REQ-WCX-005: the Codex chat view reads the rollout for the transcript
// and the pane's screen for what the file does not have yet, like the agy view.
const (
	codexRolloutTestdata = "../internal/workbench/codexchat/testdata/rollouts"
	codexScreenTestdata  = "../internal/workbench/codexchat/testdata/screens"
	codexTestID          = "01a27528-3c40-7690-b179-e996ec4cbdbb"
)

// writeCodexRollout copies a rollout fixture into a CODEX_HOME's sessions
// layout, where codexchat.Locate finds it by the recorded id.
func writeCodexRollout(t *testing.T, codexHome, id, fixture string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(codexRolloutTestdata, fixture))
	if err != nil {
		t.Fatalf("read codex rollout %s: %v", fixture, err)
	}
	dir := filepath.Join(codexHome, "sessions", "2026", "12", "14")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "rollout-2026-12-14T15-25-04-"+id+".jsonl")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// codexScreenFixture reads a recorded Codex screen fixture.
func codexScreenFixture(t *testing.T, name string) []byte {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(codexScreenTestdata, name))
	if err != nil {
		t.Fatalf("read codex screen %s: %v", name, err)
	}
	return body
}

// codexScreenLines reads a recorded Codex screen fixture as rows.
func codexScreenLines(t *testing.T, name string) []string {
	t.Helper()
	return strings.Split(string(codexScreenFixture(t, name)), "\n")
}

// codexSettledScreen is the idle screen a pane shows after the picker closes.
func codexSettledScreen(model, effort string) []string {
	return []string{
		"› Ask Codex to do anything",
		"",
		"  " + model + " " + effort + " · /work",
		"  ← for agents · ? for shortcuts",
	}
}

// TestWorkbenchChatCodexSnapshot serves a Codex rollout from the pane's
// recorded CODEX_HOME, both as the first snapshot and as a ?before page.
func TestWorkbenchChatCodexSnapshot(t *testing.T) {
	stubChatHome(t, t.TempDir())
	codexHome := t.TempDir()
	writeCodexRollout(t, codexHome, codexTestID, "tools-edit.jsonl")

	s, cookie, csrf := newWorkbenchServer(t)
	stopHubsAfter(t, s)
	fake := newFakeWorkbench()
	fake.sessions = []workbench.Session{{
		ID:                "abc",
		Agent:             "codex",
		Cwd:               "/work",
		ConversationAgent: "codex",
		ConversationID:    codexTestID,
		AgentConfigDir:    codexHome,
	}}
	s.SetWorkbench(fake)

	rr := workbenchRequest(s, http.MethodGet, "/v1/workbench/sessions/abc/chat", "", cookie, csrf)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", rr.Code, rr.Body.String())
	}
	var up ChatUpdate
	if err := json.Unmarshal(rr.Body.Bytes(), &up); err != nil {
		t.Fatal(err)
	}
	if !up.Available || !up.Reset || up.Agent != "codex" {
		t.Fatalf("snapshot = %+v", up)
	}
	if up.Conversation == nil || up.Conversation.ID != codexTestID {
		t.Fatalf("conversation = %+v", up.Conversation)
	}
	if up.Meta == nil || up.Meta.Model != "gpt-6.2-astra" {
		t.Fatalf("meta = %+v", up.Meta)
	}
	if len(up.Items) == 0 {
		t.Fatal("snapshot carried no items")
	}

	last := up.Items[len(up.Items)-1].ID
	rr = workbenchRequest(s, http.MethodGet, "/v1/workbench/sessions/abc/chat?before="+last, "", cookie, csrf)
	if rr.Code != http.StatusOK {
		t.Fatalf("page status = %d, body = %q", rr.Code, rr.Body.String())
	}
	var page ChatUpdate
	if err := json.Unmarshal(rr.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Reset || len(page.Items) == 0 || page.Agent != "codex" {
		t.Fatalf("page = %+v", page)
	}
}

// TestWorkbenchChatCodexLive covers the screen state the chat reports for idle,
// working and an approval dialog (spec 88 REQ-WCX-005).
func TestWorkbenchChatCodexLive(t *testing.T) {
	cases := []struct {
		name   string
		state  string
		screen string
		check  func(*testing.T, *chatLive)
	}{
		{
			name: "idle", state: "idle", screen: "idle-start.txt",
			check: func(t *testing.T, live *chatLive) {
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
			check: func(t *testing.T, live *chatLive) {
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
			check: func(t *testing.T, live *chatLive) {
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
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hub := newChatHub(nil, "abc")
			hub.agent = "codex"
			mirror := claudechat.NewMirror(200, 40)
			defer mirror.Close()
			raw := codexScreenFixture(t, tc.screen)
			if _, err := mirror.Write([]byte(strings.ReplaceAll(string(raw), "\n", "\r\n"))); err != nil {
				t.Fatal(err)
			}
			hub.mirror = mirror

			hub.updateLive(workbench.Session{ID: "abc", AgentState: tc.state})
			live := hub.currentLive()
			if live == nil {
				t.Fatal("live = nil")
			}
			if live.Mode != "" {
				t.Fatalf("mode = %q, want none for Codex", live.Mode)
			}
			tc.check(t, live)
		})
	}
}

// TestWorkbenchChatCodexApprovalAnswer answers the approval with the first
// option and checks the keys codexchat.AnswerKeys picked reach the pane.
func TestWorkbenchChatCodexApprovalAnswer(t *testing.T) {
	shortenChatTimers(t)
	stubChatHome(t, t.TempDir())
	s, cookie, csrf := newWorkbenchServer(t)
	stopHubsAfter(t, s)
	fake := newFakeWorkbench()
	fake.sessions = []workbench.Session{{ID: "abc", Agent: "codex", AgentState: "blocked", Cols: 200, Rows: 40}}
	s.SetWorkbench(fake)

	hub := s.getChatHub("abc")
	stopHubAfter(t, hub)
	hub.addView()
	view := waitFakeStream(t, fake, "abc", "view")
	raw := codexScreenFixture(t, "approval.txt")
	view.push([]byte(strings.ReplaceAll(string(raw), "\n", "\r\n")))
	waitChatDialog(t, hub)

	rr := workbenchRequest(s, http.MethodPost, "/v1/workbench/sessions/abc/chat/keys", `{"option":0}`, cookie, csrf)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("answer status = %d, body = %q", rr.Code, rr.Body.String())
	}
	ctrl := fake.streamFor("abc", "control")
	if ctrl == nil || !bytes.Contains(ctrl.input(), []byte("y")) {
		t.Fatalf("control input = %q, want the approval shortcut y", ctrl.input())
	}
}

// codexPickerScript feeds the recorded Codex screens to a fake pane in response
// to the keys the model routes write.
type codexPickerScript struct {
	mu     sync.Mutex
	fake   *fakeWorkbench
	id     string
	phase  string
	model  []string
	effort []string
	settle []string
	writes []string
}

func newCodexPickerScript(t *testing.T, fake *fakeWorkbench, id string) *codexPickerScript {
	return &codexPickerScript{
		fake:   fake,
		id:     id,
		model:  codexScreenLines(t, "model-picker.txt"),
		effort: codexScreenLines(t, "effort-picker.txt"),
		settle: codexSettledScreen("GPT-6.1 Terra", "high"),
	}
}

func (p *codexPickerScript) hook(b []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	text := string(b)
	p.writes = append(p.writes, text)
	switch {
	case p.phase == "" && text == "\r":
		p.phase = "model"
		p.fake.pushView(p.id, []byte(strings.Join(p.model, "\r\n")))
	case p.phase == "model" && strings.Contains(text, "\r"):
		p.phase = "effort"
		p.fake.pushView(p.id, []byte(strings.Join(p.effort, "\r\n")))
	case p.phase == "effort" && strings.HasSuffix(text, "s"):
		p.phase = "done"
		p.fake.pushView(p.id, []byte(strings.Join(p.settle, "\r\n")))
	case text == "\x1b":
		p.phase = "done"
		p.fake.pushView(p.id, []byte(strings.Join(p.settle, "\r\n")))
	}
}

func (p *codexPickerScript) snapshotWrites() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.writes...)
}

// newCodexChatTestServer returns a server whose one session is an idle Codex
// pane with a fake backend, plus that backend.
func newCodexChatTestServer(t *testing.T) (*Server, *http.Cookie, string, *fakeWorkbench) {
	t.Helper()
	shortenChatTimers(t)
	shortenAgyPickerTimers(t)
	chatIdleStop = time.Minute
	stubChatHome(t, t.TempDir())
	s, cookie, csrf := newWorkbenchServer(t)
	stopHubsAfter(t, s)
	fake := newFakeWorkbench()
	fake.sessions = []workbench.Session{{
		ID: "abc", Agent: "codex", AgentState: "idle", Cols: 100, Rows: 40, Cwd: "/work",
	}}
	s.SetWorkbench(fake)
	return s, cookie, csrf, fake
}

// TestWorkbenchChatCodexModels reads the model list from the "/model" picker and
// closes it with Esc.
func TestWorkbenchChatCodexModels(t *testing.T) {
	s, cookie, csrf, fake := newCodexChatTestServer(t)
	script := newCodexPickerScript(t, fake, "abc")
	fake.controlHook = script.hook

	rr := workbenchRequest(s, http.MethodGet, "/v1/workbench/sessions/abc/chat/models", "", cookie, csrf)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", rr.Code, rr.Body.String())
	}
	var body chatModelsBody
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Models) != 8 {
		t.Fatalf("models = %+v, want 8", body.Models)
	}
	if body.Models[0].Label != "GPT-6.2-Sol" || body.Models[0].Current {
		t.Fatalf("first model = %+v", body.Models[0])
	}
	if body.Models[1].Label != "GPT-6.2-Astra" || !body.Models[1].Current {
		t.Fatalf("second model = %+v", body.Models[1])
	}
	escaped := false
	for _, w := range script.snapshotWrites() {
		if w == "\x1b" {
			escaped = true
		}
	}
	if !escaped {
		t.Fatal("the picker was not closed with Esc")
	}
}

// TestWorkbenchChatCodexModelSelect moves the model cursor, confirms it, moves
// the effort cursor and presses "s" for the session only. It never presses
// Enter in the effort picker, because Enter changes Codex's global default.
func TestWorkbenchChatCodexModelSelect(t *testing.T) {
	s, cookie, csrf, fake := newCodexChatTestServer(t)
	script := newCodexPickerScript(t, fake, "abc")
	fake.controlHook = script.hook

	rr := workbenchRequest(s, http.MethodPost, "/v1/workbench/sessions/abc/chat/model",
		`{"model":"GPT-6.1 Terra","effort":"high"}`, cookie, csrf)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("status = %d, body = %q", rr.Code, rr.Body.String())
	}

	writes := script.snapshotWrites()
	var modelWrite, effortWrite string
	for _, w := range writes {
		if w == "\x1b[B\r" {
			modelWrite = w
		}
		if strings.HasSuffix(w, "s") && !strings.Contains(w, "\r") {
			effortWrite = w
		}
	}
	if modelWrite != "\x1b[B\r" {
		t.Fatalf("model keys = %q, want one Down then Enter", modelWrite)
	}
	if effortWrite != "\x1b[B\x1b[Bs" {
		t.Fatalf("effort keys = %q, want two Downs then s", effortWrite)
	}
	if last := writes[len(writes)-1]; strings.Contains(last, "\r") {
		t.Fatalf("last write = %q, want no Enter after the effort picker", last)
	}
}

// TestWorkbenchChatCodexModelBadEffort checks an effort Codex does not offer is
// refused and the picker is closed again.
func TestWorkbenchChatCodexModelBadEffort(t *testing.T) {
	s, cookie, csrf, fake := newCodexChatTestServer(t)
	script := newCodexPickerScript(t, fake, "abc")
	fake.controlHook = script.hook

	rr := workbenchRequest(s, http.MethodPost, "/v1/workbench/sessions/abc/chat/model",
		`{"model":"GPT-6.1 Terra","effort":"extreme"}`, cookie, csrf)
	assertAuthError(t, rr, http.StatusBadRequest, "invalid_request")
	if !strings.Contains(rr.Body.String(), "unknown effort") {
		t.Fatalf("body = %q", rr.Body.String())
	}
}

// TestWorkbenchChatCodexModeOffersNone checks the mode route never sends
// Shift+Tab for a Codex pane.
func TestWorkbenchChatCodexModeOffersNone(t *testing.T) {
	s, cookie, csrf, fake := newCodexChatTestServer(t)

	rr := workbenchRequest(s, http.MethodPost, "/v1/workbench/sessions/abc/chat/mode", `{"mode":"plan"}`, cookie, csrf)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", rr.Code, rr.Body.String())
	}
	var body struct {
		Modes []string `json:"modes"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Modes == nil || len(body.Modes) != 0 {
		t.Fatalf("modes = %#v, want an empty list", body.Modes)
	}
	if ctrl := fake.streamFor("abc", "control"); ctrl != nil && bytes.Contains(ctrl.input(), []byte("\x1b[Z")) {
		t.Fatal("Shift+Tab was sent to a Codex pane")
	}
}

// waitCodexQuestion waits for the hub's live state to report the question tool's
// prompt (spec 88 REQ-WCX-005).
func waitCodexQuestion(t *testing.T, hub *chatHub) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		live := hub.currentLive()
		if live != nil && live.Dialog != nil && live.Dialog.Kind == "question" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("no question on the live state")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// newCodexQuestionTest returns a Codex pane showing the pending question
// fixture, with its answer picker pushed when the daemon presses Shift+Left.
func newCodexQuestionTest(t *testing.T) (*Server, *http.Cookie, string, *fakeWorkbench, *chatHub) {
	t.Helper()
	s, cookie, csrf, fake := newCodexChatTestServer(t)
	hub := s.getChatHub("abc")
	stopHubAfter(t, hub)
	hub.addView()

	view := waitFakeStream(t, fake, "abc", "view")
	raw := codexScreenFixture(t, "question-pending.txt")
	view.push([]byte(strings.ReplaceAll(string(raw), "\n", "\r\n")))
	waitCodexQuestion(t, hub)

	open := codexScreenFixture(t, "question-open.txt")
	open = []byte(strings.ReplaceAll(string(open), "\n", "\r\n"))
	fake.controlHook = func(p []byte) {
		if string(p) == codexchat.QuestionOpenKey {
			fake.pushView("abc", open)
		}
	}
	return s, cookie, csrf, fake, hub
}

// TestWorkbenchChatCodexQuestionAnswer answers option 2 (Green) of a pending
// question: the daemon opens the picker with Shift+Left, moves the cursor once
// and presses Enter (spec 88 REQ-WCX-005).
func TestWorkbenchChatCodexQuestionAnswer(t *testing.T) {
	s, cookie, csrf, fake, hub := newCodexQuestionTest(t)
	if hub.hasDialog() {
		t.Fatal("a pending question blocked the chat")
	}

	rr := workbenchRequest(s, http.MethodPost, "/v1/workbench/sessions/abc/chat/keys", `{"keys":["down","enter"]}`, cookie, csrf)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("answer status = %d, body = %q", rr.Code, rr.Body.String())
	}
	ctrl := fake.streamFor("abc", "control")
	if ctrl == nil {
		t.Fatal("no control stream")
	}
	want := codexchat.QuestionOpenKey + "\x1b[B" + "\r"
	if got := string(ctrl.input()); got != want {
		t.Fatalf("control input = %q, want %q", got, want)
	}
}

// TestWorkbenchChatCodexQuestionWriteIn types a custom answer: the daemon opens
// the picker, moves to the Other row, types the text as plain bytes and presses
// Enter (spec 88 REQ-WCX-005).
func TestWorkbenchChatCodexQuestionWriteIn(t *testing.T) {
	s, cookie, csrf, fake, _ := newCodexQuestionTest(t)

	rr := workbenchRequest(s, http.MethodPost, "/v1/workbench/sessions/abc/chat/keys",
		`{"keys":["down","down","down","text:Purple","enter"]}`, cookie, csrf)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("answer status = %d, body = %q", rr.Code, rr.Body.String())
	}
	ctrl := fake.streamFor("abc", "control")
	if ctrl == nil {
		t.Fatal("no control stream")
	}
	want := codexchat.QuestionOpenKey + "\x1b[B\x1b[B\x1b[B" + "Purple" + "\r"
	if got := string(ctrl.input()); got != want {
		t.Fatalf("control input = %q, want %q", got, want)
	}
}

// TestWorkbenchChatCodexQuestionPendingSay checks the main prompt still takes a
// message while the question only waits for its picker to open (spec 88
// REQ-WCX-005).
func TestWorkbenchChatCodexQuestionPendingSay(t *testing.T) {
	s, cookie, csrf, _, hub := newCodexQuestionTest(t)
	if hub.hasDialog() {
		t.Fatal("a pending question reports an open dialog")
	}

	rr := workbenchRequest(s, http.MethodPost, "/v1/workbench/sessions/abc/chat/say", `{"text":"hi"}`, cookie, csrf)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("say status = %d, body = %q", rr.Code, rr.Body.String())
	}
}
