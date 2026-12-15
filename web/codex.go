package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/claudeshare"
	"github.com/ridhomujizat/lana-harness/internal/llmcall"
	"github.com/ridhomujizat/lana-harness/internal/webfiles"
)

// ChatGPT (Codex) accounts on the Router page (spec 87 REQ-CDX-008, API). The
// daemon runs the official `codex login --device-auth` with the account's
// CODEX_HOME and reports the OpenAI link and the one-time code Codex prints.
// Answers never carry a token or a token-derived account id.

// codexChoiceGroup is the picker group of Codex models (REQ-CDX-009).
const codexChoiceGroup = "ChatGPT"

// Codex sign-in states (REQ-CDX-008, API).
const (
	CodexSignInIdle    = "idle"
	CodexSignInRunning = "running"
	CodexSignInDone    = "done"
	CodexSignInFailed  = "failed"
)

// codexAccountPoolPriority is the default priority of a named Codex account;
// the built-in account defaults to 0 (REQ-PAF-001).
const codexAccountPoolPriority = 100

var (
	// ErrCodexSignInRunning is returned by a CodexBackend while a sign-in of
	// the account runs (409 sign_in_running).
	ErrCodexSignInRunning = errors.New("a sign-in of this account is already running")
)

// CodexAccountRef names a Codex account for a sign-in: Home "" is filled by
// the backend from the running config.
type CodexAccountRef struct {
	Name string
	Home string
}

// CodexSignInStatus is the last sign-in of one account (REQ-CDX-008, API).
type CodexSignInStatus struct {
	// State is idle, running, done, or failed.
	State string `json:"state"`
	// URL is the OpenAI sign-in link Codex printed.
	URL string `json:"url"`
	// Code is the one-time code Codex printed.
	Code string `json:"code"`
	// Error is set for failed only; it never holds a URL, code, or token.
	Error string `json:"error"`
}

// CodexWindow is one quota window of an account (REQ-CDX-007).
type CodexWindow struct {
	Label       string     `json:"label"`
	UsedPercent *float64   `json:"used_percent"`
	ResetsAt    *time.Time `json:"resets_at"`
}

// CodexAccountStatus is one account row of GET /v1/router/codex (API). It
// never holds a token or an account id.
type CodexAccountStatus struct {
	Name     string        `json:"name"`
	Label    string        `json:"label"`
	Home     string        `json:"home"`
	Builtin  bool          `json:"builtin"`
	SignedIn bool          `json:"signed_in"`
	Email    string        `json:"email"`
	Plan     string        `json:"plan"`
	Priority int           `json:"priority"`
	Disabled bool          `json:"disabled"`
	Pool     bool          `json:"pool"`
	Windows  []CodexWindow `json:"windows"`
	Error    string        `json:"error"`
}

// CodexStatus is the answer of GET /v1/router/codex (API): whether the codex
// binary is found, and every account, the built-in "codex" first.
type CodexStatus struct {
	Installed bool                 `json:"installed"`
	Accounts  []CodexAccountStatus `json:"accounts"`
}

// CodexBackend is the optional backend part for Codex accounts (spec 87).
type CodexBackend interface {
	// CodexInstalled reports whether the codex binary is on PATH; the
	// pickers list the built-in account's models only then (REQ-CDX-009).
	CodexInstalled(ctx context.Context) bool
	// CodexStatus reports every account.
	CodexStatus(ctx context.Context) (CodexStatus, error)
	// StartCodexSignIn starts `codex login --device-auth` in the background.
	StartCodexSignIn(account CodexAccountRef) (CodexSignInStatus, error)
	// CodexSignInState returns the last sign-in; idle when none.
	CodexSignInState(name string) CodexSignInStatus
	// CancelCodexSignIn stops a running sign-in and returns the state.
	CancelCodexSignIn(name string) CodexSignInStatus
	// ForgetCodexAccount cancels a running sign-in and drops the state of a
	// removed account.
	ForgetCodexAccount(name string)
	// RefreshCodexUsage refreshes the account's windows and returns its row.
	RefreshCodexUsage(ctx context.Context, account CodexAccountRef) (CodexAccountStatus, error)
}

