package web

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/workbench"
	"github.com/ridhomujizat/lana-harness/internal/workbench/agychat"
	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
	"github.com/ridhomujizat/lana-harness/internal/workbench/codexchat"
	"github.com/ridhomujizat/lana-harness/internal/workbench/gitinfo"
)

// Spec 71: the Claude Code chat view of a Workbench pane. The conversation is
// read from Claude Code's transcript file; the things that only live on the
// screen (the spinner, the permission mode, an open dialog) are read from a
// headless terminal mirror the daemon keeps of the pane. Everything the owner
// types is turned into terminal input written to the same pty.

// chatPollInterval is how often a hub re-reads the session, transcript and
// screen (REQ-WC-041). It is a package var so tests can shorten it.
var chatPollInterval = 300 * time.Millisecond

// chatIdleStop is how long a hub with no subscriber keeps running before it is
// dropped (REQ-WC-020).
var chatIdleStop = 30 * time.Second

// chatWriterIdle is how long a control attachment stays open after the last
// write (REQ-WC-030).
var chatWriterIdle = 60 * time.Second

// chatEnterDelay is the pause between the pasted say text and its Enter
// (REQ-WC-031).
var chatEnterDelay = 80 * time.Millisecond

// chatKeyGap is the pause between two named keys (REQ-WC-032).
var chatKeyGap = 30 * time.Millisecond

// chatLiveInterval is the shortest gap between two live deltas of one hub
// (REQ-WC-041).
var chatLiveInterval = 250 * time.Millisecond

// chatCmdGap is the pause between the /model and /effort commands (REQ-WC-034).
var chatCmdGap = 300 * time.Millisecond

// chatModeWait and chatModePoll bound one Shift+Tab attempt of the mode setter
// (REQ-WC-033).
var (
	chatModeWait = 400 * time.Millisecond
	chatModePoll = 50 * time.Millisecond
)

// chatMirrorWait is how long the mode setter waits for the hub's screen mirror
// to come up.
var chatMirrorWait = time.Second

// chatPickerOpenWait, chatPickerEnterWait, chatPickerStepWait and
// chatPickerCloseWait bound the steps of driving an agy model picker
// (REQ-WC-034). They are variables so tests can shorten them.
var (
	chatPickerOpenWait  = 3 * time.Second
	chatPickerEnterWait = time.Second
	chatPickerStepWait  = time.Second
	chatPickerCloseWait = 2 * time.Second
	chatPickerLockWait  = time.Second
)

// chatQuestionOpenWait and chatQuestionPoll bound how long answering a Codex
// question waits for its answer picker to open (spec 88 REQ-WCX-005).
var (
	chatQuestionOpenWait = 2 * time.Second
	chatQuestionPoll     = 50 * time.Millisecond
)

// chatResumeHold is how long a hub keeps serving the conversation of a restored
// pane after its agent appeared but before the agent's conversation can be
// located, so the chat does not blink empty in between. It is a variable so
// tests can shorten it.
var chatResumeHold = 15 * time.Second

// chatModelsTTL is how long the model list probed from an agy pane is reused
// before the picker is walked again. It is a variable so tests can shorten it.
var chatModelsTTL = 10 * time.Minute

// chatViewBackoff is how long a failed view attach waits before it is retried
// (REQ-WC-020).
const chatViewBackoff = 2 * time.Second

// chatViewSwapWait bounds how long a new view attachment opened for a size
// change waits for the core's replay-end marker before it replaces the current
// one (REQ-WC-020). It is a variable so tests can lengthen it, and so tell a
// swap the marker made from one the fallback made.
var chatViewSwapWait = 500 * time.Millisecond

const (
	// chatSubBuffer is the per-subscriber event queue; a slower reader is
	// dropped (REQ-WC-041).
	chatSubBuffer = 32
	// chatSnapshotItems is the size of the first transcript window
	// (REQ-WC-015).
	chatSnapshotItems = 400
	// chatPageItems is the size of a ?before page (REQ-WC-015).
	chatPageItems = 200
)

// chatLocate finds the Claude Code conversation of a Workbench session. It is a
// package var so tests can stub it.
var chatLocate = claudechat.Locate

// chatLocateAgy finds the Antigravity conversation of a Workbench session. It
// is a package var so tests can stub it.
var chatLocateAgy = locateAgyChat

// chatLocateCodex finds the Codex conversation of a Workbench session. It is a
// package var so tests can stub it.
var chatLocateCodex = locateCodexChat

// chatHome returns the home directory the transcript lookup and the command
// scan read. It is a package var so tests can point it at a temp dir.
var chatHome = os.UserHomeDir

// chatReader is the transcript surface the hub and the handlers use.
// claudechat.Transcript, agychat.Transcript and codexReader implement it.
type chatReader interface {
	Poll() ([]claudechat.Item, bool, error)
	Snapshot(int) ([]claudechat.Item, bool)
	Before(string, int) ([]claudechat.Item, bool)
	Meta() claudechat.Meta
	ImageBytes(string) (string, []byte, bool)
}

// codexReader adapts a codexchat.Transcript to chatReader. A Codex rollout
// carries no images, so ImageBytes reports none (spec 88 REQ-WCX-005).
type codexReader struct{ *codexchat.Transcript }

// ImageBytes reports that a Codex rollout holds no images.
func (codexReader) ImageBytes(string) (string, []byte, bool) { return "", nil, false }

var (
	_ chatReader = (*claudechat.Transcript)(nil)
	_ chatReader = (*agychat.Transcript)(nil)
	_ chatReader = (*codexReader)(nil)
)

// chatAgentSupported reports whether the chat view serves an agent.
func chatAgentSupported(agent string) bool {
	return agent == "claude" || agent == "agy" || agent == "codex"
}

// locateChat finds the conversation of a session's agent.
func locateChat(agent string, sess workbench.Session, home string) (claudechat.Conversation, bool) {
	switch agent {
	case "agy":
		return chatLocateAgy(sess, home)
	case "codex":
		return chatLocateCodex(sess, home)
	}
	return chatLocate(sess.PID, home)
}

// resumingChat finds the conversation a restored pane is about to resume: the
// pane is still its login shell (Agent is ""), but the core already names the
// conversation (spec 89). The chat shows it at once instead of waiting for the
// agent to start. It reports false for any other pane, and for a conversation
// with no transcript.
func resumingChat(sess workbench.Session, home string) (agent string, conv claudechat.Conversation, ok bool) {
	agent = sess.ConversationAgent
	if sess.Agent != "" || sess.State == "exited" || sess.ConversationID == "" ||
		agent == "" || agent != sess.ResumedAgent || !chatAgentSupported(agent) {
		return "", claudechat.Conversation{}, false
	}
	if agent == "claude" {
		// Locate needs a running process, so the transcript is found by id.
		conv = claudechat.Conversation{SessionID: sess.ConversationID, Cwd: sess.Cwd, ConfigDir: sess.AgentConfigDir}
		if conv.Cwd == "" {
			conv.Cwd = sess.Dir
		}
		if conv.ConfigDir == "" {
			conv.ConfigDir = filepath.Join(home, ".claude")
		}
		conv.Path = claudechat.TranscriptPath(conv.ConfigDir, conv.SessionID)
	} else {
		conv, _ = locateChat(agent, sess, home)
	}
	if conv.Path == "" {
		return "", claudechat.Conversation{}, false
	}
	return agent, conv, true
}

// openChatTranscript opens the transcript of a session's agent.
func openChatTranscript(agent, path, cwd string) chatReader {
	switch agent {
	case "agy":
		return agychat.Open(path, cwd)
	case "codex":
		return codexReader{codexchat.Open(path, cwd)}
	}
	return claudechat.Open(path, cwd)
}

// locateAgyChat finds the Antigravity conversation of a Workbench session: the
// conversation the core reports for the pane, else the newest one its history
// names for the session's folder. A known id whose transcript does not exist
// yet is reported with an empty Path, which the caller shows as "waiting".
func locateAgyChat(sess workbench.Session, home string) (claudechat.Conversation, bool) {
	cwd := sess.Cwd
	if cwd == "" {
		cwd = sess.Dir
	}
	if sess.ConversationAgent == "agy" && agychat.ValidID(sess.ConversationID) {
		agyHome := sess.AgentConfigDir
		if agyHome == "" {
			agyHome = home
		}
		conv := claudechat.Conversation{
			SessionID: sess.ConversationID,
			Cwd:       cwd,
			ConfigDir: agyHome,
		}
		if path := agychat.TranscriptPath(agyHome, sess.ConversationID); path != "" {
			if _, err := os.Stat(path); err == nil {
				conv.Path = path
				conv.Started = agyTranscriptStarted(path)
			}
		}
		return conv, true
	}

	path, found := agychat.LocateFromHistory(home, cwd, sess.Created)
	if !found {
		return claudechat.Conversation{}, false
	}
	conv := claudechat.Conversation{
		SessionID: agyConversationID(path),
		Cwd:       cwd,
		ConfigDir: home,
	}
	if _, err := os.Stat(path); err == nil {
		conv.Path = path
		conv.Started = agyTranscriptStarted(path)
	}
	return conv, true
}

// agyConversationID reads the conversation id from a transcript path laid out
// as <home>/.gemini/antigravity-cli/brain/<id>/.system_generated/logs/....
func agyConversationID(path string) string {
	return filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(path))))
}

// agyTranscriptStarted reads the created_at of the transcript's first line.
func agyTranscriptStarted(path string) time.Time {
	f, err := os.Open(path)
	if err != nil {
		return time.Time{}
	}
	defer func() { _ = f.Close() }()
	line, err := bufio.NewReader(f).ReadString('\n')
	if err != nil && line == "" {
		return time.Time{}
	}
	var head struct {
		CreatedAt string `json:"created_at"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(line)), &head) != nil || head.CreatedAt == "" {
		return time.Time{}
	}
	at, err := time.Parse(time.RFC3339, head.CreatedAt)
	if err != nil {
		return time.Time{}
	}
	return at
}

// locateCodexChat finds the Codex conversation of a Workbench session (spec 88
// REQ-WCX-005): the id and CODEX_HOME the core recorded for the pane. An empty
// home is the owner's CODEX_HOME, else ~/.codex. A known id whose rollout does
// not exist yet is reported with an empty Path, which the caller shows as
// waiting.
func locateCodexChat(sess workbench.Session, home string) (claudechat.Conversation, bool) {
	if sess.ConversationAgent != "codex" || !codexchat.ValidID(sess.ConversationID) {
		return claudechat.Conversation{}, false
	}
	cwd := sess.Cwd
	if cwd == "" {
		cwd = sess.Dir
	}
	codexHome := sess.AgentConfigDir
	if codexHome == "" {
		codexHome = codexOwnerHome(home)
	}
	conv := claudechat.Conversation{
		SessionID: sess.ConversationID,
		Cwd:       cwd,
		ConfigDir: codexHome,
	}
	if path, found := codexchat.Locate(codexHome, sess.ConversationID); found {
		conv.Path = path
		conv.Started = codexRolloutStarted(path)
	}
	return conv, true
}

// codexRolloutStarted reads the timestamp of the first line of a Codex rollout
// JSONL file (session_meta.payload.timestamp or line timestamp).
func codexRolloutStarted(path string) time.Time {
	f, err := os.Open(path)
	if err != nil {
		return time.Time{}
	}
	defer func() { _ = f.Close() }()
	line, err := bufio.NewReader(f).ReadString('\n')
	if err != nil && line == "" {
		return time.Time{}
	}
	var head struct {
		Timestamp string `json:"timestamp"`
		Payload   struct {
			Timestamp string `json:"timestamp"`
		} `json:"payload"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(line)), &head) != nil {
		return time.Time{}
	}
	raw := head.Payload.Timestamp
	if raw == "" {
		raw = head.Timestamp
	}
	if raw == "" {
		return time.Time{}
	}
	at, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}
	}
	return at
}

// codexOwnerHome is the built-in Codex account's home: $CODEX_HOME when set,
// else the owner's ~/.codex (spec 88 REQ-WCX-005).
func codexOwnerHome(home string) string {
	if dir := strings.TrimSpace(os.Getenv("CODEX_HOME")); dir != "" {
		return filepath.Clean(dir)
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".codex")
}

// ChatUpdate is the GET /chat body and the first SSE event of a stream
// (spec 71 api-contract). Reset is true for a full snapshot; a delta omits Meta
// and Live when they did not change.
type ChatUpdate struct {
	Available       bool              `json:"available"`
	Reason          string            `json:"reason,omitempty"`
	Agent           string            `json:"agent"`
	Conversation    *chatConversation `json:"conversation,omitempty"`
	Reset           bool              `json:"reset"`
	TruncatedBefore bool              `json:"truncated_before"`
	Items           []claudechat.Item `json:"items,omitempty"`
	Meta            *claudechat.Meta  `json:"meta,omitempty"`
	Live            *chatLive         `json:"live"`
}

