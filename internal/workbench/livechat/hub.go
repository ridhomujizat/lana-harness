package livechat

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/pathguard"
	"github.com/ridhomujizat/lana-harness/internal/workbench"
	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
	"github.com/ridhomujizat/lana-harness/internal/workbench/codexchat"
	"github.com/ridhomujizat/lana-harness/internal/workbench/dshchat"
)

// Attach modes of REQ-WB-041.
const (
	modeView    = "view"
	modeControl = "control"
)

// Core is the Workbench port the chat hub uses.
type Core interface {
	Get(ctx context.Context, id string) (workbench.Session, error)
	Attach(ctx context.Context, id, mode string) (io.ReadWriteCloser, error)
}

// Hubs holds the per-session chat hubs of spec 71. A hub is built lazily by
// the first chat stream or chat write.
type Hubs struct {
	mu       sync.Mutex
	hubs     map[string]*Hub
	core     func() Core
	stopping func() <-chan struct{}
}

// NewHubs builds the hub registry over a Workbench core getter and the daemon's
// stopping channel. The getter is called on every read so SetWorkbench may run
// after New, and nil means the core is unavailable.
func NewHubs(core func() Core, stopping func() <-chan struct{}) *Hubs {
	return &Hubs{hubs: map[string]*Hub{}, core: core, stopping: stopping}
}

func (m *Hubs) coreNow() Core {
	if m == nil || m.core == nil {
		return nil
	}
	return m.core()
}

func (m *Hubs) stopChan() <-chan struct{} {
	if m == nil || m.stopping == nil {
		return nil
	}
	return m.stopping()
}

// Get returns the session's hub, building and starting it on first use.
// Building a hub resolves the conversation and polls the transcript once so a
// subscriber's first event already carries the items (REQ-WC-041).
func (m *Hubs) Get(id string) *Hub {
	m.mu.Lock()
	if hub, ok := m.hubs[id]; ok {
		m.mu.Unlock()
		return hub
	}
	if m.hubs == nil {
		m.hubs = map[string]*Hub{}
	}
	hub := newHub(m, id)
	m.hubs[id] = hub
	m.mu.Unlock()

	hub.refresh(context.Background())
	go hub.run()
	return hub
}

// Lookup returns the running hub of a session, or nil.
func (m *Hubs) Lookup(id string) *Hub {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hubs[id]
}

// Remove drops a hub if it is still the one in the map.
func (m *Hubs) Remove(id string, hub *Hub) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.hubs[id] == hub {
		delete(m.hubs, id)
	}
}

// List returns every hub in the registry, for shutdown and test teardown.
func (m *Hubs) List() []*Hub {
	m.mu.Lock()
	defer m.mu.Unlock()
	hubs := make([]*Hub, 0, len(m.hubs))
	for _, hub := range m.hubs {
		hubs = append(hubs, hub)
	}
	return hubs
}

// StopAll stops every hub, for server shutdown and test teardown, and waits for
// each poll loop to end so no goroutine outlives the server.
func (m *Hubs) StopAll() {
	hubs := m.List()
	for _, hub := range hubs {
		hub.Stop()
	}
	for _, hub := range hubs {
		select {
		case <-hub.loopDone:
		case <-time.After(time.Second):
		}
	}
}

// Transcript returns the transcript a hub already holds for the session, or
// reads one fresh, so an image can be served (REQ-WC-036).
func (m *Hubs) Transcript(id string, sess workbench.Session, home string) Transcript {
	if hub := m.Lookup(id); hub != nil {
		hub.mu.Lock()
		tr := hub.transcript
		hub.mu.Unlock()
		if tr != nil {
			return tr
		}
	}
	conv, ok := Locate(sess.Agent, sess, home)
	if !ok || conv.Path == "" {
		return nil
	}
	tr := OpenTranscript(sess.Agent, conv.Path, conv.Cwd)
	if _, _, err := tr.Poll(); err != nil {
		return nil
	}
	return tr
}

// Hub keeps the transcript reader, the screen mirror and the subscribers of
// one Workbench session (REQ-WC-020, REQ-WC-041).
type Hub struct {
	hubs *Hubs
	id   string

	// lastEffort is the last effort read from the screen (stickyEffort).
	lastEffort string

	ctx      context.Context
	cancel   context.CancelFunc
	done     chan struct{}
	loopDone chan struct{}
	once     sync.Once

	mu      sync.Mutex
	subs    map[chan []byte]struct{}
	emptyAt time.Time

	available  bool
	reason     string
	agent      string
	conv       *Conversation
	transcript Transcript
	convPath   string
	// convCwd is the folder the conversation runs in; a dialog shows edit paths
	// relative to it.
	convCwd string
	lastKey string

	// resumeAgent and resumeConv are the conversation of a restored pane the
	// hub served before its agent ran, and resumeSeen is when that agent
	// appeared (ResumeHold). Only refresh uses them.
	resumeAgent string
	resumeConv  claudechat.Conversation
	resumeSeen  time.Time

	mirror           *claudechat.Mirror
	viewStream       io.ReadWriteCloser
	viewCols         int
	viewRows         int
	viewRefs         int
	viewBackoffUntil time.Time

	// pendingStream and pendingMirror are a view attachment opened for a size
	// change that is not serving yet: the current pair keeps h.mirror until the
	// pending mirror has seen the core's replay end (or ViewSwapWait passes).
	pendingStream io.ReadWriteCloser
	pendingMirror *claudechat.Mirror

	live           *Live
	liveAt         time.Time
	screenCommand  string
	screenToolName string
	screenPath     string
	screenBarePath string
	screenWorking  string
	screenCutOff   bool
	screenDraft    string
	liveJSON       string
	liveSentJSON   string
	liveSentAt     time.Time
	screenEffort   string
	screenVersion  string
	// pendingQuestion is true while a Codex question waits for its answer
	// picker to open: the card shows but the main prompt still takes input
	// (spec 88 REQ-WCX-005).
	pendingQuestion bool
	// permMode remembers the last non-plan permission preset applied to or
	// observed on a Codex pane (Ask for approval / Approve for me / Read Only /
	// Full Access) so toggling Plan mode off restores the active preset label.
	permMode string
	models   *modelsCache

	writeMu      sync.Mutex
	pickerMu     sync.Mutex
	control      io.ReadWriteCloser
	controlTimer *time.Timer
	controlGen   int
}

