package orchestration

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/secretlike"
)

// A finished result can go to the project's Git remote as a branch of its own,
// with a pull request (REQ-OR-47). Lana never pushes to a branch that it did
// not make and never forces a push.

const (
	pushApproval = "push_approval" // decision kind: may the result leave this laptop?

	pushTimeout = 2 * time.Minute
	prTimeout   = time.Minute
)

// PushedResult is one branch that Lana pushed for a task.
type PushedResult struct {
	Repo         string    `json:"repo,omitempty"` // in a folder with many repositories
	Remote       string    `json:"remote"`
	Branch       string    `json:"branch"`
	Ref          string    `json:"ref"`
	CandidateRef string    `json:"candidate_ref"`
	URL          string    `json:"url,omitempty"` // the pull request, or a page to open one
	PullRequest  bool      `json:"pull_request,omitempty"`
	At           time.Time `json:"at"`
}

// pushes reports whether finished results go to the remote. A pull request
// needs the branch there.
func (p GitPolicy) pushes() bool { return p.AutoPush || p.CreatePR }

// pushPart is the result for one repository.
type pushPart struct {
	repo   string // "" when the project is one repository
	dir    string
	remote string
	url    string // without a user name or a password
	base   string // branch on the remote that the work belongs to, "" when unknown
	result string // commit that holds the finished files
	parent string // commit that the result goes on top of
	unsure bool   // parent may miss work that is not from this task
}

func (p pushPart) where() string {
	if p.repo == "" {
		return p.url
	}
	return p.repo + " (" + p.url + ")"
}

// pushResult pushes the result when the settings, or force, say so. It returns
// a resultBlock when the owner must decide first or when the push failed.
func (s *Service) pushResult(ctx context.Context, t *Task, settings ScopeSettings, force bool, events *[]Event, now time.Time) error {
	t.ResultRemote = false
	if t.CandidateBranch == "" {
		return nil
	}
	repos, err := s.workspace.roots(ctx, t.Workspace)
	if err != nil {
		return err
	}
	root, store := len(repos) > 0, t.Workspace
	if root {
		store = rootStore(t.Workspace)
	}
	if sha, err := s.workspace.findCandidate(ctx, store, t.CandidateRef); err != nil || sha == "" {
		return err // Without an error the commit is on another laptop.
	}
	if root {
		t.ResultRemote = slices.ContainsFunc(t.ResultRepos, func(r ResultRepo) bool { return r.Repo != "" && r.Remote })
	} else {
		t.ResultRemote = s.workspace.pushRemote(ctx, t.Workspace) != ""
	}
	answer := t.pushAnswer()
	if !t.ResultRemote || !force && (!settings.Git.pushes() || answer == "keep") {
		return nil
	}
	parts, err := s.pushParts(ctx, t, root)
	if err != nil {
		var block *resultBlock
		if errors.As(err, &block) {
			return pushFailed("The result does not fit the newest files yet. " + block.reason)
		}
		return pushFailed(err.Error())
	}
	parts = slices.DeleteFunc(parts, func(p pushPart) bool {
		done := t.pushedTo(p.repo)
		return done != nil && done.CandidateRef == t.CandidateRef && (done.PullRequest || !settings.Git.CreatePR || !strings.Contains(p.url, "github"))
	})
	if len(parts) == 0 {
		return nil
	}
	if !force && answer != "approve" && answer != "retry" {
		question, risky := s.pushQuestion(ctx, t, parts, settings.Git)
		// A task cannot give itself this right: the owner's settings must say it too.
		if risky || settings.Autonomy != AutonomyFullAuto || t.Autonomy != AutonomyFullAuto {
			return &resultBlock{kind: pushApproval, action: "push_result", reason: question, choices: []string{"approve", "keep"}}
		}
	}
	for _, p := range parts {
		if err := s.pushPart(ctx, t, p, settings.Git, events, now); err != nil {
			return pushFailed(err.Error())
		}
	}
	return nil
}

func pushFailed(reason string) *resultBlock {
	reason = hideURLUsers(RedactSensitive(reason))
	if reason != "" {
		reason = strings.ToUpper(reason[:1]) + reason[1:]
	}
	return &resultBlock{kind: pushApproval, action: "push_failed", reason: reason, choices: []string{"retry", "keep"}}
}

// pushAnswer is the owner's last answer about pushing this exact result.
func (t *Task) pushAnswer() string {
	for _, d := range slices.Backward(t.Decisions) {
		if d.Kind != pushApproval {
			continue
		}
		if d.Status == "resolved" && d.CandidateRef == t.CandidateRef {
			return d.Resolution
		}
		return ""
	}
	return ""
}

