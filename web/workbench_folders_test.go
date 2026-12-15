package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// newFoldersServer returns a logged-in server whose home folder is a resolved
// temp tree, so path comparisons match on macOS /var and /private/var.
func newFoldersServer(t *testing.T) (*Server, *http.Cookie, string, string) {
	t.Helper()
	s, cookie, csrf := newWorkbenchServer(t)
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.previewHome = home
	return s, cookie, csrf, home
}

// writeFoldersFile writes a test file, creating its parent folders.
func writeFoldersFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// mkdirFolders creates a test folder and its parents.
func mkdirFolders(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

// foldersURL is the GET folder listing target for path.
func foldersURL(path string) string {
	return "/v1/workbench/folders?path=" + url.QueryEscape(path)
}

// decodeFolders decodes a 200 folder listing.
func decodeFolders(t *testing.T, rr *httptest.ResponseRecorder) workbenchFoldersResponse {
	t.Helper()
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", rr.Code, rr.Body.String())
	}
	var body workbenchFoldersResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %q: %v", rr.Body.String(), err)
	}
	return body
}

// decodeRecent decodes a 200 recent-folders answer.
func decodeRecent(t *testing.T, rr *httptest.ResponseRecorder) workbenchRecentFoldersResponse {
	t.Helper()
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", rr.Code, rr.Body.String())
	}
	var body workbenchRecentFoldersResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %q: %v", rr.Body.String(), err)
	}
	return body
}

// recentFolderBody is the POST body for one path.
func recentFolderBody(t *testing.T, path string) string {
	t.Helper()
	data, err := json.Marshal(map[string]string{"path": path})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// folderEntryNames returns the entry names of a listing.
func folderEntryNames(body workbenchFoldersResponse) []string {
	names := make([]string, 0, len(body.Entries))
	for _, entry := range body.Entries {
		names = append(names, entry.Name)
	}
	return names
}

// folderEntry finds one entry by name.
func folderEntry(body workbenchFoldersResponse, name string) (workbenchFolderEntry, bool) {
	for _, entry := range body.Entries {
		if entry.Name == name {
			return entry, true
		}
	}
	return workbenchFolderEntry{}, false
}

// Spec 91 REQ-WNS-010, REQ-WNS-011: listing a git repo answers its branch and
// its folders, skipping hidden folders and files.
func TestWorkbenchFoldersListGitRepo(t *testing.T) {
	s, cookie, _, home := newFoldersServer(t)
	writeFoldersFile(t, filepath.Join(home, "project", ".git", "HEAD"), "ref: refs/heads/main\n")
	mkdirFolders(t, filepath.Join(home, "Alpha"))
	mkdirFolders(t, filepath.Join(home, "beta"))
	mkdirFolders(t, filepath.Join(home, ".hidden"))
	writeFoldersFile(t, filepath.Join(home, "notes.txt"), "hello\n")
	if err := os.Symlink(filepath.Join(home, "Alpha"), filepath.Join(home, "link")); err != nil {
		t.Fatal(err)
	}

	rr := workbenchRequest(s, http.MethodGet, "/v1/workbench/folders", "", cookie, "")
	body := decodeFolders(t, rr)
	if body.Path != home || body.Display != "~" || body.Parent != "" || body.Branch != "" || body.Truncated {
		t.Fatalf("listing = %+v", body)
	}
	wantNames := []string{"Alpha", "beta", "link", "project"}
	gotNames := folderEntryNames(body)
	if strings.Join(gotNames, ",") != strings.Join(wantNames, ",") {
		t.Fatalf("names = %v, want %v", gotNames, wantNames)
	}
	project, ok := folderEntry(body, "project")
	if !ok || !project.Git || project.Branch != "main" || project.Path != filepath.Join(home, "project") {
		t.Fatalf("project entry = %+v", project)
	}
	alpha, ok := folderEntry(body, "Alpha")
	if !ok || alpha.Git || alpha.Branch != "" || alpha.Path != filepath.Join(home, "Alpha") {
		t.Fatalf("Alpha entry = %+v", alpha)
	}
	link, ok := folderEntry(body, "link")
	if !ok || link.Git || link.Path != filepath.Join(home, "link") {
		t.Fatalf("link entry = %+v", link)
	}

	rr = workbenchRequest(s, http.MethodGet, foldersURL("~/project"), "", cookie, "")
	body = decodeFolders(t, rr)
	wantProject := filepath.Join(home, "project")
	if body.Path != wantProject || body.Display != "~/project" || body.Parent != home || body.Branch != "main" {
		t.Fatalf("project listing = %+v", body)
	}

	rr = workbenchRequest(s, http.MethodGet, foldersURL("~"), "", cookie, "")
	body = decodeFolders(t, rr)
	if body.Path != home || body.Display != "~" {
		t.Fatalf("tilde listing = %+v", body)
	}
}

// Spec 91 REQ-WNS-010: entries sort by lower-cased name; hidden folders and
// files are skipped; a symlink to a folder counts and one to a file does not.
func TestWorkbenchFoldersListSortAndFilter(t *testing.T) {
	s, cookie, _, home := newFoldersServer(t)
	for _, name := range []string{"Beta", "apple", "Cherry", "delta", ".secret"} {
		mkdirFolders(t, filepath.Join(home, name))
	}
	writeFoldersFile(t, filepath.Join(home, "readme.md"), "text\n")
	if err := os.Symlink(filepath.Join(home, "apple"), filepath.Join(home, "dirlink")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, "readme.md"), filepath.Join(home, "filelink")); err != nil {
		t.Fatal(err)
	}

	rr := workbenchRequest(s, http.MethodGet, "/v1/workbench/folders", "", cookie, "")
	body := decodeFolders(t, rr)
	wantNames := []string{"apple", "Beta", "Cherry", "delta", "dirlink"}
	gotNames := folderEntryNames(body)
	if strings.Join(gotNames, ",") != strings.Join(wantNames, ",") {
		t.Fatalf("names = %v, want %v", gotNames, wantNames)
	}
}