// chatDelta is an SSE event that carries only what changed.
type chatDelta struct {
	Available       bool              `json:"available"`
	Reason          string            `json:"reason,omitempty"`
	Agent           string            `json:"agent"`
	Conversation    *chatConversation `json:"conversation,omitempty"`
	Reset           bool              `json:"reset"`
	TruncatedBefore bool              `json:"truncated_before,omitempty"`
	Items           []claudechat.Item `json:"items,omitempty"`
	Meta            *claudechat.Meta  `json:"meta,omitempty"`
	Live            *chatLive         `json:"live,omitempty"`
}

// chatConversation names the transcript the chat reads. Path has the home
// directory replaced by "~".
type chatConversation struct {
	ID      string    `json:"id"`
	Path    string    `json:"path"`
	Started time.Time `json:"started"`
}

// chatLive is what only the screen knows (REQ-WC-021/022).
type chatLive struct {
	State      string             `json:"state"`
	Status     string             `json:"status,omitempty"`
	Mode       string             `json:"mode,omitempty"`
	Model      string             `json:"model,omitempty"`
	Effort     string             `json:"effort,omitempty"`
	InputEmpty bool               `json:"input_empty"`
	Dialog     *claudechat.Dialog `json:"dialog"`
}

// stickyEffort keeps the last effort read from the screen: Claude Code shows
// its effort line only for a while after a change, and the transcript has the
// new value only after the next reply. The caller holds h.mu or owns h.
func (h *chatHub) stickyEffort(seen string) string {
	if seen != "" {
		h.lastEffort = seen
	}
	return h.lastEffort
}

// registerWorkbenchChatRoutes registers the chat routes of REQ-WC-040. They go
// through Handle, so the auth middleware applies like the other Workbench
// routes.
func (s *Server) registerWorkbenchChatRoutes() {
	s.Handle("GET /v1/workbench/sessions/{id}/chat", http.HandlerFunc(s.handleWorkbenchChat))
	s.Handle("GET /v1/workbench/sessions/{id}/chat/stream", http.HandlerFunc(s.handleWorkbenchChatStream))
	s.Handle("POST /v1/workbench/sessions/{id}/chat/say", http.HandlerFunc(s.handleWorkbenchChatSay))
	s.Handle("POST /v1/workbench/sessions/{id}/chat/keys", http.HandlerFunc(s.handleWorkbenchChatKeys))
	s.Handle("POST /v1/workbench/sessions/{id}/chat/mode", http.HandlerFunc(s.handleWorkbenchChatMode))
	s.Handle("POST /v1/workbench/sessions/{id}/chat/model", http.HandlerFunc(s.handleWorkbenchChatModel))
	s.Handle("GET /v1/workbench/sessions/{id}/chat/models", http.HandlerFunc(s.handleWorkbenchChatModels))
	s.Handle("GET /v1/workbench/sessions/{id}/chat/commands", http.HandlerFunc(s.handleWorkbenchChatCommands))
	s.Handle("GET /v1/workbench/sessions/{id}/chat/files", http.HandlerFunc(s.handleWorkbenchChatFiles))
	s.Handle("GET /v1/workbench/sessions/{id}/chat/image", http.HandlerFunc(s.handleWorkbenchChatImage))
	s.Handle("GET /v1/workbench/sessions/{id}/chat/agents/{agent_id}", http.HandlerFunc(s.handleWorkbenchChatAgent))
}

// chatSession loads the Workbench session of a chat route, writing the standard
// error and reporting false when it cannot.
func (s *Server) chatSession(w http.ResponseWriter, r *http.Request) (workbench.Session, bool) {
	backend := s.workbenchOrError(w)
	if backend == nil {
		return workbench.Session{}, false
	}
	sess, err := backend.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeWorkbenchError(w, "workbench chat session", err)
		return workbench.Session{}, false
	}
	return sess, true
}

// chatWritable is the shared guard of the chat POST routes (REQ-WC-030): the
// remote control lock, the session lookup and the Claude Code check.
func (s *Server) chatWritable(w http.ResponseWriter, r *http.Request) (workbench.Session, bool) {
	if !s.controlAllowed(r) {
		refuseControlLocked(w)
		return workbench.Session{}, false
	}
	sess, ok := s.chatSession(w, r)
	if !ok {
		return workbench.Session{}, false
	}
	if !chatAgentSupported(sess.Agent) {
		writeAPIError(w, http.StatusConflict, "not_claude", "the workbench session does not run Claude Code")
		return workbench.Session{}, false
	}
	return sess, true
}

// handleWorkbenchChat serves the snapshot and the ?before paging of
// REQ-WC-015/040.
func (s *Server) handleWorkbenchChat(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.chatSession(w, r)
	if !ok {
		return
	}
	home := chatHomeDir()
	if before := r.URL.Query().Get("before"); before != "" {
		writeJSON(w, http.StatusOK, s.chatPage(sess, home, before))
		return
	}
	up := s.chatSnapshot(sess, home)
	if hub := s.lookupChatHub(r.PathValue("id")); hub != nil {
		up.Live = hub.currentLive()
	}
	writeJSON(w, http.StatusOK, up)
}

// chatSnapshot builds a full chat snapshot from the transcript (REQ-WC-003,
// REQ-WC-013, REQ-WC-015). live stays nil; the caller fills it from a running
// hub.
func (s *Server) chatSnapshot(sess workbench.Session, home string) ChatUpdate {
	up := ChatUpdate{Agent: sess.Agent, Reset: true}
	agent, conv, ok := resumingChat(sess, home)
	if ok {
		up.Agent = agent
	} else {
		switch {
		case sess.Agent == "":
			up.Reason = "no_agent"
			return up
		case !chatAgentSupported(sess.Agent):
			up.Reason = "unsupported_agent"
			return up
		}
		conv, ok = locateChat(sess.Agent, sess, home)
		if !ok || conv.Path == "" {
			up.Reason = "waiting"
			return up
		}
	}
	tr := openChatTranscript(up.Agent, conv.Path, conv.Cwd)
	_, _, _ = tr.Poll()
	items, truncated := tr.Snapshot(chatSnapshotItems)
	meta := tr.Meta()
	up.Available = true
	up.Conversation = conversationUpdate(conv, home)
	up.Items = items
	up.TruncatedBefore = truncated
	up.Meta = &meta
	return up
}

// chatPage returns the items before one item id (REQ-WC-015).
func (s *Server) chatPage(sess workbench.Session, home, before string) ChatUpdate {
	up := ChatUpdate{Agent: sess.Agent}
	agent, conv, ok := resumingChat(sess, home)
	if ok {
		up.Agent = agent
	} else {
		conv, ok = locateChat(sess.Agent, sess, home)
	}
	if !ok || conv.Path == "" {
		up.Reason = "waiting"
		return up
	}
	tr := openChatTranscript(up.Agent, conv.Path, conv.Cwd)
	_, _, _ = tr.Poll()
	items, more := tr.Before(before, chatPageItems)
	up.Available = true
	up.Conversation = conversationUpdate(conv, home)
	up.Items = items
	up.TruncatedBefore = more
	return up
}

// handleWorkbenchChatStream serves the SSE stream of REQ-WC-041. The first
// event is a full snapshot; later events are the hub's upserts.
func (s *Server) handleWorkbenchChatStream(w http.ResponseWriter, r *http.Request) {
	backend := s.workbenchOrError(w)
	if backend == nil {
		return
	}
	id := r.PathValue("id")
	if _, err := backend.Get(r.Context(), id); err != nil {
		s.writeWorkbenchError(w, "workbench chat stream", err)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		s.logger.Error("web: workbench chat stream: response writer cannot flush")
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	hub := s.getChatHub(id)
	events := hub.subscribe()
	defer hub.unsubscribe(events)

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	heartbeat := time.NewTicker(s.heartbeatInterval())
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.stopping():
			_ = writeSSE(w, flusher, "shutdown", "", struct{}{})
			return
		case <-heartbeat.C:
			if _, err := w.Write([]byte(": ping\n\n")); err != nil {
				return
			}
			flusher.Flush()
		case payload, ok := <-events:
			if !ok {
				return
			}
			if err := writeSSE(w, flusher, "chat", "", json.RawMessage(payload)); err != nil {
				return
			}
		}
	}
}

