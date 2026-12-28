package orchestration

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// commitBridge links two services in one process, as the laptop "here" sees it.
type commitBridge struct {
	*inProcessPeerBridge
	sent, got atomic.Int64
	old       bool
	proof     atomic.Int64
	cutBody   atomic.Bool  // the next result breaks off in the middle
	cutSends  atomic.Int64 // so many next transfers to there break off after half a file
	released  atomic.Int64
	cutProof  atomic.Int64
}

// half gives the first half of a file and then breaks off, while cuts are left.
func (b *commitBridge) half(r io.Reader, p FilePart) io.Reader {
	if b.cutSends.Add(-1) < 0 {
		return r
	}
	return io.MultiReader(io.LimitReader(r, max(1, (p.Size-p.Offset)/2)), brokenReader{})
}

func (b *commitBridge) ReceivedPart(ctx context.Context, id, project, attempt, digest string) (int64, error) {
	p, err := b.peer(id)
	if err != nil {
		return 0, err
	}
	return p.Remote().ReceivedPart(ctx, "here", project, attempt, digest, true)
}

func (b *commitBridge) Capabilities(ctx context.Context, id string) (RemoteCapabilities, error) {
	c, err := b.inProcessPeerBridge.Capabilities(ctx, id)
	c.TakesCommits = c.TakesCommits && !b.old
	return c, err
}

func (b *commitBridge) Laptops(ctx context.Context) []RemoteCapabilities {
	c, err := b.Capabilities(ctx, "there")
	if err != nil {
		return nil
	}
	c.DeviceID, c.DeviceName = "there", "Studio"
	return []RemoteCapabilities{c}
}

func (b *commitBridge) HaveCommits(ctx context.Context, id, project string) ([]string, error) {
	p, err := b.peer(id)
	if err != nil {
		return nil, err
	}
	return p.Remote().HaveCommits(ctx, "here", project, true)
}

func (b *commitBridge) SendCommits(ctx context.Context, id string, c CommitBundle, r io.Reader) error {
	p, err := b.peer(id)
	if err != nil {
		return err
	}
	return p.Remote().ImportCommits(ctx, "here", c, true, countReader{b.half(r, c.Part), &b.sent})
}

func (b *commitBridge) SendProof(ctx context.Context, id string, f ProofFile, r io.Reader) error {
	p, err := b.peer(id)
	if err != nil {
		return err
	}
	b.proof.Add(1)
	return p.Remote().ImportProof(ctx, "here", f, true, b.half(r, f.Part))
}

func (b *commitBridge) ReceiveCommits(ctx context.Context, id, attempt string, offset int64, tag string) (io.ReadCloser, int64, string, error) {
	p, err := b.peer(id)
	if err != nil {
		return nil, 0, "", err
	}
	path, err := p.Remote().ExportCommits(ctx, "here", attempt)
	if err != nil {
		return nil, 0, "", err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, "", err
	}
	st, err := f.Stat()
	if err != nil {
		return nil, 0, "", err
	}
	now := st.ModTime().String()
	if tag != now {
		offset = 0
	}
	_, err = f.Seek(offset, io.SeekStart)
	var r io.Reader = f
	if b.cutBody.Swap(false) {
		r = io.MultiReader(io.LimitReader(f, st.Size()/2), brokenReader{})
	}
	return struct {
		io.Reader
		io.Closer
	}{countReader{r, &b.got}, f}, offset, now, err
}

func (b *commitBridge) ReadEvidence(ctx context.Context, id, path string) (io.ReadCloser, error) {
	p, err := b.peer(id)
	if err != nil {
		return nil, err
	}
	part := strings.Split(path, "/") // /v1/peer/orchestration/attempts/<attempt>/evidence/<id>
	f, e, err := p.RemoteEvidence(ctx, "here", part[5], part[7])
	if err != nil {
		return nil, err
	}
	var r io.Reader = f
	if b.cutProof.Add(-1) >= 0 {
		r = io.MultiReader(io.LimitReader(f, e.Size/2), brokenReader{})
	}
	return struct {
		io.Reader
		io.Closer
	}{r, f}, nil
}

