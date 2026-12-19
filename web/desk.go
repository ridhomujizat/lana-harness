package web

import (
	"errors"
	"net/http"
)

type deskProjectJSON struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Role string `json:"role"`
}

type agentDeskResponse struct {
	Desk
	Projects []deskProjectJSON `json:"projects"`
}

// registerDeskRoutes installs the agent desk route. Handle applies the owner
// cookie, host, origin and CSRF checks.
func (s *Server) registerDeskRoutes() {
	s.Handle("GET /v1/agents/{name}/desk", http.HandlerFunc(s.handleAgentDesk))
}

func (s *Server) handleAgentDesk(w http.ResponseWriter, r *http.Request) {
	port, store := s.projectStoreOrError(w)
	if port == nil {
		return
	}
	name := r.PathValue("name")
	if !port.AgentExists(name) {
		writeAPIError(w, http.StatusNotFound, "agent_not_found", "agent not found")
		return
	}
	desk, err := port.AgentDesk(r.Context(), name)
	if err != nil {
		if errors.Is(err, ErrUnknownAgent) {
			writeAPIError(w, http.StatusNotFound, "agent_not_found", "agent not found")
			return
		}
		s.writeProjectError(w, "agent desk", err)
		return
	}
	if desk.Items == nil {
		desk.Items = []DeskItem{}
	}
	if desk.Detected == nil {
		desk.Detected = []DeskFolder{}
	}
	list, err := store.List()
	if err != nil {
		s.writeProjectError(w, "agent desk projects", err)
		return
	}
	rows := make([]deskProjectJSON, 0)
	for _, p := range list {
		role := ""
		switch {
		case p.Lead == name:
			role = "lead"
		case p.HasAgent(name):
			role = "member"
		}
		if role == "" {
			continue
		}
		rows = append(rows, deskProjectJSON{ID: p.ID, Name: p.Name, Role: role})
	}
	writeJSON(w, http.StatusOK, agentDeskResponse{Desk: desk, Projects: rows})
}