// handleWorkbenchChatSay answers POST …/chat/say (REQ-WC-031).
func (s *Server) handleWorkbenchChatSay(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.chatWritable(w, r); !ok {
		return
	}
	var body struct {
		Text  string   `json:"text"`
		Paths []string `json:"paths"`
		Force bool     `json:"force"`
	}
	if !decodeJSONObject(w, r, workbenchBodyLimit, &body) {
		return
	}
	if strings.TrimSpace(body.Text) == "" && countChatPaths(body.Paths) == 0 {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "text or paths is required")
		return
	}
	if len(body.Text) > claudechat.MaxSayBytes {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "text is too long")
		return
	}
	hub := s.getChatHub(r.PathValue("id"))
	if !body.Force && hub.hasDialog() {
		writeAPIError(w, http.StatusConflict, "dialog_open", "a dialog is open; send force to answer it")
		return
	}
	ctrlU, _ := claudechat.KeyBytes("ctrl+u")
	if err := hub.write(ctrlU); err != nil {
		s.writeWorkbenchError(w, "workbench chat say", err)
		return
	}
	if err := hub.write(claudechat.PasteBytes(body.Text, body.Paths)); err != nil {
		s.writeWorkbenchError(w, "workbench chat say", err)
		return
	}
	time.Sleep(chatEnterDelay)
	if err := hub.write([]byte("\r")); err != nil {
		s.writeWorkbenchError(w, "workbench chat say", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleWorkbenchChatKeys answers POST …/chat/keys (REQ-WC-032). An option
// answers a Codex dialog by index; the keys that select it come from
// codexchat.AnswerKeys (spec 88 REQ-WCX-005).
func (s *Server) handleWorkbenchChatKeys(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.chatWritable(w, r)
	if !ok {
		return
	}
	var body struct {
		Keys   []string `json:"keys"`
		Option *int     `json:"option"`
	}
	if !decodeJSONObject(w, r, workbenchBodyLimit, &body) {
		return
	}
	if body.Option != nil {
		if sess.Agent != "codex" {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "option answers a Codex dialog only")
			return
		}
		hub := s.getChatHub(r.PathValue("id"))
		live := hub.currentLive()
		if live == nil || live.Dialog == nil {
			writeAPIError(w, http.StatusConflict, "no_dialog", "no dialog is open")
			return
		}
		seqs := codexchat.AnswerKeySeqs(live.Dialog, *body.Option)
		for i, b := range seqs {
			if i > 0 {
				time.Sleep(chatKeyGap)
			}
			if err := hub.write(b); err != nil {
				s.writeWorkbenchError(w, "workbench chat keys", err)
				return
			}
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	seqs := make([][]byte, 0, len(body.Keys))
	for _, name := range body.Keys {
		b, err := claudechat.KeyBytes(name)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "invalid_key", "unknown key: "+name)
			return
		}
		seqs = append(seqs, b)
	}
	hub := s.getChatHub(r.PathValue("id"))
	if sess.Agent == "codex" {
		// A pending Codex question opens its answer picker on the first answer
		// key (spec 88 REQ-WCX-005).
		s.openCodexQuestion(hub)
	}
	for i, b := range seqs {
		if i > 0 {
			time.Sleep(chatKeyGap)
		}
		if err := hub.write(b); err != nil {
			s.writeWorkbenchError(w, "workbench chat keys", err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// openCodexQuestion opens Codex's question answer picker when the question is
// still pending on screen, then waits for it, so the answer keys that follow
// land on the picker instead of the main prompt. It is a no-op while the picker
// is already open or no question is pending (spec 88 REQ-WCX-005).
func (s *Server) openCodexQuestion(hub *chatHub) {
	hub.mu.Lock()
	live, agent := hub.live, hub.agent
	hub.mu.Unlock()
	if agent != "codex" || live == nil || live.Dialog == nil || live.Dialog.Kind != "question" {
		return
	}

	hub.addView()
	defer hub.removeView()
	mirror := hub.waitMirror(chatMirrorWait)
	if mirror == nil {
		return
	}
	if q := codexchat.ParseScreen(mirror.Lines()).Question; q == nil || q.Open {
		return
	}
	if err := hub.write([]byte(codexchat.QuestionOpenKey)); err != nil {
		return
	}
	deadline := time.Now().Add(chatQuestionOpenWait)
	for {
		if q := codexchat.ParseScreen(mirror.Lines()).Question; q != nil && q.Open {
			return
		}
		if !time.Now().Before(deadline) {
			return
		}
		time.Sleep(chatQuestionPoll)
	}
}

// handleWorkbenchChatMode answers POST …/chat/mode (REQ-WC-033): it presses
// Shift+Tab until the mirror reports the target mode.
func (s *Server) handleWorkbenchChatMode(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.chatWritable(w, r)
	if !ok {
		return
	}
	var body struct {
		Mode string `json:"mode"`
	}
	if !decodeJSONObject(w, r, workbenchBodyLimit, &body) {
		return
	}
	if sess.Agent == "codex" {
		s.handleWorkbenchChatCodexMode(w, r, sess, body.Mode)
		return
	}
	validMode, parseMode, presses := claudechat.ValidMode, claudeScreenMode, 6
	if sess.Agent == "agy" {
		validMode, parseMode, presses = agychat.ValidMode, agyScreenMode, len(agychat.ModeCycle)+1
	}
	if !validMode(body.Mode) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "unknown permission mode")
		return
	}
	hub := s.getChatHub(r.PathValue("id"))
	hub.addView()
	defer hub.removeView()

	mirror := hub.waitMirror(chatMirrorWait)
	if mirror == nil {
		writeAPIError(w, http.StatusConflict, "mode_unavailable", "no screen to read the permission mode from")
		return
	}
	shiftTab, _ := claudechat.KeyBytes("shift+tab")
	seen := map[string]bool{}
	record := func(mode string) {
		if mode == "" {
			mode = "(unknown)"
		}
		seen[mode] = true
	}
	for i := 0; i < presses; i++ {
		current := parseMode(mirror.Lines())
		record(current)
		if current == body.Mode {
			writeJSON(w, http.StatusOK, struct {
				Mode string `json:"mode"`
			}{Mode: body.Mode})
			return
		}
		if err := hub.write(shiftTab); err != nil {
			s.writeWorkbenchError(w, "workbench chat mode", err)
			return
		}
		waitModeChange(mirror, current, chatModeWait, chatModePoll, parseMode)
	}
	final := parseMode(mirror.Lines())
	if final == body.Mode {
		writeJSON(w, http.StatusOK, struct {
			Mode string `json:"mode"`
		}{Mode: body.Mode})
		return
	}
	record(final)
	writeAPIError(w, http.StatusConflict, "mode_unavailable",
		"could not switch to mode "+body.Mode+"; modes seen: "+strings.Join(sortedKeys(seen), ", "))
}

// handleWorkbenchChatCodexMode answers POST …/chat/mode for a Codex pane: Plan
// mode toggles via Shift+Tab (falling back to /plan), and the permission
// presets (Ask for approval, Approve for me, Read Only, Full Access) run
// through Codex's "/permissions" picker (and confirm Full Access).
func (s *Server) handleWorkbenchChatCodexMode(w http.ResponseWriter, r *http.Request, sess workbench.Session, target string) {
	if !codexchat.ValidMode(target) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "unknown permission mode")
		return
	}
	if sess.AgentState == "working" || sess.AgentState == "blocked" {
		writeCodexBusy(w)
		return
	}
	hub := s.getChatHub(r.PathValue("id"))
	if hub.hasDialog() {
		writeCodexBusy(w)
		return
	}
	if !hub.lockPicker(chatPickerLockWait) {
		writeAPIError(w, http.StatusConflict, "busy", "another mode or model request is in progress")
		return
	}
	defer hub.unlockPicker()

	hub.addView()
	defer hub.removeView()

	mirror := hub.waitMirror(chatMirrorWait)
	if mirror == nil {
		writeAPIError(w, http.StatusConflict, "mode_unavailable", "no screen to read the permission mode from")
		return
	}
	read, write, press := hub.pickerIO(mirror)
	shiftTab, _ := claudechat.KeyBytes("shift+tab")

	if target == codexchat.ModePlan {
		if codexchat.ParseScreen(read()).Mode != codexchat.ModePlan {
			if err := write(shiftTab); err != nil {
				s.writeWorkbenchError(w, "workbench chat mode", err)
				return
			}
			if !waitCodexPlanState(read, true, chatPickerStepWait) {
				if err := sendCodexSlashCommand(write, "/plan"); err != nil {
					s.writeWorkbenchError(w, "workbench chat mode", err)
					return
				}
				if !waitCodexPlanState(read, true, chatPickerOpenWait) {
					writeAPIError(w, http.StatusConflict, "mode_unavailable", "could not switch Codex to Plan mode")
					return
				}
			}
		}
		hub.setCodexMode(codexchat.ModePlan)
		writeJSON(w, http.StatusOK, struct {
			Mode string `json:"mode"`
		}{Mode: codexchat.ModePlan})
		return
	}

	if codexchat.ParseScreen(read()).Mode == codexchat.ModePlan {
		if err := write(shiftTab); err != nil {
			s.writeWorkbenchError(w, "workbench chat mode", err)
			return
		}
		if !waitCodexPlanState(read, false, chatPickerStepWait) {
			writeAPIError(w, http.StatusConflict, "mode_unavailable", "could not leave Codex Plan mode")
			return
		}
	}

	if !openCodexPermissionsPicker(read, write) {
		closeCodexPermissionsPicker(read, press)
		writeAPIError(w, http.StatusConflict, "mode_unavailable", "the permissions picker did not open")
		return
	}
	picker, ok := codexchat.ParsePermissionsPicker(read())
	if !ok {
		closeCodexPermissionsPicker(read, press)
		writeAPIError(w, http.StatusConflict, "mode_unavailable", "the permissions picker did not stay open")
		return
	}
	targetIdx := -1
	for i, opt := range picker.Options {
		if opt.Mode == target {
			targetIdx = i
			break
		}
	}
	if targetIdx < 0 {
		closeCodexPermissionsPicker(read, press)
		writeAPIError(w, http.StatusConflict, "mode_unavailable", "permissions preset "+target+" is not listed")
		return
	}
	if picker.Options[targetIdx].Current {
		closeCodexPermissionsPicker(read, press)
	} else {
		seqs := codexchat.PermissionsSelectKeySeqs(picker, targetIdx)
		for i, seq := range seqs {
			if i > 0 {
				time.Sleep(chatKeyGap)
			}
			if err := write(seq); err != nil {
				closeCodexPermissionsPicker(read, press)
				s.writeWorkbenchError(w, "workbench chat mode", err)
				return
			}
		}
		if target == codexchat.ModeFullAccess && waitCodexFullAccessConfirm(read, chatPickerStepWait) {
			if err := write([]byte("\r")); err != nil {
				closeCodexPermissionsPicker(read, press)
				s.writeWorkbenchError(w, "workbench chat mode", err)
				return
			}
		}
		if !waitCodexPermissionsClosed(read, chatPickerCloseWait) {
			closeCodexPermissionsPicker(read, press)
			writeAPIError(w, http.StatusConflict, "mode_unavailable", "the permissions picker did not close")
			return
		}
	}
	hub.setCodexMode(target)
	writeJSON(w, http.StatusOK, struct {
		Mode string `json:"mode"`
	}{Mode: target})
}

func sendCodexSlashCommand(write func([]byte) error, cmd string) error {
	ctrlU, _ := claudechat.KeyBytes("ctrl+u")
	if err := write(ctrlU); err != nil {
		return err
	}
	if err := write(claudechat.PasteBytes(cmd, nil)); err != nil {
		return err
	}
	time.Sleep(chatEnterDelay)
	return write([]byte("\r"))
}

func waitCodexPlanState(read func() []string, wantPlan bool, wait time.Duration) bool {
	deadline := time.Now().Add(wait)
	for {
		isPlan := codexchat.ParseScreen(read()).Mode == codexchat.ModePlan
		if isPlan == wantPlan {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(chatModePoll)
	}
}

func openCodexPermissionsPicker(read func() []string, write func([]byte) error) bool {
	if err := sendCodexSlashCommand(write, "/permissions"); err != nil {
		return false
	}
	deadline := time.Now().Add(chatPickerOpenWait)
	for {
		if _, ok := codexchat.ParsePermissionsPicker(read()); ok {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(chatModePoll)
	}
}

func waitCodexFullAccessConfirm(read func() []string, wait time.Duration) bool {
	deadline := time.Now().Add(wait)
	for {
		lines := read()
		if codexchat.ParseFullAccessConfirm(lines) {
			return true
		}
		if _, open := codexchat.ParsePermissionsPicker(lines); !open {
			return false
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(chatModePoll)
	}
}

func waitCodexPermissionsClosed(read func() []string, wait time.Duration) bool {
	deadline := time.Now().Add(wait)
	for {
		lines := read()
		_, pickerOpen := codexchat.ParsePermissionsPicker(lines)
		if !pickerOpen && !codexchat.ParseFullAccessConfirm(lines) {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(chatModePoll)
	}
}

func closeCodexPermissionsPicker(read func() []string, press func(string) error) {
	for i := 0; i < 3; i++ {
		lines := read()
		_, pickerOpen := codexchat.ParsePermissionsPicker(lines)
		if !pickerOpen && !codexchat.ParseFullAccessConfirm(lines) {
			return
		}
		_ = press("esc")
		time.Sleep(chatModePoll)
	}
}

func (h *chatHub) setCodexMode(mode string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if mode != codexchat.ModePlan {
		h.codexPermMode = mode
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

// handleWorkbenchChatModel answers POST …/chat/model (REQ-WC-034).
func (s *Server) handleWorkbenchChatModel(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.chatWritable(w, r)
	if !ok {
		return
	}
	if sess.Agent == "agy" {
		s.handleWorkbenchChatAgyModel(w, r, sess)
		return
	}
	if sess.Agent == "codex" {
		s.handleWorkbenchChatCodexModel(w, r, sess)
		return
	}
	if sess.AgentState == "working" {
		writeAPIError(w, http.StatusConflict, "busy", "Claude is working; try again when it is idle")
		return
	}
	var body struct {
		Model  string `json:"model"`
		Effort string `json:"effort"`
	}
	if !decodeJSONObject(w, r, workbenchBodyLimit, &body) {
		return
	}
	model := ""
	if body.Model != "" {
		m, ok := claudechat.ModelArg(body.Model)
		if !ok {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "unknown model")
			return
		}
		model = m
	}
	effort := ""
	if body.Effort != "" {
		if !claudechat.EffortArg(body.Effort) {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "unknown effort")
			return
		}
		effort = body.Effort
	}
	if model == "" && effort == "" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "model or effort is required")
		return
	}
	hub := s.getChatHub(r.PathValue("id"))
	if model != "" {
		if err := hub.sayCommand("/model " + model); err != nil {
			s.writeWorkbenchError(w, "workbench chat model", err)
			return
		}
	}
	if effort != "" {
		if model != "" {
			time.Sleep(chatCmdGap)
		}
		if err := hub.sayCommand("/effort " + effort); err != nil {
			s.writeWorkbenchError(w, "workbench chat model", err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// chatModel is one row of GET …/chat/models: the picker label, whether the model
// is the one in use, its effort levels and the level selected when it was probed.
type chatModel struct {
	Label   string   `json:"label"`
	Current bool     `json:"current"`
	Efforts []string `json:"efforts"`
	Effort  string   `json:"effort"`
}

// chatModelsBody is the GET …/chat/models answer.
type chatModelsBody struct {
	Models []chatModel `json:"models"`
}

// chatModelsCache is a probe's answer, kept on the hub for chatModelsTTL.
type chatModelsCache struct {
	models []chatModel
	footer string
	at     time.Time
}

// writeAgyBusy answers the model routes' busy guard for an agy pane.
func writeAgyBusy(w http.ResponseWriter) {
	writeAPIError(w, http.StatusConflict, "busy", "Antigravity is working; try again when it is idle")
}

// handleWorkbenchChatModels answers GET …/chat/models for an agy pane: it opens
// the "/model" picker, walks every row and reports each model with its effort
// levels. The answer is cached on the hub because walking the picker moves its
// cursor and a second view should not move it again.
func (s *Server) handleWorkbenchChatModels(w http.ResponseWriter, r *http.Request) {
	if !s.controlAllowed(r) {
		refuseControlLocked(w)
		return
	}
	sess, ok := s.chatSession(w, r)
	if !ok {
		return
	}
	if sess.Agent == "codex" {
		s.handleWorkbenchChatCodexModels(w, r, sess)
		return
	}
	if sess.Agent != "agy" {
		writeAPIError(w, http.StatusNotFound, "not_found", "the agent has no model list")
		return
	}
	if sess.AgentState == "working" || sess.AgentState == "blocked" {
		writeAgyBusy(w)
		return
	}
	hub := s.getChatHub(r.PathValue("id"))
	if hub.hasDialog() {
		writeAgyBusy(w)
		return
	}
	if models, cached := hub.cachedModels(hub.screenModel()); cached {
		writeJSON(w, http.StatusOK, chatModelsBody{Models: models})
		return
	}
	if !hub.lockPicker(chatPickerLockWait) {
		writeAPIError(w, http.StatusConflict, "busy", "another model request is in progress")
		return
	}
	defer hub.unlockPicker()

	hub.addView()
	defer hub.removeView()

	mirror := hub.waitMirror(chatMirrorWait)
	if mirror == nil {
		writeAPIError(w, http.StatusConflict, "model_unavailable", "no screen to read the model picker from")
		return
	}
	read, write, press := hub.pickerIO(mirror)
	if !openModelPicker(read, write, press) {
		closeModelPicker(read, press)
		writeAPIError(w, http.StatusConflict, "model_unavailable", "the model picker did not open")
		return
	}
	defer closeModelPicker(read, press)

	footer := agyScreenModel(read())
	rows, probed := probeModelPicker(read, press)
	if !probed {
		writeAPIError(w, http.StatusConflict, "model_unavailable", "could not read the model picker")
		return
	}
	models := chatModelsFromRows(rows)
	hub.storeModels(models, footer)
	writeJSON(w, http.StatusOK, chatModelsBody{Models: models})
}

// handleWorkbenchChatAgyModel answers POST …/chat/model for an agy pane: it
// drives the "/model" picker to the requested row and effort and selects it.
func (s *Server) handleWorkbenchChatAgyModel(w http.ResponseWriter, r *http.Request, sess workbench.Session) {
	if sess.AgentState == "working" || sess.AgentState == "blocked" {
		writeAgyBusy(w)
		return
	}
	var body struct {
		Model  string `json:"model"`
		Effort string `json:"effort"`
	}
	if !decodeJSONObject(w, r, workbenchBodyLimit, &body) {
		return
	}
	model := strings.TrimSpace(body.Model)
	effort := strings.TrimSpace(body.Effort)
	if model == "" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "model is required")
		return
	}
	hub := s.getChatHub(r.PathValue("id"))
	if hub.hasDialog() {
		writeAgyBusy(w)
		return
	}
	if !hub.lockPicker(chatPickerLockWait) {
		writeAPIError(w, http.StatusConflict, "busy", "another model request is in progress")
		return
	}
	defer hub.unlockPicker()

	hub.addView()
	defer hub.removeView()

	mirror := hub.waitMirror(chatMirrorWait)
	if mirror == nil {
		writeAPIError(w, http.StatusConflict, "model_unavailable", "no screen to read the model picker from")
		return
	}
	read, write, press := hub.pickerIO(mirror)
	if !openModelPicker(read, write, press) {
		closeModelPicker(read, press)
		writeAPIError(w, http.StatusConflict, "model_unavailable", "the model picker did not open")
		return
	}
	defer closeModelPickerIfOpen(read, press)

	picker, open := agychat.ParseModelPicker(read())
	if !open {
		writeAPIError(w, http.StatusConflict, "model_unavailable", "the model picker did not stay open")
		return
	}
	footer := agyScreenModel(read())
	models, cached := hub.cachedModels(footer)
	if !cached {
		models = pickerList(picker)
	}
	target := modelIndex(models, model)
	if !cached && (target < 0 || effort != "") {
		rows, probed := probeModelPicker(read, press)
		if !probed {
			writeAPIError(w, http.StatusConflict, "model_unavailable", "could not read the model picker")
			return
		}
		models = chatModelsFromRows(rows)
		hub.storeModels(models, footer)
		target = modelIndex(models, model)
	}
	if target < 0 {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "unknown model")
		return
	}
	if effort != "" && !containsString(models[target].Efforts, effort) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "unknown effort")
		return
	}
	if !driveModelPicker(read, press, models, model, effort) {
		writeAPIError(w, http.StatusConflict, "model_unavailable", "could not reach the model in the picker")
		return
	}
	if !waitModelSelected(read, model, effort) {
		lines := read()
		screen := agychat.ParseScreen(lines)
		_, stillOpen := agychat.ParseModelPicker(lines)
		closeModelPickerIfOpen(read, press)
		state := "closed"
		if stillOpen {
			state = "open"
		}
		writeAPIError(w, http.StatusConflict, "model_unavailable",
			fmt.Sprintf("could not switch to model %q; screen shows model %q effort %q, picker %s",
				model, screen.Model, screen.Effort, state))
		return
	}
	hub.dropModels()
	w.WriteHeader(http.StatusNoContent)
}

// writeCodexBusy answers the Codex model routes' busy guard.
func writeCodexBusy(w http.ResponseWriter) {
	writeAPIError(w, http.StatusConflict, "busy", "Codex is working; try again when it is idle")
}

// handleWorkbenchChatCodexModels answers GET …/chat/models for a Codex pane: it
// reads the footer before opening the "/model" picker, then reports each picker
// row with the reasoning levels of the pane's models_cache.json and the current
// effort on the current model (spec 88 REQ-WCX-005).
func (s *Server) handleWorkbenchChatCodexModels(w http.ResponseWriter, r *http.Request, sess workbench.Session) {
	if sess.AgentState == "working" || sess.AgentState == "blocked" {
		writeCodexBusy(w)
		return
	}
	hub := s.getChatHub(r.PathValue("id"))
	if hub.hasDialog() {
		writeCodexBusy(w)
		return
	}
	if !hub.lockPicker(chatPickerLockWait) {
		writeAPIError(w, http.StatusConflict, "busy", "another model request is in progress")
		return
	}
	defer hub.unlockPicker()

	hub.addView()
	defer hub.removeView()

	mirror := hub.waitMirror(chatMirrorWait)
	if mirror == nil {
		writeAPIError(w, http.StatusConflict, "model_unavailable", "no screen to read the model picker from")
		return
	}
	read, write, press := hub.pickerIO(mirror)
	screen := codexchat.ParseScreen(read())
	if !openCodexModelPicker(read, write) {
		closeCodexModelPicker(read, press)
		writeAPIError(w, http.StatusConflict, "model_unavailable", "the model picker did not open")
		return
	}
	defer closeCodexModelPicker(read, press)

	picker, ok := codexchat.ParseModelPicker(read())
	if !ok {
		writeAPIError(w, http.StatusConflict, "model_unavailable", "could not read the model picker")
		return
	}
	cache := readCodexModelsCache(codexSessionHome(sess, chatHomeDir()))
	effort := screen.Effort
	if effort == "" {
		// The footer can be off screen or wrapped; the transcript's turn
		// context still names the session's effort (REQ-WCX-005).
		hub.mu.Lock()
		if meta := hub.metaLocked(); meta != nil {
			effort = meta.Effort
		}
		hub.mu.Unlock()
	}
	writeJSON(w, http.StatusOK, chatModelsBody{Models: codexModelRows(picker, cache, effort)})
}

// handleWorkbenchChatCodexModel answers POST …/chat/model for a Codex pane: it
// opens the "/model" picker, moves to the model, confirms it, and then picks the
// effort for this session only (spec 88 REQ-WCX-005). It never presses Enter in
// the effort picker: Enter changes Codex's global default, while "s" applies the
// level to this session.
func (s *Server) handleWorkbenchChatCodexModel(w http.ResponseWriter, r *http.Request, sess workbench.Session) {
	if sess.AgentState == "working" || sess.AgentState == "blocked" {
		writeCodexBusy(w)
		return
	}
	var body struct {
		Model  string `json:"model"`
		Effort string `json:"effort"`
	}
	if !decodeJSONObject(w, r, workbenchBodyLimit, &body) {
		return
	}
	model := strings.TrimSpace(body.Model)
	effort := strings.TrimSpace(body.Effort)
	if model == "" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "model is required")
		return
	}
	hub := s.getChatHub(r.PathValue("id"))
	if hub.hasDialog() {
		writeCodexBusy(w)
		return
	}
	if !hub.lockPicker(chatPickerLockWait) {
		writeAPIError(w, http.StatusConflict, "busy", "another model request is in progress")
		return
	}
	defer hub.unlockPicker()

	hub.addView()
	defer hub.removeView()

	mirror := hub.waitMirror(chatMirrorWait)
	if mirror == nil {
		writeAPIError(w, http.StatusConflict, "model_unavailable", "no screen to read the model picker from")
		return
	}
	read, write, press := hub.pickerIO(mirror)
	if !openCodexModelPicker(read, write) {
		closeCodexModelPicker(read, press)
		writeAPIError(w, http.StatusConflict, "model_unavailable", "the model picker did not open")
		return
	}
	picker, ok := codexchat.ParseModelPicker(read())
	if !ok {
		closeCodexModelPicker(read, press)
		writeAPIError(w, http.StatusConflict, "model_unavailable", "the model picker did not stay open")
		return
	}
	target := codexModelTarget(picker, model)
	if target < 0 {
		closeCodexModelPicker(read, press)
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "unknown model")
		return
	}
	// Enter on the model row opens the effort picker (spec 88 REQ-WCX-005).
	if err := write([]byte(codexchat.ModelSelectKeys(picker, target))); err != nil {
		closeCodexModelPicker(read, press)
		s.writeWorkbenchError(w, "workbench chat model", err)
		return
	}
	effortPicker, ok := waitCodexEffortPicker(read)
	if !ok {
		closeCodexModelPicker(read, press)
		writeAPIError(w, http.StatusConflict, "model_unavailable", "the effort picker did not open")
		return
	}
	wantEffort, err := applyCodexEffort(read, write, effortPicker, effort)
	if err != nil {
		closeCodexModelPicker(read, press)
		switch {
		case errors.Is(err, errCodexUnknownEffort):
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "unknown effort")
		case errors.Is(err, errCodexNoAdvancedPicker):
			writeAPIError(w, http.StatusConflict, "model_unavailable", "the advanced reasoning picker did not open")
		default:
			s.writeWorkbenchError(w, "workbench chat model", err)
		}
		return
	}
	if !waitCodexModelEffort(read, model, wantEffort) {
		screen := codexchat.ParseScreen(read())
		closeCodexModelPicker(read, press)
		writeAPIError(w, http.StatusConflict, "model_unavailable",
			fmt.Sprintf("could not switch to model %q effort %q; screen shows model %q effort %q",
				model, effort, screen.Model, screen.Effort))
		return
	}
	hub.dropModels()
	w.WriteHeader(http.StatusNoContent)
}

