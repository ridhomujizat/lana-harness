package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/orchestration"
)

const (
	orchestrationBodyLimit               = 1 << 20
	localOrchestrationPromptPath         = "/v1/local/workbench/orchestration/prompt"
	localOrchestrationChoicesPath        = "/v1/local/workbench/orchestration/choices"
	localOrchestrationActivatePath       = "/v1/local/workbench/orchestration/activate"
	localOrchestrationTaskPath           = "/v1/local/workbench/orchestration/tasks/{task}"
	localOrchestrationTaskActionPath     = "/v1/local/workbench/orchestration/tasks/{task}/actions"
	localOrchestrationTaskReportStepPath = "/v1/local/workbench/orchestration/tasks/{task}/report-step"
	localOrchestrationTaskAnswerPath     = "/v1/local/workbench/orchestration/tasks/{task}/answer"
	localOrchestrationSettingsPath       = "/v1/local/workbench/orchestration/settings"
)

// panePromptRecord is a trusted owner prompt recorded by the pane-bound
// UserPromptSubmit hook via X-Lana-Local-Secret (Spec 99 REQ-OR-31).
type panePromptRecord struct {
	SessionID         string    `json:"session_id"`
	ProviderSessionID string    `json:"provider_session_id,omitempty"`
	TurnID            string    `json:"turn_id"`
	Prompt            string    `json:"prompt"`
	RecordedAt        time.Time `json:"recorded_at"`
}

type workbenchPromptStore struct {
	path    string
	once    sync.Once
	mu      sync.Mutex
	prompts map[string]panePromptRecord
}

func newWorkbenchPromptStore(home string) *workbenchPromptStore {
	st := &workbenchPromptStore{}
	if home != "" {
		st.path = filepath.Join(home, "workbench", "pane-prompts.json")
	}
	return st
}

func (st *workbenchPromptStore) load() {
	if st == nil {
		return
	}
	st.once.Do(func() {
		st.prompts = map[string]panePromptRecord{}
		if st.path == "" {
			return
		}
		data, err := os.ReadFile(st.path)
		if err != nil {
			return
		}
		var saved map[string]panePromptRecord
		if json.Unmarshal(data, &saved) == nil {
			for k, v := range saved {
				st.prompts[k] = v
			}
		}
	})
}

func (st *workbenchPromptStore) record(rec panePromptRecord) error {
	if st == nil {
		return nil
	}
	st.load()
	st.mu.Lock()
	defer st.mu.Unlock()
	st.prompts[rec.SessionID] = rec
	if st.path == "" {
		return nil
	}
	data, err := json.Marshal(st.prompts)
	if err != nil {
		return err
	}
	dir := filepath.Dir(st.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "pane-prompts-*.json")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	return os.Rename(name, st.path)
}

func (st *workbenchPromptStore) latest(sessionID string) (panePromptRecord, bool) {
	if st == nil {
		return panePromptRecord{}, false
	}
	st.load()
	st.mu.Lock()
	defer st.mu.Unlock()
	rec, ok := st.prompts[sessionID]
	return rec, ok
}

// SetOrchestration installs the Spec 99 orchestration service on the server.
func (s *Server) SetOrchestration(svc *orchestration.Service) {
	s.orchestrationMu.Lock()
	defer s.orchestrationMu.Unlock()
	s.orchestration = svc
}

func (s *Server) orchestrationBackend() *orchestration.Service {
	s.orchestrationMu.RLock()
	defer s.orchestrationMu.RUnlock()
	return s.orchestration
}

func (s *Server) orchestrationOrError(w http.ResponseWriter) *orchestration.Service {
	svc := s.orchestrationBackend()
	if svc == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "orchestration_unavailable", "orchestration service is not available")
		return nil
	}
	return svc
}

// registerOrchestrationRoutes installs the Spec 99 HTTP API under both exact
// spec bases (/v1/projects/{id} and /v1/workbench/spaces/{space_id}) behind
// s.Handle (Host, Origin, cookie, CSRF and peer auth middleware).
func (s *Server) registerOrchestrationRoutes() {
	// Project-only board endpoints.
	const projBase = "/v1/projects/{id}"
	s.Handle("GET "+projBase+"/boards", http.HandlerFunc(s.handleOrchListBoards))
	s.Handle("POST "+projBase+"/boards", http.HandlerFunc(s.handleOrchCreateBoard))
	s.Handle("POST "+projBase+"/boards/import", http.HandlerFunc(s.handleOrchImportBoard))
	s.Handle("GET "+projBase+"/boards/{board}", http.HandlerFunc(s.handleOrchGetBoard))
	s.Handle("GET "+projBase+"/boards/{board}/versions/{version}", http.HandlerFunc(s.handleOrchGetBoardVersion))
	s.Handle("POST "+projBase+"/boards/{board}/preview", http.HandlerFunc(s.handleOrchPreviewBoardEdit))
	s.Handle("POST "+projBase+"/boards/{board}/apply", http.HandlerFunc(s.handleOrchApplyBoardEdit))
	s.Handle("POST "+projBase+"/boards/{board}/export", http.HandlerFunc(s.handleOrchExportBoard))

	// Shared task, event, settings, choices, preview and trigger endpoints
	// mounted on BOTH project and standalone Workbench bases.
	for _, entry := range []struct {
		base  string
		scope func(*http.Request) orchestration.Scope
	}{
		{
			base: projBase,
			scope: func(r *http.Request) orchestration.Scope {
				return orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: r.PathValue("id")}
			},
		},
		{
			base: "/v1/workbench/spaces/{space_id}",
			scope: func(r *http.Request) orchestration.Scope {
				return orchestration.Scope{Kind: orchestration.ScopeWorkbench, SpaceID: r.PathValue("space_id")}
			},
		},
	} {
		resolveScope := entry.scope
		s.Handle("GET "+entry.base+"/tasks/{task}/evidence/{evidence}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.handleOrchEvidence(w, r, resolveScope(r))
		}))
		s.Handle("GET "+entry.base+"/tasks/{task}/artifacts/{artifact}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.handleOrchArtifact(w, r, resolveScope(r))
		}))
		s.Handle("GET "+entry.base+"/tasks/{task}/attempts/{attempt}/output", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.handleOrchAttemptOutput(w, r, resolveScope(r))
		}))
		s.Handle("GET "+entry.base+"/tasks", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.handleOrchListTasks(w, r, resolveScope(r))
		}))
		s.Handle("POST "+entry.base+"/tasks", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.handleOrchCreateTask(w, r, resolveScope(r))
		}))
		s.Handle("GET "+entry.base+"/tasks/events", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.handleOrchListEvents(w, r, resolveScope(r))
		}))
		s.Handle("POST "+entry.base+"/tasks/activate", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.handleOrchActivateTask(w, r, resolveScope(r))
		}))
		s.Handle("GET "+entry.base+"/tasks/{task}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.handleOrchGetTask(w, r, resolveScope(r))
		}))
		s.Handle("POST "+entry.base+"/tasks/{task}/preview", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.handleOrchPreviewTaskAction(w, r, resolveScope(r))
		}))
		s.Handle("POST "+entry.base+"/tasks/{task}/actions", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.handleOrchTaskAction(w, r, resolveScope(r))
		}))
		s.Handle("POST "+entry.base+"/tasks/{task}/decisions", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.handleOrchTaskDecision(w, r, resolveScope(r))
		}))
		s.Handle("POST "+entry.base+"/tasks/{task}/reconcile", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.handleOrchReconcileTask(w, r, resolveScope(r))
		}))
		s.Handle("GET "+entry.base+"/orchestration/settings", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.handleOrchGetSettings(w, r, resolveScope(r))
		}))
		s.Handle("PATCH "+entry.base+"/orchestration/settings", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.handleOrchPatchSettings(w, r, resolveScope(r))
		}))
		s.Handle("GET "+entry.base+"/orchestration/choices", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.handleOrchListChoices(w, r, resolveScope(r))
		}))
		s.Handle("POST "+entry.base+"/orchestration/assignment-preview", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.handleOrchAssignmentPreview(w, r, resolveScope(r))
		}))
		s.Handle("GET "+entry.base+"/orchestration/triggers", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.handleOrchListTriggers(w, r, resolveScope(r))
		}))
		s.Handle("POST "+entry.base+"/orchestration/triggers", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.handleOrchCreateTrigger(w, r, resolveScope(r))
		}))
		s.Handle("POST "+entry.base+"/orchestration/triggers/{trigger}/fire", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.handleOrchFireTrigger(w, r, resolveScope(r))
		}))
		s.Handle("DELETE "+entry.base+"/orchestration/triggers/{trigger}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.handleOrchDeleteTrigger(w, r, resolveScope(r))
		}))
		s.Handle("GET "+entry.base+"/orchestration/profiles/markdown", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.handleOrchExportMarkdown(w, r, resolveScope(r))
		}))
	}
}

