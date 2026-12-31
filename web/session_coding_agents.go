package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/agentcontrol"
)

// codingAgentsPollInterval is the shortest gap between two coding_agents
// events of one chat: at most 4 times per second (API-WBA-008).
const codingAgentsPollInterval = 250 * time.Millisecond

// codingAgentAnswerBody is the JSON body of API-WBA-006.
type codingAgentAnswerBody struct {
	AskID  string `json:"ask_id"`
	Option string `json:"option"`
	Text   string `json:"text"`
}

// SetAgentControl installs the coding agent service of spec 101. Routes and
// events answer 503 workbench_unavailable while it is nil.
func (s *Server) SetAgentControl(svc *agentcontrol.Service) {
	s.agentControlMu.Lock()
	s.agentControl = svc
	s.agentControlMu.Unlock()
}

func (s *Server) codingAgentService() *agentcontrol.Service {
	s.agentControlMu.RLock()
	defer s.agentControlMu.RUnlock()
	return s.agentControl
}

func (s *Server) codingAgentServiceOrError(w http.ResponseWriter) *agentcontrol.Service {
	svc := s.codingAgentService()
	if svc == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "workbench_unavailable", "the workbench agent service is not available")
		return nil
	}
	return svc
}

func (s *Server) registerSessionCodingAgentRoutes() {
	s.Handle("GET /v1/sessions/{id}/coding-agents", http.HandlerFunc(s.handleCodingAgentsList))
	s.Handle("GET /v1/sessions/{id}/coding-agents/{agent}", http.HandlerFunc(s.handleCodingAgentGet))
	s.Handle("POST /v1/sessions/{id}/coding-agents/{agent}/answer", http.HandlerFunc(s.handleCodingAgentAnswer))
	s.Handle("POST /v1/sessions/{id}/coding-agents/{agent}/stop", http.HandlerFunc(s.handleCodingAgentStop))
	s.Handle("POST /v1/sessions/{id}/coding-agents/{agent}/resume", http.HandlerFunc(s.handleCodingAgentResume))
}

// codingAgentChat resolves a chat for the coding agent routes. An unknown chat
// is 404 not_found (API-WBA-004).
func (s *Server) codingAgentChat(w http.ResponseWriter, r *http.Request) (core.SessionInfo, bool) {
	id := r.PathValue("id")
	if strings.TrimSpace(id) == "" {
		writeAPIError(w, http.StatusNotFound, "not_found", "chat not found")
		return core.SessionInfo{}, false
	}
	if s.backend == nil {
		writeAPIError(w, http.StatusNotFound, "not_found", "chat not found")
		return core.SessionInfo{}, false
	}
	sess, err := s.backend.Session(r.Context(), id)
	if err != nil {
		if errors.Is(err, ErrSessionNotFound) {
			writeAPIError(w, http.StatusNotFound, "not_found", "chat not found")
			return core.SessionInfo{}, false
		}
		s.writeBackendError(w, "coding agent chat", err)
		return core.SessionInfo{}, false
	}
	return sess.SessionInfo, true
}

func codingAgentOwnerCaller(info core.SessionInfo) agentcontrol.Caller {
	return agentcontrol.Caller{Owner: true, Agent: info.Agent, Chat: info.ID}
}

// handleCodingAgentsList serves GET /v1/sessions/{id}/coding-agents
// (API-WBA-004).
func (s *Server) handleCodingAgentsList(w http.ResponseWriter, r *http.Request) {
	svc := s.codingAgentServiceOrError(w)
	if svc == nil {
		return
	}
	info, ok := s.codingAgentChat(w, r)
	if !ok {
		return
	}
	result, err := svc.List(r.Context(), codingAgentOwnerCaller(info))
	if err != nil {
		s.writeCodingAgentError(w, "list coding agents", err)
		return
	}
	if result.Items == nil {
		result.Items = []agentcontrol.Item{}
	}
	if !s.controlAllowed(r) {
		result.CanControl = false
	}
	writeJSON(w, http.StatusOK, result)
}

// handleCodingAgentGet serves GET /v1/sessions/{id}/coding-agents/{agent}
// (API-WBA-005).
func (s *Server) handleCodingAgentGet(w http.ResponseWriter, r *http.Request) {
	svc := s.codingAgentServiceOrError(w)
	if svc == nil {
		return
	}
	info, ok := s.codingAgentChat(w, r)
	if !ok {
		return
	}
	detail, err := svc.Read(r.Context(), codingAgentOwnerCaller(info), r.PathValue("agent"), 20)
	if err != nil {
		s.writeCodingAgentError(w, "read coding agent", err)
		return
	}
	// The contract answer is the item with assignment and log; the screen
	// lines are for the tool's read action.
	detail.Messages = nil
	if detail.Log == nil {
		detail.Log = []agentcontrol.AnswerEntry{}
	}
	writeJSON(w, http.StatusOK, detail)
}

// handleCodingAgentAnswer serves POST …/{agent}/answer (API-WBA-006).
func (s *Server) handleCodingAgentAnswer(w http.ResponseWriter, r *http.Request) {
	if !s.controlAllowed(r) {
		refuseControlLocked(w)
		return
	}
	svc := s.codingAgentServiceOrError(w)
	if svc == nil {
		return
	}
	info, ok := s.codingAgentChat(w, r)
	if !ok {
		return
	}
	var body codingAgentAnswerBody
	if !decodeJSONObject(w, r, 64<<10, &body) {
		return
	}
	result, err := svc.Answer(r.Context(), codingAgentOwnerCaller(info), r.PathValue("agent"), agentcontrol.AnswerInput{
		AskID: body.AskID, Option: body.Option, Text: body.Text,
	})
	if err != nil {
		s.writeCodingAgentError(w, "answer coding agent", err)
		return
	}
	writeJSON(w, http.StatusOK, result.Item)
}

