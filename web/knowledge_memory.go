package web

import (
	"context"
	"errors"
	"io/fs"
	"net/http"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/sharedmemory"
)

// The local owner can review a note without granting agents access to
// another workspace. Only explicit publication crosses into the shared wiki.
func (s *Server) registerKnowledgeMemoryRoutes() {
	s.Handle("GET /v1/knowledge/memory/projects", s.refuseRemote(http.HandlerFunc(s.memoryProjects)))
	s.Handle("GET /v1/knowledge/memory/notes", s.refuseRemote(http.HandlerFunc(s.memoryNotes)))
	s.Handle("GET /v1/knowledge/memory/note", s.refuseRemote(http.HandlerFunc(s.memoryNote)))
	s.Handle("POST /v1/knowledge/memory/publish", s.refuseRemote(http.HandlerFunc(s.publishMemory)))
}

func memoryError(w http.ResponseWriter, err error) {
	if errors.Is(err, sharedmemory.ErrUnbound) || errors.Is(err, fs.ErrNotExist) {
		writeAPIError(w, 404, "not_found", "Project or note unavailable.")
		return
	}
	writeAPIError(w, 500, "internal_error", "Could not read shared memory.")
}

func (s *Server) memoryProjects(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ps, err := sharedmemory.OwnerProjects(s.agentHome())
	if err != nil {
		memoryError(w, err)
		return
	}
	writeJSON(w, 200, ps)
}

func (s *Server) memoryNotes(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q := r.URL.Query()
	notes, err := sharedmemory.OwnerNotes(r.Context(), s.agentHome(), q.Get("project"), q.Get("q"))
	if err != nil {
		memoryError(w, err)
		return
	}
	writeJSON(w, 200, notes)
}

func (s *Server) memoryNote(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q := r.URL.Query()
	n, err := sharedmemory.ReadOwnerNote(s.agentHome(), q.Get("project"), q.Get("id"))
	if err != nil {
		memoryError(w, err)
		return
	}
	writeJSON(w, 200, n)
}

type sourcePublisher interface {
	PublishSource(ctx context.Context, agent, title string, data []byte) (core.KnowledgeIngestResult, error)
}

func (s *Server) publishMemory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var in struct {
		Project  string `json:"project"`
		ID       string `json:"id"`
		Revision string `json:"revision"`
	}
	if !decodeJSONObject(w, r, 2048, &in) {
		return
	}
	n, err := sharedmemory.ReadOwnerNote(s.agentHome(), in.Project, in.ID)
	if err != nil {
		memoryError(w, err)
		return
	}
	if n.Revision != in.Revision || !n.Active {
		writeAPIError(w, 409, "conflict", "Note changed or expired. Refresh and review it again.")
		return
	}
	title, data := n.WikiSource(in.Project)
	s.saveKnowledgeSource(w, r, title, data)
}

func (s *Server) saveKnowledgeSource(w http.ResponseWriter, r *http.Request, title string, data []byte) {
	publisher, ok := s.knowledgeBackend.(sourcePublisher)
	if !ok {
		writeAPIError(w, 503, "unavailable", "Knowledge is unavailable.")
		return
	}
	status, err := s.knowledgeBackend.KnowledgeStatus(r.Context())
	if err != nil || !status.Available || status.Agent == "" {
		writeAPIError(w, 503, "unavailable", "Configure a knowledge agent before adding a source.")
		return
	}
	result, err := publisher.PublishSource(r.Context(), status.Agent, title, data)
	if err != nil {
		s.writeKnowledgeDomainError(w, "publish source", err)
		return
	}
	writeJSON(w, 200, map[string]any{"path": result.Path, "queued": result.Queued, "duplicate": result.Duplicate})
}
