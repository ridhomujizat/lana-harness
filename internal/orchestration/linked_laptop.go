package orchestration

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"
)

// CommitTransport moves commits between linked laptops, besides the calls of
// PeerTransport.
type CommitTransport interface {
	PeerTransport
	// Laptops lists the linked laptops that are online and accept work.
	Laptops(ctx context.Context) []RemoteCapabilities
	HaveCommits(ctx context.Context, deviceID, project string) ([]string, error)
	SendCommits(ctx context.Context, deviceID string, b CommitBundle, r io.Reader) error
	// ReceiveCommits reads the result from the byte offset on, when the file
	// there still has this tag. It returns where the body starts and the tag.
	ReceiveCommits(ctx context.Context, deviceID, attemptID string, offset int64, tag string) (body io.ReadCloser, from int64, now string, err error)
	// ReceivedPart tells how much of a file the other laptop already has.
	ReceivedPart(ctx context.Context, deviceID, project, attempt, digest string) (int64, error)
	// SendProof brings a file that the reviewer there must look at.
	SendProof(ctx context.Context, deviceID string, p ProofFile, r io.Reader) error
}

func (s *Service) commitPeers() CommitTransport {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, _ := s.peers.(CommitTransport)
	return p
}

// Laptop is a linked laptop that is online, for the picker of a step.
type Laptop struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Reason tells why it takes no step at all.
	Reason string `json:"reason,omitempty"`
	// Tools are the executors that are installed there.
	Tools []string `json:"tools"`
	// CannotWork gives, by executor, why it can only review there.
	CannotWork map[string]string `json:"cannot_work"`
}

// Laptops lists the linked laptops that are online and accept work.
func (s *Service) Laptops(ctx context.Context) []Laptop {
	out := []Laptop{}
	p := s.commitPeers()
	if p == nil {
		return out
	}
	for _, c := range p.Laptops(ctx) {
		l := Laptop{ID: c.DeviceID, Name: c.DeviceName, Reason: c.refusal(), Tools: c.Executors, CannotWork: c.CannotWork}
		l.Tools = slices.DeleteFunc(slices.Clone(l.Tools), func(id string) bool { return id == "lana" })
		if l.CannotWork == nil {
			l.CannotWork = map[string]string{}
		}
		out = append(out, l)
	}
	return out
}

// cannotRun tells why the laptop cannot run this agent in this role.
func (l Laptop) cannotRun(executor, name, role string) string {
	switch {
	case l.Reason != "":
		return l.Reason
	case executor == "lana":
		return name + " is an agent of this laptop. Choose a tool such as Claude Code for " + l.Name
	case !slices.Contains(l.Tools, executor):
		return name + " is not installed on " + l.Name
	case role == RoleWorker:
		return l.CannotWork[executor]
	}
	return ""
}

// refusal tells why a laptop takes no step at all.
func (c RemoteCapabilities) refusal() string {
	switch {
	case !c.AllowInbound:
		return c.DeviceName + " does not accept work from linked laptops. Turn that on in Settings > Devices there"
	case !c.TakesCommits:
		return "Lana on " + c.DeviceName + " is too old to take a step. Update it there"
	}
	return ""
}

// laptopFor finds a linked laptop by its id or name for a step.
func (s *Service) laptopFor(laptops []Laptop, ref, executor, name, role string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" || ref == "local" || ref == s.LocalDeviceID() {
		return "", nil
	}
	if strings.EqualFold(ref, deviceAuto) {
		return deviceAuto, nil
	}
	for _, l := range laptops {
		// A lead sometimes copies the whole "id: name" of its list.
		if id, _, _ := strings.Cut(ref, ":"); l.ID == ref || l.ID == id || strings.EqualFold(l.Name, ref) {
			if reason := l.cannotRun(executor, name, role); reason != "" {
				return "", codedErr(ErrIncompatibleChoice, "laptop_cannot_run", reason, nil)
			}
			return l.ID, nil
		}
	}
	return "", codedErr(ErrIncompatibleChoice, "laptop_offline", fmt.Sprintf("the linked laptop %q is not online", ref), nil)
}

