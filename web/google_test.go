package web

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/googleacct"
)

type fakeGoogleBackend struct {
	calls []string
	err   error
}

func (f *fakeGoogleBackend) GoogleAccounts() []GoogleAccountView { return nil }
func (f *fakeGoogleBackend) Add(_ context.Context, alias, _ string) error {
	f.calls = append(f.calls, "add "+alias)
	return f.err
}

func (f *fakeGoogleBackend) StartSignIn(_ context.Context, alias string) (string, error) {
	f.calls = append(f.calls, "sign-in "+alias)
	return "https://accounts.google.com/x", f.err
}

func (f *fakeGoogleBackend) SetApproval(alias, mode string) error {
	f.calls = append(f.calls, "approval "+alias+" "+mode)
	return f.err
}

func (f *fakeGoogleBackend) Remove(_ context.Context, alias string) (bool, error) {
	f.calls = append(f.calls, "remove "+alias)
	return true, f.err
}

func TestGoogleRoutes(t *testing.T) {
	s, token, _ := newRemoteTestServer(t, remoteEnabledConfig())
	backend := &fakeGoogleBackend{}
	s.SetGoogle(backend)
	changes := []struct{ method, target, body string }{
		{http.MethodPost, "/v1/google/accounts", `{"alias":"a","client_json":"{}"}`},
		{http.MethodPost, "/v1/google/accounts/a/sign-in", `{}`},
		{http.MethodPatch, "/v1/google/accounts/a", `{"approval":"auto"}`},
		{http.MethodDelete, "/v1/google/accounts/a", ``},
	}

	// Without a session nothing answers.
	if rr := serveAuth(s, authRequest(http.MethodGet, "/v1/google/accounts", "")); rr.Code != http.StatusUnauthorized {
		t.Fatalf("no session: %d", rr.Code)
	}

	// A phone may look but not change anything.
	rr := serveAuth(s, remoteHostRequest(http.MethodPost, "/v1/auth/login", tokenLoginBody(t, token), remoteTestLogin))
	phone, phoneCSRF := authCookie(t, rr), loginCSRF(t, rr)
	for _, c := range changes {
		req := remoteHostRequest(c.method, c.target, c.body, remoteTestLogin)
		req.AddCookie(phone)
		req.Header.Set(csrfHeaderName, phoneCSRF)
		assertAuthError(t, serveAuth(s, req), http.StatusForbidden, "remote_forbidden")
	}
	if len(backend.calls) != 0 {
		t.Fatalf("calls = %v", backend.calls)
	}

	cookie, csrf := loginAndSession(t, s, token)
	for _, c := range changes {
		req := authRequest(c.method, c.target, c.body)
		req.AddCookie(cookie)
		req.Header.Set(csrfHeaderName, csrf)
		if rr := serveAuth(s, req); rr.Code >= 300 {
			t.Fatalf("%s %s: %d %s", c.method, c.target, rr.Code, rr.Body)
		}
	}
	if got := strings.Join(backend.calls, ", "); got != "add a, sign-in a, approval a auto, remove a" {
		t.Fatalf("calls = %s", got)
	}

	backend.err = &googleacct.Error{Code: "exists", Message: "taken"}
	req := authRequest(changes[0].method, changes[0].target, changes[0].body)
	req.AddCookie(cookie)
	req.Header.Set(csrfHeaderName, csrf)
	assertAuthError(t, serveAuth(s, req), http.StatusConflict, "exists")
}
