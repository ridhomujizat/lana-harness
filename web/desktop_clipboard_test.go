package web

import (
	"context"
	"net/http"
	"testing"
)

func TestDesktopClipboard(t *testing.T) {
	s, cookie, csrf := newLoggedInSessionServer(t, newFakeKnowledgeBackend())
	var got string
	s.writeClipboard = func(_ context.Context, text string) error {
		got = text
		return nil
	}
	call := func(body, token string) int {
		return serveAuth(s, sessionTestRequest(http.MethodPost, "/v1/desktop/clipboard", body, cookie, token)).Code
	}
	if code := call(`{"text":"satu\ndua é"}`, csrf); code != http.StatusNoContent || got != "satu\ndua é" {
		t.Fatal(code, got)
	}
	got = ""
	if code := call(`{"text":""}`, csrf); code != http.StatusBadRequest {
		t.Fatal(code)
	}
	if code := call(`{"text":"x"}`, ""); code != http.StatusForbidden || got != "" {
		t.Fatal("copied without the CSRF token", code)
	}
	// A linked laptop must not set the clipboard of this one.
	if isPeerAllowedRoute(http.MethodPost, "desktop/clipboard") {
		t.Fatal("open to linked laptops")
	}
}
