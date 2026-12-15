package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
)

// New space settings values (spec 91 REQ-WNS-030).
const (
	workbenchNewspaceStartAgent      = "agent"
	workbenchNewspaceStartAgentShell = "agent_shell"
	workbenchNewspaceStartShell      = "shell"

	workbenchNewspaceAgentLast = "last"

	workbenchNewspaceAccountAuto = "auto"
	workbenchNewspaceAccountLast = "last"

	workbenchNewspaceProgramShell  = "shell"
	workbenchNewspaceProgramClaude = "claude"
	workbenchNewspaceProgramAgy    = "agy"
	workbenchNewspaceProgramCodex  = "codex"
)

// workbenchNewspaceBodyLimit bounds the PUT /v1/workbench/newspace body.
const workbenchNewspaceBodyLimit = 4 << 10

// workbenchNewspaceAccountNameLimit bounds one account name in last_accounts.
const workbenchNewspaceAccountNameLimit = 128

// workbenchNewspaceDocument is the stored and answered New space settings
// document (REQ-WNS-030).
type workbenchNewspaceDocument struct {
	Start        string            `json:"start"`
	Agent        string            `json:"agent"`
	Account      string            `json:"account"`
	LastProgram  string            `json:"last_program"`
	LastAccounts map[string]string `json:"last_accounts"`
}

// defaultNewspaceDocument returns the documented defaults of REQ-WNS-030.
func defaultNewspaceDocument() workbenchNewspaceDocument {
	return workbenchNewspaceDocument{
		Start:        workbenchNewspaceStartAgent,
		Agent:        workbenchNewspaceAgentLast,
		Account:      workbenchNewspaceAccountAuto,
		LastProgram:  "",
		LastAccounts: map[string]string{},
	}
}

// workbenchNewspacePatch is the PUT body. Absent fields stay nil, so a partial
// update changes only what it names. Unknown JSON fields are ignored.
type workbenchNewspacePatch struct {
	Start           *string
	Agent           *string
	Account         *string
	LastProgram     *string
	LastAccounts    map[string]string
	LastAccountsSet bool
}

// UnmarshalJSON reads the known fields of the patch and ignores unknown ones.
func (p *workbenchNewspacePatch) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return errors.New("newspace body must be a JSON object")
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return err
	}
	if value, ok := raw["start"]; ok {
		var field string
		if err := json.Unmarshal(value, &field); err != nil {
			return err
		}
		p.Start = &field
	}
	if value, ok := raw["agent"]; ok {
		var field string
		if err := json.Unmarshal(value, &field); err != nil {
			return err
		}
		p.Agent = &field
	}
	if value, ok := raw["account"]; ok {
		var field string
		if err := json.Unmarshal(value, &field); err != nil {
			return err
		}
		p.Account = &field
	}
	if value, ok := raw["last_program"]; ok {
		var field string
		if err := json.Unmarshal(value, &field); err != nil {
			return err
		}
		p.LastProgram = &field
	}
	if value, ok := raw["last_accounts"]; ok {
		var accounts map[string]string
		if err := json.Unmarshal(value, &accounts); err != nil {
			return err
		}
		p.LastAccounts = accounts
		p.LastAccountsSet = true
	}
	return nil
}

// registerWorkbenchNewspaceRoutes registers the New space settings routes of
// spec 91 REQ-WNS-030 through Handle, so the auth and CSRF checks apply.
func (s *Server) registerWorkbenchNewspaceRoutes() {
	s.Handle("GET /v1/workbench/newspace", http.HandlerFunc(s.handleNewspaceGet))
	s.Handle("PUT /v1/workbench/newspace", http.HandlerFunc(s.handleNewspacePut))
}

// newspacePath is the settings file: <LANA_HOME>/workbench/newspace.json.
func (s *Server) newspacePath() string {
	if s.cfg.Home == "" {
		return ""
	}
	return filepath.Join(s.cfg.Home, "workbench", "newspace.json")
}

// validNewspaceStart reports whether start is one of the Start values.
func validNewspaceStart(start string) bool {
	switch start {
	case workbenchNewspaceStartAgent, workbenchNewspaceStartAgentShell, workbenchNewspaceStartShell:
		return true
	}
	return false
}

// validNewspaceAgent reports whether agent is one of the Agent values.
func validNewspaceAgent(agent string) bool {
	switch agent {
	case workbenchNewspaceAgentLast, workbenchNewspaceProgramShell, workbenchNewspaceProgramClaude,
		workbenchNewspaceProgramAgy, workbenchNewspaceProgramCodex:
		return true
	}
	return false
}

// validNewspaceAccount reports whether account is one of the Account values.
func validNewspaceAccount(account string) bool {
	switch account {
	case workbenchNewspaceAccountAuto, workbenchNewspaceAccountLast:
		return true
	}
	return false
}

// validNewspaceProgram reports whether program is a valid last_program value,
// including "" for no last pick.
func validNewspaceProgram(program string) bool {
	switch program {
	case "", workbenchNewspaceProgramShell, workbenchNewspaceProgramClaude,
		workbenchNewspaceProgramAgy, workbenchNewspaceProgramCodex:
		return true
	}
	return false
}

// validNewspaceAccountKey reports whether key is a last_accounts program key.
func validNewspaceAccountKey(key string) bool {
	switch key {
	case workbenchNewspaceProgramClaude, workbenchNewspaceProgramAgy, workbenchNewspaceProgramCodex:
		return true
	}
	return false
}

