package web

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/workbench/preview"
)

func TestWorkbenchFileOpen(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("desktop open is darwin-only")
	}
	s, cookie, csrf, root := newFigcraftEnv(t, &fakeFigcraft{})
	file := filepath.Join(root, "report.pdf")
	if err := os.WriteFile(file, []byte("%PDF-1.4"), 0o644); err != nil {
		t.Fatal(err)
	}

	var gotPath string
	var gotReveal bool
	s.openDesktopFile = func(_ context.Context, abs string, reveal bool) error {
		gotPath = abs
		gotReveal = reveal
		return nil
	}

	// Default app open.
	rr := workbenchRequest(s, http.MethodPost, "/v1/workbench/file/open", `{"path":`+strconvQuote(file)+`,"mode":"open"}`, cookie, csrf)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("open status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if gotPath != preview.Resolve(file) || gotReveal {
		t.Fatalf("open got (%q, %v)", gotPath, gotReveal)
	}

	// Reveal in Finder.
	rr = workbenchRequest(s, http.MethodPost, "/v1/workbench/file/open", `{"path":`+strconvQuote(file)+`,"mode":"reveal"}`, cookie, csrf)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("reveal status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if gotPath != preview.Resolve(file) || !gotReveal {
		t.Fatalf("reveal got (%q, %v)", gotPath, gotReveal)
	}

	// Invalid mode rejected.
	rr = workbenchRequest(s, http.MethodPost, "/v1/workbench/file/open", `{"path":`+strconvQuote(file)+`,"mode":"exec"}`, cookie, csrf)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("invalid mode status = %d", rr.Code)
	}

	// Forbidden path rejected.
	rr = workbenchRequest(s, http.MethodPost, "/v1/workbench/file/open", `{"path":"/etc/passwd","mode":"open"}`, cookie, csrf)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("forbidden status = %d, body = %s", rr.Code, rr.Body.String())
	}
}
