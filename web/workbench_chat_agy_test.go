package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/workbench"
	"github.com/ridhomujizat/lana-harness/internal/workbench/agychat"
	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

const (
	agyTranscriptTestdata = "../internal/workbench/agychat/testdata/transcripts"
	agyScreenTestdata     = "../internal/workbench/agychat/testdata/screens"
	agyTestID             = "11111111-1111-1111-1111-111111111111"
)

// writeAgyTranscript copies an agy fixture into the transcript layout of an
// account home and returns the transcript path.
func writeAgyTranscript(t *testing.T, home, id, fixture string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(agyTranscriptTestdata, fixture))
	if err != nil {
		t.Fatalf("read agy testdata %s: %v", fixture, err)
	}
	path := agychat.TranscriptPath(home, id)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// writeAgyTranscriptNamed writes a transcript file with the given name in the
// conversation's logs folder.
func writeAgyTranscriptNamed(t *testing.T, home, id, name, body string) string {
	t.Helper()
	dir := filepath.Join(home, ".gemini", "antigravity-cli", "brain", id, ".system_generated", "logs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// writeAgyHistory writes agy's history.jsonl under home with one entry.
func writeAgyHistory(t *testing.T, home, workspace, id string, at int64) {
	t.Helper()
	dir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	line := fmt.Sprintf(`{"display":"x","timestamp":%d,"workspace":%q,"conversationId":%q}`+"\n", at, workspace, id)
	if err := os.WriteFile(filepath.Join(dir, "history.jsonl"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
}

// stubChatHome points the chat home at dir, like stubChatLocate does for Claude.
func stubChatHome(t *testing.T, dir string) {
	t.Helper()
	old := chatHome
	chatHome = func() (string, error) { return dir, nil }
	t.Cleanup(func() { chatHome = old })
}

// stubLocateAgy points the agy conversation lookup at a fixed answer.
func stubLocateAgy(t *testing.T, conv claudechat.Conversation, ok bool) {
	t.Helper()
	old := chatLocateAgy
	chatLocateAgy = func(workbench.Session, string) (claudechat.Conversation, bool) { return conv, ok }
	t.Cleanup(func() { chatLocateAgy = old })
}

// agyScreenFixture reads a rendered agy screen fixture.
func agyScreenFixture(t *testing.T, name string) []byte {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(agyScreenTestdata, name))
	if err != nil {
		t.Fatalf("read agy screen %s: %v", name, err)
	}
	return body
}

func TestWorkbenchChatAgySnapshot(t *testing.T) {
	ownerHome := t.TempDir()
	accountHome := t.TempDir()
	stubChatHome(t, ownerHome)
	writeAgyTranscript(t, accountHome, agyTestID, "tools.jsonl")

	s, cookie, csrf := newWorkbenchServer(t)
	stopHubsAfter(t, s)
	fake := newFakeWorkbench()
	fake.sessions = []workbench.Session{{
		ID:                "abc",
		Agent:             "agy",
		Cwd:               "/work",
		ConversationAgent: "agy",
		ConversationID:    agyTestID,
		AgentConfigDir:    accountHome,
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
	if !up.Available || !up.Reset || up.Agent != "agy" {
		t.Fatalf("snapshot = %+v", up)
	}
	if up.Conversation == nil || up.Conversation.ID != agyTestID {
		t.Fatalf("conversation = %+v", up.Conversation)
	}
	if up.Meta == nil || up.Meta.Model != "gemini-4-neon-xhigh" {
		t.Fatalf("meta = %+v", up.Meta)
	}
	if len(up.Items) != 4 {
		t.Fatalf("items = %d, want 4", len(up.Items))
	}

	// A ?before page goes back through the agy reader too.
	last := up.Items[len(up.Items)-1].ID
	rr = workbenchRequest(s, http.MethodGet, "/v1/workbench/sessions/abc/chat?before="+last, "", cookie, csrf)
	if rr.Code != http.StatusOK {
		t.Fatalf("page status = %d, body = %q", rr.Code, rr.Body.String())
	}
	var page ChatUpdate
	if err := json.Unmarshal(rr.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Reset || len(page.Items) == 0 || page.Agent != "agy" {
		t.Fatalf("page = %+v", page)
	}
}

// TestWorkbenchChatAgyPrefersFullTranscript checks that a conversation with
// both transcript.jsonl and transcript_full.jsonl serves the uncut reply from
// the full file.
func TestWorkbenchChatAgyPrefersFullTranscript(t *testing.T) {
	ownerHome := t.TempDir()
	accountHome := t.TempDir()
	stubChatHome(t, ownerHome)

	long := strings.Repeat("uncut-", 1500) + "middle-marker" + strings.Repeat("-tail", 1500)
	cut := strings.Repeat("uncut-", 100) + "\n<truncated 12000 bytes>\n" + strings.Repeat("-tail", 100)
	replyLine := func(content string) string {
		raw, err := json.Marshal(map[string]any{
			"step_index": 1,
			"source":     "MODEL",
			"type":       "PLANNER_RESPONSE",
			"status":     "DONE",
			"created_at": "2026-12-10T00:00:01Z",
			"model":      "gemini-4-neon-xhigh",
			"content":    content,
		})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw) + "\n"
	}
	userLine := `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-10T00:00:00Z","content":"<USER_REQUEST>\nhi\n</USER_REQUEST>"}` + "\n"
	writeAgyTranscriptNamed(t, accountHome, agyTestID, "transcript.jsonl", userLine+replyLine(cut))
	writeAgyTranscriptNamed(t, accountHome, agyTestID, "transcript_full.jsonl", userLine+replyLine(long))

	s, cookie, csrf := newWorkbenchServer(t)
	stopHubsAfter(t, s)
	fake := newFakeWorkbench()
	fake.sessions = []workbench.Session{{
		ID:                "abc",
		Agent:             "agy",
		Cwd:               "/work",
		ConversationAgent: "agy",
		ConversationID:    agyTestID,
		AgentConfigDir:    accountHome,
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
	if !up.Available || up.Conversation == nil || up.Conversation.ID != agyTestID {
		t.Fatalf("snapshot = %+v conversation = %+v", up, up.Conversation)
	}
	var reply string
	for _, it := range up.Items {
		if it.ID == "s1" {
			reply = it.Text
		}
	}
	if reply != long || strings.Contains(reply, "<truncated") || !strings.Contains(reply, "middle-marker") {
		t.Fatalf("reply len = %d, want uncut %d with its middle", len(reply), len(long))
	}
}

func TestWorkbenchChatAgyHistoryFallback(t *testing.T) {
	home := t.TempDir()
	cwd := filepath.Join(home, "work")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	writeAgyTranscript(t, home, agyTestID, "pong.jsonl")
	now := time.Now()
	writeAgyHistory(t, home, cwd, agyTestID, now.UnixMilli())
	stubChatHome(t, home)

	s, cookie, csrf := newWorkbenchServer(t)
	stopHubsAfter(t, s)
	fake := newFakeWorkbench()
	fake.sessions = []workbench.Session{{
		ID:      "abc",
		Agent:   "agy",
		Cwd:     cwd,
		Created: now.Add(-time.Hour),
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
	if !up.Available || up.Conversation == nil || up.Conversation.ID != agyTestID {
		t.Fatalf("snapshot = %+v conversation = %+v", up, up.Conversation)
	}
	if len(up.Items) != 2 {
		t.Fatalf("items = %d, want 2", len(up.Items))
	}
}

func TestWorkbenchChatAgyWaiting(t *testing.T) {
	stubChatHome(t, t.TempDir())
	accountHome := t.TempDir()

	s, cookie, csrf := newWorkbenchServer(t)
	stopHubsAfter(t, s)
	fake := newFakeWorkbench()
	fake.sessions = []workbench.Session{{
		ID:                "abc",
		Agent:             "agy",
		ConversationAgent: "agy",
		ConversationID:    agyTestID,
		AgentConfigDir:    accountHome,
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
	if up.Available || up.Reason != "waiting" || up.Agent != "agy" {
		t.Fatalf("update = %+v, want waiting", up)
	}
}

func TestWorkbenchChatAgyUnsupportedAgent(t *testing.T) {
	s, cookie, csrf := newWorkbenchServer(t)
	stopHubsAfter(t, s)
	fake := newFakeWorkbench()
	fake.sessions = []workbench.Session{{ID: "abc", Agent: "aider"}}
	s.SetWorkbench(fake)

	rr := workbenchRequest(s, http.MethodGet, "/v1/workbench/sessions/abc/chat", "", cookie, csrf)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", rr.Code, rr.Body.String())
	}
	var up ChatUpdate
	if err := json.Unmarshal(rr.Body.Bytes(), &up); err != nil {
		t.Fatal(err)
	}
	if up.Available || up.Reason != "unsupported_agent" || up.Agent != "aider" {
		t.Fatalf("update = %+v, want unsupported_agent", up)
	}

	rr = workbenchRequest(s, http.MethodPost, "/v1/workbench/sessions/abc/chat/say", `{"text":"hi"}`, cookie, csrf)
	assertAuthError(t, rr, http.StatusConflict, "not_claude")
}

// shortenAgyPickerTimers makes the model picker waits fast and restores them
// afterwards.
func shortenAgyPickerTimers(t *testing.T) {
	t.Helper()
	open, enter, step, closeWait, lock := chatPickerOpenWait, chatPickerEnterWait, chatPickerStepWait, chatPickerCloseWait, chatPickerLockWait
	chatPickerOpenWait = 500 * time.Millisecond
	chatPickerEnterWait = 100 * time.Millisecond
	chatPickerStepWait = 200 * time.Millisecond
	chatPickerCloseWait = 200 * time.Millisecond
	chatPickerLockWait = 100 * time.Millisecond
	t.Cleanup(func() {
		chatPickerOpenWait, chatPickerEnterWait, chatPickerStepWait, chatPickerCloseWait, chatPickerLockWait = open, enter, step, closeWait, lock
	})
}

// agyPickerLines reads a rendered picker fixture into screen rows.
func agyPickerLines(t *testing.T, name string) []string {
	t.Helper()
	return strings.Split(string(agyScreenFixture(t, name)), "\n")
}

// agyPickerWithCursor moves a picker fixture's cursor to the row for label, so a
// synthesized screen can stand in for a row without a fixture of its own.
func agyPickerWithCursor(lines []string, label string) []string {
	out := append([]string(nil), lines...)
	for i, line := range out {
		if strings.HasPrefix(line, "> ") {
			out[i] = "  " + line[2:]
		}
	}
	for i, line := range out {
		body := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), ">"))
		if body == label || strings.HasPrefix(body, label+" ") {
			out[i] = "> " + body
			break
		}
	}
	return out
}

// agyProbeScreens is the picker screen for each cursor position, from Neon at
// the top to Claude Sonnet 5.5 at the bottom. Claude Opus 5.5 has no fixture of
// its own, so the Sonnet screen stands in with the cursor moved.
func agyProbeScreens(t *testing.T) [][]string {
	t.Helper()
	return [][]string{
		agyPickerLines(t, "model-picker-neon.txt"),
		agyPickerLines(t, "model-picker-carbon.txt"),
		agyPickerLines(t, "model-picker-hydrogen.txt"),
		agyPickerLines(t, "model-picker-orchestrator.txt"),
		agyPickerWithCursor(agyPickerLines(t, "model-picker-sonnet.txt"), "Claude Opus 5.5"),
		agyPickerLines(t, "model-picker-sonnet.txt"),
	}
}

// pickerScript is a scripted screen and key sink for one picker walk.
type pickerScript struct {
	screens [][]string
	at      int
	keys    []string
	down    map[int]int
	up      map[int]int
	left    map[int]int
	right   map[int]int
}

func (p *pickerScript) read() []string { return p.screens[p.at] }

func (p *pickerScript) press(key string) error {
	p.keys = append(p.keys, key)
	var (
		next int
		ok   bool
	)
	switch key {
	case "down":
		next, ok = p.down[p.at]
	case "up":
		next, ok = p.up[p.at]
	case "left":
		next, ok = p.left[p.at]
	case "right":
		next, ok = p.right[p.at]
	}
	if ok {
		p.at = next
	}
	return nil
}

func (p *pickerScript) keyNames() string { return strings.Join(p.keys, ",") }

func TestProbeModelPicker(t *testing.T) {
	script := &pickerScript{
		screens: agyProbeScreens(t),
		down:    map[int]int{0: 1, 1: 2, 2: 3, 3: 4, 4: 5},
	}
	rows, ok := probeModelPicker(script.read, script.press)
	if !ok {
		t.Fatal("probe failed")
	}
	want := []modelPickerRow{
		{Label: "Gemini 4 Neon", Current: true, Efforts: []string{"low", "medium", "high", "xhigh"}, Effort: "xhigh"},
		{Label: "Gemini 4 Carbon", Efforts: []string{"low", "medium", "high"}, Effort: "medium"},
		{Label: "Gemini 4 Hydrogen", Efforts: []string{"low", "medium", "high", "xhigh"}, Effort: "medium"},
		{Label: "Orchestrator"},
		{Label: "Claude Opus 5.5", Efforts: []string{"low", "medium", "high"}, Effort: "medium"},
		{Label: "Claude Sonnet 5.5", Efforts: []string{"low", "medium", "high"}, Effort: "medium"},
	}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("rows = %+v, want %+v", rows, want)
	}
	if got := script.keyNames(); got != "down,down,down,down,down" {
		t.Fatalf("keys = %q, want five downs", got)
	}
}

func TestDriveModelPicker(t *testing.T) {
	screens := agyProbeScreens(t)
	carbonLow := agyPickerWithCursor(agyPickerLines(t, "model-picker-sonnet-low.txt"), "Gemini 4 Carbon")
	script := &pickerScript{
		screens: [][]string{screens[0], screens[1], carbonLow},
		down:    map[int]int{0: 1},
		left:    map[int]int{1: 2},
	}
	if !driveModelPicker(script.read, script.press, agyChatModels(), "Gemini 4 Carbon", "low") {
		t.Fatal("drive failed")
	}
	if got := script.keyNames(); got != "down,left,enter" {
		t.Fatalf("keys = %q, want down,left,enter", got)
	}
}

// agyChatModels is the full model list every picker fixture shows, in absolute
// order.
func agyChatModels() []chatModel {
	return []chatModel{
		{Label: "Gemini 4 Neon", Current: true, Efforts: []string{"low", "medium", "high", "xhigh"}, Effort: "xhigh"},
		{Label: "Gemini 4 Carbon", Efforts: []string{"low", "medium", "high"}, Effort: "medium"},
		{Label: "Gemini 4 Hydrogen", Efforts: []string{"low", "medium", "high", "xhigh"}, Effort: "medium"},
		{Label: "Orchestrator"},
		{Label: "Claude Opus 5.5", Efforts: []string{"low", "medium", "high"}, Effort: "medium"},
		{Label: "Claude Sonnet 5.5", Efforts: []string{"low", "medium", "high"}, Effort: "medium"},
	}
}

// agyShortProbeScreens is the scrolled picker window for each cursor position in
// a short pane, from Neon at the top to Claude Sonnet 5.5 at the bottom.
func agyShortProbeScreens(t *testing.T) [][]string {
	t.Helper()
	screens := make([][]string, 6)
	for i := range screens {
		screens[i] = agyPickerLines(t, fmt.Sprintf("model-picker-short-%d.txt", i))
	}
	return screens
}

// agyShortPickerScript scripts the scrolled picker: Down moves to the next
// cursor fixture and Up to the previous one.
func agyShortPickerScript(t *testing.T) *pickerScript {
	t.Helper()
	return &pickerScript{
		screens: agyShortProbeScreens(t),
		down:    map[int]int{0: 1, 1: 2, 2: 3, 3: 4, 4: 5},
		up:      map[int]int{1: 0, 2: 1, 3: 2, 4: 3, 5: 4},
	}
}

func TestProbeModelPickerShort(t *testing.T) {
	script := agyShortPickerScript(t)
	rows, ok := probeModelPicker(script.read, script.press)
	if !ok {
		t.Fatal("probe failed")
	}
	want := agyChatModels()
	got := make([]chatModel, len(rows))
	for i, row := range rows {
		got[i] = chatModel(row)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("rows = %+v, want %+v", got, want)
	}
	if gotKeys := script.keyNames(); gotKeys != "down,down,down,down,down" {
		t.Fatalf("keys = %q, want five downs", gotKeys)
	}
}

func TestDriveModelPickerShort(t *testing.T) {
	script := agyShortPickerScript(t)
	if !driveModelPicker(script.read, script.press, agyChatModels(), "Claude Sonnet 5.5", "") {
		t.Fatal("drive failed")
	}
	if got := script.keyNames(); got != "down,down,down,down,down,enter" {
		t.Fatalf("keys = %q, want five downs then enter", got)
	}
}

var (
	agyKeyUp    = agyKeyBytes("up")
	agyKeyDown  = agyKeyBytes("down")
	agyKeyLeft  = agyKeyBytes("left")
	agyKeyRight = agyKeyBytes("right")
	agyKeyEnter = agyKeyBytes("enter")
	agyKeyEsc   = agyKeyBytes("esc")
)

// agyKeyBytes is KeyBytes for the test's package-level key vars.
func agyKeyBytes(name string) []byte {
	b, err := claudechat.KeyBytes(name)
	if err != nil {
		panic(err)
	}
	return b
}

// agyPickerScript feeds picker fixtures to a fake pane in response to the keys
// the model routes write.
type agyPickerScript struct {
	t       *testing.T
	fake    *fakeWorkbench
	id      string
	screens [][]string
	// low maps a cursor position to the screen to show after Left moves the
	// slider to the low level.
	low map[int]int
	// selected is the screen the pane shows after Enter selects a row.
	selected  []string
	open      bool
	cursor    int
	effortLow bool
	keys      []string
	mu        sync.Mutex
}

func newAgyPickerScript(t *testing.T, fake *fakeWorkbench, id string, screens [][]string) *agyPickerScript {
	return &agyPickerScript{t: t, fake: fake, id: id, screens: screens}
}

func (p *agyPickerScript) hook(b []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case bytes.Equal(b, agyKeyEnter):
		if !p.open {
			p.open = true
			p.pushLocked()
			return
		}
		p.keys = append(p.keys, "enter")
		if p.selected != nil {
			p.fake.pushView(p.id, []byte(strings.Join(p.selected, "\r\n")))
		}
	case bytes.Equal(b, agyKeyUp):
		p.keys = append(p.keys, "up")
		if p.open && p.cursor > 0 {
			p.cursor--
			p.pushLocked()
		}
	case bytes.Equal(b, agyKeyDown):
		p.keys = append(p.keys, "down")
		if p.open && p.cursor < len(p.screens)-1 {
			p.cursor++
			p.pushLocked()
		}
	case bytes.Equal(b, agyKeyLeft):
		p.keys = append(p.keys, "left")
		if p.open {
			p.effortLow = true
			p.pushLocked()
		}
	case bytes.Equal(b, agyKeyRight):
		p.keys = append(p.keys, "right")
		if p.open {
			p.effortLow = false
			p.pushLocked()
		}
	case bytes.Equal(b, agyKeyEsc):
		p.open = false
		p.pushNameLocked("model-picker-closed.txt")
	}
}

func (p *agyPickerScript) pushLocked() {
	if p.effortLow {
		if index, ok := p.low[p.cursor]; ok {
			p.fake.pushView(p.id, []byte(strings.Join(p.screens[index], "\r\n")))
			return
		}
	}
	if p.cursor < 0 || p.cursor >= len(p.screens) {
		return
	}
	p.fake.pushView(p.id, []byte(strings.Join(p.screens[p.cursor], "\r\n")))
}

func (p *agyPickerScript) pushNameLocked(name string) {
	body := strings.ReplaceAll(string(agyScreenFixture(p.t, name)), "\n", "\r\n")
	p.fake.pushView(p.id, []byte(body))
}

func (p *agyPickerScript) pressed() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.keys...)
}

// newAgyChatTestServer returns a server whose one session is an idle agy pane
// with a fake backend, plus that backend.
func newAgyChatTestServer(t *testing.T) (*Server, *http.Cookie, string, *fakeWorkbench) {
	t.Helper()
	stubChatHome(t, t.TempDir())
	stubLocateAgy(t, claudechat.Conversation{}, false)
	s, cookie, csrf := newWorkbenchServer(t)
	stopHubsAfter(t, s)
	fake := newFakeWorkbench()
	fake.sessions = []workbench.Session{{
		ID: "abc", Agent: "agy", AgentState: "idle", Cols: 100, Rows: 40, Cwd: "/work",
	}}
	s.SetWorkbench(fake)
	return s, cookie, csrf, fake
}

func TestWorkbenchChatAgyModels(t *testing.T) {
	shortenChatTimers(t)
	shortenAgyPickerTimers(t)
	s, cookie, csrf, fake := newAgyChatTestServer(t)

	script := newAgyPickerScript(t, fake, "abc", agyProbeScreens(t))
	fake.controlHook = script.hook

	rr := workbenchRequest(s, http.MethodGet, "/v1/workbench/sessions/abc/chat/models", "", cookie, csrf)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", rr.Code, rr.Body.String())
	}
	var body chatModelsBody
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Models) != 6 {
		t.Fatalf("models = %+v, want 6", body.Models)
	}
	if body.Models[0].Label != "Gemini 4 Neon" || !body.Models[0].Current {
		t.Fatalf("first model = %+v", body.Models[0])
	}
	if !reflect.DeepEqual(body.Models[0].Efforts, []string{"low", "medium", "high", "xhigh"}) || body.Models[0].Effort != "xhigh" {
		t.Fatalf("neon = %+v", body.Models[0])
	}
	if !reflect.DeepEqual(body.Models[1].Efforts, []string{"low", "medium", "high"}) {
		t.Fatalf("carbon = %+v", body.Models[1])
	}
	if body.Models[3].Label != "Orchestrator" || body.Models[3].Efforts != nil || body.Models[3].Effort != "" {
		t.Fatalf("orchestrator = %+v", body.Models[3])
	}
	if got := strings.Join(script.pressed(), ","); got != "down,down,down,down,down" {
		t.Fatalf("keys = %q, want five downs", got)
	}
}

// TestWorkbenchChatAgyModelSelect drives a cached model selection end to end
// and checks the key sequence the pane receives.
func TestWorkbenchChatAgyModelSelect(t *testing.T) {
	shortenChatTimers(t)
	shortenAgyPickerTimers(t)
	s, cookie, csrf, fake := newAgyChatTestServer(t)

	screens := agyProbeScreens(t)
	carbonLow := agyPickerWithCursor(agyPickerLines(t, "model-picker-sonnet-low.txt"), "Gemini 4 Carbon")
	script := newAgyPickerScript(t, fake, "abc", [][]string{screens[0], screens[1], carbonLow})
	script.low = map[int]int{1: 2}
	settled := agyPickerLines(t, "model-picker-closed.txt")
	for i, line := range settled {
		if strings.Contains(line, "auto · Gemini 4 Neon · xhigh") {
			settled[i] = strings.Replace(line, "auto · Gemini 4 Neon · xhigh", "auto · Gemini 4 Carbon · low", 1)
		}
	}
	script.selected = settled
	fake.controlHook = script.hook

	hub := s.getChatHub("abc")
	hub.storeModels([]chatModel{
		{Label: "Gemini 4 Neon", Current: true, Efforts: []string{"low", "medium", "high", "xhigh"}, Effort: "xhigh"},
		{Label: "Gemini 4 Carbon", Efforts: []string{"low", "medium", "high"}, Effort: "medium"},
		{Label: "Gemini 4 Hydrogen", Efforts: []string{"low", "medium", "high", "xhigh"}, Effort: "medium"},
		{Label: "Orchestrator"},
		{Label: "Claude Opus 5.5", Efforts: []string{"low", "medium", "high"}, Effort: "medium"},
		{Label: "Claude Sonnet 5.5", Efforts: []string{"low", "medium", "high"}, Effort: "medium"},
	}, "Gemini 4 Neon")

	rr := workbenchRequest(s, http.MethodPost, "/v1/workbench/sessions/abc/chat/model",
		`{"model":"Gemini 4 Carbon","effort":"low"}`, cookie, csrf)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("status = %d, body = %q", rr.Code, rr.Body.String())
	}
	if got := strings.Join(script.pressed(), ","); got != "down,left,enter" {
		t.Fatalf("keys = %q, want down,left,enter", got)
	}
}

