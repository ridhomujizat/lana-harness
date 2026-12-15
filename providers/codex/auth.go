// Package codex implements the ChatGPT subscription provider (ADR 0024).
package codex

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ChatGPT OAuth defaults and limits (wire facts, REQ-CDX-003).
const (
	defaultTokenURL = "https://auth.openai.com/oauth/token"
	defaultClientID = "app_EMoamEEZ73f0CkXaXp7hrann"

	defaultLockWait = 10 * time.Second
	refreshTimeout  = 45 * time.Second
	expiryWindow    = 5 * time.Minute
	lockPoll        = 20 * time.Millisecond
	maxErrorBody    = 1 << 20

	// authClaimKey is the id_token claim that holds the ChatGPT plan and
	// account id (REQ-CDX-007).
	authClaimKey = "https://api.openai.com/auth"
)

// ErrNotSignedIn reports an account without a ChatGPT login (REQ-CDX-002).
// Its message never carries a token value.
var ErrNotSignedIn = errors.New("codex: account is not signed in")

// errRefreshRejected marks a refresh the token endpoint rejected as invalid
// (invalid_grant, refresh_token_reused, and friends).
var errRefreshRejected = errors.New("codex: refresh rejected")

// AuthOptions configures an Auth. The zero value uses the ChatGPT defaults.
type AuthOptions struct {
	// HTTP is the client of the token endpoint. Nil uses a fresh client.
	HTTP *http.Client
	// TokenURL is the refresh endpoint.
	TokenURL string
	// ClientID is the OAuth client id of the Codex CLI.
	ClientID string
	// Now is the clock of the expiry check. Nil uses time.Now.
	Now func() time.Time
	// LockWait bounds the wait for the auth file locks. Zero uses 10s.
	LockWait time.Duration
}

// Credentials is the access token and ChatGPT account id of a call.
type Credentials struct {
	AccessToken string
	AccountID   string
}

// AccountInfo is the login state read from id_token claims (REQ-CDX-007).
type AccountInfo struct {
	SignedIn  bool
	Email     string
	Plan      string
	AccountID string
}

// Auth reads and refreshes the login the Codex CLI keeps in auth.json
// (REQ-CDX-002, REQ-CDX-003).
type Auth struct {
	home string
	opts AuthOptions

	// mu serializes refreshes inside this process: one refresh at a time,
	// the callers wait and reuse the result (REQ-CDX-003).
	mu sync.Mutex

	cacheMu sync.Mutex
	cache   *cacheEntry
}

type cacheEntry struct {
	size int64
	mod  time.Time
	doc  *authDoc
}

// tokenResponse is the 2xx body of the refresh grant (wire facts).
type tokenResponse struct {
	IDToken      string `json:"id_token"`
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
}

// authDoc is a parsed auth.json. raw and tokens keep every unknown key so a
// refresh writes back the file unchanged except the token fields
// (REQ-CDX-003).
type authDoc struct {
	raw          map[string]json.RawMessage
	tokens       map[string]json.RawMessage
	authMode     string
	idToken      string
	accessToken  string
	refreshToken string
	accountID    string
	hasTokens    bool
}