// modelsCache is a probe's answer, kept on the hub for ModelsTTL.
type modelsCache struct {
	models []Model
	footer string
	at     time.Time
}

func (h *Hub) core() Core {
	if h.hubs == nil {
		return nil
	}
	return h.hubs.coreNow()
}

func (h *Hub) stopping() <-chan struct{} {
	if h.hubs == nil {
		return nil
	}
	return h.hubs.stopChan()
}

// newHub builds an idle hub; refresh and run are started by Hubs.Get.
func newHub(m *Hubs, id string) *Hub {
	ctx, cancel := context.WithCancel(context.Background())
	return &Hub{
		hubs:     m,
		id:       id,
		ctx:      ctx,
		cancel:   cancel,
		done:     make(chan struct{}),
		loopDone: make(chan struct{}),
		subs:     map[chan []byte]struct{}{},
		emptyAt:  time.Now(),
	}
}

// run is the hub's poll loop (REQ-WC-041).
func (h *Hub) run() {
	defer close(h.loopDone)
	ticker := time.NewTicker(PollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-h.ctx.Done():
			return
		case <-h.stopping():
			h.Stop()
			return
		case <-ticker.C:
			if h.idleExpired() {
				h.Stop()
				return
			}
			h.refresh(h.ctx)
			if h.isStopped() {
				return
			}
		}
	}
}

// locate finds the conversation the hub serves and the agent it belongs to.
// resuming is true while the agent of a restored pane has not started yet. Once
// it has, the resumed conversation is held until the agent's own can be located
// (ResumeHold): the core forgets the id for a moment then, and Claude Code
// has not written its session file.
func (h *Hub) locate(sess workbench.Session, home string) (agent string, conv claudechat.Conversation, resuming, ok bool) {
	if agent, conv, ok = resumingChat(sess, home); ok {
		h.resumeAgent, h.resumeConv, h.resumeSeen = agent, conv, time.Time{}
		return agent, conv, true, true
	}
	held := h.resumeAgent != "" && h.resumeAgent == sess.Agent
	if held {
		if h.resumeSeen.IsZero() {
			h.resumeSeen = time.Now()
		}
		held = time.Since(h.resumeSeen) < ResumeHold
	}
	if !held {
		h.resumeAgent = ""
	}
	if !Supported(sess.Agent) {
		return sess.Agent, claudechat.Conversation{}, false, false
	}
	// Without an id agy is located by folder, which can name another
	// conversation; the held one is right until the core knows the id.
	if held && sess.Agent != "claude" && sess.ConversationID == "" {
		return sess.Agent, h.resumeConv, false, true
	}
	conv, ok = Locate(sess.Agent, sess, home)
	if ok && conv.Path != "" {
		h.resumeAgent = ""
		return sess.Agent, conv, false, true
	}
	if held {
		return sess.Agent, h.resumeConv, false, true
	}
	return sess.Agent, claudechat.Conversation{}, false, false
}

// refresh reads the session, the conversation's transcript and the screen, and
// emits a full snapshot or the deltas the change made.
func (h *Hub) refresh(ctx context.Context) {
	backend := h.core()
	if backend == nil {
		return
	}
	sess, err := backend.Get(ctx, h.id)

	var (
		available bool
		reason    string
		agent     string
		conv      *Conversation
		convPath  string
		convCwd   string
		tr        Transcript
	)
	var items []claudechat.Item
	metaChanged := false
	resuming := false
	var (
		located claudechat.Conversation
		found   bool
	)
	home := HomeDir()
	if err == nil {
		agent, located, resuming, found = h.locate(sess, home)
	}

	switch {
	case err != nil:
		// The session is gone: tell the chat and stop (REQ-WC-003).
		available, reason, agent = false, "no_agent", ""
	case !found:
		reason = "waiting"
		if agent == "" {
			reason = "no_agent"
		} else if !Supported(agent) {
			reason = "unsupported_agent"
		}
	default:
		available = true
		conv = conversationUpdate(located, home)
		// The comparison below uses the absolute path; conv.Path is the
		// display form with "~".
		convPath = located.Path
		convCwd = located.Cwd
		h.mu.Lock()
		same := h.transcript != nil && h.convPath == located.Path && h.agent == agent
		h.mu.Unlock()
		if same {
			h.mu.Lock()
			tr = h.transcript
			h.mu.Unlock()
			changed, meta, perr := tr.Poll()
			if perr == nil {
				items, metaChanged = changed, meta
			}
		} else {
			tr = OpenTranscript(agent, located.Path, located.Cwd)
			_, _, _ = tr.Poll()
		}
	}

	h.mu.Lock()
	key := "unavailable:" + reason
	if available {
		key = "available:" + conv.Path
	}
	stateChanged := key != h.lastKey
	h.lastKey = key
	h.available, h.reason, h.agent = available, reason, agent
	if available {
		h.conv = conv
		h.transcript = tr
		h.convPath = convPath
		h.convCwd = convCwd
	}
	h.mu.Unlock()

	if err == nil {
		// The view attachment also starts a pending resume (spec 89).
		h.ensureView(ctx, sess)
		if resuming {
			h.clearLive()
		} else {
			h.updateLive(sess)
		}
	}

	if err != nil {
		h.emitSnapshot()
		h.Stop()
		return
	}
	h.emitUpdate(stateChanged, items, metaChanged)
}

