package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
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

// writeCodexModelsCache writes a models_cache.json into a CODEX_HOME.
func writeCodexModelsCache(t *testing.T, home, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(home, "models_cache.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// primeCodexScreen shows an idle recorded screen before a route reads the
// footer, and waits for the hub's mirror to carry it.
func primeCodexScreen(t *testing.T, s *Server, fake *fakeWorkbench, fixture string) {
	t.Helper()
	hub := s.getChatHub("abc")
	hub.addView()
	t.Cleanup(hub.removeView)
	view := waitFakeStream(t, fake, "abc", "view")
	raw := codexScreenFixture(t, fixture)
	view.push([]byte(strings.ReplaceAll(string(raw), "\n", "\r\n")))
	deadline := time.Now().Add(3 * time.Second)
	for {
		if live := hub.currentLive(); live != nil && live.Effort != "" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the idle screen did not reach the mirror")
		}
		time.Sleep(2 * time.Millisecond)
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
		{
			name: "plan", state: "idle", screen: "v177-plan-mode.txt",
			check: func(t *testing.T, live *chatLive) {
				if live.State != "idle" || live.Mode != codexchat.ModePlan {
					t.Fatalf("live = %+v, want idle + plan mode", live)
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
	mu       sync.Mutex
	fake     *fakeWorkbench
	id       string
	phase    string
	model    []string
	effort   []string
	advanced []string
	settle   []string
	writes   []string
}

func newCodexPickerScript(t *testing.T, fake *fakeWorkbench, id string) *codexPickerScript {
	return &codexPickerScript{
		fake:     fake,
		id:       id,
		model:    codexScreenLines(t, "v177-model-picker.txt"),
		effort:   codexScreenLines(t, "v177-effort-picker.txt"),
		advanced: codexScreenLines(t, "v177-effort-advanced.txt"),
		settle:   codexSettledScreen("GPT-6.2-Sol", "low"),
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
		p.push(p.model)
	case p.phase == "model" && strings.Contains(text, "\r"):
		p.phase = "effort"
		p.push(p.effort)
	case p.phase == "effort" && strings.HasSuffix(text, "\r"):
		p.phase = "advanced"
		p.push(p.advanced)
	case p.phase == "effort" && strings.HasSuffix(text, "s"):
		p.phase = "done"
		p.push(p.settle)
	case p.phase == "advanced" && strings.HasSuffix(text, "s"):
		p.phase = "done"
		p.push(p.settle)
	case text == "\x1b":
		p.phase = "done"
		p.push(p.settle)
	}
}

// push shows rows on the fake pane. The caller holds p.mu.
func (p *codexPickerScript) push(rows []string) {
	if len(rows) == 0 {
		return
	}
	p.fake.pushView(p.id, []byte(strings.Join(rows, "\r\n")))
}

func (p *codexPickerScript) setSettle(model, effort string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.settle = codexSettledScreen(model, effort)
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

// TestWorkbenchChatCodexModels reads the model list from the "/model" picker,
// fills each row from the pane's models_cache.json and marks the current effort
// from the footer (spec 88 REQ-WCX-005).
func TestWorkbenchChatCodexModels(t *testing.T) {
	s, cookie, csrf, fake := newCodexChatTestServer(t)
	codexHome := t.TempDir()
	writeCodexModelsCache(t, codexHome, `{
  "models": [
    {"slug":"gpt-6.2-sol","display_name":"GPT-6.2-Sol","supported_reasoning_levels":[
      {"effort":"low"},{"effort":"medium"},{"effort":"high"},{"effort":"xhigh"},{"effort":"max"},{"effort":"ultra"}
    ],"default_reasoning_level":"low"},
    {"slug":"gpt-6.1-terra","display_name":"GPT-6.1 Terra","supported_reasoning_levels":[
      {"effort":"low"},{"effort":"medium"},{"effort":"high"},{"effort":"xhigh"}
    ],"default_reasoning_level":"low"}
  ]
}`)
	fake.setSession("abc", func(sess *workbench.Session) { sess.AgentConfigDir = codexHome })
	primeCodexScreen(t, s, fake, "v177-idle.txt")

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
	if body.Models[0].Label != "GPT-6.3-Astra" || body.Models[0].Current {
		t.Fatalf("first model = %+v", body.Models[0])
	}
	if !reflect.DeepEqual(body.Models[0].Efforts, codexFallbackEfforts) {
		t.Errorf("uncached model efforts = %q, want fallback %q", body.Models[0].Efforts, codexFallbackEfforts)
	}
	current := body.Models[1]
	if current.Label != "GPT-6.2-Sol" || !current.Current || current.Effort != "low" {
		t.Fatalf("current model = %+v, want GPT-6.2-Sol low", current)
	}
	wantLevels := []string{"low", "medium", "high", "xhigh", "max", "ultra"}
	if !reflect.DeepEqual(current.Efforts, wantLevels) {
		t.Errorf("current efforts = %q, want %q", current.Efforts, wantLevels)
	}
	terra := body.Models[3]
	if terra.Label != "GPT-6.1 Terra" || terra.Current || terra.Effort != "" {
		t.Fatalf("terra model = %+v", terra)
	}
	if want := []string{"low", "medium", "high", "xhigh"}; !reflect.DeepEqual(terra.Efforts, want) {
		t.Errorf("terra efforts = %q, want %q", terra.Efforts, want)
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
// Enter on a level row, because Enter changes Codex's global default.
func TestWorkbenchChatCodexModelSelect(t *testing.T) {
	s, cookie, csrf, fake := newCodexChatTestServer(t)
	script := newCodexPickerScript(t, fake, "abc")
	script.setSettle("GPT-6.1 Terra", "high")
	fake.controlHook = script.hook

	rr := workbenchRequest(s, http.MethodPost, "/v1/workbench/sessions/abc/chat/model",
		`{"model":"GPT-6.1 Terra","effort":"high"}`, cookie, csrf)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("status = %d, body = %q", rr.Code, rr.Body.String())
	}

	writes := script.snapshotWrites()
	var modelWrite, effortWrite string
	for _, w := range writes {
		if w == "\x1b[B\x1b[B\r" {
			modelWrite = w
		}
		if strings.HasSuffix(w, "s") && !strings.Contains(w, "\r") {
			effortWrite = w
		}
	}
	if modelWrite != "\x1b[B\x1b[B\r" {
		t.Fatalf("model keys = %q, want two Downs then Enter", modelWrite)
	}
	if effortWrite != "\x1b[B\x1b[Bs" {
		t.Fatalf("effort keys = %q, want two Downs from Low then s", effortWrite)
	}
	if last := writes[len(writes)-1]; strings.Contains(last, "\r") {
		t.Fatalf("last write = %q, want no Enter after the effort picker", last)
	}
}

// TestWorkbenchChatCodexModelSelectUltra reaches Ultra through the
// "More reasoning…" row and the "Advanced Reasoning" submenu, confirming the
// level with "s" (spec 88 REQ-WCX-005).
func TestWorkbenchChatCodexModelSelectUltra(t *testing.T) {
	s, cookie, csrf, fake := newCodexChatTestServer(t)
	script := newCodexPickerScript(t, fake, "abc")
	script.setSettle("GPT-6.2-Sol", "ultra")
	fake.controlHook = script.hook

	rr := workbenchRequest(s, http.MethodPost, "/v1/workbench/sessions/abc/chat/model",
		`{"model":"GPT-6.2-Sol","effort":"ultra"}`, cookie, csrf)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("status = %d, body = %q", rr.Code, rr.Body.String())
	}

	writes := script.snapshotWrites()
	moreKeys := strings.Repeat("\x1b[B", 4) + "\r"
	ultraKeys := "\x1b[Bs"
	var moreWrite, levelWrite string
	for _, w := range writes {
		if w == moreKeys {
			moreWrite = w
		}
		if w == ultraKeys {
			levelWrite = w
		}
	}
	if moreWrite != moreKeys {
		t.Fatalf("More reasoning keys = %q, want four Downs then Enter", moreWrite)
	}
	if levelWrite != ultraKeys {
		t.Fatalf("Ultra keys = %q, want one Down then s", levelWrite)
	}
	if strings.Contains(levelWrite, "\r") {
		t.Fatalf("Ultra keys = %q, want no Enter on a level row", levelWrite)
	}
}

// TestWorkbenchChatCodexModelKeepsCurrentEffort sends no effort and presses "s"
// on the row Codex marks "(current)", so the level already in use stays.
func TestWorkbenchChatCodexModelKeepsCurrentEffort(t *testing.T) {
	s, cookie, csrf, fake := newCodexChatTestServer(t)
	script := newCodexPickerScript(t, fake, "abc")
	fake.controlHook = script.hook

	rr := workbenchRequest(s, http.MethodPost, "/v1/workbench/sessions/abc/chat/model",
		`{"model":"GPT-6.2-Sol"}`, cookie, csrf)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("status = %d, body = %q", rr.Code, rr.Body.String())
	}

	found := false
	for _, w := range script.snapshotWrites() {
		if w == "s" {
			found = true
		}
	}
	if !found {
		t.Fatal("the current effort row was not confirmed with s")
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

// TestWorkbenchChatCodexMode tests Codex mode switching: Shift+Tab for Plan
// mode, /permissions for permission presets (including Full Access confirm),
// invalid mode rejection, and busy refusal.
func TestWorkbenchChatCodexMode(t *testing.T) {
	s, cookie, csrf, fake := newCodexChatTestServer(t)
	fake.sessions[0].Cols = 120

	idle := codexScreenLines(t, "v177-idle.txt")
	plan := codexScreenLines(t, "v177-plan-mode.txt")
	perms := codexScreenLines(t, "v177-permissions-picker.txt")
	confirm := codexScreenLines(t, "v177-full-access-confirm.txt")

	var (
		mu      sync.Mutex
		inPlan  bool
		inPerms bool
		inConf  bool
		cursor  int
		wantCmd bool
	)
	push := func(lines []string) {
		if view := fake.streamFor("abc", "view"); view != nil {
			view.push([]byte("\x1b[2J\x1b[H" + strings.Join(lines, "\r\n")))
		}
	}
	fake.controlHook = func(b []byte) {
		mu.Lock()
		defer mu.Unlock()
		text := string(b)
		switch {
		case text == "\x1b[Z":
			inPlan = !inPlan
			if inPlan {
				push(plan)
			} else {
				push(idle)
			}
		case strings.Contains(text, "/permissions"):
			wantCmd = true
		case wantCmd && text == "\r":
			wantCmd = false
			inPerms = true
			cursor = 1 // v177-permissions-picker.txt cursor starts on Approve for me (index 1)
			push(perms)
		case inPerms && text == "\x1b[B":
			if cursor < 3 {
				cursor++
			}
		case inPerms && text == "\x1b[A":
			if cursor > 0 {
				cursor--
			}
		case inPerms && text == "\x1b":
			inPerms = false
			push(idle)
		case inPerms && text == "\r":
			inPerms = false
			if cursor == 2 {
				inConf = true
				push(confirm)
			} else {
				push(idle)
			}
		case inConf && text == "\r":
			inConf = false
			push(idle)
		}
	}

	// Start with idle Codex screen on the hub.
	hub := s.getChatHub("abc")
	stopHubAfter(t, hub)
	hub.addView()
	defer hub.removeView()
	view := waitFakeStream(t, fake, "abc", "view")
	view.push([]byte("\x1b[2J\x1b[H" + strings.Join(idle, "\r\n")))

	// 1. Switch to Plan mode via Shift+Tab.
	rr := workbenchRequest(s, http.MethodPost, "/v1/workbench/sessions/abc/chat/mode", `{"mode":"plan"}`, cookie, csrf)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"plan"`) {
		t.Fatalf("plan status = %d, body = %q", rr.Code, rr.Body.String())
	}

	// 2. Switch from Plan mode to Approve for me ("auto"): exits Plan mode,
	// opens /permissions (where Approve for me is already current) and closes it.
	rr = workbenchRequest(s, http.MethodPost, "/v1/workbench/sessions/abc/chat/mode", `{"mode":"auto"}`, cookie, csrf)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"auto"`) {
		t.Fatalf("auto status = %d, body = %q", rr.Code, rr.Body.String())
	}

	// 3. Switch to Full Access ("bypassPermissions"): moves down from cursor 1
	// to index 2, confirms "Yes, continue anyway", and closes.
	rr = workbenchRequest(s, http.MethodPost, "/v1/workbench/sessions/abc/chat/mode", `{"mode":"bypassPermissions"}`, cookie, csrf)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"bypassPermissions"`) {
		t.Fatalf("full access status = %d, body = %q", rr.Code, rr.Body.String())
	}

	// 4. Reject unknown mode.
	rr = workbenchRequest(s, http.MethodPost, "/v1/workbench/sessions/abc/chat/mode", `{"mode":"acceptEdits"}`, cookie, csrf)
	assertAuthError(t, rr, http.StatusBadRequest, "invalid_request")

	// 5. Refuse while Codex is working.
	fake.setSession("abc", func(s *workbench.Session) { s.AgentState = "working" })
	rr = workbenchRequest(s, http.MethodPost, "/v1/workbench/sessions/abc/chat/mode", `{"mode":"plan"}`, cookie, csrf)
	assertAuthError(t, rr, http.StatusConflict, "busy")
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

const codexChildID = "66666666-6666-6666-6666-666666666666"

// TestWorkbenchChatCodexBackgroundSubagent drives the chat routes with the
// anonymized rollout excerpt: the snapshot carries the running and failed
// background shells and the completed sub-agent task, the spawn_agent row
// points at the child thread, and the agent route serves the child rollout.
func TestWorkbenchChatCodexBackgroundSubagent(t *testing.T) {
	stubChatHome(t, t.TempDir())
	codexHome := t.TempDir()
	writeCodexRollout(t, codexHome, codexTestID, "background-subagent.jsonl")
	writeCodexRollout(t, codexHome, codexChildID, "subagent-child.jsonl")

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
	if !up.Available || !up.Reset || up.Agent != "codex" || up.Meta == nil {
		t.Fatalf("snapshot = %+v", up)
	}
	var bg1, bg2, spawn *claudechat.Item
	for i := range up.Items {
		it := &up.Items[i]
		if it.Kind != "tool" {
			continue
		}
		switch it.ToolUseID {
		case "call_bg1":
			bg1 = it
		case "call_bg2":
			bg2 = it
		case "call_spawn":
			spawn = it
		}
	}
	if bg1 == nil || bg1.Summary == nil || bg1.Summary.Target != "npm run dev" ||
		bg1.Result == nil || !strings.Contains(bg1.Result.Text, `"chunk_id":"c1"`) {
		t.Fatalf("running shell item = %+v", bg1)
	}
	if bg2 == nil || bg2.Summary == nil || bg2.Summary.Target != "go test ./..." ||
		bg2.Result == nil || !strings.Contains(bg2.Result.Text, `"chunk_id":"c2"`) {
		t.Fatalf("failed shell item = %+v", bg2)
	}
	if spawn == nil || spawn.Agent == nil || spawn.Agent.AgentID != codexChildID ||
		spawn.Agent.AgentType != "agent" || !spawn.Agent.Background ||
		spawn.Summary == nil || spawn.Summary.Target != "docs" {
		t.Fatalf("spawn item = %+v", spawn)
	}
	if len(up.Meta.Tasks) != 3 {
		t.Fatalf("tasks = %+v, want 3", up.Meta.Tasks)
	}
	var running, failed, agentTask *claudechat.Task
	for i := range up.Meta.Tasks {
		task := &up.Meta.Tasks[i]
		switch task.ID {
		case "4242":
			running = task
		case "4243":
			failed = task
		case codexChildID:
			agentTask = task
		}
	}
	if running == nil || running.Kind != "shell" || running.Status != "running" || running.Title != "npm run dev" {
		t.Fatalf("running task = %+v", running)
	}
	if failed == nil || failed.Kind != "shell" || failed.Status != "failed" ||
		failed.Title != "go test ./..." || failed.Summary != "2s · exit code 1" {
		t.Fatalf("failed task = %+v", failed)
	}
	if agentTask == nil || agentTask.Kind != "agent" || agentTask.Status != "completed" ||
		agentTask.Title != "docs" || agentTask.Summary != "Docs look consistent. Two endpoints documented." {
		t.Fatalf("agent task = %+v", agentTask)
	}

	rr = workbenchRequest(s, http.MethodGet, "/v1/workbench/sessions/abc/chat/agents/"+codexChildID, "", cookie, csrf)
	if rr.Code != http.StatusOK {
		t.Fatalf("agent status = %d, body = %q", rr.Code, rr.Body.String())
	}
	var body chatAgentBody
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.AgentID != codexChildID || body.AgentType != "agent" || body.Description != "docs" ||
		body.Model != "gpt-6.2-astra" || !body.Finished || body.Steps != 1 {
		t.Fatalf("agent body = %+v", body)
	}
	report := ""
	for _, it := range body.Items {
		if it.Kind == "tool" && it.Summary != nil && it.Summary.Target == "cat docs/api.md" &&
			(it.Result == nil || !strings.Contains(it.Result.Text, "/v1/workbench/sessions")) {
			t.Errorf("child step = %+v", it)
		}
		if it.Kind == "assistant" && it.Text != "" {
			report = it.Text
		}
	}
	if report != "Docs match the API. Two endpoints documented." {
		t.Errorf("child report = %q", report)
	}

	rr = workbenchRequest(s, http.MethodGet, "/v1/workbench/sessions/abc/chat/agents/99999999-9999-9999-9999-999999999999", "", cookie, csrf)
	assertAuthError(t, rr, http.StatusNotFound, "not_found")
}