// NewAuth creates an Auth reading the login in home/auth.json.
func NewAuth(home string, opts AuthOptions) *Auth {
	if opts.HTTP == nil {
		opts.HTTP = &http.Client{}
	}
	if opts.TokenURL == "" {
		opts.TokenURL = defaultTokenURL
	}
	if opts.ClientID == "" {
		opts.ClientID = defaultClientID
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.LockWait <= 0 {
		opts.LockWait = defaultLockWait
	}
	return &Auth{home: home, opts: opts}
}

func (a *Auth) now() time.Time {
	return a.opts.Now()
}

func (a *Auth) authPath() string {
	return filepath.Join(a.home, "auth.json")
}

func (a *Auth) lockPath(name string) string {
	return filepath.Join(a.home, name)
}

// Token returns the current access token, refreshing it first when its JWT
// exp is within five minutes of now (REQ-CDX-002, REQ-CDX-003).
func (a *Auth) Token(ctx context.Context) (Credentials, error) {
	doc, err := a.load()
	if err != nil {
		return Credentials{}, err
	}
	if !doc.signedIn() {
		return Credentials{}, ErrNotSignedIn
	}
	if a.expiring(doc.accessToken) {
		return a.Refresh(ctx, doc.accessToken)
	}
	return doc.credentials(), nil
}

// Account reports the login state and the plan and e-mail claims of
// id_token. A missing login is not an error (REQ-CDX-002, REQ-CDX-007).
func (a *Auth) Account() (AccountInfo, error) {
	doc, err := a.load()
	if err != nil {
		if errors.Is(err, ErrNotSignedIn) {
			return AccountInfo{}, nil
		}
		return AccountInfo{}, err
	}
	if !doc.signedIn() {
		return AccountInfo{}, nil
	}
	info := AccountInfo{
		SignedIn: true,
		Email:    jwtClaimString(doc.idToken, "", "email"),
		Plan:     jwtClaimString(doc.idToken, authClaimKey, "chatgpt_plan_type"),
	}
	info.AccountID = doc.accountID
	if info.AccountID == "" {
		info.AccountID = jwtClaimString(doc.idToken, authClaimKey, "chatgpt_account_id")
	}
	return info, nil
}

// Refresh rotates the access token after an expiry or a 401 (REQ-CDX-003).
// Concurrent callers inside this process wait for the running refresh and
// reuse the file it wrote.
func (a *Auth) Refresh(ctx context.Context, rejectedAccess string) (Credentials, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	unlock, err := a.lock(ctx, a.lockPath("auth.lock"))
	if err != nil {
		return Credentials{}, err
	}
	defer unlock()

	doc, err := a.readFresh()
	if err != nil {
		return Credentials{}, err
	}
	if !doc.signedIn() {
		return Credentials{}, ErrNotSignedIn
	}
	// Another writer refreshed while we waited: use the file, do not refresh.
	if rejectedAccess != "" && doc.accessToken != rejectedAccess {
		return doc.credentials(), nil
	}
	if doc.refreshToken == "" {
		return Credentials{}, ErrNotSignedIn
	}

	tokens, err := a.postRefresh(ctx, doc.refreshToken)
	if err != nil {
		if errors.Is(err, errRefreshRejected) {
			return a.afterRejected(doc)
		}
		return Credentials{}, err
	}
	return a.commit(doc, tokens)
}

// afterRejected handles invalid_grant: re-read the file once, and use it only
// if another writer changed the tokens (REQ-CDX-003).
func (a *Auth) afterRejected(from *authDoc) (Credentials, error) {
	fresh, err := a.readFresh()
	if err == nil && fresh.signedIn() &&
		(fresh.accessToken != from.accessToken || fresh.refreshToken != from.refreshToken) {
		return fresh.credentials(), nil
	}
	return Credentials{}, ErrNotSignedIn
}

// commit writes the refreshed tokens under the auth.json commit lock. It keeps
// every other key and drops the result when the file changed meanwhile
// (REQ-CDX-003).
func (a *Auth) commit(from *authDoc, tokens tokenResponse) (Credentials, error) {
	// The refresh token is single-use: always commit after a successful
	// grant, even when the caller's context is gone.
	// A linked auth.json is written through to its target, and the commit
	// lock sits beside the target, as Codex resolves it (storage_commit.rs).
	path := a.authPath()
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	}
	unlock, err := a.lock(context.Background(), strings.TrimSuffix(path, ".json")+".json.lock")
	if err != nil {
		return Credentials{}, err
	}
	defer unlock()

	fresh, err := a.readFresh()
	if err != nil {
		return Credentials{}, err
	}
	if fresh.accessToken != from.accessToken || fresh.refreshToken != from.refreshToken {
		// Account credentials changed during refresh: drop our result.
		if !fresh.signedIn() {
			return Credentials{}, ErrNotSignedIn
		}
		return fresh.credentials(), nil
	}

	fresh.tokens["access_token"] = jsonRawString(tokens.AccessToken)
	fresh.tokens["id_token"] = jsonRawString(tokens.IDToken)
	if tokens.RefreshToken != "" {
		fresh.tokens["refresh_token"] = jsonRawString(tokens.RefreshToken)
	}
	rawTokens, err := json.Marshal(fresh.tokens)
	if err != nil {
		return Credentials{}, errors.New("codex: encode auth.json")
	}
	fresh.raw["tokens"] = rawTokens
	fresh.raw["last_refresh"] = jsonRawString(a.now().UTC().Format(time.RFC3339Nano))
	data, err := json.Marshal(fresh.raw)
	if err != nil {
		return Credentials{}, errors.New("codex: encode auth.json")
	}

	if err := writeAtomic(path, data); err != nil {
		return Credentials{}, fmt.Errorf("codex auth: write auth.json: %w", err)
	}

	fresh.accessToken = tokens.AccessToken
	fresh.idToken = tokens.IDToken
	if tokens.RefreshToken != "" {
		fresh.refreshToken = tokens.RefreshToken
	}
	if info, err := os.Stat(path); err == nil {
		a.storeCache(fresh, info)
	}
	return fresh.credentials(), nil
}

