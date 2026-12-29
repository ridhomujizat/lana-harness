package orchestration

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// A finished task puts its result in the project folder, so Done means the
// files are there (REQ-OR-45). The agents work in their own worktrees; this
// file brings the verified commit back, asks the owner when it must not do so
// alone, and takes the result out again on Undo.

// Where the result of a Done task is.
const (
	resultInProject = "project"
	resultOnBranch  = "branch"
)

// The values of GitPolicy.Deliver. Empty decides by itself: it adds the result
// unless the task asks first or the repository has a remote.
const (
	deliverAsk  = "ask"
	deliverKeep = "keep"
)

const (
	resultApproval = "result_approval" // decision kind: may the result go in?
	gitIntegration = "git_integration" // decision kind: it could not go in

	// maxResultRepairs is how often an agent combines a result with newer
	// project files before the owner is asked.
	maxResultRepairs = 1
)

// resultBlock says why a result did not go into the project folder.
type resultBlock struct {
	kind    string // decision kind
	action  string // decision action, which the UI turns into words
	reason  string
	choices []string
	// conflict is a commit that holds the result and the project's files with
	// conflict marks. An agent can continue from it.
	conflict string
	files    []string
}

func (b *resultBlock) Error() string { return b.reason }

func blockedResult(err error) *resultBlock {
	var b *resultBlock
	if errors.As(err, &b) {
		return b
	}
	return holdOn(err.Error())
}

func holdOn(reason string) *resultBlock {
	return &resultBlock{kind: gitIntegration, action: "resolve_git_integration", reason: reason, choices: []string{"retry", "keep"}}
}

// fileList names a few files in a sentence.
func fileList(files []string) string {
	if len(files) > 5 {
		return strings.Join(files[:5], ", ") + fmt.Sprintf(" and %d more", len(files)-5)
	}
	return strings.Join(files, ", ")
}

// resultAnswer is the owner's last answer about this exact result.
func (t *Task) resultAnswer() string {
	for _, d := range slices.Backward(t.Decisions) {
		if d.Kind != resultApproval && d.Kind != gitIntegration {
			continue
		}
		if d.Status == "resolved" && d.CandidateRef == t.CandidateRef {
			return d.Resolution
		}
		return ""
	}
	return ""
}

// ownerApproved reports whether the owner's approval at the end of the board
// was about this exact result.
func (t *Task) ownerApproved() bool {
	return slices.ContainsFunc(t.Decisions, func(d Decision) bool {
		return d.Kind == "gate_approval" && d.Status == "resolved" && d.Resolution == "approve" && d.CandidateRef != "" && d.CandidateRef == t.CandidateRef
	})
}

