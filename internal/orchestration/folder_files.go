package orchestration

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// A project folder without Git has no commits, so its agents work in the folder
// itself. Lana keeps a private copy of what they make and of the owner's files
// that they change. A later try, a restore, an undo and the ending of the task
// work from these copies.

const (
	maxKeptFile    = 2 << 30   // one file of a result
	maxOwnerFile   = 256 << 20 // one file of the owner, copied before a step may change it
	maxTaskCopies  = 20 << 30
	maxFolderFiles = 5000
	maxSeenFiles   = 20000    // files of a folder that Lana looks at before a step
	maxOtherFile   = 16 << 20 // one file of the owner that a step does not declare
	maxOtherFiles  = 1 << 30  // all of them together
	maxExtraFiles  = 100      // changed files of one step that its report does not name

	// KindOriginal marks the owner's own content of a file that the task changed.
	KindOriginal = "original"
	// filesInFolder starts the IntegratedRef of a result without a commit.
	filesInFolder = "files:"
)

var errNoCopy = codedErr(ErrNotFound, "no_copy", "Lana has no copy of this version.", nil)

// folderFiles records who made the content of the files in a project folder.
type folderFiles struct {
	Owner   map[string]string   `json:"owner"` // path to the newest content of the owner
	Made    map[string]madeFile `json:"made"`
	Unsure  map[string]bool     `json:"unsure,omitempty"`  // the owner or a parallel step wrote it
	Partial bool                `json:"partial,omitempty"` // Lana did not see every file before a step
}

// unread starts the mark of a file that Lana knows and does not read or copy.
const unread = "stat:"

// isNew reports whether the file was certainly not in the folder before the
// task. Only such a file may be deleted.
func (f folderFiles) isNew(name string) bool {
	if f.Partial || f.Unsure[name] || skipped(name) {
		return false
	}
	for own := range f.Owner {
		if strings.EqualFold(own, name) { // One file on most disks here.
			return false
		}
	}
	return true
}

// skipped reports whether a path is in a folder that Lana does not look into.
func skipped(name string) bool {
	if isCodingToolArtifact(name) {
		return true
	}
	return slices.ContainsFunc(strings.Split(filepath.ToSlash(name), "/"), func(p string) bool {
		return slices.Contains([]string{".git", ".hg", ".svn", ".venv", ".cache"}, p)
	})
}

// hidden files are part of a result only when the step reports them.
func hidden(name string) bool {
	return strings.HasPrefix(name, ".") || strings.Contains(name, "/.")
}

func inClaim(name string, claim []string) bool {
	return len(InspectScope([]string{name}, claim)) == 0
}

type madeFile struct {
	Digest string `json:"digest"` // empty after the step deleted the file
	Node   string `json:"node"`
}

type cachedDigest struct {
	size   int64
	mtime  time.Time
	digest string
}

// plainFolder reports whether steps work in dir itself, because Git cannot give
// them a worktree.
func (m *WorkspaceManager) plainFolder(ctx context.Context, dir string) bool {
	return dir != "" && m.CommitSHA(ctx, dir) == "" && !m.isRoot(ctx, dir)
}

