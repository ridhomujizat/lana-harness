package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/llmcall"
	"github.com/ridhomujizat/lana-harness/internal/webfiles"
)

// The local readiness words of API-WBA-002.
const (
	workbenchReadySignedIn   = "signed_in"
	workbenchReadySignedOut  = "signed_out"
	workbenchReadyKeySet     = "key_set"
	workbenchReadyKeyMissing = "key_missing"
	workbenchReadyUnknown    = "unknown"
)

// workbenchOptionChoice is an account or model choice of API-WBA-002.
type workbenchOptionChoice struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// workbenchOptionPermission is one permission mode choice of API-WBA-002.
type workbenchOptionPermission struct {
	ID            string `json:"id"`
	Label         string `json:"label"`
	NeedsFullAuto bool   `json:"needs_full_auto,omitempty"`
}

// workbenchOptionFixed is the fixed text of a part a tool does not let choose
// (API-WBA-002). Fixed.account is "" when the account can be chosen.
type workbenchOptionFixed struct {
	Account string `json:"account"`
}

// workbenchOptionAgent is one coding agent row of API-WBA-002.
type workbenchOptionAgent struct {
	ID          string                      `json:"id"`
	Name        string                      `json:"name"`
	Installed   bool                        `json:"installed"`
	Ready       string                      `json:"ready"`
	Accounts    []workbenchOptionChoice     `json:"accounts"`
	Models      []workbenchOptionChoice     `json:"models"`
	Permissions []workbenchOptionPermission `json:"permissions"`
	Fixed       workbenchOptionFixed        `json:"fixed"`
	Limits      []string                    `json:"limits"`
}

// workbenchOptionsResponse is the answer of GET /v1/agents/workbench-options
// (API-WBA-002).
type workbenchOptionsResponse struct {
	Agents []workbenchOptionAgent `json:"agents"`
}

func (s *Server) registerWorkbenchOptionsRoutes() {
	s.Handle("GET /v1/agents/workbench-options", http.HandlerFunc(s.handleWorkbenchOptions))
}

// workbenchOptionRuntime is the live state read from the backend ports.
type workbenchOptionRuntime struct {
	claudeStatus    *ClaudeAgentStatus
	claudeInstalled bool
	claudePort      bool
	codexStatus     *CodexStatus
	codexInstalled  bool
	codexPort       bool
	agyStatus       *AntigravityStatus
	agyInstalled    bool
	agyPort         bool
}

// handleWorkbenchOptions serves GET /v1/agents/workbench-options (API-WBA-002):
// the six coding agents with their local install and sign-in state, accounts,
// models, permission modes, fixed parts and limits.
func (s *Server) handleWorkbenchOptions(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	document := s.workbenchOptionsDocument(ctx)
	runtime := s.workbenchOptionRuntimeState(ctx)
	home := workbenchUserHome()
	agents := make([]workbenchOptionAgent, 0, len(core.WorkbenchAgentIDs()))
	for _, id := range core.WorkbenchAgentIDs() {
		agents = append(agents, s.workbenchOptionFor(ctx, id, document, runtime, home))
	}
	writeJSON(w, http.StatusOK, workbenchOptionsResponse{Agents: agents})
}

func (s *Server) workbenchOptionsDocument(ctx context.Context) providerDocument {
	if s.configStore == nil {
		return providerDocument{}
	}
	file, err := s.configStore.ConfigFile(ctx)
	if err != nil || !file.Exists {
		return providerDocument{}
	}
	document, err := parseProviderDocument(file.Raw)
	if err != nil {
		return providerDocument{}
	}
	return document
}

// workbenchRouterPort returns the Router port from either SetRouterBackend or
// a Backend that implements it.
func (s *Server) workbenchRouterPort() RouterBackend {
	if port := s.routerPort(); port != nil {
		return port
	}
	if s.backend != nil {
		if port, ok := s.backend.(RouterBackend); ok {
			return port
		}
	}
	return nil
}

// claudeCodePort returns the Claude Code installed port, or nil.
func (s *Server) claudeCodePort() ClaudeCodeBackend {
	if port := s.workbenchRouterPort(); port != nil {
		if claude, ok := port.(ClaudeCodeBackend); ok {
			return claude
		}
	}
	if s.backend != nil {
		if claude, ok := s.backend.(ClaudeCodeBackend); ok {
			return claude
		}
	}
	return nil
}