// deliverResult puts the task's candidate into the project folder, or returns
// a resultBlock with the question for the owner. commands check a result that
// had to be combined with newer project files.
func (s *Service) deliverResult(ctx context.Context, t *Task, policy GitPolicy, commands []string, events *[]Event, now time.Time) error {
	dir := t.Workspace
	if t.CandidateBranch == "" {
		// No own branch: the agents worked in the project folder itself.
		t.ResultPlace = resultInProject
		if t.project() && s.workspace.plainFolder(ctx, dir) {
			return s.deliverFiles(t, events, now)
		}
		return nil
	}
	if repos, err := s.workspace.roots(ctx, dir); err != nil {
		return err
	} else if len(repos) > 0 {
		return s.deliverRoot(ctx, t, policy, commands, events, now)
	}
	candidate, err := s.workspace.findCandidate(ctx, dir, t.CandidateRef)
	if err != nil {
		return err
	}
	if candidate == "" { // The commit is on another laptop.
		t.ResultPlace = resultOnBranch
		return nil
	}
	answer := t.resultAnswer()
	head := s.workspace.CommitSHA(ctx, dir)
	reverted := s.workspace.isAncestor(ctx, dir, t.UndoneRef, head)
	if s.workspace.isAncestor(ctx, dir, t.IntegratedRef, head) ||
		!reverted && (s.workspace.isAncestor(ctx, dir, candidate, head) || s.workspace.holdsFiles(ctx, dir, head, candidate)) {
		t.ResultPlace = resultInProject
		return nil
	}
	if policy.Deliver == deliverKeep && !policy.DirectIntegrate && answer == "" || answer == "keep" {
		t.ResultPlace = resultOnBranch
		return nil
	}
	branch := s.workspace.branchName(ctx, dir)
	if answer == "" && !policy.DirectIntegrate {
		remote := s.workspace.hasRemote(ctx, dir)
		if remote && policy.pushes() && policy.Deliver == "" && s.workspace.pushRemote(ctx, dir) != "" {
			t.ResultPlace = resultOnBranch // It goes to the remote instead, see pushResult.
			return nil
		}
		if policy.Deliver == deliverAsk || t.Autonomy == AutonomyAskFirst && !t.ownerApproved() || remote {
			reason := "It goes into the folder on this laptop."
			if branch != "" {
				reason = fmt.Sprintf("It goes into the branch %s on this laptop.", branch)
			}
			if remote {
				reason += " Nothing is pushed."
			}
			return &resultBlock{kind: resultApproval, action: "use_result", reason: reason, choices: []string{"approve", "reject", "keep"}}
		}
	}
	target := strings.TrimPrefix(policy.TargetBranch, "refs/heads/")
	if branch == "" {
		return holdOn("The folder has no branch checked out, so the result would be lost. Check out a branch and try again.")
	}
	if target != "" && target != branch {
		return holdOn(fmt.Sprintf("The folder is on the branch %s. Check out %s and try again.", branch, target))
	}
	if answer == "save" {
		files, err := s.workspace.ownerEdits(ctx, dir, head, candidate)
		if err != nil {
			return err
		}
		if err := s.workspace.saveOwnerEdits(ctx, dir, files, "Save my changes before "+strings.TrimSpace(t.Key+" "+t.Title)); err != nil {
			return err
		}
	}
	added, combined, err := s.workspace.addResult(ctx, dir, t.CandidateWorktree, candidate, t.UndoneRef, "Add the result of "+strings.TrimSpace(t.Key+" "+t.Title), commands)
	if combined != "" && combined != candidate {
		t.CandidateRef = combined
	}
	if err != nil {
		return err
	}
	t.IntegratedRef = added
	t.ResultPlace = resultInProject
	*events = append(*events, taskEvent(t.Scope, *t, "git.integrated", "system", map[string]any{"branch": branch, "candidate_ref": added}, now))
	return nil
}

// holdResult stops the ending of a task whose result did not go in. A conflict
// first goes back to an agent; it reports true when that work was queued.
func (s *Service) holdResult(t *Task, nodeID string, err error, stages []Stage, events *[]Event, now time.Time) bool {
	b := blockedResult(err)
	if b.conflict != "" && t.ResultRepairs < maxResultRepairs && t.reworkResult(b.conflict, conflictNote(b.files), b.files, now) {
		t.ResultRepairs++
		*events = append(*events, taskEvent(t.Scope, *t, "result.combining", "system", map[string]any{"files": b.files}, now))
		return true
	}
	if b.kind == resultApproval {
		b.reason += t.actedEarlier()
	}
	if b.conflict != "" && t.reworkTarget(b.files) == nil {
		b = holdOn(b.reason) // No agent of this task can repair it.
	}
	dec := Decision{
		ID: newID("dec"), TaskID: t.ID, NodeID: nodeID, Kind: b.kind, Action: b.action, CandidateRef: t.CandidateRef,
		Reason: b.reason, Choices: b.choices, Status: "pending", CreatedAt: now,
	}
	t.Decisions = append(t.Decisions, dec)
	t.State = TaskNeedsInput
	t.ReturnStageID = t.StageID
	t.StageID = findStageByKind(stages, StageNeedYou, StageNeedYou)
	t.Reason = b.reason
	event := "git.integration_blocked"
	if b.kind == resultApproval || b.kind == pushApproval {
		event = "decision.requested"
	}
	*events = append(*events, taskEvent(t.Scope, *t, event, "system", map[string]any{"reason": b.reason, "decision_id": dec.ID, "kind": b.kind}, now))
	return false
}

func conflictNote(files []string) string {
	return "The project folder changed while you worked, and these files conflict: " + strings.Join(files, ", ") +
		". They hold Git conflict marks (<<<<<<<, =======, >>>>>>>). Keep both changes, remove every mark, and run the checks. Change nothing else."
}