// claim lists the paths that a step may write. Nil means any file.
func (n PlanNode) claim() []string {
	var out []string
	for _, p := range slices.Concat(n.ScopePaths, n.WritePaths) {
		p = filepath.ToSlash(p)
		if i := strings.IndexAny(p, "*?["); i >= 0 {
			p = p[:strings.LastIndex(p[:i], "/")+1]
		}
		if p = path.Clean(p); p == "." {
			return nil
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil
	}
	for _, name := range n.ExpectedOutputs {
		if looksLikePath(name) {
			out = append(out, path.Clean(name))
		}
	}
	return out
}

// writeClaim tells the admission which files a step changes in a folder that it
// shares with other steps. The key is empty for a step with files of its own.
func (s *Service) writeClaim(ctx context.Context, t Task, n PlanNode, isolated bool, device, remotePath string) (key string, paths []string) {
	if n.leadOnly() || n.Kind == "review" || t.Workspace == "" {
		return "", nil
	}
	key = t.Workspace
	switch {
	case remotePath != "":
		key = device + ":" + remotePath
	case device != s.LocalDeviceID() || isolated && !s.workspace.plainFolder(ctx, t.Workspace):
		return "", nil
	}
	for _, p := range n.claim() {
		paths = append(paths, strings.ToLower(p)) // Most disks here ignore letter case.
	}
	if len(paths) == 0 {
		paths = []string{"."} // Without declared paths it may write anywhere.
	}
	return key, paths
}

func (es *evidenceStore) copyPath(task, digest string) string {
	name, ok := strings.CutPrefix(digest, "sha256:")
	dir := es.path("artifacts", task)
	if !ok || dir == "" || len(name) != 64 || !safeComponent(name) {
		return ""
	}
	return filepath.Join(dir, name)
}

func (es *evidenceStore) hasCopy(task, digest string) bool {
	st, err := os.Lstat(es.copyPath(task, digest))
	return err == nil && st.Mode().IsRegular()
}

// fileDigestCached reads a file again only when its size or time changed.
func (es *evidenceStore) fileDigestCached(dir, name string) (string, error) {
	st, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(name)))
	if err != nil {
		return "", err
	}
	key := filepath.Join(dir, name)
	if c, ok := es.digests.Load(key); ok && st.Mode().IsRegular() {
		if c := c.(cachedDigest); c.size == st.Size() && c.mtime.Equal(st.ModTime()) {
			return c.digest, nil
		}
	}
	digest, err := fileDigest(dir, name)
	if err == nil && st.Mode().IsRegular() {
		es.digests.Store(key, cachedDigest{st.Size(), st.ModTime(), digest})
	}
	return digest, err
}

// keepFile stores a private copy of one file and returns its digest.
func (es *evidenceStore) keepFile(task, dir, name string, limit int64) (string, error) {
	home := es.path("artifacts", task)
	if err := privateDir(home); err != nil {
		return "", err
	}
	room := maxTaskCopies - es.copiesSize(home)
	return es.copyFile(task, dir, name, limit, &room)
}

// copyFile stores a copy while the task has room for it.
func (es *evidenceStore) copyFile(task, dir, name string, limit int64, room *int64) (string, error) {
	if digest, err := es.fileDigestCached(dir, name); err == nil && es.hasCopy(task, digest) {
		return digest, nil
	}
	if !filepath.IsLocal(filepath.FromSlash(name)) {
		return "", errOutsideFolder
	}
	src, err := os.OpenInRoot(dir, filepath.FromSlash(name))
	if err != nil {
		return "", err
	}
	defer func() { _ = src.Close() }()
	if st, err := src.Stat(); err != nil || !st.Mode().IsRegular() {
		return "", errors.New("not a regular file")
	} else if st.Size() > min(limit, *room) {
		return "", fmt.Errorf("%s is too large to keep a copy", name)
	}
	tmp, err := os.CreateTemp(es.path("artifacts", task), ".pending-") // Only the owner can read it.
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(src, limit+1))
	if err = errors.Join(err, tmp.Close()); err != nil {
		return "", err
	}
	if n > limit {
		return "", fmt.Errorf("%s is too large to keep a copy", name)
	}
	*room -= n
	digest := "sha256:" + hex.EncodeToString(h.Sum(nil))
	return digest, os.Rename(tmp.Name(), es.copyPath(task, digest))
}

func (es *evidenceStore) copiesSize(home string) (total int64) {
	entries, _ := os.ReadDir(home)
	for _, e := range entries {
		if st, err := e.Info(); err == nil {
			total += st.Size()
		}
	}
	return total
}

