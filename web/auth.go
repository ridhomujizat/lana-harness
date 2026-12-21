package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
)

const (
	sessionCookieName = "lana_session"
	csrfHeaderName    = "X-Lana-CSRF"
	sessionIdleTTL    = 12 * time.Hour
	authMaxBody       = 4 << 10
	randomBytesLen    = 32

	// The UI messages of the contract (api-contract.md, "Error messages for
	// the UI").
	invalidPasswordMessage     = "That password is not right."
	tooManyAttemptsMessage     = "Too many tries. Wait 5 minutes or reset your password."
	linkExpiredMessage         = "This link has expired. Restart lana to get a new one."
	codeExpiredMessage         = "Ask for a new code."
	invalidCodeMessage         = "That code is not right."
	telegramUnavailableMessage = "Telegram reset is not available."
)

// TelegramResetSender is the daemon port that delivers a reset code to the
// owners' Telegram chats (REQ-WLG-004). cmd/lana implements it with the running
// Telegram channel.
type TelegramResetSender interface {
	// ResetAvailable reports that a Telegram reset code can be sent: the
	// channel is polling and at least one owner has a private-chat route.
	ResetAvailable() bool
	// SendOwnerCode sends code to every owner private chat and returns the
	// number of messages sent.
	SendOwnerCode(ctx context.Context, code string) (int, error)
}

// session is the session data put in an authenticated request context.
type session struct {
	key       [sha256.Size]byte
	csrf      string
	csrfHash  [sha256.Size]byte
	expiresAt time.Time
	// The remote-access fields of REQ-RA-020. remote is false on a local
	// session; controlUntil is the zero time when control is locked.
	remote       bool
	login        string
	device       string
	controlUntil time.Time
}

type contextKey int

const sessionContextKey contextKey = iota

// sessionFromContext returns the browser session of an authenticated request.
func sessionFromContext(ctx context.Context) (session, bool) {
	sess, ok := ctx.Value(sessionContextKey).(session)
	return sess, ok
}

func (s *Server) nowTime() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// SetTelegramResetSender installs the Telegram reset port. The daemon calls it
// before the server starts serving.
func (s *Server) SetTelegramResetSender(sender TelegramResetSender) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.telegramReset = sender
}

func (s *Server) telegramResetSender() TelegramResetSender {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.telegramReset
}

func (s *Server) telegramResetAvailable() bool {
	if sender := s.telegramResetSender(); sender != nil {
		return sender.ResetAvailable()
	}
	return false
}

// SignInLink creates a one-time sign-in link for the server address. The code
// lives in memory only and is valid for 15 minutes (REQ-WLG-002).
func (s *Server) SignInLink() (string, error) {
	return s.SignInLinkTo("")
}

// SignInLinkTo creates a one-time sign-in link that opens next after the owner
// signs in. next is kept only when SafeNextHash accepts it; anything else is
// dropped and the link opens the default page (spec #41).
func (s *Server) SignInLinkTo(next string) (string, error) {
	code, err := s.signInCodes.create()
	if err != nil {
		return "", err
	}
	link := "http://" + s.Addr() + "/#/welcome?code=" + code
	if safe, ok := SafeNextHash(next); ok {
		link += "&next=" + url.QueryEscape(safe)
	}
	return link, nil
}

// maxNextHashLen bounds the next hash of a sign-in link.
const maxNextHashLen = 256

// SafeNextHash reports whether next is an in-app dashboard hash a sign-in link
// may open after the claim: it starts with "#/", is at most 256 bytes, uses only
// URL-safe characters, and is not one of the sign-in pages themselves. The
// dashboard checks the same rule before it follows next (spec #41).
func SafeNextHash(next string) (string, bool) {
	if len(next) < 3 || len(next) > maxNextHashLen || !strings.HasPrefix(next, "#/") {
		return "", false
	}
	for _, r := range next[1:] {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case strings.ContainsRune("/-_.~?=&%+", r):
		default:
			return "", false
		}
	}
	if strings.HasPrefix(next, "#//") {
		return "", false
	}
	path := next[2:]
	if i := strings.IndexAny(path, "/?"); i >= 0 {
		path = path[:i]
	}
	switch path {
	case "welcome", "login", "forgot":
		return "", false
	}
	return next, true
}

