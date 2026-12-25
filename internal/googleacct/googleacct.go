// Package googleacct holds the owner's personal Google accounts (spec 98):
// the account list, the sign-in of a Desktop OAuth client over a loopback
// redirect, and the access tokens for Google's Workspace MCP servers.
//
// Each account has its own OAuth client, because a client made in Google's
// "personal mode" works for one Google account only.
package googleacct

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"github.com/ridhomujizat/lana-harness/internal/webfiles"
)

// FileName is the account list in the lana home. It holds no secret.
const FileName = "google-accounts.json"

// Approval modes of an account: what answers Google's confirmation form for a
// sensitive action such as sending an email.
const (
	// ApprovalAsk shows the form to the owner.
	ApprovalAsk = "ask"
	// ApprovalAuto allows the action without asking.
	ApprovalAuto = "auto"
)

// Account states.
const (
	StateNew         = "new"          // has a client, never signed in
	StateLinked      = "linked"       // has a working refresh token
	StateNeedsReauth = "needs_reauth" // Google refused the refresh token
)

const (
	signInTTL     = 10 * time.Minute
	httpTimeout   = 30 * time.Second
	maxClientJSON = 64 << 10
	scopePrefix   = "https://www.googleapis.com/auth/"
)

// Product is one Google Workspace MCP server.
type Product struct {
	ID, Label, URL string
	// Scopes are the scopes the product needs; it is offered only when the
	// owner granted all of them.
	Scopes []string
}

// Products are the supported Google Workspace MCP servers.
var Products = []Product{
	{ID: "gmail", Label: "Gmail", URL: "https://gmailmcp.googleapis.com/mcp/v1", Scopes: []string{scopePrefix + "gmail.modify"}},
	{ID: "drive", Label: "Drive", URL: "https://drivemcp.googleapis.com/mcp/v1", Scopes: []string{scopePrefix + "drive.readonly", scopePrefix + "drive.file"}},
	{ID: "docs", Label: "Docs", URL: "https://docsmcp.googleapis.com/mcp/v1", Scopes: []string{scopePrefix + "documents"}},
	{ID: "sheets", Label: "Sheets", URL: "https://sheetsmcp.googleapis.com/mcp/v1", Scopes: []string{scopePrefix + "spreadsheets"}},
}

// CalendarScope lets the calendar of Lana sync with Google Calendar (spec 35).
// It has no MCP server: agents use Lana's own calendar tool.
const CalendarScope = scopePrefix + "calendar"

func allScopes() []string {
	out := []string{"openid", "email", CalendarScope}
	for _, p := range Products {
		out = append(out, p.Scopes...)
	}
	return out
}

// aliasRE keeps "mcp__<product>_<alias>__<tool>" inside the 64 characters a
// model accepts for a tool name.
var aliasRE = regexp.MustCompile(`^[a-z][a-z0-9]{0,14}$`)

// Error is a failure the web API reports with a stable code.
type Error struct{ Code, Message string }

func (e *Error) Error() string { return e.Message }

func fail(code, format string, args ...any) error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Account is one Google account. It never carries a secret.
type Account struct {
	Alias    string   `json:"alias"`
	Email    string   `json:"email"`
	Approval string   `json:"approval"`
	State    string   `json:"state"`
	Error    string   `json:"error,omitempty"`
	ClientID string   `json:"client_id"`
	Scopes   []string `json:"scopes,omitempty"`
	LinkedAt int64    `json:"linked_at,omitempty"`
}

// Has reports whether the account is linked with every scope of p.
func (a Account) Has(p Product) bool {
	if a.State != StateLinked {
		return false
	}
	for _, scope := range p.Scopes {
		if !slices.Contains(a.Scopes, scope) {
			return false
		}
	}
	return true
}

// HasCalendar reports whether the account is linked with access to Google
// Calendar.
func (a Account) HasCalendar() bool {
	return a.State == StateLinked && slices.Contains(a.Scopes, CalendarScope)
}

// ServerName is the MCP server name of one product of an account.
func ServerName(p Product, alias string) string { return p.ID + "_" + alias }

// Secrets stores the client secret and refresh token of each account.
type Secrets interface {
	Get(ctx context.Context, name string) (string, bool, error)
	Set(ctx context.Context, name, value string) error
	Delete(ctx context.Context, name string) error
}

func clientSecretName(alias string) string { return "google." + alias + ".client_secret" }
func refreshTokenName(alias string) string { return "google." + alias + ".refresh_token" }