func (s *Server) orchestrationActor(r *http.Request) string {
	if sess, ok := sessionFromContext(r.Context()); ok {
		if sess.login != "" {
			return "owner:" + sess.login
		}
		return "owner"
	}
	if peer, ok := peerFromContext(r.Context()); ok && peer.ID != "" {
		return "peer:" + peer.ID
	}
	return "owner"
}

func (s *Server) writeOrchError(w http.ResponseWriter, operation string, err error) {
	status := http.StatusInternalServerError
	code := "internal_error"
	msg := err.Error()
	var details []map[string]any

	var ce *orchestration.CodedError
	if errors.As(err, &ce) {
		if ce.Code != "" {
			code = ce.Code
		}
		if ce.Message != "" {
			msg = ce.Message
		}
		if len(ce.Details) > 0 {
			details = []map[string]any{ce.Details}
		}
	}

	switch {
	case errors.Is(err, orchestration.ErrForbidden), errors.Is(err, orchestration.ErrPermissionDenied):
		status = http.StatusForbidden
		if code == "internal_error" {
			code = "forbidden"
		}
	case errors.Is(err, orchestration.ErrNotFound):
		status = http.StatusNotFound
		if code == "internal_error" {
			code = "not_found"
		}
	case errors.Is(err, orchestration.ErrStaleRevision),
		errors.Is(err, orchestration.ErrStalePreview),
		errors.Is(err, orchestration.ErrCommandConflict),
		errors.Is(err, orchestration.ErrGatePending),
		errors.Is(err, orchestration.ErrControlConflict),
		errors.Is(err, orchestration.ErrActiveTasksExist),
		errors.Is(err, orchestration.ErrAlreadyResolved),
		errors.Is(err, orchestration.ErrStaleGeneration),
		errors.Is(err, orchestration.ErrDeviceOffline):
		status = http.StatusConflict
		if code == "internal_error" {
			code = "conflict"
		}
	case errors.Is(err, orchestration.ErrInvalidGraph),
		errors.Is(err, orchestration.ErrCycleDetected),
		errors.Is(err, orchestration.ErrInvalidPolicy),
		errors.Is(err, orchestration.ErrIncompatibleChoice),
		errors.Is(err, orchestration.ErrCrossScope),
		errors.Is(err, orchestration.ErrRecursiveTrigger),
		errors.Is(err, orchestration.ErrBoardOnlyProject):
		status = http.StatusUnprocessableEntity
		if code == "internal_error" {
			code = "validation_failed"
		}
	case errors.Is(err, orchestration.ErrInvalidInput):
		status = http.StatusBadRequest
		if code == "internal_error" {
			code = "invalid_request"
		}
	default:
		s.logger.Error("web: "+operation, "error", err)
		msg = "internal server error"
	}
	writeAPIErrorDetails(w, status, code, msg, details)
}

func decodeFlexibleJSON(w http.ResponseWriter, r *http.Request, limit int64, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	if err := dec.Decode(dst); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "invalid JSON request body")
		return false
	}
	// HTTP authority comes from the authenticated actor alone.
	switch req := dst.(type) {
	case *orchestration.TaskActionRequest:
		req.CallerPermissions = nil
	case *orchestration.SettingsPatch:
		req.CallerPermissions = nil
	}
	return true
}

// --- Project Board handlers ---

func (s *Server) handleOrchListBoards(w http.ResponseWriter, r *http.Request) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	boards, err := svc.ListBoards(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeOrchError(w, "list boards", err)
		return
	}
	if boards == nil {
		boards = []orchestration.Board{}
	}
	writeJSON(w, http.StatusOK, struct {
		Boards []orchestration.Board `json:"boards"`
	}{Boards: boards})
}

func (s *Server) handleOrchCreateBoard(w http.ResponseWriter, r *http.Request) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	var req orchestration.CreateBoardRequest
	if !decodeFlexibleJSON(w, r, orchestrationBodyLimit, &req) {
		return
	}
	board, err := svc.CreateBoard(r.Context(), r.PathValue("id"), s.orchestrationActor(r), req)
	if err != nil {
		s.writeOrchError(w, "create board", err)
		return
	}
	writeJSON(w, http.StatusCreated, board)
}