func (s *Server) registerCodexRoutes() {
	s.Handle("GET /v1/router/codex", http.HandlerFunc(s.handleCodexStatus))
	s.Handle("POST /v1/router/codex/accounts", http.HandlerFunc(s.handleCreateCodexAccount))
	s.Handle("POST /v1/router/codex/accounts/{name}/sign-in", http.HandlerFunc(s.handleStartCodexSignIn))
	s.Handle("GET /v1/router/codex/accounts/{name}/sign-in", http.HandlerFunc(s.handleGetCodexSignIn))
	s.Handle("DELETE /v1/router/codex/accounts/{name}/sign-in", http.HandlerFunc(s.handleCancelCodexSignIn))
	s.Handle("PUT /v1/router/codex/accounts/{name}/label", http.HandlerFunc(s.handlePutCodexLabel))
	s.Handle("POST /v1/router/codex/accounts/{name}/usage", http.HandlerFunc(s.handleCodexUsage))
}

// codexPort returns the Codex backend, or nil.
func (s *Server) codexPort() CodexBackend {
	if port := s.routerPort(); port != nil {
		if cb, ok := port.(CodexBackend); ok {
			return cb
		}
	}
	if s.backend != nil {
		if cb, ok := s.backend.(CodexBackend); ok {
			return cb
		}
	}
	return nil
}

func (s *Server) codexPortOrError(w http.ResponseWriter) CodexBackend {
	cb := s.codexPort()
	if cb == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "sign_in_unavailable", "Codex is not available in this daemon")
	}
	return cb
}

// codexHome is the CODEX_HOME of the account as the runtime sets it.
func (s *Server) codexHome(name string, record providerRecord) string {
	return llmcall.CodexHomeDir(s.providerHome(), name, core.ProviderConfig{Home: record.Home})
}