// emitUpdate sends the full snapshot when the connection changed, else the item
// and meta upserts and a live delta (REQ-WC-041).
func (h *Hub) emitUpdate(stateChanged bool, items []claudechat.Item, metaChanged bool) {
	if stateChanged {
		h.emitSnapshot()
		return
	}
	if len(items) > 0 || metaChanged {
		h.mu.Lock()
		delta := chatDelta{Available: true, Agent: h.agent, Items: items}
		if metaChanged {
			delta.Meta = h.metaLocked()
		}
		h.mu.Unlock()
		if b, err := json.Marshal(delta); err == nil {
			h.emit(b)
		}
	}
	if b, ok := h.liveDelta(time.Now()); ok {
		h.emit(b)
	}
}

// emitSnapshot builds and sends a full snapshot with reset true.
func (h *Hub) emitSnapshot() {
	h.mu.Lock()
	up := h.snapshotLocked()
	h.liveSentJSON = h.liveJSON
	h.liveSentAt = time.Now()
	h.mu.Unlock()
	if b, err := json.Marshal(up); err == nil {
		h.emit(b)
	}
}

// snapshotLocked is the current full snapshot. The caller holds h.mu.
func (h *Hub) snapshotLocked() ChatUpdate {
	up := ChatUpdate{
		Available:    h.available,
		Reason:       h.reason,
		Agent:        h.agent,
		Conversation: h.conv,
		Reset:        true,
		Live:         h.live,
	}
	if h.available && h.transcript != nil {
		items, truncated := h.transcript.Snapshot(snapshotItems)
		up.Items = items
		up.TruncatedBefore = truncated
		up.Meta = h.metaLocked()
	}
	return up
}

// metaLocked is the transcript meta with the screen's effort and version filled
// in when the transcript has none (REQ-WC-013). The caller holds h.mu.
func (h *Hub) metaLocked() *claudechat.Meta {
	if h.transcript == nil {
		return nil
	}
	meta := h.transcript.Meta()
	if meta.Effort == "" && h.screenEffort != "" {
		meta.Effort = h.screenEffort
	}
	if meta.Version == "" && h.screenVersion != "" {
		meta.Version = h.screenVersion
	}
	return &meta
}

// Meta returns the transcript meta with the screen's effort and version filled
// in when the transcript has none (REQ-WC-013).
func (h *Hub) Meta() *claudechat.Meta {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.metaLocked()
}

// liveDelta returns a live delta when the live state changed and the rate limit
// allows it (REQ-WC-041).
func (h *Hub) liveDelta(now time.Time) ([]byte, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.live == nil || h.liveJSON == h.liveSentJSON {
		return nil, false
	}
	if !h.liveSentAt.IsZero() && now.Sub(h.liveSentAt) < LiveInterval {
		return nil, false
	}
	h.liveSentJSON = h.liveJSON
	h.liveSentAt = now
	delta := chatDelta{Available: h.available, Reason: h.reason, Agent: h.agent, Live: h.live}
	b, err := json.Marshal(delta)
	if err != nil {
		return nil, false
	}
	return b, true
}

// clearLive drops the screen state: the screen of a pane whose agent has not
// started yet is only a shell.
func (h *Hub) clearLive() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.live, h.liveJSON, h.liveSentJSON = nil, "", ""
	h.liveAt = time.Time{}
}

// stickyEffort keeps the last effort read from the screen: Claude Code shows
// its effort line only for a while after a change, and the transcript has the
// new value only after the next reply. The caller holds h.mu or owns h.
func (h *Hub) stickyEffort(seen string) string {
	if seen != "" {
		h.lastEffort = seen
	}
	return h.lastEffort
}

// updateLive recomputes the screen state of the hub (REQ-WC-021/022) through
// the agent's adapter. A dialog is reported while the state is blocked or when
// the adapter's parsed dialog is one the chat shows.
func (h *Hub) updateLive(sess workbench.Session) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var lines []string
	var marked [][]bool
	if h.mirror != nil {
		lines, marked = h.mirror.Snapshot()
	}
	ctx := ScreenContext{
		Marked:         marked,
		PermissionMode: h.permMode,
	}
	if h.transcript != nil {
		ctx.TranscriptMode = h.transcript.Meta().Mode
	}
	screen := adapterFor(h.agent).Screen(ctx, lines)
	if cmd, wd, cut, ok := resolveScreenCommand(h.transcript, screen); ok {
		screen.Command = cmd
		screen.WorkingDir = wd
		screen.CutOff = cut
	}
	if path, cut, ok := resolveScreenToolPath(h.transcript, h.sessionFolder(sess), screen.ToolName, screen.Path, screen.BarePath, screen.CutOff); ok {
		screen.Path = path
		screen.CutOff = cut
	}
	state := sess.AgentState
	if state == "" {
		state = "idle"
	}
	if screen.State != "" {
		state = screen.State
	}
	var dialog *claudechat.Dialog
	if screen.Dialog != nil && (state == "blocked" || screen.ShowDialog) {
		dialog = screen.Dialog
	}
	live := &Live{
		State:      state,
		Status:     screen.Status,
		Mode:       screen.Mode,
		Model:      screen.Model,
		Effort:     h.stickyEffort(screen.Effort),
		InputEmpty: screen.InputEmpty,
		Dialog:     dialog,
	}
	h.live = live
	h.liveAt = time.Now()
	h.screenCommand = screen.Command
	h.screenToolName = screen.ToolName
	h.screenPath = screen.Path
	h.screenBarePath = screen.BarePath
	h.screenWorking = screen.WorkingDir
	h.screenCutOff = screen.CutOff
	h.screenDraft = screen.Draft
	if b, err := json.Marshal(live); err == nil {
		h.liveJSON = string(b)
	}
	h.pendingQuestion = screen.QuestionPending
	h.screenEffort = screen.Effort
	h.screenVersion = screen.Version
	h.permMode = screen.PermissionMode
}