func (s *Server) handleOrchGetBoard(w http.ResponseWriter, r *http.Request) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	board, err := svc.GetBoard(r.Context(), r.PathValue("id"), r.PathValue("board"))
	if err != nil {
		s.writeOrchError(w, "get board", err)
		return
	}
	writeJSON(w, http.StatusOK, board)
}

func (s *Server) handleOrchGetBoardVersion(w http.ResponseWriter, r *http.Request) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	ver, err := strconv.Atoi(r.PathValue("version"))
	if err != nil || ver <= 0 {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "version must be a positive integer")
		return
	}
	bv, err := svc.GetBoardVersion(r.Context(), r.PathValue("id"), r.PathValue("board"), ver)
	if err != nil {
		s.writeOrchError(w, "get board version", err)
		return
	}
	writeJSON(w, http.StatusOK, bv)
}

func (s *Server) handleOrchPreviewBoardEdit(w http.ResponseWriter, r *http.Request) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	var req orchestration.BoardEditRequest
	if !decodeFlexibleJSON(w, r, orchestrationBodyLimit, &req) {
		return
	}
	prev, err := svc.PreviewBoardEdit(r.Context(), r.PathValue("id"), r.PathValue("board"), s.orchestrationActor(r), req)
	if err != nil {
		s.writeOrchError(w, "preview board edit", err)
		return
	}
	writeJSON(w, http.StatusOK, prev)
}

func (s *Server) handleOrchApplyBoardEdit(w http.ResponseWriter, r *http.Request) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	var req orchestration.BoardEditRequest
	if !decodeFlexibleJSON(w, r, orchestrationBodyLimit, &req) {
		return
	}
	board, err := svc.ApplyBoardEdit(r.Context(), r.PathValue("id"), r.PathValue("board"), s.orchestrationActor(r), req)
	if err != nil {
		s.writeOrchError(w, "apply board edit", err)
		return
	}
	writeJSON(w, http.StatusOK, board)
}

func (s *Server) handleOrchExportBoard(w http.ResponseWriter, r *http.Request) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	tpl, err := svc.ExportBoard(r.Context(), r.PathValue("id"), r.PathValue("board"))
	if err != nil {
		s.writeOrchError(w, "export board", err)
		return
	}
	writeJSON(w, http.StatusOK, tpl)
}

func (s *Server) handleOrchImportBoard(w http.ResponseWriter, r *http.Request) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	var req orchestration.ImportBoardRequest
	if !decodeFlexibleJSON(w, r, orchestrationBodyLimit, &req) {
		return
	}
	res, err := svc.ImportBoard(r.Context(), r.PathValue("id"), s.orchestrationActor(r), req)
	if err != nil {
		s.writeOrchError(w, "import board", err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

// --- Shared Task, Event, Settings, Choices & Trigger handlers ---

func (s *Server) handleOrchListTasks(w http.ResponseWriter, r *http.Request, scope orchestration.Scope) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	q := r.URL.Query()
	filter := orchestration.ListTasksFilter{
		BoardID:         q.Get("board_id"),
		State:           q.Get("state"),
		ParentTaskID:    q.Get("parent"),
		IncludeCanceled: q.Get("include_canceled") == "1" || q.Get("include_canceled") == "true",
		ShowChildren:    q.Get("show_children") == "1" || q.Get("show_children") == "true",
	}
	if filter.ParentTaskID == "" {
		filter.ParentTaskID = q.Get("parent_task_id")
	}
	tasks, cursor, err := svc.ListTasks(r.Context(), scope, filter)
	if err != nil {
		s.writeOrchError(w, "list tasks", err)
		return
	}
	if tasks == nil {
		tasks = []orchestration.Task{}
	}
	writeJSON(w, http.StatusOK, struct {
		Tasks  []orchestration.Task `json:"tasks"`
		Cursor int64                `json:"cursor"`
	}{Tasks: tasks, Cursor: cursor})
}

func (s *Server) handleOrchCreateTask(w http.ResponseWriter, r *http.Request, scope orchestration.Scope) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	var req orchestration.CreateTaskRequest
	if !decodeFlexibleJSON(w, r, orchestrationBodyLimit, &req) {
		return
	}
	// Never trust client-injected workspace paths; always resolve server-side.
	req.Workspace = ""
	workspace, ok := s.resolveServerSideTaskScope(w, r.Context(), scope, req.SourceSessionID)
	if !ok {
		return
	}
	req.Workspace = workspace
	// Without a conversation behind it, nobody has planned this task yet.
	req.DraftPlan = req.SourceSessionID == ""
	task, err := svc.CreateTask(r.Context(), scope, s.orchestrationActor(r), req)
	if err != nil {
		s.writeOrchError(w, "create task", err)
		return
	}
	writeJSON(w, http.StatusCreated, task)
}

func (s *Server) handleOrchGetTask(w http.ResponseWriter, r *http.Request, scope orchestration.Scope) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	task, err := svc.GetTask(r.Context(), scope, r.PathValue("task"))
	if err != nil {
		s.writeOrchError(w, "get task", err)
		return
	}
	writeJSON(w, http.StatusOK, task)
}

func (s *Server) handleOrchPreviewTaskAction(w http.ResponseWriter, r *http.Request, scope orchestration.Scope) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	var req orchestration.TaskActionRequest
	if !decodeFlexibleJSON(w, r, orchestrationBodyLimit, &req) {
		return
	}
	prev, err := svc.PreviewTaskAction(r.Context(), scope, r.PathValue("task"), s.orchestrationActor(r), req)
	if err != nil {
		s.writeOrchError(w, "preview task action", err)
		return
	}
	writeJSON(w, http.StatusOK, prev)
}

func (s *Server) handleOrchTaskAction(w http.ResponseWriter, r *http.Request, scope orchestration.Scope) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	var req orchestration.TaskActionRequest
	if !decodeFlexibleJSON(w, r, orchestrationBodyLimit, &req) {
		return
	}
	task, err := svc.PerformTaskAction(r.Context(), scope, r.PathValue("task"), s.orchestrationActor(r), req)
	if err != nil {
		s.writeOrchError(w, "task action", err)
		return
	}
	writeJSON(w, http.StatusOK, task)
}

func (s *Server) handleOrchTaskDecision(w http.ResponseWriter, r *http.Request, scope orchestration.Scope) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	var req orchestration.ResolveDecisionRequest
	if !decodeFlexibleJSON(w, r, orchestrationBodyLimit, &req) {
		return
	}
	task, err := svc.ResolveDecision(r.Context(), scope, r.PathValue("task"), s.orchestrationActor(r), req)
	if err != nil {
		s.writeOrchError(w, "resolve task decision", err)
		return
	}
	writeJSON(w, http.StatusOK, task)
}