// reworkResult sends one work step back with the whole result, so its agent can
// change any part of it.
func (t *Task) reworkResult(from, note string, files []string, now time.Time) bool {
	n := t.reworkTarget(files)
	if n == nil {
		return false
	}
	t.reworkStep(n, note, now)
	n.ResumeRef = from
	n.ScopePaths = nil // The change may be in the files of another step.
	for i := range t.Decisions {
		if d := &t.Decisions[i]; d.Kind == resultApproval || d.Kind == gitIntegration || d.Kind == pushApproval {
			d.Status = "invalidated" // They were about the earlier result.
		}
	}
	t.clearResult()
	return true
}

// reworkTarget finds the step that can change the result. An action outside the
// project changes nothing in it, so the step before it does the work.
func (t *Task) reworkTarget(files []string) *PlanNode {
	plan := t.Plan
	if t.project() {
		plan.Nodes = slices.Clone(plan.Nodes)
		for i := range plan.Nodes {
			if plan.Nodes[i].SideEffectRisk {
				plan.Nodes[i].State = NodeSkipped
			}
		}
	}
	n := reworkTarget(plan, files)
	if n == nil {
		return nil
	}
	return &t.Plan.Nodes[findNodeIndex(t.Plan.Nodes, n.ID)]
}

// reworkTarget returns the last work step, or the one whose own paths hold most
// of the given files.
func reworkTarget(plan Plan, files []string) *PlanNode {
	var best *PlanNode
	most := 0
	for _, id := range slices.Backward(reopenTargets(plan)) {
		n := &plan.Nodes[findNodeIndex(plan.Nodes, id)]
		if n.Kind != "work" {
			continue
		}
		own := 0
		if len(n.ScopePaths) > 0 {
			own = len(files) - len(InspectScope(files, n.ScopePaths))
		}
		if best == nil || own > most {
			best, most = n, own
		}
	}
	return best
}

func (t *Task) clearResult() {
	t.IntegratedRef = ""
	t.ResultPlace = ""
	t.ResultRepos = nil
}

// undoResult takes the result out of the project folder again.
func (s *Service) undoResult(ctx context.Context, t *Task, actor string, events *[]Event, now time.Time) error {
	if t.State != TaskDone || t.IntegratedRef == "" {
		return codedErr(ErrControlConflict, "nothing_to_undo", "Lana did not add a result of this task to the project.", nil)
	}
	if strings.HasPrefix(t.IntegratedRef, filesInFolder) {
		if err := s.undoFiles(t); err != nil {
			return err
		}
	} else if len(t.ResultRepos) > 0 {
		if err := s.workspace.removeRootResult(ctx, t.Workspace, t.IntegratedRef, t.ResultRepos); err != nil {
			return err
		}
	} else {
		undone, err := s.workspace.removeResult(ctx, t.Workspace, t.IntegratedRef)
		if err != nil {
			return err
		}
		if undone != "" {
			t.UndoneRef = undone
		}
	}
	t.IntegratedRef = ""
	t.ResultPlace = resultOnBranch
	*events = append(*events, taskEvent(t.Scope, *t, "result.undone", actor, nil, now))
	return nil
}

// useResult adds the result of a task that is already Done.
func (s *Service) useResult(ctx context.Context, t *Task, actor string, stages []Stage, events *[]Event, now time.Time) (dispatch bool, err error) {
	if !t.canUseResult() {
		return false, codedErr(ErrControlConflict, "no_result", "This task has no result to add.", nil)
	}
	settings, err := s.loadOrDefaultSettings(ctx, t.Scope)
	if err != nil {
		return false, err
	}
	t.Decisions = append(t.Decisions, Decision{
		ID: newID("dec"), TaskID: t.ID, Kind: resultApproval, Action: "use_result", CandidateRef: t.CandidateRef,
		Status: "resolved", Resolution: "approve", Actor: actor, CreatedAt: now, ResolvedAt: &now,
	})
	if err := s.deliverResult(s.evidence.gitContext(ctx, t.ID), t, settings.Git, t.checkCommands(), events, now); err != nil {
		return s.holdResult(t, "", err, stages, events, now), nil
	}
	return false, nil
}

