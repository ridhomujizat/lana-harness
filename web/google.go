package web

import (
	"context"
	"errors"
	"net/http"

	"github.com/ridhomujizat/lana-harness/internal/googleacct"
)

// Google accounts of the agents (spec 98). Changes are refused for a remote
// browser: the sign-in redirects to 127.0.0.1 of the laptop that runs Lana,
// and the approval setting guards what agents may send.

// googleBodyLimit holds a client file and a name.
const googleBodyLimit = 128 << 10

// GoogleProductView is one product of an account.
type GoogleProductView struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Server  string `json:"server"`
	Granted bool   `json:"granted"`
	State   string `json:"state"`
	Tools   int    `json:"tools"`
	Reason  string `json:"reason,omitempty"`
}

// GoogleAccountView is one row of GET /v1/google/accounts. It has no secret.
type GoogleAccountView struct {
	Alias     string              `json:"alias"`
	Email     string              `json:"email"`
	State     string              `json:"state"`
	Approval  string              `json:"approval"`
	Error     string              `json:"error,omitempty"`
	SigningIn bool                `json:"signing_in"`
	LinkedAt  int64               `json:"linked_at,omitempty"`
	Products  []GoogleProductView `json:"products"`
	// Calendar reports whether the calendar can sync with this account.
	Calendar bool `json:"calendar"`
}

// GoogleBackend manages the Google accounts. Failures with a stable code are
// *googleacct.Error.
type GoogleBackend interface {
	GoogleAccounts() []GoogleAccountView
	Add(ctx context.Context, alias, clientJSON string) error
	StartSignIn(ctx context.Context, alias string) (authURL string, err error)
	SetApproval(alias, mode string) error
	// Remove forgets the account; revoked is false when Google did not confirm
	// that the token is dead.
	Remove(ctx context.Context, alias string) (revoked bool, err error)
}

// SetGoogle installs the Google accounts port. Call it before Start; without
// it the routes answer 404 not_found.
func (s *Server) SetGoogle(b GoogleBackend) { s.google = b }

func (s *Server) registerGoogleRoutes() {
	s.Handle("GET /v1/google/accounts", s.googleRoute(s.handleGoogleAccounts))
	s.Handle("POST /v1/google/accounts", s.refuseRemote(s.googleRoute(s.handleAddGoogleAccount)))
	s.Handle("POST /v1/google/accounts/{alias}/sign-in", s.refuseRemote(s.googleRoute(s.handleGoogleSignIn)))
	s.Handle("PATCH /v1/google/accounts/{alias}", s.refuseRemote(s.googleRoute(s.handlePatchGoogleAccount)))
	s.Handle("DELETE /v1/google/accounts/{alias}", s.refuseRemote(s.googleRoute(s.handleRemoveGoogleAccount)))
}

func (s *Server) googleRoute(next func(http.ResponseWriter, *http.Request, GoogleBackend)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.google == nil {
			writeAPIError(w, http.StatusNotFound, "not_found", "Google accounts are not available")
			return
		}
		next(w, r, s.google)
	})
}

func (s *Server) writeGoogleAccounts(w http.ResponseWriter, status int, b GoogleBackend) {
	accounts := b.GoogleAccounts()
	if accounts == nil {
		accounts = []GoogleAccountView{}
	}
	writeJSON(w, status, map[string]any{"accounts": accounts})
}

func (s *Server) handleGoogleAccounts(w http.ResponseWriter, _ *http.Request, b GoogleBackend) {
	s.writeGoogleAccounts(w, http.StatusOK, b)
}

func (s *Server) handleAddGoogleAccount(w http.ResponseWriter, r *http.Request, b GoogleBackend) {
	var body struct {
		Alias      string `json:"alias"`
		ClientJSON string `json:"client_json"`
	}
	if !decodeJSONObject(w, r, googleBodyLimit, &body) {
		return
	}
	if err := b.Add(r.Context(), body.Alias, body.ClientJSON); err != nil {
		s.writeGoogleError(w, "add google account", err)
		return
	}
	s.writeGoogleAccounts(w, http.StatusCreated, b)
}

func (s *Server) handleGoogleSignIn(w http.ResponseWriter, r *http.Request, b GoogleBackend) {
	authURL, err := b.StartSignIn(r.Context(), r.PathValue("alias"))
	if err != nil {
		s.writeGoogleError(w, "google sign-in", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"auth_url": authURL})
}

func (s *Server) handlePatchGoogleAccount(w http.ResponseWriter, r *http.Request, b GoogleBackend) {
	var body struct {
		Approval string `json:"approval"`
	}
	if !decodeJSONObject(w, r, googleBodyLimit, &body) {
		return
	}
	if err := b.SetApproval(r.PathValue("alias"), body.Approval); err != nil {
		s.writeGoogleError(w, "google approval", err)
		return
	}
	s.writeGoogleAccounts(w, http.StatusOK, b)
}

func (s *Server) handleRemoveGoogleAccount(w http.ResponseWriter, r *http.Request, b GoogleBackend) {
	revoked, err := b.Remove(r.Context(), r.PathValue("alias"))
	if err != nil {
		s.writeGoogleError(w, "remove google account", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"revoked": revoked})
}

func (s *Server) writeGoogleError(w http.ResponseWriter, operation string, err error) {
	var known *googleacct.Error
	if !errors.As(err, &known) {
		s.logger.Error("web: "+operation, "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	status := http.StatusBadRequest
	switch known.Code {
	case "not_found":
		status = http.StatusNotFound
	case "exists":
		status = http.StatusConflict
	}
	writeAPIError(w, status, known.Code, known.Message)
}
