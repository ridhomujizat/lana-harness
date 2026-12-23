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

func (b *fakeLibrary) FindText(_ context.Context, text string, limit int, sources bool) ([]core.KnowledgeHit, error) {
	if text == "nothing" {
		return nil, nil
	}
	hits := []core.KnowledgeHit{{Path: "wiki/A.md", Title: "A", Kind: "page", Snippet: text}}
	if sources {
		hits = append(hits, core.KnowledgeHit{Path: "sources/a.md", Kind: "source"})
	}
	return hits, nil
}

// TestKnowledgeSearchRoute covers API-KRD-001: the shape, the limits, and that
// a phone or linked laptop never gets text from the original sources.
func TestKnowledgeSearchRoute(t *testing.T) {
	b := &fakeLibrary{&testPublisher{newFakeKnowledgeBackend(), nil}}
	s, cookie, csrf := newLoggedInSessionServer(t, b)
	get := func(query string) *httptest.ResponseRecorder {
		return serveAuth(s, sessionTestRequest("GET", "/v1/knowledge/search?"+query, "", cookie, csrf))
	}
	rr := get("q=alur&limit=5")
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"snippet":"alur"`) || !strings.Contains(rr.Body.String(), "sources/a.md") {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
	if rr := get("q=nothing"); strings.TrimSpace(rr.Body.String()) != `{"hits":[]}` {
		t.Fatalf("%s", rr.Body)
	}
	for _, bad := range []string{"q=a&limit=0", "q=a&limit=51", "q=a&limit=x", "q=" + strings.Repeat("a", 201)} {
		if rr := get(bad); rr.Code != 400 {
			t.Fatalf("%s: %d", bad, rr.Code)
		}
	}
	if rr := serveAuth(s, sessionTestRequest("GET", "/v1/knowledge/search?q=a", "", nil, "")); rr.Code == 200 {
		t.Fatal("anonymous search")
	}
	for name, ctx := range map[string]context.Context{
		"phone":  context.WithValue(t.Context(), remoteContextKey, remoteRequest{}),
		"laptop": context.WithValue(t.Context(), peerContextKey, peerIdentity{ID: "d_1"}),
	} {
		rr := httptest.NewRecorder()
		s.searchKnowledge(rr, httptest.NewRequest("GET", "/v1/knowledge/search?q=a", nil).WithContext(ctx))
		if rr.Code != 200 || strings.Contains(rr.Body.String(), "sources/") {
			t.Fatalf("%s: %d %s", name, rr.Code, rr.Body)
		}
	}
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