func (s *Server) handleOrchReconcileTask(w http.ResponseWriter, r *http.Request, scope orchestration.Scope) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	var body struct {
		AttemptID string `json:"attempt_id"`
	}
	if !decodeFlexibleJSON(w, r, 16<<10, &body) {
		return
	}
	task, err := svc.ReconcileRemoteAttempt(r.Context(), scope, r.PathValue("task"), body.AttemptID)
	if err != nil {
		s.writeOrchError(w, "reconcile remote attempt", err)
		return
	}
	writeJSON(w, http.StatusOK, task)
}

func (s *Server) handleOrchActivateTask(w http.ResponseWriter, r *http.Request, scope orchestration.Scope) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	var req orchestration.ActivationRequest
	if !decodeFlexibleJSON(w, r, orchestrationBodyLimit, &req) {
		return
	}
	// Always bind scope and workspace server-side; ignore client-injected paths.
	req.Scope = scope
	req.Actor = s.orchestrationActor(r)
	req.Workspace = ""
	if scope.Kind == orchestration.ScopeWorkbench {
		req.BoardID = ""
	}
	workspace, ok := s.resolveServerSideTaskScope(w, r.Context(), scope, req.SourceSessionID)
	if !ok {
		return
	}
	req.Workspace = workspace
	receipt, err := svc.ActivateFromSession(r.Context(), req)
	if err != nil {
		s.writeOrchError(w, "activate task", err)
		return
	}
	writeJSON(w, http.StatusOK, receipt)
}

func (s *Server) handleOrchListEvents(w http.ResponseWriter, r *http.Request, scope orchestration.Scope) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	var after int64
	if raw := strings.TrimSpace(r.URL.Query().Get("after")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "after must be a non-negative integer cursor")
			return
		}
		after = v
	}
	limit := 200
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 && v <= 1000 {
			limit = v
		}
	}
	events, cursor, expired, err := svc.ListEvents(r.Context(), scope, after, limit)
	if err != nil {
		s.writeOrchError(w, "list task events", err)
		return
	}
	if events == nil {
		events = []orchestration.Event{}
	}
	writeJSON(w, http.StatusOK, struct {
		Events         []orchestration.Event `json:"events"`
		Cursor         int64                 `json:"cursor"`
		Expired        bool                  `json:"expired,omitempty"`
		ResyncRequired bool                  `json:"resync_required,omitempty"`
	}{
		Events:         events,
		Cursor:         cursor,
		Expired:        expired,
		ResyncRequired: expired,
	})
}

func (s *Server) handleOrchGetSettings(w http.ResponseWriter, r *http.Request, scope orchestration.Scope) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	settings, err := svc.GetSettings(r.Context(), scope)
	if err != nil {
		s.writeOrchError(w, "get orchestration settings", err)
		return
	}
	writeJSON(w, http.StatusOK, settings)
}