// OpenOnStart runs REQ-WLG-001: when no password is set or a reset was
// requested, it creates a sign-in link, writes it once to stderr, and opens it
// with open when [web] open_browser is on. The daemon calls it after the
// listener is up. reset_requested is cleared by SetPassword, so the flag
// survives until the owner sets a password through the link.
func (s *Server) OpenOnStart(open func(string) error) {
	if s.credentials == nil {
		return
	}
	if s.credentials.PasswordSet() && !s.credentials.ResetRequested() {
		return
	}
	link, err := s.SignInLink()
	if err != nil {
		s.logger.Error("web: create sign-in link", "error", err)
		return
	}
	_, _ = fmt.Fprintf(s.cfg.Stderr, "web: open this link to set your password: %s\n", link)
	if !s.cfg.OpenBrowser || open == nil {
		return
	}
	if err := open(link); err != nil {
		s.logger.Warn("web: open browser", "error", err)
	}
}

// authenticate applies the Host, Origin, cookie, and CSRF checks in order.
// Authenticated peer daemon requests bypass browser checks on allowlisted
// routes only (spec 95 API-MDV-040, API-MDV-050).
func (s *Server) authenticate(next http.Handler) http.Handler {
	browser := s.checkHost(s.checkOrigin(s.requireSession(s.checkCSRF(next))))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if peer, ok := peerFromContext(r.Context()); ok {
			if peer.ID == "" {
				writeAPIError(w, http.StatusUnauthorized, "peer_unknown", "peer authentication required")
				return
			}
			rel := strings.TrimPrefix(r.URL.Path, "/v1/")
			if !strings.HasPrefix(r.URL.Path, "/v1/") || !isPeerAllowedRoute(r.Method, rel) {
				writeAPIError(w, http.StatusUnauthorized, "peer_unknown", "route not allowed for peer")
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		browser.ServeHTTP(w, r)
	})
}

func (s *Server) checkHost(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if peer, ok := peerFromContext(r.Context()); ok && peer.ID != "" {
			next.ServeHTTP(w, r)
			return
		}
		if remote, ok := remoteFromContext(r.Context()); ok {
			// The gate already checked this; keep the check (REQ-RA-004).
			if !strings.EqualFold(remote.Host, s.remoteConfig().Host) {
				writeAPIError(w, http.StatusForbidden, "forbidden_host", "host is not allowed")
				return
			}
		} else if !strings.EqualFold(r.Host, s.Addr()) {
			writeAPIError(w, http.StatusForbidden, "forbidden_host", "host is not allowed")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// expectedOrigin is the single Origin a same-origin request may carry: the
// ts.net https URL for a remote request, the loopback http URL otherwise
// (REQ-RA-004).
func (s *Server) expectedOrigin(r *http.Request) string {
	if _, ok := remoteFromContext(r.Context()); ok {
		return "https://" + s.remoteConfig().Host
	}
	return "http://" + s.Addr()
}

func (s *Server) checkOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isStateChanging(r.Method) {
			if origin := r.Header.Get("Origin"); origin != "" && origin != s.expectedOrigin(r) {
				writeAPIError(w, http.StatusForbidden, "forbidden_origin", "origin is not allowed")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(sessionCookieName)
		if err != nil {
			writeAPIError(w, http.StatusUnauthorized, "unauthenticated", "authentication required")
			return
		}
		sess, ok, err := s.sessions.touch(cookie.Value, s.nowTime())
		if err != nil {
			s.logger.Warn("web: save browser session", "error", err)
		}
		if !ok || !sessionMatchesRequest(r, sess) {
			writeAPIError(w, http.StatusUnauthorized, "unauthenticated", "authentication required")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), sessionContextKey, sess)))
	})
}