func TestWorkbenchChatAgyModelUnknown(t *testing.T) {
	shortenChatTimers(t)
	shortenAgyPickerTimers(t)
	s, cookie, csrf, fake := newAgyChatTestServer(t)

	script := newAgyPickerScript(t, fake, "abc", agyProbeScreens(t))
	fake.controlHook = script.hook

	rr := workbenchRequest(s, http.MethodPost, "/v1/workbench/sessions/abc/chat/model", `{"model":"Gemini 9"}`, cookie, csrf)
	assertAuthError(t, rr, http.StatusBadRequest, "invalid_request")
	ctrl := fake.streamFor("abc", "control")
	if ctrl == nil || !bytes.Contains(ctrl.input(), agyKeyEsc) {
		t.Fatal("the picker was not closed with Esc")
	}
}

func TestWorkbenchChatAgyModelBadEffort(t *testing.T) {
	shortenChatTimers(t)
	shortenAgyPickerTimers(t)
	s, cookie, csrf, fake := newAgyChatTestServer(t)

	script := newAgyPickerScript(t, fake, "abc", agyProbeScreens(t))
	fake.controlHook = script.hook

	rr := workbenchRequest(s, http.MethodPost, "/v1/workbench/sessions/abc/chat/model",
		`{"model":"Gemini 4 Carbon","effort":"max"}`, cookie, csrf)
	assertAuthError(t, rr, http.StatusBadRequest, "invalid_request")
}