func (s *Server) handleOrchPatchSettings(w http.ResponseWriter, r *http.Request, scope orchestration.Scope) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	var patch orchestration.SettingsPatch
	if !decodeFlexibleJSON(w, r, orchestrationBodyLimit, &patch) {
		return
	}
	updated, err := svc.PatchSettings(r.Context(), scope, s.orchestrationActor(r), patch)
	if err != nil {
		s.writeOrchError(w, "patch orchestration settings", err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleOrchListChoices(w http.ResponseWriter, r *http.Request, scope orchestration.Scope) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	q := r.URL.Query()
	choices, err := svc.ListChoices(r.Context(), scope, q.Get("role"), q.Get("device"))
	if err != nil {
		s.writeOrchError(w, "list orchestration choices", err)
		return
	}
	if choices == nil {
		choices = []orchestration.ChoiceCatalogItem{}
	}
	writeJSON(w, http.StatusOK, struct {
		Choices []orchestration.ChoiceCatalogItem `json:"choices"`
		Laptops []orchestration.Laptop            `json:"laptops"`
	}{Choices: choices, Laptops: svc.Laptops(r.Context())})
}

func (s *Server) handleOrchAssignmentPreview(w http.ResponseWriter, r *http.Request, scope orchestration.Scope) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	var req orchestration.AssignmentPreviewRequest
	if !decodeFlexibleJSON(w, r, orchestrationBodyLimit, &req) {
		return
	}
	res, err := svc.PreviewAssignment(r.Context(), scope, req)
	if err != nil {
		s.writeOrchError(w, "preview assignment", err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleOrchListTriggers(w http.ResponseWriter, r *http.Request, scope orchestration.Scope) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	triggers, err := svc.ListTriggers(r.Context(), scope)
	if err != nil {
		s.writeOrchError(w, "list triggers", err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Triggers []orchestration.Trigger `json:"triggers"`
	}{Triggers: triggers})
}

func (s *Server) handleOrchCreateTrigger(w http.ResponseWriter, r *http.Request, scope orchestration.Scope) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	var trig orchestration.Trigger
	if !decodeFlexibleJSON(w, r, orchestrationBodyLimit, &trig) {
		return
	}
	created, err := svc.CreateTrigger(r.Context(), scope, trig)
	if err != nil {
		s.writeOrchError(w, "create trigger", err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (s *Server) handleOrchFireTrigger(w http.ResponseWriter, r *http.Request, scope orchestration.Scope) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	var req orchestration.FireTriggerRequest
	if r.Body != nil && r.ContentLength != 0 {
		if !decodeFlexibleJSON(w, r, orchestrationBodyLimit, &req) {
			return
		}
	}
	if req.Actor == "" {
		req.Actor = s.orchestrationActor(r)
	}
	task, _, err := svc.FireTrigger(r.Context(), scope, r.PathValue("trigger"), req)
	if err != nil {
		s.writeOrchError(w, "fire trigger", err)
		return
	}
	writeJSON(w, http.StatusOK, task)
}

func (s *Server) handleOrchDeleteTrigger(w http.ResponseWriter, r *http.Request, scope orchestration.Scope) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	if err := svc.DeleteTrigger(r.Context(), scope, r.PathValue("trigger")); err != nil {
		s.writeOrchError(w, "delete trigger", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleOrchExportMarkdown(w http.ResponseWriter, r *http.Request, scope orchestration.Scope) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	settings, err := svc.GetSettings(r.Context(), scope)
	if err != nil {
		s.writeOrchError(w, "export profile markdown", err)
		return
	}
	profileID := strings.TrimSpace(r.URL.Query().Get("profile_id"))
	sanitize := r.URL.Query().Get("sanitize") == "1" || r.URL.Query().Get("sanitize") == "true"
	var chosen *orchestration.Profile
	for i := range settings.Profiles {
		if profileID == "" || settings.Profiles[i].ID == profileID {
			chosen = &settings.Profiles[i]
			break
		}
	}
	if chosen == nil {
		p := orchestration.Profile{
			ID:       settings.Coordinator,
			Name:     settings.Coordinator,
			Executor: settings.Coordinator,
		}
		chosen = &p
	}
	md, err := orchestration.ExportProfileMarkdown(*chosen, sanitize)
	if err != nil {
		s.writeOrchError(w, "render profile markdown", err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		ProfileID string `json:"profile_id"`
		Markdown  string `json:"markdown"`
	}{ProfileID: chosen.ID, Markdown: md})
}

// --- Local daemon-authenticated endpoints for Claude Code Workbench MCP tool ---

// handleLocalWorkbenchOrchPrompt records a trusted owner prompt captured by
// the Claude Code UserPromptSubmit hook inside a verified Workbench pane.
func (s *Server) handleLocalWorkbenchOrchPrompt(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "only POST is allowed")
		return
	}
	if !s.localControlAllowed(w, r) {
		return
	}
	var body struct {
		SourceSessionID   string `json:"source_session_id"`
		ProviderSessionID string `json:"provider_session_id"`
		TurnID            string `json:"turn_id"`
		Prompt            string `json:"prompt"`
	}
	if !decodeFlexibleJSON(w, r, orchestrationBodyLimit, &body) {
		return
	}
	sessionID := strings.TrimSpace(body.SourceSessionID)
	prompt := strings.TrimSpace(body.Prompt)
	if sessionID == "" || prompt == "" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "source_session_id and prompt are required")
		return
	}
	if _, _, ok := s.resolveAuthenticatedWorkbenchPane(r.Context(), sessionID); !ok {
		writeAPIError(w, http.StatusForbidden, "unverified_pane", "workbench pane session could not be verified")
		return
	}
	now := s.nowTime().UTC()
	turnID := strings.TrimSpace(body.TurnID)
	if turnID == "" {
		sum := sha256.Sum256([]byte(sessionID + "|" + strconv.FormatInt(now.UnixNano(), 10) + "|" + prompt))
		turnID = "turn_" + hex.EncodeToString(sum[:8])
	}
	rec := panePromptRecord{
		SessionID:         sessionID,
		ProviderSessionID: strings.TrimSpace(body.ProviderSessionID),
		TurnID:            turnID,
		Prompt:            prompt,
		RecordedAt:        now,
	}
	if err := s.workbenchPrompts.record(rec); err != nil {
		s.logger.Error("web: save workbench prompt record", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

// handleLocalWorkbenchOrchActivate authenticates a pane-bound Claude Code MCP
// request via X-Lana-Local-Secret + loopback check, verifies the pane session
// against the real WorkbenchBackend, verifies owner intent against the trusted
// hook-recorded owner prompt (rejecting spoofed activations), derives the
// Workbench space and workspace from the daemon's own state (NEVER trusting
// model-supplied identity or project lookup), and invokes ActivateFromSession.
func (s *Server) handleLocalWorkbenchOrchActivate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "only POST is allowed")
		return
	}
	if !s.localControlAllowed(w, r) {
		return
	}
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	var body struct {
		SourceSessionID  string                          `json:"source_session_id"`
		OwnerTurnID      string                          `json:"owner_turn_id"`
		OwnerMessage     string                          `json:"owner_message"`
		Title            string                          `json:"title"`
		Goal             string                          `json:"goal"`
		Constraints      []string                        `json:"constraints"`
		ArtifactRefs     []string                        `json:"artifact_refs"`
		Autonomy         orchestration.AutonomyMode      `json:"autonomy"`
		Questions        string                          `json:"questions"`
		Coordinator      string                          `json:"coordinator"`
		Reviewer         string                          `json:"reviewer"`
		EvidenceRequests []orchestration.EvidenceRequest `json:"evidence_requests"`
		Steps            []orchestration.ActivationStep  `json:"steps"`
		SeparateTask     bool                            `json:"separate_task"`
		CommandID        string                          `json:"command_id"`
		DoneWhen         []orchestration.DoneWhenItem    `json:"done_when"`
		// Note: any model-supplied project_id, board_id or workspace is ignored
		// for standalone Workbench sessions (REQ-OR-35, api-contract.md).
	}
	if !decodeFlexibleJSON(w, r, orchestrationBodyLimit, &body) {
		return
	}
	sessionID := strings.TrimSpace(body.SourceSessionID)
	if sessionID == "" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "source_session_id is required")
		return
	}

	spaceID, workspace, ok := s.resolveAuthenticatedWorkbenchPane(r.Context(), sessionID)
	if !ok {
		writeAPIError(w, http.StatusForbidden, "unverified_pane", "workbench pane session could not be verified")
		return
	}

	// Independently verify originating owner prompt from the trusted pane hook
	// record (reject spoofing where the model fabricates an owner trigger).
	trustedPrompt, ok := s.trustedPanePrompt(w, sessionID)
	if !ok {
		return
	}
	turnID := trustedPrompt.TurnID
	if turnID == "" {
		turnID = body.OwnerTurnID
	}

	receipt, err := svc.ActivateFromSession(r.Context(), orchestration.ActivationRequest{
		Scope:           orchestration.Scope{Kind: orchestration.ScopeWorkbench, SpaceID: spaceID},
		SourceSessionID: sessionID,
		OwnerTurnID:     turnID,
		// Always evaluate intent against the daemon-verified owner prompt, never model prose!
		OwnerMessage:     trustedPrompt.Prompt,
		EvidenceRequests: body.EvidenceRequests,
		Title:            body.Title,
		Goal:             body.Goal,
		Constraints:      body.Constraints,
		ArtifactRefs:     body.ArtifactRefs,
		Autonomy:         body.Autonomy,
		Questions:        body.Questions,
		Coordinator:      body.Coordinator,
		Reviewer:         body.Reviewer,
		Steps:            body.Steps,
		Workspace:        workspace,
		SeparateTask:     body.SeparateTask,
		Actor:            "owner:workbench-pane:" + sessionID,
		CommandID:        body.CommandID,
		ReuseInFlight:    true,
		DoneWhen:         body.DoneWhen,
	})
	if err != nil {
		s.writeOrchError(w, "local workbench activate", err)
		return
	}
	writeJSON(w, http.StatusOK, receipt)
}