// Spec 91 REQ-WNS-011: a worktree-style .git file names its gitdir, relative
// or absolute.
func TestWorkbenchFoldersListWorktreeGitFile(t *testing.T) {
	s, cookie, _, home := newFoldersServer(t)
	writeFoldersFile(t, filepath.Join(home, "gitdirs", "rel", "HEAD"), "ref: refs/heads/feature-x\n")
	writeFoldersFile(t, filepath.Join(home, "wt-rel", ".git"), "gitdir: ../gitdirs/rel\n")

	absRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	absGitDir := filepath.Join(absRoot, "abs-gitdir")
	writeFoldersFile(t, filepath.Join(absGitDir, "HEAD"), "ref: refs/heads/abs-branch\n")
	writeFoldersFile(t, filepath.Join(home, "wt-abs", ".git"), "gitdir: "+absGitDir+"\n")

	rr := workbenchRequest(s, http.MethodGet, "/v1/workbench/folders", "", cookie, "")
	body := decodeFolders(t, rr)
	rel, ok := folderEntry(body, "wt-rel")
	if !ok || !rel.Git || rel.Branch != "feature-x" {
		t.Fatalf("wt-rel entry = %+v", rel)
	}
	abs, ok := folderEntry(body, "wt-abs")
	if !ok || !abs.Git || abs.Branch != "abs-branch" {
		t.Fatalf("wt-abs entry = %+v", abs)
	}
}