func (s *Server) workbenchOptionRuntimeState(ctx context.Context) workbenchOptionRuntime {
	var st workbenchOptionRuntime
	if port := s.claudeCodePort(); port != nil {
		st.claudePort = true
		st.claudeInstalled = port.ClaudeCodeInstalled(ctx)
	}
	if port := s.workbenchRouterPort(); port != nil && (!st.claudePort || st.claudeInstalled) {
		if status, err := port.ClaudeAgentStatus(ctx); err == nil {
			st.claudeStatus = &status
		} else {
			s.logger.Debug("web: workbench options claude status", "error", err)
		}
	}
	if port := s.codexPort(); port != nil {
		st.codexPort = true
		st.codexInstalled = port.CodexInstalled(ctx)
		if status, err := port.CodexStatus(ctx); err == nil {
			st.codexStatus = &status
		} else {
			s.logger.Debug("web: workbench options codex status", "error", err)
		}
	}
	if port := s.agyPort(); port != nil {
		st.agyPort = true
		st.agyInstalled = port.AntigravityInstalled(ctx)
		if st.agyInstalled {
			if status, err := port.AntigravityStatus(ctx); err == nil {
				st.agyStatus = &status
			} else {
				s.logger.Debug("web: workbench options antigravity status", "error", err)
			}
		}
	}
	return st
}

func (s *Server) workbenchOptionFor(ctx context.Context, id string, document providerDocument, runtime workbenchOptionRuntime, home string) workbenchOptionAgent {
	row := workbenchOptionAgent{
		ID:          id,
		Name:        workbenchAgentName(id),
		Ready:       workbenchReadyUnknown,
		Accounts:    []workbenchOptionChoice{},
		Models:      []workbenchOptionChoice{},
		Permissions: []workbenchOptionPermission{},
		Fixed:       workbenchOptionFixed{Account: workbenchFixedAccount(id)},
		Limits:      workbenchLimits(id),
	}
	for _, item := range core.WorkbenchPermissionsFor(id) {
		row.Permissions = append(row.Permissions, workbenchOptionPermission{
			ID:            item.ID,
			Label:         item.Label,
			NeedsFullAuto: item.NeedsFullAuto,
		})
	}
	switch id {
	case core.WorkbenchAgentClaudeCode:
		row.Accounts = workbenchConfiguredAccounts(document, core.ClaudeCodeKind, "")
		row.Models = workbenchClaudeCodeModels(document)
		row.Installed = runtime.claudeInstalled
		if !runtime.claudePort {
			row.Installed = workbenchBinaryFound(providerRecordFromMap(document.Builtin).Binary, "claude")
		}
		row.Ready = s.workbenchClaudeReady(document, runtime)
	case core.WorkbenchAgentCodex:
		row.Accounts = workbenchConfiguredAccounts(document, core.CodexKind, core.CodexProvider)
		row.Models = workbenchCodexModels()
		row.Installed = runtime.codexInstalled
		if !runtime.codexPort {
			row.Installed = workbenchLookPath("codex")
		}
		row.Ready = s.workbenchCodexReady(runtime, home)
	case core.WorkbenchAgentAntigravity:
		row.Accounts = workbenchConfiguredAccounts(document, core.AntigravityKind, "")
		row.Installed = runtime.agyInstalled
		if !runtime.agyPort {
			row.Installed = workbenchBinaryFound(providerRecordFromMap(document.AgyBuiltin).Binary, "agy")
		}
		row.Ready = workbenchAntigravityReady(runtime)
	case core.WorkbenchAgentCommandCode:
		row.Installed = workbenchLookPath("cmd")
		row.Ready = workbenchCommandCodeReady(home)
	case core.WorkbenchAgentOMP:
		row.Accounts = workbenchOMPProfiles(home)
		row.Installed = workbenchLookPath("omp")
		row.Ready = workbenchOMPReady(home)
	case core.WorkbenchAgentDSH:
		row.Installed = workbenchLookPath("dsh")
		row.Ready = s.workbenchDSHReady()
	}
	return row
}

func workbenchAgentName(id string) string {
	switch id {
	case core.WorkbenchAgentClaudeCode:
		return "Claude Code"
	case core.WorkbenchAgentCodex:
		return "Codex"
	case core.WorkbenchAgentAntigravity:
		return "Antigravity"
	case core.WorkbenchAgentCommandCode:
		return "Command Code"
	case core.WorkbenchAgentOMP:
		return "OMP"
	case core.WorkbenchAgentDSH:
		return "dsh"
	}
	return id
}

func workbenchFixedAccount(id string) string {
	switch id {
	case core.WorkbenchAgentCommandCode:
		return "Own sign-in"
	case core.WorkbenchAgentDSH:
		return "API key"
	}
	return ""
}