func (s *Server) handleLocalWorkbenchOrchTask(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "only GET is allowed")
		return
	}
	if !s.localControlAllowed(w, r) {
		return
	}
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	sessionID := strings.TrimSpace(r.URL.Query().Get("source_session_id"))
	spaceID, _, ok := s.resolveAuthenticatedWorkbenchPane(r.Context(), sessionID)
	if !ok {
		writeAPIError(w, http.StatusForbidden, "unverified_pane", "workbench pane session could not be verified")
		return
	}
	task, err := svc.GetTask(r.Context(), orchestration.Scope{Kind: orchestration.ScopeWorkbench, SpaceID: spaceID}, r.PathValue("task"))
	if err != nil {
		s.writeOrchError(w, "local workbench get task", err)
		return
	}
	if task.SourceSessionID != sessionID {
		writeAPIError(w, http.StatusForbidden, "forbidden", "pane may only inspect tasks bound to its own session")
		return
	}
	writeJSON(w, http.StatusOK, task)
}

func (s *Server) handleLocalWorkbenchOrchTaskAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "only POST is allowed")
		return
	}
	if !s.localControlAllowed(w, r) {
		return
	}
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	var body struct {
		SourceSessionID string                          `json:"source_session_id"`
		Action          orchestration.TaskActionRequest `json:"action"`
	}
	if !decodeFlexibleJSON(w, r, orchestrationBodyLimit, &body) {
		return
	}
	sessionID := strings.TrimSpace(body.SourceSessionID)
	spaceID, _, ok := s.resolveAuthenticatedWorkbenchPane(r.Context(), sessionID)
	if !ok {
		writeAPIError(w, http.StatusForbidden, "unverified_pane", "workbench pane session could not be verified")
		return
	}
	scope := orchestration.Scope{Kind: orchestration.ScopeWorkbench, SpaceID: spaceID}
	existing, err := svc.GetTask(r.Context(), scope, r.PathValue("task"))
	if err != nil {
		s.writeOrchError(w, "local workbench task action", err)
		return
	}
	if existing.SourceSessionID != sessionID {
		writeAPIError(w, http.StatusForbidden, "forbidden", "pane may only act on tasks bound to its own session")
		return
	}
	if body.Action.Action == "revise_plan" && len(body.Action.Steps) == 0 && len(body.Action.RemoveSteps) == 0 {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "revise_plan needs `steps` (and/or `remove_steps`); chat_instruction only appends a new step")
		return
	}
	if body.Action.Action == "set_questions" {
		if _, ok := s.trustedPanePrompt(w, sessionID); !ok {
			return
		}
	}
	body.Action.CallerPermissions = nil
	task, err := svc.PerformTaskAction(r.Context(), scope, r.PathValue("task"), "owner:workbench-pane:"+sessionID, body.Action)
	if err != nil {
		s.writeOrchError(w, "local workbench task action", err)
		return
	}
	writeJSON(w, http.StatusOK, task)
}

// handleLocalWorkbenchOrchChoices lists the authorized orchestration agents &
// tools for the authenticated Workbench pane's space (Round 2 Item F).
func (s *Server) handleLocalWorkbenchOrchChoices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "only GET is allowed")
		return
	}
	if !s.localControlAllowed(w, r) {
		return
	}
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	sessionID := strings.TrimSpace(r.URL.Query().Get("source_session_id"))
	spaceID, _, ok := s.resolveAuthenticatedWorkbenchPane(r.Context(), sessionID)
	if !ok {
		writeAPIError(w, http.StatusForbidden, "unverified_pane", "workbench pane session could not be verified")
		return
	}
	role := strings.TrimSpace(r.URL.Query().Get("role"))
	choices, err := svc.ListChoices(r.Context(), orchestration.Scope{Kind: orchestration.ScopeWorkbench, SpaceID: spaceID}, role, "")
	if err != nil {
		s.writeOrchError(w, "local workbench choices", err)
		return
	}
	if choices == nil {
		choices = []orchestration.ChoiceCatalogItem{}
	}
	writeJSON(w, http.StatusOK, struct {
		Choices []orchestration.ChoiceCatalogItem `json:"choices"`
		Laptops []orchestration.Laptop            `json:"laptops"`
	}{Choices: choices, Laptops: svc.Laptops(r.Context())})
}

// handleLocalWorkbenchOrchReportStep accepts an authenticated step completion
// report from the adopted Workbench pane for THAT pane and THAT running attempt
// only, triggering normal runtime verification and independent review (Item F).
func (s *Server) handleLocalWorkbenchOrchReportStep(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "only POST is allowed")
		return
	}
	if !s.localControlAllowed(w, r) {
		return
	}
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	var body struct {
		SourceSessionID string                          `json:"source_session_id"`
		Report          orchestration.StepReportRequest `json:"report"`
	}
	if !decodeFlexibleJSON(w, r, orchestrationBodyLimit, &body) {
		return
	}
	sessionID := strings.TrimSpace(body.SourceSessionID)
	spaceID, _, ok := s.resolveAuthenticatedWorkbenchPane(r.Context(), sessionID)
	if !ok {
		writeAPIError(w, http.StatusForbidden, "unverified_pane", "workbench pane session could not be verified")
		return
	}
	scope := orchestration.Scope{Kind: orchestration.ScopeWorkbench, SpaceID: spaceID}
	task, err := svc.ReportAdoptedAttemptResult(r.Context(), scope, r.PathValue("task"), sessionID, body.Report)
	if err != nil {
		s.writeOrchError(w, "local workbench report step", err)
		return
	}
	writeJSON(w, http.StatusOK, task)
}

// wbLayoutDoc mirrors the real persisted WbLayout schema (web/ui/src/views/workbench-model.ts):
// spaces[].tabs[].root recursive {type:"split",children:[...]} / {type:"pane",session:"..."}.
type wbLayoutDoc struct {
	Spaces []wbLayoutSpace `json:"spaces"`
}

type wbLayoutSpace struct {
	ID   string        `json:"id"`
	Name string        `json:"name"`
	Dir  string        `json:"dir"`
	Tabs []wbLayoutTab `json:"tabs"`
}

type wbLayoutTab struct {
	ID   string        `json:"id"`
	Root *wbLayoutNode `json:"root"`
}

type wbLayoutNode struct {
	Type     string          `json:"type"`
	Session  string          `json:"session"`
	Children []*wbLayoutNode `json:"children"`
}

func wbNodeContainsSession(n *wbLayoutNode, sessionID string) bool {
	if n == nil || sessionID == "" {
		return false
	}
	if n.Type == "pane" && n.Session == sessionID {
		return true
	}
	for _, ch := range n.Children {
		if wbNodeContainsSession(ch, sessionID) {
			return true
		}
	}
	return false
}