// openCodexModelPicker types Codex's "/model" command and waits for the picker
// to appear (spec 88 REQ-WCX-005).
func openCodexModelPicker(read func() []string, write func([]byte) error) bool {
	ctrlU, _ := claudechat.KeyBytes("ctrl+u")
	if err := write(ctrlU); err != nil {
		return false
	}
	if err := write(claudechat.PasteBytes("/model", nil)); err != nil {
		return false
	}
	time.Sleep(chatEnterDelay)
	if err := write([]byte("\r")); err != nil {
		return false
	}
	deadline := time.Now().Add(chatPickerOpenWait)
	for {
		if _, ok := codexchat.ParseModelPicker(read()); ok {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(chatModePoll)
	}
}

// closeCodexModelPicker presses Esc while a model, effort or advanced picker is
// still up, so a failed request leaves the pane in its normal state. Each
// submenu goes back one screen first, so it may take three presses.
func closeCodexModelPicker(read func() []string, press func(string) error) {
	for i := 0; i < 3; i++ {
		_, modelOpen := codexchat.ParseModelPicker(read())
		_, effortOpen := codexchat.ParseEffortPicker(read())
		if !modelOpen && !effortOpen {
			return
		}
		_ = press("esc")
		deadline := time.Now().Add(chatPickerCloseWait)
		for {
			_, m := codexchat.ParseModelPicker(read())
			_, e := codexchat.ParseEffortPicker(read())
			if !m && !e {
				return
			}
			if !time.Now().Before(deadline) {
				break
			}
			time.Sleep(chatModePoll)
		}
	}
}

// waitCodexEffortPicker waits for the effort picker the model Enter opened, or
// reports false after chatPickerOpenWait.
func waitCodexEffortPicker(read func() []string) (codexchat.EffortPicker, bool) {
	deadline := time.Now().Add(chatPickerOpenWait)
	for {
		if picker, ok := codexchat.ParseEffortPicker(read()); ok {
			return picker, true
		}
		if !time.Now().Before(deadline) {
			return codexchat.EffortPicker{}, false
		}
		time.Sleep(chatModePoll)
	}
}

// codexModelsCacheFile is the models cache Codex writes under CODEX_HOME
// (spec 88 REQ-WCX-005).
const codexModelsCacheFile = "models_cache.json"

// codexModelsCache is the part of <CODEX_HOME>/models_cache.json the chat reads:
// each model's names and reasoning levels.
type codexModelsCache struct {
	Models []codexCachedModel `json:"models"`
}

// codexCachedModel is one model of Codex's models cache.
type codexCachedModel struct {
	Slug                     string `json:"slug"`
	DisplayName              string `json:"display_name"`
	SupportedReasoningLevels []struct {
		Effort string `json:"effort"`
	} `json:"supported_reasoning_levels"`
	DefaultReasoningLevel string `json:"default_reasoning_level"`
}

// codexFallbackEfforts are the levels used when the pane has no models cache.
var codexFallbackEfforts = []string{"low", "medium", "high", "xhigh"}

// codexModelRows converts the model picker's rows to the model route's answer,
// filling each with the levels of the pane's models cache and the current effort
// on the current model (spec 88 REQ-WCX-005).
func codexModelRows(picker codexchat.ModelPicker, cache []codexCachedModel, effort string) []chatModel {
	models := make([]chatModel, len(picker.Models))
	for i, row := range picker.Models {
		models[i] = chatModel{
			Label:   row.Label,
			Current: row.Current,
			Efforts: codexModelEfforts(cache, row.Label),
		}
		if row.Current {
			models[i].Effort = effort
		}
	}
	return models
}

// codexModelEfforts returns the reasoning levels the cache lists for label,
// matching display_name first, slug second, and a space/hyphen-normalized form
// third, all case-insensitively. A model missing from the cache falls back to
// codexFallbackEfforts so the chat still offers an effort picker.
func codexModelEfforts(cache []codexCachedModel, label string) []string {
	if len(cache) == 0 {
		return append([]string(nil), codexFallbackEfforts...)
	}
	want := strings.ToLower(strings.TrimSpace(label))
	for _, model := range cache {
		if strings.ToLower(strings.TrimSpace(model.DisplayName)) == want {
			return codexCacheEfforts(model)
		}
	}
	for _, model := range cache {
		if strings.ToLower(strings.TrimSpace(model.Slug)) == want {
			return codexCacheEfforts(model)
		}
	}
	normWant := normalizeCodexModelKey(label)
	for _, model := range cache {
		if normalizeCodexModelKey(model.DisplayName) == normWant || normalizeCodexModelKey(model.Slug) == normWant {
			return codexCacheEfforts(model)
		}
	}
	return append([]string(nil), codexFallbackEfforts...)
}

// normalizeCodexModelKey folds case, hyphens and whitespace so a display name
// like "GPT-6.1 Terra" and a slug like "gpt-6.1-terra" match.
func normalizeCodexModelKey(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(strings.ToLower(s), "-", " ")), "-")
}

