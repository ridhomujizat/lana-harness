package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// dropsRetentionAnswer is the GET and PUT answer of the drops retention
// setting.
type dropsRetentionAnswer struct {
	KeepDays int `json:"keep_days"`
}

// decodeDropsRetention decodes a 200 drops retention answer.
func decodeDropsRetention(t *testing.T, rr *httptest.ResponseRecorder) dropsRetentionAnswer {
	t.Helper()
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", rr.Code, rr.Body.String())
	}
	var body dropsRetentionAnswer
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %q: %v", rr.Body.String(), err)
	}
	return body
}

// makeDropDir creates one drop directory named by at and suffix, holding a
// file when content is not empty.
func makeDropDir(t *testing.T, dropsDir, suffix string, at time.Time, content string) string {
	t.Helper()
	dir := filepath.Join(dropsDir, at.Format(workbenchDropStampLayout)+"-"+suffix)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if content != "" {
		if err := os.WriteFile(filepath.Join(dir, "file.bin"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// mustExist fails when path is gone.
func mustExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("%s should exist: %v", path, err)
	}
}

// mustBeGone fails when path still exists.
func mustBeGone(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("%s should be gone: %v", path, err)
	}
}

// REQ-WC-057a: the sweep removes matching drop dirs older than keep_days and
// keeps newer ones.
func TestWorkbenchDropsSweepRemovesOldMatching(t *testing.T) {
	s, _, _ := newWorkbenchServer(t)
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.Local)
	s.now = func() time.Time { return now }
	dropsDir := filepath.Join(s.auditHome(), "workbench", "drops")

	old := makeDropDir(t, dropsDir, "aaaaaa", now.Add(-31*24*time.Hour), "old")
	fresh := makeDropDir(t, dropsDir, "bbbbbb", now.Add(-29*24*time.Hour), "fresh")

	if err := s.sweepWorkbenchDrops(); err != nil {
		t.Fatal(err)
	}
	mustBeGone(t, old)
	if _, err := os.Stat(filepath.Join(fresh, "file.bin")); err != nil {
		t.Fatalf("newer drop dir was removed: %v", err)
	}
}

// REQ-WC-057a: the sweep leaves non-matching names, plain files, unparseable
// timestamps, and symlinks (with their targets) untouched.
func TestWorkbenchDropsSweepSkipsOtherEntries(t *testing.T) {
	s, _, _ := newWorkbenchServer(t)
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.Local)
	s.now = func() time.Time { return now }
	dropsDir := filepath.Join(s.auditHome(), "workbench", "drops")
	oldStamp := now.Add(-40 * 24 * time.Hour).Format(workbenchDropStampLayout)

	if err := os.MkdirAll(dropsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	nonMatching := filepath.Join(dropsDir, "manual")
	if err := os.MkdirAll(nonMatching, 0o700); err != nil {
		t.Fatal(err)
	}
	badStamp := filepath.Join(dropsDir, "20261399-999999-cccccc")
	if err := os.MkdirAll(badStamp, 0o700); err != nil {
		t.Fatal(err)
	}
	plainFile := filepath.Join(dropsDir, oldStamp+"-dddddd")
	if err := os.WriteFile(plainFile, []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(s.auditHome(), "workbench", "keep-target")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	targetFile := filepath.Join(target, "keep.txt")
	if err := os.WriteFile(targetFile, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dropsDir, oldStamp+"-eeeeee")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	if err := s.sweepWorkbenchDrops(); err != nil {
		t.Fatal(err)
	}
	mustExist(t, nonMatching)
	mustExist(t, badStamp)
	mustExist(t, plainFile)
	info, err := os.Lstat(link)
	if err != nil {
		t.Fatalf("symlink was removed: %v", err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink became %v", info.Mode())
	}
	mustExist(t, targetFile)
}

// REQ-WC-057a: keep_days 0 keeps every drop.
func TestWorkbenchDropsSweepKeepForever(t *testing.T) {
	s, _, _ := newWorkbenchServer(t)
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.Local)
	s.now = func() time.Time { return now }
	if err := s.saveDropsKeepDays(0); err != nil {
		t.Fatal(err)
	}
	dropsDir := filepath.Join(s.auditHome(), "workbench", "drops")
	old := makeDropDir(t, dropsDir, "aaaaaa", now.Add(-365*24*time.Hour), "old")

	if err := s.sweepWorkbenchDrops(); err != nil {
		t.Fatal(err)
	}
	mustExist(t, old)
}

// REQ-WC-057a: a missing drops directory is not an error.
func TestWorkbenchDropsSweepMissingDir(t *testing.T) {
	s, _, _ := newWorkbenchServer(t)

	if err := s.sweepWorkbenchDrops(); err != nil {
		t.Fatalf("missing drops dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.auditHome(), "workbench", "drops")); !os.IsNotExist(err) {
		t.Fatalf("drops dir was created: %v", err)
	}
}

// REQ-WC-057a: GET with no drops.json answers the default 30.
func TestWorkbenchDropsRetentionGetDefault(t *testing.T) {
	s, cookie, _ := newWorkbenchServer(t)

	rr := workbenchRequest(s, http.MethodGet, "/v1/workbench/drops/retention", "", cookie, "")
	body := decodeDropsRetention(t, rr)
	if body.KeepDays != 30 {
		t.Fatalf("keep_days = %d, want 30", body.KeepDays)
	}
}

// REQ-WC-057a: PUT saves keep_days, GET reads it back, and the file matches.
func TestWorkbenchDropsRetentionPut(t *testing.T) {
	s, cookie, csrf := newWorkbenchServer(t)

	rr := workbenchRequest(s, http.MethodPut, "/v1/workbench/drops/retention", `{"keep_days":7}`, cookie, csrf)
	body := decodeDropsRetention(t, rr)
	if body.KeepDays != 7 {
		t.Fatalf("PUT answer keep_days = %d, want 7", body.KeepDays)
	}

	rr = workbenchRequest(s, http.MethodGet, "/v1/workbench/drops/retention", "", cookie, "")
	body = decodeDropsRetention(t, rr)
	if body.KeepDays != 7 {
		t.Fatalf("GET answer keep_days = %d, want 7", body.KeepDays)
	}

	data, err := os.ReadFile(filepath.Join(s.cfg.Home, "workbench", "drops.json"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "{\"keep_days\":7}\n"; string(data) != want {
		t.Fatalf("drops.json = %q, want %q", data, want)
	}
}

// REQ-WC-057a: a value other than 7, 30, 90 or 0 is a 400 "bad_request".
func TestWorkbenchDropsRetentionPutBadValue(t *testing.T) {
	s, cookie, csrf := newWorkbenchServer(t)

	rr := workbenchRequest(s, http.MethodPut, "/v1/workbench/drops/retention", `{"keep_days":15}`, cookie, csrf)
	assertAuthError(t, rr, http.StatusBadRequest, "bad_request")
}

// REQ-WC-057a: bad JSON in drops.json answers the default 30.
func TestWorkbenchDropsRetentionGetBadJSON(t *testing.T) {
	s, cookie, _ := newWorkbenchServer(t)
	path := filepath.Join(s.cfg.Home, "workbench", "drops.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}

	rr := workbenchRequest(s, http.MethodGet, "/v1/workbench/drops/retention", "", cookie, "")
	body := decodeDropsRetention(t, rr)
	if body.KeepDays != 30 {
		t.Fatalf("keep_days = %d, want 30", body.KeepDays)
	}
}