// keepVersion stores one output of a step. A folder is a list of its files, so
// versions share the files that did not change.
func (es *evidenceStore) keepVersion(task, dir, name, digest string) error {
	st, err := os.Stat(filepath.Join(dir, filepath.FromSlash(name)))
	if err != nil {
		return err
	}
	if !st.IsDir() {
		if got, err := es.keepFile(task, dir, name, maxKeptFile); err != nil {
			return err
		} else if got != digest {
			return fmt.Errorf("%s changed while Lana copied it", name)
		}
		return nil
	}
	home := es.path("artifacts", task)
	if err := privateDir(home); err != nil {
		return err
	}
	room := maxTaskCopies - es.copiesSize(home)
	files := map[string]string{}
	err = filepath.WalkDir(filepath.Join(dir, filepath.FromSlash(name)), func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		if len(files) >= maxFolderFiles {
			return fmt.Errorf("%s has too many files to keep a copy", name)
		}
		rel = filepath.ToSlash(rel)
		files[rel], err = es.copyFile(task, dir, rel, maxKeptFile, &room)
		return err
	})
	if err != nil {
		return err
	}
	if got, err := fileDigest(dir, name); err != nil || got != digest {
		return fmt.Errorf("%s changed while Lana copied it", name)
	}
	list := es.copyPath(task, digest)
	if list == "" {
		return errNoCopy
	}
	return writeEvidenceJSON(list+".json", files)
}

// versionFiles lists the files of one stored version with their digests.
func (es *evidenceStore) versionFiles(task string, a Artifact) map[string]string {
	name := path.Clean(filepath.ToSlash(a.Path))
	at := es.copyPath(task, a.Digest)
	if at == "" || a.Path == "" || !filepath.IsLocal(filepath.FromSlash(name)) {
		return nil
	}
	if raw, err := os.ReadFile(at + ".json"); err == nil {
		var files map[string]string
		if json.Unmarshal(raw, &files) == nil {
			return files
		}
	}
	return map[string]string{name: a.Digest}
}