// sessionMatchesRequest applies REQ-RA-022: a remote session is valid only for
// a remote request whose login matches, and a local session only for a local
// request. The comparison is case-insensitive; with require_identity off, two
// empty logins match.
func sessionMatchesRequest(r *http.Request, sess session) bool {
	remote, isRemote := remoteFromContext(r.Context())
	if sess.remote != isRemote {
		return false
	}
	if !isRemote {
		return true
	}
	return strings.EqualFold(sess.login, remote.Login)
}

func (s *Server) checkCSRF(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isStateChanging(r.Method) {
			sess, ok := sessionFromContext(r.Context())
			got := r.Header.Get(csrfHeaderName)
			gotHash := sha256.Sum256([]byte(got))
			if !ok || got == "" || subtle.ConstantTimeCompare(gotHash[:], sess.csrfHash[:]) != 1 {
				writeAPIError(w, http.StatusForbidden, "csrf_invalid", "CSRF token is missing or invalid")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func isStateChanging(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

// handleAuthState answers GET /v1/auth/state (API-WLG-001). For a remote
// request it also carries the Tailscale identity chip of REQ-RA-027.
func (s *Server) handleAuthState(w http.ResponseWriter, r *http.Request) {
	response := struct {
		PasswordSet   bool   `json:"password_set"`
		TelegramReset bool   `json:"telegram_reset"`
		LockedUntil   *int64 `json:"locked_until"`
		Remote        bool   `json:"remote"`
		Login         string `json:"login,omitempty"`
		Device        string `json:"device,omitempty"`
	}{
		PasswordSet:   s.credentials.PasswordSet(),
		TelegramReset: s.telegramResetAvailable(),
	}
	if remote, ok := remoteFromContext(r.Context()); ok {
		response.Remote = true
		response.Login = remote.Login
		response.Device = s.whoisDevice(r.Context(), remote.IP)
	}
	if until := s.loginLock.lockedUntilTime(); !until.IsZero() {
		ms := until.UnixMilli()
		response.LockedUntil = &ms
	}
	writeJSON(w, http.StatusOK, response)
}

// handleClaim answers POST /v1/auth/claim (API-WLG-002): a valid sign-in code
// plus a new password sets the password, consumes the code, and signs in.
func (s *Server) handleClaim(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code     string `json:"code"`
		Password string `json:"password"`
	}
	if !decodeJSONObject(w, r, authMaxBody, &body) {
		return
	}
	if len([]rune(body.Password)) < minPasswordChars {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "password must be at least 8 characters")
		return
	}
	if s.credentials == nil {
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	if !s.signInCodes.consume(body.Code) {
		writeAPIError(w, http.StatusGone, "link_expired", linkExpiredMessage)
		return
	}
	if err := s.applyPassword(body.Password, nil); err != nil {
		s.logger.Error("web: claim: set password", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	s.issueSession(w, r)
}

// handleLogin answers POST /v1/auth/login (API-WLG-003). A password works once
// one is set; the legacy owner token works only while no password is set.
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password *string `json:"password"`
		Token    *string `json:"token"`
	}
	if !decodeJSONObject(w, r, authMaxBody, &body) {
		return
	}
	if (body.Password == nil) == (body.Token == nil) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "request body must name exactly one of password or token")
		return
	}
	if body.Password != nil {
		if s.credentials == nil || !s.credentials.PasswordSet() {
			writeAPIError(w, http.StatusUnauthorized, "invalid_password", invalidPasswordMessage)
			return
		}
		if s.loginLock.lockedUntilTime() != (time.Time{}) {
			writeAPIError(w, http.StatusTooManyRequests, "too_many_attempts", tooManyAttemptsMessage)
			return
		}
		if !s.credentials.VerifyPassword(*body.Password) {
			s.loginLock.fail()
			s.logger.Info("web: login failed")
			if _, ok := remoteFromContext(r.Context()); ok {
				s.auditRemoteSignInFailed(r)
			}
			writeAPIError(w, http.StatusUnauthorized, "invalid_password", invalidPasswordMessage)
			return
		}
		s.loginLock.success()
	} else if s.credentials == nil || !s.credentials.VerifyToken(*body.Token) {
		s.logger.Info("web: login failed")
		writeAPIError(w, http.StatusUnauthorized, "invalid_password", invalidPasswordMessage)
		return
	}
	s.logger.Info("web: login succeeded")
	s.issueSession(w, r)
}

// handleResetTelegram answers POST /v1/auth/reset/telegram (API-WLG-004).
func (s *Server) handleResetTelegram(w http.ResponseWriter, r *http.Request) {
	var body struct{}
	if !decodeJSONObject(w, r, authMaxBody, &body) {
		return
	}
	sender := s.telegramResetSender()
	if sender == nil || !sender.ResetAvailable() {
		writeAPIError(w, http.StatusConflict, "telegram_unavailable", telegramUnavailableMessage)
		return
	}
	code, err := newResetCode()
	if err != nil {
		s.logger.Error("web: reset: generate code", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	if !s.resetCodes.start(code) {
		writeAPIError(w, http.StatusTooManyRequests, "too_many_attempts", tooManyAttemptsMessage)
		return
	}
	sent, err := sender.SendOwnerCode(r.Context(), code)
	if err != nil {
		s.logger.Error("web: reset: send code", "error", err)
		writeAPIError(w, http.StatusConflict, "telegram_unavailable", telegramUnavailableMessage)
		return
	}
	writeJSON(w, http.StatusAccepted, struct {
		SentTo int `json:"sent_to"`
	}{SentTo: sent})
}

// handleResetVerify answers POST /v1/auth/reset/verify (API-WLG-005).
func (s *Server) handleResetVerify(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code     string `json:"code"`
		Password string `json:"password"`
	}
	if !decodeJSONObject(w, r, authMaxBody, &body) {
		return
	}
	if len([]rune(body.Password)) < minPasswordChars {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "password must be at least 8 characters")
		return
	}
	ok, expired := s.resetCodes.verify(body.Code)
	if expired {
		writeAPIError(w, http.StatusGone, "code_expired", codeExpiredMessage)
		return
	}
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "invalid_code", invalidCodeMessage)
		return
	}
	if err := s.applyPassword(body.Password, nil); err != nil {
		s.logger.Error("web: reset verify: set password", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	s.issueSession(w, r)
}

// handleResetRestart answers POST /v1/auth/reset/restart (API-WLG-006): it
// marks reset_requested so the next daemon start opens a sign-in link.
func (s *Server) handleResetRestart(w http.ResponseWriter, r *http.Request) {
	var body struct{}
	if !decodeJSONObject(w, r, authMaxBody, &body) {
		return
	}
	if err := s.credentials.SetResetRequested(true); err != nil {
		s.logger.Error("web: reset restart: set flag", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	writeJSON(w, http.StatusAccepted, struct{}{})
}

// handleChangePassword answers POST /v1/auth/password (API-WLG-007). It ends
// every other browser session.
func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	sess, ok := sessionFromContext(r.Context())
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "unauthenticated", "authentication required")
		return
	}
	var body struct {
		Current  string `json:"current"`
		Password string `json:"password"`
	}
	if !decodeJSONObject(w, r, authMaxBody, &body) {
		return
	}
	if len([]rune(body.Password)) < minPasswordChars {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "password must be at least 8 characters")
		return
	}
	if s.credentials == nil || !s.credentials.VerifyPassword(body.Current) {
		writeAPIError(w, http.StatusUnauthorized, "invalid_password", invalidPasswordMessage)
		return
	}
	if err := s.applyPassword(body.Password, &sess.key); err != nil {
		s.logger.Error("web: change password", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	writeJSON(w, http.StatusOK, struct{}{})
}

// applyPassword stores the new password and ends the other browser sessions.
// keep names the caller's session, or nil to end all of them.
func (s *Server) applyPassword(password string, keep *[sha256.Size]byte) error {
	if err := s.credentials.SetPassword(password, s.nowTime()); err != nil {
		return err
	}
	var key [sha256.Size]byte
	if keep != nil {
		key = *keep
	}
	if _, err := s.sessions.revokeOthers(key); err != nil {
		s.logger.Warn("web: save browser sessions after password change", "error", err)
	}
	return nil
}

// issueSession creates a browser session and answers with its CSRF value.
func (s *Server) issueSession(w http.ResponseWriter, r *http.Request) {
	sess, err := s.startSession(w, r)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		CSRF string `json:"csrf"`
	}{CSRF: sess.csrf})
}