// codexCacheEfforts returns one model's reasoning levels in the cache's order.
func codexCacheEfforts(model codexCachedModel) []string {
	var efforts []string
	seen := make(map[string]bool, len(model.SupportedReasoningLevels))
	for _, level := range model.SupportedReasoningLevels {
		effort := strings.ToLower(strings.TrimSpace(level.Effort))
		if effort == "" || seen[effort] {
			continue
		}
		seen[effort] = true
		efforts = append(efforts, effort)
	}
	return efforts
}

// readCodexModelsCache reads <CODEX_HOME>/models_cache.json. A missing or
// unreadable cache reads as no models.
func readCodexModelsCache(home string) []codexCachedModel {
	if home == "" {
		return nil
	}
	body, err := os.ReadFile(filepath.Join(home, codexModelsCacheFile))
	if err != nil {
		return nil
	}
	var cache codexModelsCache
	if json.Unmarshal(body, &cache) != nil {
		return nil
	}
	return cache.Models
}

// codexSessionHome is the CODEX_HOME the session's pane runs with: the recorded
// home, else the owner's (spec 88 REQ-WCX-005).
func codexSessionHome(sess workbench.Session, home string) string {
	if dir := strings.TrimSpace(sess.AgentConfigDir); dir != "" {
		return dir
	}
	return codexOwnerHome(home)
}

// codexModelTarget returns the picker row of label, or -1. Exact label match
// wins; a normalized fallback lets a transcript slug match its display name.
func codexModelTarget(picker codexchat.ModelPicker, label string) int {
	for i, row := range picker.Models {
		if row.Label == label {
			return i
		}
	}
	want := normalizeCodexModelKey(label)
	if want == "" {
		return -1
	}
	for i, row := range picker.Models {
		if normalizeCodexModelKey(row.Label) == want {
			return i
		}
	}
	return -1
}

var (
	errCodexUnknownEffort    = errors.New("unknown effort")
	errCodexNoAdvancedPicker = errors.New("the advanced reasoning picker did not open")
)

// applyCodexEffort drives the open effort picker to effort, confirms it with
// "s" for this session only and returns the level the footer should name
// (spec 88 REQ-WCX-005). An empty effort keeps the row Codex marks "(current)",
// else its "(default)" row. Max and Ultra sit behind the "More reasoning…"
// row's "Advanced Reasoning" submenu.
func applyCodexEffort(read func() []string, write func([]byte) error, picker codexchat.EffortPicker, effort string) (string, error) {
	if len(picker.Levels) == 0 {
		return "", errCodexUnknownEffort
	}
	if effort == "" {
		target := codexCurrentOrDefault(picker)
		if target < 0 {
			target = picker.Cursor
		}
		if err := write([]byte(codexchat.EffortSelectKeys(picker, target))); err != nil {
			return "", err
		}
		return strings.ToLower(strings.TrimSpace(picker.Levels[target].Label)), nil
	}
	if target := codexEffortRow(picker, effort); target >= 0 {
		if err := write([]byte(codexchat.EffortSelectKeys(picker, target))); err != nil {
			return "", err
		}
		return effort, nil
	}
	if !codexAdvancedEffort(effort) {
		return "", errCodexUnknownEffort
	}
	more := codexMoreRow(picker)
	if more < 0 {
		return "", errCodexUnknownEffort
	}
	if err := write([]byte(codexchat.EffortMoreKeys(picker, more))); err != nil {
		return "", err
	}
	advanced, ok := waitCodexAdvancedPicker(read)
	if !ok {
		return "", errCodexNoAdvancedPicker
	}
	target := codexEffortRow(advanced, effort)
	if target < 0 {
		return "", errCodexUnknownEffort
	}
	if err := write([]byte(codexchat.EffortSelectKeys(advanced, target))); err != nil {
		return "", err
	}
	return effort, nil
}

// codexCurrentOrDefault returns the row Codex marks "(current)", else the row
// it marks "(default)", or -1 when neither exists.
func codexCurrentOrDefault(picker codexchat.EffortPicker) int {
	for i, level := range picker.Levels {
		if level.Current {
			return i
		}
	}
	for i, level := range picker.Levels {
		if level.Default {
			return i
		}
	}
	return -1
}

// codexEffortRow returns the row whose label names effort, or -1. Codex calls
// the xhigh level "Extra high", and labels compare case-insensitively.
func codexEffortRow(picker codexchat.EffortPicker, effort string) int {
	want := codexEffortLabel(effort)
	for i, level := range picker.Levels {
		if strings.ToLower(strings.TrimSpace(level.Label)) == want {
			return i
		}
	}
	return -1
}

// codexEffortLabel is the picker label of an effort id.
func codexEffortLabel(effort string) string {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "xhigh", "extra high":
		return "extra high"
	default:
		return strings.ToLower(strings.TrimSpace(effort))
	}
}

// codexMoreRow returns the "More reasoning…" row, or -1 when the model has no
// advanced submenu.
func codexMoreRow(picker codexchat.EffortPicker) int {
	for i, level := range picker.Levels {
		if level.More {
			return i
		}
	}
	return -1
}

// codexAdvancedEffort reports whether effort lives in the "Advanced Reasoning"
// submenu.
func codexAdvancedEffort(effort string) bool {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "max", "ultra":
		return true
	}
	return false
}

// waitCodexAdvancedPicker waits for the "Advanced Reasoning" submenu the
// "More reasoning…" Enter opened, or reports false after chatPickerOpenWait.
func waitCodexAdvancedPicker(read func() []string) (codexchat.EffortPicker, bool) {
	deadline := time.Now().Add(chatPickerOpenWait)
	for {
		if picker, ok := codexchat.ParseEffortPicker(read()); ok && picker.Advanced {
			return picker, true
		}
		if !time.Now().Before(deadline) {
			return codexchat.EffortPicker{}, false
		}
		time.Sleep(chatModePoll)
	}
}