// Spec 91 REQ-WNS-011: a detached HEAD answers the first 7 characters of its
// hash; an unreadable or odd HEAD still counts as a git folder with no branch.
func TestWorkbenchFoldersListDetachedHead(t *testing.T) {
	s, cookie, _, home := newFoldersServer(t)
	hash := "0123456789abcdef0123456789abcdef01234567"
	writeFoldersFile(t, filepath.Join(home, "detached", ".git", "HEAD"), hash+"\n")
	writeFoldersFile(t, filepath.Join(home, "odd", ".git", "HEAD"), "not-a-ref\n")
	mkdirFolders(t, filepath.Join(home, "empty", ".git"))

	rr := workbenchRequest(s, http.MethodGet, "/v1/workbench/folders", "", cookie, "")
	body := decodeFolders(t, rr)
	detached, ok := folderEntry(body, "detached")
	if !ok || !detached.Git || detached.Branch != hash[:7] {
		t.Fatalf("detached entry = %+v", detached)
	}
	odd, ok := folderEntry(body, "odd")
	if !ok || !odd.Git || odd.Branch != "" {
		t.Fatalf("odd entry = %+v", odd)
	}
	empty, ok := folderEntry(body, "empty")
	if !ok || !empty.Git || empty.Branch != "" {
		t.Fatalf("empty entry = %+v", empty)
	}
}

// Spec 91 REQ-WNS-010: path validation answers 403 outside home (including a
// symlink escaping home), 404 for a missing path or a file, 400 for a relative
// path.
func TestWorkbenchFoldersPathErrors(t *testing.T) {
	s, cookie, _, home := newFoldersServer(t)
	mkdirFolders(t, filepath.Join(home, "sub"))
	writeFoldersFile(t, filepath.Join(home, "file.txt"), "text\n")
	outside, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(home, "escape")); err != nil {
		t.Fatal(err)
	}

	rr := workbenchRequest(s, http.MethodGet, foldersURL(outside), "", cookie, "")
	assertAuthError(t, rr, http.StatusForbidden, "forbidden")

	rr = workbenchRequest(s, http.MethodGet, foldersURL("~/escape"), "", cookie, "")
	assertAuthError(t, rr, http.StatusForbidden, "forbidden")

	rr = workbenchRequest(s, http.MethodGet, foldersURL("~/missing"), "", cookie, "")
	assertAuthError(t, rr, http.StatusNotFound, "not_found")

	rr = workbenchRequest(s, http.MethodGet, foldersURL("~/file.txt"), "", cookie, "")
	assertAuthError(t, rr, http.StatusNotFound, "not_found")

	rr = workbenchRequest(s, http.MethodGet, foldersURL("projects/x"), "", cookie, "")
	assertAuthError(t, rr, http.StatusBadRequest, "bad_request")
}