func (t *Task) pushedTo(repo string) *PushedResult {
	for i := range t.Pushed {
		if t.Pushed[i].Repo == repo {
			return &t.Pushed[i]
		}
	}
	return nil
}

func (t *Task) canPush() bool {
	return t.State == TaskDone && t.ResultRemote && t.CandidateBranch != "" && t.CandidateRef != "" &&
		!slices.ContainsFunc(t.Pushed, func(p PushedResult) bool { return p.CandidateRef == t.CandidateRef })
}

// pushNow pushes the result of a task that is already Done, because the owner
// asked for it.
func (s *Service) pushNow(ctx context.Context, t *Task, actor string, stages []Stage, events *[]Event, now time.Time) (dispatch bool, err error) {
	if !t.canPush() {
		return false, codedErr(ErrControlConflict, "nothing_to_push", "This task has no result to push.", nil)
	}
	settings, err := s.loadOrDefaultSettings(ctx, t.Scope)
	if err != nil {
		return false, err
	}
	t.Decisions = append(t.Decisions, Decision{
		ID: newID("dec"), TaskID: t.ID, Kind: pushApproval, Action: "push_result", CandidateRef: t.CandidateRef,
		Status: "resolved", Resolution: "approve", Actor: actor, CreatedAt: now, ResolvedAt: &now,
	})
	if err := s.pushResult(s.evidence.gitContext(ctx, t.ID), t, settings, true, events, now); err != nil {
		return s.holdResult(t, "", err, stages, events, now), nil
	}
	return false, nil
}

// pushParts finds what to push, one part for each repository with a remote.
func (s *Service) pushParts(ctx context.Context, t *Task, root bool) ([]pushPart, error) {
	m := s.workspace
	if root {
		repos := t.ResultRepos
		if t.IntegratedRef == "" {
			made, combined, err := m.rootCommits(ctx, t.Workspace, t.CandidateWorktree, m.commitOf(ctx, rootStore(t.Workspace), t.CandidateRef), "Result", t.checkCommands())
			if err != nil {
				return nil, err
			}
			for i := range t.Decisions { // The owner's answers are about the same result.
				if d := &t.Decisions[i]; d.CandidateRef == t.CandidateRef && (d.Kind == resultApproval || d.Kind == gitIntegration || d.Kind == pushApproval) {
					d.CandidateRef = combined
				}
			}
			repos, t.CandidateRef = made, combined
		}
		var parts []pushPart
		for _, r := range repos {
			dir := filepath.Join(t.Workspace, r.Repo)
			if r.Repo == "" || r.Ref == "" || m.pushRemote(ctx, dir) == "" {
				continue
			}
			parts = append(parts, m.pushTarget(ctx, pushPart{repo: r.Repo, dir: dir, result: r.Ref, parent: m.CommitRef(ctx, dir, r.Ref+"^1")}))
		}
		return parts, nil
	}
	dir := t.Workspace
	p := pushPart{dir: dir, result: m.commitOf(ctx, dir, t.CandidateRef)}
	before := m.CommitSHA(ctx, dir)
	if t.IntegratedRef != "" {
		before = m.CommitRef(ctx, dir, t.IntegratedRef+"^1") // The folder as it was without the result.
	}
	if out, err := m.gitCmd(ctx, dir, "merge-base", p.result, before); err == nil {
		p.parent = strings.TrimSpace(string(out))
	}
	if p.parent == "" || p.parent == p.result {
		// The branch in the folder already has these commits; start where the task did.
		p.parent, p.unsure = "", true
		for _, a := range t.Attempts {
			if start := m.CommitRef(ctx, dir, a.BaseRef); a.BaseRef != "" && start != p.result && m.isAncestor(ctx, dir, start, p.result) {
				p.parent = start
				break
			}
		}
		if p.parent == "" {
			return nil, errors.New("no commit of this task was found to push")
		}
	}
	return []pushPart{m.pushTarget(ctx, p)}, nil
}

func (m *WorkspaceManager) pushTarget(ctx context.Context, p pushPart) pushPart {
	p.remote = m.pushRemote(ctx, p.dir)
	if out, err := m.gitCmd(ctx, p.dir, "remote", "get-url", "--push", p.remote); err == nil {
		p.url = shownURL(strings.TrimSpace(string(out)))
	}
	if branch := m.branchName(ctx, p.dir); branch != "" {
		if up := strings.TrimPrefix(m.configValue(ctx, p.dir, "branch."+branch+".merge"), "refs/heads/"); up != "" && m.configValue(ctx, p.dir, "branch."+branch+".remote") == p.remote {
			p.base = up
		} else if m.CommitRef(ctx, p.dir, "refs/remotes/"+p.remote+"/"+branch) != "" {
			p.base = branch
		}
	}
	return p
}

