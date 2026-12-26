package web

import (
	"net/http"
	"slices"
	"strings"

	"github.com/ridhomujizat/lana-harness/internal/memoryagents"
	"github.com/ridhomujizat/lana-harness/internal/sharedmemory"
)

// CodingAgentsConfig says which coding agents of this laptop Lana can set up
// (spec 97 REQ-MSY-050). The Workbench hooks come from AgentHookConfig.
type CodingAgentsConfig struct {
	Binary string
	// Agents runs on every request, so an agent or an account that was added
	// later shows without a restart.
	Agents func() []memoryagents.Agent
	// Allowed is false for a daemon that must not touch the owner's agents: a
	// dev, scratch or test daemon.
	Allowed bool
}

// SetCodingAgents installs the setup of Settings > Hooks.
func (s *Server) SetCodingAgents(cfg CodingAgentsConfig) {
	s.mu.Lock()
	s.codingAgents = cfg
	s.mu.Unlock()
}

func (s *Server) registerCodingAgentRoutes() {
	s.Handle("GET /v1/coding-agents", http.HandlerFunc(s.getCodingAgents))
	s.Handle("PUT /v1/coding-agents", http.HandlerFunc(s.putCodingAgent))
}

func (s *Server) codingAgentsConfig() (CodingAgentsConfig, []memoryagents.Agent) {
	s.mu.Lock()
	cfg := s.codingAgents
	s.mu.Unlock()
	if cfg.Agents == nil {
		return cfg, nil
	}
	return cfg, cfg.Agents()
}

// The parts of the setup, as codingAgentView names them.
const (
	partWorkbench = "workbench"
	partMemory    = "memory"
)

type codingAgentView struct {
	ID    string `json:"id"`
	State string `json:"state"`
	// Missing lists the parts that are not installed or not up to date.
	Missing []string `json:"missing"`
	Error   string   `json:"error,omitempty"`
}

// hookKind is the kind of the Workbench hook folders of an agent.
func hookKind(reader string) string {
	if reader == "agy" {
		return AgentHookAntigravity
	}
	return reader
}

// workbenchHookFoldersOf returns the Workbench hook folders of one agent.
func (s *Server) workbenchHookFoldersOf(reader string) (string, []AgentHookFolder) {
	cfg, _ := s.agentHookConfig()
	return cfg.Binary, slices.DeleteFunc(agentHookFolders(cfg), func(f AgentHookFolder) bool {
		return f.kind() != hookKind(reader)
	})
}

func (s *Server) codingAgentView(a memoryagents.Agent, binary string) codingAgentView {
	view := codingAgentView{ID: a.Reader, State: memoryagents.Absent, Missing: []string{}}
	if !a.Found {
		return view
	}
	var problems []string
	some, workbench := false, true
	hookBinary, folders := s.workbenchHookFoldersOf(a.Reader)
	for _, f := range folders {
		installed, err := f.installed(hookBinary)
		if err != nil {
			problems = append(problems, f.Dir+": "+agentHookErrorText(err))
		}
		some, workbench = some || installed, workbench && installed
	}
	memory, err := a.State(binary)
	if err != nil {
		problems = append(problems, err.Error())
	}
	some = some || memory == memoryagents.Installed || memory == memoryagents.Outdated
	if !workbench {
		view.Missing = append(view.Missing, partWorkbench)
	}
	if memory != memoryagents.Installed {
		view.Missing = append(view.Missing, partMemory)
	}
	switch {
	case len(view.Missing) == 0:
		view.State = memoryagents.Installed
	case some:
		view.State = memoryagents.Outdated
	default:
		view.State = memoryagents.None
	}
	view.Error = strings.Join(problems, "; ")
	return view
}

func (s *Server) getCodingAgents(w http.ResponseWriter, _ *http.Request) {
	s.agentHookMu.Lock()
	defer s.agentHookMu.Unlock()
	s.writeCodingAgents(w, "", "")
}

// writeCodingAgents answers with every agent. failed goes to the row of id.
func (s *Server) writeCodingAgents(w http.ResponseWriter, id, failed string) {
	cfg, agents := s.codingAgentsConfig()
	out := struct {
		Allowed  bool              `json:"allowed"`
		Projects int               `json:"projects"`
		Agents   []codingAgentView `json:"agents"`
	}{Allowed: cfg.Allowed, Agents: []codingAgentView{}}
	if ps, err := sharedmemory.OwnerProjects(s.agentHome()); err == nil {
		out.Projects = len(ps)
	}
	for _, a := range agents {
		view := s.codingAgentView(a, cfg.Binary)
		if a.Reader == id && failed != "" {
			view.Error = failed
		}
		out.Agents = append(out.Agents, view)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) putCodingAgent(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID      string `json:"id"`
		Install *bool  `json:"install"`
	}
	if !decodeJSONObject(w, r, 1024, &in) {
		return
	}
	if in.Install == nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "install is required")
		return
	}
	cfg, agents := s.codingAgentsConfig()
	if !cfg.Allowed {
		writeAPIError(w, http.StatusConflict, "not_allowed", "Only the main Lana on this laptop can set up the coding agents.")
		return
	}
	i := slices.IndexFunc(agents, func(a memoryagents.Agent) bool { return a.Reader == in.ID })
	if i < 0 {
		writeAPIError(w, http.StatusNotFound, "not_found", "Unknown agent.")
		return
	}
	s.agentHookMu.Lock()
	defer s.agentHookMu.Unlock()
	failed := strings.Join(s.setUpCodingAgent(agents[i], cfg.Binary, *in.Install), "; ")
	if failed != "" {
		s.logger.Warn("web: set up coding agent", "agent", in.ID, "install", *in.Install, "error", failed)
	}
	s.writeCodingAgents(w, in.ID, failed)
}

// setUpCodingAgent installs or removes every part of one agent and returns what
// failed. One failed file does not stop the others. The caller holds
// agentHookMu.
func (s *Server) setUpCodingAgent(a memoryagents.Agent, binary string, install bool) []string {
	if !a.Found {
		return []string{"the agent is not on this laptop"}
	}
	// The switch goes first: the daemon installs the Workbench hooks again on
	// every start for the agents that are on.
	if err := s.switchAgentHook(hookKind(a.Reader), install); err != nil {
		return []string{err.Error()}
	}
	if a.Reader == "claude" {
		if install {
			s.ensureWorkbenchTaskMCP()
		} else {
			s.removeWorkbenchTaskMCP()
		}
	}
	var problems []string
	hookBinary, folders := s.workbenchHookFoldersOf(a.Reader)
	for _, f := range folders {
		change := f.remove
		if install {
			change = func() error { return f.install(hookBinary) }
		}
		if err := change(); err != nil {
			problems = append(problems, f.Dir+": "+agentHookErrorText(err))
		}
	}
	memory := a.Remove
	if install {
		memory = func() error { return a.Install(binary) }
	}
	if err := memory(); err != nil {
		problems = append(problems, err.Error())
	}
	return problems
}