func (b *commitBridge) ReleaseEvidence(ctx context.Context, id, attempt string) error {
	p, err := b.peer(id)
	if err != nil {
		return err
	}
	b.released.Add(1)
	_, _, err = p.RemoteEvidence(ctx, "here", attempt, "")
	return err
}

type brokenReader struct{}

func (brokenReader) Read([]byte) (int, error) { return 0, errors.New("connection lost") }

type countReader struct {
	r io.Reader
	n *atomic.Int64
}

func (c countReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	return n, err
}

type linkedRun struct {
	*resultRun
	there *Service
	links *commitBridge
	mu    sync.Mutex
	paths []string // the worktrees used there
}

// newLinkedRun runs the work step "w" of a task on the laptop "there", and the
// review here.
func newLinkedRun(t *testing.T, dir string, work func(dir string, req ExecutionRequest)) *linkedRun {
	t.Helper()
	l := &linkedRun{}
	l.resultRun = newResultRun(t, dir, func(string, ExecutionRequest) { t.Error("the step ran on this laptop") })
	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("worker", fullCaps(false), func(ctx context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		l.mu.Lock()
		l.paths = append(l.paths, req.WorktreePath)
		l.mu.Unlock()
		if req.Workspace != req.WorktreePath || strings.Contains(formatScopedPrompt(req), dir) {
			t.Errorf("a path of the other laptop reached the worker: %s", formatScopedPrompt(req))
		}
		work(req.WorktreePath, req)
		return ExecutionStatus{State: "completed", Summary: "done"}, ctx.Err()
	}))
	l.there = NewService(ServiceOptions{Adapters: reg, LocalDeviceID: "there", EvidenceHome: t.TempDir(), Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 4}})})
	t.Cleanup(func() { l.there.Close() })
	l.links = &commitBridge{inProcessPeerBridge: &inProcessPeerBridge{peers: map[string]*Service{"there": l.there}, offline: map[string]bool{}}}
	l.svc.linkPoll = 10 * time.Millisecond
	l.svc.SetPeerTransport(l.links, "here")
	return l
}

func (l *linkedRun) create(scopePaths []string, checks ...StageGate) Task {
	l.t.Helper()
	task, err := l.svc.CreateTask(l.t.Context(), l.scope, "owner", CreateTaskRequest{
		Title: "Result", Brief: "Make it", Workspace: l.dir, Autonomy: AutonomyAuto, DoneWhen: []DoneWhenItem{goalItem("ok")},
		Plan: &Plan{Nodes: []PlanNode{
			{ID: "w", Title: "Work", Kind: "work", Role: RoleWorker, Assignee: "worker", DeviceID: "there", StageID: StageInProgress, ScopePaths: scopePaths, Checks: checks},
			{ID: "r", Title: "Review", Kind: "review", Role: RoleReviewer, Assignee: "reviewer", StageID: StageReview, DependsOn: []string{"w"}},
		}},
	})
	if err != nil {
		l.t.Fatal(err)
	}
	return task
}

