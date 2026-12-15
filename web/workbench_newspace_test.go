package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// decodeNewspace decodes a 200 New space settings answer.
func decodeNewspace(t *testing.T, rr *httptest.ResponseRecorder) workbenchNewspaceDocument {
	t.Helper()
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", rr.Code, rr.Body.String())
	}
	var doc workbenchNewspaceDocument
	if err := json.Unmarshal(rr.Body.Bytes(), &doc); err != nil {
		t.Fatalf("body %q: %v", rr.Body.String(), err)
	}
	return doc
}

// newspaceFile is the settings file of s.
func newspaceFile(s *Server) string {
	return filepath.Join(s.cfg.Home, "workbench", "newspace.json")
}

// Spec 91 REQ-WNS-030: a fresh home answers the defaults with last_accounts as
// an object, and GET does not write the file.
func TestWorkbenchNewspaceGetDefaults(t *testing.T) {
	s, cookie, _ := newWorkbenchServer(t)
	rr := workbenchRequest(s, http.MethodGet, "/v1/workbench/newspace", "", cookie, "")
	doc := decodeNewspace(t, rr)
	if doc.Start != "agent" || doc.Agent != "last" || doc.Account != "auto" || doc.LastProgram != "" {
		t.Fatalf("defaults = %+v", doc)
	}
	if doc.LastAccounts == nil || len(doc.LastAccounts) != 0 {
		t.Fatalf("last_accounts = %#v, want empty object", doc.LastAccounts)
	}
	if !strings.Contains(rr.Body.String(), `"last_accounts":{}`) {
		t.Fatalf("body = %q, want last_accounts object", rr.Body.String())
	}
	if _, err := os.Stat(newspaceFile(s)); !os.IsNotExist(err) {
		t.Fatalf("newspace.json exists after GET: %v", err)
	}
}