func (t *Task) canUseResult() bool {
	// A result that was taken out of a plain folder is in the task storage.
	return t.State == TaskDone && t.IntegratedRef == "" && t.ResultPlace != resultInProject && t.CandidateRef != "" &&
		(t.CandidateBranch != "" || t.project() && t.ResultPlace == resultOnBranch && len(t.ChangedFiles) > 0)
}

// checkCommands are the commands that proved the result.
func (t *Task) checkCommands() []string {
	var commands []string
	for _, n := range t.Plan.Nodes {
		if n.State != NodePassed {
			continue
		}
		for _, g := range n.Checks {
			if g.Kind == "automated_check" && strings.TrimSpace(g.Command) != "" {
				commands = append(commands, g.Command)
			}
		}
	}
	for _, d := range t.DoneWhen {
		if d.Check.runtimeCommand() {
			commands = append(commands, d.Check.Command)
		}
	}
	return commands
}

// addResult commits the verified candidate into the branch checked out in dir
// and returns that commit. Git moves the folder in one fast-forward, so it
// either has the whole result or is unchanged, and files the owner edited stay
// as they are. A candidate that misses newer commits of dir is combined with
// them first and checked again in worktree; it returns the combined commit,
// also when the result then cannot go in.
func (m *WorkspaceManager) addResult(ctx context.Context, dir, worktree, candidate, undone, message string, commands []string) (added, combined string, err error) {
	start := m.CommitSHA(ctx, dir)
	if m.isAncestor(ctx, dir, undone, start) && m.isAncestor(ctx, dir, candidate, start) {
		// The result was reverted, so Git counts it as merged. Revert the revert.
		if added, err = m.revert(ctx, dir, undone); err != nil {
			return "", "", err
		}
		return added, candidate, nil
	}
	for try := 0; ; try++ {
		head := m.CommitSHA(ctx, dir)
		if !m.isAncestor(ctx, dir, head, candidate) {
			next, err := m.combine(ctx, worktree, candidate, head, commands)
			if err != nil {
				return "", candidate, err
			}
			candidate = next
		}
		edited, err := m.ownerEdits(ctx, dir, head, candidate)
		if err != nil {
			return "", candidate, err
		}
		if len(edited) > 0 {
			return "", candidate, &resultBlock{kind: gitIntegration, action: "save_owner_changes", files: edited, choices: []string{"save", "keep"},
				reason: "The result changes files that you also changed and did not commit: " + fileList(edited) + "."}
		}
		commit, err := m.commitTree(ctx, dir, candidate+"^{tree}", message, head, candidate)
		if err != nil {
			return "", candidate, err
		}
		if _, err = m.gitCmd(ctx, dir, "-c", "core.hooksPath=/dev/null", "merge", "--ff-only", commit); err == nil {
			return commit, candidate, nil
		}
		if try > 0 || m.CommitSHA(ctx, dir) == head {
			return "", candidate, err
		}
		// Someone committed in between: combine with that commit too.
	}
}

// combine merges newer project commits into the candidate and runs the checks
// on the outcome in worktree, never in the owner's folder.
func (m *WorkspaceManager) combine(ctx context.Context, worktree, candidate, head string, commands []string) (string, error) {
	if _, err := os.Stat(worktree); err != nil {
		return "", fmt.Errorf("the project has newer commits, and the task's folder %s is gone, so the combined files cannot be checked", worktree)
	}
	out, err := m.gitCmd(ctx, worktree, "merge-tree", "--write-tree", "--name-only", "--no-messages", "-z", candidate, head)
	if err != nil {
		var exit *gitError
		if !errors.As(err, &exit) || exit.code != 1 {
			return "", err
		}
		out = exit.stdout
	}
	parts := parseNullSeparated(out)
	if len(parts) == 0 {
		return "", errors.New("git merge-tree gave no result")
	}
	tree := parts[0]
	conflicts := parts[1:]
	commit, cerr := m.commitTree(ctx, worktree, tree, "Combine the result with the project", candidate, head)
	if cerr != nil {
		return "", cerr
	}
	if err != nil {
		return "", &resultBlock{kind: gitIntegration, action: "resolve_result_conflict", conflict: commit, files: conflicts, choices: []string{"repair", "keep"},
			reason: "The folder has newer changes in the same places: " + fileList(conflicts) + "."}
	}
	if _, err := m.gitCmd(ctx, worktree, "-c", "core.hooksPath=/dev/null", "merge", "--ff-only", commit); err != nil {
		return "", err
	}
	for _, command := range commands {
		if res := m.RunVerificationCommand(ctx, worktree, command, 2*time.Minute); !res.Passed {
			_, _ = m.gitCmd(ctx, worktree, "reset", "--keep", candidate)
			return "", codedErr(ErrGatePending, "integration_verification_failed", "Together with newer files in the folder, this check fails: "+command+"\n"+res.Output, nil)
		}
	}
	return commit, nil
}

