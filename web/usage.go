package web

import (
	"context"
	"net/http"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/usage"
)

// The usage dashboard endpoint of spec 86 (API-USG-001).

const (
	defaultUsageRange  = "30d"
	defaultUsageEnv    = "all"
	defaultUsageSource = "all"
)

// usageEnvs are the env values the endpoint accepts; "all" is any environment.
var usageEnvs = map[string]bool{
	"all":              true,
	usage.EnvWorkbench: true,
	usage.EnvLana:      true,
	usage.EnvTerminal:  true,
}

// usageSources are the source values the endpoint accepts; "all" is any source.
var usageSources = map[string]bool{
	"all":              true,
	usage.SourceClaude: true,
	usage.SourceLana:   true,
	usage.SourceOMP:    true,
	usage.SourceAgy:    true,
	usage.SourceCodex:  true,
	usage.SourceCmd:    true,
	usage.SourceDsh:    true,
	usage.SourceProxy:  true,
}

// UsageBackend is the optional port of the usage dashboard endpoint
// (API-USG-001). A Backend that also implements it installs the port in
// SetBackend. It is not part of the Backend interface so other implementations
// stay unchanged.
type UsageBackend interface {
	// Usage returns the usage dashboard for the query's range (with From and
	// To for a custom range), env and source. Now and Loc are left zero.
	Usage(ctx context.Context, q usage.Query) (usage.Payload, error)
}

// registerUsageRoutes registers GET /v1/usage through Handle so the Host,
// Origin, cookie, and CSRF checks apply (API-USG-001).
func (s *Server) registerUsageRoutes() {
	s.Handle("GET /v1/usage", http.HandlerFunc(s.handleUsage))
}

func (s *Server) handleUsage(w http.ResponseWriter, r *http.Request) {
	if s.usageBackend == nil {
		s.logger.Error("web: usage backend is not configured")
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	query := r.URL.Query()
	rangeName := query.Get("range")
	if rangeName == "" {
		rangeName = defaultUsageRange
	}
	// API-USG-001: a range outside the four names and custom is invalid_request.
	if !usage.ValidRange(rangeName) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "range must be one of 24h, 7d, 30d, 90d, custom")
		return
	}
	var from, to string
	// REQ-USG-017: a custom range needs valid from and to days; a preset
	// ignores them.
	if rangeName == usage.RangeCustom {
		from, to = query.Get("from"), query.Get("to")
		if _, _, err := usage.ParseDays(from, to, time.Local); err != nil {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
	}
	env := query.Get("env")
	if env == "" {
		env = defaultUsageEnv
	}
	if !usageEnvs[env] {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "env must be one of all, workbench, lana, terminal")
		return
	}
	source := query.Get("source")
	if source == "" {
		source = defaultUsageSource
	}
	if !usageSources[source] {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "source must be one of all, claude, lana, omp, agy, cmd, dsh, proxy, codex")
		return
	}
	payload, err := s.usageBackend.Usage(r.Context(), usage.Query{
		Range: rangeName, From: from, To: to, Env: env, Source: source,
	})
	if err != nil {
		s.logger.Error("web: usage", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	writeJSON(w, http.StatusOK, payload)
}