// ensureView keeps the hub's view attachment and screen mirror in step with the
// pane size while it has a viewer (REQ-WC-020). A size change does not resize
// the running mirror: Claude Code redraws at the new width as soon as it is
// signalled, and those bytes would land in a mirror still sized the old way and
// garble the screen. Instead attachView opens a new attachment and mirror at
// the new size and swaps them in once the new mirror has replayed.
func (h *Hub) ensureView(ctx context.Context, sess workbench.Session) {
	cols, rows := chatSize(sess)
	h.mu.Lock()
	// A swap already in flight picks up any further size change on the poll
	// after it finishes; a backed-off attach waits.
	if h.viewRefs <= 0 || h.pendingStream != nil || time.Now().Before(h.viewBackoffUntil) {
		h.mu.Unlock()
		return
	}
	if h.viewStream != nil && h.viewCols == cols && h.viewRows == rows {
		h.mu.Unlock()
		return
	}
	h.mu.Unlock()
	h.attachView(ctx, cols, rows)
}

// attachView opens a view attachment at cols×rows and pumps it into a fresh
// mirror. When the hub already serves an attachment the current pair keeps
// serving h.mirror until the new mirror has seen the core's replay-end marker
// (or ViewSwapWait passes); otherwise the new attachment serves at once. A
// failed attach keeps the current attachment and arms the view backoff.
func (h *Hub) attachView(ctx context.Context, cols, rows int) {
	backend := h.core()
	if backend == nil {
		return
	}
	stream, err := backend.Attach(ctx, h.id, modeView)
	if err != nil {
		h.mu.Lock()
		h.viewBackoffUntil = time.Now().Add(viewBackoff)
		h.mu.Unlock()
		return
	}
	mirror := claudechat.NewMirror(cols, rows)

	h.mu.Lock()
	// A concurrent attach may have won the race, or the size may already
	// match: drop this attachment.
	if h.pendingStream != nil || (h.viewStream != nil && h.viewCols == cols && h.viewRows == rows) {
		h.mu.Unlock()
		mirror.Close()
		_ = stream.Close()
		return
	}
	if h.viewStream == nil {
		// First attachment: serve it at once.
		h.viewStream = stream
		h.mirror = mirror
		h.viewCols, h.viewRows = cols, rows
		h.mu.Unlock()
		go h.pumpView(stream, mirror)
		return
	}
	h.pendingStream = stream
	h.pendingMirror = mirror
	h.mu.Unlock()
	go h.pumpView(stream, mirror)
	go h.finishSwap(stream, mirror, cols, rows)
}

// finishSwap makes a pending view attachment the hub's current one once its
// mirror has seen the core's replay-end marker, or ViewSwapWait has passed,
// then closes the attachment and mirror it replaced.
func (h *Hub) finishSwap(stream io.ReadWriteCloser, mirror *claudechat.Mirror, cols, rows int) {
	select {
	case <-mirror.ReplayDone():
	case <-time.After(ViewSwapWait):
	}

	h.mu.Lock()
	if h.pendingStream != stream {
		// Replaced or torn down while we waited; drop this attachment.
		h.mu.Unlock()
		mirror.Close()
		_ = stream.Close()
		return
	}
	oldStream := h.viewStream
	oldMirror := h.mirror
	h.viewStream = stream
	h.mirror = mirror
	h.viewCols, h.viewRows = cols, rows
	h.pendingStream = nil
	h.pendingMirror = nil
	h.mu.Unlock()

	if oldStream != nil {
		_ = oldStream.Close()
	}
	if oldMirror != nil {
		oldMirror.Close()
	}
}

// pumpView feeds the pane's output into the mirror until the attachment ends.
func (h *Hub) pumpView(stream io.ReadWriteCloser, mirror *claudechat.Mirror) {
	buf := make([]byte, 32*1024)
	for {
		n, err := stream.Read(buf)
		if n > 0 {
			_, _ = mirror.Write(buf[:n])
		}
		if err != nil {
			return
		}
	}
}

// AddView and RemoveView track the viewers that need the mirror: the stream
// subscribers and the mode setter (REQ-WC-020).
func (h *Hub) AddView() {
	h.mu.Lock()
	h.viewRefs++
	h.mu.Unlock()
}

func (h *Hub) RemoveView() {
	h.mu.Lock()
	if h.viewRefs > 0 {
		h.viewRefs--
	}
	h.mu.Unlock()
}

// WaitMirror waits for the hub's mirror to come up, or returns nil on timeout.
func (h *Hub) WaitMirror(wait time.Duration) *claudechat.Mirror {
	deadline := time.Now().Add(wait)
	for {
		h.mu.Lock()
		mirror := h.mirror
		h.mu.Unlock()
		if mirror != nil {
			return mirror
		}
		if !time.Now().Before(deadline) {
			return nil
		}
		time.Sleep(ModePoll)
	}
}

// Mirror returns the hub's current screen mirror, or nil.
func (h *Hub) Mirror() *claudechat.Mirror {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.mirror
}

// LockPicker claims the hub's model picker, waiting up to wait for a request
// already driving it to finish.
func (h *Hub) LockPicker(wait time.Duration) bool {
	deadline := time.Now().Add(wait)
	for {
		if h.pickerMu.TryLock() {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(ModePoll)
	}
}

// UnlockPicker releases the hub's model picker.
func (h *Hub) UnlockPicker() {
	h.pickerMu.Unlock()
}

// ScreenModel returns the model the current screen footer names, or "" when
// there is no mirror yet.
func (h *Hub) ScreenModel() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.mirror == nil {
		return ""
	}
	return ScreenModel(h.agent, h.mirror.Lines())
}