// waitCodexModelEffort waits until the footer names model and effort, or reports
// false after chatPickerOpenWait.
func waitCodexModelEffort(read func() []string, model, effort string) bool {
	deadline := time.Now().Add(chatPickerOpenWait)
	for {
		screen := codexchat.ParseScreen(read())
		if strings.EqualFold(strings.TrimSpace(screen.Model), strings.TrimSpace(model)) &&
			codexEffortMatch(screen.Effort, effort) {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(chatModePoll)
	}
}

// codexEffortMatch reports whether the footer's effort names want. An empty want
// matches anything; xhigh and "extra high" are the same level.
func codexEffortMatch(seen, want string) bool {
	want = strings.ToLower(strings.TrimSpace(want))
	if want == "" {
		return true
	}
	seen = strings.ToLower(strings.TrimSpace(seen))
	if want == "xhigh" || want == "extra high" {
		return seen == "xhigh" || seen == "extra high"
	}
	return seen == want
}

// pickerIO returns the screen reader, raw writer and named-key presser that
// drive the model picker of the pane behind mirror.
func (h *chatHub) pickerIO(mirror *claudechat.Mirror) (read func() []string, write func([]byte) error, press func(string) error) {
	read = mirror.Lines
	write = h.write
	press = func(name string) error {
		b, err := claudechat.KeyBytes(name)
		if err != nil {
			return err
		}
		return h.write(b)
	}
	return read, write, press
}

// modelPickerRow is one picker row as probeModelPicker read it.
type modelPickerRow struct {
	Label   string
	Current bool
	Efforts []string
	Effort  string
}

// openModelPicker runs agy's "/model" command and waits for the picker to
// appear. The autocomplete list opens it with Enter, so when it is still
// showing after chatPickerEnterWait a second Enter is sent once.
func openModelPicker(read func() []string, write func([]byte) error, press func(string) error) bool {
	ctrlU, _ := claudechat.KeyBytes("ctrl+u")
	if err := write(ctrlU); err != nil {
		return false
	}
	if err := write(claudechat.PasteBytes("/model", nil)); err != nil {
		return false
	}
	time.Sleep(chatEnterDelay)
	if err := press("enter"); err != nil {
		return false
	}
	start := time.Now()
	deadline := start.Add(chatPickerOpenWait)
	resent := false
	for {
		if _, ok := agychat.ParseModelPicker(read()); ok {
			return true
		}
		now := time.Now()
		if !resent && now.Sub(start) >= chatPickerEnterWait {
			resent = true
			if err := press("enter"); err != nil {
				return false
			}
		}
		if !now.Before(deadline) {
			return false
		}
		time.Sleep(chatModePoll)
	}
}

// closeModelPicker presses Esc and waits for the picker to go away, so the pane
// is left in its normal state on every path that opened it.
func closeModelPicker(read func() []string, press func(string) error) {
	_ = press("esc")
	deadline := time.Now().Add(chatPickerCloseWait)
	for {
		if _, ok := agychat.ParseModelPicker(read()); !ok {
			return
		}
		if !time.Now().Before(deadline) {
			return
		}
		time.Sleep(chatModePoll)
	}
}

// closeModelPickerIfOpen presses Esc only while the picker is still up, so a
// selection that already closed it is not disturbed.
func closeModelPickerIfOpen(read func() []string, press func(string) error) {
	if _, ok := agychat.ParseModelPicker(read()); ok {
		closeModelPicker(read, press)
	}
}

// probeModelPicker walks an open picker from its top row to the bottom and
// records each row's effort levels. A short pane only shows a window of rows, so
// the walk uses absolute cursors and fills the result by list index. Every wait
// is bounded so a pane that stopped redrawing cannot hold the route.
func probeModelPicker(read func() []string, press func(string) error) ([]modelPickerRow, bool) {
	picker, ok := agychat.ParseModelPicker(read())
	if !ok || picker.Total <= 0 {
		return nil, false
	}
	total := picker.Total
	for i := 0; i <= total && picker.Cursor > 0; i++ {
		previous := picker.Cursor
		if err := press("up"); err != nil {
			return nil, false
		}
		picker, ok = waitPickerCursor(read, previous)
		if !ok || picker.Cursor == previous {
			break
		}
	}
	if picker.Cursor != 0 {
		return nil, false
	}
	rows := make([]modelPickerRow, total)
	seen := make([]bool, total)
	for i := 0; i <= total; i++ {
		picker, ok = agychat.ParseModelPicker(read())
		if !ok {
			return nil, false
		}
		abs := picker.Cursor
		if abs < 0 || abs >= total {
			return nil, false
		}
		row, visible := picker.Row(abs)
		if !visible {
			return nil, false
		}
		rows[abs] = modelPickerRow{
			Label:   row.Label,
			Current: row.Current,
			Efforts: append([]string(nil), picker.Efforts...),
			Effort:  picker.Effort,
		}
		seen[abs] = true
		if picker.Cursor >= total-1 {
			break
		}
		previous := picker.Cursor
		if err := press("down"); err != nil {
			return nil, false
		}
		picker, ok = waitPickerCursor(read, previous)
		if !ok || picker.Cursor == previous {
			return nil, false
		}
	}
	for _, found := range seen {
		if !found {
			return nil, false
		}
	}
	return rows, true
}

// driveModelPicker moves an open picker to label, sets its effort when asked and
// presses Enter. The target index is absolute, and every move is verified against
// the screen.
func driveModelPicker(read func() []string, press func(string) error, models []chatModel, label, effort string) bool {
	target := modelIndex(models, label)
	if target < 0 {
		return false
	}
	picker, ok := agychat.ParseModelPicker(read())
	if !ok {
		return false
	}
	for i := 0; i <= picker.Total; i++ {
		picker, ok = agychat.ParseModelPicker(read())
		if !ok {
			return false
		}
		if picker.Cursor == target {
			break
		}
		key := "down"
		if picker.Cursor > target {
			key = "up"
		}
		previous := picker.Cursor
		if err := press(key); err != nil {
			return false
		}
		picker, ok = waitPickerCursor(read, previous)
		if !ok || picker.Cursor == previous {
			return false
		}
		row, visible := picker.Row(picker.Cursor)
		if !visible || row.Label == "" {
			return false
		}
	}
	if picker.Cursor != target {
		return false
	}
	row, visible := picker.Row(target)
	if !visible || row.Label != label {
		return false
	}
	if effort != "" {
		from := indexOfString(picker.Efforts, picker.Effort)
		to := indexOfString(picker.Efforts, effort)
		if from < 0 || to < 0 {
			return false
		}
		for i := 0; i <= len(picker.Efforts)+1 && picker.Effort != effort; i++ {
			key := "right"
			if to < from {
				key = "left"
			}
			previous := picker.Effort
			if err := press(key); err != nil {
				return false
			}
			picker, ok = waitPickerEffort(read, previous)
			if !ok || picker.Effort == previous {
				return false
			}
		}
		if picker.Effort != effort {
			return false
		}
	}
	return press("enter") == nil
}

// modelIndex returns the index of label in models, or -1.
func modelIndex(models []chatModel, label string) int {
	for i, model := range models {
		if model.Label == label {
			return i
		}
	}
	return -1
}

// chatModelsFromRows converts probed picker rows to the model route's answer.
func chatModelsFromRows(rows []modelPickerRow) []chatModel {
	models := make([]chatModel, len(rows))
	for i, row := range rows {
		models[i] = chatModel(row)
	}
	return models
}

// pickerList lays a picker's visible rows into their absolute positions, so a
// label can be found by index while only a window is on screen.
func pickerList(picker agychat.ModelPicker) []chatModel {
	models := make([]chatModel, picker.Total)
	for i, row := range picker.Models {
		abs := picker.Start + i
		if abs < 0 || abs >= len(models) {
			continue
		}
		models[abs] = chatModel{Label: row.Label, Current: row.Current}
	}
	return models
}

// waitPickerCursor polls an open picker until its cursor leaves previous, or
// chatPickerStepWait passes.
func waitPickerCursor(read func() []string, previous int) (agychat.ModelPicker, bool) {
	deadline := time.Now().Add(chatPickerStepWait)
	for {
		picker, ok := agychat.ParseModelPicker(read())
		if ok && picker.Cursor != previous {
			return picker, true
		}
		if !time.Now().Before(deadline) {
			return picker, ok
		}
		time.Sleep(chatModePoll)
	}
}

// waitPickerEffort polls an open picker until its slider leaves previous, or
// chatPickerStepWait passes.
func waitPickerEffort(read func() []string, previous string) (agychat.ModelPicker, bool) {
	deadline := time.Now().Add(chatPickerStepWait)
	for {
		picker, ok := agychat.ParseModelPicker(read())
		if ok && picker.Effort != previous {
			return picker, true
		}
		if !time.Now().Before(deadline) {
			return picker, ok
		}
		time.Sleep(chatModePoll)
	}
}

// waitModelSelected waits for the picker to close and the footer to report the
// model, and the effort when one was set. It gives up after chatPickerCloseWait.
func waitModelSelected(read func() []string, model, effort string) bool {
	deadline := time.Now().Add(chatPickerCloseWait)
	for {
		lines := read()
		screen := agychat.ParseScreen(lines)
		_, open := agychat.ParseModelPicker(lines)
		if !open && screen.Model == model && (effort == "" || screen.Effort == effort) {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(chatModePoll)
	}
}

// indexOfString returns the index of want in values, or -1.
func indexOfString(values []string, want string) int {
	for i, value := range values {
		if value == want {
			return i
		}
	}
	return -1
}

// handleWorkbenchChatCommands answers GET …/chat/commands (REQ-WC-035).
func (s *Server) handleWorkbenchChatCommands(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.chatSession(w, r)
	if !ok {
		return
	}
	if sess.Agent == "agy" || sess.Agent == "codex" {
		writeJSON(w, http.StatusOK, struct {
			Commands []claudechat.Command `json:"commands"`
		}{Commands: []claudechat.Command{}})
		return
	}
	home := chatHomeDir()
	cwd := sess.Cwd
	if cwd == "" {
		cwd = sess.Dir
	}
	if conv, found := locateChat(sess.Agent, sess, home); found && conv.Cwd != "" {
		cwd = conv.Cwd
	}
	commands := claudechat.Commands(cwd, home)
	if commands == nil {
		commands = []claudechat.Command{}
	}
	writeJSON(w, http.StatusOK, struct {
		Commands []claudechat.Command `json:"commands"`
	}{Commands: commands})
}

// chatFilesTTL is how long the walked file list of a root folder is reused
// (REQ-WC-055). It is a package var so tests can shorten it.
var chatFilesTTL = 10 * time.Second

const (
	// chatFilesLimit caps the files a query returns (REQ-WC-055).
	chatFilesLimit = 50
	// chatFilesMaxDepth is how deep a non-git root is walked (REQ-WC-055).
	chatFilesMaxDepth = 6
	// chatFilesMaxEntries caps how many entries one walk visits (REQ-WC-055).
	chatFilesMaxEntries = 20000
)

// chatFilesCacheMu guards chatFilesCache. chatFilesCache keeps the walked file
// list of each root folder for chatFilesTTL, so the `@` menu does not walk the
// tree on every keystroke (REQ-WC-055).
var (
	chatFilesCacheMu sync.Mutex
	chatFilesCache   = map[string]chatFilesEntry{}
)

// chatFilesEntry is one cached walk: the root's list and when it was stored.
type chatFilesEntry struct {
	files []string
	at    time.Time
}

// chatFilesBody is the GET …/chat/files answer (REQ-WC-055). Files is never
// null; Root is the folder the list was taken from.
type chatFilesBody struct {
	Files []string `json:"files"`
	Root  string   `json:"root"`
}

// handleWorkbenchChatFiles answers GET …/chat/files (REQ-WC-055): the files of
// the session's folder for the `@` menu, whether that folder is a git
// repository or not.
func (s *Server) handleWorkbenchChatFiles(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.chatSession(w, r)
	if !ok {
		return
	}
	root := chatSessionRoot(sess, chatHomeDir())
	if root == "" {
		writeChatFiles(w, []string{}, root)
		return
	}
	// The git runner's resolve checks the spec 61 path policy and tells us
	// whether the folder sits in a repository (REQ-WC-055).
	runner, _ := s.workbenchGit()
	info, err := runner.Resolve(r.Context(), root)
	switch {
	case err == nil:
		// Inside a repository: reuse the spec 66 search over its worktree.
		// The search matches nothing without a query, so the empty `@` menu
		// lists the first files of the worktree walk instead, the same shape
		// the non-git folder returns.
		if strings.TrimSpace(r.URL.Query().Get("q")) == "" {
			writeChatFiles(w, matchChatFiles(s.chatFilesWalk(info.Worktree), ""), root)
			return
		}
		files, serr := runner.Search(r.Context(), info.Worktree, r.URL.Query().Get("q"))
		if serr != nil {
			s.writeWorkbenchGitError(w, serr)
			return
		}
		writeChatFiles(w, files, root)
	case errors.Is(err, gitinfo.ErrForbiddenPath):
		writeAPIError(w, http.StatusForbidden, "forbidden_path", "the path is not allowed")
	default:
		// Outside any repository, or the check could not run: walk the folder
		// itself and match the query against what it holds.
		writeChatFiles(w, matchChatFiles(s.chatFilesWalk(root), r.URL.Query().Get("q")), root)
	}
}

// writeChatFiles writes the …/chat/files answer, keeping Files an empty array
// rather than null.
func writeChatFiles(w http.ResponseWriter, files []string, root string) {
	if files == nil {
		files = []string{}
	}
	writeJSON(w, http.StatusOK, chatFilesBody{Files: files, Root: root})
}

// chatSessionRoot is the folder the `@` menu lists (REQ-WC-055): the located
// conversation cwd, else the session's cwd, else its dir.
func chatSessionRoot(sess workbench.Session, home string) string {
	root := sess.Cwd
	if root == "" {
		root = sess.Dir
	}
	if conv, found := locateChat(sess.Agent, sess, home); found && conv.Cwd != "" {
		root = conv.Cwd
	}
	return root
}

// chatFilesWalk returns the cached walk of a root folder, or walks it and caches
// the result for chatFilesTTL (REQ-WC-055).
func (s *Server) chatFilesWalk(root string) []string {
	key := filepath.Clean(root)
	now := s.nowTime()
	chatFilesCacheMu.Lock()
	entry, ok := chatFilesCache[key]
	chatFilesCacheMu.Unlock()
	if ok && now.Sub(entry.at) < chatFilesTTL {
		return entry.files
	}
	files := walkChatFiles(root)
	chatFilesCacheMu.Lock()
	chatFilesCache[key] = chatFilesEntry{files: files, at: now}
	chatFilesCacheMu.Unlock()
	return files
}

// walkChatFiles lists a non-git root folder (REQ-WC-055): paths use "/"
// separators, folders carry a trailing "/", the hidden and vendor folders are
// left out, and the walk stops after chatFilesMaxDepth levels or
// chatFilesMaxEntries entries.
func walkChatFiles(root string) []string {
	files := []string{}
	visited := 0
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if path == root {
			return nil
		}
		if visited >= chatFilesMaxEntries {
			return filepath.SkipAll
		}
		rel, rerr := filepath.Rel(root, path)
		if rerr != nil {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel = filepath.ToSlash(rel)
		depth := strings.Count(rel, "/") + 1
		if d.IsDir() {
			if depth > chatFilesMaxDepth || chatFilesSkipDir(d.Name()) {
				return filepath.SkipDir
			}
			visited++
			files = append(files, rel+"/")
			return nil
		}
		if depth > chatFilesMaxDepth {
			return nil
		}
		visited++
		files = append(files, rel)
		return nil
	})
	return files
}

// chatFilesSkipDir reports whether a folder is left out of the walk
// (REQ-WC-055): a hidden folder, or one of the vendor and build folders.
func chatFilesSkipDir(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	switch name {
	case "node_modules", "dist", "build", "vendor", "target", "__pycache__":
		return true
	}
	return false
}

// matchChatFiles ranks a walked list for a query (REQ-WC-055). An empty query
// returns the first chatFilesLimit paths in order; any other is a
// case-insensitive subsequence match, with a base-name substring hit first and
// then the shorter path.
func matchChatFiles(entries []string, query string) []string {
	query = strings.TrimSpace(query)
	if query == "" {
		out := append([]string(nil), entries...)
		sort.Strings(out)
		if len(out) > chatFilesLimit {
			out = out[:chatFilesLimit]
		}
		return out
	}
	lower := strings.ToLower(query)
	type hit struct {
		path string
		base bool
	}
	hits := []hit{}
	for _, entry := range entries {
		if !chatSubsequence(entry, lower) {
			continue
		}
		hits = append(hits, hit{
			path: entry,
			base: strings.Contains(strings.ToLower(filepath.Base(entry)), lower),
		})
	}
	sort.Slice(hits, func(i, j int) bool {
		a, b := hits[i], hits[j]
		if a.base != b.base {
			return a.base
		}
		if len(a.path) != len(b.path) {
			return len(a.path) < len(b.path)
		}
		return a.path < b.path
	})
	if len(hits) > chatFilesLimit {
		hits = hits[:chatFilesLimit]
	}
	out := make([]string, len(hits))
	for i, h := range hits {
		out[i] = h.path
	}
	return out
}

// chatSubsequence reports whether the lowercased query is a subsequence of the
// path, ignoring case (REQ-WC-055).
func chatSubsequence(path, query string) bool {
	p := strings.ToLower(path)
	i := 0
	for j := 0; j < len(p) && i < len(query); j++ {
		if p[j] == query[i] {
			i++
		}
	}
	return i == len(query)
}

// handleWorkbenchChatImage answers GET …/chat/image (REQ-WC-036).
func (s *Server) handleWorkbenchChatImage(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.chatSession(w, r)
	if !ok {
		return
	}
	item := r.URL.Query().Get("item")
	index := r.URL.Query().Get("i")
	if item == "" || index == "" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "item and i are required")
		return
	}
	tr := s.chatTranscript(r.PathValue("id"), sess, chatHomeDir())
	if tr == nil {
		writeAPIError(w, http.StatusNotFound, "not_found", "the image was not found")
		return
	}
	mediaType, data, found := tr.ImageBytes(item + ":" + index)
	if !found {
		writeAPIError(w, http.StatusNotFound, "not_found", "the image was not found")
		return
	}
	h := w.Header()
	h.Set("Content-Type", mediaType)
	h.Set("Cache-Control", "private, max-age=3600")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// chatAgentBody is the GET …/chat/agents/{agent_id} body (REQ-WC-017).
type chatAgentBody struct {
	AgentID     string            `json:"agent_id"`
	AgentType   string            `json:"agent_type"`
	Description string            `json:"description"`
	Model       string            `json:"model"`
	Finished    bool              `json:"finished"`
	Steps       int               `json:"steps"`
	Items       []claudechat.Item `json:"items"`
}