// stageLaptop is the laptop that the owner chose for an agent of a stage.
func stageLaptop(stages []Stage, stageID, role, profile string) string {
	for _, stage := range stages {
		rp := stage.RolePolicies[role]
		if stage.ID != stageID || rp == nil || profile == "" {
			continue
		}
		if i := slices.IndexFunc(rp.Choices, func(ch StageChoice) bool { return ch.ProfileID == profile }); i >= 0 {
			return rp.Choices[i].DeviceID
		}
	}
	return ""
}

// linkedLaptop runs one attempt on another laptop. The worktree of the attempt
// stays on this laptop as for a local step: Start sends its commit there, and
// Wait brings the new commit back into it. So the scope check, the checks, the
// review and the delivery do not differ from a local step.
type linkedLaptop struct {
	svc    *Service
	scope  Scope
	node   PlanNode
	att    Attempt
	sent   bool
	refuse error // why the other laptop may not know the attempt
	log    io.Writer
	tag    string // of the file whose first part is here
}

// canSendWork reports whether a step can go to a laptop without a mapped folder.
func (s *Service) canSendWork(ctx context.Context, workspace string) bool {
	s.mu.RLock()
	starting := s.peers == nil // The links come up a moment after the daemon.
	s.mu.RUnlock()
	return (starting || s.commitPeers() != nil) && workspace != "" && (s.workspace.CommitSHA(ctx, workspace) != "" || s.workspace.isRoot(ctx, workspace))
}

// linkedReady tells why the other laptop cannot take the attempt now. It gives
// the link a moment, because after a restart it is not up yet.
func (s *Service) linkedReady(ctx context.Context, node PlanNode, att Attempt) string {
	var caps RemoteCapabilities
	for try := 0; ; try++ {
		if peers := s.commitPeers(); peers != nil {
			var err error
			if caps, err = peers.Capabilities(ctx, att.DeviceID); err == nil && caps.Online {
				break
			}
		}
		if try == 20 || !sleep(ctx, s.linkPoll) {
			return "The laptop for this step is offline. Connect it in Settings > Devices, then try again."
		}
	}
	name := att.Executor
	if a, ok := s.adapters.Get(att.Executor); ok {
		name = a.Name()
	}
	l := Laptop{Name: caps.DeviceName, Reason: caps.refusal(), Tools: caps.Executors, CannotWork: caps.CannotWork}
	if reason := l.cannotRun(att.Executor, name, executionRole(node)); reason != "" {
		return reason + "."
	}
	return ""
}

func (l *linkedLaptop) ID() string   { return l.att.Executor }
func (l *linkedLaptop) Name() string { return l.att.Executor }
func (l *linkedLaptop) Capabilities() AdapterCapabilities {
	return AdapterCapabilities{Roles: []string{RoleWorker, RoleReviewer}, Start: true, Observe: true, Stop: true, Changes: true, Usage: true}
}
func (l *linkedLaptop) Available(context.Context) (bool, string) { return true, "" }
func (l *linkedLaptop) Observe(context.Context, ExecutionHandle) (ExecutionStatus, error) {
	return ExecutionStatus{State: "running"}, nil
}

var errLinkedControl = errors.New("a step on another laptop can only be stopped")

func (l *linkedLaptop) Steer(context.Context, ExecutionHandle, string) error { return errLinkedControl }
func (l *linkedLaptop) TakeOver(context.Context, ExecutionHandle) error      { return errLinkedControl }
func (l *linkedLaptop) GiveBack(context.Context, ExecutionHandle) error      { return errLinkedControl }

// Stop does nothing: PerformTaskAction sends the fenced cancel itself.
func (l *linkedLaptop) Stop(context.Context, ExecutionHandle) error { return nil }

// Reconcile continues an attempt after a restart once its worktree was made.
// Before that nothing was sent.
func (l *linkedLaptop) Reconcile(context.Context, string, string) (ExecutionStatus, bool, error) {
	return ExecutionStatus{State: "running"}, l.att.TaskOwnedWorktree, nil
}

