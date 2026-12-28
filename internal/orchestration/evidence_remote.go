package orchestration

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// EvidenceTransport streams media separately from the durable receipt.
type EvidenceTransport interface {
	ReadEvidence(context.Context, string, string) (io.ReadCloser, error)
	ReleaseEvidence(context.Context, string, string) error
}

func (s *Service) addRemoteEvidence(ctx context.Context, req *RemoteDispatchRequest, n PlanNode) {
	req.Role = executionRole(n)
	req.Checks = n.Checks
	t, err := s.GetTask(ctx, req.Scope, req.TaskID)
	if err != nil {
		return
	}
	req.EvidenceRequests = t.EvidenceRequests
	if n.Kind == "review" {
		req.Role = RoleReviewer
		for _, e := range t.Evidence {
			i := findNodeIndex(t.Plan.Nodes, e.NodeID)
			if i >= 0 && e.Status == "valid" && e.CandidateRef == t.Plan.Nodes[i].CandidateRef {
				req.ReviewEvidence = append(req.ReviewEvidence, e)
			}
		}
	}
}

func (s *Service) prepareRemoteEvidence(ctx context.Context, r RemoteDispatchRequest, req *ExecutionRequest) error {
	if r.Role != "" {
		req.Role = r.Role
	}
	if err := s.prepareEvidence(req, Task{EvidenceRequests: r.EvidenceRequests}); err != nil {
		return err
	}
	s.mu.RLock()
	p, _ := s.peers.(EvidenceTransport)
	s.mu.RUnlock()
	sent := ""
	if r.OwnWorktree {
		sent = filepath.Join(filepath.Dir(r.WorkspacePath), r.AttemptID+proofSuffix)
		defer func() { _ = os.RemoveAll(sent) }()
	}
	for _, e := range r.ReviewEvidence {
		path := e.URL
		if e.Kind != "link" {
			if p == nil && sent == "" || !safeComponent(e.ID) || e.Size <= 0 || e.Size > 200<<20 {
				return errors.New("cannot transfer review evidence")
			}
			base := "/v1/projects/" + url.PathEscape(req.Scope.ProjectID)
			if req.Scope.Kind == ScopeWorkbench {
				base = "/v1/workbench/spaces/" + url.PathEscape(req.Scope.SpaceID)
			}
			src := base + "/tasks/" + url.PathEscape(req.TaskID) + "/evidence/" + url.PathEscape(e.ID)
			var f io.ReadCloser
			var err error
			if sent != "" {
				f, err = os.OpenInRoot(sent, e.ID)
			} else {
				f, err = p.ReadEvidence(ctx, r.AuthorityDevice, src)
			}
			if err != nil {
				return err
			}
			path = filepath.Join(filepath.Dir(req.EvidenceDir), "review", e.ID)
			err = writeReviewEvidence(path, e, f)
			_ = f.Close()
			if err != nil {
				return err
			}
		}
		req.Instructions += fmt.Sprintf("\nInspect %q for %s (%s), read-only: %s", e.Title, e.NodeID, e.CandidateRef, path)
	}
	return nil
}
func writeReviewEvidence(path string, e Evidence, f io.Reader) error {
	if err := privateDir(filepath.Dir(path)); err != nil {
		return err
	}
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0400)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(f, e.Size+1))
	if err = errors.Join(err, out.Close()); err != nil {
		return err
	}
	if n != e.Size || fmt.Sprintf("%x", h.Sum(nil)) != e.SHA256 {
		return errors.New("invalid review evidence checksum")
	}
	return nil
}

func (s *Service) remoteEvidence(ctx context.Context, r RemoteDispatchRequest, st *ExecutionStatus, inbox ...*os.Root) *evidenceBatch {
	// Destination copies live only until the authority saves its result.
	es := newEvidenceStore(s.evidence.path("attempts", r.AttemptID))
	b := es.batch(r.Scope, r.TaskID, r.NodeID, r.AttemptID)
	inputs := append(st.Evidence, s.evidence.reports(r.AttemptID)...)
	if len(inbox) != 0 {
		b.inbox = inbox[0]
	} else {
		root, err := os.OpenRoot(s.evidence.inbox(r.AttemptID))
		if err != nil {
			b.reject("evidence folder", err)
			return b
		}
		defer func() { _ = root.Close() }()
		b.inbox = root
	}
	b.collect(inputs, "", r.WorkspacePath)
	if r.OwnWorktree {
		return b // The owner laptop gets the commit, and compares and checks that.
	}
	kind := "work"
	if r.Role == RoleReviewer {
		kind = "review"
	}
	b.diff(s.workspace, ctx, kind, r.WorkspacePath, r.BaseRef, r.BaseRef)
	// The folder is one of this device's own, so its checks may run here.
	for _, g := range r.Checks {
		if st.State != "completed" || g.Kind != "automated_check" || strings.TrimSpace(g.Command) == "" {
			continue
		}
		res := s.workspace.RunVerificationCommand(ctx, r.WorkspacePath, g.Command, 2*time.Minute)
		b.runtime(g.Name, res.evidenceOutput)
		if !res.Passed {
			st.State = "failed"
			st.Error = "Verification failed: " + res.Output
		}
	}
	return b
}