// Spec 91 REQ-WNS-020: POST moves a folder to the front, dedupes it and answers
// the recent list with its display, git branch and used_at.
func TestWorkbenchFoldersRecentOrderAndDedupe(t *testing.T) {
	s, cookie, csrf, home := newFoldersServer(t)
	for _, name := range []string{"a", "b", "repo"} {
		mkdirFolders(t, filepath.Join(home, name))
	}
	writeFoldersFile(t, filepath.Join(home, "repo", ".git", "HEAD"), "ref: refs/heads/dev\n")
	a, b := filepath.Join(home, "a"), filepath.Join(home, "b")
	repo := filepath.Join(home, "repo")

	for _, path := range []string{a, b, repo} {
		rr := workbenchRequest(s, http.MethodPost, "/v1/workbench/folders/recent", recentFolderBody(t, path), cookie, csrf)
		body := decodeRecent(t, rr)
		if len(body.Folders) == 0 || body.Folders[0].Path != path {
			t.Fatalf("post %s = %+v", path, body.Folders)
		}
	}
	rr := workbenchRequest(s, http.MethodGet, "/v1/workbench/folders/recent", "", cookie, "")
	body := decodeRecent(t, rr)
	if len(body.Folders) != 3 || body.Folders[0].Path != repo || body.Folders[1].Path != b || body.Folders[2].Path != a {
		t.Fatalf("recent order = %+v", body.Folders)
	}
	if body.Folders[0].Display != "~/repo" || !body.Folders[0].Git || body.Folders[0].Branch != "dev" {
		t.Fatalf("repo row = %+v", body.Folders[0])
	}
	if body.Folders[1].Display != "~/b" {
		t.Fatalf("b row = %+v", body.Folders[1])
	}
	if _, err := time.Parse(time.RFC3339, body.Folders[0].UsedAt); err != nil {
		t.Fatalf("used_at = %q: %v", body.Folders[0].UsedAt, err)
	}

	rr = workbenchRequest(s, http.MethodPost, "/v1/workbench/folders/recent", recentFolderBody(t, a), cookie, csrf)
	body = decodeRecent(t, rr)
	if len(body.Folders) != 3 || body.Folders[0].Path != a || body.Folders[1].Path != repo || body.Folders[2].Path != b {
		t.Fatalf("after dedupe = %+v", body.Folders)
	}
	data, err := os.ReadFile(filepath.Join(s.cfg.Home, "workbench", "recent-folders.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(data) == 0 || data[len(data)-1] != '\n' {
		t.Fatalf("recent-folders.json = %q, want trailing newline", data)
	}
	var stored recentFoldersDocument
	if err := json.Unmarshal(data, &stored); err != nil {
		t.Fatal(err)
	}
	if len(stored.Folders) != 3 || stored.Folders[0].Path != a || stored.Folders[1].Path != repo || stored.Folders[2].Path != b {
		t.Fatalf("stored = %+v", stored.Folders)
	}
}

// Spec 91 REQ-WNS-020: at most 30 recent folders are kept; the oldest drops.
func TestWorkbenchFoldersRecentCap(t *testing.T) {
	s, cookie, csrf, home := newFoldersServer(t)
	paths := make([]string, 0, 31)
	for i := 0; i < 31; i++ {
		dir := filepath.Join(home, "f"+twoDigits(i))
		mkdirFolders(t, dir)
		paths = append(paths, dir)
	}
	var last workbenchRecentFoldersResponse
	for _, path := range paths {
		rr := workbenchRequest(s, http.MethodPost, "/v1/workbench/folders/recent", recentFolderBody(t, path), cookie, csrf)
		last = decodeRecent(t, rr)
	}
	if len(last.Folders) != 30 {
		t.Fatalf("len = %d, want 30", len(last.Folders))
	}
	if last.Folders[0].Path != paths[30] || last.Folders[29].Path != paths[1] {
		t.Fatalf("cap order = first %q last %q", last.Folders[0].Path, last.Folders[29].Path)
	}
	for _, folder := range last.Folders {
		if folder.Path == paths[0] {
			t.Fatalf("oldest folder %q was kept", paths[0])
		}
	}
	rr := workbenchRequest(s, http.MethodGet, "/v1/workbench/folders/recent", "", cookie, "")
	body := decodeRecent(t, rr)
	if len(body.Folders) != 30 || body.Folders[0].Path != paths[30] || body.Folders[29].Path != paths[1] {
		t.Fatalf("GET cap order = %+v", body.Folders)
	}
}

// twoDigits formats i (0..99) as two digits.
func twoDigits(i int) string {
	return string([]byte{'0' + byte(i/10), '0' + byte(i%10)})
}

// Spec 91 REQ-WNS-020: GET leaves out a folder deleted after it was recorded
// and never rewrites the file.
func TestWorkbenchFoldersRecentSkipsDeleted(t *testing.T) {
	s, cookie, csrf, home := newFoldersServer(t)
	a, b := filepath.Join(home, "a"), filepath.Join(home, "b")
	mkdirFolders(t, a)
	mkdirFolders(t, b)
	for _, path := range []string{a, b} {
		rr := workbenchRequest(s, http.MethodPost, "/v1/workbench/folders/recent", recentFolderBody(t, path), cookie, csrf)
		decodeRecent(t, rr)
	}
	file := filepath.Join(s.cfg.Home, "workbench", "recent-folders.json")
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(a); err != nil {
		t.Fatal(err)
	}
	rr := workbenchRequest(s, http.MethodGet, "/v1/workbench/folders/recent", "", cookie, "")
	body := decodeRecent(t, rr)
	if len(body.Folders) != 1 || body.Folders[0].Path != b {
		t.Fatalf("recent = %+v", body.Folders)
	}
	after, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("GET rewrote the file: %q -> %q", before, after)
	}
}