func TestWorkbenchChatAgyModelBusy(t *testing.T) {
	stubChatHome(t, t.TempDir())
	stubLocateAgy(t, claudechat.Conversation{}, false)
	s, cookie, csrf := newWorkbenchServer(t)
	stopHubsAfter(t, s)
	fake := newFakeWorkbench()
	fake.sessions = []workbench.Session{{ID: "abc", Agent: "agy", AgentState: "working"}}
	s.SetWorkbench(fake)

	rr := workbenchRequest(s, http.MethodGet, "/v1/workbench/sessions/abc/chat/models", "", cookie, csrf)
	assertAuthError(t, rr, http.StatusConflict, "busy")

	rr = workbenchRequest(s, http.MethodPost, "/v1/workbench/sessions/abc/chat/model",
		`{"model":"Gemini 4 Neon"}`, cookie, csrf)
	assertAuthError(t, rr, http.StatusConflict, "busy")
	if !strings.Contains(rr.Body.String(), "Antigravity is working") {
		t.Fatalf("body = %q", rr.Body.String())
	}
}

func TestWorkbenchChatAgyModelsPickerClosed(t *testing.T) {
	shortenChatTimers(t)
	shortenAgyPickerTimers(t)
	s, cookie, csrf, fake := newAgyChatTestServer(t)

	// The pane never shows the picker, so the probe times out.
	rr := workbenchRequest(s, http.MethodGet, "/v1/workbench/sessions/abc/chat/models", "", cookie, csrf)
	assertAuthError(t, rr, http.StatusConflict, "model_unavailable")
	ctrl := fake.streamFor("abc", "control")
	if ctrl == nil || !bytes.Contains(ctrl.input(), agyKeyEsc) {
		t.Fatal("the failed picker was not closed with Esc")
	}
}