// codexFolderRemovable reports whether home lies inside $LANA_HOME/codex/, the
// only place lana deletes an account folder.
func (s *Server) codexFolderRemovable(home string) bool {
	lanaHome := s.providerHome()
	if lanaHome == "" || home == "" || !filepath.IsAbs(home) {
		return false
	}
	root := filepath.Clean(filepath.Join(lanaHome, "codex"))
	rel, err := filepath.Rel(root, filepath.Clean(home))
	if err != nil || rel == "." || rel == ".." || filepath.IsAbs(rel) ||
		strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

func writeCodexFolderOutside(w http.ResponseWriter, home string) {
	writeAPIError(w, http.StatusConflict, "folder_outside_home",
		"the account folder "+home+" is outside lana's codex folder, so lana does not delete it; remove the account without deleting the folder, then delete the folder yourself")
}

// checkCodexRemoval checks a DELETE with remove_folder of a Codex account
// before anything changes: the account is not in use and its home lies inside
// $LANA_HOME/codex/. ok false means the error answer was written. Other kinds
// pass unchanged.
func (s *Server) checkCodexRemoval(w http.ResponseWriter, r *http.Request, store ConfigStore, name, expected string) bool {
	file, err := store.ConfigFile(r.Context())
	if err != nil {
		s.logger.Error("web: read config before codex account removal", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return false
	}
	if !file.Exists {
		writeAPIError(w, http.StatusConflict, "config_missing", "config.toml does not exist")
		return false
	}
	if file.Version != expected {
		writeAPIError(w, http.StatusConflict, "stale_version", "config.toml changed since it was loaded")
		return false
	}
	document, err := parseProviderDocument(file.Raw)
	if err != nil {
		s.logger.Error("web: parse config before codex account removal", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return false
	}
	table, exists := document.Providers[name]
	if !exists {
		writeAPIError(w, http.StatusNotFound, "not_found", "provider is not configured")
		return false
	}
	record := providerRecordFromMap(table)
	if record.Kind != core.CodexKind {
		return true
	}
	if message := document.providerInUse(name); message != "" {
		writeAPIError(w, http.StatusConflict, "in_use", message)
		return false
	}
	if home := s.codexHome(name, record); !s.codexFolderRemovable(home) {
		writeCodexFolderOutside(w, home)
		return false
	}
	return true
}

// codexAccountRef reads config.toml for the account named in the path: the
// built-in codex, or a [providers.<name>] table of kind codex. It writes the
// error answer and returns false when there is none.
func (s *Server) codexAccountRef(w http.ResponseWriter, r *http.Request) (CodexAccountRef, providerRecord, bool) {
	name := r.PathValue("name")
	if !providerNameRE.MatchString(name) {
		writeProviderIssue(w, "name", "name must match [a-z0-9-]+")
		return CodexAccountRef{}, providerRecord{}, false
	}
	store := s.configStore
	var document providerDocument
	exists := false
	if store != nil {
		if file, err := store.ConfigFile(r.Context()); err != nil {
			s.logger.Error("web: read config for codex account", "error", err)
			writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
			return CodexAccountRef{}, providerRecord{}, false
		} else if file.Exists {
			if parsed, err := parseProviderDocument(file.Raw); err == nil {
				document, exists = parsed, true
			} else {
				s.logger.Error("web: parse config for codex account", "error", err)
			}
		}
	}
	if name == core.CodexProvider {
		record := providerRecordFromMap(document.Providers[name])
		if record.Kind != "" && record.Kind != core.CodexKind {
			writeAPIError(w, http.StatusNotFound, "not_found", "no Codex account named "+name)
			return CodexAccountRef{}, providerRecord{}, false
		}
		record.Kind = core.CodexKind
		return CodexAccountRef{Name: name, Home: s.codexHome(name, record)}, record, true
	}
	table, ok := document.Providers[name]
	record := providerRecordFromMap(table)
	if !exists || !ok || record.Kind != core.CodexKind {
		writeAPIError(w, http.StatusNotFound, "not_found", "no Codex account named "+name)
		return CodexAccountRef{}, providerRecord{}, false
	}
	return CodexAccountRef{Name: name, Home: s.codexHome(name, record)}, record, true
}

// nextCodexAccountName is the first free codex-2, codex-3, … name.
func nextCodexAccountName(document providerDocument) string {
	for n := 2; ; n++ {
		name := "codex-" + strconv.Itoa(n)
		if _, taken := document.Providers[name]; !taken {
			return name
		}
	}
}

// renderCodexAccountTable renders a [providers.<name>] table of kind "codex"
// (REQ-CDX-001). The built-in account's table holds only label, priority, and
// disabled, so its home is never written.
func renderCodexAccountTable(name string, record providerRecord) string {
	builtin := name == core.CodexProvider
	var b strings.Builder
	fmt.Fprintf(&b, "[providers.%s]\n", name)
	writeProviderString(&b, "kind", core.CodexKind)
	if !builtin {
		writeProviderString(&b, "home", record.Home)
	}
	writeProviderString(&b, "label", record.Label)
	if record.Disabled {
		b.WriteString("disabled = true\n")
	}
	writeProviderString(&b, "timeout", record.Timeout)
	writeProviderString(&b, "stream_idle_timeout", record.StreamIdleTimeout)
	writeProviderPool(&b, record)
	return b.String()
}

type codexAccountCreateResponse struct {
	CodexAccountStatus
	Version         string `json:"version"`
	RestartRequired bool   `json:"restart_required"`
}

// handleCreateCodexAccount adds a Codex account in one step (API): it writes
// the table (name codex-2, codex-3, …), creates the folder (0700), and links
// the owner's shared Codex items.
func (s *Server) handleCreateCodexAccount(w http.ResponseWriter, r *http.Request) {
	store := s.configStoreOrError(w)
	if store == nil {
		return
	}
	var body struct {
		Label string `json:"label"`
	}
	if !decodeOptionalJSONObject(w, r, &body) {
		return
	}
	label, issue := validAccountLabel(body.Label)
	if issue != "" {
		writeProviderIssue(w, "label", issue)
		return
	}

	configWriteMu.Lock()
	defer configWriteMu.Unlock()

	file, err := store.ConfigFile(r.Context())
	if err != nil {
		s.logger.Error("web: read config before codex account create", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	if !file.Exists {
		writeAPIError(w, http.StatusConflict, "config_missing", "config.toml does not exist")
		return
	}
	document, err := parseProviderDocument(file.Raw)
	if err != nil {
		s.logger.Error("web: parse config before codex account create", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	name := nextCodexAccountName(document)
	record := providerRecord{Kind: core.CodexKind, Label: label}
	candidate, changed, err := webfiles.RewriteTable(r.Context(), providerChecker(store), file.Raw,
		"[providers."+name+"]", renderCodexAccountTable(name, record))
	if err != nil {
		s.writeProviderSaveError(w, "create codex account", err)
		return
	}
	home := s.codexHome(name, record)
	if err := os.MkdirAll(home, 0o700); err != nil {
		writeProviderIssue(w, "providers."+name+".home", "cannot create the account folder: "+err.Error())
		return
	}
	if err := store.ConfigWrite(r.Context(), candidate); err != nil {
		s.logger.Error("web: write config for codex account create", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	s.auditSave("provider.save", providerConfigPath(file, s.providerHome()), name, changed)
	// Spec 88 REQ-WCX-002: share the new CODEX_HOME's conversations and
	// settings with the owner's, before the first sign-in starts.
	s.shareCodexAccount(name, home)
	response := codexAccountCreateResponse{
		CodexAccountStatus: CodexAccountStatus{
			Name: name, Label: label, Home: home, Priority: codexAccountPoolPriority, Pool: true,
			Windows: []CodexWindow{},
		},
		Version:         webfiles.ConfigVersion(candidate),
		RestartRequired: s.applyLiveRestartRequired(r.Context(), store, candidate),
	}
	writeJSON(w, http.StatusAccepted, response)
}

func (s *Server) handleStartCodexSignIn(w http.ResponseWriter, r *http.Request) {
	ref, _, ok := s.codexAccountRef(w, r)
	if !ok {
		return
	}
	cb := s.codexPortOrError(w)
	if cb == nil {
		return
	}
	state, err := cb.StartCodexSignIn(ref)
	switch {
	case errors.Is(err, ErrCodexSignInRunning):
		writeAPIError(w, http.StatusConflict, "sign_in_running", "a sign-in of "+ref.Name+" is already running")
	case err != nil:
		writeAPIError(w, http.StatusServiceUnavailable, "sign_in_unavailable", truncateText(stripURLs(err.Error()), claudeErrorRunes))
	default:
		writeJSON(w, http.StatusAccepted, state)
	}
}

func (s *Server) handleGetCodexSignIn(w http.ResponseWriter, r *http.Request) {
	ref, _, ok := s.codexAccountRef(w, r)
	if !ok {
		return
	}
	cb := s.codexPortOrError(w)
	if cb == nil {
		return
	}
	writeJSON(w, http.StatusOK, cb.CodexSignInState(ref.Name))
}

func (s *Server) handleCancelCodexSignIn(w http.ResponseWriter, r *http.Request) {
	ref, _, ok := s.codexAccountRef(w, r)
	if !ok {
		return
	}
	cb := s.codexPortOrError(w)
	if cb == nil {
		return
	}
	writeJSON(w, http.StatusOK, cb.CancelCodexSignIn(ref.Name))
}

// handlePutCodexLabel stores the display label of a Codex account as label in
// its table; "" removes it. The built-in account may have one too (REQ-CDX-001).
func (s *Server) handlePutCodexLabel(w http.ResponseWriter, r *http.Request) {
	store := s.configStoreOrError(w)
	if store == nil {
		return
	}
	name := r.PathValue("name")
	if !providerNameRE.MatchString(name) {
		writeProviderIssue(w, "name", "name must match [a-z0-9-]+")
		return
	}
	var body struct {
		Label           *string `json:"label"`
		ExpectedVersion string  `json:"expected_version"`
	}
	if !decodeJSONObject(w, r, providerBodyLimit, &body) {
		return
	}
	path := "providers." + name + ".label"
	if body.Label == nil {
		writeProviderIssue(w, path, "label is required")
		return
	}
	label, issue := validAccountLabel(*body.Label)
	if issue != "" {
		writeProviderIssue(w, path, issue)
		return
	}

	configWriteMu.Lock()
	defer configWriteMu.Unlock()

	file, err := store.ConfigFile(r.Context())
	if err != nil {
		s.logger.Error("web: read config before codex label save", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	if !file.Exists {
		writeAPIError(w, http.StatusConflict, "config_missing", "config.toml does not exist")
		return
	}
	if body.ExpectedVersion != "" && file.Version != body.ExpectedVersion {
		writeAPIError(w, http.StatusConflict, "stale_version", "config.toml changed since it was loaded")
		return
	}
	document, err := parseProviderDocument(file.Raw)
	if err != nil {
		s.logger.Error("web: parse config before codex label save", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	record := providerRecordFromMap(document.Providers[name])
	if name == core.CodexProvider {
		if record.Kind != "" && record.Kind != core.CodexKind {
			writeAPIError(w, http.StatusNotFound, "not_found", "no Codex account named "+name)
			return
		}
		record.Kind = core.CodexKind
	} else if record.Kind != core.CodexKind {
		writeAPIError(w, http.StatusNotFound, "not_found", "no Codex account named "+name)
		return
	}
	record.Label = label
	candidate, changed, err := webfiles.RewriteTable(r.Context(), providerChecker(store), file.Raw,
		"[providers."+name+"]", renderCodexAccountTable(name, record))
	if err != nil {
		s.writeProviderSaveError(w, "save codex label", err)
		return
	}
	restartRequired := !isLiveStore(store)
	if !bytes.Equal(candidate, file.Raw) {
		if err := store.ConfigWrite(r.Context(), candidate); err != nil {
			s.logger.Error("web: write config for codex label save", "error", err)
			writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
			return
		}
		s.auditSave("provider.save", providerConfigPath(file, s.providerHome()), name, changed)
		restartRequired = s.applyLiveRestartRequired(r.Context(), store, candidate)
	}
	writeJSON(w, http.StatusOK, claudeLabelResponse{
		Name: name, Label: label, Version: webfiles.ConfigVersion(candidate), RestartRequired: restartRequired,
	})
}

// handleCodexUsage refreshes the account's windows through the account
// adapter's FetchBalance and answers its row (REQ-CDX-007, API).
func (s *Server) handleCodexUsage(w http.ResponseWriter, r *http.Request) {
	ref, _, ok := s.codexAccountRef(w, r)
	if !ok {
		return
	}
	cb := s.codexPortOrError(w)
	if cb == nil {
		return
	}
	row, err := cb.RefreshCodexUsage(r.Context(), ref)
	if err != nil {
		s.writeRouterError(w, "codex usage", err)
		return
	}
	if row.Windows == nil {
		row.Windows = []CodexWindow{}
	}
	writeJSON(w, http.StatusOK, row)
}

// handleCodexStatus is GET /v1/router/codex (API).
func (s *Server) handleCodexStatus(w http.ResponseWriter, r *http.Request) {
	cb := s.codexPort()
	if cb == nil {
		if s.routerPortOrError(w) == nil {
			return
		}
		writeAPIError(w, http.StatusServiceUnavailable, "router_unavailable", "Codex is not available in this daemon")
		return
	}
	status, err := cb.CodexStatus(r.Context())
	if err != nil {
		s.writeRouterError(w, "codex status", err)
		return
	}
	status.Installed = cb.CodexInstalled(r.Context())
	if status.Accounts == nil {
		status.Accounts = []CodexAccountStatus{}
	}
	s.decorateCodexAccounts(r.Context(), status.Accounts)
	sort.SliceStable(status.Accounts, func(i, j int) bool {
		a, b := status.Accounts[i], status.Accounts[j]
		if a.Builtin != b.Builtin {
			return a.Builtin
		}
		if a.Priority != b.Priority {
			return a.Priority < b.Priority
		}
		return a.Name < b.Name
	})
	writeJSON(w, http.StatusOK, status)
}

// decorateCodexAccounts fills the nil lists and the label from config.toml, so
// a label just saved shows at once.
func (s *Server) decorateCodexAccounts(ctx context.Context, rows []CodexAccountStatus) {
	labels := map[string]string{}
	if s.configStore != nil {
		if file, err := s.configStore.ConfigFile(ctx); err == nil && file.Exists {
			if document, err := parseProviderDocument(file.Raw); err == nil {
				for name, table := range document.Providers {
					if record := providerRecordFromMap(table); record.Kind == core.CodexKind {
						labels[name] = record.Label
					}
				}
			}
		}
	}
	for i := range rows {
		if rows[i].Windows == nil {
			rows[i].Windows = []CodexWindow{}
		}
		if label, ok := labels[rows[i].Name]; ok {
			rows[i].Label = label
		}
	}
}

// putCodexAccount saves a Codex account through PUT /v1/providers/{name}
// (REQ-CDX-001): home (named accounts only), label, disabled, priority, and
// pool. An absent key keeps its stored value.
func (s *Server) putCodexAccount(w http.ResponseWriter, r *http.Request, store ConfigStore, name string, body map[string]json.RawMessage) {
	path := "providers." + name
	builtin := name == core.CodexProvider
	var issues []ConfigIssue
	for _, key := range []string{"base_url", "headers", "api_key", "api_key_env", "config_dir", "auth", "binary", "allow_scheduled"} {
		if _, ok := body[key]; ok {
			issues = append(issues, ConfigIssue{Key: path + "." + key, Message: "not allowed for kind codex"})
		}
	}
	if builtin {
		if _, ok := body["home"]; ok {
			issues = append(issues, ConfigIssue{Key: path + ".home", Message: "codex is built in"})
		}
	}
	if len(issues) > 0 {
		writeProviderIssues(w, issues)
		return
	}
	expected, present, err := providerStringField(body, "expected_version")
	if err != nil || !present || expected == "" {
		writeProviderIssue(w, path+".expected_version", "expected_version is required")
		return
	}
	strs := map[string]*string{}
	bools := map[string]*bool{}
	for _, key := range []string{"home", "label", "disabled", "pool"} {
		raw, ok := body[key]
		if !ok {
			continue
		}
		switch key {
		case "disabled", "pool":
			var value bool
			if err := json.Unmarshal(raw, &value); err != nil {
				writeProviderIssue(w, path+"."+key, key+" must be a boolean")
				return
			}
			bools[key] = &value
		default:
			var value string
			if err := json.Unmarshal(raw, &value); err != nil {
				writeProviderIssue(w, path+"."+key, key+" must be a string")
				return
			}
			value = strings.TrimSpace(value)
			if strings.ContainsAny(value, "\x00\r\n") {
				writeProviderIssue(w, path+"."+key, key+" must be one line")
				return
			}
			strs[key] = &value
		}
	}
	if v := strs["label"]; v != nil {
		label, issue := validAccountLabel(*v)
		if issue != "" {
			writeProviderIssue(w, path+".label", issue)
			return
		}
		strs["label"] = &label
	}
	var priority *int
	if raw, ok := body["priority"]; ok {
		var value int
		if err := json.Unmarshal(raw, &value); err != nil {
			writeProviderIssue(w, path+".priority", "priority must be an integer")
			return
		}
		priority = &value
	}

	configWriteMu.Lock()
	defer configWriteMu.Unlock()

	file, err := store.ConfigFile(r.Context())
	if err != nil {
		s.logger.Error("web: read config before codex account save", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	if !file.Exists {
		writeAPIError(w, http.StatusConflict, "config_missing", "config.toml does not exist")
		return
	}
	if file.Version != expected {
		writeAPIError(w, http.StatusConflict, "stale_version", "config.toml changed since it was loaded")
		return
	}
	document, err := parseProviderDocument(file.Raw)
	if err != nil {
		s.logger.Error("web: parse config before codex account save", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	record := providerRecord{}
	if stored := providerRecordFromMap(document.Providers[name]); stored.Kind == core.CodexKind ||
		(builtin && stored.Kind == "") {
		record = stored
	}
	record.Kind = core.CodexKind
	for key, value := range strs {
		switch key {
		case "home":
			record.Home = *value
		case "label":
			record.Label = *value
		}
	}
	if v := bools["disabled"]; v != nil {
		record.Disabled = *v
	}
	if v := bools["pool"]; v != nil {
		record.Pool = v
	}
	if priority != nil {
		record.Priority = priority
	}
	candidate, changed, err := webfiles.RewriteTable(r.Context(), providerChecker(store), file.Raw,
		"[providers."+name+"]", renderCodexAccountTable(name, record))
	if err != nil {
		s.writeProviderSaveError(w, "save codex account", err)
		return
	}
	home := ""
	if !builtin {
		home = s.codexHome(name, record)
		if err := os.MkdirAll(home, 0o700); err != nil {
			writeProviderIssue(w, path+".home", "cannot create the account folder: "+err.Error())
			return
		}
	}
	configChanged := !bytes.Equal(candidate, file.Raw)
	restartRequired := !isLiveStore(store)
	if configChanged {
		if err := store.ConfigWrite(r.Context(), candidate); err != nil {
			s.logger.Error("web: write config for codex account save", "error", err)
			writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
			return
		}
		s.auditSave("provider.save", providerConfigPath(file, s.providerHome()), name, changed)
		restartRequired = s.applyLiveRestartRequired(r.Context(), store, candidate)
	}
	// Spec 88 REQ-WCX-002: share a named account's conversations and
	// settings with the owner's; the built-in account (home "") is left alone.
	s.shareCodexAccount(name, home)
	writeJSON(w, http.StatusOK, providerSaveResponse{
		Name: name, Version: webfiles.ConfigVersion(candidate), RestartRequired: restartRequired, Home: home,
	})
}

// codexBuiltinListed reports whether the built-in account's models belong in
// the pickers: the codex binary is found, or the owner's auth.json exists
// (REQ-CDX-009).
func (s *Server) codexBuiltinListed(ctx context.Context, document providerDocument) bool {
	cb, ok := s.routerPort().(CodexBackend)
	if !ok {
		return false
	}
	if cb.CodexInstalled(ctx) {
		return true
	}
	record := providerRecordFromMap(document.Providers[core.CodexProvider])
	home := s.codexHome(core.CodexProvider, record)
	if home == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(home, "auth.json"))
	return err == nil
}

// codexListable returns the Codex accounts whose models belong in the pickers
// (REQ-CDX-009): the built-in account when codex is installed or its auth.json
// exists, and a named account only when it is signed in.
func (s *Server) codexListable(ctx context.Context, document providerDocument) map[string]bool {
	out := map[string]bool{}
	cb, ok := s.routerPort().(CodexBackend)
	if !ok {
		return out
	}
	if s.codexBuiltinListed(ctx, document) {
		out[core.CodexProvider] = true
	}
	status, err := cb.CodexStatus(ctx)
	if err != nil {
		s.logger.Warn("web: codex accounts for model choices", "error", err)
		return out
	}
	for _, row := range status.Accounts {
		if row.Name == core.CodexProvider || !row.SignedIn {
			continue
		}
		if providerRecordFromMap(document.Providers[row.Name]).Kind == core.CodexKind {
			out[row.Name] = true
		}
	}
	return out
}

// codexChoices returns the picker entries of Codex models (REQ-CDX-009), one
// group "ChatGPT", labeled "ChatGPT · <model>" by the adapter. Nothing when
// the backend has no Codex, the built-in account is not installed and has no
// login, and no named account is signed in.
func (s *Server) codexChoices(ctx context.Context, document providerDocument, accounts []string) []routerChoiceJSON {
	port := s.routerPort()
	if _, ok := port.(CodexBackend); !ok {
		return nil
	}
	listable := s.codexListable(ctx, document)
	builtin := providerRecordFromMap(document.Providers[core.CodexProvider])
	names := make([]string, 0, len(accounts)+1)
	seen := map[string]bool{}
	if !builtin.Disabled && listable[core.CodexProvider] {
		names = append(names, core.CodexProvider)
		seen[core.CodexProvider] = true
	}
	for _, name := range accounts {
		if name == core.CodexProvider || seen[name] || !listable[name] {
			continue
		}
		names = append(names, name)
		seen[name] = true
	}
	if len(names) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, routerModelsTimeout)
	defer cancel()
	var out []routerChoiceJSON
	for _, name := range names {
		list, err := port.RouterModels(ctx, name, false)
		if err != nil {
			s.logger.Warn("web: codex models", "account", name, "error", err)
			continue
		}
		for _, model := range list.Models {
			label := model.Name
			if label == "" {
				label = "ChatGPT · " + model.ID
			}
			out = append(out, modelChoice(model, label, codexChoiceGroup))
		}
	}
	return out
}

// codexShareAllowed mirrors the Workbench share gate (spec 88 REQ-WCX-002):
// the main daemon on the owner's default Lana home, or LANA_SHARE_HISTORY=1.
func (s *Server) codexShareAllowed() bool {
	if strings.TrimSpace(os.Getenv("LANA_SHARE_HISTORY")) == "1" {
		return true
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return false
	}
	lanaHome := s.providerHome()
	if lanaHome == "" {
		return false
	}
	return filepath.Clean(lanaHome) == filepath.Join(home, ".lana")
}

// shareCodexAccount links an added account's shared Codex items to the
// owner's (spec 88 REQ-WCX-002). The built-in account (home "") is a no-op,
// and a failure is only logged: it never fails the save.
func (s *Server) shareCodexAccount(name, home string) {
	if home == "" || !s.codexShareAllowed() {
		return
	}
	owner := claudeshare.CodexOwnerHome()
	if owner == "" {
		return
	}
	if err := claudeshare.ShareCodexHome(owner, home); err != nil {
		s.logger.Warn("web: share Codex home", "account", name, "home", home, "error", err)
	}
}
