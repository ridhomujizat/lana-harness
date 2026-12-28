package orchestration

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// maxStepOutputs bounds what one step can claim.
const maxStepOutputs = 40

const resultInstructions = "\n\nEnd your report with one short fenced lana-result JSON object: " +
	`{"outcome":"done|failed|invalid_input","summary":"one or two sentences","delivered":[],"left_out":[],"added":[],"outputs":[{"name":"","path":"relative path","kind":""}],"checks":[{"name":"","status":"passed|failed|not_run","detail":""}]}` +
	". Name in delivered the files, functions and formats that the next agent needs, give a reason for each left_out, and list work beyond the request in added. Leave out what does not apply. Lana checks that every path in outputs exists." +
	` When an input of another step is missing or wrong, do not repair it and do not work around it: stop with outcome "invalid_input" and add "input_problem":{"name":"the input","version":1,"reason":"what is wrong","evidence":"file or line that shows it"}. Lana sends it to the step that made it.` +
	` When you could not finish, use outcome "failed" with "error_code" and "reason".` +
	` When you found out something that later tasks of this project need and that the files do not say, add "learned":[{"topic":"short name","statement":"","kind":"decision|state","source":"file or command"}]. Never put secrets, client data or progress there.`

// parseStepResult reads the lana-result block of a worker. Reports of older
// adapters have none, or one without an outcome.
func parseStepResult(message string) (StepResult, bool) {
	block := strings.TrimSpace(lastFencedBlock(message, "lana-result"))
	var r StepResult
	if block == "" || json.Unmarshal([]byte(block), &r) != nil {
		return StepResult{}, false
	}
	clean := func(s string, limit int) string { return capRunes(strings.TrimSpace(RedactSensitive(s)), limit) }
	r.Outcome = strings.ToLower(strings.TrimSpace(r.Outcome))
	switch r.Outcome {
	case OutcomeDone, OutcomeFailed, OutcomeInvalidInput:
	default:
		return StepResult{}, false
	}
	r.Summary, r.Reason = clean(r.Summary, 1000), clean(r.Reason, 2000)
	r.ErrorCode = clean(strings.ToLower(strings.ReplaceAll(r.ErrorCode, " ", "_")), 60)
	r.Outputs = r.Outputs[:min(len(r.Outputs), maxStepOutputs)]
	for i := range r.Outputs {
		o := &r.Outputs[i]
		o.Name, o.Path, o.URL = clean(o.Name, 200), strings.TrimSpace(o.Path), clean(o.URL, 1000)
		o.Kind, o.Note, o.Digest = clean(o.Kind, 40), clean(o.Note, 500), ""
		if o.Name == "" {
			o.Name = o.Path
		}
	}
	r.Outputs = slices.DeleteFunc(r.Outputs, func(o StepOutput) bool { return o.Name == "" })
	r.Checks = r.Checks[:min(len(r.Checks), maxStepOutputs)]
	for i := range r.Checks {
		r.Checks[i].Name, r.Checks[i].Detail = clean(r.Checks[i].Name, 200), clean(r.Checks[i].Detail, 500)
	}
	r.Learned = r.Learned[:min(len(r.Learned), 5)]
	for i := range r.Learned {
		l := &r.Learned[i]
		l.Topic, l.Statement = clean(l.Topic, 120), clean(l.Statement, 1000)
		l.Kind, l.Source = clean(l.Kind, 20), clean(l.Source, 300)
	}
	if p := r.InputProblem; p != nil {
		p.Name, p.Reason, p.Evidence = clean(p.Name, 200), clean(p.Reason, 2000), clean(p.Evidence, 1000)
	}
	if r.Outcome == OutcomeInvalidInput && (r.InputProblem == nil || r.InputProblem.Reason == "") {
		r.InputProblem = &InputProblem{Name: r.InputProblem.name(), Reason: firstNonEmpty(r.Reason, r.Summary, "The worker gave no reason.")}
	}
	r.Progress = nil // A finished step has no progress.
	return r, true
}

func (p *InputProblem) name() string {
	if p == nil {
		return ""
	}
	return p.Name
}

func firstNonEmpty(list ...string) string {
	for _, s := range list {
		if s != "" {
			return s
		}
	}
	return ""
}

// looksLikePath tells an expected output such as docs/plan.md from a name such
// as "API contract".
func looksLikePath(name string) bool {
	return fileName.MatchString(name)
}