// PickerIO returns the screen reader, raw writer and named-key presser that
// drive the model picker of the pane behind mirror.
func (h *Hub) PickerIO(mirror *claudechat.Mirror) (read func() []string, write func([]byte) error, press func(string) error) {
	read = mirror.Lines
	write = h.Write
	press = func(name string) error {
		b, err := claudechat.KeyBytes(name)
		if err != nil {
			return err
		}
		return h.Write(b)
	}
	return read, write, press
}

// CachedModels returns the cached model list while it is fresh and the footer
// still names the model it was probed with. A stale entry, or one whose model
// changed, is dropped.
func (h *Hub) CachedModels(footer string) ([]Model, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.modelsFreshLocked(footer) {
		return nil, false
	}
	return append([]Model(nil), h.models.models...), true
}

// modelsFreshLocked reports whether the cache is usable, dropping it when it
// expired or the screen footer names another model. The caller holds h.mu.
func (h *Hub) modelsFreshLocked(footer string) bool {
	if h.models == nil {
		return false
	}
	if time.Since(h.models.at) >= ModelsTTL || h.models.footer != footer {
		h.models = nil
		return false
	}
	return true
}

// StoreModels caches a probe's answer for ModelsTTL.
func (h *Hub) StoreModels(models []Model, footer string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.models = &modelsCache{
		models: append([]Model(nil), models...),
		footer: footer,
		at:     time.Now(),
	}
}

// DropModels forgets the cached model list after a change.
func (h *Hub) DropModels() {
	h.mu.Lock()
	h.models = nil
	h.mu.Unlock()
}

// HasDialog reports whether the hub's live state holds an open dialog, the same
// state the stream publishes (REQ-WC-031). Reading h.live keeps `say` in step
// with the updateLive gating, which hides a parsed dialog the chat does not
// show. A Codex question that has not opened its answer picker is not modal:
// the main prompt still takes input, so it does not block say (spec 88
// REQ-WCX-005).
func (h *Hub) HasDialog() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.live != nil && h.live.Dialog != nil && !h.pendingQuestion
}

// CurrentLive returns the hub's last live state, or nil.
func (h *Hub) CurrentLive() *Live {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.live
}

// ScreenCommand is the shell command named by the open approval dialog.
func (h *Hub) ScreenCommand() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.screenCommand
}

// TranscriptMarker returns a stable marker of the newest transcript item, or
// "" when the hub has no transcript yet. A new owner or agent message changes
// it; a screen repaint does not.
func (h *Hub) TranscriptMarker() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.transcript == nil {
		return ""
	}
	items, _ := h.transcript.Snapshot(1)
	if len(items) == 0 {
		return ""
	}
	last := items[len(items)-1]
	return last.ID + "|" + last.Kind + "|" + last.At
}

// ScreenAsk returns the structured ask the screen parser read: a shell
// command, a file tool name and target path, a working directory and whether
// the text was cut off.
func (h *Hub) ScreenAsk() (command, toolName, path, workingDir string, cutOff bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.screenCommand, h.screenToolName, h.screenPath, h.screenWorking, h.screenCutOff
}

// FreshScreen is one screen reading that was recomputed by updateLive at or
// after a requested time. Live is nil when the hub has no fresh reading yet.
type FreshScreen struct {
	Live       *Live
	Command    string
	ToolName   string
	Path       string
	WorkingDir string
	CutOff     bool
	Draft      string // text still in the input box
	At         time.Time
}

// WaitScreenSince waits until updateLive has published a reading at or after
// since. It reports false on timeout, so a late or failed read is never taken
// for a screen without a dialog.
func (h *Hub) WaitScreenSince(since time.Time, wait time.Duration) (FreshScreen, bool) {
	deadline := time.Now().Add(wait)
	for {
		h.mu.Lock()
		if h.live != nil && !h.liveAt.IsZero() && !h.liveAt.Before(since) {
			st := FreshScreen{
				Live: h.live, Command: h.screenCommand, ToolName: h.screenToolName,
				Path: h.screenPath, WorkingDir: h.screenWorking, CutOff: h.screenCutOff,
				Draft: h.screenDraft, At: h.liveAt,
			}
			h.mu.Unlock()
			return st, true
		}
		h.mu.Unlock()
		if !time.Now().Before(deadline) {
			return FreshScreen{}, false
		}
		time.Sleep(ModePoll)
	}
}

// resolveScreenCommand prefers the pending shell command from the tool's own
// transcript or structured journal when one exists, and marks any difference
// between the transcript and the screen as cut off.
func resolveScreenCommand(tr Transcript, screen Screen) (command, workingDir string, cutOff, ok bool) {
	if tr == nil || screen.Dialog == nil || screen.ToolName != "" {
		return "", "", false, false
	}
	if screen.Dialog.Kind != "permission" {
		return "", "", false, false
	}
	if screen.Command == "" && isScreenTrustDialog(screen.Dialog) {
		return "", "", false, false
	}
	cmds, wds := pendingTranscriptShellCommands(tr)
	if len(cmds) == 0 {
		return screen.Command, screen.WorkingDir, screen.CutOff, true
	}
	if len(cmds) > 1 {
		return cmds[len(cmds)-1], screen.WorkingDir, true, true
	}
	trCmd := cmds[0]
	trWD := wds[0]
	outWD := screen.WorkingDir
	wdMismatch := false
	if trWD != "" {
		if outWD == "" {
			outWD = trWD
		} else if filepath.Clean(outWD) != filepath.Clean(trWD) {
			wdMismatch = true
			outWD = trWD
		}
	}
	cut := screen.CutOff || wdMismatch || claudechat.CutOffText(trCmd) || !screenMatchesTranscriptCommand(screen.Command, trCmd)
	return trCmd, outWD, cut, true
}

