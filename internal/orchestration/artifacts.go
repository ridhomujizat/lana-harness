package orchestration

import (
	"archive/zip"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// maxGitFile bounds what is read from Git into memory for a preview.
const maxGitFile = 256 << 20

// ArtifactFile is the content of one version of an output.
type ArtifactFile struct {
	io.ReadSeeker
	Name      string
	MediaType string
	ModTime   time.Time
	close     func()
}

func (f ArtifactFile) Close() error {
	if f.close != nil {
		f.close()
	}
	return nil
}

// OpenArtifact opens exactly the content of one version. It never shows a newer
// file under an older version.
func (s *Service) OpenArtifact(ctx context.Context, scope Scope, taskID, id string) (ArtifactFile, error) {
	t, err := s.GetTask(ctx, scope, taskID)
	if err != nil {
		return ArtifactFile{}, err
	}
	i := slices.IndexFunc(t.Artifacts, func(a Artifact) bool { return a.ID == id })
	if i < 0 {
		return ArtifactFile{}, ErrNotFound
	}
	a := t.Artifacts[i]
	out := ArtifactFile{Name: path.Base(filepath.ToSlash(cmp.Or(a.Path, a.Name))), ModTime: a.CreatedAt}
	if err := s.readVersion(ctx, t, a, &out); err != nil {
		return ArtifactFile{}, err
	}
	sample := make([]byte, 512)
	n, _ := io.ReadFull(out.ReadSeeker, sample)
	if _, err := out.Seek(0, io.SeekStart); err != nil {
		_ = out.Close()
		return ArtifactFile{}, err
	}
	out.MediaType = mediaType(out.Name, sample[:n])
	return out, nil
}

// mediaType looks at the content first. The name decides only for plain text
// and for sound and film, which cannot run code.
func mediaType(name string, sample []byte) string {
	found := http.DetectContentType(sample)
	text := strings.HasPrefix(found, "text/")
	switch ext := strings.ToLower(path.Ext(name)); {
	case text && slices.Contains([]string{".md", ".csv", ".json", ".txt", ".log"}, ext):
		return "text/plain; charset=utf-8"
	case bytes.Contains(bytes.ToLower(sample), []byte("<svg")):
		return "image/svg+xml"
	case !text:
		if known := map[string]string{".mp3": "audio/mpeg", ".m4a": "audio/mp4", ".wav": "audio/wav", ".mov": "video/quicktime", ".mp4": "video/mp4"}[ext]; known != "" {
			return known
		}
	}
	return found
}

func (s *Service) readVersion(ctx context.Context, t Task, a Artifact, out *ArtifactFile) error {
	es := &s.evidence
	name := path.Clean(filepath.ToSlash(a.Path))
	if a.Path == "" {
		if strings.TrimSpace(a.Summary) == "" {
			return errNoCopy
		}
		out.ReadSeeker, out.Name = strings.NewReader(a.Summary), strings.ReplaceAll(a.Name, "/", "_")+".txt"
		return nil
	}
	if a.Digest == "" || !filepath.IsLocal(filepath.FromSlash(name)) {
		return errNoCopy
	}
	if es.hasCopy(t.ID, a.Digest) {
		return out.file(es.copyPath(t.ID, a.Digest))
	}
	if files := es.versionFiles(t.ID, a); len(files) > 0 && files[name] == "" {
		return out.zip(files, name, func(digest string) string { return es.copyPath(t.ID, digest) })
	}
	if t.Workspace == "" {
		return errNoCopy
	}
	if store := s.workspace.store(ctx, t.Workspace); s.workspace.commitOf(ctx, store, a.CandidateRef) != "" {
		data, folder, err := s.workspace.gitFile(ctx, store, s.workspace.commitOf(ctx, store, a.CandidateRef), name)
		if err == nil && folder {
			out.ReadSeeker, out.Name = bytes.NewReader(data), path.Base(name)+".zip"
			return nil
		}
		if err == nil && bytesDigest(data) == a.Digest {
			out.ReadSeeker = bytes.NewReader(data)
			return nil
		}
	}
	// The file in the folder counts only while it still is this version.
	at := filepath.Join(t.Workspace, filepath.FromSlash(name))
	if st, err := os.Stat(at); err != nil || !st.Mode().IsRegular() {
		return errNoCopy
	}
	if digest, err := fileDigest(t.Workspace, name); err != nil || digest != a.Digest {
		return errNoCopy
	}
	return out.file(at)
}

func (f *ArtifactFile) file(at string) error {
	h, err := os.Open(at)
	if err != nil {
		return errNoCopy
	}
	f.ReadSeeker, f.close = h, func() { _ = h.Close() }
	return nil
}

// zip packs the files of a folder version into a temporary file.
func (f *ArtifactFile) zip(files map[string]string, name string, at func(digest string) string) error {
	tmp, err := os.CreateTemp("", "lana-version-")
	if err != nil {
		return err
	}
	_ = os.Remove(tmp.Name()) // The open file stays readable.
	f.ReadSeeker, f.Name, f.close = tmp, path.Base(name)+".zip", func() { _ = tmp.Close() }
	z := zip.NewWriter(tmp)
	for _, p := range slices.Sorted(maps.Keys(files)) {
		var w io.Writer
		var src *os.File
		if src, err = os.Open(at(files[p])); err != nil {
			err = errNoCopy
			break
		}
		if w, err = z.Create(p); err == nil {
			_, err = io.Copy(w, src)
		}
		if err = errors.Join(err, src.Close()); err != nil {
			break
		}
	}
	if err = errors.Join(err, z.Close()); err != nil {
		_ = tmp.Close()
		return err
	}
	return nil
}

// gitFile reads a file of a commit, or a whole folder as a zip file.
func (m *WorkspaceManager) gitFile(ctx context.Context, dir, commit, name string) (data []byte, folder bool, err error) {
	out, err := m.gitCmd(ctx, dir, "--literal-pathspecs", "ls-tree", "-r", "-l", "-z", commit, "--", name)
	if err != nil {
		return nil, false, err
	}
	total, entries := int64(0), parseNullSeparated(out)
	for _, e := range entries { // "<mode> blob <object> <size>\t<path>"
		meta, p, _ := strings.Cut(e, "\t")
		folder = folder || p != name
		if fields := strings.Fields(meta); len(fields) == 4 {
			size, _ := strconv.ParseInt(fields[3], 10, 64)
			total += size
		}
	}
	if len(entries) == 0 {
		return nil, false, errNoCopy
	}
	if total > maxGitFile {
		return nil, false, codedErr(ErrControlConflict, "too_large", "This version is too large to open here. It is in Git.", nil)
	}
	if folder {
		data, err = m.gitCmd(ctx, dir, "archive", "--format=zip", commit, "--", name)
		return data, true, err
	}
	data, err = m.gitCmd(ctx, dir, "cat-file", "blob", commit+":"+name)
	return data, false, err
}

// recheckContract makes the finished steps that name a contract compare their
// inputs again. Call it after the contract got a new version. A step that runs
// now is compared when it ends.
func (t *Task) recheckContract(name string, now time.Time) {
	for _, n := range slices.Clone(t.Plan.Nodes) {
		if slices.ContainsFunc(n.Contracts, func(c string) bool { return strings.EqualFold(c, name) }) {
			t.recheckStep(n.ID, now)
		}
	}
}

// newVersion puts a in place of the current version of the same output. It
// reports false when the content did not change.
func (t *Task) newVersion(a *Artifact, now time.Time) bool {
	last := -1
	for i, old := range t.Artifacts {
		same := strings.EqualFold(old.Name, a.Name) && old.Kind != KindOriginal &&
			(old.ProducerNode == a.ProducerNode || old.Kind == KindContract && a.Kind == KindContract)
		if !same {
			continue
		}
		a.Version = max(a.Version, old.Version)
		if old.SupersededBy == "" {
			last = i
		}
	}
	if last >= 0 {
		old := &t.Artifacts[last]
		if a.Digest != "" && old.Digest == a.Digest && old.Valid {
			*a = *old
			return false
		}
		old.Valid, old.SupersededBy = false, a.ID
		if old.InvalidatedAt == nil {
			old.InvalidatedAt = &now
		}
	}
	a.Version++
	a.TaskID, a.ScopeKey, a.Valid, a.CreatedAt = t.ID, t.Scope.Key(), true, now
	a.SupersededBy, a.InvalidatedAt = "", nil
	t.Artifacts = append(t.Artifacts, *a)
	return true
}

// recordArtifact adds a version that someone reports for a Project task. Only
// the steps that use it are checked again.
func (s *Service) recordArtifact(ctx context.Context, t *Task, a Artifact, stages []Stage, now time.Time) (Artifact, bool) {
	// Lana sets the identity and the checks itself.
	a.ID, a.Version, a.Digest, a.Validation = newID("art"), 0, "", ArtifactReported
	a.Summary = RedactSensitive(a.Summary)
	if a.Path != "" && filepath.IsLocal(filepath.FromSlash(a.Path)) && s.workspace.plainFolder(ctx, t.Workspace) {
		if digest, err := fileDigest(t.Workspace, a.Path); err == nil && s.evidence.keepVersion(t.ID, t.Workspace, a.Path, digest) == nil {
			a.Digest, a.Validation = digest, ArtifactVerified
			if err := s.evidence.ownFile(*t, a); err != nil {
				s.logger.Warn("Could not record the files of a folder", "task", t.ID, "error", err)
			}
		}
	} else if a.Path == "" && a.CandidateRef == "" && strings.TrimSpace(a.Summary) != "" {
		a.Digest = textDigest(a.Summary)
	}
	first := !slices.ContainsFunc(t.Artifacts, func(old Artifact) bool {
		return strings.EqualFold(old.Name, a.Name) && old.ProducerNode == a.ProducerNode
	})
	if !t.newVersion(&a, now) || t.State.IsTerminal() {
		return a, false // Nothing changed, or the finished steps keep their result.
	}
	t.forbidSwapped(a)
	producer := findNodeIndex(t.Plan.Nodes, a.ProducerNode)
	switch {
	case a.Kind == KindContract:
		t.recheckContract(a.Name, now)
	case producer >= 0:
		n := &t.Plan.Nodes[producer]
		n.CandidateRef, n.OutputDigest = cmp.Or(a.CandidateRef, n.CandidateRef), "" // The whole result is unknown now.
		InvalidateEvidenceForNode(t, a.ProducerNode, now)
		for i := range t.Decisions {
			if d := &t.Decisions[i]; d.Status == "pending" && d.Kind == "gate_approval" && d.NodeID == n.ID {
				d.CandidateRef = n.CandidateRef // The owner now approves this version.
			}
		}
	default:
		for _, e := range slices.Clone(t.Plan.Edges) {
			if e.Kind == EdgeInput && strings.EqualFold(e.ArtifactName, a.Name) {
				t.recheckStep(e.To, now)
			}
		}
	}
	for i := range t.Decisions {
		// An approval of a step ends with that step above. The rest is about the
		// whole result.
		if d := &t.Decisions[i]; !first && d.Status == "resolved" && (d.Kind == "publish_approval" || d.Kind == "gate_approval" && d.NodeID == "") {
			d.Status = "invalidated"
		}
	}
	t.goOnWithRecheck(stages)
	return a, true
}

// goOnWithRecheck drops the questions about steps that compare their inputs
// again, and lets the task run when no other question is open.
func (t *Task) goOnWithRecheck(stages []Stage) {
	t.dropStepQuestions(func(id string) bool {
		i := findNodeIndex(t.Plan.Nodes, id)
		return i >= 0 && t.Plan.Nodes[i].Recheck && t.Plan.Nodes[i].State == NodePending
	})
	if t.State == TaskNeedsInput && !slices.ContainsFunc(t.Decisions, Decision.open) {
		t.State, t.Reason, t.ReturnStageID = TaskQueued, "", ""
		t.StageID = findStageByKind(stages, StageInProgress, StageInProgress)
	}
}

// canRestore reports whether an earlier version can become the current one.
func (s *Service) canRestore(t Task) bool {
	folder := t.project() && s.evidence.hasFolder(t.ID)
	return t.project() && slices.ContainsFunc(t.Artifacts, func(a Artifact) bool {
		if a.SupersededBy == "" && a.Kind != KindOriginal {
			return false
		}
		if a.Path == "" || !folder {
			return a.Path == "" && a.Kind == KindContract && t.State != TaskDone
		}
		files := s.evidence.versionFiles(t.ID, a)
		for _, digest := range files {
			if !s.evidence.hasCopy(t.ID, digest) {
				return false
			}
		}
		return len(files) > 0
	})
}

// restoreArtifact makes the content of an earlier version the newest version.
// The history stays, and a file that the owner changed is never overwritten.
func (s *Service) restoreArtifact(ctx context.Context, t *Task, id string, stages []Stage, now time.Time) (restored Artifact, dispatch bool, err error) {
	i := slices.IndexFunc(t.Artifacts, func(a Artifact) bool { return a.ID == id })
	if i < 0 {
		return Artifact{}, false, codedErr(ErrNotFound, "version_not_found", "This version does not exist.", nil)
	}
	if t.State == TaskCanceled || t.State == TaskCanceling {
		return Artifact{}, false, codedErr(ErrControlConflict, "task_canceled", "A canceled task cannot change.", nil)
	}
	a := t.Artifacts[i]
	es := &s.evidence
	if a.Path == "" && a.Kind != KindContract {
		return Artifact{}, false, codedErr(ErrControlConflict, "no_file", "This version has no file to restore.", nil)
	}
	if a.Path != "" {
		if !s.workspace.plainFolder(ctx, t.Workspace) {
			return Artifact{}, false, codedErr(ErrControlConflict, "kept_in_git", "Git keeps the versions of this project. Download this version, or ask for a follow-up.", nil)
		}
		if slices.ContainsFunc(t.Attempts, func(at Attempt) bool { return at.State == "running" || at.State == "queued" }) {
			return Artifact{}, false, codedErr(ErrControlConflict, "step_running", "A step works in this folder now. Restore the version when it has finished.", nil)
		}
	}
	files := map[string]string{}
	if a.Path != "" {
		files = es.versionFiles(t.ID, a)
		known := es.fileVersions(*t)
		var edited []string
		for name, digest := range files {
			if !es.hasCopy(t.ID, digest) {
				return Artifact{}, false, errNoCopy
			}
			if have, err := es.fileDigestCached(t.Workspace, name); err == nil && !knows(known[name], have) {
				edited = append(edited, name)
			} else if err != nil && !os.IsNotExist(err) {
				return Artifact{}, false, err
			}
		}
		if slices.Sort(edited); len(edited) > 0 || len(files) == 0 {
			return Artifact{}, false, codedErr(ErrControlConflict, "file_changed", "These files changed after the task made them, so Lana does not overwrite them: "+fileList(edited)+".", map[string]any{"files": edited})
		}
	}
	made := a.AttemptID
	if a.Kind == KindOriginal {
		// It becomes a version of the output that replaced it.
		for _, o := range t.Artifacts {
			if o.Kind != KindOriginal && o.Path == a.Path && o.SupersededBy == "" {
				a.Name, a.Kind, a.ProducerNode = o.Name, o.Kind, o.ProducerNode
			}
		}
		if a.Kind == KindOriginal {
			a.Kind = "file"
		}
	}
	a.ID, a.Metadata, a.Version = newID("art"), map[string]any{"restored_from": id}, 0
	if !t.newVersion(&a, now) {
		return Artifact{}, false, codedErr(ErrControlConflict, "already_current", "This is already the current version.", nil)
	}
	for name, digest := range files {
		if err := es.putFile(t.ID, digest, t.Workspace, name); err != nil {
			return Artifact{}, false, err // The task is not saved, and a second try goes on.
		}
	}
	if len(files) > 0 {
		es.filesMu.Lock()
		f := es.loadFolder(t.ID)
		for name, digest := range files {
			f.Made[name] = madeFile{digest, a.ProducerNode}
		}
		err = es.saveFolder(t.ID, f)
		es.filesMu.Unlock()
		if err != nil {
			return Artifact{}, false, err
		}
	}
	if t.State == TaskDone {
		return a, false, nil // Its steps and its outcome stay.
	}
	t.forbidSwapped(a)
	if a.Kind == KindContract {
		t.recheckContract(a.Name, now)
		t.goOnWithRecheck(stages)
		return a, t.State.IsActive(), nil
	}
	p := findNodeIndex(t.Plan.Nodes, a.ProducerNode)
	if p < 0 {
		return a, false, nil
	}
	n := &t.Plan.Nodes[p]
	affected := append(InvalidateEvidenceForNode(t, n.ID, now), n.ID)
	t.dropStepQuestions(func(node string) bool { return slices.Contains(affected, node) })
	n.OutputDigest = textDigest("restored " + a.Digest)
	if at := findTargetAttempt(t.Attempts, made, n.ID); made != "" && at >= 0 && t.sameOutputs(n.ID, t.Attempts[at]) {
		t.passAgain(n, &t.Attempts[at]) // The checks of that try hold again.
	} else if slices.ContainsFunc(n.Checks, func(g StageGate) bool { return g.Required }) {
		t.reworkStep(n, fmt.Sprintf("The owner restored an earlier version of %s. Keep that file as it is and bring your other outputs in line with it.", a.Name), now)
	} else {
		n.State, n.Reason = NodePassed, ""
	}
	t.State, t.Reason, t.ReturnStageID = TaskQueued, "", ""
	t.StageID = findStageByKind(stages, StageInProgress, StageInProgress)
	return a, true, nil
}

// sameOutputs reports whether the current outputs of a step are exactly those
// of one of its tries.
func (t *Task) sameOutputs(node string, att Attempt) bool {
	if att.ID == "" || att.Result == nil || att.State != "completed" {
		return false
	}
	for _, a := range t.Artifacts {
		if a.ProducerNode != node || a.SupersededBy != "" || a.Kind == KindOriginal {
			continue
		}
		if a.Digest == "" || !slices.ContainsFunc(att.Result.Outputs, func(o StepOutput) bool { return o.Name == a.Name && o.Digest == a.Digest }) {
			return false
		}
	}
	return true
}