// pushRemote is the remote that Git itself would push the checked-out branch to.
func (m *WorkspaceManager) pushRemote(ctx context.Context, dir string) string {
	out, err := m.gitCmd(ctx, dir, "remote")
	if err != nil {
		return ""
	}
	remotes := strings.Fields(string(out))
	branch := m.branchName(ctx, dir)
	for _, name := range []string{
		m.configValue(ctx, dir, "branch."+branch+".pushRemote"), m.configValue(ctx, dir, "remote.pushDefault"),
		m.configValue(ctx, dir, "branch."+branch+".remote"), "origin",
	} {
		if slices.Contains(remotes, name) {
			return name
		}
	}
	if len(remotes) == 1 {
		return remotes[0]
	}
	return ""
}

func (m *WorkspaceManager) configValue(ctx context.Context, dir, key string) string {
	out, err := m.gitCmd(ctx, dir, "config", "--get", key)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// pushQuestion says what would leave this laptop. risky means that the owner
// must look first, also in Full auto.
func (s *Service) pushQuestion(ctx context.Context, t *Task, parts []pushPart, policy GitPolicy) (question string, risky bool) {
	var places, secrets []string
	own, unsure := 0, false
	for _, p := range parts {
		places = append(places, p.where())
		n, err := s.workspace.unpushedCommits(ctx, p)
		own += n
		unsure = unsure || p.unsure || err != nil
		files, err := s.workspace.secretFiles(ctx, p.dir, p.parent, p.result)
		unsure = unsure || err != nil
		for _, f := range files {
			secrets = append(secrets, path.Join(p.repo, f))
		}
	}
	question = "Lana pushes it to " + strings.Join(places, ", ") + " as its own branch " + t.pushBranch(parts[0].repo)
	if policy.CreatePR {
		question += " and opens a pull request"
		if base := prBase(parts[0], policy); base != "" && len(parts) == 1 {
			question += " into " + base
		}
	}
	question += "."
	if own == 1 {
		question += " 1 commit of yours that is only on this laptop goes along."
	} else if own > 1 {
		question += fmt.Sprintf(" %d commits of yours that are only on this laptop go along.", own)
	}
	if len(secrets) > 0 {
		question += " These files may hold a password or a key: " + fileList(secrets) + "."
	}
	if unsure {
		question += " Look at the files first: they may also hold work that is not from this task."
	}
	return question, unsure || own > 0 || len(secrets) > 0
}

// unpushedCommits counts the owner's commits below the result that the remote
// does not have.
func (m *WorkspaceManager) unpushedCommits(ctx context.Context, p pushPart) (int, error) {
	out, err := m.gitCmd(ctx, p.dir, "rev-list", p.parent, "--not", "--remotes="+p.remote)
	return len(strings.Fields(string(out))), err
}

var (
	privateKey = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY`)
	secretName = regexp.MustCompile(`(?i)(^|/)(\.env(\.[^/]*)?|\.netrc|\.npmrc|id_(rsa|dsa|ecdsa|ed25519)|credentials(\.json)?|[^/]*\.(pem|key|p12|pfx|keystore))$`)
	sampleName = regexp.MustCompile(`(?i)\.(example|sample|template|dist)$`)
)

// secretFiles lists the files changed between two commits that look as if they
// hold a password or a key.
func (m *WorkspaceManager) secretFiles(ctx context.Context, dir, from, to string) ([]string, error) {
	out, err := m.gitCmd(ctx, dir, "diff", "--name-only", "--no-renames", "--diff-filter=d", "-z", from, to)
	if err != nil {
		return nil, err
	}
	var found []string
	for _, f := range parseNullSeparated(out) {
		if secretName.MatchString(f) && !sampleName.MatchString(f) {
			found = append(found, f)
			continue
		}
		diff, err := m.gitCmd(ctx, dir, "--literal-pathspecs", "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--no-renames", "--text", "-U0", from, to, "--", f)
		if err != nil {
			return nil, err
		}
		for line := range bytes.Lines(diff) {
			if line[0] == '+' && (secretlike.Credential(line) || privateKey.Match(line)) {
				found = append(found, f)
				break
			}
		}
	}
	return found, nil
}

// pushBranch names the branch for a task. A later push of the same task
// updates the branch it already has.
func (t *Task) pushBranch(repo string) string {
	if done := t.pushedTo(repo); done != nil {
		return done.Branch
	}
	name := strings.Trim(slugRE.ReplaceAllString(strings.ToLower(t.Key+" "+t.Title), "-"), "-")
	if len(name) > 50 {
		name = strings.Trim(name[:50], "-")
	}
	if name == "" {
		name = shortTaskID(t.ID)
	}
	return "lana/" + name
}

var slugRE = regexp.MustCompile(`[^a-z0-9]+`)

func shortTaskID(id string) string {
	id = strings.ToLower(id)
	return id[max(0, len(id)-6):]
}

func prBase(p pushPart, policy GitPolicy) string {
	if target := strings.TrimPrefix(policy.TargetBranch, "refs/heads/"); target != "" {
		return target
	}
	return p.base
}

// pushPart pushes one repository's part as a single commit, and opens the pull
// request when the settings ask for it. Doing it twice changes nothing.
func (s *Service) pushPart(ctx context.Context, t *Task, p pushPart, policy GitPolicy, events *[]Event, now time.Time) error {
	m := s.workspace
	branch, parents := t.pushBranch(p.repo), []string{p.parent}
	last := t.pushedTo(p.repo)
	if last != nil && last.Remote != p.remote {
		last = nil
	}
	if last != nil {
		// Go on from the branch, so that the push needs no force.
		parents = []string{last.Ref}
		if !m.isAncestor(ctx, p.dir, p.parent, last.Ref) {
			parents = append(parents, p.parent)
		}
	}
	commit, link := "", ""
	if last != nil && m.objectName(ctx, p.dir, last.Ref+"^{tree}") == m.objectName(ctx, p.dir, p.result+"^{tree}") {
		commit, link = last.Ref, last.URL
	} else {
		var err error
		if commit, err = m.pushCommit(ctx, p, t, parents); err != nil {
			return err
		}
		if last == nil {
			out, _, err := m.remoteGit(ctx, p.dir, "ls-remote", "--heads", p.remote, "refs/heads/"+branch)
			if err != nil {
				return err
			}
			if there, _, _ := strings.Cut(out, "\t"); there != "" && there != commit {
				branch += "-" + shortTaskID(t.ID) // Somebody else has this name.
			}
		}
		_, said, err := m.remoteGit(ctx, p.dir, "-c", "core.hooksPath=/dev/null", "push", "--porcelain", "--no-follow-tags", "--recurse-submodules=no", p.remote, commit+":refs/heads/"+branch)
		if err != nil {
			return err
		}
		link = hideURLUsers(remoteLink.FindString(said))
	}
	done := PushedResult{Repo: p.repo, Remote: p.remote, Branch: branch, Ref: commit, CandidateRef: t.CandidateRef, URL: link, At: now}
	var prErr error
	if policy.CreatePR && strings.Contains(p.url, "github") {
		var page string
		if page, prErr = m.openPullRequest(ctx, p, t, branch, prBase(p, policy)); prErr == nil {
			done.URL, done.PullRequest = page, true
		}
	}
	if old := t.pushedTo(p.repo); old != nil {
		*old = done
	} else {
		t.Pushed = append(t.Pushed, done)
	}
	*events = append(*events, taskEvent(t.Scope, *t, "git.pushed", "system", map[string]any{"repo": p.repo, "branch": branch, "candidate_ref": commit, "url": done.URL, "pull_request": done.PullRequest}, now))
	if prErr != nil {
		return fmt.Errorf("the branch %s is pushed, but the pull request is not open: %w", branch, prErr)
	}
	return nil
}

var remoteLink = regexp.MustCompile(`https?://[^\s]+`)

// pushCommit makes the commit to push. The same result always gives the same
// commit, so a push that was cut off can be repeated.
func (m *WorkspaceManager) pushCommit(ctx context.Context, p pushPart, t *Task, parents []string) (string, error) {
	when, err := m.gitCmd(ctx, p.dir, "show", "-s", "--format=%cI", p.parent)
	if err != nil {
		return "", err
	}
	date := strings.TrimSpace(string(when))
	args := []string{"-c", "commit.gpgsign=false", "commit-tree", p.result + "^{tree}", "-m", strings.TrimSpace(t.Title), "-m", "Lana task " + t.Key}
	for _, parent := range parents {
		args = append(args, "-p", parent)
	}
	out, err := m.gitRun(ctx, p.dir, nil, []string{"GIT_AUTHOR_DATE=" + date, "GIT_COMMITTER_DATE=" + date}, args...)
	return strings.TrimSpace(string(out)), err
}

// openPullRequest opens a pull request with the owner's own GitHub CLI, or
// finds the one that is already open.
func (m *WorkspaceManager) openPullRequest(ctx context.Context, p pushPart, t *Task, branch, base string) (string, error) {
	if _, err := exec.LookPath("gh"); err != nil {
		return "", errors.New("install the GitHub CLI (gh) and sign in with gh auth login")
	}
	ctx, cancel := context.WithTimeout(ctx, prTimeout)
	defer cancel()
	env := []string{"GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "NO_COLOR=1"}
	out, _, err := runQuiet(ctx, p.dir, env, "gh", "pr", "list", "--repo", gitHubRepo(p.url), "--head", branch, "--state", "open", "--json", "url", "--jq", ".[].url")
	if err != nil {
		return "", err
	}
	if page := remoteLink.FindString(out); page != "" {
		return page, nil
	}
	args := []string{"pr", "create", "--repo", gitHubRepo(p.url), "--head", branch, "--title", strings.TrimSpace(t.Title), "--body", t.pullRequestText()}
	if base != "" {
		args = append(args, "--base", base)
	}
	if out, _, err = runQuiet(ctx, p.dir, env, "gh", args...); err != nil {
		return "", err
	}
	if page := remoteLink.FindString(out); page != "" {
		return page, nil
	}
	return "", errors.New("gh gave no link to the pull request")
}

// gitHubRepo also takes the host names that an SSH setup with more than one
// account uses, such as github.com-work.
func gitHubRepo(shown string) string {
	host, rest, _ := strings.Cut(shown, "/")
	if strings.HasPrefix(host, "github.com") {
		host = "github.com"
	}
	return host + "/" + rest
}

// pullRequestText holds only what the owner agreed on as the goal, not the
// request or anything else from a private chat.
func (t *Task) pullRequestText() string {
	var b strings.Builder
	if len(t.DoneWhen) > 0 {
		b.WriteString("Done when:\n\n")
		for _, d := range t.DoneWhen {
			b.WriteString("- " + strings.Join(strings.Fields(RedactSensitive(d.Text)), " ") + "\n")
		}
		b.WriteString("\n")
	}
	b.WriteString("Made with Lana, task " + t.Key + ".\n")
	return b.String()
}

// remoteGit runs a git command that talks to the remote. It uses the owner's
// own sign-in and never waits for a question.
func (m *WorkspaceManager) remoteGit(ctx context.Context, dir string, args ...string) (stdout, stderr string, err error) {
	ctx, cancel := context.WithTimeout(ctx, pushTimeout)
	defer cancel()
	env := []string{"GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never"}
	if os.Getenv("GIT_SSH_COMMAND") == "" && os.Getenv("GIT_SSH") == "" && m.configValue(ctx, dir, "core.sshCommand") == "" {
		env = append(env, "GIT_SSH_COMMAND=ssh -oBatchMode=yes")
	}
	return runQuiet(ctx, dir, env, "git", args...)
}

func runQuiet(ctx context.Context, dir string, env []string, name string, args ...string) (stdout, stderr string, err error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	cmd.WaitDelay = 5 * time.Second // A helper program may keep the output open.
	var out, said bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &said
	if err = cmd.Run(); err == nil {
		return out.String(), said.String(), nil
	}
	if ctx.Err() != nil {
		return "", "", fmt.Errorf("%s did not answer in time", name)
	}
	text := strings.TrimSpace(said.String())
	if text == "" {
		text = strings.TrimSpace(out.String())
	}
	if text == "" {
		text = err.Error()
	}
	return "", "", fmt.Errorf("%s: %s", name, text)
}

var (
	urlUser = regexp.MustCompile(`://[^/@\s]+@`)
	scpURL  = regexp.MustCompile(`^(?:[^/@\s]+@)?([^/:\s]+):([^\\].*)$`)
)

func hideURLUsers(text string) string { return urlUser.ReplaceAllString(text, "://") }

// shownURL turns a remote's address into "host/owner/name", which the GitHub
// CLI also accepts. It never holds a user name or a password.
func shownURL(remote string) string {
	if u, err := url.Parse(remote); err == nil && u.Host != "" {
		return u.Hostname() + strings.TrimSuffix(strings.TrimSuffix(u.Path, "/"), ".git")
	}
	if parts := scpURL.FindStringSubmatch(remote); parts != nil {
		return parts[1] + "/" + strings.TrimSuffix(strings.TrimPrefix(parts[2], "/"), ".git")
	}
	return hideURLUsers(remote)
}