func TestWorkbenchChatAgyModelsClaudeNotFound(t *testing.T) {
	s, cookie, csrf := newWorkbenchServer(t)
	stopHubsAfter(t, s)
	fake := newFakeWorkbench()
	fake.sessions = []workbench.Session{{ID: "abc", Agent: "claude"}}
	s.SetWorkbench(fake)

	rr := workbenchRequest(s, http.MethodGet, "/v1/workbench/sessions/abc/chat/models", "", cookie, csrf)
	assertAuthError(t, rr, http.StatusNotFound, "not_found")
}

func TestWorkbenchChatAgyCommands(t *testing.T) {
	s, cookie, csrf := newWorkbenchServer(t)
	stopHubsAfter(t, s)
	fake := newFakeWorkbench()
	fake.sessions = []workbench.Session{{ID: "abc", Agent: "agy"}}
	s.SetWorkbench(fake)

	rr := workbenchRequest(s, http.MethodGet, "/v1/workbench/sessions/abc/chat/commands", "", cookie, csrf)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", rr.Code, rr.Body.String())
	}
	var body struct {
		Commands []claudechat.Command `json:"commands"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Commands == nil || len(body.Commands) != 0 {
		t.Fatalf("commands = %#v, want an empty list", body.Commands)
	}
	if !strings.Contains(rr.Body.String(), `"commands":[]`) {
		t.Fatalf("body = %q, want commands []", rr.Body.String())
	}
}

func TestWorkbenchChatAgyModeInvalid(t *testing.T) {
	s, cookie, csrf := newWorkbenchServer(t)
	stopHubsAfter(t, s)
	fake := newFakeWorkbench()
	fake.sessions = []workbench.Session{{ID: "abc", Agent: "agy"}}
	s.SetWorkbench(fake)

	rr := workbenchRequest(s, http.MethodPost, "/v1/workbench/sessions/abc/chat/mode", `{"mode":"bogus"}`, cookie, csrf)
	assertAuthError(t, rr, http.StatusBadRequest, "invalid_request")
}

func TestWorkbenchChatAgyAgentNotFound(t *testing.T) {
	s, cookie, csrf := newWorkbenchServer(t)
	stopHubsAfter(t, s)
	fake := newFakeWorkbench()
	fake.sessions = []workbench.Session{{ID: "abc", Agent: "agy"}}
	s.SetWorkbench(fake)

	rr := workbenchRequest(s, http.MethodGet, "/v1/workbench/sessions/abc/chat/agents/abc", "", cookie, csrf)
	assertAuthError(t, rr, http.StatusNotFound, "not_found")
}

// TestWorkbenchChatAgySay checks that chatWritable accepts an agy pane and its
// keys reach the control attachment.
func TestWorkbenchChatAgySay(t *testing.T) {
	shortenChatTimers(t)
	stubChatHome(t, t.TempDir())
	stubLocateAgy(t, claudechat.Conversation{}, false)
	s, cookie, csrf := newWorkbenchServer(t)

	stopHubsAfter(t, s)
	fake := newFakeWorkbench()
	fake.sessions = []workbench.Session{{ID: "abc", Agent: "agy"}}
	s.SetWorkbench(fake)

	rr := workbenchRequest(s, http.MethodPost, "/v1/workbench/sessions/abc/chat/say", `{"text":"hello"}`, cookie, csrf)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("say status = %d, body = %q", rr.Code, rr.Body.String())
	}
	ctrl := fake.streamFor("abc", "control")
	if ctrl == nil {
		t.Fatal("no control stream")
	}
	if got, want := string(ctrl.input()), "\x15\x1b[200~hello\x1b[201~\r"; got != want {
		t.Fatalf("control input = %q, want %q", got, want)
	}
}

// TestWorkbenchChatAgyStream checks the hub reads an agy transcript, reports the
// agy agent and streams its item deltas.
func TestWorkbenchChatAgyStream(t *testing.T) {
	shortenChatTimers(t)
	accountHome := t.TempDir()
	path := writeAgyTranscript(t, accountHome, agyTestID, "pong.jsonl")

	s, addr := newWorkbenchLiveServer(t)
	fake := newFakeWorkbench()
	fake.sessions = []workbench.Session{{
		ID:                "abc",
		Agent:             "agy",
		AgentState:        "idle",
		Cols:              120,
		Rows:              40,
		Cwd:               "/work",
		ConversationAgent: "agy",
		ConversationID:    agyTestID,
		AgentConfigDir:    accountHome,
	}}
	s.SetWorkbench(fake)
	cookie := workbenchSessionCookie(t, s)

	stream := openChatStream(t, addr, "abc", cookie)
	var first ChatUpdate
	if err := json.Unmarshal(stream.next(t), &first); err != nil {
		t.Fatal(err)
	}
	if !first.Reset || !first.Available || first.Agent != "agy" {
		t.Fatalf("first event = %+v", first)
	}
	if first.Meta == nil || first.Meta.Model != "gemini-4-neon-xhigh" {
		t.Fatalf("first meta = %+v", first.Meta)
	}

	appendTranscriptLine(t, path,
		`{"step_index":2,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-10T01:54:40Z","model":"gemini-4-neon-xhigh","input_tokens":10,"output_tokens":2,"content":"more"}`)

	deadline := time.Now().Add(3 * time.Second)
	for {
		var delta ChatUpdate
		if err := json.Unmarshal(stream.next(t), &delta); err != nil {
			t.Fatal(err)
		}
		for _, it := range delta.Items {
			if it.ID == "s2" && it.Text == "more" {
				if delta.Reset || delta.Agent != "agy" {
					t.Fatalf("delta = %+v", delta)
				}
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("no agy item delta")
		}
	}
}

// TestChatLiveAgyParser checks updateLive picks the agy screen parser and keeps
// the screen's version for the transcript meta.
func TestChatLiveAgyParser(t *testing.T) {
	hub := newChatHub(nil, "abc")
	hub.agent = "agy"
	mirror := claudechat.NewMirror(200, 40)
	defer mirror.Close()
	raw := agyScreenFixture(t, "idle-accept-edits.txt")
	if _, err := mirror.Write([]byte(strings.ReplaceAll(string(raw), "\n", "\r\n"))); err != nil {
		t.Fatal(err)
	}
	hub.mirror = mirror

	hub.updateLive(workbench.Session{ID: "abc", AgentState: "idle"})
	live := hub.currentLive()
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
	hub := newChatHub(nil, "abc")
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
	live := hub.currentLive()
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

const agyChildID = "33333333-3333-3333-3333-333333333333"

// TestWorkbenchChatAgyBackgroundSubagent drives the chat routes with the
// anonymized agy excerpt: the snapshot carries the running/failed shell task
// and the spawned sub-agent task, the invoke_subagent row points at the child
// conversation, and the agent route serves the child's own transcript.
func TestWorkbenchChatAgyBackgroundSubagent(t *testing.T) {
	stubChatHome(t, t.TempDir())
	accountHome := t.TempDir()
	writeAgyTranscript(t, accountHome, agyTestID, "background-subagent.jsonl")
	writeAgyTranscript(t, accountHome, agyChildID, "subagent-child.jsonl")

	s, cookie, csrf := newWorkbenchServer(t)
	stopHubsAfter(t, s)
	fake := newFakeWorkbench()
	fake.sessions = []workbench.Session{{
		ID:                "abc",
		Agent:             "agy",
		Cwd:               "/work",
		ConversationAgent: "agy",
		ConversationID:    agyTestID,
		AgentConfigDir:    accountHome,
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
	if !up.Available || !up.Reset || up.Agent != "agy" || up.Meta == nil {
		t.Fatalf("snapshot = %+v", up)
	}
	var shellItem, agentItem *claudechat.Item
	for i := range up.Items {
		it := &up.Items[i]
		if it.Kind != "tool" {
			continue
		}
		switch it.ToolUseID {
		case "s1-t0":
			shellItem = it
		case "s1-t1":
			agentItem = it
		}
	}
	if shellItem == nil || shellItem.Summary == nil || shellItem.Summary.Meta != "background" ||
		shellItem.Result == nil || !strings.Contains(shellItem.Result.Text, "Tool is running as a background task") {
		t.Fatalf("background shell item = %+v", shellItem)
	}
	if agentItem == nil || agentItem.Agent == nil || agentItem.Agent.AgentID != agyChildID ||
		agentItem.Agent.AgentType != "research" || !agentItem.Agent.Background ||
		agentItem.Summary == nil || agentItem.Summary.Target != "researcher" {
		t.Fatalf("subagent item = %+v", agentItem)
	}
	if len(up.Meta.Tasks) != 2 {
		t.Fatalf("tasks = %+v, want 2", up.Meta.Tasks)
	}
	var shellTask, agentTask *claudechat.Task
	for i := range up.Meta.Tasks {
		task := &up.Meta.Tasks[i]
		switch task.ID {
		case "task-bg-1":
			shellTask = task
		case agyChildID:
			agentTask = task
		}
	}
	if shellTask == nil || shellTask.Kind != "shell" || shellTask.Status != "failed" ||
		shellTask.Title != "run the tests" || shellTask.Summary != "5s · exit code 1" {
		t.Fatalf("shell task = %+v", shellTask)
	}
	if agentTask == nil || agentTask.Kind != "agent" || agentTask.Status != "completed" ||
		agentTask.Title != "researcher" || agentTask.AgentType != "research" ||
		agentTask.Summary != "Docs match the API. Two endpoints documented." {
		t.Fatalf("agent task = %+v", agentTask)
	}

	rr = workbenchRequest(s, http.MethodGet, "/v1/workbench/sessions/abc/chat/agents/"+agyChildID, "", cookie, csrf)
	if rr.Code != http.StatusOK {
		t.Fatalf("agent status = %d, body = %q", rr.Code, rr.Body.String())
	}
	var body chatAgentBody
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.AgentID != agyChildID || body.AgentType != "research" || body.Description != "researcher" ||
		body.Model != "gemini-4-neon-xhigh" || !body.Finished || body.Steps != 1 {
		t.Fatalf("agent body = %+v", body)
	}
	report := ""
	for _, it := range body.Items {
		if it.Kind == "tool" && it.Name == "Read" && it.Status == "done" {
			if it.Summary == nil || it.Summary.Target != "docs/api.md" {
				t.Errorf("child step = %+v", it)
			}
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
