package orchestration

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	maxEvidenceItems = 20
	maxEvidenceBytes = 500 << 20
)

type evidenceStore struct {
	root      string
	temporary bool
	mu        sync.Mutex
	sessions  map[string]ExecutionRequest

	filesMu sync.Mutex // guards the file records of plain folders
	digests sync.Map   // path to cachedDigest
}

func newEvidenceStore(home string) evidenceStore {
	temporary := home == ""
	if temporary {
		home, _ = os.MkdirTemp("", "lana-evidence-")
	}
	return evidenceStore{root: home, temporary: temporary, sessions: map[string]ExecutionRequest{}}
}
func (es *evidenceStore) close() {
	if es.temporary && es.root != "" {
		_ = os.RemoveAll(es.root)
	}
}

func (es *evidenceStore) path(kind, id string) string {
	if !safeComponent(id) || es.root == "" {
		return ""
	}
	return filepath.Join(es.root, "orchestration", kind, id)
}
func (es *evidenceStore) inbox(id string) string {
	p := es.path("attempts", id)
	if p == "" {
		return ""
	}
	return filepath.Join(p, "evidence")
}

func privateDir(p string) error {
	if p == "" {
		return errors.New("invalid evidence directory")
	}
	if err := os.MkdirAll(p, 0700); err != nil {
		return err
	}
	fi, err := os.Lstat(p)
	if err != nil || !fi.IsDir() || fi.Mode().Perm()&0077 != 0 {
		return errors.New("evidence directory is not private")
	}
	return nil
}

func contained(root, path string) bool {
	if root == "" || path == "" {
		return false
	}
	rel, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(rel)
}

func (s *Service) prepareEvidence(req *ExecutionRequest, t Task) error {
	dir := s.evidence.inbox(req.AttemptID)
	if err := privateDir(dir); err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	for _, ws := range []string{req.Workspace, req.WorktreePath} {
		if ws == "" {
			continue
		}
		if abs, err := filepath.EvalSymlinks(ws); err == nil && contained(abs, resolved) {
			return errors.New("evidence folder overlaps workspace")
		}
	}
	for parent := resolved; ; parent = filepath.Dir(parent) {
		if _, err := os.Stat(filepath.Join(parent, ".git")); err == nil {
			return errors.New("evidence folder is in a repository")
		}
		if parent == filepath.Dir(parent) {
			break
		}
	}
	req.EvidenceDir = resolved
	req.Instructions += "\n" + evidenceInstructions(t, req.NodeID, resolved, req.Role == RoleReviewer)
	if req.Role == RoleReviewer {
		req.Instructions += "\nInspect evidence against the acceptance criteria. If it is inadequate, reject and name the request ID. Give an explicit verdict."
		for _, e := range t.Evidence {
			i := findNodeIndex(t.Plan.Nodes, e.NodeID)
			if i < 0 || e.Status != "valid" || e.CandidateRef != t.Plan.Nodes[i].CandidateRef {
				continue
			}
			path := e.URL
			if e.Kind != "link" {
				path = filepath.Join(filepath.Dir(dir), "review", e.ID)
				if err := s.evidence.reviewCopy(t.ID, e, path); err != nil {
					return err
				}
			}
			req.Instructions += fmt.Sprintf("\nInspect %q for %s (%s), read-only: %s", e.Title, e.NodeID, e.CandidateRef, path)
		}
	}
	return nil
}

func evidenceInstructions(t Task, node, dir string, review bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "LANA_EVIDENCE_DIR=%s\nCapture the real result here. Keep secrets off screen and out of files. Never substitute mockups, generated images or older captures. Explain why if a kind is impossible. Save links as a URL in a .url file. Report paths and captions via lana_task_report_step or orchestration_task (operation report_evidence).", dir)
	if !review {
		b.WriteString(shotInstructions)
	}
	for _, r := range t.EvidenceRequests {
		if review || r.NodeID == "" || r.NodeID == node {
			fmt.Fprintf(&b, "\nRequested %s (%s, required=%t): %s", r.Kind, r.ID, r.Required, r.Description)
		}
	}
	return b.String()
}

func (es *evidenceStore) reviewCopy(task string, e Evidence, path string) error {
	f, err := es.open(task, e)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return writeReviewEvidence(path, e, f)
}

// BindEvidenceSession ties native tool calls to the session created by the executor.
func (s *Service) BindEvidenceSession(session string, req ExecutionRequest) func() {
	es := &s.evidence
	es.mu.Lock()
	es.sessions[session] = req
	es.mu.Unlock()
	return func() { es.mu.Lock(); delete(es.sessions, session); es.mu.Unlock() }
}

