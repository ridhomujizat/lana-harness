package web

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/secretlike"
)

type libraryBackend interface{ KnowledgeLibrary() core.KnowledgeLibrary }
type articleClipper interface {
	ClipArticle(context.Context, string) (string, string, error)
}

func (s *Server) registerLibraryRoutes() {
	for _, pattern := range []string{
		"GET /v1/knowledge/sources", "GET /v1/knowledge/source", "GET /v1/knowledge/pdf",
		"GET /v1/knowledge/rules", "PUT /v1/knowledge/rules",
	} {
		s.Handle(pattern, s.refuseRemote(http.HandlerFunc(s.libraryRequest)))
	}
	s.Handle("GET /v1/knowledge/search", http.HandlerFunc(s.searchKnowledge))
	s.Handle("POST /v1/knowledge/sources", s.refuseRemote(http.HandlerFunc(s.createSource)))
	s.Handle("POST /v1/knowledge/clip", s.refuseRemote(http.HandlerFunc(s.clipArticle)))
}

func (s *Server) libraryRequest(w http.ResponseWriter, r *http.Request) {
	b, ok := s.knowledgeBackend.(libraryBackend)
	var lib core.KnowledgeLibrary
	if ok {
		lib = b.KnowledgeLibrary()
	}
	if lib == nil {
		writeAPIError(w, 503, "unavailable", "Knowledge is unavailable.")
		return
	}
	var result any
	var err error
	path := r.URL.Query().Get("path")
	switch r.URL.Path {
	case "/v1/knowledge/sources":
		result, err = lib.LibrarySources(r.Context())
	case "/v1/knowledge/source":
		var offset int64
		if raw := r.URL.Query().Get("offset"); raw != "" {
			offset, err = strconv.ParseInt(raw, 10, 64)
			if err != nil || offset < 0 || offset > 30<<20 {
				writeAPIError(w, 400, "invalid_request", "Invalid reading position.")
				return
			}
		}
		result, err = lib.LibrarySource(r.Context(), path, offset)
	case "/v1/knowledge/pdf":
		var data io.ReadSeekCloser
		data, err = lib.LibraryPDF(path)
		if err == nil {
			defer func() { _ = data.Close() }()
			w.Header().Set("Content-Type", "application/pdf")
			w.Header().Set("Content-Disposition", "inline")
			w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'self'")
			http.ServeContent(w, r, "source.pdf", time.Time{}, data)
			return
		}
	case "/v1/knowledge/rules":
		if r.Method == "PUT" {
			var in core.WikiRules
			if !decodeJSONObject(w, r, 256<<10, &in) {
				return
			}
			result, err = lib.SaveWikiRules(in)
		} else {
			result, err = lib.WikiRules()
		}
	}
	switch {
	case err == nil:
		writeJSON(w, 200, result)
	case errors.Is(err, fs.ErrNotExist):
		writeAPIError(w, 404, "not_found", "Source or rules unavailable.")
	case errors.Is(err, core.ErrInvalidRules):
		writeAPIError(w, 400, "invalid_request", err.Error())
	case errors.Is(err, core.ErrRulesChanged):
		writeAPIError(w, 409, "conflict", "Rules changed. Copy your draft and reopen the editor before saving.")
	default:
		s.writeKnowledgeDomainError(w, "knowledge library", err)
	}
}

const (
	knowledgeSearchDefaultLimit = 12
	knowledgeSearchMaxLimit     = 50
	knowledgeSearchMaxRunes     = 200
)

// knowledgeSearchHit is one note of GET /v1/knowledge/search (API-KRD-001).
type knowledgeSearchHit struct {
	Path    string `json:"path"`
	Title   string `json:"title"`
	Kind    string `json:"kind"`
	Type    string `json:"type"`
	Scope   string `json:"scope"`
	Heading string `json:"heading"`
	Snippet string `json:"snippet"`
	Updated string `json:"updated"`
}

// searchKnowledge searches inside notes (API-KRD-001). A phone and a linked
// laptop may read pages but not the original sources, so their search leaves
// the sources out.
func (s *Server) searchKnowledge(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	query := r.URL.Query()
	text := strings.TrimSpace(query.Get("q"))
	if utf8.RuneCountInString(text) > knowledgeSearchMaxRunes {
		writeAPIError(w, 400, "invalid_request", "Use a shorter search.")
		return
	}
	limit := knowledgeSearchDefaultLimit
	if raw := query.Get("limit"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > knowledgeSearchMaxLimit {
			writeAPIError(w, 400, "invalid_request", "limit must be between 1 and 50")
			return
		}
		limit = value
	}
	var lib core.KnowledgeLibrary
	if b, ok := s.knowledgeBackend.(libraryBackend); ok {
		lib = b.KnowledgeLibrary()
	}
	if lib == nil {
		writeAPIError(w, 503, "unavailable", "Knowledge is unavailable.")
		return
	}
	_, remote := remoteFromContext(r.Context())
	_, peer := peerFromContext(r.Context())
	found, err := lib.FindText(r.Context(), text, limit, !remote && !peer)
	if err != nil {
		s.writeKnowledgeDomainError(w, "knowledge search", err)
		return
	}
	hits := make([]knowledgeSearchHit, 0, len(found))
	for _, h := range found {
		hits = append(hits, knowledgeSearchHit{
			Path: h.Path, Title: h.Title, Kind: h.Kind, Type: h.Type, Scope: h.Scope,
			Heading: h.Heading, Snippet: h.Snippet, Updated: h.Updated,
		})
	}
	writeJSON(w, 200, map[string]any{"hits": hits})
}

func (s *Server) createSource(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Title string `json:"title"`
		Text  string `json:"text"`
	}
	if !decodeJSONObject(w, r, 8<<20, &in) {
		return
	}
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" || len(in.Title) > 180 || strings.TrimSpace(in.Text) == "" || len(in.Text) > 4<<20 {
		writeAPIError(w, 400, "invalid_request", "Provide a short title and up to 4 MiB of text.")
		return
	}
	if secretlike.Match(in.Title + "\n" + in.Text) {
		writeAPIError(w, 400, "invalid_request", "Remove possible credentials before saving.")
		return
	}
	s.saveKnowledgeSource(w, r, in.Title, []byte(in.Text))
}

func (s *Server) clipArticle(w http.ResponseWriter, r *http.Request) {
	var in struct {
		URL string `json:"url"`
	}
	if !decodeJSONObject(w, r, 8192, &in) {
		return
	}
	b, ok := s.knowledgeBackend.(articleClipper)
	if !ok {
		writeAPIError(w, 503, "unavailable", "Article capture is unavailable.")
		return
	}
	title, text, err := b.ClipArticle(r.Context(), strings.TrimSpace(in.URL))
	if err != nil {
		writeAPIError(w, 400, "invalid_request", "Could not read that public article. Check the link or paste the text.")
		return
	}
	writeJSON(w, 200, map[string]string{"title": title, "text": text})
}