func (l *linkedRun) wantClean() {
	l.t.Helper()
	for _, p := range l.paths {
		if !contained(l.there.Remote().linkedRoot(), p) {
			l.t.Fatalf("the worker used %s, outside Lana's own folder", p)
		}
		deadline := time.Now().Add(2 * time.Second)
		for {
			if _, err := os.Stat(p); os.IsNotExist(err) {
				break
			} else if time.Now().After(deadline) {
				l.t.Fatalf("%s is still there", p)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	if refs := runGit(l.t, l.svc.workspace.store(l.t.Context(), l.dir), "for-each-ref", "refs/lana"); refs != "" {
		l.t.Fatalf("refs left behind: %s", refs)
	}
}

func TestLinkedStepSingleRepo(t *testing.T) {
	repo := initTempGitRepo(t)
	start := runGit(t, repo, "rev-parse", "HEAD")
	var bases []string
	l := newLinkedRun(t, repo, func(wt string, req ExecutionRequest) {
		bases = append(bases, runGit(t, wt, "rev-parse", "HEAD"))
		putFile(t, filepath.Join(wt, "src", "a.txt"), readFile(t, filepath.Join(wt, "src", "a.txt"))+"made there\n")
	})
	task := l.settle(l.create([]string{"src/"}, StageGate{ID: "c", Kind: "automated_check", Name: "file", Required: true, Command: "grep -q 'made there' src/a.txt"}))
	l.wantDone(task, resultInProject)
	if !slices.Equal(bases, []string{start}) {
		t.Fatalf("the step started from %v, expected %s", bases, start)
	}
	if got := readFile(t, filepath.Join(repo, "src", "a.txt")); got != "(missing)made there\n" {
		t.Fatalf("result %q", got)
	}
	if got := task.Attempts[0]; got.DeviceID != "there" || !slices.Equal(got.ChangedFiles, []string{"src/a.txt"}) || got.CandidateRef == "" {
		t.Fatalf("attempt %+v", got)
	}
	l.wantClean()

	// The next task sends only what is new.
	first := l.links.sent.Load()
	for i := range 40 {
		putFile(t, filepath.Join(repo, "old", string(rune('a'+i%26))+strings.Repeat("x", i)), strings.Repeat("history ", i))
	}
	task = l.settle(l.create([]string{"src/"}))
	l.wantDone(task, resultInProject)
	if sent := l.links.sent.Load() - first; sent <= 0 || sent > 2*first {
		t.Fatalf("the second task sent %d bytes, the first %d", sent, first)
	}
	l.wantClean()
}

// The owner put the reviewer of the stage on the other laptop.
func TestLinkedReview(t *testing.T) {
	repo := initTempGitRepo(t)
	l := newLinkedRun(t, repo, func(wt string, _ ExecutionRequest) { putFile(t, filepath.Join(wt, "src", "a.txt"), "made there\n") })
	reviews := 0
	l.there.adapters.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		reviews++
		if got := readFile(t, filepath.Join(req.WorktreePath, "src", "a.txt")); got != "made there\n" {
			t.Errorf("the reviewer sees %q", got)
		}
		proof, err := os.ReadDir(filepath.Join(filepath.Dir(req.EvidenceDir), "review"))
		if err != nil || len(proof) == 0 {
			t.Errorf("the reviewer has no proof: %v", err)
		}
		return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "met", "ok")}, nil
	}))
	boards, err := l.svc.ListBoards(t.Context(), l.scope.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	stages := cloneJSON(boards[0].Stages)
	for i := range stages {
		if stages[i].ID == StageReview {
			stages[i].RolePolicies = map[string]*RolePolicy{RoleReviewer: {Role: RoleReviewer, Mode: "fixed", FixedChoiceID: "reviewer", Choices: []StageChoice{{ID: "reviewer", ProfileID: "reviewer", DeviceID: "there"}}}}
		}
	}
	edit := BoardEditRequest{ExpectedRevision: boards[0].Revision, Stages: stages}
	preview, err := l.svc.PreviewBoardEdit(t.Context(), l.scope.ProjectID, boards[0].ID, "owner", edit)
	if err != nil {
		t.Fatal(err)
	}
	edit.CommandID, edit.PreviewID, edit.MigrationScope = "route", preview.ID, MigrationActive
	if _, err := l.svc.ApplyBoardEdit(t.Context(), l.scope.ProjectID, boards[0].ID, "owner", edit); err != nil {
		t.Fatal(err)
	}
	task := l.settle(l.create([]string{"src/"}))
	l.wantDone(task, resultInProject)
	if last := task.Attempts[len(task.Attempts)-1]; reviews != 1 || last.NodeID != "r" || last.DeviceID != "there" {
		t.Fatalf("%d reviews there, last attempt %+v", reviews, last)
	}
	out, err := l.svc.ReadAttemptOutput(t.Context(), l.scope, task.ID, task.Attempts[len(task.Attempts)-1].ID, 0)
	if err != nil || !strings.Contains(out.Text, "```lana-review") {
		t.Fatalf("the output here lacks the answer: %q %v", out.Text, err)
	}
	if l.links.proof.Load() == 0 {
		t.Fatal("no proof was sent")
	}
	if left, _ := filepath.Glob(filepath.Join(l.there.Remote().linkedRoot(), "*", "*", "*"+proofSuffix)); len(left) != 0 {
		t.Fatalf("proof left behind: %v", left)
	}
	l.wantClean()
}