// WorksOnStep reports whether a Lana session does a step of a task now.
func (s *Service) WorksOnStep(session string) bool {
	s.evidence.mu.Lock()
	defer s.evidence.mu.Unlock()
	_, ok := s.evidence.sessions[session]
	return ok
}

func (s *Service) ReportNativeEvidence(scope Scope, session, task string, inputs []EvidenceInput) error {
	es := &s.evidence
	es.mu.Lock()
	defer es.mu.Unlock()
	req, ok := es.sessions[session]
	if !ok || !req.Scope.Equal(scope) || req.TaskID != task {
		return ErrForbidden
	}
	path := filepath.Join(es.path("attempts", req.AttemptID), "reports.json")
	all := es.reports(req.AttemptID)
	if len(inputs) == 0 || len(all)+len(inputs) > maxEvidenceItems {
		return evidenceError("Report between 1 and 20 items per attempt")
	}
	return writeEvidenceJSON(path, append(all, inputs...))
}
func (es *evidenceStore) reports(id string) []EvidenceInput {
	var inputs []EvidenceInput
	b, _ := os.ReadFile(filepath.Join(es.path("attempts", id), "reports.json"))
	_ = json.Unmarshal(b, &inputs)
	return inputs
}

func writeEvidenceJSON(path string, v any) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".pending-")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if err = errors.Join(json.NewEncoder(f).Encode(v), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

type evidenceBatch struct {
	Items               []Evidence
	Errors              []string
	total               int64
	scope               Scope
	task, node, attempt string
	store               *evidenceStore
	inbox               *os.Root
	lost                bool // a proof is still on the other laptop
}

func (es *evidenceStore) batch(scope Scope, task, node, att string) *evidenceBatch {
	return &evidenceBatch{scope: scope, task: task, node: node, attempt: att, store: es}
}
func (b *evidenceBatch) reject(title string, err error) {
	b.Errors = append(b.Errors, RedactSensitive(title+": "+err.Error()))
}

func (b *evidenceBatch) collect(inputs []EvidenceInput, work, workspace string) {
	dir := b.store.inbox(b.attempt)
	var entries []os.DirEntry
	var err error
	if b.inbox != nil {
		// Remote batches write to a separate store. Validate and enumerate
		// the original input directory held open across execution.
		dir = b.inbox.Name()
		current, statErr := os.Lstat(dir)
		original, rootErr := b.inbox.Stat(".")
		if statErr != nil || rootErr != nil || !current.IsDir() || !os.SameFile(current, original) {
			b.reject("evidence folder", errors.New("folder replaced"))
			return
		}
		entries, err = fs.ReadDir(b.inbox.FS(), ".")
	} else {
		if fi, err := os.Lstat(dir); err == nil && !fi.IsDir() {
			b.reject("evidence folder", errors.New("folder replaced"))
			return
		}
		inputs = append(inputs, b.store.reports(b.attempt)...)
		entries, err = os.ReadDir(dir)
	}
	if err != nil && !os.IsNotExist(err) {
		b.reject("evidence folder", err)
	}
	listed := map[string]bool{}
	for _, in := range inputs {
		listed[filepath.Clean(in.Path)] = true
	}
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if !listed[path] && !listed[entry.Name()] {
			inputs = append(inputs, EvidenceInput{Path: path})
		}
	}
	shots := 0
	for _, in := range inputs {
		title := in.Caption
		if title == "" {
			title = filepath.Base(in.Path)
		}
		if in.URL != "" {
			if in.Caption == "" {
				title = "Link"
			}
			b.record(title, "link", "agent", strings.NewReader(in.URL), "")
			continue
		}
		f, err := openEvidenceInput(in.Path, b.inbox, dir, work, workspace)
		if err != nil {
			b.reject(title, err)
			continue
		}
		if strings.HasSuffix(in.Path, shotSuffix) {
			if shots++; shots > maxShots {
				b.reject(title, fmt.Errorf("more than %d pictures", maxShots))
			} else {
				b.shoot(filepath.Base(in.Path), f, work, workspace)
			}
			_ = f.Close()
			continue
		}
		if in.Kind == "" {
			switch strings.ToLower(filepath.Ext(in.Path)) {
			case ".url":
				in.Kind = "link"
			case ".png", ".jpg", ".jpeg", ".webp", ".gif":
				in.Kind = "image"
			case ".mp4", ".webm":
				in.Kind = "video"
			}
		}
		b.record(title, in.Kind, "agent", f, "")
		_ = f.Close()
	}
}