func (s *Service) RemoteEvidence(ctx context.Context, peer, attempt, id string) (*os.File, Evidence, error) {
	rec, ok, err := s.store.GetRemoteReceipt(ctx, attempt)
	if err != nil || !ok || peer == "" || peer != rec.AuthorityDevice || !safeComponent(attempt) || rec.State == "running" {
		return nil, Evidence{}, ErrNotFound
	}
	if id == "" {
		s.evidence.cleanup(attempt)
		if s.remote.ownsWorktree(rec) {
			s.remote.removeWorktree(ctx, rec.WorkspacePath)
			_ = os.Remove(filepath.Join(filepath.Dir(rec.WorkspacePath), attempt+bundleSuffix))
		}
		return nil, Evidence{}, nil
	}
	es := newEvidenceStore(s.evidence.path("attempts", attempt))
	for _, e := range rec.Evidence {
		if e.ID == id {
			f, err := es.open(rec.TaskID, e)
			return f, e, err
		}
	}
	return nil, Evidence{}, ErrNotFound
}

func (s *Service) receiveEvidence(ctx context.Context, peers PeerTransport, scope Scope, a Attempt, r RemoteAttemptReceipt) *evidenceBatch {
	b := s.evidence.batch(scope, a.TaskID, a.NodeID, a.ID)
	if len(r.Evidence) == 0 && len(r.EvidenceErrors) == 0 {
		return b
	}
	if r.AttemptID != a.ID || r.TaskID != a.TaskID || r.NodeID != a.NodeID || r.ScopeKey != scope.Key() || r.Generation != a.LeaseGeneration {
		b.reject("remote evidence", errors.New("receipt does not match attempt"))
		return b
	}
	for _, msg := range r.EvidenceErrors {
		b.Errors = append(b.Errors, RedactSensitive(msg))
	}
	transport, _ := peers.(EvidenceTransport)
	for i, e := range r.Evidence {
		if i >= maxEvidenceItems || e.Size <= 0 || e.Size > 200<<20 || b.total+e.Size > maxEvidenceBytes || len(e.SHA256) != 64 || !safeComponent(e.ID) {
			b.reject(e.Title, errors.New("invalid remote item or transfer limit exceeded"))
			continue
		}
		var f io.ReadCloser
		if e.Kind == "link" {
			f = io.NopCloser(strings.NewReader(e.URL))
		} else {
			if transport == nil {
				b.reject(e.Title, errors.New("evidence transfer unavailable"))
				continue
			}
			path := "/v1/peer/orchestration/attempts/" + url.PathEscape(a.ID) + "/evidence/" + url.PathEscape(e.ID)
			var err error
			if f, err = s.fetchEvidence(ctx, transport, a.DeviceID, path, e.Size); err != nil {
				b.lost = true
				b.reject(e.Title, err)
				continue
			}
		}
		origin := "agent"
		if e.Origin == "runtime" {
			origin = "runtime"
		}
		b.record(e.Title, e.Kind, origin, io.LimitReader(f, e.Size+1), e.SHA256)
		_ = f.Close()
	}
	return b
}

// fetchEvidence brings one file here completely. A broken transfer is tried
// again, because the other laptop deletes the file after this.
func (s *Service) fetchEvidence(ctx context.Context, p EvidenceTransport, device, path string, size int64) (*os.File, error) {
	var last error
	for try := range 3 {
		if try > 0 && !sleep(ctx, s.linkPoll) {
			break
		}
		body, err := p.ReadEvidence(ctx, device, path)
		if err != nil {
			last = err
			continue
		}
		kept, err := saveBundle(body, size)
		_ = body.Close()
		if err != nil {
			last = err
			continue
		}
		f, err := os.Open(kept)
		_ = os.Remove(kept) // The open file stays readable.
		return f, err
	}
	return nil, errors.Join(last, ctx.Err())
}

// returned reports whether all of the result is on this laptop.
func (st ExecutionStatus) returned() bool {
	return !st.notReturned && (st.collected == nil || !st.collected.lost)
}

func (s *Service) releaseRemoteEvidence(ctx context.Context, a Attempt) {
	if a.DeviceID == "" || a.DeviceID == s.LocalDeviceID() {
		return
	}
	s.mu.RLock()
	p, _ := s.peers.(EvidenceTransport)
	s.mu.RUnlock()
	if p != nil {
		if err := p.ReleaseEvidence(ctx, a.DeviceID, a.ID); err != nil {
			s.logger.Warn("Remote evidence cleanup failed", "error", err)
		}
	}
}
