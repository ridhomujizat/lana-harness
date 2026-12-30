package orchestration

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// candidateDiff is the title of the diff that Lana records for each step.
const candidateDiff = "Candidate diff"

func (es *evidenceStore) cleanup(id string) {
	if p := es.path("attempts", id); p != "" {
		_ = os.RemoveAll(p)
	}
}

func (es *evidenceStore) cleanupAttempt(task, id string) {
	es.cleanup(id)
	dir := es.path("evidence", task)
	if dir == "" || !safeComponent(id) {
		return
	}
	prefix := ".pending-" + id + "-"
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), prefix) {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
}

func (es *evidenceStore) pending(id string) (ExecutionStatus, bool) {
	var st ExecutionStatus
	p := es.path("attempts", id)
	if p == "" {
		return st, false
	}
	data, err := os.ReadFile(filepath.Join(p, "result.json"))
	return st, err == nil && json.Unmarshal(data, &st) == nil
}

func (s *Service) collectLocalEvidence(ctx context.Context, scope Scope, task, att, node string, st *ExecutionStatus, work, workspace string) context.Context {
	if st.State != "completed" && st.State != "failed" {
		return ctx
	}
	es := &s.evidence
	if st.collected != nil {
		return es.gitContext(ctx, task) // It came from another laptop.
	}
	dir := es.path("attempts", att)
	if err := privateDir(dir); err != nil {
		st.State = "failed"
		st.Error = err.Error()
		return ctx
	}
	// Save the executor result before opening the first file. Reconciliation
	// can replay collection even after the executor process has disappeared.
	if err := writeEvidenceJSON(filepath.Join(dir, "result.json"), st); err != nil {
		st.State = "failed"
		st.Error = err.Error()
		return ctx
	}
	b := es.batch(scope, task, node, att)
	st.collected = b
	b.collect(st.Evidence, work, workspace)
	inputs := append(st.Evidence, es.reports(att)...)
	if err := es.excludeInputs(task, att, inputs, work, workspace); err != nil {
		st.State = "failed"
		st.Error = err.Error()
	}
	return es.gitContext(ctx, task)
}

func (b *evidenceBatch) runtime(title, text string) {
	if text != "" {
		b.record(title, "text", "runtime", strings.NewReader(text), "")
	}
}
func (b *evidenceBatch) diff(m *WorkspaceManager, ctx context.Context, kind, work, base, start string) {
	if m == nil {
		return
	}
	if kind == "review" || kind == "check" {
		changed, err := m.ChangedFiles(ctx, work, start)
		if err != nil || len(changed) == 0 {
			return
		}
		base = start
	}
	b.runtime(candidateDiff, m.UnifiedDiff(ctx, work, base, 1<<20))
}

// Keep reported workspace paths out of all subsequent Git operations,
// including a separate owner commit after the task has finished.
type evidencePathsKey struct{}

func (es *evidenceStore) excludeInputs(task, att string, inputs []EvidenceInput, roots ...string) error {
	var paths []string
	for _, in := range inputs {
		if in.Path == "" {
			continue
		}
		for _, root := range roots {
			if root == "" {
				continue
			}
			p := in.Path
			if !filepath.IsAbs(p) {
				p = filepath.Join(root, p)
			}
			root, _ = filepath.EvalSymlinks(root)
			resolved, err := filepath.EvalSymlinks(p)
			if err == nil && contained(root, resolved) && resolved != root {
				if info, err := os.Stat(resolved); err == nil && info.Mode().IsRegular() {
					paths = append(paths, resolved)
				}
			}
		}
	}
	if len(paths) == 0 {
		return nil
	}
	dir := es.path("exclusions", task)
	if err := privateDir(dir); err != nil {
		return err
	}
	return writeEvidenceJSON(filepath.Join(dir, att), paths)
}

func (es *evidenceStore) gitContext(ctx context.Context, task string) context.Context {
	dir := es.path("exclusions", task)
	entries, _ := os.ReadDir(dir)
	paths := map[string]bool{}
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		var list []string
		if err == nil && json.Unmarshal(data, &list) == nil {
			for _, p := range list {
				paths[p] = true
			}
		}
	}
	return context.WithValue(ctx, evidencePathsKey{}, paths)
}
func evidenceExcluded(ctx context.Context, p string) bool {
	paths, _ := ctx.Value(evidencePathsKey{}).(map[string]bool)
	resolved, _ := filepath.EvalSymlinks(p)
	return paths[resolved]
}

func evidencePathspec(ctx context.Context, dir string) []string {
	paths, _ := ctx.Value(evidencePathsKey{}).(map[string]bool)
	if len(paths) == 0 {
		return nil
	}
	root, _ := filepath.EvalSymlinks(dir)
	var spec []string
	for path := range paths {
		if contained(root, path) {
			rel, _ := filepath.Rel(root, path)
			if len(spec) == 0 {
				spec = []string{"--", "."}
			}
			spec = append(spec, ":(exclude,literal)"+rel)
		}
	}
	return spec
}
func (m *WorkspaceManager) commitWithoutEvidence(ctx context.Context, dir, msg string) (string, bool, error) {
	spec := evidencePathspec(ctx, dir)
	if len(spec) == 0 {
		return "", false, nil
	}
	// Stage tracked files first so tracked files inside cache folders still
	// commit, then add new files while skipping evidence paths and caches.
	if _, err := m.gitCmd(ctx, dir, append([]string{"add", "--sparse", "-u"}, spec...)...); err != nil {
		return "", true, err
	}
	addSpec := append(append([]string{}, spec...), codingToolArtifactExcludes()...)
	if _, err := m.gitCmd(ctx, dir, append([]string{"add", "--sparse", "-A"}, addSpec...)...); err != nil {
		return "", true, err
	}
	staged, err := m.gitCmd(ctx, dir, append([]string{"diff", "--cached", "--name-only"}, spec...)...)
	if err != nil {
		return "", true, err
	}
	if len(strings.TrimSpace(string(staged))) == 0 {
		return m.CommitSHA(ctx, dir), true, nil
	}
	_, err = m.gitCmd(ctx, dir, append([]string{"-c", "commit.gpgsign=false", "commit", "--only", "-m", msg}, spec...)...)
	return m.CommitSHA(ctx, dir), true, err
}

// An already running pane receives its assignment through the tool response.
func (s *Service) addPaneEvidenceInstructions(t *Task) {
	t.Plan.Nodes = append([]PlanNode(nil), t.Plan.Nodes...)
	for i, n := range t.Plan.Nodes {
		if !n.AdoptedCallerSession {
			continue
		}
		dir := ""
		for _, a := range t.Attempts {
			if a.NodeID == n.ID && a.State == "running" {
				dir = s.evidence.inbox(a.ID)
			}
		}
		if dir == "" {
			dir = "(pending assignment; report workspace paths instead)"
		}
		t.Plan.Nodes[i].Instructions += "\n" + evidenceInstructions(*t, n.ID, dir, false)
	}
}