// Spec 91 REQ-WNS-020: DELETE clears the list and writes the empty document.
func TestWorkbenchFoldersRecentClear(t *testing.T) {
	s, cookie, csrf, home := newFoldersServer(t)
	a := filepath.Join(home, "a")
	mkdirFolders(t, a)
	rr := workbenchRequest(s, http.MethodPost, "/v1/workbench/folders/recent", recentFolderBody(t, a), cookie, csrf)
	decodeRecent(t, rr)

	rr = workbenchRequest(s, http.MethodDelete, "/v1/workbench/folders/recent", "", cookie, csrf)
	body := decodeRecent(t, rr)
	if len(body.Folders) != 0 {
		t.Fatalf("DELETE answer = %+v", body.Folders)
	}
	if !strings.Contains(strings.TrimSpace(rr.Body.String()), `"folders":[]`) {
		t.Fatalf("DELETE body = %q", rr.Body.String())
	}
	data, err := os.ReadFile(filepath.Join(s.cfg.Home, "workbench", "recent-folders.json"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "{\"folders\":[]}\n"; string(data) != want {
		t.Fatalf("recent-folders.json = %q, want %q", data, want)
	}
	rr = workbenchRequest(s, http.MethodGet, "/v1/workbench/folders/recent", "", cookie, "")
	body = decodeRecent(t, rr)
	if len(body.Folders) != 0 {
		t.Fatalf("GET after clear = %+v", body.Folders)
	}
}

// Spec 91 REQ-WNS-020: POST validates the path like the listing.
func TestWorkbenchFoldersRecentPostValidation(t *testing.T) {
	s, cookie, csrf, home := newFoldersServer(t)
	writeFoldersFile(t, filepath.Join(home, "file.txt"), "text\n")
	outside, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		target string
		status int
		code   string
	}{
		{recentFolderBody(t, ""), http.StatusBadRequest, "bad_request"},
		{recentFolderBody(t, "projects/x"), http.StatusBadRequest, "bad_request"},
		{recentFolderBody(t, outside), http.StatusForbidden, "forbidden"},
		{recentFolderBody(t, "~/missing"), http.StatusNotFound, "not_found"},
		{recentFolderBody(t, "~/file.txt"), http.StatusNotFound, "not_found"},
	}
	for _, tc := range cases {
		rr := workbenchRequest(s, http.MethodPost, "/v1/workbench/folders/recent", tc.target, cookie, csrf)
		assertAuthError(t, rr, tc.status, tc.code)
	}
	if _, err := os.Stat(filepath.Join(s.cfg.Home, "workbench", "recent-folders.json")); !os.IsNotExist(err) {
		t.Fatalf("recent-folders.json exists after invalid posts: %v", err)
	}
}

// Spec 91 REQ-WNS-020: a corrupt recent-folders.json reads as empty.
func TestWorkbenchFoldersRecentCorrupt(t *testing.T) {
	s, cookie, csrf, home := newFoldersServer(t)
	file := filepath.Join(s.cfg.Home, "workbench", "recent-folders.json")
	writeFoldersFile(t, file, "{not json\n")
	rr := workbenchRequest(s, http.MethodGet, "/v1/workbench/folders/recent", "", cookie, "")
	body := decodeRecent(t, rr)
	if len(body.Folders) != 0 {
		t.Fatalf("corrupt recent = %+v", body.Folders)
	}

	a := filepath.Join(home, "a")
	mkdirFolders(t, a)
	rr = workbenchRequest(s, http.MethodPost, "/v1/workbench/folders/recent", recentFolderBody(t, a), cookie, csrf)
	body = decodeRecent(t, rr)
	if len(body.Folders) != 1 || body.Folders[0].Path != a {
		t.Fatalf("after corrupt post = %+v", body.Folders)
	}
}