// Spec 91 REQ-WNS-030: a partial PUT merges with the other fields, and unknown
// JSON fields are ignored.
func TestWorkbenchNewspacePutPartialMerge(t *testing.T) {
	s, cookie, csrf := newWorkbenchServer(t)

	rr := workbenchRequest(s, http.MethodPut, "/v1/workbench/newspace", `{"start":"agent_shell"}`, cookie, csrf)
	doc := decodeNewspace(t, rr)
	if doc.Start != "agent_shell" || doc.Agent != "last" || doc.Account != "auto" || doc.LastProgram != "" {
		t.Fatalf("after start = %+v", doc)
	}

	rr = workbenchRequest(s, http.MethodPut, "/v1/workbench/newspace", `{"account":"last"}`, cookie, csrf)
	doc = decodeNewspace(t, rr)
	if doc.Start != "agent_shell" || doc.Account != "last" || doc.Agent != "last" {
		t.Fatalf("after account = %+v", doc)
	}

	rr = workbenchRequest(s, http.MethodPut, "/v1/workbench/newspace", `{"agent":"claude","last_program":"claude","future":true}`, cookie, csrf)
	doc = decodeNewspace(t, rr)
	if doc.Start != "agent_shell" || doc.Agent != "claude" || doc.Account != "last" || doc.LastProgram != "claude" {
		t.Fatalf("after agent = %+v", doc)
	}

	rr = workbenchRequest(s, http.MethodGet, "/v1/workbench/newspace", "", cookie, "")
	doc = decodeNewspace(t, rr)
	if doc.Start != "agent_shell" || doc.Agent != "claude" || doc.Account != "last" || doc.LastProgram != "claude" {
		t.Fatalf("GET after PUT = %+v", doc)
	}
	data, err := os.ReadFile(newspaceFile(s))
	if err != nil {
		t.Fatal(err)
	}
	if len(data) == 0 || data[len(data)-1] != '\n' {
		t.Fatalf("newspace.json = %q, want trailing newline", data)
	}
	var stored workbenchNewspaceDocument
	if err := json.Unmarshal(data, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Start != "agent_shell" || stored.Agent != "claude" || stored.Account != "last" || stored.LastProgram != "claude" {
		t.Fatalf("stored = %+v", stored)
	}
}

// Spec 91 REQ-WNS-030: last_accounts merges key by key and an empty name
// deletes that key.
func TestWorkbenchNewspaceLastAccountsMerge(t *testing.T) {
	s, cookie, csrf := newWorkbenchServer(t)

	rr := workbenchRequest(s, http.MethodPut, "/v1/workbench/newspace", `{"last_accounts":{"claude":"work","agy":"main"}}`, cookie, csrf)
	doc := decodeNewspace(t, rr)
	if doc.LastAccounts["claude"] != "work" || doc.LastAccounts["agy"] != "main" {
		t.Fatalf("last_accounts = %+v", doc.LastAccounts)
	}

	rr = workbenchRequest(s, http.MethodPut, "/v1/workbench/newspace", `{"last_accounts":{"claude":"","codex":"billing"}}`, cookie, csrf)
	doc = decodeNewspace(t, rr)
	if _, ok := doc.LastAccounts["claude"]; ok {
		t.Fatalf("claude was not deleted: %+v", doc.LastAccounts)
	}
	if doc.LastAccounts["agy"] != "main" || doc.LastAccounts["codex"] != "billing" {
		t.Fatalf("merge result = %+v", doc.LastAccounts)
	}

	rr = workbenchRequest(s, http.MethodPut, "/v1/workbench/newspace", `{"last_accounts":{"agy":""}}`, cookie, csrf)
	doc = decodeNewspace(t, rr)
	if len(doc.LastAccounts) != 1 || doc.LastAccounts["codex"] != "billing" {
		t.Fatalf("after delete = %+v", doc.LastAccounts)
	}

	rr = workbenchRequest(s, http.MethodGet, "/v1/workbench/newspace", "", cookie, "")
	doc = decodeNewspace(t, rr)
	if len(doc.LastAccounts) != 1 || doc.LastAccounts["codex"] != "billing" {
		t.Fatalf("GET after merge = %+v", doc.LastAccounts)
	}
}

// Spec 91 REQ-WNS-030: each invalid enum or account value is a 400 bad_request
// and writes or changes nothing.
func TestWorkbenchNewspacePutValidation(t *testing.T) {
	s, cookie, csrf := newWorkbenchServer(t)
	file := newspaceFile(s)
	invalid := []string{
		`{"start":"bogus"}`,
		`{"agent":"bogus"}`,
		`{"account":"bogus"}`,
		`{"last_program":"bogus"}`,
		`{"last_accounts":{"gpt":"x"}}`,
		`{"last_accounts":{"claude":"` + strings.Repeat("a", 129) + `"}}`,
	}

	for _, body := range invalid {
		rr := workbenchRequest(s, http.MethodPut, "/v1/workbench/newspace", body, cookie, csrf)
		assertAuthError(t, rr, http.StatusBadRequest, "bad_request")
		if _, err := os.Stat(file); !os.IsNotExist(err) {
			t.Fatalf("%s wrote newspace.json: %v", body, err)
		}
	}

	rr := workbenchRequest(s, http.MethodPut, "/v1/workbench/newspace", `{"start":"shell"}`, cookie, csrf)
	doc := decodeNewspace(t, rr)
	if doc.Start != "shell" {
		t.Fatalf("start = %q, want shell", doc.Start)
	}
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range invalid {
		rr = workbenchRequest(s, http.MethodPut, "/v1/workbench/newspace", body, cookie, csrf)
		assertAuthError(t, rr, http.StatusBadRequest, "bad_request")
		after, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if string(after) != string(before) {
			t.Fatalf("%s changed the file: %q -> %q", body, before, after)
		}
	}

	limitBody := `{"last_accounts":{"claude":"` + strings.Repeat("b", 128) + `"}}`
	rr = workbenchRequest(s, http.MethodPut, "/v1/workbench/newspace", limitBody, cookie, csrf)
	doc = decodeNewspace(t, rr)
	if len(doc.LastAccounts["claude"]) != 128 {
		t.Fatalf("128-byte value len = %d", len(doc.LastAccounts["claude"]))
	}
}

// Spec 91 REQ-WNS-030: invalid values in newspace.json fall back to their
// defaults field by field and invalid last_accounts entries are dropped.
func TestWorkbenchNewspaceReadFallback(t *testing.T) {
	s, cookie, _ := newWorkbenchServer(t)
	content := `{"start":"bogus","agent":"claude","account":"weird","last_program":"codex",` +
		`"last_accounts":{"claude":"work","bad":"x","agy":"` + strings.Repeat("a", 129) + `","codex":5},` +
		`"unknown_field":true}` + "\n"
	writeFoldersFile(t, newspaceFile(s), content)

	rr := workbenchRequest(s, http.MethodGet, "/v1/workbench/newspace", "", cookie, "")
	doc := decodeNewspace(t, rr)
	if doc.Start != "agent" || doc.Agent != "claude" || doc.Account != "auto" || doc.LastProgram != "codex" {
		t.Fatalf("fallback = %+v", doc)
	}
	if len(doc.LastAccounts) != 1 || doc.LastAccounts["claude"] != "work" {
		t.Fatalf("last_accounts = %+v", doc.LastAccounts)
	}
}

// Spec 91 REQ-WNS-030: a corrupt newspace.json reads as all defaults.
func TestWorkbenchNewspaceCorrupt(t *testing.T) {
	s, cookie, _ := newWorkbenchServer(t)
	writeFoldersFile(t, newspaceFile(s), "{oops\n")
	rr := workbenchRequest(s, http.MethodGet, "/v1/workbench/newspace", "", cookie, "")
	doc := decodeNewspace(t, rr)
	if doc.Start != "agent" || doc.Agent != "last" || doc.Account != "auto" || doc.LastProgram != "" {
		t.Fatalf("defaults = %+v", doc)
	}
	if doc.LastAccounts == nil || len(doc.LastAccounts) != 0 {
		t.Fatalf("last_accounts = %#v, want empty object", doc.LastAccounts)
	}
}