// workbenchLimits returns the gaps of the capability table of REQ-WBA-071 as
// short sentences.
func workbenchLimits(id string) []string {
	switch id {
	case core.WorkbenchAgentCommandCode:
		return []string{
			"No account to choose: it uses its own sign-in.",
			"Images can only be sent in the terminal.",
		}
	case core.WorkbenchAgentOMP:
		return []string{"Images can only be sent in the terminal."}
	case core.WorkbenchAgentDSH:
		return []string{
			"The terminal is a simple view made by Lana.",
			"Questions have no options: it asks in text.",
			"No account to choose: it uses the API key.",
			"No permission mode to choose: it always asks.",
			"Images cannot be sent.",
		}
	}
	return []string{}
}

// workbenchConfiguredAccounts returns the named accounts of kind from the
// config, excluding the built-in account (represented by ""). Disabled accounts
// are not offered.
func workbenchConfiguredAccounts(document providerDocument, kind, skip string) []workbenchOptionChoice {
	out := []workbenchOptionChoice{}
	for _, name := range sortedMapKeys(document.Providers) {
		if name == skip {
			continue
		}
		table := document.Providers[name]
		if mapProviderString(table, "kind") != kind {
			continue
		}
		record := providerRecordFromMap(table)
		if record.Disabled {
			continue
		}
		label := record.Label
		if label == "" {
			label = name
		}
		out = append(out, workbenchOptionChoice{ID: name, Label: label})
	}
	return out
}

func workbenchClaudeCodeModels(document providerDocument) []workbenchOptionChoice {
	out := []workbenchOptionChoice{}
	seen := map[string]bool{}
	add := func(id, label string) {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		if label == "" {
			label = id
		}
		out = append(out, workbenchOptionChoice{ID: id, Label: label})
	}
	for _, alias := range llmcall.ClaudeCodeAliases {
		add(alias, workbenchTitle(alias))
	}
	for _, id := range mapProviderStrings(document.Router, "claude_code_models") {
		add(id, id)
	}
	return out
}

func workbenchTitle(value string) string {
	if value == "" {
		return value
	}
	return strings.ToUpper(value[:1]) + value[1:]
}

// workbenchCodexModels mirrors the built-in Codex model list (providers/codex).
func workbenchCodexModels() []workbenchOptionChoice {
	return []workbenchOptionChoice{
		{ID: "gpt-6.2-sol", Label: "GPT-6.2 Sol"},
		{ID: "gpt-6.2-astra", Label: "GPT-6.2 Astra"},
		{ID: "gpt-6.1-terra", Label: "GPT-6.1 Terra"},
		{ID: "gpt-6.1-sol", Label: "GPT-6.1 Sol"},
		{ID: "gpt-6-astra", Label: "GPT-6 Astra"},
		{ID: "gpt-6-sol", Label: "GPT-6 Sol"},
		{ID: "gpt-6-luna", Label: "GPT-6 Luna"},
		{ID: "gpt-5.6-luna", Label: "GPT-5.6 Luna"},
	}
}

// workbenchOMPProfiles lists the omp profiles under ~/.omp/profiles as account
// choices (REQ-WBA-003).
func workbenchOMPProfiles(home string) []workbenchOptionChoice {
	out := []workbenchOptionChoice{}
	if home == "" {
		return out
	}
	entries, err := os.ReadDir(filepath.Join(home, ".omp", "profiles"))
	if err != nil {
		return out
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		out = append(out, workbenchOptionChoice{ID: name, Label: name})
	}
	return out
}

func (s *Server) workbenchClaudeReady(document providerDocument, runtime workbenchOptionRuntime) string {
	builtin := providerRecordFromMap(document.Builtin)
	if builtin.Auth == core.RuntimeAuthAPIKey {
		if s.workbenchSecretSet(builtin.APIKeyEnv) {
			return workbenchReadyKeySet
		}
		return workbenchReadyKeyMissing
	}
	if runtime.claudeStatus != nil {
		if runtime.claudeStatus.LoggedIn {
			return workbenchReadySignedIn
		}
		for _, account := range runtime.claudeStatus.Accounts {
			if account.LoggedIn && !account.Disabled {
				return workbenchReadySignedIn
			}
		}
		return workbenchReadySignedOut
	}
	return workbenchReadyUnknown
}

func (s *Server) workbenchCodexReady(runtime workbenchOptionRuntime, home string) string {
	if runtime.codexStatus != nil {
		have := false
		for _, account := range runtime.codexStatus.Accounts {
			have = true
			if account.SignedIn && !account.Disabled {
				return workbenchReadySignedIn
			}
		}
		if have {
			return workbenchReadySignedOut
		}
	}
	if home == "" {
		return workbenchReadyUnknown
	}
	codexHome := llmcall.CodexHomeDir(s.providerHome(), core.CodexProvider, core.ProviderConfig{})
	authPath := filepath.Join(codexHome, "auth.json")
	if workbenchCodexAuthSignedIn(authPath) {
		return workbenchReadySignedIn
	}
	if _, err := os.Stat(authPath); err == nil {
		return workbenchReadySignedOut
	}
	if runtime.codexInstalled {
		return workbenchReadySignedOut
	}
	return workbenchReadyUnknown
}