func TestImportProofTrustsNothing(t *testing.T) {
	l := newLinkedRun(t, initTempGitRepo(t), func(string, ExecutionRequest) {})
	r := l.there.Remote()
	good := ProofFile{Project: "p", Attempt: "att_1", ID: "ev_1"}
	put := func(peer string, f ProofFile, allow bool) error {
		return r.ImportProof(t.Context(), peer, f, allow, strings.NewReader("proof"))
	}
	if err := put("here", good, true); err != nil {
		t.Fatal(err)
	}
	if put("here", good, false) == nil || put("..", good, true) == nil {
		t.Fatal("accepted while switched off, or from a bad laptop name")
	}
	for _, f := range []ProofFile{{Project: "..", Attempt: "att_1", ID: "ev_1"}, {Project: "p", Attempt: "../x", ID: "ev_1"}, {Project: "p", Attempt: "att_1", ID: "../../x"}} {
		if put("here", f, true) == nil {
			t.Errorf("accepted %+v", f)
		}
	}
	if err := l.there.store.SaveRemoteReceipt(t.Context(), RemoteAttemptReceipt{AttemptID: "att_1", State: "running"}); err != nil {
		t.Fatal(err)
	}
	if put("here", good, true) == nil {
		t.Error("changed the proof of a step that already started")
	}
}

func TestLinkedStepManyRepos(t *testing.T) {
	root := newRoot(t)
	l := newLinkedRun(t, root, func(wt string, req ExecutionRequest) {
		entries, _ := os.ReadDir(wt)
		for _, e := range entries {
			if e.Name() == "big" || e.Name() == ".env" {
				t.Errorf("the step sees %s", e.Name())
			}
		}
		changesBoth(t)(wt, req)
	})
	task := l.settle(l.create([]string{"api/", "web/"}))
	l.wantDone(task, resultInProject)
	if readFile(t, filepath.Join(root, "api", "main.txt")) != "api\nnew route\n" || readFile(t, filepath.Join(root, "web", "pages", "home.txt")) != "home\n" {
		t.Fatal("the result is not in the folder")
	}
	for name, want := range map[string]string{"api": "2", "web": "2", "big": "1"} {
		if got := runGit(t, filepath.Join(root, name), "rev-list", "--count", "HEAD"); got != want {
			t.Fatalf("%s has %s commits", name, got)
		}
	}
	l.wantClean()
}

