package web

import (
	"encoding/json"
	"errors"
	"fmt"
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
	"github.com/ridhomujizat/lana-harness/internal/workbench/livechat"
)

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
	if !livechat.Supported(sess.Agent) {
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
	home := livechat.HomeDir()
	if before := r.URL.Query().Get("before"); before != "" {
		writeJSON(w, http.StatusOK, livechat.Page(sess, home, before))
		return
	}
	up := livechat.Snapshot(sess, home)
	if hub := s.lookupChatHub(r.PathValue("id")); hub != nil {
		up.Live = hub.CurrentLive()
	}
	writeJSON(w, http.StatusOK, up)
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
	events := hub.Subscribe()
	defer hub.Unsubscribe(events)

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
	if err := hub.Say(body.Text, body.Paths, body.Force); err != nil {
		if errors.Is(err, livechat.ErrDialogOpen) {
			writeAPIError(w, http.StatusConflict, "dialog_open", "a dialog is open; send force to answer it")
			return
		}
		s.writeWorkbenchError(w, "workbench chat say", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleWorkbenchChatKeys answers POST …/chat/keys (REQ-WC-032). An option
// answers a Codex dialog by index; the keys that select it come from the
// agent's adapter (spec 88 REQ-WCX-005).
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
		if !livechat.HasOptionAnswers(sess.Agent) {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "option answers a Codex dialog only")
			return
		}
		hub := s.getChatHub(r.PathValue("id"))
		live := hub.CurrentLive()
		if live == nil || live.Dialog == nil {
			writeAPIError(w, http.StatusConflict, "no_dialog", "no dialog is open")
			return
		}
		seqs, _ := livechat.AnswerKeys(sess.Agent, live.Dialog, *body.Option)
		if err := hub.WriteKeys(seqs); err != nil {
			s.writeWorkbenchError(w, "workbench chat keys", err)
			return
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
	// A pending Codex question opens its answer picker on the first answer
	// key (spec 88 REQ-WCX-005).
	livechat.OpenQuestion(sess.Agent, hub)
	if err := hub.WriteKeys(seqs); err != nil {
		s.writeWorkbenchError(w, "workbench chat keys", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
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
	hub.AddView()
	defer hub.RemoveView()

	mirror := hub.WaitMirror(livechat.MirrorWait)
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
		if err := hub.Write(shiftTab); err != nil {
			s.writeWorkbenchError(w, "workbench chat mode", err)
			return
		}
		waitModeChange(mirror, current, livechat.ModeWait, livechat.ModePoll, parseMode)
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
	if hub.HasDialog() {
		writeCodexBusy(w)
		return
	}
	if !hub.LockPicker(livechat.PickerLockWait) {
		writeAPIError(w, http.StatusConflict, "busy", "another mode or model request is in progress")
		return
	}
	defer hub.UnlockPicker()

	hub.AddView()
	defer hub.RemoveView()

	mirror := hub.WaitMirror(livechat.MirrorWait)
	if mirror == nil {
		writeAPIError(w, http.StatusConflict, "mode_unavailable", "no screen to read the permission mode from")
		return
	}
	read, write, press := hub.PickerIO(mirror)
	shiftTab, _ := claudechat.KeyBytes("shift+tab")

	if target == codexchat.ModePlan {
		if codexchat.ParseScreen(read()).Mode != codexchat.ModePlan {
			if err := write(shiftTab); err != nil {
				s.writeWorkbenchError(w, "workbench chat mode", err)
				return
			}
			if !waitCodexPlanState(read, true, livechat.PickerStepWait) {
				if err := sendCodexSlashCommand(write, "/plan"); err != nil {
					s.writeWorkbenchError(w, "workbench chat mode", err)
					return
				}
				if !waitCodexPlanState(read, true, livechat.PickerOpenWait) {
					writeAPIError(w, http.StatusConflict, "mode_unavailable", "could not switch Codex to Plan mode")
					return
				}
			}
		}
		hub.SetLiveMode(codexchat.ModePlan, false)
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
		if !waitCodexPlanState(read, false, livechat.PickerStepWait) {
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
				time.Sleep(livechat.KeyGap)
			}
			if err := write(seq); err != nil {
				closeCodexPermissionsPicker(read, press)
				s.writeWorkbenchError(w, "workbench chat mode", err)
				return
			}
		}
		if target == codexchat.ModeFullAccess && waitCodexFullAccessConfirm(read, livechat.PickerStepWait) {
			if err := write([]byte("\r")); err != nil {
				closeCodexPermissionsPicker(read, press)
				s.writeWorkbenchError(w, "workbench chat mode", err)
				return
			}
		}
		if !waitCodexPermissionsClosed(read, livechat.PickerCloseWait) {
			closeCodexPermissionsPicker(read, press)
			writeAPIError(w, http.StatusConflict, "mode_unavailable", "the permissions picker did not close")
			return
		}
	}
	hub.SetLiveMode(target, target != codexchat.ModePlan)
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
	time.Sleep(livechat.EnterDelay)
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
		time.Sleep(livechat.ModePoll)
	}
}

func openCodexPermissionsPicker(read func() []string, write func([]byte) error) bool {
	if err := sendCodexSlashCommand(write, "/permissions"); err != nil {
		return false
	}
	deadline := time.Now().Add(livechat.PickerOpenWait)
	for {
		if _, ok := codexchat.ParsePermissionsPicker(read()); ok {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(livechat.ModePoll)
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
		time.Sleep(livechat.ModePoll)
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
		time.Sleep(livechat.ModePoll)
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
		time.Sleep(livechat.ModePoll)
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
		if err := hub.SayCommand("/model " + model); err != nil {
			s.writeWorkbenchError(w, "workbench chat model", err)
			return
		}
	}
	if effort != "" {
		if model != "" {
			time.Sleep(livechat.CmdGap)
		}
		if err := hub.SayCommand("/effort " + effort); err != nil {
			s.writeWorkbenchError(w, "workbench chat model", err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// chatModelsBody is the GET …/chat/models answer.
type chatModelsBody struct {
	Models []livechat.Model `json:"models"`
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
	if hub.HasDialog() {
		writeAgyBusy(w)
		return
	}
	if models, cached := hub.CachedModels(hub.ScreenModel()); cached {
		writeJSON(w, http.StatusOK, chatModelsBody{Models: models})
		return
	}
	if !hub.LockPicker(livechat.PickerLockWait) {
		writeAPIError(w, http.StatusConflict, "busy", "another model request is in progress")
		return
	}
	defer hub.UnlockPicker()

	hub.AddView()
	defer hub.RemoveView()

	mirror := hub.WaitMirror(livechat.MirrorWait)
	if mirror == nil {
		writeAPIError(w, http.StatusConflict, "model_unavailable", "no screen to read the model picker from")
		return
	}
	read, write, press := hub.PickerIO(mirror)
	if !openModelPicker(read, write, press) {
		closeModelPicker(read, press)
		writeAPIError(w, http.StatusConflict, "model_unavailable", "the model picker did not open")
		return
	}
	defer closeModelPicker(read, press)

	footer := livechat.ScreenModel(sess.Agent, read())
	rows, probed := probeModelPicker(read, press)
	if !probed {
		writeAPIError(w, http.StatusConflict, "model_unavailable", "could not read the model picker")
		return
	}
	models := chatModelsFromRows(rows)
	hub.StoreModels(models, footer)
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
	if hub.HasDialog() {
		writeAgyBusy(w)
		return
	}
	if !hub.LockPicker(livechat.PickerLockWait) {
		writeAPIError(w, http.StatusConflict, "busy", "another model request is in progress")
		return
	}
	defer hub.UnlockPicker()

	hub.AddView()
	defer hub.RemoveView()

	mirror := hub.WaitMirror(livechat.MirrorWait)
	if mirror == nil {
		writeAPIError(w, http.StatusConflict, "model_unavailable", "no screen to read the model picker from")
		return
	}
	read, write, press := hub.PickerIO(mirror)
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
	footer := livechat.ScreenModel(sess.Agent, read())
	models, cached := hub.CachedModels(footer)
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
		hub.StoreModels(models, footer)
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
	hub.DropModels()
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
	if hub.HasDialog() {
		writeCodexBusy(w)
		return
	}
	if !hub.LockPicker(livechat.PickerLockWait) {
		writeAPIError(w, http.StatusConflict, "busy", "another model request is in progress")
		return
	}
	defer hub.UnlockPicker()

	hub.AddView()
	defer hub.RemoveView()

	mirror := hub.WaitMirror(livechat.MirrorWait)
	if mirror == nil {
		writeAPIError(w, http.StatusConflict, "model_unavailable", "no screen to read the model picker from")
		return
	}
	read, write, press := hub.PickerIO(mirror)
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
	cache := readCodexModelsCache(codexSessionHome(sess, livechat.HomeDir()))
	effort := screen.Effort
	if effort == "" {
		// The footer can be off screen or wrapped; the transcript's turn
		// context still names the session's effort (REQ-WCX-005).
		if meta := hub.Meta(); meta != nil {
			effort = meta.Effort
		}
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
	if hub.HasDialog() {
		writeCodexBusy(w)
		return
	}
	if !hub.LockPicker(livechat.PickerLockWait) {
		writeAPIError(w, http.StatusConflict, "busy", "another model request is in progress")
		return
	}
	defer hub.UnlockPicker()

	hub.AddView()
	defer hub.RemoveView()

	mirror := hub.WaitMirror(livechat.MirrorWait)
	if mirror == nil {
		writeAPIError(w, http.StatusConflict, "model_unavailable", "no screen to read the model picker from")
		return
	}
	read, write, press := hub.PickerIO(mirror)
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
	hub.DropModels()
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
	time.Sleep(livechat.EnterDelay)
	if err := write([]byte("\r")); err != nil {
		return false
	}
	deadline := time.Now().Add(livechat.PickerOpenWait)
	for {
		if _, ok := codexchat.ParseModelPicker(read()); ok {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(livechat.ModePoll)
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
		deadline := time.Now().Add(livechat.PickerCloseWait)
		for {
			_, m := codexchat.ParseModelPicker(read())
			_, e := codexchat.ParseEffortPicker(read())
			if !m && !e {
				return
			}
			if !time.Now().Before(deadline) {
				break
			}
			time.Sleep(livechat.ModePoll)
		}
	}
}

// waitCodexEffortPicker waits for the effort picker the model Enter opened, or
// reports false after PickerOpenWait.
func waitCodexEffortPicker(read func() []string) (codexchat.EffortPicker, bool) {
	deadline := time.Now().Add(livechat.PickerOpenWait)
	for {
		if picker, ok := codexchat.ParseEffortPicker(read()); ok {
			return picker, true
		}
		if !time.Now().Before(deadline) {
			return codexchat.EffortPicker{}, false
		}
		time.Sleep(livechat.ModePoll)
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
func codexModelRows(picker codexchat.ModelPicker, cache []codexCachedModel, effort string) []livechat.Model {
	models := make([]livechat.Model, len(picker.Models))
	for i, row := range picker.Models {
		models[i] = livechat.Model{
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
	return livechat.CodexOwnerHome(home)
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
// "More reasoning…" Enter opened, or reports false after PickerOpenWait.
func waitCodexAdvancedPicker(read func() []string) (codexchat.EffortPicker, bool) {
	deadline := time.Now().Add(livechat.PickerOpenWait)
	for {
		if picker, ok := codexchat.ParseEffortPicker(read()); ok && picker.Advanced {
			return picker, true
		}
		if !time.Now().Before(deadline) {
			return codexchat.EffortPicker{}, false
		}
		time.Sleep(livechat.ModePoll)
	}
}

// waitCodexModelEffort waits until the footer names model and effort, or reports
// false after PickerOpenWait.
func waitCodexModelEffort(read func() []string, model, effort string) bool {
	deadline := time.Now().Add(livechat.PickerOpenWait)
	for {
		screen := codexchat.ParseScreen(read())
		if strings.EqualFold(strings.TrimSpace(screen.Model), strings.TrimSpace(model)) &&
			codexEffortMatch(screen.Effort, effort) {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(livechat.ModePoll)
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

// modelPickerRow is one picker row as probeModelPicker read it.
type modelPickerRow struct {
	Label   string
	Current bool
	Efforts []string
	Effort  string
}

// openModelPicker runs agy's "/model" command and waits for the picker to
// appear. The autocomplete list opens it with Enter, so when it is still
// showing after PickerEnterWait a second Enter is sent once.
func openModelPicker(read func() []string, write func([]byte) error, press func(string) error) bool {
	ctrlU, _ := claudechat.KeyBytes("ctrl+u")
	if err := write(ctrlU); err != nil {
		return false
	}
	if err := write(claudechat.PasteBytes("/model", nil)); err != nil {
		return false
	}
	time.Sleep(livechat.EnterDelay)
	if err := press("enter"); err != nil {
		return false
	}
	start := time.Now()
	deadline := start.Add(livechat.PickerOpenWait)
	resent := false
	for {
		if _, ok := agychat.ParseModelPicker(read()); ok {
			return true
		}
		now := time.Now()
		if !resent && now.Sub(start) >= livechat.PickerEnterWait {
			resent = true
			if err := press("enter"); err != nil {
				return false
			}
		}
		if !now.Before(deadline) {
			return false
		}
		time.Sleep(livechat.ModePoll)
	}
}

// closeModelPicker presses Esc and waits for the picker to go away, so the pane
// is left in its normal state on every path that opened it.
func closeModelPicker(read func() []string, press func(string) error) {
	_ = press("esc")
	deadline := time.Now().Add(livechat.PickerCloseWait)
	for {
		if _, ok := agychat.ParseModelPicker(read()); !ok {
			return
		}
		if !time.Now().Before(deadline) {
			return
		}
		time.Sleep(livechat.ModePoll)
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
func driveModelPicker(read func() []string, press func(string) error, models []livechat.Model, label, effort string) bool {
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
func modelIndex(models []livechat.Model, label string) int {
	for i, model := range models {
		if model.Label == label {
			return i
		}
	}
	return -1
}

// chatModelsFromRows converts probed picker rows to the model route's answer.
func chatModelsFromRows(rows []modelPickerRow) []livechat.Model {
	models := make([]livechat.Model, len(rows))
	for i, row := range rows {
		models[i] = livechat.Model(row)
	}
	return models
}

// pickerList lays a picker's visible rows into their absolute positions, so a
// label can be found by index while only a window is on screen.
func pickerList(picker agychat.ModelPicker) []livechat.Model {
	models := make([]livechat.Model, picker.Total)
	for i, row := range picker.Models {
		abs := picker.Start + i
		if abs < 0 || abs >= len(models) {
			continue
		}
		models[abs] = livechat.Model{Label: row.Label, Current: row.Current}
	}
	return models
}

// waitPickerCursor polls an open picker until its cursor leaves previous, or
// PickerStepWait passes.
func waitPickerCursor(read func() []string, previous int) (agychat.ModelPicker, bool) {
	deadline := time.Now().Add(livechat.PickerStepWait)
	for {
		picker, ok := agychat.ParseModelPicker(read())
		if ok && picker.Cursor != previous {
			return picker, true
		}
		if !time.Now().Before(deadline) {
			return picker, ok
		}
		time.Sleep(livechat.ModePoll)
	}
}

// waitPickerEffort polls an open picker until its slider leaves previous, or
// PickerStepWait passes.
func waitPickerEffort(read func() []string, previous string) (agychat.ModelPicker, bool) {
	deadline := time.Now().Add(livechat.PickerStepWait)
	for {
		picker, ok := agychat.ParseModelPicker(read())
		if ok && picker.Effort != previous {
			return picker, true
		}
		if !time.Now().Before(deadline) {
			return picker, ok
		}
		time.Sleep(livechat.ModePoll)
	}
}

// waitModelSelected waits for the picker to close and the footer to report the
// model, and the effort when one was set. It gives up after PickerCloseWait.
func waitModelSelected(read func() []string, model, effort string) bool {
	deadline := time.Now().Add(livechat.PickerCloseWait)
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
		time.Sleep(livechat.ModePoll)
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
	commands := livechat.Commands(sess.Agent, sess, livechat.HomeDir())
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
	root := chatSessionRoot(sess, livechat.HomeDir())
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
	if conv, found := livechat.Locate(sess.Agent, sess, home); found && conv.Cwd != "" {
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
	tr := s.chats.Transcript(r.PathValue("id"), sess, livechat.HomeDir())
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
	home := livechat.HomeDir()
	agent, found, err := s.chats.ReadAgent(r.PathValue("id"), sess, home, agentID)
	if err != nil {
		s.writeWorkbenchError(w, "workbench chat agent", err)
		return
	}
	if !found {
		writeAPIError(w, http.StatusNotFound, "not_found", "the agent was not found")
		return
	}
	writeJSON(w, http.StatusOK, chatAgentBody{
		AgentID:     agent.AgentID,
		AgentType:   agent.AgentType,
		Description: agent.Description,
		Model:       agent.Model,
		Finished:    agent.Finished,
		Steps:       agent.Steps,
		Items:       agent.Items,
	})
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

// getChatHub returns the session's hub, building and starting it on first use.
func (s *Server) getChatHub(id string) *livechat.Hub {
	return s.chats.Get(id)
}

// lookupChatHub returns the running hub of a session, or nil.
func (s *Server) lookupChatHub(id string) *livechat.Hub {
	return s.chats.Lookup(id)
}

// stopChatHubs stops every hub, for server shutdown and test teardown.
func (s *Server) stopChatHubs() {
	s.chats.StopAll()
}
