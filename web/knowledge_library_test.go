package web

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/knowledge"
)

type fakeLibrary struct {
	*testPublisher
}

func (b *fakeLibrary) KnowledgeLibrary() core.KnowledgeLibrary { return b }
func (b *fakeLibrary) LibrarySources(context.Context) ([]core.LibrarySource, error) {
	return []core.LibrarySource{{Path: "sources/a.md", Status: "done"}}, nil
}
func (b *fakeLibrary) LibrarySource(_ context.Context, path string, offset int64) (core.LibraryDocument, error) {
	return core.LibraryDocument{LibrarySource: core.LibrarySource{Path: path}, Text: "original", Next: offset + 42}, nil
}

type testPDF struct{ *strings.Reader }

func (testPDF) Close() error { return nil }
func (b *fakeLibrary) LibraryPDF(string) (io.ReadSeekCloser, error) {
	return testPDF{strings.NewReader("%PDF-demo")}, nil
}
func (b *fakeLibrary) WikiRules() (core.WikiRules, error) { return b.vault.WikiRules() }
func (b *fakeLibrary) SaveWikiRules(in core.WikiRules) (core.WikiRules, error) {
	return b.vault.SaveWikiRules(in)
}
func (b *fakeLibrary) ClipArticle(_ context.Context, url string) (string, string, error) {
	return "Draft", url, nil
}

func TestLibraryRoutes(t *testing.T) {
	v, err := knowledge.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b := &fakeLibrary{&testPublisher{newFakeKnowledgeBackend(), v}}
	b.status = core.KnowledgeStatus{Available: true, Agent: "assistant"}
	s, cookie, csrf := newLoggedInSessionServer(t, b)
	do := func(method, resource, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		rr := serveAuth(s, sessionTestRequest(method, "/v1/knowledge/"+resource, body, cookie, csrf))
		if rr.Code != want || rr.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s: %d %s", method, resource, rr.Code, rr.Body)
		}
		return rr
	}
	for _, endpoint := range []string{"sources", "source?path=sources/a.md", "rules", "pdf"} {
		rr := serveAuth(s, sessionTestRequest("GET", "/v1/knowledge/"+endpoint, "", nil, ""))
		if rr.Code == 200 {
			t.Fatalf("%s anonymous", endpoint)
		}
	}
	do("GET", "sources", "", 200)
	do("GET", "source?offset=-1", "", 400)
	if rr := do("GET", "source?path=sources/a.md&offset=3", "", 200); !strings.Contains(rr.Body.String(), `"next":45`) {
		t.Fatal(rr.Body)
	}
	if rr := do("GET", "pdf?path=sources/demo.pdf", "", 200); rr.Header().Get("Content-Type") != "application/pdf" {
		t.Fatal(rr.Header())
	}
	do("POST", "clip", `{"url":"https://example.org/"}`, 200)
	do("POST", "sources", `{"title":"Draft","text":"Notes"}`, 200)
	do("POST", "sources", `{"title":"Draft","text":"password: never-copy-me"}`, 400)
	do("GET", "rules", "", 200)
	rules, err := v.WikiRules()
	if err != nil {
		t.Fatal(err)
	}
	edit := `{"text":"Use headings","revision":"` + rules.Revision + `"}`
	do(http.MethodPut, "rules", edit, 200)
	do(http.MethodPut, "rules", edit, 409)
}