func (l *linkedLaptop) Start(ctx context.Context, req ExecutionRequest) (ExecutionHandle, error) {
	s, peers := l.svc, l.svc.commitPeers()
	handle := ExecutionHandle{Workspace: req.Workspace, WorktreePath: req.WorktreePath, TaskStarted: true}
	if peers == nil {
		return handle, ErrDeviceOffline
	}
	dir := req.WorktreePath
	base := s.workspace.CommitSHA(ctx, dir)
	if base == "" {
		return handle, errors.New("this step has no commit to send to the other laptop")
	}
	l.log = req.Log
	say := l.say
	bundle := CommitBundle{Project: linkedProject(l.scope), Attempt: l.att.ID, Commit: base}
	have, err := peers.HaveCommits(ctx, l.att.DeviceID, bundle.Project)
	if err != nil {
		return handle, fmt.Errorf("ask the other laptop for its commits: %w", err)
	}
	path, err := s.workspace.writeBundle(ctx, dir, l.att.ID, base, have, s.maxBundle)
	if err != nil {
		return handle, err
	}
	if path != "" {
		err := sendFile(path, func(f *os.File) error {
			return l.sendPart(ctx, peers, bundle.Project, f, func(p FilePart, r io.Reader) error {
				bundle.Part = p
				return peers.SendCommits(ctx, l.att.DeviceID, bundle, r)
			})
		})
		if err != nil {
			return handle, fmt.Errorf("send the commits to the other laptop: %w", err)
		}
	}
	r := RemoteDispatchRequest{
		OwnWorktree: true, BaseRef: base, Repos: s.workspace.sparseRepos(ctx, dir), Scope: l.scope, TaskID: l.att.TaskID,
		StructuredReview: req.StructuredReview, AttemptID: l.att.ID, NodeID: l.node.ID, AuthorityDevice: s.LocalDeviceID(),
		DispatchKey: l.att.DispatchKey, Generation: l.att.LeaseGeneration, Executor: l.att.Executor, ProfileID: l.att.ProfileID,
		ProviderID: l.att.ProviderID, ModelID: l.att.ModelID, Effort: l.att.Effort, Title: req.Title, Goal: req.Goal,
		Instructions: req.Instructions, ScopePaths: req.ScopePaths, AcceptanceCriteria: req.AcceptanceCriteria,
	}
	s.addRemoteEvidence(ctx, &r, l.node)
	r.Role, r.Checks = req.Role, nil // The checks run here, on the commit that comes back.
	for _, e := range r.ReviewEvidence {
		if e.Kind == "link" {
			continue
		}
		f, err := s.evidence.open(l.att.TaskID, e)
		if err != nil {
			return handle, fmt.Errorf("read the proof %q: %w", e.Title, err)
		}
		err = l.sendPart(ctx, peers, bundle.Project, f, func(p FilePart, r io.Reader) error {
			return peers.SendProof(ctx, l.att.DeviceID, ProofFile{Project: bundle.Project, Attempt: l.att.ID, ID: e.ID, Part: p}, r)
		})
		_ = f.Close()
		if err != nil {
			return handle, fmt.Errorf("send the proof to the other laptop: %w", err)
		}
	}
	if req.PriorDiagnostic != "" {
		r.Instructions = strings.TrimSpace(r.Instructions + "\nPrior diagnostic to fix: " + req.PriorDiagnostic)
	}
	for {
		if l.canceling(ctx) {
			return handle, context.Canceled
		}
		l.sent = true
		_, err = peers.Dispatch(ctx, l.att.DeviceID, r)
		var ce *CodedError
		if !errors.As(err, &ce) || ce.Code != "destination_capacity" {
			break
		}
		l.sent = false
		say("The other laptop is busy. This step starts there when it has room.")
		if !sleep(ctx, 5*s.linkPoll) {
			return handle, ctx.Err()
		}
	}
	if errors.Is(err, ErrForbidden) || errors.Is(err, ErrInvalidInput) || errors.Is(err, ErrIncompatibleChoice) {
		l.sent = false
		return handle, err
	}
	// After any other error the attempt may still run there. Wait asks.
	l.refuse = err
	say("This step runs on another laptop. Its result comes back here when it ends.")
	return handle, nil
}

