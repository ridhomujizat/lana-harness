package orchestration

import (
	"cmp"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReviewDPaneRepair(t *testing.T) {
	s, v := reviewBTask(t)
	v.Workspace = initTempGitRepo(t)
	v.SourceSessionID = "pane"
	write := func(name string) error { return os.WriteFile(filepath.Join(v.Workspace, name), []byte(name), 0600) }
	if err := write("owner"); err != nil {
		t.Fatal(err)
	}
	a := &v.Attempts[0]
	a.State, a.ExternalSessionID, a.ReusedSourceSession = "completed", "pane", true
	a.BaseRef = s.workspace.CommitSHA(t.Context(), v.Workspace)
	baseline, err := s.workspace.CaptureDirtyBaseline(t.Context(), v.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	a.AdoptedBaseline, a.HasAdoptedBaseline = baseline, true
	if err := write("A"); err != nil {
		t.Fatal(err)
	}
	v.RepairPending = true
	n := &v.Plan.Nodes[0]
	n.State, n.AdoptedCallerSession, n.RetryCount = NodePending, true, 1
	s.adapters.Register(newFakeAdapter("lana", fullCaps(false), func(context.Context, ExecutionRequest) (ExecutionStatus, error) {
		return ExecutionStatus{State: "completed"}, write("B")
	}))
	saveReviewB(t, s, v)
	s.DispatchReadyNodes(t.Context(), v.Scope, v.ID)
	s.wg.Wait()
	got, err := s.GetTask(t.Context(), v.Scope, v.ID)
	if err != nil || len(got.Attempts) != 2 {
		t.Fatalf("retry: %v %v", got.Plan.Nodes, err)
	}
	retry := got.Attempts[1]
	diff, err := s.workspace.gitCmd(t.Context(), v.Workspace, "diff", "--name-only", a.BaseRef, retry.CandidateRef)
	if err != nil || strings.TrimSpace(string(diff)) != "A\nB" {
		t.Fatalf("candidate files %q, %v, attempt error %s", diff, err, retry.Error)
	}
}

func TestReviewDEvidencePane(t *testing.T) {
	_, v := reviewBTask(t)
	v.SourceSessionID, v.Workspace = "pane", "repo"
	v.EvidenceRequests = proofRequests()[:1]
	v.Plan.Nodes[0].AdoptedCallerSession = true
	a := &v.Attempts[0]
	a.ReusedSourceSession, a.ExternalSessionID, a.HasAdoptedBaseline = true, "pane", true
	a.CandidateRef = strings.Repeat("a", 40)
	if !v.checkEvidence(0, a, ExecutionStatus{State: "completed", CandidateRef: a.CandidateRef}, ScopeSettings{}, nil, time.Now(), &[]Event{}) || v.Plan.Nodes[0].State != NodePending {
		t.Fatal("missing evidence did not queue retry")
	}
	if !canReuseSourceSession(t.Context(), v, v.Plan.Nodes[0], ResolvedAssignment{}, nil, "w") {
		t.Fatal("retry lost pane")
	}
}

func TestReviewDDirtyResume(t *testing.T) {
	s, v := reviewBTask(t)
	v.Workspace = initTempGitRepo(t)
	v.Attempts = nil
	n := &v.Plan.Nodes[0]
	n.State, n.ResumeRef = NodePending, s.workspace.CommitSHA(t.Context(), v.Workspace)+"-dirty-123"
	v.SourceSessionID = "pane"
	if !canReuseSourceSession(t.Context(), v, *n, ResolvedAssignment{}, nil, "") {
		t.Error("dirty fingerprint blocked pane")
	}
	v.SourceSessionID = ""
	f := newFakeAdapter("lana", fullCaps(false), nil)
	s.adapters.Register(f)
	saveReviewB(t, s, v)
	s.DispatchReadyNodes(t.Context(), v.Scope, v.ID)
	s.wg.Wait()
	if len(f.calls) != 1 {
		got, _ := s.GetTask(t.Context(), v.Scope, v.ID)
		t.Fatalf("resume blocked: %s", got.Reason)
	}
}

type reviewDPeer struct {
	PeerTransport
	final               string
	cancels, dispatches int
	beforeDispatch      func()
	online              bool
	duringDispatch      func() error
}

func (p *reviewDPeer) Cancel(context.Context, string, RemoteCancelRequest) (RemoteAttemptReceipt, error) {
	p.cancels++
	if p.final == "" {
		return RemoteAttemptReceipt{}, ErrNotFound
	}
	return RemoteAttemptReceipt{State: p.final}, nil
}
func (p *reviewDPeer) AttemptStatus(context.Context, string, string) (RemoteAttemptReceipt, error) {
	return RemoteAttemptReceipt{State: cmp.Or(p.final, "running")}, nil
}
func (p *reviewDPeer) Capabilities(context.Context, string) (RemoteCapabilities, error) {
	p.beforeDispatch()
	return RemoteCapabilities{Online: p.online, AllowInbound: true}, nil
}
func (p *reviewDPeer) Dispatch(context.Context, string, RemoteDispatchRequest) (RemoteAttemptReceipt, error) {
	p.dispatches++
	if p.duringDispatch != nil {
		return RemoteAttemptReceipt{State: "running"}, p.duringDispatch()
	}
	return RemoteAttemptReceipt{State: "completed"}, nil
}

func TestReviewDStopRemote(t *testing.T) {
	s, v := reviewBTask(t)
	p := &reviewDPeer{final: "canceled"}
	s.SetPeerTransport(p, s.LocalDeviceID())
	v.Attempts[0].DeviceID = "peer"
	saveReviewB(t, s, v)
	got, err := s.PerformTaskAction(t.Context(), v.Scope, v.ID, "owner", TaskActionRequest{Action: "stop_attempt", AttemptID: "a"})
	if err != nil || p.cancels != 1 || got.State != TaskNeedsInput || got.Plan.Nodes[0].State != NodeNeedsInput || got.Attempts[0].ReconciliationStatus != "reconciled" {
		t.Fatalf("cancels %d task %s nodes %v err %v", p.cancels, got.State, got.Plan.Nodes, err)
	}
}

func TestReviewDRemoteCancel(t *testing.T) {
	for _, state := range []string{"completed", "failed", "offline preflight", "ready preflight"} {
		t.Run(state, func(t *testing.T) {
			s, v := reviewBTask(t)
			p := &reviewDPeer{final: state, online: state == "ready preflight"}
			s.SetPeerTransport(p, s.LocalDeviceID())
			v.Attempts[0].DeviceID = "peer"
			saveReviewB(t, s, v)
			cancel := func() {
				if _, err := s.PerformTaskAction(t.Context(), v.Scope, v.ID, "owner", TaskActionRequest{Action: "cancel"}); err != nil {
					t.Fatal(err)
				}
			}
			if strings.HasSuffix(state, "preflight") {
				p.final, p.beforeDispatch = "", cancel
				s.runRemoteNodeAttempt(v.Scope, v.ID, v.Plan.Nodes[0], v.Attempts[0], "", "", "")
			} else {
				cancel()
			}
			got, err := s.GetTask(t.Context(), v.Scope, v.ID)
			if err != nil || p.cancels != 1 || p.dispatches != 0 || got.State != TaskCanceled || got.Plan.Nodes[0].State != NodeCanceled || got.Attempts[0].State != "canceled" {
				t.Fatalf("cancels %d dispatches %d task %s err %v", p.cancels, p.dispatches, got.State, err)
			}
		})
	}
}

func TestReviewDCancelDuringDispatch(t *testing.T) {
	for _, action := range []string{"cancel refused", "cancel", "stop_attempt"} {
		t.Run(action, func(t *testing.T) {
			s, v := reviewBTask(t)
			p := &reviewDPeer{online: true, beforeDispatch: func() {}}
			s.SetPeerTransport(p, s.LocalDeviceID())
			v.Attempts[0].DeviceID = "peer"
			saveReviewB(t, s, v)
			name, refused := strings.CutSuffix(action, " refused")
			p.duringDispatch = func() error {
				if _, err := s.PerformTaskAction(t.Context(), v.Scope, v.ID, "owner", TaskActionRequest{Action: name, AttemptID: "a"}); err != nil {
					t.Error(err)
				}
				if refused {
					return ErrForbidden
				}
				p.final = "canceled"
				return nil
			}
			s.runRemoteNodeAttempt(v.Scope, v.ID, v.Plan.Nodes[0], v.Attempts[0], "", "", "")
			got, err := s.GetTask(t.Context(), v.Scope, v.ID)
			want := map[bool]int{true: 1, false: 2}[refused]
			if err != nil || p.cancels != want || got.Attempts[0].State != "canceled" || (name == "cancel" && got.State != TaskCanceled) {
				t.Fatalf("cancels %d task %s attempt %s err %v", p.cancels, got.State, got.Attempts[0].State, err)
			}
		})
	}
}