func wbSpaceContainsSession(sp wbLayoutSpace, sessionID string) bool {
	for _, tab := range sp.Tabs {
		if wbNodeContainsSession(tab.Root, sessionID) {
			return true
		}
	}
	return false
}

func parseWbLayout(raw json.RawMessage) (wbLayoutDoc, bool) {
	if len(raw) == 0 {
		return wbLayoutDoc{}, false
	}
	var doc wbLayoutDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return wbLayoutDoc{}, false
	}
	return doc, true
}

func findSpaceForSessionInLayout(raw json.RawMessage, sessionID string) (spaceID, spaceDir string) {
	doc, ok := parseWbLayout(raw)
	if !ok {
		return "", ""
	}
	for _, sp := range doc.Spaces {
		if sp.ID != "" && wbSpaceContainsSession(sp, sessionID) {
			return sp.ID, expandWorkbenchDir(strings.TrimSpace(sp.Dir))
		}
	}
	return "", ""
}

func findSpaceInLayout(raw json.RawMessage, spaceID string) (space wbLayoutSpace, found bool, hasSpaces bool) {
	doc, ok := parseWbLayout(raw)
	if !ok || len(doc.Spaces) == 0 {
		return wbLayoutSpace{}, false, false
	}
	for _, sp := range doc.Spaces {
		if sp.ID == spaceID {
			return sp, true, true
		}
	}
	return wbLayoutSpace{}, false, true
}

// resolveServerSideTaskScope verifies scope membership and resolves workspace
// strictly from daemon-owned state (actual project folder, verified pane or
// persisted WbSpace.dir) — never from client-supplied paths, daemon cwd, or
// folder-guessed projects.
func (s *Server) resolveServerSideTaskScope(w http.ResponseWriter, ctx context.Context, scope orchestration.Scope, sourceSessionID string) (string, bool) {
	sessionID := strings.TrimSpace(sourceSessionID)
	if scope.Kind == orchestration.ScopeProject {
		var projFolder string
		if port := s.projectBackendForOrch(); port != nil {
			store := port.ProjectStore()
			if store != nil {
				p, err := store.Get(scope.ProjectID)
				if err != nil {
					writeAPIError(w, http.StatusNotFound, "project_not_found", "project not found")
					return "", false
				}
				projFolder = p.Folder
			}
			// If a source_session_id is supplied for a project task, reject if it
			// belongs to a different project!
			if sessionID != "" && store != nil {
				if allProjs, lerr := store.List(); lerr == nil {
					for _, other := range allProjs {
						if other.ID == scope.ProjectID {
							continue
						}
						if otherSessions, serr := port.ProjectSessions(ctx, other.ID); serr == nil {
							for _, osess := range otherSessions {
								if osess.ID == sessionID {
									writeAPIError(w, http.StatusForbidden, "wrong_scope", "source session belongs to a different project")
									return "", false
								}
							}
						}
					}
				}
			}
		}
		return projFolder, true
	}

	// Standalone Workbench scope: never consult projects or daemon cwd.
	wb := s.workbenchBackend()
	if wb == nil {
		if sessionID != "" {
			writeAPIError(w, http.StatusForbidden, "unverified_pane", "workbench backend unavailable to verify source_session_id")
			return "", false
		}
		return "", true
	}
	rawLayout, _ := wb.Layout(ctx)
	spaceObj, spaceFound, layoutHasSpaces := findSpaceInLayout(rawLayout, scope.SpaceID)

	if sessionID != "" {
		sess, err := wb.Get(ctx, sessionID)
		if err != nil {
			writeAPIError(w, http.StatusForbidden, "unverified_pane", "source workbench session not found")
			return "", false
		}
		decorated := s.decorateWorkbenchSession(sess)
		// Verify pane membership against persisted WbLayout first, then session label.
		if layoutHasSpaces {
			actualSpace, _ := findSpaceForSessionInLayout(rawLayout, sessionID)
			if actualSpace != "" && actualSpace != scope.SpaceID {
				writeAPIError(w, http.StatusForbidden, "wrong_scope", "source workbench session belongs to another space")
				return "", false
			}
			if actualSpace == "" {
				// Pane not present in any layout tab of this space: only accept if label explicitly matches AND space exists.
				lbl := ""
				if decorated.Labels != nil {
					lbl = strings.TrimSpace(decorated.Labels["space_id"])
					if lbl == "" {
						lbl = strings.TrimSpace(decorated.Labels["space"])
					}
				}
				if !spaceFound || lbl != scope.SpaceID {
					writeAPIError(w, http.StatusForbidden, "wrong_scope", "source workbench session does not belong to this space")
					return "", false
				}
			}
		} else if decorated.Labels != nil {
			lbl := strings.TrimSpace(decorated.Labels["space_id"])
			if lbl == "" {
				lbl = strings.TrimSpace(decorated.Labels["space"])
			}
			if lbl != "" && lbl != scope.SpaceID {
				writeAPIError(w, http.StatusForbidden, "wrong_scope", "source workbench session belongs to another space")
				return "", false
			}
		}
		ws := strings.TrimSpace(decorated.WorkDir)
		if ws == "" {
			ws = strings.TrimSpace(decorated.Cwd)
		}
		if ws == "" {
			ws = strings.TrimSpace(decorated.Dir)
		}
		if ws == "" && spaceFound {
			ws = expandWorkbenchDir(strings.TrimSpace(spaceObj.Dir))
		}
		return ws, true
	}

	// No source_session_id: resolve workspace strictly from persisted WbSpace.dir.
	if layoutHasSpaces {
		if !spaceFound {
			writeAPIError(w, http.StatusNotFound, "space_not_found", "workbench space not found in persisted layout")
			return "", false
		}
		return expandWorkbenchDir(strings.TrimSpace(spaceObj.Dir)), true
	}
	return "", true
}

func (s *Server) projectBackendForOrch() ProjectBackend {
	if s.projectBackend != nil {
		return s.projectBackend
	}
	if port, ok := s.backend.(ProjectBackend); ok {
		return port
	}
	return nil
}