// handleCodingAgentStop serves POST …/{agent}/stop (API-WBA-007).
func (s *Server) handleCodingAgentStop(w http.ResponseWriter, r *http.Request) {
	if !s.controlAllowed(r) {
		refuseControlLocked(w)
		return
	}
	svc := s.codingAgentServiceOrError(w)
	if svc == nil {
		return
	}
	info, ok := s.codingAgentChat(w, r)
	if !ok {
		return
	}
	result, err := svc.Stop(r.Context(), codingAgentOwnerCaller(info), r.PathValue("agent"))
	if err != nil {
		s.writeCodingAgentError(w, "stop coding agent", err)
		return
	}
	writeJSON(w, http.StatusOK, result.Item)
}

// handleCodingAgentResume serves POST …/{agent}/resume (API-WBA-007).
func (s *Server) handleCodingAgentResume(w http.ResponseWriter, r *http.Request) {
	if !s.controlAllowed(r) {
		refuseControlLocked(w)
		return
	}
	svc := s.codingAgentServiceOrError(w)
	if svc == nil {
		return
	}
	info, ok := s.codingAgentChat(w, r)
	if !ok {
		return
	}
	result, err := svc.Resume(r.Context(), codingAgentOwnerCaller(info), r.PathValue("agent"))
	if err != nil {
		s.writeCodingAgentError(w, "resume coding agent", err)
		return
	}
	writeJSON(w, http.StatusOK, result.Item)
}

// writeCodingAgentError maps a service refusal to the HTTP contract
// (API-WBA-004, 006, 007).
func (s *Server) writeCodingAgentError(w http.ResponseWriter, operation string, err error) {
	code := agentcontrol.RefusalCode(err)
	if code == "" {
		s.logger.Error("web: "+operation, "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	status := http.StatusConflict
	switch code {
	case agentcontrol.CodeNotFound:
		status = http.StatusNotFound
	case agentcontrol.CodeControlLocked:
		status = http.StatusForbidden
	case agentcontrol.CodeWorkbenchUnavailable:
		status = http.StatusServiceUnavailable
	case agentcontrol.CodeInvalidRequest:
		status = http.StatusBadRequest
	}
	message := err.Error()
	if code == agentcontrol.CodeControlLocked {
		message = controlLockedMessage
	}
	writeAPIError(w, status, code, message)
}

// noteOwnerMessage saves the device control state and the owner message for a
// chat (design Remote lock, REQ-WBA-050, REQ-WBA-051). A locked message also
// locks a turn that is already running, because the tool checks the chat at
// each call.
func (s *Server) noteOwnerMessage(r *http.Request, sessionID string) {
	svc := s.codingAgentService()
	if svc == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	locked := !s.controlAllowed(r)
	if err := svc.SetLocked(sessionID, locked); err != nil {
		s.logger.Warn("web: save workbench control lock", "session", sessionID, "error", err)
	}
	if err := svc.OwnerWrote(sessionID); err != nil {
		s.logger.Warn("web: reset workbench wake counter", "session", sessionID, "error", err)
	}
}

// controlAllowedContext is controlAllowed over a context, for the event
// stream, which keeps the request context of its subscription.
func (s *Server) controlAllowedContext(ctx context.Context) bool {
	if _, ok := peerFromContext(ctx); ok {
		return true
	}
	if _, ok := remoteFromContext(ctx); !ok {
		return true
	}
	switch s.remoteConfig().Terminal {
	case core.WebRemoteTerminalFull:
		return true
	case core.WebRemoteTerminalConfirm:
		sess, ok := sessionFromContext(ctx)
		return ok && !sess.controlUntil.IsZero() && s.nowTime().Before(sess.controlUntil)
	default:
		return false
	}
}

// pumpWSCodingAgents streams the API-WBA-004 body of a chat on the
// coding_agents:<chat id> topic (API-WBA-008). A reconnecting client gets the
// current body first, then changes at most four times per second.
func (s *Server) pumpWSCodingAgents(ctx context.Context, id, topic, chatID string, send eventWSSendFn) {
	svc := s.codingAgentService()
	if svc == nil {
		send(id, topic, "error", map[string]string{"message": "coding agents unavailable"})
		return
	}
	if s.backend == nil {
		send(id, topic, "error", map[string]string{"message": "chat not found"})
		return
	}
	sess, err := s.backend.Session(ctx, chatID)
	if err != nil {
		send(id, topic, "error", map[string]string{"message": "chat not found"})
		return
	}
	caller := codingAgentOwnerCaller(sess.SessionInfo)
	send(id, topic, "ready", struct{}{})

	var last string
	emit := func() bool {
		result, err := svc.List(ctx, caller)
		if err != nil {
			send(id, topic, "error", map[string]string{"message": err.Error()})
			return false
		}
		if result.Items == nil {
			result.Items = []agentcontrol.Item{}
		}
		if !s.controlAllowedContext(ctx) {
			result.CanControl = false
		}
		raw, err := json.Marshal(result)
		if err != nil {
			return true
		}
		if string(raw) == last {
			return true
		}
		last = string(raw)
		return send(id, topic, "coding_agents", json.RawMessage(raw))
	}
	if !emit() {
		return
	}
	ticker := time.NewTicker(codingAgentsPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.stopping():
			send(id, topic, "shutdown", struct{}{})
			return
		case <-ticker.C:
			if !emit() {
				return
			}
		}
	}
}
