package orchestration

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// A project folder can hold many repositories without being one itself
// (REQ-OR-46). Lana then keeps a small repository of its own next to the task
// worktrees. Each commit there is a snapshot: the committed files of every
// repository, one folder each. A step works in a worktree of that repository,
// so its candidate, checks and review work as in a single repository, and the
// owner's repositories stay untouched until the result is added to them.

// rootFiles are the files of the project folder itself that a step also gets.
// Others may hold passwords, so they stay out.
var rootFiles = []string{"AGENTS.md", "CLAUDE.md", "GEMINI.md", "Makefile", "README.md", "flake.lock", "flake.nix", "justfile"}

// ResultRepo is the part of a result that belongs to one repository of the
// project folder. Repo is empty for files outside every repository.
type ResultRepo struct {
	Repo   string   `json:"repo"`
	Branch string   `json:"branch,omitempty"`
	Remote bool     `json:"remote,omitempty"`
	Files  []string `json:"files"`
	Ref    string   `json:"ref,omitempty"`  // commit that added this part
	From   string   `json:"from,omitempty"` // Lana's snapshot before that
}

func (r ResultRepo) label() string {
	switch {
	case r.Repo == "":
		return "the project folder"
	case r.Branch == "":
		return r.Repo
	}
	return r.Repo + " (" + r.Branch + ")"
}

type rootRepo struct{ name, dir, head, tree string }

func rootStore(root string) string {
	root = filepath.Clean(root)
	return filepath.Join(filepath.Dir(root), ".lana-worktrees", filepath.Base(root), "repos.git")
}

// isRoot reports whether dir holds repositories and is outside any itself.
func (m *WorkspaceManager) isRoot(ctx context.Context, dir string) bool {
	return len(m.rootNames(ctx, dir)) > 0
}

func (m *WorkspaceManager) rootNames(ctx context.Context, dir string) []string {
	names, _ := m.roots(ctx, dir)
	return names
}

// store returns the folder whose Git data holds the candidates of a project.
func (m *WorkspaceManager) store(ctx context.Context, dir string) string {
	if m.isRoot(ctx, dir) {
		return rootStore(dir)
	}
	return dir
}