// handleWorkbenchChatAgent answers GET …/chat/agents/{agent_id}: a subagent's own
// items, its meta and step count (REQ-WC-017). Antigravity and Codex subagents
// have their own transcripts too, so their rows expand the same way.
func (s *Server) handleWorkbenchChatAgent(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.chatSession(w, r)
	if !ok {
		return
	}
	agentID := r.PathValue("agent_id")
	if !claudechat.ValidAgentID(agentID) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "invalid agent id")
		return
	}
	home := chatHomeDir()
	switch sess.Agent {
	case "agy":
		s.serveAgyAgent(w, r.PathValue("id"), sess, agentID, home)
		return
	case "codex":
		s.serveCodexAgent(w, r.PathValue("id"), sess, agentID, home)
		return
	}
	conv, found := locateChat(sess.Agent, sess, home)
	if !found || conv.Path == "" {
		writeAPIError(w, http.StatusNotFound, "not_found", "the agent was not found")
		return
	}
	jsonl, metaPath := claudechat.SubagentPaths(conv.Path, agentID)
	if _, err := os.Stat(jsonl); err != nil {
		writeAPIError(w, http.StatusNotFound, "not_found", "the agent was not found")
		return
	}
	tr := claudechat.OpenSubagent(jsonl, conv.Cwd)
	if _, _, err := tr.Poll(); err != nil {
		s.writeWorkbenchError(w, "workbench chat agent", err)
		return
	}
	items, _ := tr.Snapshot(chatSnapshotItems)
	meta, _ := claudechat.ReadSubagentMeta(metaPath)
	body := chatAgentBody{
		AgentID:     agentID,
		AgentType:   meta.AgentType,
		Description: meta.Description,
		Model:       meta.Model,
		Finished:    meta.Finished,
		Steps:       chatAgentSteps(items),
		Items:       items,
	}
	writeJSON(w, http.StatusOK, body)
}

// serveAgyAgent answers the agent route for an Antigravity subagent, whose
// transcript is the conversation folder brain/<conversation id> of the pane's
// agy home.
func (s *Server) serveAgyAgent(w http.ResponseWriter, sessionID string, sess workbench.Session, agentID, home string) {
	conv, ok := locateChat("agy", sess, home)
	if !ok || conv.Path == "" {
		writeAPIError(w, http.StatusNotFound, "not_found", "the agent was not found")
		return
	}
	agyHome := conv.ConfigDir
	if agyHome == "" {
		agyHome = home
	}
	path := agychat.TranscriptPath(agyHome, agentID)
	if path == "" {
		writeAPIError(w, http.StatusNotFound, "not_found", "the agent was not found")
		return
	}
	if _, err := os.Stat(path); err != nil {
		writeAPIError(w, http.StatusNotFound, "not_found", "the agent was not found")
		return
	}
	tr := agychat.Open(path, conv.Cwd)
	if _, _, err := tr.Poll(); err != nil {
		s.writeWorkbenchError(w, "workbench chat agent", err)
		return
	}
	items, _ := tr.Snapshot(chatSnapshotItems)
	s.writeChatAgentBody(w, sessionID, sess, home, agentID, tr.Meta().Model, items)
}

// serveCodexAgent answers the agent route for a Codex subagent, whose transcript
// is the child thread's own rollout under the pane's CODEX_HOME.
func (s *Server) serveCodexAgent(w http.ResponseWriter, sessionID string, sess workbench.Session, agentID, home string) {
	conv, ok := locateChat("codex", sess, home)
	if !ok || conv.Path == "" {
		writeAPIError(w, http.StatusNotFound, "not_found", "the agent was not found")
		return
	}
	codexHome := conv.ConfigDir
	if codexHome == "" {
		codexHome = codexOwnerHome(home)
	}
	path, found := codexchat.Locate(codexHome, agentID)
	if !found {
		writeAPIError(w, http.StatusNotFound, "not_found", "the agent was not found")
		return
	}
	tr := codexchat.Open(path, conv.Cwd)
	if _, _, err := tr.Poll(); err != nil {
		s.writeWorkbenchError(w, "workbench chat agent", err)
		return
	}
	items, _ := tr.Snapshot(chatSnapshotItems)
	s.writeChatAgentBody(w, sessionID, sess, home, agentID, tr.Meta().Model, items)
}

// writeChatAgentBody builds the agent route body from the subagent's transcript
// items and the parent conversation's task for it.
func (s *Server) writeChatAgentBody(w http.ResponseWriter, sessionID string, sess workbench.Session, home, agentID, model string, items []claudechat.Item) {
	body := chatAgentBody{
		AgentID: agentID,
		Model:   model,
		Steps:   chatAgentSteps(items),
		Items:   items,
	}
	if task := s.chatAgentTask(sessionID, sess, home, agentID); task != nil {
		body.AgentType = task.AgentType
		body.Description = task.Title
		body.Finished = task.Status != "running"
	}
	writeJSON(w, http.StatusOK, body)
}

// chatAgentTask finds the parent conversation's task naming a subagent, or nil.
func (s *Server) chatAgentTask(sessionID string, sess workbench.Session, home, agentID string) *claudechat.Task {
	tr := s.chatTranscript(sessionID, sess, home)
	if tr == nil {
		return nil
	}
	meta := tr.Meta()
	for i := range meta.Tasks {
		if meta.Tasks[i].ID == agentID {
			task := meta.Tasks[i]
			return &task
		}
	}
	return nil
}

// chatAgentSteps counts a subagent's tool items (REQ-WC-017).
func chatAgentSteps(items []claudechat.Item) int {
	n := 0
	for _, it := range items {
		if it.Kind == "tool" {
			n++
		}
	}
	return n
}

// chatTranscript returns the transcript a hub already holds for the session, or
// reads one fresh, so an image can be served (REQ-WC-036).
func (s *Server) chatTranscript(id string, sess workbench.Session, home string) chatReader {
	if hub := s.lookupChatHub(id); hub != nil {
		hub.mu.Lock()
		tr := hub.transcript
		hub.mu.Unlock()
		if tr != nil {
			return tr
		}
	}
	conv, ok := locateChat(sess.Agent, sess, home)
	if !ok || conv.Path == "" {
		return nil
	}
	tr := openChatTranscript(sess.Agent, conv.Path, conv.Cwd)
	if _, _, err := tr.Poll(); err != nil {
		return nil
	}
	return tr
}

// chatHomeDir reads the home directory, or "" when it cannot.
func chatHomeDir() string {
	home, err := chatHome()
	if err != nil {
		return ""
	}
	return home
}

// conversationUpdate turns a located conversation into its chat form, with the
// home directory replaced by "~" in the path.
func conversationUpdate(conv claudechat.Conversation, home string) *chatConversation {
	return &chatConversation{
		ID:      conv.SessionID,
		Path:    chatPath(conv.Path, home),
		Started: conv.Started,
	}
}

// chatPath replaces a leading home directory with "~".
func chatPath(path, home string) string {
	if home == "" || path == "" || !strings.HasPrefix(path, home) {
		return path
	}
	rest := strings.TrimPrefix(path, home)
	if rest == "" {
		return "~"
	}
	if strings.HasPrefix(rest, string(os.PathSeparator)) {
		return "~" + rest
	}
	return path
}

// countChatPaths counts the non-empty attachment paths.
func countChatPaths(paths []string) int {
	n := 0
	for _, p := range paths {
		if p != "" {
			n++
		}
	}
	return n
}

// claudeScreenMode reads the permission mode of a Claude Code screen.
func claudeScreenMode(lines []string) string {
	return claudechat.ParseScreen(lines).Mode
}

// agyScreenMode reads the permission mode of an Antigravity screen.
func agyScreenMode(lines []string) string {
	return agychat.ParseScreen(lines).Mode
}

// agyScreenModel reads the model named by an Antigravity screen's footer. The
// model picker hides the footer's hint, so ParseScreen cannot split that footer
// into its parts; the "·" parts still name the model.
func agyScreenModel(lines []string) string {
	if model := agychat.ParseScreen(lines).Model; model != "" {
		return model
	}
	last := ""
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) != "" {
			last = lines[i]
			break
		}
	}
	parts := strings.Split(strings.TrimSpace(last), " · ")
	switch len(parts) {
	case 2:
		return strings.TrimSpace(parts[0])
	case 3:
		return strings.TrimSpace(parts[1])
	}
	return ""
}

// waitModeChange polls the mirror until its mode leaves previous, or the wait
// elapses (REQ-WC-033). parse reads the mode of an agent's screen.
func waitModeChange(m *claudechat.Mirror, previous string, wait, poll time.Duration, parse func([]string) string) string {
	deadline := time.Now().Add(wait)
	for {
		mode := parse(m.Lines())
		if mode != previous {
			return mode
		}
		if !time.Now().Before(deadline) {
			return mode
		}
		time.Sleep(poll)
	}
}

// sortedKeys returns a map's keys in a stable order, for the mode_unavailable
// message.
func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// chatDialogKind reports whether a parsed dialog kind is one the chat shows
// (REQ-WC-022).
func chatDialogKind(kind string) bool {
	switch kind {
	case "permission", "plan", "question":
		return true
	}
	return false
}

// chatSize is the mirror size for a session, defaulting like the core.
func chatSize(sess workbench.Session) (cols, rows int) {
	cols, rows = sess.Cols, sess.Rows
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	return cols, rows
}

// getChatHub returns the session's hub, building and starting it on first use.
// Building a hub resolves the conversation and polls the transcript once so a
// subscriber's first event already carries the items (REQ-WC-041).
func (s *Server) getChatHub(id string) *chatHub {
	s.chatMu.Lock()
	if hub, ok := s.chatHubs[id]; ok {
		s.chatMu.Unlock()
		return hub
	}
	if s.chatHubs == nil {
		s.chatHubs = map[string]*chatHub{}
	}
	hub := newChatHub(s, id)
	s.chatHubs[id] = hub
	s.chatMu.Unlock()

	hub.refresh(context.Background())
	go hub.run()
	return hub
}

// lookupChatHub returns the running hub of a session, or nil.
func (s *Server) lookupChatHub(id string) *chatHub {
	s.chatMu.Lock()
	defer s.chatMu.Unlock()
	return s.chatHubs[id]
}

// removeChatHub drops a hub if it is still the one in the map.
func (s *Server) removeChatHub(id string, hub *chatHub) {
	s.chatMu.Lock()
	defer s.chatMu.Unlock()
	if s.chatHubs[id] == hub {
		delete(s.chatHubs, id)
	}
}

// stopChatHubs stops every hub, for server shutdown and test teardown, and
// waits for each poll loop to end so no goroutine outlives the server.
func (s *Server) stopChatHubs() {
	s.chatMu.Lock()
	hubs := make([]*chatHub, 0, len(s.chatHubs))
	for _, hub := range s.chatHubs {
		hubs = append(hubs, hub)
	}
	s.chatMu.Unlock()
	for _, hub := range hubs {
		hub.stop()
	}
	for _, hub := range hubs {
		select {
		case <-hub.loopDone:
		case <-time.After(time.Second):
		}
	}
}

// chatHub keeps the transcript reader, the screen mirror and the subscribers of
// one Workbench session (REQ-WC-020, REQ-WC-041).
type chatHub struct {
	srv *Server
	id  string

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
	conv       *chatConversation
	transcript chatReader
	convPath   string
	lastKey    string

	// resumeAgent and resumeConv are the conversation of a restored pane the
	// hub served before its agent ran, and resumeSeen is when that agent
	// appeared (chatResumeHold). Only refresh uses them.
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
	// pending mirror has seen the core's replay end (or chatViewSwapWait passes).
	pendingStream io.ReadWriteCloser
	pendingMirror *claudechat.Mirror

	live          *chatLive
	liveJSON      string
	liveSentJSON  string
	liveSentAt    time.Time
	screenEffort  string
	screenVersion string
	// pendingQuestion is true while a Codex question waits for its answer
	// picker to open: the card shows but the main prompt still takes input
	// (spec 88 REQ-WCX-005).
	pendingQuestion bool
	// codexPermMode remembers the last non-plan permission preset applied to or
	// observed on a Codex pane (Ask for approval / Approve for me / Read Only /
	// Full Access) so toggling Plan mode off restores the active preset label.
	codexPermMode string
	models        *chatModelsCache

	writeMu      sync.Mutex
	pickerMu     sync.Mutex
	control      io.ReadWriteCloser
	controlTimer *time.Timer
	controlGen   int
}