func openEvidenceInput(path string, inbox *os.Root, roots ...string) (*os.File, error) {
	if path == "" {
		return nil, errors.New("missing evidence path")
	}
	for i, root := range roots {
		if root == "" {
			continue
		}
		rt := inbox
		rel := path
		if i == 0 && inbox != nil {
			if filepath.IsAbs(path) {
				var err error
				rel, err = filepath.Rel(root, path)
				if err != nil || !filepath.IsLocal(rel) {
					continue
				}
			}
		} else {
			abs, err := filepath.EvalSymlinks(root)
			if err != nil {
				continue
			}
			p := path
			if !filepath.IsAbs(p) {
				p = filepath.Join(abs, p)
			}
			resolved, err := filepath.EvalSymlinks(p)
			if err != nil || !contained(abs, resolved) {
				continue
			}
			rel, _ = filepath.Rel(abs, resolved)
			rt, err = os.OpenRoot(abs)
			if err != nil {
				return nil, err
			}
			defer func() { _ = rt.Close() }()
		}
		info, err := rt.Stat(rel)
		if os.IsNotExist(err) && !filepath.IsAbs(path) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return nil, errors.New("expected a nonempty regular file")
		}
		f, err := rt.Open(rel)
		if err != nil {
			return nil, err
		}
		st, err := f.Stat()
		if err != nil || !os.SameFile(info, st) {
			_ = f.Close()
			return nil, errors.New("file changed during collection")
		}
		return f, nil
	}
	return nil, errors.New("file missing or outside allowed folders")
}

func evidenceType(sample []byte, requested string) (kind, media string, limit int64) {
	if requested == "link" {
		return "link", "text/uri-list", 1 << 20
	}
	media = http.DetectContentType(sample)
	switch {
	case strings.HasPrefix(media, "image/"):
		return "image", media, 20 << 20
	case strings.HasPrefix(media, "video/"):
		return "video", media, 200 << 20
	case strings.HasPrefix(media, "text/plain"), strings.HasPrefix(media, "text/xml"):
		if bytes.Contains(bytes.ToLower(sample), []byte("<svg")) {
			return "file", "image/svg+xml", 20 << 20
		}
		if strings.HasPrefix(media, "text/plain") && requested != "file" {
			return "text", media, 1 << 20
		}
	}
	return "file", media, 20 << 20
}

func (b *evidenceBatch) record(title, requested, origin string, r io.Reader, expected string) {
	if err := b.copyItem(RedactSensitive(title), requested, origin, r, expected); err != nil {
		b.reject(title, err)
	}
}

