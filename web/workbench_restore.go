package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
)

// Workbench restore modes (spec 89 REQ-WLR-010). These are local to the web
// package; the core reads the same values from restore.json.
const (
	// workbenchRestoreOpen restores an agent pane as its login shell and resumes
	// it on the first attach.
	workbenchRestoreOpen = "open"
	// workbenchRestoreStartup resumes every agent pane at restore.
	workbenchRestoreStartup = "startup"
	// workbenchRestoreOff restores an agent pane as its login shell and never
	// resumes it.
	workbenchRestoreOff = "off"
)

// workbenchRestoreResponse is the GET and PUT answer of the restore mode.
type workbenchRestoreResponse struct {
	Agents string `json:"agents"`
}

// registerWorkbenchRestoreRoutes registers the restore mode routes of spec 89
// REQ-WLR-010. They go through Handle, so the host, origin, cookie and CSRF
// checks apply like the other /v1/workbench routes. GET answers the stored
// mode and PUT saves the owner's choice.
func (s *Server) registerWorkbenchRestoreRoutes() {
	s.Handle("GET /v1/workbench/restore", http.HandlerFunc(s.handleRestoreGet))
	s.Handle("PUT /v1/workbench/restore", http.HandlerFunc(s.handleRestorePut))
}

// restorePath is the restore mode file: <LANA_HOME>/workbench/restore.json.
func (s *Server) restorePath() string {
	if s.cfg.Home == "" {
		return ""
	}
	return filepath.Join(s.cfg.Home, "workbench", "restore.json")
}

// restoreMode reads the stored mode (spec 89 REQ-WLR-010). A missing file, an
// empty Home path, bad JSON or an unknown value answers "open". Any other read
// error is returned.
func (s *Server) restoreMode() (string, error) {
	path := s.restorePath()
	if path == "" {
		return workbenchRestoreOpen, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return workbenchRestoreOpen, nil
	}
	if err != nil {
		return workbenchRestoreOpen, err
	}
	var doc struct {
		Agents string `json:"agents"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return workbenchRestoreOpen, nil
	}
	if !validRestoreMode(doc.Agents) {
		return workbenchRestoreOpen, nil
	}
	return doc.Agents, nil
}

// validRestoreMode reports whether mode is one of the restore modes.
func validRestoreMode(mode string) bool {
	switch mode {
	case workbenchRestoreOpen, workbenchRestoreStartup, workbenchRestoreOff:
		return true
	}
	return false
}

// saveRestoreMode writes the mode to restore.json.
func (s *Server) saveRestoreMode(mode string) error {
	path := s.restorePath()
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(workbenchRestoreResponse{Agents: mode})
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o600)
}

// handleRestoreGet answers GET /v1/workbench/restore (spec 89 REQ-WLR-010). A
// missing file, bad JSON or an unknown value answers "open".
func (s *Server) handleRestoreGet(w http.ResponseWriter, r *http.Request) {
	mode, err := s.restoreMode()
	if err != nil {
		s.logger.Error("web: read workbench restore setting", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	writeJSON(w, http.StatusOK, workbenchRestoreResponse{Agents: mode})
}

// handleRestorePut answers PUT /v1/workbench/restore (spec 89 REQ-WLR-010). It
// validates the mode and saves it. An unknown or missing mode is a 400
// "bad_request".
func (s *Server) handleRestorePut(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Agents string `json:"agents"`
	}
	if !decodeJSONObject(w, r, agentHookBodyLimit, &body) {
		return
	}
	if !validRestoreMode(body.Agents) {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "agents must be open, startup or off")
		return
	}
	if err := s.saveRestoreMode(body.Agents); err != nil {
		s.logger.Error("web: save workbench restore setting", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	writeJSON(w, http.StatusOK, workbenchRestoreResponse{Agents: body.Agents})
}