// Endpoints are the Google OAuth URLs; tests replace them.
type Endpoints struct{ Auth, Token, Revoke string }

// DefaultEndpoints are Google's OAuth URLs.
var DefaultEndpoints = Endpoints{
	Auth:   "https://accounts.google.com/o/oauth2/v2/auth",
	Token:  "https://oauth2.googleapis.com/token",
	Revoke: "https://oauth2.googleapis.com/revoke",
}

// Service manages the Google accounts. It is safe for concurrent use.
type Service struct {
	path      string // empty: accounts live in memory only
	secrets   Secrets
	endpoints Endpoints
	client    *http.Client
	// changed runs after an account was added, changed or removed.
	changed func()

	mu       sync.Mutex
	accounts []Account
	sources  map[string]*source
	signIns  map[string]*signIn
	closed   bool
}

// New loads the account list of home. changed may be nil; it is called without
// a lock held.
func New(home string, secrets Secrets, endpoints Endpoints, changed func()) (*Service, error) {
	s := &Service{
		secrets: secrets, endpoints: endpoints, changed: changed,
		client:  &http.Client{Timeout: httpTimeout},
		sources: map[string]*source{}, signIns: map[string]*signIn{},
	}
	if home == "" {
		return s, nil
	}
	s.path = filepath.Join(home, FileName)
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	var file struct {
		Accounts []Account `json:"accounts"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return s, fmt.Errorf("%s: %w", FileName, err)
	}
	for _, a := range file.Accounts {
		if !aliasRE.MatchString(a.Alias) {
			slog.Warn("google: skipping an account with an invalid alias")
			continue
		}
		if a.Approval != ApprovalAuto {
			a.Approval = ApprovalAsk // anything unknown is the safe mode
		}
		s.accounts = append(s.accounts, a)
	}
	return s, nil
}

// Close ends every pending sign-in.
func (s *Service) Close() {
	s.mu.Lock()
	s.closed = true
	pending := s.signIns
	s.signIns = map[string]*signIn{}
	s.mu.Unlock()
	for _, p := range pending {
		p.stop()
	}
}

// Accounts returns the accounts in the order they were added.
func (s *Service) Accounts() []Account {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Account, len(s.accounts))
	for i, a := range s.accounts {
		a.Scopes = slices.Clone(a.Scopes)
		out[i] = a
	}
	return out
}

// Account returns one account.
func (s *Service) Account(alias string) (Account, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.indexLocked(alias); i >= 0 {
		return s.accounts[i], true
	}
	return Account{}, false
}

// SigningIn reports whether a sign-in of the account waits for the browser.
func (s *Service) SigningIn(alias string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.signIns[alias] != nil
}

func (s *Service) indexLocked(alias string) int {
	return slices.IndexFunc(s.accounts, func(a Account) bool { return a.Alias == alias })
}

// saveLocked writes next and makes it current. A failed write changes nothing.
func (s *Service) saveLocked(next []Account) error {
	if s.path != "" {
		raw, err := json.MarshalIndent(map[string]any{"accounts": next}, "", "  ")
		if err != nil {
			return err
		}
		if err := webfiles.AtomicWriteMode(s.path, append(raw, '\n'), 0o600); err != nil {
			return err
		}
	}
	s.accounts = next
	return nil
}

// update changes one account and saves the list.
func (s *Service) update(alias string, change func(*Account)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.indexLocked(alias)
	if i < 0 {
		return fail("not_found", "no Google account named %q", alias)
	}
	next := slices.Clone(s.accounts)
	change(&next[i])
	return s.saveLocked(next)
}

func (s *Service) notify() {
	if s.changed != nil {
		s.changed()
	}
}

// parseClient reads the client file Google Cloud Console downloads for a
// Desktop app.
func parseClient(raw string) (id, secret string, err error) {
	if len(raw) > maxClientJSON {
		return "", "", fail("invalid_client", "the client file is too large")
	}
	var file struct {
		Installed *struct {
			ID     string `json:"client_id"`
			Secret string `json:"client_secret"`
		} `json:"installed"`
		Web *struct{} `json:"web"`
	}
	if json.Unmarshal([]byte(raw), &file) != nil {
		return "", "", fail("invalid_client", "this is not a Google OAuth client JSON file")
	}
	if file.Installed == nil {
		if file.Web != nil {
			return "", "", fail("invalid_client", "this is a Web application client; create a Desktop app client instead")
		}
		return "", "", fail("invalid_client", "this is not a Google OAuth client JSON file")
	}
	id, secret = strings.TrimSpace(file.Installed.ID), strings.TrimSpace(file.Installed.Secret)
	if id == "" || secret == "" {
		return "", "", fail("invalid_client", "the client file has no client ID or secret")
	}
	return id, secret, nil
}

// Add creates an account from a Desktop client file. It is not signed in yet.
func (s *Service) Add(ctx context.Context, alias, clientJSON string) error {
	if !aliasRE.MatchString(alias) {
		return fail("invalid_alias", "the name must be 1 to 15 lowercase letters or digits and start with a letter")
	}
	id, secret, err := parseClient(clientJSON)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if s.indexLocked(alias) >= 0 {
		s.mu.Unlock()
		return fail("exists", "a Google account named %q already exists", alias)
	}
	if err := s.secrets.Set(ctx, clientSecretName(alias), secret); err != nil {
		s.mu.Unlock()
		return err
	}
	err = s.saveLocked(append(slices.Clone(s.accounts), Account{
		Alias: alias, Approval: ApprovalAsk, State: StateNew, ClientID: id,
	}))
	s.mu.Unlock()
	if err != nil {
		_ = s.secrets.Delete(ctx, clientSecretName(alias))
		return err
	}
	s.notify()
	return nil
}

// SetApproval changes what answers Google's confirmation form.
func (s *Service) SetApproval(alias, mode string) error {
	if mode != ApprovalAsk && mode != ApprovalAuto {
		return fail("invalid_approval", "approval must be ask or auto")
	}
	if err := s.update(alias, func(a *Account) { a.Approval = mode }); err != nil {
		return err
	}
	slog.Info("google: approval mode changed", "account", alias, "mode", mode)
	s.notify()
	return nil
}

// Remove revokes the account's token and forgets the account. A failed revoke
// does not keep the account: the local token is deleted either way, and
// revoked is false so the caller can tell the owner.
func (s *Service) Remove(ctx context.Context, alias string) (revoked bool, err error) {
	s.mu.Lock()
	i := s.indexLocked(alias)
	if i < 0 {
		s.mu.Unlock()
		return false, fail("not_found", "no Google account named %q", alias)
	}
	pending := s.signIns[alias]
	delete(s.signIns, alias)
	delete(s.sources, alias)
	err = s.saveLocked(slices.Delete(slices.Clone(s.accounts), i, i+1))
	s.mu.Unlock()
	if pending != nil {
		pending.stop()
	}
	if err != nil {
		return false, err
	}
	s.notify()

	token, ok, err := s.secrets.Get(ctx, refreshTokenName(alias))
	revoked = err == nil && (!ok || s.revoke(ctx, token))
	return revoked, errors.Join(
		s.secrets.Delete(ctx, refreshTokenName(alias)),
		s.secrets.Delete(ctx, clientSecretName(alias)))
}

func (s *Service) revoke(ctx context.Context, token string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoints.Revoke,
		strings.NewReader(url.Values{"token": {token}}.Encode()))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := s.client.Do(req)
	if err != nil {
		return false
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func (s *Service) oauth(ctx context.Context, a Account, redirect string) (*oauth2.Config, error) {
	secret, ok, err := s.secrets.Get(ctx, clientSecretName(a.Alias))
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fail("client_missing", "the OAuth client secret of %q is missing; remove the account and add it again", a.Alias)
	}
	return &oauth2.Config{
		ClientID: a.ClientID, ClientSecret: secret, RedirectURL: redirect, Scopes: allScopes(),
		Endpoint: oauth2.Endpoint{AuthURL: s.endpoints.Auth, TokenURL: s.endpoints.Token, AuthStyle: oauth2.AuthStyleInParams},
	}, nil
}

// signIn is one pending browser sign-in with its loopback listener.
type signIn struct {
	server *http.Server
	timer  *time.Timer
}

func (p *signIn) stop() {
	p.timer.Stop()
	// Shut down in the background: the caller may be the handler itself.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = p.server.Shutdown(ctx)
	}()
}

func randomState() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// StartSignIn opens a loopback listener and returns the Google consent URL.
// The browser must run on this computer, because Google redirects to
// 127.0.0.1. A second call replaces the pending sign-in.
func (s *Service) StartSignIn(ctx context.Context, alias string) (string, error) {
	account, ok := s.Account(alias)
	if !ok {
		return "", fail("not_found", "no Google account named %q", alias)
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	conf, err := s.oauth(ctx, account, "http://"+listener.Addr().String()+"/")
	if err != nil {
		_ = listener.Close()
		return "", err
	}
	state, err := randomState()
	if err != nil {
		_ = listener.Close()
		return "", err
	}
	verifier := oauth2.GenerateVerifier()

	pending := &signIn{}
	finish := func(problem string) {
		s.mu.Lock()
		current := s.signIns[alias] == pending
		if current {
			delete(s.signIns, alias)
		}
		s.mu.Unlock()
		if !current {
			return // replaced, removed, or already finished
		}
		if problem != "" {
			_ = s.update(alias, func(a *Account) { a.Error = problem })
		}
		pending.stop()
		s.notify()
	}
	var once sync.Once
	pending.server = &http.Server{
		ReadHeaderTimeout: 10 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			query := r.URL.Query()
			if r.Method != http.MethodGet || r.URL.Path != "/" || query.Get("state") != state {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Referrer-Policy", "no-referrer")
			message := "This sign-in is already finished. You can close this tab."
			once.Do(func() {
				message = "Signed in. You can close this tab and go back to Lana."
				problem := ""
				if err := s.exchange(alias, conf, query.Get("code"), query.Get("error"), verifier); err != nil {
					problem = err.Error()
					message = "Sign-in failed: " + problem + "\nClose this tab and try again in Lana."
				}
				finish(problem)
			})
			_, _ = io.WriteString(w, message+"\n")
		}),
	}
	pending.timer = time.AfterFunc(signInTTL, func() { finish("The sign-in took too long. Try again.") })

	s.mu.Lock()
	if s.closed || s.indexLocked(alias) < 0 {
		s.mu.Unlock()
		pending.timer.Stop()
		_ = listener.Close()
		return "", fail("not_found", "no Google account named %q", alias)
	}
	previous := s.signIns[alias]
	s.signIns[alias] = pending
	s.mu.Unlock()
	if previous != nil {
		previous.stop()
	}
	go func() { _ = pending.server.Serve(listener) }()
	return conf.AuthCodeURL(state, oauth2.AccessTypeOffline, oauth2.S256ChallengeOption(verifier),
		oauth2.SetAuthURLParam("prompt", "consent")), nil
}

// exchange trades the code for tokens and links the account. Its errors are
// shown to the owner and carry no token.
func (s *Service) exchange(alias string, conf *oauth2.Config, code, consentError, verifier string) error {
	if consentError != "" || code == "" {
		return errors.New("access was not granted")
	}
	ctx, cancel := context.WithTimeout(context.WithValue(context.Background(), oauth2.HTTPClient, s.client), httpTimeout)
	defer cancel()
	token, err := conf.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return errors.New("Google refused the sign-in" + oauthReason(err)) //nolint:staticcheck // ST1005: Google is a name.
	}
	if token.RefreshToken == "" {
		return errors.New("Google sent no refresh token") //nolint:staticcheck // ST1005: Google is a name.
	}
	idToken, _ := token.Extra("id_token").(string)
	email := idTokenEmail(idToken)
	if email == "" {
		return errors.New("Google did not say which account signed in") //nolint:staticcheck // ST1005: Google is a name.
	}
	granted, _ := token.Extra("scope").(string)
	scopes := strings.Fields(granted)

	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.indexLocked(alias)
	if i < 0 {
		return errors.New("the account was removed")
	}
	for j, a := range s.accounts {
		if j != i && strings.EqualFold(a.Email, email) {
			return fmt.Errorf("this Google account is already connected as %q", a.Alias)
		}
	}
	// Agents address the account by its alias, so an alias never moves to
	// another mailbox without the owner removing it first.
	if known := s.accounts[i].Email; known != "" && !strings.EqualFold(known, email) {
		return fmt.Errorf("%q belongs to another Google account; sign in with that one, or add this one under a new name", alias)
	}
	if err := s.secrets.Set(ctx, refreshTokenName(alias), token.RefreshToken); err != nil {
		slog.Error("google: save the refresh token", "account", alias, "error", err)
		return errors.New("the token could not be saved")
	}
	next := slices.Clone(s.accounts)
	next[i].Email, next[i].Scopes = email, scopes
	next[i].State, next[i].Error = StateLinked, ""
	next[i].LinkedAt = time.Now().UnixMilli()
	delete(s.sources, alias)
	return s.saveLocked(next)
}

// idTokenEmail reads the email claim. The token came straight from Google's
// token endpoint over TLS, so its signature needs no check.
func idTokenEmail(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims struct {
		Email string `json:"email"`
	}
	_ = json.Unmarshal(payload, &claims)
	return claims.Email
}

func oauthReason(err error) string {
	var retrieve *oauth2.RetrieveError
	if errors.As(err, &retrieve) && retrieve.ErrorCode != "" {
		return " (" + retrieve.ErrorCode + ")"
	}
	return ""
}

// ErrNeedsReauth means Google no longer accepts the account's token.
var ErrNeedsReauth = errors.New("the owner must sign in to this Google account again in Connect > Google")

// source serves the access token of one account and refreshes it when it
// expires.
type source struct {
	service *Service
	alias   string

	mu    sync.Mutex
	inner oauth2.TokenSource
}

// Token returns a valid access token.
func (t *source) Token() (*oauth2.Token, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.inner == nil {
		ctx := context.WithValue(context.Background(), oauth2.HTTPClient, t.service.client)
		account, ok := t.service.Account(t.alias)
		if !ok || account.State != StateLinked {
			return nil, ErrNeedsReauth
		}
		conf, err := t.service.oauth(ctx, account, "")
		if err != nil {
			return nil, err
		}
		refresh, ok, err := t.service.secrets.Get(ctx, refreshTokenName(t.alias))
		if err != nil {
			return nil, err
		}
		if !ok {
			t.service.expire(t)
			return nil, ErrNeedsReauth
		}
		t.inner = conf.TokenSource(ctx, &oauth2.Token{RefreshToken: refresh})
	}
	token, err := t.inner.Token()
	if err == nil {
		return token, nil
	}
	var retrieve *oauth2.RetrieveError
	if errors.As(err, &retrieve) && retrieve.ErrorCode == "invalid_grant" {
		t.service.expire(t)
		return nil, ErrNeedsReauth
	}
	// The full error can hold Google's response body, so only its code is kept.
	if errors.As(err, &retrieve) {
		return nil, errors.New("Google token refresh failed" + oauthReason(err)) //nolint:staticcheck // ST1005: Google is a name.
	}
	return nil, errors.New("Google cannot be reached") //nolint:staticcheck // ST1005: Google is a name.
}

// expire marks the account of t as signed out. A source replaced by a newer
// sign-in changes nothing.
func (s *Service) expire(t *source) {
	s.mu.Lock()
	i := s.indexLocked(t.alias)
	if i < 0 || s.sources[t.alias] != t {
		s.mu.Unlock()
		return
	}
	delete(s.sources, t.alias)
	next := slices.Clone(s.accounts)
	next[i].State = StateNeedsReauth
	next[i].Error = "Google ended this sign-in. Sign in again."
	err := s.saveLocked(next)
	s.mu.Unlock()
	if err != nil {
		slog.Error("google: save accounts", "error", err)
	}
	slog.Warn("google: account needs a new sign-in", "account", t.alias)
	// The caller may hold the lock of an MCP server that notify removes.
	go s.notify()
}

// sourceOf returns the token source all users of an account share.
func (s *Service) sourceOf(alias string) *source {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.sources[alias]
	if t == nil {
		t = &source{service: s, alias: alias}
		s.sources[alias] = t
	}
	return t
}

// CalendarAccess reports whether the account exists, and whether it is signed
// in with access to Google Calendar.
func (s *Service) CalendarAccess(alias string) (exists, ready bool) {
	account, exists := s.Account(alias)
	return exists, exists && account.HasCalendar()
}

// AccessToken returns a valid access token of the account. rejected is a token
// that Google just refused, or empty; it is not returned again. The token must
// only be sent to Google.
func (s *Service) AccessToken(alias, rejected string) (string, error) {
	if _, ok := s.Account(alias); !ok {
		return "", ErrNeedsReauth
	}
	t := s.sourceOf(alias)
	token, err := t.Token()
	if err == nil && rejected != "" && token.AccessToken == rejected {
		t.mu.Lock()
		t.inner = nil
		t.mu.Unlock()
		token, err = t.Token()
	}
	if err != nil {
		return "", err
	}
	return token.AccessToken, nil
}

// HTTPClient returns a client that authorizes every request as the account.
// It must only be used for Google's own endpoints.
func (s *Service) HTTPClient(alias string) *http.Client {
	return &http.Client{
		Transport: &oauth2.Transport{Source: s.sourceOf(alias)},
		// Google's MCP servers do not redirect; following one could carry the
		// token to another host.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