// Stream large media to a private temporary file. Only the verified digest
// determines the final name, so replay after a crash replaces the same copy.
func (b *evidenceBatch) copyItem(title, requested, origin string, r io.Reader, expected string) error {
	if len(b.Items) >= maxEvidenceItems {
		return errors.New("attempt exceeds 20 items")
	}
	sample := make([]byte, 512)
	n, err := io.ReadFull(r, sample)
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return err
	}
	if n == 0 {
		return errors.New("empty evidence")
	}
	sample = sample[:n]
	kind, media, limit := evidenceType(sample, requested)
	if requested != "" && requested != kind {
		return fmt.Errorf("content is %s, expected %s", media, requested)
	}
	r = io.MultiReader(bytes.NewReader(sample), r)
	e := Evidence{Title: title, Kind: kind, MediaType: media, Origin: origin, Producer: "Lana", NodeID: b.node, AttemptID: b.attempt, Status: "valid"}
	if kind == "link" || kind == "text" {
		data, err := io.ReadAll(io.LimitReader(r, limit+1))
		if err != nil {
			return err
		}
		if int64(len(data)) > limit {
			return errors.New("item exceeds 1 MiB")
		}
		text := string(data)
		if kind == "link" {
			text = strings.TrimSpace(text)
			u, err := url.Parse(text)
			if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
				return errors.New("expected an HTTP or HTTPS link")
			}
			e.URL = text
		} else {
			text = RedactSensitive(text)
			runes := []rune(text)
			e.Excerpt = string(runes[:min(2000, len(runes))])
		}
		r = strings.NewReader(text)
	}
	h := sha256.New()
	var dst io.Writer = h
	var tmp *os.File
	dir := b.store.path("evidence", b.task)
	if kind != "link" {
		if err := privateDir(dir); err != nil {
			return err
		}
		tmp, err = os.CreateTemp(dir, ".pending-"+b.attempt+"-")
		if err != nil {
			return err
		}
		defer func() { _ = os.Remove(tmp.Name()) }()
		dst = io.MultiWriter(tmp, h)
	}
	e.Size, err = io.Copy(dst, io.LimitReader(r, limit+1))
	if tmp != nil {
		err = errors.Join(err, tmp.Close())
	}
	if err != nil {
		return err
	}
	if e.Size > limit {
		return fmt.Errorf("item exceeds %d MiB", limit>>20)
	}
	if b.total+e.Size > maxEvidenceBytes {
		return errors.New("attempt exceeds 500 MiB")
	}
	e.SHA256 = hex.EncodeToString(h.Sum(nil))
	if expected != "" && e.SHA256 != expected {
		return errors.New("checksum mismatch")
	}
	for _, item := range b.Items {
		if item.SHA256 == e.SHA256 {
			return nil
		}
	}
	id := sha256.Sum256([]byte(b.scope.Key() + "\x00" + b.attempt + "\x00" + e.SHA256))
	e.ID = fmt.Sprintf("evd_%x", id[:16])
	if tmp != nil {
		if err = os.Rename(tmp.Name(), filepath.Join(dir, e.ID)); err != nil {
			return err
		}
		base := "/v1/projects/" + url.PathEscape(b.scope.ProjectID)
		if b.scope.Kind == ScopeWorkbench {
			base = "/v1/workbench/spaces/" + url.PathEscape(b.scope.SpaceID)
		}
		e.URL = base + "/tasks/" + url.PathEscape(b.task) + "/evidence/" + e.ID
	}
	b.Items = append(b.Items, e)
	b.total += e.Size
	return nil
}

func (es *evidenceStore) open(task string, e Evidence) (*os.File, error) {
	if !safeComponent(task) || !safeComponent(e.ID) || e.Kind == "link" || e.Size <= 0 {
		return nil, ErrNotFound
	}
	f, err := os.OpenInRoot(es.path("evidence", task), e.ID)
	if err != nil {
		return nil, ErrNotFound
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != e.Size {
		_ = f.Close()
		return nil, ErrNotFound
	}
	return f, nil
}
func (s *Service) OpenEvidence(ctx context.Context, scope Scope, task, id string) (*os.File, Evidence, error) {
	t, err := s.GetTask(ctx, scope, task)
	if err != nil {
		return nil, Evidence{}, err
	}
	for _, e := range t.Evidence {
		if e.ID == id {
			f, err := s.evidence.open(t.ID, e)
			return f, e, err
		}
	}
	return nil, Evidence{}, ErrNotFound
}

func (s *Service) DeleteTaskEvidence(ctx context.Context, scope Scope, task string) error {
	t, err := s.store.GetTask(ctx, scope.Key(), task)
	if err != nil {
		return err
	}
	if !scope.Equal(t.Scope) {
		return ErrNotFound
	}
	return s.removeTaskEvidence(t)
}
func (s *Service) removeTaskEvidence(t Task) error {
	for _, a := range t.Attempts {
		if safeComponent(t.ID) && safeComponent(a.ID) {
			_ = os.Remove(filepath.Join(s.evidence.path("exclusions", t.ID), a.ID))
		}
		s.evidence.cleanupAttempt(t.ID, a.ID)
		if p := s.evidence.path("output", a.ID); p != "" {
			_ = os.Remove(p)
		}
	}
	if !safeComponent(t.ID) {
		return ErrNotFound
	}
	for _, e := range t.Evidence {
		if e.Size <= 0 || e.Kind == "link" || !safeComponent(e.ID) {
			continue
		}
		if err := os.Remove(filepath.Join(s.evidence.path("evidence", t.ID), e.ID)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	_ = os.Remove(s.evidence.path("evidence", t.ID))
	_ = os.Remove(s.evidence.path("exclusions", t.ID))
	return os.RemoveAll(s.evidence.path("artifacts", t.ID))
}
func (s *Service) DeleteScopeEvidence(ctx context.Context, scope Scope) error {
	tasks, _, err := s.store.ListTasks(ctx, scope.Key())
	if err != nil {
		return err
	}
	for _, t := range tasks {
		if err := s.removeTaskEvidence(t); err != nil {
			return err
		}
	}
	return nil
}