// newChatHub builds an idle hub; refresh and run are started by getChatHub.
func newChatHub(s *Server, id string) *chatHub {
	ctx, cancel := context.WithCancel(context.Background())
	return &chatHub{
		srv:      s,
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
func (h *chatHub) run() {
	defer close(h.loopDone)
	ticker := time.NewTicker(chatPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-h.ctx.Done():
			return
		case <-h.srv.stopping():
			h.stop()
			return
		case <-ticker.C:
			if h.idleExpired() {
				h.stop()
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
// (chatResumeHold): the core forgets the id for a moment then, and Claude Code
// has not written its session file.
func (h *chatHub) locate(sess workbench.Session, home string) (agent string, conv claudechat.Conversation, resuming, ok bool) {
	if agent, conv, ok = resumingChat(sess, home); ok {
		h.resumeAgent, h.resumeConv, h.resumeSeen = agent, conv, time.Time{}
		return agent, conv, true, true
	}
	held := h.resumeAgent != "" && h.resumeAgent == sess.Agent
	if held {
		if h.resumeSeen.IsZero() {
			h.resumeSeen = time.Now()
		}
		held = time.Since(h.resumeSeen) < chatResumeHold
	}
	if !held {
		h.resumeAgent = ""
	}
	if !chatAgentSupported(sess.Agent) {
		return sess.Agent, claudechat.Conversation{}, false, false
	}
	// Without an id agy is located by folder, which can name another
	// conversation; the held one is right until the core knows the id.
	if held && sess.Agent != "claude" && sess.ConversationID == "" {
		return sess.Agent, h.resumeConv, false, true
	}
	conv, ok = locateChat(sess.Agent, sess, home)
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
func (h *chatHub) refresh(ctx context.Context) {
	backend := h.srv.workbenchBackend()
	if backend == nil {
		return
	}
	sess, err := backend.Get(ctx, h.id)

	var (
		available bool
		reason    string
		agent     string
		conv      *chatConversation
		convPath  string
		tr        chatReader
	)
	var items []claudechat.Item
	metaChanged := false
	resuming := false
	var (
		located claudechat.Conversation
		found   bool
	)
	home := chatHomeDir()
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
		} else if !chatAgentSupported(agent) {
			reason = "unsupported_agent"
		}
	default:
		available = true
		conv = conversationUpdate(located, home)
		// The comparison below uses the absolute path; conv.Path is the
		// display form with "~".
		convPath = located.Path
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
			tr = openChatTranscript(agent, located.Path, located.Cwd)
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
		h.stop()
		return
	}
	h.emitUpdate(stateChanged, items, metaChanged)
}

// emitUpdate sends the full snapshot when the connection changed, else the item
// and meta upserts and a live delta (REQ-WC-041).
func (h *chatHub) emitUpdate(stateChanged bool, items []claudechat.Item, metaChanged bool) {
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
func (h *chatHub) emitSnapshot() {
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
func (h *chatHub) snapshotLocked() ChatUpdate {
	up := ChatUpdate{
		Available:    h.available,
		Reason:       h.reason,
		Agent:        h.agent,
		Conversation: h.conv,
		Reset:        true,
		Live:         h.live,
	}
	if h.available && h.transcript != nil {
		items, truncated := h.transcript.Snapshot(chatSnapshotItems)
		up.Items = items
		up.TruncatedBefore = truncated
		up.Meta = h.metaLocked()
	}
	return up
}

// metaLocked is the transcript meta with the screen's effort and version filled
// in when the transcript has none (REQ-WC-013). The caller holds h.mu.
func (h *chatHub) metaLocked() *claudechat.Meta {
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

// liveDelta returns a live delta when the live state changed and the rate limit
// allows it (REQ-WC-041).
func (h *chatHub) liveDelta(now time.Time) ([]byte, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.live == nil || h.liveJSON == h.liveSentJSON {
		return nil, false
	}
	if !h.liveSentAt.IsZero() && now.Sub(h.liveSentAt) < chatLiveInterval {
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
func (h *chatHub) clearLive() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.live, h.liveJSON, h.liveSentJSON = nil, "", ""
}

// updateLive recomputes the screen state of the hub (REQ-WC-021/022). A dialog
// is reported while the state is blocked or when the parsed kind is one the
// chat shows.
func (h *chatHub) updateLive(sess workbench.Session) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var lines []string
	var marked [][]bool
	if h.mirror != nil {
		lines, marked = h.mirror.Snapshot()
	}
	var (
		status          string
		mode            string
		effort          string
		model           string
		version         string
		inputEmpty      bool
		screenState     string
		questionPending bool
		parsed          *claudechat.Dialog
	)
	switch h.agent {
	case "agy":
		screen := agychat.ParseScreen(lines)
		status, mode, effort, model = screen.Status, screen.Mode, screen.Effort, screen.Model
		version, inputEmpty, parsed = screen.Version, screen.InputEmpty, screen.Dialog
	case "codex":
		screen := codexchat.ParseScreen(lines)
		status, effort, model = screen.Status, screen.Effort, screen.Model
		inputEmpty, parsed = screen.InputEmpty, screen.Dialog
		questionPending = screen.Question != nil && !screen.Question.Open
		if screen.Mode == codexchat.ModePlan {
			mode = codexchat.ModePlan
		} else {
			if screen.Mode != "" {
				h.codexPermMode = screen.Mode
			}
			switch {
			case h.codexPermMode != "":
				mode = h.codexPermMode
			case h.transcript != nil && h.transcript.Meta().Mode != "" && h.transcript.Meta().Mode != codexchat.ModePlan:
				mode = h.transcript.Meta().Mode
			default:
				mode = codexchat.ModeDefault
			}
		}
		switch {
		case screen.Exited:
			screenState = "exited"
		case screen.Working:
			screenState = "working"
		case screen.Idle:
			screenState = "idle"
		}
	default:
		screen := claudechat.ParseScreenMarked(lines, marked)
		status, mode, effort = screen.Status, screen.Mode, screen.Effort
		inputEmpty, parsed = screen.InputEmpty, screen.Dialog
	}
	state := sess.AgentState
	if state == "" {
		state = "idle"
	}
	if screenState != "" {
		state = screenState
	}
	var dialog *claudechat.Dialog
	if parsed != nil && (state == "blocked" || chatDialogKind(parsed.Kind) || (h.agent == "codex" && parsed.Kind == "dialog")) {
		dialog = parsed
	}
	live := &chatLive{
		State:      state,
		Status:     status,
		Mode:       mode,
		Model:      model,
		Effort:     h.stickyEffort(effort),
		InputEmpty: inputEmpty,
		Dialog:     dialog,
	}
	h.live = live
	if b, err := json.Marshal(live); err == nil {
		h.liveJSON = string(b)
	}
	h.pendingQuestion = questionPending
	h.screenEffort = effort
	h.screenVersion = version
}

// ensureView keeps the hub's view attachment and screen mirror in step with the
// pane size while it has a viewer (REQ-WC-020). A size change does not resize
// the running mirror: Claude Code redraws at the new width as soon as it is
// signalled, and those bytes would land in a mirror still sized the old way and
// garble the screen. Instead attachView opens a new attachment and mirror at
// the new size and swaps them in once the new mirror has replayed.
func (h *chatHub) ensureView(ctx context.Context, sess workbench.Session) {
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
// (or chatViewSwapWait passes); otherwise the new attachment serves at once. A
// failed attach keeps the current attachment and arms the view backoff.
func (h *chatHub) attachView(ctx context.Context, cols, rows int) {
	stream, err := h.srv.workbenchBackend().Attach(ctx, h.id, workbenchModeView)
	if err != nil {
		h.mu.Lock()
		h.viewBackoffUntil = time.Now().Add(chatViewBackoff)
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
// mirror has seen the core's replay-end marker, or chatViewSwapWait has passed,
// then closes the attachment and mirror it replaced.
func (h *chatHub) finishSwap(stream io.ReadWriteCloser, mirror *claudechat.Mirror, cols, rows int) {
	select {
	case <-mirror.ReplayDone():
	case <-time.After(chatViewSwapWait):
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
func (h *chatHub) pumpView(stream io.ReadWriteCloser, mirror *claudechat.Mirror) {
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

// addView and removeView track the viewers that need the mirror: the stream
// subscribers and the mode setter (REQ-WC-020).
func (h *chatHub) addView() {
	h.mu.Lock()
	h.viewRefs++
	h.mu.Unlock()
}

func (h *chatHub) removeView() {
	h.mu.Lock()
	if h.viewRefs > 0 {
		h.viewRefs--
	}
	h.mu.Unlock()
}

// waitMirror waits for the hub's mirror to come up, or returns nil on timeout.
func (h *chatHub) waitMirror(wait time.Duration) *claudechat.Mirror {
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
		time.Sleep(chatModePoll)
	}
}

// lockPicker claims the hub's model picker, waiting up to wait for a request
// already driving it to finish.
func (h *chatHub) lockPicker(wait time.Duration) bool {
	deadline := time.Now().Add(wait)
	for {
		if h.pickerMu.TryLock() {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(chatModePoll)
	}
}

// unlockPicker releases the hub's model picker.
func (h *chatHub) unlockPicker() {
	h.pickerMu.Unlock()
}

// screenModel returns the model the current screen footer names, or "" when
// there is no mirror yet.
func (h *chatHub) screenModel() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.mirror == nil {
		return ""
	}
	return agyScreenModel(h.mirror.Lines())
}

// cachedModels returns the cached model list while it is fresh and the footer
// still names the model it was probed with. A stale entry, or one whose model
// changed, is dropped.
func (h *chatHub) cachedModels(footer string) ([]chatModel, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.modelsFreshLocked(footer) {
		return nil, false
	}
	return append([]chatModel(nil), h.models.models...), true
}

// modelsFreshLocked reports whether the cache is usable, dropping it when it
// expired or the screen footer names another model. The caller holds h.mu.
func (h *chatHub) modelsFreshLocked(footer string) bool {
	if h.models == nil {
		return false
	}
	if time.Since(h.models.at) >= chatModelsTTL || h.models.footer != footer {
		h.models = nil
		return false
	}
	return true
}

// storeModels caches a probe's answer for chatModelsTTL.
func (h *chatHub) storeModels(models []chatModel, footer string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.models = &chatModelsCache{
		models: append([]chatModel(nil), models...),
		footer: footer,
		at:     time.Now(),
	}
}

// dropModels forgets the cached model list after a change.
func (h *chatHub) dropModels() {
	h.mu.Lock()
	h.models = nil
	h.mu.Unlock()
}

// hasDialog reports whether the hub's live state holds an open dialog, the same
// state the stream publishes (REQ-WC-031). Reading h.live keeps `say` in step
// with the updateLive gating, which hides a parsed dialog the chat does not
// show. A Codex question that has not opened its answer picker is not modal:
// the main prompt still takes input, so it does not block say (spec 88
// REQ-WCX-005).
func (h *chatHub) hasDialog() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.live != nil && h.live.Dialog != nil && !h.pendingQuestion
}

// currentLive returns the hub's last live state, or nil.
func (h *chatHub) currentLive() *chatLive {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.live
}

// subscribe registers a buffered event channel and queues the current full
// snapshot as its first event (REQ-WC-041).
func (h *chatHub) subscribe() chan []byte {
	ch := make(chan []byte, chatSubBuffer)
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

// unsubscribe forgets a subscriber channel, closing it.
func (h *chatHub) unsubscribe(ch chan []byte) {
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
func (h *chatHub) emit(payload []byte) {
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
			h.unsubscribe(ch)
		}
	}
}

// idleExpired reports whether the hub has had no subscriber for chatIdleStop.
func (h *chatHub) idleExpired() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.subs) > 0 || h.emptyAt.IsZero() {
		return false
	}
	return time.Since(h.emptyAt) >= chatIdleStop
}

// isStopped reports whether the hub has been stopped.
func (h *chatHub) isStopped() bool {
	select {
	case <-h.done:
		return true
	default:
		return false
	}
}

// stop closes the hub's attachments and subscribers and drops it from the
// server.
func (h *chatHub) stop() {
	h.once.Do(func() {
		close(h.done)
		h.cancel()
		h.srv.removeChatHub(h.id, h)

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

// openControl opens a control attachment and drains its output, so an unread
// stream never fills the core's send queue and gets dropped. When the drain
// ends (the core closed the stream), any still-cached reference is cleared so
// the next write opens a fresh stream immediately.
func (h *chatHub) openControl() (io.ReadWriteCloser, error) {
	stream, err := h.srv.workbenchBackend().Attach(h.ctx, h.id, workbenchModeControl)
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
func (h *chatHub) closeControl() {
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

// write sends bytes to the pane through the hub's control attachment, opening
// it on first use and arming its idle close (REQ-WC-030).
func (h *chatHub) write(b []byte) error {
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
	h.controlTimer = time.AfterFunc(chatWriterIdle, func() { h.expireWriter(gen, stream) })
	return nil
}

// expireWriter closes the control attachment after its idle timeout, unless a
// newer write took it over.
func (h *chatHub) expireWriter(gen int, stream io.ReadWriteCloser) {
	h.writeMu.Lock()
	defer h.writeMu.Unlock()
	if h.controlGen != gen || h.control != stream {
		return
	}
	_ = stream.Close()
	h.control = nil
	h.controlTimer = nil
}

// sayCommand types one slash command into the pane the way say does: clear the
// draft, paste the text, wait, then Enter (REQ-WC-034).
func (h *chatHub) sayCommand(text string) error {
	ctrlU, _ := claudechat.KeyBytes("ctrl+u")
	if err := h.write(ctrlU); err != nil {
		return err
	}
	if err := h.write(claudechat.PasteBytes(text, nil)); err != nil {
		return err
	}
	time.Sleep(chatEnterDelay)
	return h.write([]byte("\r"))
}