func sendFile(path string, send func(*os.File) error) error {
	defer func() { _ = os.Remove(path) }()
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return send(f)
}

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// canceling reports whether the owner canceled the attempt here.
func (l *linkedLaptop) canceling(ctx context.Context) bool {
	t, err := l.svc.store.GetTask(ctx, l.scope.Key(), l.att.TaskID)
	return err == nil && slices.ContainsFunc(t.Attempts, func(a Attempt) bool {
		return a.ID == l.att.ID && (a.State == "canceling" || a.State == "canceled")
	})
}

// say adds a line to the output of the step.
func (l *linkedLaptop) say(text string) {
	if l.log != nil {
		_, _ = io.WriteString(l.log, text+"\n")
	}
}

// Wait follows the attempt until it ends. An offline laptop keeps the attempt:
// a second writer never starts, and the result comes when the laptop is back.
func (l *linkedLaptop) Wait(ctx context.Context, handle ExecutionHandle) (ExecutionStatus, error) {
	s := l.svc
	away, failed, down := 0, 0, l.att.Disconnected
	for ; ; away++ {
		if away == 3 && !down {
			down = true
			s.markRemoteDisconnectedOrFailed(l.scope, l.att.TaskID, l.att.ID, l.node.ID, true, "The laptop for this step is offline. The step continues when it is back.")
		}
		if !sleep(ctx, s.linkPoll) {
			return ExecutionStatus{}, ctx.Err()
		}
		peers := s.commitPeers()
		if peers == nil {
			continue
		}
		if l.canceling(ctx) {
			if _, err := s.ReconcileRemoteAttempt(ctx, l.scope, l.att.TaskID, l.att.ID); err != nil && !errors.Is(err, ErrNotFound) {
				continue
			}
			return ExecutionStatus{State: "canceled"}, nil
		}
		rec, err := peers.AttemptStatus(ctx, l.att.DeviceID, l.att.ID)
		if errors.Is(err, ErrNotFound) {
			reason := "The other laptop does not know this step. Try it again."
			if l.refuse != nil {
				reason = RedactSensitive(l.refuse.Error())
			}
			return ExecutionStatus{State: "failed", Error: reason}, nil
		}
		if err != nil {
			continue
		}
		if down {
			down = false
			s.markRemoteBack(l.scope, l.att.TaskID, l.att.ID, l.node.ID)
		}
		away = -1
		if rec.State == "running" || rec.State == "accepted" {
			continue
		}
		if rec.Generation != l.att.LeaseGeneration {
			return ExecutionStatus{State: "failed", Error: "The answer of the other laptop belongs to another try of this step."}, nil
		}
		st, more, err := l.collect(ctx, peers, handle.WorktreePath, rec)
		if err == nil {
			// The other laptop keeps its own output, so show the answer here.
			l.say("\n" + strings.TrimSpace(rec.Summary+"\n"+rec.Error))
			return st, nil
		}
		// The laptop can leave in the middle of a transfer. Ask again.
		if more {
			failed = 0
		}
		var ce *CodedError
		if failed++; errors.As(err, &ce) || failed == 5 {
			return ExecutionStatus{State: "failed", Error: RedactSensitive("bring the result back: " + err.Error()), Usage: rec.Usage, notReturned: true}, nil
		}
	}
}

// collect moves the worktree here to the commit that the other laptop made. It
// also reports whether a transfer that broke off brought new bytes.
func (l *linkedLaptop) collect(ctx context.Context, peers CommitTransport, dir string, rec RemoteAttemptReceipt) (st ExecutionStatus, more bool, err error) {
	m := l.svc.workspace
	base := m.CommitSHA(ctx, dir)
	if rec.State == "completed" && executionRole(l.node) == RoleWorker && rec.CandidateRef != base {
		if !commitName.MatchString(rec.CandidateRef) {
			return ExecutionStatus{}, false, codedErr(ErrInvalidInput, "invalid_commits", "the other laptop named no commit", nil)
		}
		path, more, err := l.fetchCommits(ctx, peers)
		if err != nil {
			return ExecutionStatus{}, more, err
		}
		l.tag = "" // It is complete, so a bad one is not continued.
		defer func() { _ = os.Remove(path) }()
		ref := "refs/lana/got/" + l.att.ID
		if err := m.readBundle(ctx, dir, path, l.att.ID, rec.CandidateRef, ref); err != nil {
			return ExecutionStatus{}, false, err
		}
		defer func() { _, _ = m.gitCmd(context.WithoutCancel(ctx), dir, "update-ref", "-d", ref) }()
		if !m.isAncestor(ctx, dir, base, rec.CandidateRef) {
			return ExecutionStatus{}, false, codedErr(ErrInvalidInput, "invalid_commits", "the result does not continue the commit of this step", nil)
		}
		if _, err := m.peerGit(ctx, dir, "reset", "--hard", "--quiet", rec.CandidateRef); err != nil {
			return ExecutionStatus{}, false, err
		}
	}
	return ExecutionStatus{
		collected: l.svc.receiveEvidence(ctx, peers, l.scope, l.att, rec),
		State:     rec.State,
		Summary:   RedactSensitive(rec.Summary),
		Error:     RedactSensitive(rec.Error),
		Outputs:   sanitizeOutputs(rec.Outputs),
		Usage:     rec.Usage,
	}, false, nil
}