// putFile writes a stored copy to name in dir. The file is complete or
// unchanged, also after a crash.
func (es *evidenceStore) putFile(task, digest, dir, name string) error {
	src, err := os.Open(es.copyPath(task, digest))
	if err != nil {
		return errNoCopy
	}
	defer func() { _ = src.Close() }()
	name = filepath.FromSlash(name)
	if !filepath.IsLocal(name) {
		return errOutsideFolder
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if err := root.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if st, err := root.Stat(name); err == nil {
		if st.IsDir() {
			return fmt.Errorf("%s is a folder now", name)
		}
		mode = st.Mode().Perm()
	}
	// The name is fixed, so a try after a crash replaces the leftover.
	stage := filepath.Join(filepath.Dir(name), ".lana-"+strings.TrimPrefix(digest, "sha256:")[:16])
	dst, err := root.OpenFile(stage, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(dst, h), src)
	if err = errors.Join(err, dst.Close()); err == nil && "sha256:"+hex.EncodeToString(h.Sum(nil)) != digest {
		err = errNoCopy
	}
	if err == nil {
		err = root.Rename(stage, name)
	}
	if err != nil {
		_ = root.Remove(stage)
	}
	return err
}

func (es *evidenceStore) loadFolder(task string) folderFiles {
	f := folderFiles{Owner: map[string]string{}, Made: map[string]madeFile{}, Unsure: map[string]bool{}}
	if p := es.path("artifacts", task); p != "" {
		if raw, err := os.ReadFile(filepath.Join(p, "files.json")); err == nil {
			_ = json.Unmarshal(raw, &f)
		}
	}
	if f.Unsure == nil {
		f.Unsure = map[string]bool{}
	}
	return f
}

// hasFolder reports whether the task worked in a plain folder.
func (es *evidenceStore) hasFolder(task string) bool {
	_, err := os.Stat(filepath.Join(es.path("artifacts", task), "files.json"))
	return es.root != "" && err == nil
}

func (es *evidenceStore) saveFolder(task string, f folderFiles) error {
	p := es.path("artifacts", task)
	if err := privateDir(p); err != nil {
		return err
	}
	return writeEvidenceJSON(filepath.Join(p, "files.json"), f)
}

// scanFolder returns what look says about the files of a folder. An empty answer
// leaves a file out. It reports false when it did not see every file.
func (es *evidenceStore) scanFolder(dir string, look func(name string, st fs.FileInfo) string) (files map[string]string, all bool) {
	files, all = map[string]string{}, true
	seen := 0
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if p == dir {
			all = all && err == nil
			return err
		}
		rel, rerr := filepath.Rel(dir, p)
		if rel = filepath.ToSlash(rel); rerr != nil || skipped(rel) {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if err != nil {
			all = false // Lana may not open this folder.
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if seen++; seen > maxSeenFiles {
			all = false
			return filepath.SkipAll
		}
		st, err := d.Info()
		if err != nil {
			return nil // It is gone already.
		}
		if at := look(rel, st); at != "" {
			files[rel] = at
		}
		return nil
	})
	return files, all
}

// contentOf returns the digest of a file, or a mark when it cannot be read.
func (es *evidenceStore) contentOf(dir, name string, st fs.FileInfo) string {
	if st.Mode().IsRegular() {
		if digest, err := es.fileDigestCached(dir, name); err == nil {
			return digest
		}
	}
	return statMark(st)
}

func statMark(st fs.FileInfo) string {
	return fmt.Sprintf("%s%s:%d:%d", unread, st.Mode().Type(), st.Size(), st.ModTime().UnixNano())
}

// fileVersion is one content of a file that the task knows.
type fileVersion struct {
	digest   string
	live     bool // a current result
	original bool
}

// fileVersions lists every known content of the files of a task, oldest first.
func (es *evidenceStore) fileVersions(t Task) map[string][]fileVersion {
	out := map[string][]fileVersion{}
	for _, a := range t.Artifacts {
		if a.Validation != ArtifactVerified {
			continue
		}
		v := fileVersion{original: a.Kind == KindOriginal, live: a.Kind != KindOriginal && a.Valid && a.InvalidatedAt == nil && a.SupersededBy == ""}
		for name, digest := range es.versionFiles(t.ID, a) {
			v.digest = digest
			out[name] = append(out[name], v)
		}
	}
	return out
}

func knows(versions []fileVersion, digest string) bool {
	return slices.ContainsFunc(versions, func(v fileVersion) bool { return v.digest == digest })
}

// beforeStep makes a plain folder ready for a step: it puts missing inputs back
// and keeps the owner's files that the step may change.
func (s *Service) beforeStep(ctx context.Context, t Task, n PlanNode, att Attempt, alloc WorktreeAllocation, req *ExecutionRequest) {
	if s.evidence.root == "" || !t.project() || n.Kind != "work" || alloc.IsGit || alloc.WorktreePath == "" {
		return
	}
	es, dir := &s.evidence, alloc.WorktreePath
	known := es.fileVersions(t)
	var changed []string
	for _, in := range att.Inputs {
		i := slices.IndexFunc(t.Artifacts, func(a Artifact) bool { return a.ID == in.ArtifactID && a.Validation == ArtifactVerified })
		if i < 0 {
			continue
		}
		for name, digest := range es.versionFiles(t.ID, t.Artifacts[i]) {
			now, err := es.fileDigestCached(dir, name)
			switch {
			case os.IsNotExist(err):
				if err := es.putFile(t.ID, digest, dir, name); err != nil {
					s.logger.Warn("Could not put an input back", "task", t.ID, "file", name, "error", err)
				}
			case err == nil && !knows(known[name], now):
				changed = append(changed, name)
			}
		}
	}
	if len(changed) > 0 {
		slices.Sort(changed)
		req.Instructions += "\n\nThese inputs were changed in the folder after their step finished. Use them as they are now: " + strings.Join(changed, ", ") + "."
		s.forgetInputKey(ctx, t.Scope, t.ID, att.ID)
	}
	es.filesMu.Lock()
	defer es.filesMu.Unlock()
	first := !es.hasFolder(t.ID)
	f := es.loadFolder(t.ID)
	claim, others := n.claim(), s.otherWriters(ctx, t, att.ID)
	ours := func(name, digest string) bool {
		return f.Made[name].Digest == digest || f.Owner[name] == digest || knows(known[name], digest)
	}
	unclaimed := int64(0)
	now, all := es.scanFolder(dir, func(name string, st fs.FileInfo) string {
		// A password and a large file that no step declares are not read.
		skip := secretName.MatchString(name)
		if !skip && !inClaim(name, claim) {
			unclaimed += st.Size()
			skip = st.Size() > maxOtherFile || unclaimed > maxOtherFiles
		}
		own := f.Owner[name]
		if mark := statMark(st); skip && f.Made[name].Digest == "" && len(known[name]) == 0 && (own == "" || own == mark) {
			return mark
		}
		return es.contentOf(dir, name, st)
	})
	f.Partial = f.Partial || !all
	if !all {
		s.logger.Warn("Lana did not see every file of a folder", "task", t.ID, "folder", dir)
	}
	home := es.path("artifacts", t.ID)
	if err := privateDir(home); err != nil {
		s.logger.Warn("Lana keeps no copies of this folder", "task", t.ID, "error", err)
		return
	}
	room := maxTaskCopies - es.copiesSize(home)
	for _, name := range slices.Sorted(maps.Keys(now)) {
		digest := now[name]
		if ours(name, digest) {
			continue
		}
		// Before the first step, everything here is the owner's. Later, a file
		// outside the claim may be the work of a step that runs now.
		if !first && len(others) > 0 && !inClaim(name, claim) {
			if !slices.ContainsFunc(others, func(c []string) bool { return inClaim(name, c) }) {
				f.Unsure[name] = true
			}
			continue
		}
		delete(f.Unsure, name)
		f.Owner[name] = digest
		if strings.HasPrefix(digest, unread) {
			continue
		}
		if _, err := es.copyFile(t.ID, dir, name, maxOwnerFile, &room); err != nil {
			s.logger.Warn("Could not copy a file before a step", "task", t.ID, "file", name, "error", err)
		}
	}
	if err := es.saveFolder(t.ID, f); err != nil {
		s.logger.Warn("Could not record the files of a folder", "task", t.ID, "error", err)
	}
}

// otherWriters lists the claims of the steps that work in the folder now.
func (s *Service) otherWriters(ctx context.Context, t Task, attempt string) (claims [][]string) {
	if cur, err := s.store.GetTask(ctx, t.Scope.Key(), t.ID); err == nil {
		t = cur
	}
	for _, a := range t.Attempts {
		i := findNodeIndex(t.Plan.Nodes, a.NodeID)
		if a.ID != attempt && a.State == "running" && i >= 0 && t.Plan.Nodes[i].Kind == "work" {
			claims = append(claims, t.Plan.Nodes[i].claim())
		}
	}
	return claims
}

// forgetInputKey marks that the exact inputs of an attempt are unknown, so that
// its result never counts as unchanged.
func (s *Service) forgetInputKey(ctx context.Context, scope Scope, taskID, attemptID string) {
	mu := s.scopeMutex(scope.Key())
	mu.Lock()
	defer mu.Unlock()
	t, err := s.store.GetTask(ctx, scope.Key(), taskID)
	if err != nil {
		return
	}
	i := findTargetAttempt(t.Attempts, attemptID, "")
	if i < 0 || t.Attempts[i].InputKey == "" {
		return
	}
	t.Attempts[i].InputKey = ""
	t.Revision++
	_, _ = s.store.SaveTask(ctx, t, t.Revision-1, nil, nil)
}

// afterStep measures what a step changed in a plain folder. Other steps that
// run now cannot write the same files, so each change belongs to this step.
func (s *Service) afterStep(scope Scope, taskID string, n PlanNode, alloc WorktreeAllocation, dir string, status *ExecutionStatus) {
	es := &s.evidence
	if es.root == "" || scope.Kind != ScopeProject || n.Kind != "work" || alloc.IsGit || dir == "" || status.State != "completed" && status.State != "failed" {
		return
	}
	es.filesMu.Lock()
	defer es.filesMu.Unlock()
	if !es.hasFolder(taskID) {
		return // Nothing was recorded before the step.
	}
	claim := n.claim()
	measured := func(name string) bool { return inClaim(name, claim) && !hidden(name) && !skipped(name) }
	f := es.loadFolder(taskID)
	now, all := es.scanFolder(dir, func(name string, st fs.FileInfo) string {
		mark := statMark(st)
		if !measured(name) || !st.Mode().IsRegular() && f.Owner[name] == "" {
			return ""
		}
		if f.Owner[name] == mark && f.Made[name].Digest == "" {
			return mark
		}
		return es.contentOf(dir, name, st)
	})
	var changed []string
	for name, digest := range now {
		last := f.Owner[name]
		if made, ok := f.Made[name]; ok {
			last = made.Digest
		}
		if digest != last {
			f.Made[name] = madeFile{digest, n.ID}
			changed = append(changed, name)
		}
	}
	gone := func(name string) bool { _, there := now[name]; return all && !there && measured(name) }
	for name := range f.Owner {
		if _, ok := f.Made[name]; !ok && gone(name) {
			f.Made[name] = madeFile{Node: n.ID}
			changed = append(changed, name)
		}
	}
	for name, made := range f.Made {
		if made.Digest != "" && gone(name) {
			f.Made[name] = madeFile{Node: n.ID}
			changed = append(changed, name)
		}
	}
	for _, name := range changed {
		if digest := f.Owner[name]; es.hasCopy(taskID, digest) {
			status.originals = append(status.originals, StepOutput{Path: name, Digest: digest})
		}
	}
	if err := es.saveFolder(taskID, f); err != nil {
		s.logger.Warn("Could not record the files of a folder", "task", taskID, "error", err)
	}
	// The list holds all files that this step made, also in an earlier try, so
	// the same result always reads the same.
	files := InspectScope(status.ChangedFiles, claim) // reported, but not measured
	for name, made := range f.Made {
		if made.Node == n.ID && measured(name) {
			files = append(files, name)
		}
	}
	slices.Sort(files)
	status.ChangedFiles = slices.Compact(files)
}

// keepOutputs stores the checked outputs of a step that has no commit of its
// own. Files that it changed and did not name become outputs too.
func (s *Service) keepOutputs(scope Scope, taskID string, n PlanNode, alloc WorktreeAllocation, dir string, status *ExecutionStatus) {
	if s.evidence.root == "" || scope.Kind != ScopeProject || n.Kind != "work" || alloc.TaskOwned || dir == "" || status.State != "completed" || !status.checked {
		return
	}
	es := &s.evidence
	var named []string
	if status.Result != nil {
		if status.Result.Outcome != OutcomeDone {
			return
		}
		for _, o := range status.Result.Outputs {
			if o.Digest != "" {
				named = append(named, o.Path)
			}
		}
	}
	var extra []StepOutput
	for _, name := range status.ChangedFiles {
		if len(named) > 0 && len(InspectScope([]string{name}, named)) == 0 {
			continue
		}
		if digest, err := fileDigest(dir, name); err == nil && len(extra) < maxExtraFiles {
			extra = append(extra, StepOutput{Name: name, Path: name, Kind: "file", Digest: digest})
		}
	}
	if len(extra) > 0 {
		if status.Result == nil {
			status.Result = &StepResult{Outcome: OutcomeDone}
		}
		status.Result.Outputs = append(status.Result.Outputs, extra...)
	}
	if status.Result == nil {
		return
	}
	for _, o := range status.Result.Outputs {
		if o.Digest == "" {
			continue
		}
		if err := es.keepVersion(taskID, dir, o.Path, o.Digest); err != nil {
			s.logger.Warn("Could not keep a copy of an output", "task", taskID, "file", o.Path, "error", err)
		}
	}
	es.filesMu.Lock()
	defer es.filesMu.Unlock()
	if !es.hasFolder(taskID) {
		return
	}
	// An output can also be a hidden file or a file that the step did not declare.
	f := es.loadFolder(taskID)
	for _, o := range status.Result.Outputs {
		for name, digest := range es.versionFiles(taskID, Artifact{Path: o.Path, Digest: o.Digest}) {
			own := f.Owner[name]
			last := cmp.Or(f.Made[name].Digest, own)
			if digest != last {
				f.Made[name] = madeFile{digest, n.ID}
			}
			if own != digest && es.hasCopy(taskID, own) {
				status.originals = append(status.originals, StepOutput{Path: name, Digest: own})
			}
		}
	}
	if err := es.saveFolder(taskID, f); err != nil {
		s.logger.Warn("Could not record the files of a folder", "task", taskID, "error", err)
	}
}

// ownFile records that the content of a file does not come from a step.
func (es *evidenceStore) ownFile(t Task, a Artifact) error {
	es.filesMu.Lock()
	defer es.filesMu.Unlock()
	f := es.loadFolder(t.ID)
	for name, digest := range es.versionFiles(t.ID, a) {
		if f.Made[name].Digest == "" {
			f.Owner[name] = digest
		}
	}
	return es.saveFolder(t.ID, f)
}

// recordOriginals puts the owner's content of changed files in the history.
func (t *Task) recordOriginals(files []StepOutput, now time.Time) {
	for _, o := range files {
		if slices.ContainsFunc(t.Artifacts, func(a Artifact) bool { return a.Kind == KindOriginal && a.Path == o.Path && a.Digest == o.Digest }) {
			continue
		}
		t.Artifacts = append(t.Artifacts, Artifact{
			ID: newID("art"), TaskID: t.ID, ScopeKey: t.Scope.Key(), Name: o.Path, Path: o.Path, Kind: KindOriginal, Digest: o.Digest,
			Validation: ArtifactVerified, Summary: "Your file before this task changed it.", CreatedAt: now,
		})
	}
}

// deliverFiles makes sure that a plain folder holds the current result before
// the task is Done. It can run again after it stopped halfway, because files
// that are already in place stay as they are.
func (s *Service) deliverFiles(t *Task, events *[]Event, now time.Time) error {
	es, dir := &s.evidence, t.Workspace
	t.ResultPlace = resultInProject
	versions := es.fileVersions(*t)
	made := es.loadFolder(t.ID).Made
	want := map[string]string{}
	var put, edited []string
	for name, list := range versions {
		if m, ok := made[name]; ok && m.Digest == "" {
			continue // A later step deleted it.
		}
		live := slices.DeleteFunc(slices.Clone(list), func(v fileVersion) bool { return !v.live })
		if len(live) == 0 {
			continue
		}
		want[name] = live[len(live)-1].digest
		have, err := es.fileDigestCached(dir, name)
		if m := made[name].Digest; knows(live, m) || m != "" && m == have {
			want[name] = m // The newest step that wrote the file decides.
		}
		switch {
		case err == nil && have == want[name]:
		case err == nil && !knows(list, have):
			edited = append(edited, name)
		case err == nil || os.IsNotExist(err):
			put = append(put, name)
		default:
			return holdOn(fmt.Sprintf("Lana cannot read %s: %v", name, err))
		}
	}
	if len(want) == 0 {
		return nil
	}
	slices.Sort(put)
	slices.Sort(edited)
	if len(edited) > 0 {
		switch t.resultAnswer() {
		case "keep":
			t.ResultPlace = resultOnBranch
			return nil
		case "save":
			var kept []StepOutput
			for _, name := range edited {
				digest, err := es.keepFile(t.ID, dir, name, maxKeptFile)
				if err != nil {
					return holdOn("Your version could not be saved, so nothing changed: " + err.Error())
				}
				kept = append(kept, StepOutput{Path: name, Digest: digest})
			}
			t.recordOriginals(kept, now)
			put = append(put, edited...)
		default:
			return &resultBlock{kind: gitIntegration, action: "save_owner_changes", files: edited, choices: []string{"save", "keep"},
				reason: "These files changed after the task made them: " + fileList(edited) + "."}
		}
	}
	for i, name := range put {
		if err := es.putFile(t.ID, want[name], dir, name); err != nil {
			reason := fmt.Sprintf("%s could not be added to the folder: %v", name, err)
			if i > 0 {
				reason += fmt.Sprintf(" %d of %d files are in place.", i, len(put))
			}
			return holdOn(reason)
		}
	}
	files := slices.Sorted(maps.Keys(want))
	t.IntegratedRef = filesInFolder + textDigest(fmt.Sprint(want))[len("sha256:"):][:16]
	t.ChangedFiles = files
	es.dropCopies(*t, false)
	*events = append(*events, taskEvent(t.Scope, *t, "result.delivered", "system", map[string]any{"files": files, "written": put}, now))
	return nil
}

// undoFiles gives a plain folder back the files that the owner had. It checks
// everything first and changes nothing when the owner edited a file since.
func (s *Service) undoFiles(t *Task) error {
	es, dir := &s.evidence, t.Workspace
	var edited, lost, unknown []string
	type change struct{ name, original string }
	var todo []change
	if !es.hasFolder(t.ID) {
		return codedErr(ErrControlConflict, "no_copy", "Lana has no record of this folder from before the task, so nothing changed.", nil)
	}
	f := es.loadFolder(t.ID)
	versions := es.fileVersions(*t)
	for _, name := range slices.Sorted(maps.Keys(versions)) {
		list := versions[name]
		original, live := f.Owner[name], false
		for _, v := range list {
			live = live || v.live
			if v.original {
				original = v.digest
			}
		}
		if original == "" && !live {
			continue
		}
		st, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(name)))
		if err == nil && statMark(st) == original {
			continue
		}
		have, err := es.fileDigestCached(dir, name)
		if err != nil && !os.IsNotExist(err) {
			return codedErr(ErrControlConflict, "unreadable", fmt.Sprintf("Lana cannot read %s, so nothing changed: %v", name, err), nil)
		}
		switch {
		case have == original: // Also when both are missing.
		case have != "" && !knows(list, have):
			edited = append(edited, name)
		case original != "" && !es.hasCopy(t.ID, original):
			if have != "" { // Nothing is there to give back or to delete.
				lost = append(lost, name)
			}
		case original == "" && (!f.isNew(name) || !es.hasCopy(t.ID, have)):
			unknown = append(unknown, name)
		default:
			todo = append(todo, change{name, original})
		}
	}
	switch {
	case len(edited) > 0:
		return codedErr(ErrControlConflict, "owner_edits_present", "You changed these files after the task: "+fileList(edited)+". Move them away first, then undo.", map[string]any{"files": edited})
	case len(lost) > 0:
		return codedErr(ErrControlConflict, "no_copy", "Lana has no copy of your earlier version of "+fileList(lost)+", so nothing changed. Move these files away first, then undo.", map[string]any{"files": lost})
	case len(unknown) > 0:
		return codedErr(ErrControlConflict, "owner_unknown", "Lana cannot tell whether these files were yours before the task: "+fileList(unknown)+". Nothing changed. Move them away first, then undo.", map[string]any{"files": unknown})
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	for _, c := range todo {
		if c.original != "" {
			err = es.putFile(t.ID, c.original, dir, c.name)
		} else {
			err = root.Remove(filepath.FromSlash(c.name))
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// dropCopies deletes the stored files that no version of the task needs. After
// the retention time that also means the versions that were replaced.
func (es *evidenceStore) dropCopies(t Task, replaced bool) {
	home := es.path("artifacts", t.ID)
	if home == "" {
		return
	}
	keep := map[string]bool{"files.json": true}
	for _, a := range t.Artifacts {
		if replaced && a.Kind != KindOriginal && (!a.Valid || a.SupersededBy != "") {
			continue
		}
		if at := es.copyPath(t.ID, a.Digest); at != "" {
			keep[filepath.Base(at)+".json"] = true
		}
		for _, digest := range es.versionFiles(t.ID, a) {
			keep[filepath.Base(es.copyPath(t.ID, digest))] = true
		}
	}
	entries, _ := os.ReadDir(home)
	for _, e := range entries {
		if !keep[e.Name()] {
			_ = os.Remove(filepath.Join(home, e.Name()))
		}
	}
}