func isScreenTrustDialog(d *claudechat.Dialog) bool {
	if d == nil {
		return false
	}
	for _, opt := range d.Options {
		l := strings.ToLower(strings.TrimSpace(opt.Label))
		if strings.Contains(l, "i trust this ") || strings.Contains(l, "trust the files in this folder") ||
			strings.HasPrefix(l, "trust and continue") {
			return true
		}
	}
	t := strings.ToLower(strings.TrimSpace(d.Title))
	return strings.HasPrefix(t, "do you trust ") || strings.HasPrefix(t, "trust this ")
}

type pendingShellCall struct {
	cmd string
	wd  string
}

func pendingTranscriptShellCommands(tr Transcript) ([]string, []string) {
	items, _ := tr.Snapshot(200)
	var found []pendingShellCall
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if it.Kind != "tool" || it.Status == "done" || it.Status == "error" {
			continue
		}
		cmd, wd, ok := extractShellToolCommand(it.Name, it.Input)
		if !ok || strings.TrimSpace(cmd) == "" {
			continue
		}
		dup := false
		for _, prev := range found {
			if prev.cmd == cmd && prev.wd == wd {
				dup = true
				break
			}
		}
		if !dup {
			found = append(found, pendingShellCall{cmd: cmd, wd: wd})
		}
	}
	if len(found) == 0 {
		if dshTr, ok := tr.(*dshchat.Transcript); ok {
			if ask, open := dshTr.OpenAsk(); open {
				switch strings.ToLower(strings.TrimSpace(ask.Title)) {
				case "bash", "shell", "sh", "exec", "run":
					if strings.TrimSpace(ask.Body) != "" {
						found = append(found, pendingShellCall{cmd: ask.Body})
					}
				}
			}
		}
	}
	cmds := make([]string, len(found))
	wds := make([]string, len(found))
	for i, c := range found {
		cmds[i] = c.cmd
		wds[i] = c.wd
	}
	return cmds, wds
}

func extractShellToolCommand(name string, raw json.RawMessage) (cmd, wd string, ok bool) {
	lower := strings.ToLower(strings.TrimSpace(name))
	isShell := false
	switch lower {
	case "bash", "shell", "sh", "shell_command", "run_command", "powershell",
		"exec_command", "local_shell", "container.exec", "exec", "run":
		isShell = true
	}
	if !isShell || len(raw) == 0 {
		return "", "", false
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil {
		return "", "", false
	}
	for _, key := range []string{"cwd", "workdir", "working_dir", "workingDirectory", "Cwd", "directory"} {
		if s, ok := obj[key].(string); ok && strings.TrimSpace(s) != "" {
			wd = strings.TrimSpace(s)
			break
		}
	}
	if lower == "exec" {
		if in, ok := obj["input"].(string); ok && in != "" {
			if strings.Contains(in, "tools.apply_patch(") {
				return "", "", false
			}
			if cmds := codexchat.ExecCommands(in); len(cmds) > 0 {
				return strings.Join(cmds, "\n"), wd, true
			}
		}
	}
	for _, key := range []string{"command", "CommandLine", "cmd"} {
		switch v := obj[key].(type) {
		case string:
			cmd = strings.TrimSpace(v)
			if argsRaw, hasArgs := obj["args"].([]any); hasArgs && len(argsRaw) > 0 {
				var parts []string
				for _, a := range argsRaw {
					if s, ok := a.(string); ok && s != "" {
						parts = append(parts, s)
					}
				}
				if len(parts) > 0 {
					cmd = strings.TrimSpace(cmd + " " + strings.Join(parts, " "))
				}
			}
			if cmd != "" {
				return cmd, wd, true
			}
		case []any:
			var argv []string
			for _, elem := range v {
				s, ok := elem.(string)
				if !ok {
					return "", "", false
				}
				argv = append(argv, s)
			}
			if len(argv) >= 3 && (argv[1] == "-c" || argv[1] == "-lc") {
				base := filepath.Base(argv[0])
				switch base {
				case "sh", "bash", "zsh", "dash", "ksh":
					if len(argv) == 3 {
						return strings.TrimSpace(argv[2]), wd, true
					}
				}
			}
			if len(argv) > 0 {
				return strings.Join(argv, " "), wd, true
			}
		}
	}
	return "", "", false
}

// screenMatchesTranscriptCommand reports whether screenCmd is an exact or
// line-wrapped rendering of trCmd with no missing, added or altered tokens.
// Every real newline in trCmd must appear as a row boundary on screen.
func screenMatchesTranscriptCommand(screenCmd, trCmd string) bool {
	screenCmd = strings.TrimSpace(screenCmd)
	trCmd = strings.TrimSpace(trCmd)
	if screenCmd == "" || trCmd == "" {
		return false
	}
	if screenCmd == trCmd {
		return true
	}
	var scrRows []string
	for _, r := range strings.Split(screenCmd, "\n") {
		if t := strings.TrimSpace(r); t != "" {
			scrRows = append(scrRows, t)
		}
	}
	var trLines []string
	for _, l := range strings.Split(trCmd, "\n") {
		if t := strings.TrimSpace(l); t != "" {
			trLines = append(trLines, t)
		}
	}
	if len(trLines) == 0 || len(scrRows) < len(trLines) {
		return false
	}
	si := 0
	for _, tl := range trLines {
		if si >= len(scrRows) {
			return false
		}
		rest := tl
		matchedLine := false
		for si < len(scrRows) {
			row := scrRows[si]
			if !strings.HasPrefix(rest, row) {
				return false
			}
			rest = strings.TrimLeft(rest[len(row):], " \t")
			si++
			if rest == "" {
				matchedLine = true
				break
			}
		}
		if !matchedLine {
			return false
		}
	}
	return si == len(scrRows)
}

// resolveScreenToolPath keeps a known file tool path and resolves a bare name
// from the transcript. When no full path can be proven, it returns an empty
// path so the classifier classes the edit heavy. A relative path on the screen is
// read from folder, the folder the session runs in, before it is compared with
// the transcript.
func resolveScreenToolPath(tr Transcript, folder, toolName, path, barePath string, cutOff bool) (string, bool, bool) {
	if !isFileEditTool(toolName) {
		return path, cutOff, true
	}
	path = strings.TrimSpace(path)
	barePath = strings.TrimSpace(barePath)
	if tr != nil {
		candidates := transcriptToolPaths(tr, toolName)
		if len(candidates) > 0 {
			fullScreen := path != "" && (strings.ContainsAny(path, "/\\") || strings.HasPrefix(path, "~"))
			if fullScreen {
				for _, p := range candidates {
					if sameToolPath(path, p, folder) {
						return p, cutOff || claudechat.CutOffText(p), true
					}
				}
				// The transcript holds the structured path and the screen shows
				// another one: mark the difference as cut off.
				if len(candidates) == 1 {
					return candidates[0], true, true
				}
				return path, true, true
			}
			bare := barePath
			if bare == "" && path != "" {
				bare = path
			}
			if bare != "" {
				var matched []string
				for _, p := range candidates {
					if filepath.Base(p) == bare {
						matched = append(matched, p)
					}
				}
				if len(matched) == 1 {
					return matched[0], cutOff || claudechat.CutOffText(matched[0]), true
				}
				if len(matched) == 0 {
					return "", true, true
				}
				return "", cutOff, true
			}
			if len(candidates) == 1 {
				return candidates[0], cutOff || claudechat.CutOffText(candidates[0]), true
			}
			return "", cutOff, true
		}
	}
	if path != "" && (strings.ContainsAny(path, "/\\") || strings.HasPrefix(path, "~")) {
		return path, cutOff || claudechat.CutOffText(path), true
	}
	return "", cutOff, true
}

// sessionFolder returns the folder the session's conversation runs in.
func (h *Hub) sessionFolder(sess workbench.Session) string {
	for _, dir := range []string{h.convCwd, sess.Cwd, sess.Dir} {
		if filepath.IsAbs(dir) {
			return dir
		}
	}
	return ""
}

// sameToolPath reports whether two spellings name the same file: absolute,
// relative to folder or below "~", also through a symlink such as /tmp.
func sameToolPath(a, b, folder string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	a, aok := absoluteToolPath(a, folder)
	b, bok := absoluteToolPath(b, folder)
	if !aok || !bok {
		return false
	}
	if a == b {
		return true
	}
	ra, aerr := pathguard.Resolve(a)
	rb, berr := pathguard.Resolve(b)
	return aerr == nil && berr == nil && ra == rb
}

func absoluteToolPath(p, folder string) (string, bool) {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		p = filepath.Join(HomeDir(), rest)
	}
	if !filepath.IsAbs(p) {
		if !filepath.IsAbs(folder) {
			return "", false
		}
		p = filepath.Join(folder, p)
	}
	return filepath.Clean(p), true
}

