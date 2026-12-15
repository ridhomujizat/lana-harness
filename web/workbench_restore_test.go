package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// restoreAnswer is the GET and PUT answer of the restore mode.
type restoreAnswer struct {
	Agents string `json:"agents"`
}

// decodeRestore decodes a 200 restore answer.
func decodeRestore(t *testing.T, rr *httptest.ResponseRecorder) restoreAnswer {
	t.Helper()
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", rr.Code, rr.Body.String())
	}
	var body restoreAnswer
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %q: %v", rr.Body.String(), err)
	}
	return body
}

// Spec 89 REQ-WLR-010: GET with no restore.json answers the default "open".
func TestWorkbenchRestoreGetDefault(t *testing.T) {
	s, cookie, _ := newWorkbenchServer(t)

	rr := workbenchRequest(s, http.MethodGet, "/v1/workbench/restore", "", cookie, "")
	body := decodeRestore(t, rr)
	if body.Agents != "open" {
		t.Fatalf("agents = %q, want open", body.Agents)
	}
}

// Spec 89 REQ-WLR-010: PUT saves the mode, GET reads it back, and the file has
// the documented content and trailing newline.
func TestWorkbenchRestorePutStartup(t *testing.T) {
	s, cookie, csrf := newWorkbenchServer(t)

	rr := workbenchRequest(s, http.MethodPut, "/v1/workbench/restore", `{"agents":"startup"}`, cookie, csrf)
	body := decodeRestore(t, rr)
	if body.Agents != "startup" {
		t.Fatalf("PUT answer agents = %q, want startup", body.Agents)
	}

	rr = workbenchRequest(s, http.MethodGet, "/v1/workbench/restore", "", cookie, "")
	body = decodeRestore(t, rr)
	if body.Agents != "startup" {
		t.Fatalf("GET answer agents = %q, want startup", body.Agents)
	}

	data, err := os.ReadFile(filepath.Join(s.cfg.Home, "workbench", "restore.json"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "{\"agents\":\"startup\"}\n"; string(data) != want {
		t.Fatalf("restore.json = %q, want %q", data, want)
	}
}

// Spec 89 REQ-WLR-010: an unknown mode is a 400 "bad_request".
func TestWorkbenchRestorePutBadMode(t *testing.T) {
	s, cookie, csrf := newWorkbenchServer(t)

	rr := workbenchRequest(s, http.MethodPut, "/v1/workbench/restore", `{"agents":"bogus"}`, cookie, csrf)
	assertAuthError(t, rr, http.StatusBadRequest, "bad_request")
}

// Spec 89 REQ-WLR-010: PUT off answers 200 and GET answers "off".
func TestWorkbenchRestorePutOff(t *testing.T) {
	s, cookie, csrf := newWorkbenchServer(t)

	rr := workbenchRequest(s, http.MethodPut, "/v1/workbench/restore", `{"agents":"off"}`, cookie, csrf)
	body := decodeRestore(t, rr)
	if body.Agents != "off" {
		t.Fatalf("PUT answer agents = %q, want off", body.Agents)
	}

	rr = workbenchRequest(s, http.MethodGet, "/v1/workbench/restore", "", cookie, "")
	body = decodeRestore(t, rr)
	if body.Agents != "off" {
		t.Fatalf("GET answer agents = %q, want off", body.Agents)
	}
}