// snapshotRoot records the committed files of every repository in root as the
// newest commit of Lana's own repository, and returns that commit.
func (m *WorkspaceManager) snapshotRoot(ctx context.Context, root string) (commit string, repos []rootRepo, err error) {
	m.rootMu.Lock()
	defer m.rootMu.Unlock()
	names, err := m.roots(ctx, root)
	if err != nil {
		return "", nil, err
	}
	if len(names) == 0 {
		return "", nil, fmt.Errorf("%s holds no Git repository", root)
	}
	store := rootStore(root)
	if _, err := os.Stat(filepath.Join(store, "HEAD")); err != nil {
		if err := os.MkdirAll(store, 0o755); err != nil {
			return "", nil, err
		}
		if _, err := m.gitCmd(ctx, store, "init", "--quiet", "--bare", "--initial-branch=main"); err != nil {
			return "", nil, err
		}
		if _, err := m.gitCmd(ctx, store, "config", "gc.auto", "0"); err != nil {
			return "", nil, err
		}
	}
	var entries, objects strings.Builder
	for _, name := range names {
		dir := filepath.Join(root, name)
		out, err := m.gitCmd(ctx, dir, "rev-parse", "--path-format=absolute", "HEAD^{commit}", "HEAD^{tree}", "--git-path", "objects")
		if gitBusy(err) {
			return "", nil, err
		}
		if err != nil {
			continue // A repository without a commit has nothing to work on yet.
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		if len(lines) != 3 {
			return "", nil, fmt.Errorf("unexpected answer of git rev-parse in %s", dir)
		}
		repos = append(repos, rootRepo{name: name, dir: dir, head: lines[0], tree: lines[1]})
		fmt.Fprintf(&entries, "040000 tree %s\t%s\x00", lines[1], name)
		objects.WriteString(lines[2] + "\n")
	}
	if len(repos) == 0 {
		return "", nil, fmt.Errorf("no repository in %s has a commit", root)
	}
	// Git reads the objects of the repositories in place; nothing is copied.
	if err := os.WriteFile(filepath.Join(store, "objects", "info", "alternates"), []byte(objects.String()), 0o644); err != nil {
		return "", nil, err
	}
	for _, name := range rootFiles {
		path := filepath.Join(root, name)
		if st, err := os.Lstat(path); err != nil || !st.Mode().IsRegular() {
			continue
		}
		out, err := m.gitCmd(ctx, store, "hash-object", "-w", "--no-filters", "--", path)
		if err != nil {
			return "", nil, err
		}
		fmt.Fprintf(&entries, "100644 blob %s\t%s\x00", strings.TrimSpace(string(out)), name)
	}
	out, err := m.gitRun(ctx, store, []byte(entries.String()), nil, "mktree", "-z")
	if err != nil {
		return "", nil, err
	}
	tree := strings.TrimSpace(string(out))
	last := m.CommitRef(ctx, store, "refs/heads/main")
	if last != "" && m.objectName(ctx, store, last+"^{tree}") == tree {
		return last, repos, nil
	}
	var parents []string
	if last != "" {
		parents = []string{last}
	}
	if commit, err = m.commitTree(ctx, store, tree, "Snapshot of "+root, parents...); err != nil {
		return "", nil, err
	}
	_, err = m.gitCmd(ctx, store, "update-ref", "refs/heads/main", commit)
	return commit, repos, err
}

type rootReposKey struct{}

// withRepos limits a step's worktree to the named repositories. No name means
// all of them.
func withRepos(ctx context.Context, names []string) context.Context {
	return context.WithValue(ctx, rootReposKey{}, names)
}

// stepRepos names the repositories that a step may change, from its scope. A
// review sees those of every work step.
func (t *Task) stepRepos(n PlanNode, names []string) []string {
	steps := []PlanNode{n}
	if n.Kind != "work" {
		steps = nil
		for _, other := range t.Plan.Nodes {
			if other.Kind == "work" {
				steps = append(steps, other)
			}
		}
	}
	var chosen []string
	for _, step := range steps {
		if len(step.ScopePaths) == 0 {
			return nil
		}
		for _, p := range step.ScopePaths {
			name, _, _ := strings.Cut(filepath.ToSlash(filepath.Clean(p)), "/")
			if name == "." || strings.ContainsAny(name, "*?[") {
				return nil
			}
			if slices.Contains(names, name) && !slices.Contains(chosen, name) {
				chosen = append(chosen, name)
			}
		}
	}
	return chosen
}

// addRootWorktree checks out start in a new worktree, with only the chosen
// repositories and those that refs changed.
func (m *WorkspaceManager) addRootWorktree(ctx context.Context, store, snapshot, branch, path, start string, refs []string) error {
	chosen, _ := ctx.Value(rootReposKey{}).([]string)
	if len(chosen) == 0 {
		_, err := m.gitCmd(ctx, store, "worktree", "add", "-b", branch, path, start)
		return err
	}
	chosen = slices.Clone(chosen)
	for _, ref := range refs {
		out, err := m.gitCmd(ctx, store, "diff", "--name-only", "--no-renames", "-z", snapshot, ref)
		if err != nil {
			return err
		}
		for _, f := range parseNullSeparated(out) {
			if name, _, inside := strings.Cut(f, "/"); inside && !slices.Contains(chosen, name) {
				chosen = append(chosen, name)
			}
		}
	}
	if _, err := m.gitCmd(ctx, store, "worktree", "add", "--no-checkout", "-b", branch, path, start); err != nil {
		return err
	}
	if _, err := m.gitCmd(ctx, path, append([]string{"sparse-checkout", "set", "--cone", "--end-of-options"}, chosen...)...); err != nil {
		return err
	}
	_, err := m.gitCmd(ctx, path, "reset", "--hard", "--quiet")
	return err
}

// rootNote tells an agent how its copy of a folder with many repositories works.
func rootNote(root string, chosen, all []string) string {
	if len(chosen) == 0 {
		chosen = all
	}
	note := "The working folder holds copies of these Git repositories, each in its own folder: " + strings.Join(chosen, ", ") +
		". Change the files only. Lana commits them to each repository; do not commit, switch branches or push."
	if len(chosen) < len(all) {
		note += " You can read the project's other repositories in " + root + ", and must not change them there."
	}
	return note
}

// changedParts groups the files that differ between two snapshots by repository.
func (m *WorkspaceManager) changedParts(ctx context.Context, store, from, to string, repos []rootRepo) ([]ResultRepo, error) {
	out, err := m.gitCmd(ctx, store, "diff", "--name-only", "--no-renames", "-z", from, to)
	if err != nil {
		return nil, err
	}
	var parts []ResultRepo
	for _, f := range parseNullSeparated(out) {
		name, rest, inside := strings.Cut(f, "/")
		if !inside || !slices.ContainsFunc(repos, func(r rootRepo) bool { return r.name == name }) {
			name, rest = "", f
		}
		i := slices.IndexFunc(parts, func(p ResultRepo) bool { return p.Repo == name })
		if i < 0 {
			i = len(parts)
			parts = append(parts, ResultRepo{Repo: name})
		}
		parts[i].Files = append(parts[i].Files, rest)
	}
	for i, p := range parts {
		for _, r := range repos {
			if r.name == p.Repo {
				parts[i].Branch = m.branchName(ctx, r.dir)
				parts[i].Remote = m.hasRemote(ctx, r.dir)
			}
		}
	}
	return parts, nil
}

// deliverRoot is deliverResult for a folder with many repositories: it adds
// each part to the branch checked out in its repository, or none of them.
func (s *Service) deliverRoot(ctx context.Context, t *Task, policy GitPolicy, commands []string, events *[]Event, now time.Time) error {
	m, store := s.workspace, rootStore(t.Workspace)
	candidate, err := m.findCandidate(ctx, store, t.CandidateRef)
	if err != nil {
		return err
	}
	if candidate == "" {
		t.ResultPlace = resultOnBranch
		return nil
	}
	if t.IntegratedRef != "" {
		t.ResultPlace = resultInProject
		return nil
	}
	snapshot, repos, err := m.snapshotRoot(ctx, t.Workspace)
	if err != nil {
		return err
	}
	base, err := m.gitCmd(ctx, store, "merge-base", snapshot, candidate)
	if err != nil {
		return err
	}
	parts, err := m.changedParts(ctx, store, strings.TrimSpace(string(base)), candidate, repos)
	if err != nil {
		return err
	}
	if len(parts) == 0 {
		t.ResultPlace = resultInProject
		return nil
	}
	t.ResultRepos = parts
	answer := t.resultAnswer()
	if policy.Deliver == deliverKeep && !policy.DirectIntegrate && answer == "" || answer == "keep" {
		t.ResultPlace = resultOnBranch
		return nil
	}
	var labels, detached []string
	remote := false
	for _, p := range parts {
		labels = append(labels, p.label())
		remote = remote || p.Remote
		if p.Repo != "" && p.Branch == "" {
			detached = append(detached, p.Repo)
		}
	}
	if answer == "" && !policy.DirectIntegrate && policy.Deliver == "" && policy.pushes() && !slices.ContainsFunc(parts, func(p ResultRepo) bool {
		return p.Repo == "" || s.workspace.pushRemote(ctx, filepath.Join(t.Workspace, p.Repo)) == ""
	}) {
		t.ResultPlace = resultOnBranch // Every part goes to its remote instead, see pushResult.
		return nil
	}
	if answer == "" && !policy.DirectIntegrate && (policy.Deliver == deliverAsk || t.Autonomy == AutonomyAskFirst && !t.ownerApproved() || remote) {
		reason := "It goes into " + strings.Join(labels, ", ") + " on this laptop."
		if remote {
			reason += " Nothing is pushed."
		}
		return &resultBlock{kind: resultApproval, action: "use_result", reason: reason, choices: []string{"approve", "reject", "keep"}}
	}
	if len(detached) > 0 {
		return holdOn(strings.Join(detached, ", ") + " has no branch checked out, so the result would be lost. Check out a branch and try again.")
	}
	message := "Add the result of " + strings.TrimSpace(t.Key+" "+t.Title)
	if answer == "save" {
		combined, err := m.saveRootEdits(ctx, t.Workspace, t.CandidateWorktree, candidate, "Save my changes before "+strings.TrimSpace(t.Key+" "+t.Title), commands)
		if combined != "" && combined != candidate {
			candidate, t.CandidateRef = combined, combined
		}
		if err != nil {
			return err
		}
	}
	parts, combined, err := m.addRootResult(ctx, t.Workspace, t.CandidateWorktree, candidate, message, commands)
	if combined != "" && combined != candidate {
		t.CandidateRef = combined
	}
	if err != nil {
		return err
	}
	t.IntegratedRef = combined
	t.ResultRepos = parts
	t.ResultPlace = resultInProject
	labels = nil
	for _, p := range parts {
		labels = append(labels, p.label())
	}
	*events = append(*events, taskEvent(t.Scope, *t, "git.integrated", "system", map[string]any{"repos": labels, "candidate_ref": combined}, now))
	return nil
}

// rootCommits combines the candidate with the newest snapshot and makes the
// commit for each repository, without moving any branch.
func (m *WorkspaceManager) rootCommits(ctx context.Context, root, worktree, candidate, message string, commands []string) (parts []ResultRepo, combined string, err error) {
	store := rootStore(root)
	snapshot, repos, err := m.snapshotRoot(ctx, root)
	if err != nil {
		return nil, "", err
	}
	if !m.isAncestor(ctx, store, snapshot, candidate) {
		next, err := m.combine(ctx, worktree, candidate, snapshot, commands)
		if err != nil {
			return nil, candidate, err
		}
		candidate = next
	}
	if parts, err = m.changedParts(ctx, store, snapshot, candidate, repos); err != nil {
		return nil, candidate, err
	}
	for i := range parts {
		parts[i].From = snapshot
		for _, r := range repos {
			if r.name == parts[i].Repo {
				if parts[i].Ref, err = m.repoCommit(ctx, store, r, snapshot, candidate, message); err != nil {
					return nil, candidate, err
				}
			}
		}
	}
	return parts, candidate, nil
}

// repoCommit writes one repository's part of the candidate as a commit on top
// of that repository's own HEAD.
func (m *WorkspaceManager) repoCommit(ctx context.Context, store string, r rootRepo, snapshot, candidate, message string) (string, error) {
	want := m.objectName(ctx, store, candidate+":"+r.name)
	if want == "" {
		return "", fmt.Errorf("the result removes the whole repository %s", r.name)
	}
	patch, err := m.gitCmd(ctx, store, "diff-tree", "-r", "-p", "--binary", "--full-index", "--no-renames", "--src-prefix=a/", "--dst-prefix=b/", r.tree, want)
	if err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp("", "lana-index-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	index := []string{"GIT_INDEX_FILE=" + filepath.Join(tmp, "index")}
	if _, err := m.gitRun(ctx, r.dir, nil, index, "read-tree", r.head); err != nil {
		return "", err
	}
	if _, err := m.gitRun(ctx, r.dir, patch, index, "apply", "--cached", "--binary", "--whitespace=nowarn", "-"); err != nil {
		return "", err
	}
	out, err := m.gitRun(ctx, r.dir, nil, index, "write-tree")
	if err != nil {
		return "", err
	}
	if tree := strings.TrimSpace(string(out)); tree != want {
		return "", fmt.Errorf("the files for %s differ from the checked result", r.name)
	}
	return m.commitTree(ctx, r.dir, want, message, r.head)
}

// saveRootEdits commits the owner's own changes that stand in the way of the
// result, in each repository.
func (m *WorkspaceManager) saveRootEdits(ctx context.Context, root, worktree, candidate, message string, commands []string) (combined string, err error) {
	parts, combined, err := m.rootCommits(ctx, root, worktree, candidate, message, commands)
	if err != nil {
		return combined, err
	}
	for _, p := range parts {
		if p.Repo == "" {
			continue
		}
		dir := filepath.Join(root, p.Repo)
		files, err := m.ownerEdits(ctx, dir, p.Ref+"^1", p.Ref)
		if err != nil {
			return combined, err
		}
		if err := m.saveOwnerEdits(ctx, dir, files, message); err != nil {
			return combined, err
		}
	}
	return combined, nil
}

func (m *WorkspaceManager) addRootResult(ctx context.Context, root, worktree, candidate, message string, commands []string) (parts []ResultRepo, combined string, err error) {
	store := rootStore(root)
	if parts, combined, err = m.rootCommits(ctx, root, worktree, candidate, message, commands); err != nil || len(parts) == 0 {
		return parts, combined, err
	}
	snapshot := parts[0].From
	// Look at every repository before the first one changes.
	var edited, loose []string
	for _, p := range parts {
		if p.Repo == "" {
			loose = append(loose, m.changedLoose(ctx, store, root, snapshot, p.Files)...)
			continue
		}
		files, err := m.ownerEdits(ctx, filepath.Join(root, p.Repo), p.Ref+"^1", p.Ref)
		if err != nil {
			return nil, combined, err
		}
		for _, f := range files {
			edited = append(edited, p.Repo+"/"+f)
		}
	}
	if len(loose) > 0 {
		return nil, combined, holdOn("The result changes files outside a Git repository that you also changed: " + fileList(loose) + ". Move or rename them, then try again.")
	}
	if len(edited) > 0 {
		return nil, combined, &resultBlock{kind: gitIntegration, action: "save_owner_changes", files: edited, choices: []string{"save", "keep"},
			reason: "The result changes files that you also changed and did not commit: " + fileList(edited) + "."}
	}
	for i, p := range parts {
		if p.Repo == "" {
			err = m.writeLoose(ctx, store, root, combined, p.Files)
		} else {
			_, err = m.gitCmd(ctx, filepath.Join(root, p.Repo), "-c", "core.hooksPath=/dev/null", "merge", "--ff-only", p.Ref)
		}
		if err == nil {
			continue
		}
		for _, done := range parts[:i+1] {
			if done.Repo == "" {
				_ = m.writeLoose(ctx, store, root, snapshot, done.Files)
			} else if dir := filepath.Join(root, done.Repo); m.CommitSHA(ctx, dir) == done.Ref {
				_, _ = m.gitCmd(ctx, dir, "reset", "--keep", done.Ref+"^1")
			}
		}
		return nil, combined, fmt.Errorf("add the result to %s: %w", p.label(), err)
	}
	// The next snapshot holds the result, so work that continues it combines cleanly.
	m.rootMu.Lock()
	defer m.rootMu.Unlock()
	link, err := m.commitTree(ctx, store, combined+"^{tree}", "Added a result", snapshot, combined)
	if err == nil {
		_, err = m.gitCmd(ctx, store, "update-ref", "refs/heads/main", link)
	}
	return parts, combined, err
}

// removeRootResult takes a result out of every repository again, or out of none.
func (m *WorkspaceManager) removeRootResult(ctx context.Context, root, added string, parts []ResultRepo) error {
	store := rootStore(root)
	for _, p := range parts {
		if p.Repo == "" {
			if files := m.changedLoose(ctx, store, root, added, p.Files); len(files) > 0 {
				return codedErr(ErrControlConflict, "owner_edits_present", "You changed these files after the result was added: "+fileList(files)+".", nil)
			}
			continue
		}
		if err := m.canRemove(ctx, filepath.Join(root, p.Repo), p.Ref); err != nil {
			return fmt.Errorf("%s: %w", p.Repo, err)
		}
	}
	for _, p := range parts {
		var err error
		if p.Repo == "" {
			err = m.writeLoose(ctx, store, root, p.From, p.Files)
		} else {
			_, err = m.removeResult(ctx, filepath.Join(root, p.Repo), p.Ref)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", p.label(), err)
		}
	}
	if len(parts) == 0 {
		return nil
	}
	m.rootMu.Lock()
	defer m.rootMu.Unlock()
	_, err := m.gitCmd(ctx, store, "update-ref", "refs/heads/main", parts[0].From)
	return err
}

// changedLoose lists the files in root that differ from the ones in ref.
func (m *WorkspaceManager) changedLoose(ctx context.Context, store, root, ref string, files []string) []string {
	return slices.DeleteFunc(slices.Clone(files), func(f string) bool {
		want := m.objectName(ctx, store, ref+":"+f)
		if _, err := os.Lstat(filepath.Join(root, f)); err != nil {
			return want == ""
		}
		out, err := m.gitCmd(ctx, store, "hash-object", "--no-filters", "--", filepath.Join(root, f))
		return err == nil && strings.TrimSpace(string(out)) == want
	})
}

// writeLoose gives files in root the content they have in ref.
func (m *WorkspaceManager) writeLoose(ctx context.Context, store, root, ref string, files []string) error {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	for _, f := range files {
		out, err := m.gitCmd(ctx, store, "ls-tree", ref, "--", f)
		if err != nil {
			return err
		}
		mode, _, _ := strings.Cut(string(out), " ")
		if mode == "" {
			if err := dir.Remove(f); err != nil && !os.IsNotExist(err) {
				return err
			}
			continue
		}
		perm := os.FileMode(0o644)
		if mode == "100755" {
			perm = 0o755
		} else if mode != "100644" {
			return fmt.Errorf("%s is not a normal file", f)
		}
		data, err := m.gitCmd(ctx, store, "cat-file", "blob", ref+":"+f)
		if err != nil {
			return err
		}
		if err := dir.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			return err
		}
		if err := dir.WriteFile(f, data, perm); err != nil {
			return err
		}
	}
	return nil
}