// decodeNewspaceString decodes a JSON string, reporting false for any other
// JSON type.
func decodeNewspaceString(raw json.RawMessage) (string, bool) {
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", false
	}
	return value, true
}

// newspaceDocument reads the stored settings. A missing or corrupt file reads
// as the defaults; an invalid value falls back to its default field by field
// and invalid last_accounts entries are dropped.
func (s *Server) newspaceDocument() (workbenchNewspaceDocument, error) {
	doc := defaultNewspaceDocument()
	path := s.newspacePath()
	if path == "" {
		return doc, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return doc, nil
	}
	if err != nil {
		return doc, err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil || raw == nil {
		return doc, nil
	}
	if value, ok := raw["start"]; ok {
		if start, ok := decodeNewspaceString(value); ok && validNewspaceStart(start) {
			doc.Start = start
		}
	}
	if value, ok := raw["agent"]; ok {
		if agent, ok := decodeNewspaceString(value); ok && validNewspaceAgent(agent) {
			doc.Agent = agent
		}
	}
	if value, ok := raw["account"]; ok {
		if account, ok := decodeNewspaceString(value); ok && validNewspaceAccount(account) {
			doc.Account = account
		}
	}
	if value, ok := raw["last_program"]; ok {
		if program, ok := decodeNewspaceString(value); ok && validNewspaceProgram(program) {
			doc.LastProgram = program
		}
	}
	if value, ok := raw["last_accounts"]; ok {
		var entries map[string]json.RawMessage
		if json.Unmarshal(value, &entries) == nil {
			for key, rawName := range entries {
				if !validNewspaceAccountKey(key) {
					continue
				}
				name, ok := decodeNewspaceString(rawName)
				if !ok || name == "" || len(name) > workbenchNewspaceAccountNameLimit {
					continue
				}
				doc.LastAccounts[key] = name
			}
		}
	}
	return doc, nil
}

// validateNewspacePatch checks every named field of a PUT body. It returns an
// empty string when the patch is valid.
func validateNewspacePatch(patch workbenchNewspacePatch) string {
	if patch.Start != nil && !validNewspaceStart(*patch.Start) {
		return "start must be agent, agent_shell or shell"
	}
	if patch.Agent != nil && !validNewspaceAgent(*patch.Agent) {
		return "agent must be last, shell, claude, agy or codex"
	}
	if patch.Account != nil && !validNewspaceAccount(*patch.Account) {
		return "account must be auto or last"
	}
	if patch.LastProgram != nil && !validNewspaceProgram(*patch.LastProgram) {
		return "last_program must be empty, shell, claude, agy or codex"
	}
	for key, name := range patch.LastAccounts {
		if !validNewspaceAccountKey(key) {
			return "last_accounts keys must be claude, agy or codex"
		}
		if len(name) > workbenchNewspaceAccountNameLimit {
			return "last_accounts values must be at most 128 bytes"
		}
	}
	return ""
}

// saveNewspaceDocument writes newspace.json, creating the workbench folder
// 0700 and the file 0600 with a trailing newline.
func (s *Server) saveNewspaceDocument(doc workbenchNewspaceDocument) error {
	path := s.newspacePath()
	if path == "" {
		return nil
	}
	if doc.LastAccounts == nil {
		doc.LastAccounts = map[string]string{}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o600)
}

// handleNewspaceGet answers GET /v1/workbench/newspace (REQ-WNS-030) with the
// merged settings document.
func (s *Server) handleNewspaceGet(w http.ResponseWriter, r *http.Request) {
	doc, err := s.newspaceDocument()
	if err != nil {
		s.logger.Error("web: read workbench newspace setting", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	if doc.LastAccounts == nil {
		doc.LastAccounts = map[string]string{}
	}
	writeJSON(w, http.StatusOK, doc)
}

// handleNewspacePut answers PUT /v1/workbench/newspace (REQ-WNS-030): it
// validates the subset, merges it into the stored document (last_accounts key
// by key, an empty name deleting the key), saves and answers the result.
func (s *Server) handleNewspacePut(w http.ResponseWriter, r *http.Request) {
	var patch workbenchNewspacePatch
	if !decodeJSONObject(w, r, workbenchNewspaceBodyLimit, &patch) {
		return
	}
	if message := validateNewspacePatch(patch); message != "" {
		writeAPIError(w, http.StatusBadRequest, "bad_request", message)
		return
	}
	doc, err := s.newspaceDocument()
	if err != nil {
		s.logger.Error("web: read workbench newspace setting", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	if patch.Start != nil {
		doc.Start = *patch.Start
	}
	if patch.Agent != nil {
		doc.Agent = *patch.Agent
	}
	if patch.Account != nil {
		doc.Account = *patch.Account
	}
	if patch.LastProgram != nil {
		doc.LastProgram = *patch.LastProgram
	}
	if patch.LastAccountsSet {
		if doc.LastAccounts == nil {
			doc.LastAccounts = map[string]string{}
		}
		for key, name := range patch.LastAccounts {
			if name == "" {
				delete(doc.LastAccounts, key)
				continue
			}
			doc.LastAccounts[key] = name
		}
	}
	if doc.LastAccounts == nil {
		doc.LastAccounts = map[string]string{}
	}
	if err := s.saveNewspaceDocument(doc); err != nil {
		s.logger.Error("web: save workbench newspace setting", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	writeJSON(w, http.StatusOK, doc)
}
