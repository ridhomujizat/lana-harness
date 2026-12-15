package codex

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/router"
)

// userAgent is the User-Agent of a lana request (wire facts). lana's build
// version lives in package main (cmd/lana) and is not exported.
const userAgent = "lana"

// Config is the configuration of one Codex account adapter.
type Config struct {
	// Home is the account's CODEX_HOME, holding auth.json (REQ-CDX-001).
	Home string
	// Timeout is the wait for the response headers.
	Timeout string
	// StreamIdleTimeout is the longest gap between two body reads.
	StreamIdleTimeout string
	// HTTPClient replaces the adapter's own client when set (router
	// WithHTTPClient). Timeout then does not apply.
	HTTPClient *http.Client
	// Limits receives the window values read from response headers
	// (REQ-CDX-007). Nil drops them.
	Limits func(router.LimitUpdate)

	// baseURL and tokenURL are the test seams; no config key sets them.
	baseURL  string
	tokenURL string
	now      func() time.Time
}

// Adapter is a core.Provider for one Codex account (REQ-CDX-004).
type Adapter struct {
	Name string

	home       string
	base       string
	auth       *Auth
	client     *http.Client
	streamIdle time.Duration
	limits     func(router.LimitUpdate)
	now        func() time.Time

	modelsMu sync.Mutex
	models   []router.ModelInfo
	modelsAt time.Time
}

// NewAdapter creates the adapter of one Codex account.
func NewAdapter(name string, cfg Config) (*Adapter, error) {
	if strings.TrimSpace(cfg.Home) == "" {
		return nil, fmt.Errorf("codex account '%s' needs a home", name)
	}
	timeout := defaultResponseHeaderTimeout
	if cfg.Timeout != "" {
		parsed, err := time.ParseDuration(cfg.Timeout)
		if err != nil {
			return nil, fmt.Errorf("timeout of provider '%s' is invalid", name)
		}
		timeout = parsed
	}
	streamIdle := defaultStreamIdleTimeout
	if cfg.StreamIdleTimeout != "" {
		parsed, err := time.ParseDuration(cfg.StreamIdleTimeout)
		if err != nil {
			return nil, fmt.Errorf("stream_idle_timeout of provider '%s' is invalid", name)
		}
		streamIdle = parsed
	}
	base := cfg.baseURL
	if base == "" {
		base = baseURL()
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("base_url of provider '%s' is invalid", name)
	}

	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{
			// No total timeout: a long stream must only be cut by the idle
			// timer.
			Transport: &http.Transport{
				Proxy:                 http.ProxyFromEnvironment,
				DialContext:           (&net.Dialer{Timeout: 30 * time.Second}).DialContext,
				TLSHandshakeTimeout:   15 * time.Second,
				ResponseHeaderTimeout: timeout,
				ForceAttemptHTTP2:     true,
			},
			CheckRedirect: checkRedirect,
		}
	}

	authOpts := AuthOptions{HTTP: cfg.HTTPClient}
	if tokenURL := firstNonEmpty(cfg.tokenURL, testTokenURL); tokenURL != "" {
		authOpts.TokenURL = tokenURL
	}
	now := cfg.now
	if now == nil {
		now = time.Now
	}
	authOpts.Now = now

	return &Adapter{
		Name:       name,
		home:       cfg.Home,
		base:       strings.TrimRight(base, "/"),
		auth:       NewAuth(cfg.Home, authOpts),
		client:     client,
		streamIdle: streamIdle,
		limits:     cfg.Limits,
		now:        now,
	}, nil
}

// checkRedirect allows at most five same-host redirects; a cross-host
// redirect would carry the bearer token away.
func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return fmt.Errorf("too many redirects")
	}
	if req.URL.Host != via[0].URL.Host {
		return fmt.Errorf("cross-host redirect rejected")
	}
	return nil
}

// Home returns the account's CODEX_HOME. The web layer uses it to read the
// login state of an account that has made no call (REQ-CDX-008).
func (a *Adapter) Home() string { return a.home }

// Account reports the login state and plan of the account (REQ-CDX-002,
// REQ-CDX-007). A missing login is not an error.
func (a *Adapter) Account() (AccountInfo, error) { return a.auth.Account() }