var fileName = regexp.MustCompile(`^[^\s*?:/][^\s*?:]*\.[A-Za-z][A-Za-z0-9]{0,7}$`)

// checkStepResult reads the structured result of a finished work step and checks
// the claimed files, so that a claim alone never counts as a delivered output.
func (s *Service) checkStepResult(ctx context.Context, status *ExecutionStatus, node PlanNode, alloc WorktreeAllocation, workDir string) {
	status.checked = true
	r, structured := parseStepResult(status.Summary)
	if structured && r.Outcome == OutcomeFailed {
		status.State, status.Result = "failed", &r
		status.Error = firstNonEmpty(r.Reason, r.Summary, "The worker could not finish the step.")
		status.Code = firstNonEmpty(r.ErrorCode, CodeWorkerFailed)
		return
	}
	if structured && r.Outcome == OutcomeInvalidInput {
		status.Result = &r
		return
	}
	var missing []string
	claimed := map[string]bool{}
	for i := range r.Outputs {
		o := &r.Outputs[i]
		claimed[strings.ToLower(o.Name)], claimed[strings.ToLower(o.Path)] = true, true
		if o.Path == "" || workDir == "" {
			continue
		}
		rel := o.Path
		if filepath.IsAbs(rel) {
			if inside, err := filepath.Rel(workDir, rel); err == nil {
				rel = inside
			}
		}
		o.Path = filepath.ToSlash(filepath.Clean(rel))
		digest, err := fileDigest(workDir, o.Path)
		if err != nil {
			missing = append(missing, o.Path)
			continue
		}
		o.Digest = digest
	}
	for _, name := range node.ExpectedOutputs {
		if claimed[strings.ToLower(name)] || workDir == "" || !looksLikePath(name) {
			continue
		}
		digest, err := fileDigest(workDir, name)
		if err != nil {
			missing = append(missing, name)
			continue
		}
		r.Outputs = append(r.Outputs, StepOutput{Name: name, Path: name, Digest: digest})
	}
	if structured && len(missing) == 0 {
		for _, name := range node.ExpectedOutputs {
			if _, given := status.Outputs[name]; !given && !claimed[strings.ToLower(name)] && !looksLikePath(name) {
				missing = append(missing, name)
			}
		}
	}
	if structured || len(r.Outputs) > 0 {
		r.Outcome = OutcomeDone
		status.Result = &r
	}
	if len(missing) > 0 {
		status.State, status.Code = "failed", CodeOutputMissing
		status.Error = "the step did not deliver: " + strings.Join(missing, ", ")
		return
	}
	status.digest = s.outputDigest(ctx, *status, alloc, workDir)
}