func workbenchCodexAuthSignedIn(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var doc struct {
		AuthMode string                     `json:"auth_mode"`
		Tokens   map[string]json.RawMessage `json:"tokens"`
	}
	if json.Unmarshal(data, &doc) != nil {
		return false
	}
	if doc.AuthMode != "" && doc.AuthMode != "chatgpt" {
		return false
	}
	raw, ok := doc.Tokens["access_token"]
	if !ok {
		return false
	}
	var token string
	return json.Unmarshal(raw, &token) == nil && token != ""
}

func workbenchAntigravityReady(runtime workbenchOptionRuntime) string {
	if runtime.agyStatus != nil {
		have := false
		for _, account := range runtime.agyStatus.Accounts {
			have = true
			if account.SignedIn && !account.Disabled {
				return workbenchReadySignedIn
			}
		}
		if have {
			return workbenchReadySignedOut
		}
	}
	if runtime.agyInstalled {
		return workbenchReadySignedOut
	}
	return workbenchReadyUnknown
}

func workbenchCommandCodeReady(home string) string {
	if home == "" {
		return workbenchReadyUnknown
	}
	data, err := os.ReadFile(filepath.Join(home, ".commandcode", "auth.json"))
	if err != nil {
		return workbenchReadySignedOut
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return workbenchReadySignedOut
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(trimmed, &fields) == nil && len(fields) == 0 {
		return workbenchReadySignedOut
	}
	return workbenchReadySignedIn
}

func workbenchOMPReady(home string) string {
	if home == "" {
		return workbenchReadyUnknown
	}
	if workbenchOMPAgentSignedIn(filepath.Join(home, ".omp", "agent")) {
		return workbenchReadySignedIn
	}
	profiles := filepath.Join(home, ".omp", "profiles")
	if entries, err := os.ReadDir(profiles); err == nil {
		for _, entry := range entries {
			if entry.IsDir() && workbenchOMPAgentSignedIn(filepath.Join(profiles, entry.Name(), "agent")) {
				return workbenchReadySignedIn
			}
		}
	}
	if workbenchOMPEnvFileHasKey(filepath.Join(home, ".omp", "agent", ".env")) ||
		workbenchOMPEnvFileHasKey(filepath.Join(home, ".omp", ".env")) {
		return workbenchReadyKeySet
	}
	for _, name := range []string{
		"ANTHROPIC_API_KEY", "ANTHROPIC_OAUTH_TOKEN", "OPENAI_API_KEY", "GEMINI_API_KEY",
		"DEEPSEEK_API_KEY", "OPENROUTER_API_KEY", "GROQ_API_KEY", "XAI_API_KEY",
	} {
		if value, ok := os.LookupEnv(name); ok && strings.TrimSpace(value) != "" {
			return workbenchReadyKeySet
		}
	}
	return workbenchReadySignedOut
}

func workbenchOMPAgentSignedIn(agentDir string) bool {
	info, err := os.Stat(filepath.Join(agentDir, "agent.db"))
	return err == nil && !info.IsDir() && info.Size() > 0
}

func workbenchOMPEnvFileHasKey(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if strings.HasSuffix(key, "_API_KEY") || strings.HasSuffix(key, "_OAUTH_TOKEN") {
			return true
		}
	}
	return false
}

func (s *Server) workbenchDSHReady() string {
	if s.workbenchSecretSet("DEEPSEEK_API_KEY") {
		return workbenchReadyKeySet
	}
	return workbenchReadyKeyMissing
}

// workbenchSecretSet reports whether name has a non-empty value in the process
// environment or secrets.env, without returning the value.
func (s *Server) workbenchSecretSet(name string) bool {
	if name == "" {
		return false
	}
	if value, ok := os.LookupEnv(name); ok && strings.TrimSpace(value) != "" {
		return true
	}
	home := s.providerHome()
	if home == "" {
		return false
	}
	values, err := webfiles.ReadSecrets(secretsPath(home))
	if err != nil {
		return false
	}
	return strings.TrimSpace(values[name]) != ""
}

func workbenchUserHome() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

func workbenchLookPath(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

// workbenchBinaryFound reports whether bin (with a leading ~ expanded) exists,
// else whether fallback is on PATH.
func workbenchBinaryFound(bin, fallback string) bool {
	if bin == "" {
		return workbenchLookPath(fallback)
	}
	if strings.HasPrefix(bin, "~/") {
		if home := workbenchUserHome(); home != "" {
			bin = filepath.Join(home, bin[2:])
		}
	}
	info, err := os.Stat(bin)
	return err == nil && !info.IsDir()
}