// Stream sends a streamed Responses request (REQ-CDX-004). On a 401 it
// refreshes the login once and retries once (REQ-CDX-003).
func (a *Adapter) Stream(ctx context.Context, req core.ChatRequest) (core.ChatStream, error) {
	body, err := buildRequestBody(req)
	if err != nil {
		return nil, err
	}
	resp, secrets, err := a.doAuth(ctx, http.MethodPost, a.base+"/codex/responses", body, true)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, a.responseError(resp, secrets...)
	}
	return a.readSSE(ctx, resp.Body, secrets...), nil
}

// responseError reads and classifies a non-2xx response and closes its body.
// secrets are redacted from the message so no token value can leak.
func (a *Adapter) responseError(resp *http.Response, secrets ...string) *core.ProviderError {
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	pe := classifyHTTP(resp.StatusCode, data, a.now(), secrets...)
	if pe.RetryAfter == 0 {
		pe.RetryAfter = parseRetryAfter(resp.Header.Get("Retry-After"))
	}
	return pe
}

// doAuth sends an authenticated request and retries once after a 401 with a
// refreshed access token (REQ-CDX-003). It reports the response headers to
// the limit sink, every response included (REQ-CDX-007). The returned secrets
// are every token and account id used, so a caller can redact them from an
// error.
func (a *Adapter) doAuth(ctx context.Context, method, endpoint string, body []byte, stream bool) (*http.Response, []string, error) {
	creds, err := a.token(ctx)
	if err != nil {
		return nil, nil, err
	}
	secrets := []string{creds.AccessToken, creds.AccountID}
	resp, err := a.doOnce(ctx, method, endpoint, body, creds, stream)
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode != http.StatusUnauthorized {
		return resp, secrets, nil
	}
	_ = resp.Body.Close()

	creds, err = a.refresh(ctx, creds.AccessToken)
	if err != nil {
		return nil, nil, err
	}
	secrets = append(secrets, creds.AccessToken, creds.AccountID)
	resp, err = a.doOnce(ctx, method, endpoint, body, creds, stream)
	if err != nil {
		return nil, nil, err
	}
	return resp, secrets, nil
}

// doOnce sends one request with the headers of the wire facts.
func (a *Adapter) doOnce(ctx context.Context, method, endpoint string, body []byte, creds Credentials, stream bool) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return nil, err
	}
	a.setHeaders(req, creds, stream)
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, classifyNetwork(err, creds.AccessToken)
	}
	a.reportLimits(resp.Header)
	return resp, nil
}

// setHeaders sets the request headers of the wire facts. core.ChatRequest
// carries no lana session id yet, so session-id is omitted (REQ-CDX-004).
func (a *Adapter) setHeaders(req *http.Request, creds Credentials, stream bool) {
	req.Header.Set("Authorization", "Bearer "+creds.AccessToken)
	if creds.AccountID != "" {
		req.Header.Set("chatgpt-account-id", creds.AccountID)
	}
	req.Header.Set("originator", "lana")
	req.Header.Set("User-Agent", userAgent)
	if stream {
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("Content-Type", "application/json")
		return
	}
	req.Header.Set("Accept", "application/json")
}

// token returns the current credential pair. A file that is not a ChatGPT
// login becomes the auth class with the sign-in message (REQ-CDX-002).
func (a *Adapter) token(ctx context.Context) (Credentials, error) {
	creds, err := a.auth.Token(ctx)
	if err != nil {
		return Credentials{}, a.authError(err)
	}
	return creds, nil
}

// refresh rotates the access token after a 401, once (REQ-CDX-003).
func (a *Adapter) refresh(ctx context.Context, rejected string) (Credentials, error) {
	creds, err := a.auth.Refresh(ctx, rejected)
	if err != nil {
		return Credentials{}, a.authError(err)
	}
	return creds, nil
}

// authError maps an auth package error to a provider error. A transient
// refresh failure is retryable; a signed-out account is the auth class. The
// message never carries a token value.
func (a *Adapter) authError(err error) error {
	if errors.Is(err, ErrNotSignedIn) {
		return &core.ProviderError{
			Class:   "auth",
			Message: fmt.Sprintf("Codex account %s is not signed in. Sign in on the Router page.", a.Name),
		}
	}
	return &core.ProviderError{Class: "network", Message: err.Error()}
}

// firstNonEmpty returns the first non-empty value.
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