func isFileEditTool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "edit", "write", "multiedit", "notebookedit":
		return true
	}
	return false
}

func sameFileEditTool(screenTool, transcriptTool string) bool {
	s := strings.ToLower(strings.TrimSpace(screenTool))
	t := strings.ToLower(strings.TrimSpace(transcriptTool))
	switch s {
	case "edit", "multiedit":
		return strings.Contains(t, "edit")
	case "write":
		return strings.Contains(t, "write") || strings.Contains(t, "create") || strings.Contains(t, "overwrite")
	case "notebookedit":
		return strings.Contains(t, "notebook")
	}
	return false
}

// transcriptToolPaths returns every distinct pending file-edit tool path in the
// transcript.
func transcriptToolPaths(tr Transcript, toolName string) []string {
	if tr == nil {
		return nil
	}
	items, _ := tr.Snapshot(200)
	var found []string
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if it.Kind != "tool" {
			continue
		}
		if it.Status == "done" || it.Status == "error" {
			continue
		}
		if !sameFileEditTool(toolName, it.Name) {
			continue
		}
		p := toolInputPath(it.Input)
		if p == "" {
			continue
		}
		if !containsString(found, p) {
			found = append(found, p)
		}
	}
	return found
}

func toolInputPath(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil {
		return ""
	}
	for _, key := range []string{"file_path", "path", "filePath", "file", "target_file", "notebook_path"} {
		if s, ok := obj[key].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// SetLiveMode shows mode in the live state and, when remember is true, keeps it
// as the agent's permission preset for screens that do not name one.
func (h *Hub) SetLiveMode(mode string, remember bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if remember {
		h.permMode = mode
	}
	if h.live != nil {
		live := *h.live
		live.Mode = mode
		h.live = &live
		if b, err := json.Marshal(&live); err == nil {
			h.liveJSON = string(b)
		}
	}
}

// Subscribe registers a buffered event channel and queues the current full
// snapshot as its first event (REQ-WC-041).
func (h *Hub) Subscribe() chan []byte {
	ch := make(chan []byte, subBuffer)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.viewRefs++
	h.emptyAt = time.Time{}
	snapshot := h.snapshotLocked()
	h.liveSentJSON = h.liveJSON
	h.liveSentAt = time.Now()
	h.mu.Unlock()
	if b, err := json.Marshal(snapshot); err == nil {
		ch <- b
	}
	return ch
}

// Unsubscribe forgets a subscriber channel, closing it.
func (h *Hub) Unsubscribe(ch chan []byte) {
	h.mu.Lock()
	if _, ok := h.subs[ch]; ok {
		delete(h.subs, ch)
		close(ch)
		h.viewRefs--
	}
	if len(h.subs) == 0 {
		h.emptyAt = time.Now()
	}
	h.mu.Unlock()
}

// emit fans a payload out to the subscribers; a full queue drops that reader
// (REQ-WC-041).
func (h *Hub) emit(payload []byte) {
	h.mu.Lock()
	subs := make([]chan []byte, 0, len(h.subs))
	for ch := range h.subs {
		subs = append(subs, ch)
	}
	h.mu.Unlock()
	for _, ch := range subs {
		select {
		case ch <- payload:
		default:
			h.Unsubscribe(ch)
		}
	}
}

// idleExpired reports whether the hub has had no subscriber for IdleStop.
func (h *Hub) idleExpired() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.subs) > 0 || h.emptyAt.IsZero() {
		return false
	}
	return time.Since(h.emptyAt) >= IdleStop
}