// outputDigest identifies the content that a step left behind. It is empty when
// that content is unknown.
func (s *Service) outputDigest(ctx context.Context, status ExecutionStatus, alloc WorktreeAllocation, workDir string) string {
	if alloc.IsGit && workDir != "" && s.workspace != nil {
		if sha := s.workspace.CommitRef(ctx, workDir, status.CandidateRef); sha != "" {
			if out, err := s.workspace.gitCmd(ctx, workDir, "rev-parse", sha+"^{tree}"); err == nil {
				return "tree:" + strings.TrimSpace(string(out))
			}
		}
		return ""
	}
	h, known := sha256.New(), false
	add := func(name, digest string) {
		known = true
		_, _ = fmt.Fprintf(h, "%s\x00%s\n", name, digest)
	}
	if status.Result != nil {
		for _, o := range status.Result.Outputs {
			if o.Digest == "" {
				return ""
			}
			add(o.Name, o.Digest)
		}
	}
	if workDir == "" && status.CandidateRef != "" {
		add("candidate", status.CandidateRef) // The tool names its own result.
	}
	if workDir != "" {
		for _, f := range status.ChangedFiles {
			d, err := fileDigest(workDir, f)
			if err != nil {
				d = "deleted"
			}
			add(f, d)
		}
	}
	if !known {
		if strings.TrimSpace(status.Summary) == "" {
			return ""
		}
		return textDigest(status.Summary) // The report is the result.
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

func textDigest(s string) string { return bytesDigest([]byte(strings.TrimSpace(s))) }

func bytesDigest(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

var errOutsideFolder = errors.New("the path is outside the work folder")

// fileDigest hashes a file or folder inside dir. Links that leave dir are refused.
func fileDigest(dir, name string) (string, error) {
	if !filepath.IsLocal(filepath.FromSlash(name)) {
		return "", errOutsideFolder
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()
	name = filepath.FromSlash(name)
	st, err := root.Stat(name)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	one := func(p string) error {
		f, err := root.Open(p)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		_, err = io.Copy(h, f)
		return err
	}
	if !st.IsDir() {
		if err := one(name); err != nil {
			return "", err
		}
		return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
	}
	files := 0
	err = fs.WalkDir(root.FS(), filepath.ToSlash(name), func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		files++
		_, _ = fmt.Fprintf(h, "\x00%s\x00", p)
		return one(filepath.FromSlash(p))
	})
	if err != nil {
		return "", err
	}
	if files == 0 {
		return "", errors.New("the folder is empty")
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

// errorCode gives a failure without a code a stable one.
func errorCode(status ExecutionStatus, now time.Time) string {
	text := strings.ToLower(status.Error)
	quota, _ := quotaReached(status.Error, now)
	switch {
	case status.Code != "":
		return status.Code
	case status.State == "completed":
		return ""
	case status.State == "uncertain":
		return CodeUncertain
	case status.Error == restartInterruption:
		return CodeInterrupted
	case quota:
		return CodeQuotaExhausted
	case strings.HasPrefix(text, "out-of-scope edits"):
		return CodeOutOfScope
	case strings.HasPrefix(text, "verification check"):
		return CodeVerificationFailed
	case strings.Contains(text, "deadline exceeded") || strings.Contains(text, "timed out") || strings.Contains(text, "timeout"):
		return CodeTimeout
	case strings.Contains(text, "connection refused") || strings.Contains(text, "connection reset") || strings.Contains(text, "is offline") || strings.Contains(text, "no such host") || strings.Contains(text, "unexpected eof"):
		return CodeConnectionLost
	}
	return CodeWorkerFailed
}

// recordOutputs saves the outputs of a passed step as versions. The same content
// keeps its version, and new content replaces the earlier one.
func (t *Task) recordOutputs(n *PlanNode, att *Attempt, status ExecutionStatus, now time.Time) {
	n.OutputDigest = status.digest
	add := func(a Artifact) {
		a.TaskID, a.ScopeKey, a.ProducerNode, a.AttemptID = t.ID, t.Scope.Key(), n.ID, att.ID
		a.CandidateRef, a.CreatedAt, a.Version, a.Valid = status.CandidateRef, now, 1, true
		a.ID = newID("art")
		last := -1
		for i := range t.Artifacts {
			if o := t.Artifacts[i]; o.ProducerNode == n.ID && o.Name == a.Name && o.SupersededBy == "" {
				last = i
			}
		}
		if last >= 0 {
			old := &t.Artifacts[last]
			if a.Digest != "" && old.Digest == a.Digest {
				old.Valid, old.InvalidatedAt = true, nil
				old.AttemptID, old.CandidateRef, old.Path = a.AttemptID, a.CandidateRef, a.Path
				return
			}
			a.Version = old.Version + 1
			old.Valid, old.SupersededBy = false, a.ID
			if old.InvalidatedAt == nil {
				old.InvalidatedAt = &now
			}
		}
		t.Artifacts = append(t.Artifacts, a)
	}
	done := map[string]bool{}
	if status.Result != nil {
		for _, o := range status.Result.Outputs {
			a := Artifact{Name: o.Name, Kind: firstNonEmpty(o.Kind, "output"), Path: firstNonEmpty(o.Path, o.URL), Summary: o.Note, Digest: o.Digest, Validation: ArtifactReported}
			if o.Digest != "" {
				a.Validation = ArtifactVerified
			}
			if a.Summary == "" {
				a.Summary = capRunes(firstNonEmpty(status.Result.Summary, att.Summary), 1000)
			}
			done[strings.ToLower(o.Name)], done[strings.ToLower(o.Path)] = true, true
			add(a)
		}
	}
	for _, name := range n.ExpectedOutputs {
		if done[strings.ToLower(name)] {
			continue
		}
		val := att.Summary
		if v, ok := status.Outputs[name]; ok {
			val = fmt.Sprint(v)
		}
		if strings.TrimSpace(val) != "" {
			val = RedactSensitive(val)
			add(Artifact{Name: name, Kind: "output", Summary: val, Digest: textDigest(val), Validation: ArtifactReported})
		}
	}
}