// sparseRepos names the folders that a sparse worktree holds.
func (m *WorkspaceManager) sparseRepos(ctx context.Context, dir string) []string {
	out, err := m.gitCmd(ctx, dir, "config", "--get", "core.sparseCheckout")
	if err != nil || strings.TrimSpace(string(out)) != "true" {
		return nil
	}
	if out, err = m.gitCmd(ctx, dir, "sparse-checkout", "list"); err != nil {
		return nil
	}
	return strings.FieldsFunc(string(out), func(r rune) bool { return r == '\n' })
}

// markRemoteBack ends the offline state of an attempt.
func (s *Service) markRemoteBack(scope Scope, taskID, attemptID, nodeID string) bool {
	ctx := context.Background()
	mu := s.scopeMutex(scope.Key())
	mu.Lock()
	defer mu.Unlock()
	t, err := s.store.GetTask(ctx, scope.Key(), taskID)
	if err != nil {
		return false
	}
	i := slices.IndexFunc(t.Attempts, func(a Attempt) bool { return a.ID == attemptID && a.Disconnected })
	if i < 0 {
		return false
	}
	now := s.now().UTC()
	t.Attempts[i].Disconnected, t.Attempts[i].ReconciliationStatus, t.Attempts[i].Error = false, "reconciled", ""
	if n := findNodeIndex(t.Plan.Nodes, nodeID); n >= 0 {
		t.Plan.Nodes[n].Disconnected, t.Plan.Nodes[n].Reason = false, ""
	}
	t.Revision++
	t.UpdatedAt = now
	ev := taskEvent(scope, t, "attempt.reattached", "system", map[string]any{"attempt_id": attemptID}, now)
	_, err = s.store.SaveTask(ctx, t, t.Revision-1, []Event{ev}, nil)
	return err == nil
}

// runLinkedNodeAttempt runs a step on a laptop that has no folder for it.
func (s *Service) runLinkedNodeAttempt(runCtx context.Context, cancel context.CancelFunc, task Task, assignment ResolvedAssignment, l *linkedLaptop, leaseKey, priorDiag string) {
	scope, node, att := l.scope, l.node, l.att
	if reason := s.linkedReady(runCtx, node, att); reason != "" {
		s.markRemoteDisconnectedOrFailed(scope, task.ID, att.ID, node.ID, false, reason)
		s.admission.Release(leaseKey)
		s.liveMu.Lock()
		delete(s.liveAttempts, att.ID)
		s.liveMu.Unlock()
		cancel()
	} else {
		s.runLocalNodeAttempt(runCtx, cancel, scope, task, node, att, assignment, l, leaseKey, priorDiag)
	}
	if l.sent {
		return
	}
	// A cancel before the step was sent finds nothing to stop there.
	mu := s.scopeMutex(scope.Key())
	mu.Lock()
	defer mu.Unlock()
	cur, err := s.store.GetTask(context.Background(), scope.Key(), task.ID)
	if err == nil && slices.ContainsFunc(cur.Attempts, func(a Attempt) bool { return a.ID == att.ID && a.State == "canceling" }) {
		_, _ = s.settleRemoteCancel(context.Background(), scope, cur, att.ID, node.ID)
	}
}
