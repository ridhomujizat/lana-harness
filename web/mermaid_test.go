package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/mermaid"
)

// TestRenderMermaid covers the 200 response of POST /v1/render/mermaid.
func TestRenderMermaid(t *testing.T) {
	s, cookie, csrf := newLoggedInSessionServer(t, newFakeWebBackend())
	body, err := json.Marshal(map[string]string{
		"source": "flowchart TD\n  A[Start] --> B[End]\n",
		"theme":  "dark",
	})
	if err != nil {
		t.Fatal(err)
	}
	rr := serveAuth(s, sessionTestRequest(http.MethodPost, "/v1/render/mermaid", string(body), cookie, csrf))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", rr.Code, rr.Body.String())
	}
	var got struct {
		SVG    string  `json:"svg"`
		Width  float64 `json:"width"`
		Height float64 `json:"height"`
		Type   string  `json:"type"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("body %q: %v", rr.Body.String(), err)
	}
	if !strings.Contains(got.SVG, "<svg") {
		t.Fatalf("svg does not contain an <svg> tag: %q", got.SVG[:min(len(got.SVG), 120)])
	}
	if !strings.Contains(got.SVG, "#e8e6e1") {
		t.Fatal("dark theme SVG does not use the dark foreground colour")
	}
	if got.Width <= 0 || got.Height <= 0 {
		t.Fatalf("width/height = %v/%v, want both > 0", got.Width, got.Height)
	}
	if got.Type == "" {
		t.Fatal("type is empty")
	}
}

// TestRenderMermaidSyntaxError covers the 422 mermaid_syntax response.
func TestRenderMermaidSyntaxError(t *testing.T) {
	s, cookie, csrf := newLoggedInSessionServer(t, newFakeWebBackend())
	body, err := json.Marshal(map[string]string{
		"source": "flowchart TD\n  A[unclosed --> B\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	rr := serveAuth(s, sessionTestRequest(http.MethodPost, "/v1/render/mermaid", string(body), cookie, csrf))
	assertAuthError(t, rr, http.StatusUnprocessableEntity, "mermaid_syntax")
}

// TestRenderMermaidBadRequest covers invalid JSON, empty source, and an
// unknown theme.
func TestRenderMermaidBadRequest(t *testing.T) {
	s, cookie, csrf := newLoggedInSessionServer(t, newFakeWebBackend())
	cases := []string{
		"{not json",
		`{"source":"","theme":"light"}`,
		`{"source":"flowchart TD\n  A --> B\n","theme":"sepia"}`,
	}
	for _, body := range cases {
		rr := serveAuth(s, sessionTestRequest(http.MethodPost, "/v1/render/mermaid", body, cookie, csrf))
		assertAuthError(t, rr, http.StatusBadRequest, "bad_request")
	}
}

// TestRenderMermaidTooLarge covers the 413 too_large response.
func TestRenderMermaidTooLarge(t *testing.T) {
	s, cookie, csrf := newLoggedInSessionServer(t, newFakeWebBackend())
	body, err := json.Marshal(map[string]string{
		"source": strings.Repeat("a", mermaid.MaxSourceBytes+1),
	})
	if err != nil {
		t.Fatal(err)
	}
	rr := serveAuth(s, sessionTestRequest(http.MethodPost, "/v1/render/mermaid", string(body), cookie, csrf))
	assertAuthError(t, rr, http.StatusRequestEntityTooLarge, "too_large")
}

// TestRenderMermaidRequiresAuth covers the auth middleware on the route.
func TestRenderMermaidRequiresAuth(t *testing.T) {
	s, _ := newSessionTestServer(t, newFakeWebBackend())
	req := authRequest(http.MethodPost, "/v1/render/mermaid", `{"source":"flowchart TD\n  A --> B\n"}`)
	rr := serveAuth(s, req)
	assertAuthError(t, rr, http.StatusUnauthorized, "unauthenticated")
}