// postRefresh runs the refresh grant against TokenURL with a 45s bound. It
// never returns the endpoint body: only the status and the error code are
// carried out (REQ-CDX-003, security).
func (a *Auth) postRefresh(ctx context.Context, refreshToken string) (tokenResponse, error) {
	body, err := json.Marshal(map[string]string{
		"client_id":     a.opts.ClientID,
		"grant_type":    "refresh_token",
		"refresh_token": refreshToken,
	})
	if err != nil {
		return tokenResponse{}, errors.New("codex auth: encode refresh request")
	}

	reqCtx, cancel := context.WithTimeout(ctx, refreshTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, a.opts.TokenURL, bytes.NewReader(body))
	if err != nil {
		return tokenResponse{}, fmt.Errorf("codex auth: build refresh request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := a.opts.HTTP.Do(req)
	if err != nil {
		return tokenResponse{}, fmt.Errorf("codex auth: refresh request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		var out tokenResponse
		if err := json.NewDecoder(io.LimitReader(resp.Body, maxErrorBody)).Decode(&out); err != nil {
			return tokenResponse{}, errors.New("codex auth: invalid refresh response")
		}
		if out.AccessToken == "" {
			return tokenResponse{}, errors.New("codex auth: refresh response is missing an access token")
		}
		return out, nil
	}

	if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnauthorized {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
		switch refreshErrorCode(raw) {
		case "invalid_grant", "refresh_token_reused", "refresh_token_expired", "refresh_token_invalidated":
			return tokenResponse{}, errRefreshRejected
		}
	}
	// Transient class: carry the status only, never the body.
	return tokenResponse{}, fmt.Errorf("codex auth: refresh failed with status %d", resp.StatusCode)
}

// refreshErrorCode extracts the OAuth error code from either
// {"error":"invalid_grant"} or {"error":{"code":"refresh_token_reused"}}.
func refreshErrorCode(body []byte) string {
	var payload struct {
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || len(payload.Error) == 0 {
		return ""
	}
	var code string
	if err := json.Unmarshal(payload.Error, &code); err == nil {
		return code
	}
	var obj struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(payload.Error, &obj); err == nil {
		return obj.Code
	}
	return ""
}

// lock takes an exclusive flock on path, creating it 0600 and never removing
// it. It polls a try-lock until LockWait before giving up (REQ-CDX-003).
func (a *Auth) lock(ctx context.Context, path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("codex auth: open %s: %w", filepath.Base(path), err)
	}
	deadline := time.Now().Add(a.opts.LockWait)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() {
				_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
				_ = f.Close()
			}, nil
		}
		if !wouldBlock(err) {
			_ = f.Close()
			return nil, fmt.Errorf("codex auth: lock %s: %w", filepath.Base(path), err)
		}
		if err := ctx.Err(); err != nil {
			_ = f.Close()
			return nil, err
		}
		if !time.Now().Before(deadline) {
			_ = f.Close()
			return nil, fmt.Errorf("codex auth: timed out waiting for %s", filepath.Base(path))
		}
		time.Sleep(lockPoll)
	}
}

func wouldBlock(err error) bool {
	return err == syscall.EWOULDBLOCK || err == syscall.EAGAIN
}

// writeAtomic writes data to a 0600 temp file in the file's directory, fsyncs
// it, and renames it over path (REQ-CDX-003).
func writeAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".auth-*.tmp")
	if err != nil {
		return err
	}
	name := f.Name()
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		_ = os.Remove(name)
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(name)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(name)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}