// removeResult takes the commit added by addResult out of dir. The last commit
// is dropped; an older or a pushed one is reverted, and the revert is returned.
func (m *WorkspaceManager) removeResult(ctx context.Context, dir, added string) (undone string, err error) {
	if err := m.canRemove(ctx, dir, added); err != nil {
		return "", err
	}
	if m.newest(ctx, dir, added) {
		_, err := m.gitCmd(ctx, dir, "reset", "--keep", added+"^1")
		return "", err
	}
	return m.revert(ctx, dir, added)
}

// newest reports whether added is the last commit in dir and not on a remote.
func (m *WorkspaceManager) newest(ctx context.Context, dir, added string) bool {
	pushed, err := m.gitCmd(ctx, dir, "branch", "-r", "--contains", added)
	return err == nil && m.CommitSHA(ctx, dir) == added && strings.TrimSpace(string(pushed)) == ""
}

// canRemove says why added cannot be taken out of dir, and changes nothing.
func (m *WorkspaceManager) canRemove(ctx context.Context, dir, added string) error {
	head := m.CommitSHA(ctx, dir)
	if !m.isAncestor(ctx, dir, added, head) {
		return codedErr(ErrControlConflict, "result_not_in_branch", "The branch in the folder does not have this result.", nil)
	}
	edited, err := m.ownerEdits(ctx, dir, added+"^1", added)
	if err != nil {
		return err
	}
	if len(edited) > 0 {
		return codedErr(ErrControlConflict, "owner_edits_present", "You changed these files and did not commit them: "+fileList(edited)+". Commit them first, then undo.", nil)
	}
	if m.newest(ctx, dir, added) {
		return nil
	}
	// A dry run of the revert.
	if _, err := m.gitCmd(ctx, dir, "merge-tree", "--write-tree", "--merge-base="+added, head, added+"^1"); err != nil {
		return codedErr(ErrControlConflict, "result_in_use", "Newer changes use this result, so it cannot be taken out alone.", nil)
	}
	return nil
}

func (m *WorkspaceManager) revert(ctx context.Context, dir, commit string) (string, error) {
	args := []string{"-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false", "revert", "--no-edit"}
	if m.CommitRef(ctx, dir, commit+"^2") != "" {
		args = append(args, "-m", "1")
	}
	if _, err := m.gitCmd(ctx, dir, append(args, commit)...); err != nil {
		if m.CommitRef(ctx, dir, "REVERT_HEAD") != "" {
			_, _ = m.gitCmd(ctx, dir, "revert", "--abort")
		}
		return "", err
	}
	return m.CommitSHA(ctx, dir), nil
}

// ownerEdits lists the files that differ between two commits and that the
// owner changed in dir without a commit. It also names a file that Git does
// not track, or ignores, where the result has a new one.
func (m *WorkspaceManager) ownerEdits(ctx context.Context, dir, from, to string) ([]string, error) {
	out, err := m.gitCmd(ctx, dir, "diff", "--name-only", "--no-renames", "-z", from, to)
	if err != nil {
		return nil, err
	}
	files := parseNullSeparated(out)
	if out, err = m.gitCmd(ctx, dir, "status", "--porcelain", "-z", "-uall"); err != nil {
		return nil, err
	}
	dirty := parseGitStatusZ(out)
	if out, err = m.gitCmd(ctx, dir, "ls-files", "-z"); err != nil {
		return nil, err
	}
	tracked := map[string]bool{}
	for _, f := range parseNullSeparated(out) {
		tracked[f] = true
	}
	return slices.DeleteFunc(files, func(f string) bool {
		if slices.Contains(dirty, f) {
			return false
		}
		_, err := os.Lstat(filepath.Join(dir, f))
		return tracked[f] || err != nil
	}), nil
}