// isStopped reports whether the hub has been stopped.
func (h *Hub) isStopped() bool {
	select {
	case <-h.done:
		return true
	default:
		return false
	}
}

// Stop closes the hub's attachments and subscribers and drops it from the
// registry.
func (h *Hub) Stop() {
	h.once.Do(func() {
		close(h.done)
		h.cancel()
		if h.hubs != nil {
			h.hubs.Remove(h.id, h)
		}

		h.mu.Lock()
		if h.viewStream != nil {
			_ = h.viewStream.Close()
			h.viewStream = nil
		}
		if h.mirror != nil {
			h.mirror.Close()
			h.mirror = nil
		}
		if h.pendingStream != nil {
			_ = h.pendingStream.Close()
			h.pendingStream = nil
		}
		if h.pendingMirror != nil {
			h.pendingMirror.Close()
			h.pendingMirror = nil
		}
		for ch := range h.subs {
			delete(h.subs, ch)
			close(ch)
		}
		h.mu.Unlock()

		h.writeMu.Lock()
		h.closeControl()
		h.writeMu.Unlock()
	})
}

// LoopDone is closed when the hub's poll loop has ended.
func (h *Hub) LoopDone() <-chan struct{} {
	return h.loopDone
}

// openControl opens a control attachment and drains its output, so an unread
// stream never fills the core's send queue and gets dropped. When the drain
// ends (the core closed the stream), any still-cached reference is cleared so
// the next write opens a fresh stream immediately.
func (h *Hub) openControl() (io.ReadWriteCloser, error) {
	backend := h.core()
	if backend == nil {
		return nil, errors.New("workbench core is not available")
	}
	stream, err := backend.Attach(h.ctx, h.id, modeControl)
	if err != nil {
		return nil, err
	}
	go func() {
		_, _ = io.Copy(io.Discard, stream)
		h.writeMu.Lock()
		if h.control == stream {
			h.closeControl()
		}
		h.writeMu.Unlock()
	}()
	return stream, nil
}

// closeControl closes the cached control attachment and its idle timer. The
// caller holds h.writeMu. controlGen advances so a stale expireWriter cannot
// close a replacement stream.
func (h *Hub) closeControl() {
	h.controlGen++
	if h.controlTimer != nil {
		h.controlTimer.Stop()
		h.controlTimer = nil
	}
	if h.control != nil {
		_ = h.control.Close()
		h.control = nil
	}
}

// Write sends bytes to the pane through the hub's control attachment, opening
// it on first use and arming its idle close (REQ-WC-030).
func (h *Hub) Write(b []byte) error {
	h.writeMu.Lock()
	defer h.writeMu.Unlock()
	if h.control == nil {
		stream, err := h.openControl()
		if err != nil {
			return err
		}
		h.control = stream
	}
	if _, err := h.control.Write(b); err != nil {
		h.closeControl()
		stream, aerr := h.openControl()
		if aerr != nil {
			return aerr
		}
		h.control = stream
		if _, werr := h.control.Write(b); werr != nil {
			h.closeControl()
			return werr
		}
	}
	h.controlGen++
	gen := h.controlGen
	stream := h.control
	if h.controlTimer != nil {
		h.controlTimer.Stop()
	}
	h.controlTimer = time.AfterFunc(WriterIdle, func() { h.expireWriter(gen, stream) })
	return nil
}

// WriteKeys writes key sequences to the pane with KeyGap between them.
func (h *Hub) WriteKeys(seqs [][]byte) error {
	for i, b := range seqs {
		if i > 0 {
			time.Sleep(KeyGap)
		}
		if err := h.Write(b); err != nil {
			return err
		}
	}
	return nil
}

// expireWriter closes the control attachment after its idle timeout, unless a
// newer write took it over.
func (h *Hub) expireWriter(gen int, stream io.ReadWriteCloser) {
	h.writeMu.Lock()
	defer h.writeMu.Unlock()
	if h.controlGen != gen || h.control != stream {
		return
	}
	_ = stream.Close()
	h.control = nil
	h.controlTimer = nil
}

// SayCommand types one slash command into the pane the way say does: clear the
// draft, paste the text, wait, then Enter (REQ-WC-034).
func (h *Hub) SayCommand(text string) error {
	ctrlU, _ := claudechat.KeyBytes("ctrl+u")
	if err := h.Write(ctrlU); err != nil {
		return err
	}
	if err := h.Write(claudechat.PasteBytes(text, nil)); err != nil {
		return err
	}
	time.Sleep(EnterDelay)
	return h.Write([]byte("\r"))
}

// Say types a chat message into the pane: clear the draft, paste the text and
// its paths, wait EnterDelay, then Enter (REQ-WC-031). It returns ErrDialogOpen
// while a dialog is open and force is false.
func (h *Hub) Say(text string, paths []string, force bool) error {
	if !force && h.HasDialog() {
		return ErrDialogOpen
	}
	ctrlU, _ := claudechat.KeyBytes("ctrl+u")
	if err := h.Write(ctrlU); err != nil {
		return err
	}
	if err := h.Write(claudechat.PasteBytes(text, paths)); err != nil {
		return err
	}
	time.Sleep(EnterDelay)
	return h.Write([]byte("\r"))
}

// PressEnter presses Enter alone, to send a text that is still in the input
// box. It returns ErrDialogOpen while a dialog is open, so it never answers one.
func (h *Hub) PressEnter() error {
	if h.HasDialog() {
		return ErrDialogOpen
	}
	return h.Write([]byte("\r"))
}