func TestLinkedStepsJoinLocalSteps(t *testing.T) {
	repo := initTempGitRepo(t)
	l := newLinkedRun(t, repo, func(wt string, _ ExecutionRequest) { putFile(t, filepath.Join(wt, "there.txt"), "there\n") })
	l.work = func(wt string, req ExecutionRequest) {
		if req.NodeID == "last" && readFile(t, filepath.Join(wt, "there.txt")) != "there\n" {
			t.Error("a later local step does not see the work of the other laptop")
		}
		putFile(t, filepath.Join(wt, req.NodeID+".txt"), "here\n")
	}
	node := func(id, laptop string, after ...string) PlanNode {
		return PlanNode{ID: id, Title: id, Kind: "work", Role: RoleWorker, Assignee: "worker", DeviceID: laptop, StageID: StageInProgress, DependsOn: after}
	}
	task, err := l.svc.CreateTask(t.Context(), l.scope, "owner", CreateTaskRequest{
		Title: "Join", Brief: "Join", Workspace: repo, Autonomy: AutonomyAuto, DoneWhen: []DoneWhenItem{goalItem("ok")},
		Plan: &Plan{Nodes: []PlanNode{node("here", ""), node("there", "there"), node("last", "", "here", "there"),
			{ID: "r", Title: "Review", Kind: "review", Role: RoleReviewer, Assignee: "reviewer", StageID: StageReview, DependsOn: []string{"last"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	l.wantDone(l.settle(task), resultInProject)
	for f, want := range map[string]string{"here.txt": "here\n", "there.txt": "there\n", "last.txt": "here\n"} {
		if got := readFile(t, filepath.Join(repo, f)); got != want {
			t.Fatalf("%s holds %q", f, got)
		}
	}
	l.wantClean()
}

func TestLinkedStepOutsideScopeAndFailedCheck(t *testing.T) {
	repo := initTempGitRepo(t)
	l := newLinkedRun(t, repo, func(wt string, _ ExecutionRequest) { putFile(t, filepath.Join(wt, "other.txt"), "x\n") })
	task := l.settle(l.create([]string{"src/"}))
	if a := task.Attempts[0]; a.State != "failed" || !strings.Contains(a.Error, "out-of-scope") {
		t.Fatalf("attempt %+v", a)
	}
	task = l.settle(l.create(nil, StageGate{ID: "c", Kind: "automated_check", Name: "never", Required: true, Command: "exit 3"}))
	if a := task.Attempts[0]; a.State != "failed" || !strings.Contains(a.Error, "exit 3") {
		t.Fatalf("attempt %+v", a)
	}
	l.wantClean()
}

// A task with one step and no goals works in the folder of the owner when it
// runs here. On another laptop it must not touch the owner's own changes.
func TestLinkedStepLeavesTheFolderOfTheOwner(t *testing.T) {
	repo := initTempGitRepo(t)
	putFile(t, filepath.Join(repo, "draft.txt"), "not committed\n")
	l := newLinkedRun(t, repo, func(wt string, _ ExecutionRequest) { putFile(t, filepath.Join(wt, "a.txt"), "a\n") })
	task, err := l.svc.CreateTask(t.Context(), l.scope, "owner", CreateTaskRequest{
		Title: "One", Brief: "One", Workspace: repo, Autonomy: AutonomyAuto,
		Plan: &Plan{Nodes: []PlanNode{{ID: "w", Title: "Work", Kind: "work", Role: RoleWorker, Assignee: "worker", DeviceID: "there", StageID: StageInProgress}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	task = waitForTaskState(t, l.svc, l.scope, task.ID, func(tk Task) bool { return len(tk.Attempts) > 0 && tk.Attempts[0].State != "running" })
	if a := task.Attempts[0]; a.State != "completed" || a.WorktreePath == "" || a.WorktreePath == repo {
		t.Fatalf("attempt %+v", a)
	}
	if got := readFile(t, filepath.Join(repo, "draft.txt")); got != "not committed\n" {
		t.Fatalf("the draft holds %q", got)
	}
	l.wantClean()
}

func TestLinkedStepSurvivesDisconnect(t *testing.T) {
	repo := initTempGitRepo(t)
	started, finish := make(chan struct{}, 1), make(chan struct{})
	var runs atomic.Int32
	l := newLinkedRun(t, repo, func(wt string, _ ExecutionRequest) {
		runs.Add(1)
		started <- struct{}{}
		<-finish
		putFile(t, filepath.Join(wt, "a.txt"), "a\n")
	})
	task := l.create(nil)
	<-started
	l.links.setOffline("there", true)
	waitForTaskState(t, l.svc, l.scope, task.ID, func(tk Task) bool { return tk.Plan.Nodes[0].Disconnected })
	close(finish)
	l.links.cutBody.Store(true) // The first transfer of the result breaks off too.
	l.links.setOffline("there", false)
	task = l.settle(task)
	l.wantDone(task, resultInProject)
	if runs.Load() != 1 || task.Attempts[0].Disconnected || task.Plan.Nodes[0].Disconnected || readFile(t, filepath.Join(repo, "a.txt")) != "a\n" {
		t.Fatalf("runs %d, attempt %+v", runs.Load(), task.Attempts[0])
	}
	l.wantClean()
}

func TestLinkedStepSurvivesRestart(t *testing.T) {
	repo := initTempGitRepo(t)
	started, finish := make(chan struct{}, 1), make(chan struct{})
	l := newLinkedRun(t, repo, func(wt string, _ ExecutionRequest) {
		started <- struct{}{}
		<-finish
		putFile(t, filepath.Join(wt, "a.txt"), "a\n")
	})
	task := l.create(nil)
	<-started
	l.svc.Close()
	again := NewService(ServiceOptions{Store: l.svc.store, Adapters: l.svc.adapters, LocalDeviceID: "here", Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 4}})})
	t.Cleanup(func() { again.Close() })
	again.linkPoll = 10 * time.Millisecond
	if err := again.ReconcileOnStartup(t.Context()); err != nil {
		t.Fatal(err)
	}
	close(finish)
	again.SetPeerTransport(l.links, "here") // The links come up after the start.
	l.svc = again
	task = l.settle(task)
	l.wantDone(task, resultInProject)
	if len(l.paths) != 1 || readFile(t, filepath.Join(repo, "a.txt")) != "a\n" {
		t.Fatalf("runs %v", l.paths)
	}
}

func TestLinkedStepCancel(t *testing.T) {
	for _, offline := range []bool{false, true} {
		repo := initTempGitRepo(t)
		started, stop := make(chan struct{}, 1), make(chan struct{})
		l := newLinkedRun(t, repo, func(string, ExecutionRequest) { started <- struct{}{}; <-stop })
		task := l.create(nil)
		<-started
		l.links.setOffline("there", offline)
		task, err := l.svc.PerformTaskAction(t.Context(), l.scope, task.ID, "owner", TaskActionRequest{Action: "cancel"})
		if err != nil {
			t.Fatal(err)
		}
		if offline {
			if task.State != TaskCanceling {
				t.Fatalf("state %s while the laptop is offline", task.State)
			}
			l.links.setOffline("there", false)
		}
		waitForTaskState(t, l.svc, l.scope, task.ID, func(tk Task) bool { return tk.State == TaskCanceled })
		close(stop)
		l.wantClean()
	}
}

func TestLinkedLaptopRestartFailsItsRun(t *testing.T) {
	s := NewService(ServiceOptions{LocalDeviceID: "there", EvidenceHome: t.TempDir()})
	defer s.Close()
	rec := RemoteAttemptReceipt{AttemptID: "att_1", AuthorityDevice: "here", DispatchKey: "k", Generation: 1, State: "running", CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := s.store.SaveRemoteReceipt(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
	got, err := s.Remote().HandleStatus(t.Context(), "att_1")
	if err != nil || got.State != "failed" || got.Error != linkedRestart {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestLinkedStepRefusals(t *testing.T) {
	nothing := func(string, ExecutionRequest) {}
	t.Run("too large", func(t *testing.T) {
		l := newLinkedRun(t, initTempGitRepo(t), nothing)
		l.svc.maxBundle = 64
		if task := l.settle(l.create(nil)); !strings.Contains(task.Attempts[0].Error, "larger than") {
			t.Fatalf("%+v", task.Attempts[0])
		}
	})
	t.Run("too large there", func(t *testing.T) {
		l := newLinkedRun(t, initTempGitRepo(t), nothing)
		l.there.maxBundle = 64
		if task := l.settle(l.create(nil)); !strings.Contains(task.Attempts[0].Error, "larger than") {
			t.Fatalf("%+v", task.Attempts[0])
		}
	})
	t.Run("older version", func(t *testing.T) {
		l := newLinkedRun(t, initTempGitRepo(t), nothing)
		l.links.old = true
		task := l.settle(l.create(nil))
		if !strings.Contains(task.Reason, "too old") || len(task.Attempts) != 1 {
			t.Fatalf("%q %+v", task.Reason, task.Attempts)
		}
	})
	t.Run("offline", func(t *testing.T) {
		l := newLinkedRun(t, initTempGitRepo(t), nothing)
		l.links.setOffline("there", true)
		old := transportWait
		transportWait = time.Millisecond
		t.Cleanup(func() { l.svc.Close(); transportWait = old })
		stop := make(chan struct{})
		defer close(stop)
		go func() {
			for {
				select {
				case <-stop:
					return
				case <-time.After(5 * time.Millisecond):
					l.svc.Tick(context.Background())
				}
			}
		}()
		task := l.settle(l.create(nil))
		if !strings.Contains(task.Reason, "offline") || len(task.Attempts) != maxTransportTries {
			t.Fatalf("%q after %d tries", task.Reason, len(task.Attempts))
		}
	})
	t.Run("no git", func(t *testing.T) {
		l := newLinkedRun(t, t.TempDir(), nothing)
		if task := l.settle(l.create(nil)); !strings.Contains(l.pending(task).Reason, "no Git commit") {
			t.Fatalf("%q", task.Reason)
		}
	})
	t.Run("shallow", func(t *testing.T) {
		repo := initTempGitRepo(t)
		runGit(t, repo, "commit", "-q", "--allow-empty", "-m", "two")
		shallow := filepath.Join(t.TempDir(), "shallow")
		runGit(t, repo, "clone", "-q", "--depth=1", "file://"+repo, shallow)
		l := newLinkedRun(t, shallow, nothing)
		if task := l.settle(l.create(nil)); !strings.Contains(task.Attempts[0].Error, "--unshallow") {
			t.Fatalf("%+v", task.Attempts[0])
		}
	})
}

func TestLinkedCommitsStayWithTheirPeer(t *testing.T) {
	repo := initTempGitRepo(t)
	hold := make(chan struct{})
	started := make(chan string, 1)
	l := newLinkedRun(t, repo, func(wt string, req ExecutionRequest) {
		started <- req.AttemptID
		<-hold
		putFile(t, filepath.Join(wt, "a.txt"), "a\n")
	})
	l.create(nil)
	attempt := <-started
	there := l.there.Remote()
	head := runGit(t, repo, "rev-parse", "HEAD")
	project := linkedProject(l.scope)
	ctx := t.Context()

	if have, err := there.HaveCommits(ctx, "here", project, true); err != nil || !slices.Equal(have, []string{head}) {
		t.Fatalf("have %v %v", have, err)
	}
	if have, err := there.HaveCommits(ctx, "stranger", project, true); err != nil || len(have) != 0 {
		t.Fatalf("another laptop sees %v %v", have, err)
	}
	for _, peer := range []string{"here", "stranger", ""} {
		if _, err := there.ExportCommits(ctx, peer, attempt); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%q reads a running attempt: %v", peer, err)
		}
	}
	dispatch := RemoteDispatchRequest{OwnWorktree: true, AuthorityDevice: "stranger", AttemptID: "att_x", DispatchKey: "k", Generation: 1, Scope: l.scope, Executor: "worker", BaseRef: head}
	code := func(req RemoteDispatchRequest, inbound bool) string {
		_, err := there.HandleDispatch(ctx, req, inbound, []string{repo})
		var ce *CodedError
		errors.As(err, &ce)
		if ce == nil {
			t.Fatalf("no coded refusal: %v", err)
		}
		return ce.Code
	}
	if got := code(dispatch, true); got != "commits_missing" {
		t.Fatalf("another laptop starts from a commit it never sent: %s", got)
	}
	dispatch.AuthorityDevice = "here"
	if got := code(dispatch, false); got != "inbound_off" {
		t.Fatal(got)
	}
	for name, change := range map[string]func(*RemoteDispatchRequest){
		"path":       func(r *RemoteDispatchRequest) { r.WorkspacePath = repo },
		"base":       func(r *RemoteDispatchRequest) { r.BaseRef = "HEAD" },
		"option":     func(r *RemoteDispatchRequest) { r.BaseRef = "--all" },
		"repository": func(r *RemoteDispatchRequest) { r.Repos = []string{"../../outside"} },
		"attempt":    func(r *RemoteDispatchRequest) { r.AttemptID = "../att" },
		"laptop":     func(r *RemoteDispatchRequest) { r.AuthorityDevice = "../here" },
		"project":    func(r *RemoteDispatchRequest) { r.Scope.ProjectID = "x/../../../y" },
	} {
		bad := cloneJSON(dispatch)
		change(&bad)
		if got := code(bad, true); got != "invalid_request" {
			t.Errorf("%s: %s", name, got)
		}
	}
	close(hold)
}

func TestImportCommitsTrustsNothing(t *testing.T) {
	repo := initTempGitRepo(t)
	head := runGit(t, repo, "rev-parse", "HEAD")
	s := NewService(ServiceOptions{LocalDeviceID: "there", EvidenceHome: t.TempDir()})
	defer s.Close()
	pack := func(refs ...string) string {
		path := filepath.Join(t.TempDir(), "b")
		runGit(t, repo, append([]string{"bundle", "create", "-q", path}, refs...)...)
		return path
	}
	load := func(peer string, b CommitBundle, inbound bool, path string) error {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.Close() }()
		return s.Remote().ImportCommits(t.Context(), peer, b, inbound, f)
	}
	runGit(t, repo, "update-ref", "refs/lana/send/att_1", head)
	runGit(t, repo, "update-ref", "refs/heads/extra", head)
	good := pack("refs/lana/send/att_1", "refs/heads/extra")
	b := CommitBundle{Project: "project-p", Attempt: "att_1", Commit: head}

	if err := load("here", b, false, good); !errors.Is(err, ErrForbidden) {
		t.Fatalf("inbound is off: %v", err)
	}
	for name, bad := range map[string]CommitBundle{
		"project": {Project: "../p", Attempt: "att_1", Commit: head},
		"attempt": {Project: "p", Attempt: "../x", Commit: head},
		"option":  {Project: "p", Attempt: "--upload-pack=x", Commit: head},
		"commit":  {Project: "p", Attempt: "att_1", Commit: "HEAD"},
		"other":   {Project: "p", Attempt: "att_1", Commit: strings.Repeat("a", 40)},
	} {
		if err := load("here", bad, true, good); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := load("..", b, true, good); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("peer: %v", err)
	}
	junk := filepath.Join(t.TempDir(), "junk")
	putFile(t, junk, "not a bundle")
	if err := load("here", b, true, junk); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("junk: %v", err)
	}
	if err := load("here", b, true, good); err != nil {
		t.Fatal(err)
	}
	area, _ := s.Remote().linkedArea("here", "project-p")
	if refs := runGit(t, linkedRepo(area), "for-each-ref", "--format=%(refname)"); refs != "refs/lana/commits/"+head {
		t.Fatalf("refs %s", refs)
	}
	if hooks, _ := os.ReadDir(filepath.Join(linkedRepo(area), "hooks")); len(hooks) != 0 {
		t.Fatal("hooks exist")
	}

	// A worktree that nobody collected goes away, a running one stays.
	putFile(t, filepath.Join(area, "att_old-1", "f"), "x")
	if err := load("here", b, true, good); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(area, "att_old-1")); !os.IsNotExist(err) {
		t.Fatal("the forgotten worktree is still there")
	}
}

func TestCommandCodeCannotWorkWithoutSandbox(t *testing.T) {
	was := hasSandbox
	hasSandbox = func() bool { return false }
	t.Cleanup(func() { hasSandbox = was })
	reg := NewAdapterRegistry()
	reg.Register(NewCLIAdapter("command-code", "Command Code", "sh", fullCaps(false), nil))
	reg.Register(NewCLIAdapter("claude-code", "Claude Code", "sh", fullCaps(false), nil))
	s := NewService(ServiceOptions{LocalDeviceID: "there", Adapters: reg, EvidenceHome: t.TempDir(), DisableAutoExec: true})
	defer s.Close()
	links := &commitBridge{inProcessPeerBridge: &inProcessPeerBridge{peers: map[string]*Service{"there": s}, offline: map[string]bool{}}}
	s.SetPeerTransport(links, "here")

	laptops := s.Laptops(t.Context())
	if len(laptops) != 1 {
		t.Fatalf("laptops %+v", laptops)
	}
	if got := laptops[0].cannotRun("command-code", "Command Code", RoleWorker); !strings.Contains(got, "only change files on a Mac") {
		t.Fatalf("worker %q", got)
	}
	if got := laptops[0].cannotRun("command-code", "Command Code", RoleReviewer) + laptops[0].cannotRun("claude-code", "Claude Code", RoleWorker); got != "" {
		t.Fatalf("refused %q", got)
	}
	if _, err := s.laptopFor(laptops, "studio", "command-code", "Command Code", RoleWorker); err == nil {
		t.Fatal("the lead can place Command Code there")
	}
	if id, err := s.laptopFor(laptops, "studio", "claude-code", "Claude Code", RoleWorker); err != nil || id != "there" {
		t.Fatalf("%q %v", id, err)
	}
	choices, err := s.ListChoices(t.Context(), Scope{Kind: ScopeWorkbench, SpaceID: "s"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if lines := s.planLaptops(t.Context(), initTempGitRepo(t), choices); len(lines) != 1 || !strings.HasSuffix(lines[0], " (workers: claude-code; reviewers: claude-code, command-code)") {
		t.Fatalf("the lead sees %v", lines)
	}
	for _, role := range []string{RoleWorker, RoleReviewer} {
		list, _ := s.ListChoices(t.Context(), Scope{Kind: ScopeWorkbench, SpaceID: "s"}, role, "")
		for _, c := range list {
			if want := role == RoleReviewer || c.ID != "command-code"; c.Available != want {
				t.Fatalf("%s as %s: %v %q", c.ID, role, c.Available, c.Reason)
			}
		}
	}
}