// saveOwnerEdits commits only the given files, in the owner's own name.
func (m *WorkspaceManager) saveOwnerEdits(ctx context.Context, dir string, files []string, message string) error {
	if len(files) == 0 {
		return nil
	}
	paths := append([]string{"--"}, files...)
	if _, err := m.gitCmd(ctx, dir, append([]string{"--literal-pathspecs", "add", "-A"}, paths...)...); err != nil {
		return err
	}
	args := []string{"--literal-pathspecs", "-c", "commit.gpgsign=false", "commit", "--no-verify", "-m", message}
	name, _ := m.gitCmd(ctx, dir, "config", "user.name")
	email, _ := m.gitCmd(ctx, dir, "config", "user.email")
	if n, e := strings.TrimSpace(string(name)), strings.TrimSpace(string(email)); n != "" && e != "" {
		args = append(args, "--author", n+" <"+e+">")
	}
	_, err := m.gitCmd(ctx, dir, append(args, paths...)...)
	return err
}

// holdsFiles reports whether the files in dir already equal the candidate's,
// as after work that an agent did in the project folder itself.
func (m *WorkspaceManager) holdsFiles(ctx context.Context, dir, head, candidate string) bool {
	base, err := m.gitCmd(ctx, dir, "merge-base", head, candidate)
	if err != nil {
		return false
	}
	out, err := m.gitCmd(ctx, dir, "diff", "--name-only", "--no-renames", "-z", strings.TrimSpace(string(base)), candidate)
	if err != nil {
		return false
	}
	for _, f := range parseNullSeparated(out) {
		want := m.objectName(ctx, dir, candidate+":"+f)
		if _, err := os.Lstat(filepath.Join(dir, f)); err != nil {
			if want != "" {
				return false
			}
			continue
		}
		have, err := m.gitCmd(ctx, dir, "hash-object", "--", f)
		if err != nil || strings.TrimSpace(string(have)) != want {
			return false
		}
	}
	return true
}

// objectName resolves any object name in dir, or "" when it is unknown.
func (m *WorkspaceManager) objectName(ctx context.Context, dir, name string) string {
	out, err := m.gitCmd(ctx, dir, "rev-parse", "--verify", "--quiet", "--end-of-options", name)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// commitOf resolves a candidate to its commit. A candidate whose folder had
// leftovers of a check reads "<commit>-dirty-<hash>".
func (m *WorkspaceManager) commitOf(ctx context.Context, dir, candidate string) string {
	sha, _ := m.findCandidate(ctx, dir, candidate)
	return sha
}

func (m *WorkspaceManager) findCandidate(ctx context.Context, dir, candidate string) (string, error) {
	candidate, _, _ = strings.Cut(candidate, "-dirty-")
	if candidate == "" {
		return "", nil
	}
	return m.findCommit(ctx, dir, candidate)
}

func (m *WorkspaceManager) commitTree(ctx context.Context, dir, tree, message string, parents ...string) (string, error) {
	args := []string{"-c", "commit.gpgsign=false", "commit-tree", tree, "-m", message}
	for _, p := range parents {
		args = append(args, "-p", p)
	}
	out, err := m.gitCmd(ctx, dir, args...)
	return strings.TrimSpace(string(out)), err
}

func (m *WorkspaceManager) isAncestor(ctx context.Context, dir, older, newer string) bool {
	if older == "" || newer == "" {
		return false
	}
	_, err := m.gitCmd(ctx, dir, "merge-base", "--is-ancestor", older, newer)
	return err == nil
}

// branchName is the branch checked out in dir, or "" on a detached commit.
func (m *WorkspaceManager) branchName(ctx context.Context, dir string) string {
	out, err := m.gitCmd(ctx, dir, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func (m *WorkspaceManager) hasRemote(ctx context.Context, dir string) bool {
	out, err := m.gitCmd(ctx, dir, "remote")
	return err == nil && strings.TrimSpace(string(out)) != ""
}
