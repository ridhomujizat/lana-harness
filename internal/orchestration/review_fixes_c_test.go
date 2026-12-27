package orchestration

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestReviewCAdoptedSymlink(t *testing.T) {
	repo := initTempGitRepo(t)
	owner := filepath.Join(t.TempDir(), "owner")
	link := filepath.Join(repo, "config")
	if err := os.WriteFile(owner, []byte("owner"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(owner, link); err != nil {
		t.Fatal(err)
	}
	wm := NewWorkspaceManager(nil)
	base, err := wm.CommitChanges(t.Context(), repo, "link")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(link, []byte("step"), 0600); err != nil {
		t.Fatal(err)
	}
	a, _, _, err := wm.CaptureAdoptedSessionCandidate(t.Context(), repo, "task", "step", base, nil)
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(owner); string(data) != "owner" {
		t.Errorf("owner changed to %q", data)
	}
	if data, _ := os.ReadFile(filepath.Join(a.WorktreePath, "config")); string(data) != "step" {
		t.Errorf("candidate %q", data)
	}
}

func TestReviewCRemoteInbox(t *testing.T) {
	s := NewService(ServiceOptions{})
	defer s.Close()
	r := RemoteDispatchRequest{AttemptID: "att", TaskID: "task", NodeID: "node"}
	e := ExecutionRequest{AttemptID: r.AttemptID, TaskID: r.TaskID}
	if err := s.prepareRemoteEvidence(t.Context(), r, &e); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(e.EvidenceDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "private.txt"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(e.EvidenceDir, e.EvidenceDir+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, e.EvidenceDir); err != nil {
		t.Fatal(err)
	}
	b := s.remoteEvidence(t.Context(), r, &ExecutionStatus{State: "completed"}, root)
	if len(b.Items) != 0 || len(b.Errors) == 0 {
		t.Fatalf("collected %d, errors %v", len(b.Items), b.Errors)
	}
}

func TestReviewCDispatch(t *testing.T) {
	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("lana", fullCaps(false), func(ctx context.Context, _ ExecutionRequest) (ExecutionStatus, error) {
		<-ctx.Done()
		return ExecutionStatus{}, ctx.Err()
	}))
	s := NewService(ServiceOptions{Adapters: reg, Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{AvailRAMMB: 8192, CPUs: 4}})})
	defer s.Close()
	dir := t.TempDir()
	req := RemoteDispatchRequest{Scope: Scope{Kind: ScopeProject, ProjectID: "p"}, AttemptID: "att", TaskID: "task", AuthorityDevice: "A", DispatchKey: "key", Generation: 1, WorkspacePath: dir, Executor: "lana"}
	t.Run("Unmapped", func(t *testing.T) {
		bad := req
		bad.Checks = []StageGate{{Kind: "automated_check", Command: "pwd"}}
		for _, list := range [][]string{nil, {}, {t.TempDir()}} {
			var ce *CodedError
			if _, err := s.Remote().HandleDispatch(t.Context(), bad, true, list); !errors.As(err, &ce) || ce.Code != "workspace_unmapped" {
				t.Errorf("unmapped dispatch: %v", err)
			}
		}
		bad.Checks = nil
		bad.Permissions = []string{"git.commit"}
		if _, err := s.Remote().HandleDispatch(t.Context(), bad, true, []string{dir}); !errors.Is(err, ErrForbidden) {
			t.Errorf("permissions: %v", err)
		}
	})
	t.Run("Conflict", func(t *testing.T) {
		if _, err := s.Remote().HandleDispatch(t.Context(), req, true, []string{dir}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Remote().HandleDispatch(t.Context(), req, true, []string{dir}); err != nil {
			t.Fatal(err)
		}
		req.DispatchKey = "second"
		if _, err := s.Remote().HandleDispatch(t.Context(), req, true, []string{dir}); err == nil {
			t.Error("accepted conflicting dispatch")
		}
		req.Generation++
		if _, err := s.Remote().HandleDispatch(t.Context(), req, true, []string{dir}); !errors.Is(err, ErrControlConflict) {
			t.Errorf("reassigned active attempt: %v", err)
		}
	})
}