// load reads auth.json, serving the parsed file while its size and mtime stay
// the same (REQ-CDX-002).
func (a *Auth) load() (*authDoc, error) {
	info, err := os.Stat(a.authPath())
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNotSignedIn
		}
		return nil, fmt.Errorf("codex auth: stat auth.json: %w", err)
	}

	a.cacheMu.Lock()
	entry := a.cache
	a.cacheMu.Unlock()
	if entry != nil && entry.size == info.Size() && entry.mod.Equal(info.ModTime()) {
		return entry.doc, nil
	}

	doc, err := a.readFresh()
	if err != nil {
		return nil, err
	}
	a.storeCache(doc, info)
	return doc, nil
}

// readFresh reads and parses auth.json without touching the cache. It is used
// under the locks, where the on-disk file is the source of truth.
func (a *Auth) readFresh() (*authDoc, error) {
	data, err := os.ReadFile(a.authPath())
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNotSignedIn
		}
		return nil, fmt.Errorf("codex auth: read auth.json: %w", err)
	}
	return parseAuthDoc(data)
}

func (a *Auth) storeCache(doc *authDoc, info os.FileInfo) {
	a.cacheMu.Lock()
	a.cache = &cacheEntry{size: info.Size(), mod: info.ModTime(), doc: doc}
	a.cacheMu.Unlock()
}

func parseAuthDoc(data []byte) (*authDoc, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, errors.New("codex auth: auth.json is invalid")
	}
	doc := &authDoc{raw: raw}
	doc.authMode = rawString(raw["auth_mode"])
	if tokenRaw, ok := raw["tokens"]; ok {
		var tokens map[string]json.RawMessage
		if err := json.Unmarshal(tokenRaw, &tokens); err == nil && tokens != nil {
			doc.tokens = tokens
			doc.hasTokens = true
			doc.idToken = rawString(tokens["id_token"])
			doc.accessToken = rawString(tokens["access_token"])
			doc.refreshToken = rawString(tokens["refresh_token"])
			doc.accountID = rawString(tokens["account_id"])
		}
	}
	return doc, nil
}

func rawString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return ""
	}
	return s
}

func jsonRawString(s string) json.RawMessage {
	b, _ := json.Marshal(s)
	return b
}

// signedIn reports a ChatGPT login. An empty auth_mode with tokens counts as
// chatgpt; any other mode (an API-key file) does not (REQ-CDX-002).
func (d *authDoc) signedIn() bool {
	if d.authMode != "" && d.authMode != "chatgpt" {
		return false
	}
	return d.hasTokens && d.accessToken != ""
}

func (d *authDoc) credentials() Credentials {
	id := d.accountID
	if id == "" {
		id = jwtClaimString(d.idToken, authClaimKey, "chatgpt_account_id")
	}
	return Credentials{AccessToken: d.accessToken, AccountID: id}
}

// expiring reports a JWT exp within five minutes of now, or already past. A
// token whose exp cannot be read is left to the caller's 401 path.
func (a *Auth) expiring(accessToken string) bool {
	exp, ok := jwtExp(accessToken)
	if !ok {
		return false
	}
	return exp.Before(a.now().Add(expiryWindow))
}

// jwtClaims decodes the payload of a JWT without checking its signature. The
// claims are only used for exp, plan, e-mail, and account id.
func jwtClaims(token string) map[string]any {
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return nil
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		payload, err = base64.URLEncoding.DecodeString(parts[1])
		if err != nil {
			return nil
		}
	}
	var claims map[string]any
	if err := json.Unmarshal(payload, &claims); err != nil {
		return nil
	}
	return claims
}

func jwtExp(token string) (time.Time, bool) {
	claims := jwtClaims(token)
	if claims == nil {
		return time.Time{}, false
	}
	switch v := claims["exp"].(type) {
	case float64:
		return time.Unix(int64(v), 0), true
	case json.Number:
		n, err := v.Int64()
		if err != nil {
			return time.Time{}, false
		}
		return time.Unix(n, 0), true
	}
	return time.Time{}, false
}

func jwtClaimString(token, section, key string) string {
	claims := jwtClaims(token)
	if claims == nil {
		return ""
	}
	if section != "" {
		nested, ok := claims[section].(map[string]any)
		if !ok {
			return ""
		}
		claims = nested
	}
	s, _ := claims[key].(string)
	return s
}