// resolveAuthenticatedWorkbenchPane verifies sessionID against the daemon's
// real WorkbenchBackend and derives its space_id and workspace from the real
// persisted WbLayout (spaces[].tabs[].root) without ever scanning projects or
// trusting model-supplied paths (REQ-OR-35).
func (s *Server) resolveAuthenticatedWorkbenchPane(ctx context.Context, sessionID string) (spaceID, workspace string, ok bool) {
	if sessionID == "" {
		return "", "", false
	}
	wb := s.workbenchBackend()
	if wb == nil {
		return "", "", false
	}
	sess, err := wb.Get(ctx, sessionID)
	if err != nil {
		return "", "", false
	}
	decorated := s.decorateWorkbenchSession(sess)
	workspace = strings.TrimSpace(decorated.WorkDir)
	if workspace == "" {
		workspace = strings.TrimSpace(decorated.Cwd)
	}
	if workspace == "" {
		workspace = strings.TrimSpace(decorated.Dir)
	}
	// Primary authority: real persisted WbLayout spaces[].tabs[].root tree.
	if rawLayout, err := wb.Layout(ctx); err == nil && len(rawLayout) > 0 {
		if spID, spDir := findSpaceForSessionInLayout(rawLayout, sessionID); spID != "" {
			if workspace == "" {
				workspace = spDir
			}
			return spID, workspace, true
		}
	}
	// Secondary: verified session labels set at pane creation.
	if decorated.Labels != nil {
		if sp := strings.TrimSpace(decorated.Labels["space_id"]); sp != "" {
			return sp, workspace, true
		}
		if sp := strings.TrimSpace(decorated.Labels["space"]); sp != "" {
			return sp, workspace, true
		}
	}
	// Fallback: key standalone Workbench space deterministically to the verified session itself.
	return "space_" + sessionID, workspace, true
}

// trustedPanePrompt returns the last message that the owner typed in the pane,
// as its hook recorded it. The model cannot write this record.
func (s *Server) trustedPanePrompt(w http.ResponseWriter, sessionID string) (panePromptRecord, bool) {
	rec, ok := s.workbenchPrompts.latest(sessionID)
	if !ok || strings.TrimSpace(rec.Prompt) == "" {
		writeAPIError(w, http.StatusForbidden, "unverified_owner_prompt", "no verified owner prompt recorded for this pane")
		return rec, false
	}
	if s.nowTime().UTC().Sub(rec.RecordedAt) > 30*time.Minute {
		writeAPIError(w, http.StatusForbidden, "stale_owner_prompt", "recorded owner prompt has expired; ask the owner again")
		return rec, false
	}
	return rec, true
}

// paneScope checks a local request and finds the space of its pane.
func (s *Server) paneScope(w http.ResponseWriter, r *http.Request, method, sessionID string) (*orchestration.Service, orchestration.Scope, bool) {
	if r.Method != method {
		w.Header().Set("Allow", method)
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "only "+method+" is allowed")
		return nil, orchestration.Scope{}, false
	}
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return nil, orchestration.Scope{}, false
	}
	spaceID, _, ok := s.resolveAuthenticatedWorkbenchPane(r.Context(), sessionID)
	if !ok {
		writeAPIError(w, http.StatusForbidden, "unverified_pane", "workbench pane session could not be verified")
		return nil, orchestration.Scope{}, false
	}
	return svc, orchestration.Scope{Kind: orchestration.ScopeWorkbench, SpaceID: spaceID}, true
}

// handleLocalWorkbenchOrchAnswer takes the owner's answer to a decision, given
// in the pane that started the task. The words must be in the owner's last message.
func (s *Server) handleLocalWorkbenchOrchAnswer(w http.ResponseWriter, r *http.Request) {
	if !s.localControlAllowed(w, r) {
		return
	}
	var body struct {
		SourceSessionID string                   `json:"source_session_id"`
		Answer          orchestration.ChatAnswer `json:"answer"`
	}
	if r.Method == http.MethodPost && !decodeFlexibleJSON(w, r, orchestrationBodyLimit, &body) {
		return
	}
	sessionID := strings.TrimSpace(body.SourceSessionID)
	svc, scope, ok := s.paneScope(w, r, http.MethodPost, sessionID)
	if !ok {
		return
	}
	existing, err := svc.GetTask(r.Context(), scope, r.PathValue("task"))
	if err != nil {
		s.writeOrchError(w, "local workbench answer", err)
		return
	}
	if existing.SourceSessionID != sessionID {
		writeAPIError(w, http.StatusForbidden, "forbidden", "pane may only answer for tasks bound to its own session")
		return
	}
	prompt, ok := s.trustedPanePrompt(w, sessionID)
	if !ok {
		return
	}
	task, err := svc.DecideInChat(r.Context(), scope, existing.ID, body.Answer, []orchestration.OwnerWords{{Text: prompt.Prompt, At: prompt.RecordedAt}})
	if err != nil {
		s.writeOrchError(w, "local workbench answer", err)
		return
	}
	writeJSON(w, http.StatusOK, task)
}

// handleLocalWorkbenchOrchSettings reads the task settings of the pane's space,
// or changes the ones that the owner may set in a chat.
func (s *Server) handleLocalWorkbenchOrchSettings(w http.ResponseWriter, r *http.Request) {
	if !s.localControlAllowed(w, r) {
		return
	}
	if r.Method == http.MethodGet {
		svc, scope, ok := s.paneScope(w, r, http.MethodGet, strings.TrimSpace(r.URL.Query().Get("source_session_id")))
		if !ok {
			return
		}
		settings, err := svc.GetSettings(r.Context(), scope)
		if err != nil {
			s.writeOrchError(w, "local workbench settings", err)
			return
		}
		writeJSON(w, http.StatusOK, settings)
		return
	}
	var body struct {
		SourceSessionID  string                          `json:"source_session_id"`
		Questions        *string                         `json:"questions"`
		Autonomy         *orchestration.AutonomyMode     `json:"autonomy"`
		ChatInstruction  string                          `json:"chat_instruction"`
		EvidenceRequests []orchestration.EvidenceRequest `json:"evidence_requests"`
		CommandID        string                          `json:"command_id"`
	}
	if r.Method == http.MethodPost && !decodeFlexibleJSON(w, r, orchestrationBodyLimit, &body) {
		return
	}
	sessionID := strings.TrimSpace(body.SourceSessionID)
	svc, scope, ok := s.paneScope(w, r, http.MethodPost, sessionID)
	if !ok {
		return
	}
	if _, ok := s.trustedPanePrompt(w, sessionID); !ok {
		return
	}
	settings, err := svc.PatchSettings(r.Context(), scope, "owner:workbench-pane:"+sessionID, orchestration.SettingsPatch{
		CommandID: body.CommandID, Questions: body.Questions, Autonomy: body.Autonomy, ChatInstruction: body.ChatInstruction,
		EvidenceRequests: body.EvidenceRequests, Source: "chat", CallerPermissions: []string{"settings.chat"},
	})
	if err != nil {
		s.writeOrchError(w, "local workbench settings", err)
		return
	}
	writeJSON(w, http.StatusOK, settings)
}