// startSession creates a browser session and sets its cookie on w. It logs a
// failure; the caller answers the request. A remote request records the
// Tailscale identity and announces the sign-in (REQ-RA-020, REQ-RA-023,
// REQ-RA-070).
func (s *Server) startSession(w http.ResponseWriter, r *http.Request) (session, error) {
	cookie, err := randomToken()
	if err != nil {
		s.logger.Error("web: generate session cookie", "error", err)
		return session{}, err
	}
	remote, isRemote := remoteFromContext(r.Context())
	var sess session
	if isRemote {
		sess, err = s.sessions.addRemote(cookie, r.UserAgent(), remoteIdentity{
			Login:  remote.Login,
			Device: s.whoisDevice(r.Context(), remote.IP),
			IP:     remote.IP,
		}, s.nowTime())
	} else {
		sess, err = s.sessions.add(cookie, r.UserAgent(), s.nowTime())
	}
	if err != nil {
		s.logger.Error("web: save browser session", "error", err)
		return session{}, err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    cookie,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   isRemote,
	})
	if isRemote {
		s.announceRemoteSignIn(r, sess)
	}
	return sess, nil
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if sess, ok := sessionFromContext(r.Context()); ok {
		if err := s.sessions.delete(sess.key); err != nil {
			s.logger.Warn("web: logout: save browser sessions", "error", err)
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
	w.WriteHeader(http.StatusNoContent)
}

// handleSession answers GET /v1/auth/session. Besides the CSRF value and the
// expiry it carries the remote-access fields of REQ-RA-026.
func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	sess, ok := sessionFromContext(r.Context())
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "unauthenticated", "authentication required")
		return
	}
	device := sess.device
	if remote, isRemote := remoteFromContext(r.Context()); isRemote && device == "" {
		device = s.whoisDevice(r.Context(), remote.IP)
	}
	controlUntil := int64(0)
	if !sess.controlUntil.IsZero() {
		controlUntil = sess.controlUntil.UnixMilli()
	}
	cfg := s.remoteConfig()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(struct {
		CSRF         string `json:"csrf"`
		ExpiresAt    int64  `json:"expires_at"`
		Remote       bool   `json:"remote"`
		Login        string `json:"login,omitempty"`
		Device       string `json:"device,omitempty"`
		Terminal     string `json:"terminal,omitempty"`
		ControlUntil int64  `json:"control_until"`
		TelegramCode bool   `json:"telegram_code"`
	}{
		CSRF:         sess.csrf,
		ExpiresAt:    sess.expiresAt.UnixMilli(),
		Remote:       sess.remote,
		Login:        sess.login,
		Device:       device,
		Terminal:     cfg.Terminal,
		ControlUntil: controlUntil,
		TelegramCode: cfg.ConfirmWith == core.WebRemoteConfirmPasswordOrTelegram && s.telegramResetAvailable(),
	})
}

// randomToken returns 32 random bytes as base64url without padding.
func randomToken() (string, error) {
	buf := make([]byte, randomBytesLen)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// isLowerHexSHA256 reports whether value is 64 lowercase hex characters.
func isLowerHexSHA256(value string) bool {
	if len(value) != 2*sha256.Size {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

type apiError struct {
	Code    string           `json:"code"`
	Message string           `json:"message"`
	Details []map[string]any `json:"details,omitempty"`
}

type errorEnvelope struct {
	Error apiError `json:"error"`
}

func writeAPIError(w http.ResponseWriter, status int, code, message string) {
	writeAPIErrorDetails(w, status, code, message, nil)
}

func writeAPIErrorDetails(w http.ResponseWriter, status int, code, message string, details []map[string]any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(errorEnvelope{Error: apiError{Code: code, Message: message, Details: details}})
}
