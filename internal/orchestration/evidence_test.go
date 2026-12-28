package orchestration

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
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

func proofPNG() []byte {
	var b bytes.Buffer
	_ = png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 2, 2)))
	return b.Bytes()
}
func proofRequests() []EvidenceRequest {
	return []EvidenceRequest{{ID: "shot", Kind: "image", Description: "Export dialog", NodeID: "w", Required: true}, {ID: "test", Kind: "text", Description: "Test output", Required: true}}
}
func proofPlan() *Plan {
	return &Plan{Nodes: []PlanNode{
		{ID: "w", Title: "Work", Role: RoleWorker, Kind: "work", StageID: StageInProgress, State: NodePending, Assignee: "worker", RetryLimit: 1},
		{ID: "r", Title: "Review", Role: RoleReviewer, Kind: "review", StageID: StageReview, State: NodePending, Assignee: "reviewer", DependsOn: []string{"w"}},
	}, Edges: []PlanEdge{{From: "w", To: "r", Kind: EdgeOrder}}}
}
func proofSvc(t *testing.T, reg *AdapterRegistry) *Service {
	t.Helper()
	s := NewService(ServiceOptions{EvidenceHome: t.TempDir(), Adapters: reg, Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 2}})})
	t.Cleanup(s.Close)
	return s
}
func TestEvidenceRepairReviewAndDecisions(t *testing.T) {
	for _, mode := range []string{"repair", "retry", "waive", "cancel", "none"} {
		t.Run(mode, func(t *testing.T) {
			reg := NewAdapterRegistry()
			var work, review atomic.Int32
			reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
				n := work.Add(1)
				if !strings.Contains(req.Instructions, "LANA_EVIDENCE_DIR=") || !strings.Contains(req.Instructions, "secrets") {
					t.Errorf("assignment %s", req.Instructions)
				}
				if n == 2 && (!strings.Contains(req.PriorDiagnostic, "Export dialog") || strings.Contains(req.PriorDiagnostic, "Test output")) {
					t.Errorf("wrong repair diagnostic %q", req.PriorDiagnostic)
				}
				if n == 1 && mode != "none" {
					if err := os.WriteFile(filepath.Join(req.EvidenceDir, "run.log"), []byte("test passed"), 0600); err != nil {
						t.Error(err)
					}
				}
				if n == 2 && mode == "repair" || n == 3 && mode == "retry" {
					if err := os.WriteFile(filepath.Join(req.EvidenceDir, "shot.png"), proofPNG(), 0600); err != nil {
						t.Error(err)
					}
				}
				return ExecutionStatus{State: "completed", CandidateRef: "candidate", Summary: "work done"}, nil
			}))
			reg.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
				review.Add(1)
				if mode != "none" && (!strings.Contains(req.Instructions, "read-only:") || !strings.Contains(req.Instructions, "Export dialog")) {
					t.Errorf("review assignment %s", req.Instructions)
				}
				return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "met", "checked")}, nil
			}))
			s := proofSvc(t, reg)
			scope := Scope{Kind: ScopeProject, ProjectID: "p"}
			rs := proofRequests()
			if mode == "none" {
				rs = nil
			}
			task, err := s.CreateTask(t.Context(), scope, "owner", CreateTaskRequest{Title: "Capture", Brief: "Capture", EvidenceRequests: rs, Plan: proofPlan()})
			if err != nil {
				t.Fatal(err)
			}
			wait := func() Task {
				return waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return v.State == TaskNeedsInput || v.State.IsTerminal() })
			}
			result := wait()
			if mode != "none" && mode != "repair" {
				if result.State != TaskNeedsInput || work.Load() != 2 || review.Load() != 0 {
					t.Fatalf("state %s attempts %+v", result.State, result.Attempts)
				}
				dec := result.Decisions[len(result.Decisions)-1]
				if dec.Kind != "evidence_missing" || !slices.Equal(dec.Choices, []string{"retry", "waive", "cancel"}) {
					t.Fatal(dec)
				}
				_, err = s.ResolveDecision(t.Context(), scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: dec.ID, Response: mode, Comment: "Cannot capture here"})
				if err != nil {
					t.Fatal(err)
				}
				result = wait()
				if mode == "cancel" {
					if result.State != TaskCanceled || review.Load() != 0 {
						t.Fatal(result.State)
					}
					return
				}
				if mode == "waive" {
					d := result.Decisions[len(result.Decisions)-1]
					if d.Actor != "owner" || d.Comment == "" || d.ResolvedAt == nil || result.Evidence[1].Status != "waived" {
						t.Fatal(d)
					}
				}
			}
			if result.State != TaskDone || review.Load() != 1 {
				t.Fatalf("%s %+v %+v", result.State, result.Checks, result.Decisions)
			}
			if mode == "none" {
				if work.Load() != 1 {
					t.Fatal(work.Load())
				}
				return
			}
			if !result.EvidenceSatisfied("shot", "candidate") || !result.EvidenceSatisfied("test", "candidate") {
				t.Fatal(result.Evidence)
			}
			result.Plan.Nodes[0].CandidateRef = "changed"
			result.acceptEvidence(&Attempt{NodeID: "w"}, &ExecutionStatus{CandidateRef: "changed", collected: &evidenceBatch{}}, time.Now())
			if ok, _, _ := CheckRequiredGates(result, nil); ok || result.Evidence[0].Status != "outdated" || result.EvidenceSatisfied("shot", "candidate") {
				t.Fatal("stale proof passed")
			}
			s.wg.Wait()
			s.disableAutoExec = true
			updated, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{Action: "request_evidence", EvidenceRequests: []EvidenceRequest{{Kind: "image", Description: "More", Required: true}}})
			if err != nil || updated.ID == task.ID || updated.FollowUpOf != task.ID || len(updated.Plan.Nodes) != 1 || len(updated.EvidenceRequests) != 1 || updated.State != TaskQueued {
				t.Fatalf("follow-up %v %+v", err, updated)
			}
		})
	}
}

func TestEvidenceCollection(t *testing.T) {
	for _, origin := range []string{"headless", "adopted", "native"} {
		t.Run(origin, func(t *testing.T) {
			root := initTempGitRepo(t)
			s := proofSvc(t, NewAdapterRegistry())
			scope := Scope{Kind: ScopeWorkbench, SpaceID: "notes"}
			req := ExecutionRequest{Scope: scope, TaskID: "task", NodeID: "w", AttemptID: "att", Workspace: root}
			if err := s.prepareEvidence(&req, Task{}); err != nil {
				t.Fatal(err)
			}
			if contained(root, req.EvidenceDir) {
				t.Fatal("inside repository")
			}
			files := map[string][]byte{"shot.png": proofPNG(), "report.pdf": []byte("%PDF-1.4\n%%EOF"), "run.log": []byte("token=secret\n" + strings.Repeat("z", 2200)), "clip.mp4": []byte("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom"), "page.url": []byte("https://example.invalid/notes")}
			var inputs []EvidenceInput
			for name, data := range files {
				path := filepath.Join(req.EvidenceDir, name)
				if err := os.WriteFile(path, data, 0600); err != nil {
					t.Fatal(err)
				}
				if origin != "headless" {
					inputs = append(inputs, EvidenceInput{Path: path, Caption: "My " + name})
				}
			}
			if origin == "native" {
				defer s.BindEvidenceSession("native", req)()
				if err := s.ReportNativeEvidence(scope, "wrong", "task", inputs); err == nil {
					t.Fatal("unbound native accepted")
				}
				if err := s.ReportNativeEvidence(scope, "native", "task", inputs); err != nil {
					t.Fatal(err)
				}
				inputs = nil
			}
			task := Task{ID: "task", Revision: 1, Scope: scope, PlanRevision: 1, Plan: *proofPlan(), SourceSessionID: "pane", State: TaskRunning, Attempts: []Attempt{{ID: "att", NodeID: "w", State: "running", PlanRevision: 1, ReusedSourceSession: true, ExternalSessionID: "pane", HasAdoptedBaseline: true, BaseRef: s.workspace.CommitSHA(t.Context(), root), WorktreePath: root}}, Workspace: root}
			task.Plan.Nodes[0].State = NodeRunning
			if _, err := s.store.SaveTask(t.Context(), task, 0, nil, nil); err != nil {
				t.Fatal(err)
			}
			s.disableAutoExec = true
			if origin == "adopted" {
				if _, err := s.ReportAdoptedAttemptResult(t.Context(), scope, "task", "wrong", StepReportRequest{Summary: "done", Evidence: inputs}); err == nil {
					t.Fatal("wrong pane accepted")
				}
				if _, err := s.ReportAdoptedAttemptResult(t.Context(), scope, "task", "pane", StepReportRequest{Summary: "done", Evidence: inputs}); err != nil {
					t.Fatal(err)
				}
			} else {
				st := ExecutionStatus{State: "completed", Summary: "done", Evidence: inputs}
				s.collectLocalEvidence(t.Context(), scope, "task", "att", "w", &st, root, root)
				// Crash between file copy and the task transaction.
				next := NewService(ServiceOptions{EvidenceHome: s.evidence.root, Store: s.store, DisableAutoExec: true})
				defer next.Close()
				for range 2 {
					if err := next.ReconcileOnStartup(t.Context()); err != nil {
						t.Fatal(err)
					}
				}
			}
			got, err := s.GetTask(t.Context(), scope, "task")
			if err != nil || len(got.Evidence) != 5 {
				t.Fatalf("got %+v errors %+v %v", got.Evidence, got.Attempts, err)
			}
			entries, _ := os.ReadDir(s.evidence.path("evidence", "task"))
			if len(entries) != 4 {
				t.Fatal(entries)
			}
			kinds := map[string]bool{}
			for _, e := range got.Evidence {
				kinds[e.Kind] = true
				if e.Origin != "agent" || e.Producer != "worker" || e.CandidateRef == "" {
					t.Fatal(e)
				}
				if origin != "headless" && !strings.HasPrefix(e.Title, "My ") {
					t.Fatal(e.Title)
				}
				if e.Kind == "link" {
					if e.URL != string(files["page.url"]) {
						t.Fatal(e.URL)
					}
					continue
				}
				f, _, err := s.OpenEvidence(t.Context(), scope, "task", e.ID)
				if err != nil {
					t.Fatal(err)
				}
				info, _ := f.Stat()
				data, _ := io.ReadAll(f)
				_ = f.Close()
				if info.Mode().Perm() != 0600 || fmt.Sprintf("%x", sha256.Sum256(data)) != e.SHA256 || e.Size != int64(len(data)) {
					t.Fatal(e)
				}
				if e.Kind == "text" {
					if len([]rune(e.Excerpt)) != 2000 || bytes.Contains(data, []byte("secret")) {
						t.Fatal("text not redacted")
					}
				} else if !bytes.Equal(data, files[strings.TrimPrefix(e.Title, "My ")]) {
					t.Fatal("copy changed")
				}
				if _, _, err := s.OpenEvidence(t.Context(), Scope{Kind: ScopeWorkbench, SpaceID: "other"}, "task", e.ID); err == nil {
					t.Fatal("cross-scope read")
				}
			}
			if len(kinds) != 5 {
				t.Fatal(kinds)
			}
			if err := s.DeleteScopeEvidence(t.Context(), scope); err != nil {
				t.Fatal(err)
			}
			if entries, _ = os.ReadDir(s.evidence.path("evidence", "task")); len(entries) > 0 {
				t.Fatal(entries)
			}
		})
	}
}

func TestEvidenceDefaultsAndActivation(t *testing.T) {
	s := NewService(ServiceOptions{EvidenceHome: t.TempDir(), DisableAutoExec: true})
	defer s.Close()
	scope := Scope{Kind: ScopeWorkbench, SpaceID: "notes"}
	defaults := []EvidenceRequest{{Kind: "text", Required: true, Description: "Run log"}}
	_, err := s.PatchSettings(t.Context(), scope, "owner", SettingsPatch{EvidenceRequests: defaults})
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.CreateTask(t.Context(), scope, "owner", CreateTaskRequest{Title: "Default", Brief: "Do it", Plan: proofPlan()})
	if err != nil || len(task.EvidenceRequests) != 1 || task.EvidenceRequests[0].Source != "default" {
		t.Fatal(err, task.EvidenceRequests)
	}
	receipt, err := s.ActivateFromSession(t.Context(), ActivationRequest{Scope: scope, SourceSessionID: "pane", OwnerTurnID: "turn", OwnerMessage: "Pakai task Lana untuk ini, buktikan dengan screenshot dan video.", Goal: "Check export dialog", Actor: "owner"})
	if err != nil || receipt.Task == nil || len(receipt.Task.EvidenceRequests) != 2 {
		t.Fatalf("%+v %v", receipt, err)
	}
	board, err := s.CreateBoard(t.Context(), "proj", "owner", CreateBoardRequest{Name: "Tools", EvidenceRequests: defaults})
	if err != nil || len(board.EvidenceRequests) != 1 {
		t.Fatal(err)
	}
	board.Stages[1].EvidenceRequests = proofRequests()
	p := Task{ID: "t", Scope: Scope{Kind: ScopeProject, ProjectID: "proj"}, Plan: *proofPlan()}
	if err = p.initEvidence(nil, board.Stages, board, ScopeSettings{}); err != nil || len(p.EvidenceRequests) != 2 {
		t.Fatal(err, p.EvidenceRequests)
	}
	data, _ := json.Marshal(SanitizeBoardForExport(board, ScopeSettings{}))
	if bytes.Contains(data, []byte("Export dialog")) {
		t.Fatal("evidence exported")
	}
}

func TestEvidenceRejectionsAndLimits(t *testing.T) {
	root := t.TempDir()
	s := proofSvc(t, NewAdapterRegistry())
	dir := s.evidence.inbox("att")
	if err := privateDir(dir); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "private")
	if err := os.WriteFile(other, []byte("private data"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(dir, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "subdir"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"empty": "", "fake.png": "plain text", "bad.url": "file:///private", "big.log": strings.Repeat("x", 1<<20+1)} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	batch := s.evidence.batch(Scope{}, "task", "w", "att")
	batch.collect([]EvidenceInput{{Path: "../outside"}}, root, root)
	if len(batch.Items) != 0 || len(batch.Errors) != 7 {
		t.Fatalf("%+v %+v", batch.Items, batch.Errors)
	}
	if kind, media, _ := evidenceType([]byte(`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg"></svg>`), ""); kind != "file" || media != "image/svg+xml" {
		t.Fatalf("xml svg detected as %s %s", kind, media)
	}
	if err := batch.copyItem("diagram.png", "image", "agent", strings.NewReader(`<?xml version="1.0"?><svg></svg>`), ""); err == nil {
		t.Fatal("svg accepted as image")
	}
	for _, tc := range []struct {
		sample []byte
		limit  int64
	}{{proofPNG(), 20 << 20}, {[]byte("%PDF-1.5"), 20 << 20}, {[]byte("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom"), 200 << 20}, {[]byte("log"), 1 << 20}} {
		if _, _, got := evidenceType(tc.sample, ""); got != tc.limit {
			t.Fatal(got)
		}
	}
	batch.total = maxEvidenceBytes
	if err := batch.copyItem("t", "text", "agent", strings.NewReader("x"), ""); err == nil {
		t.Fatal("attempt limit ignored")
	}
	batch.total = 0
	for i := range 21 {
		batch.runtime("test", fmt.Sprint(i))
	}
	if len(batch.Items) != 20 || len(batch.Errors) != 8 {
		t.Fatal(batch.Errors)
	}
}

func TestEvidenceGitRuntimeAndOrder(t *testing.T) {
	t.Setenv("GIT_AUTHOR_NAME", "Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.invalid")
	t.Setenv("GIT_COMMITTER_NAME", "Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.invalid")
	root := initTempGitRepo(t)
	s := proofSvc(t, NewAdapterRegistry())
	s.disableAutoExec = true
	scope := Scope{Kind: ScopeWorkbench, SpaceID: "demo"}
	req := ExecutionRequest{TaskID: "task", NodeID: "w", AttemptID: "att", Workspace: root}
	if err := s.prepareEvidence(&req, Task{}); err != nil {
		t.Fatal(err)
	}
	base := s.workspace.CommitSHA(t.Context(), root)
	task := Task{ID: "task", Scope: scope, Revision: 1, PlanRevision: 1, Plan: *proofPlan(), State: TaskRunning, Workspace: root, Attempts: []Attempt{{ID: "att", NodeID: "w", PlanRevision: 1, State: "running"}}}
	task.Plan.Nodes[0].State = NodeRunning
	task.Plan.Nodes[0].Checks = []StageGate{{Kind: "automated_check", Name: "Test output", Command: "printf 'passed'; printf changed > proof.log"}}
	if _, err := s.store.SaveTask(t.Context(), task, 0, nil, nil); err != nil {
		t.Fatal(err)
	}
	for file, data := range map[string]string{"README.md": "new code", "proof.log": "original"} {
		if err := os.WriteFile(filepath.Join(root, file), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	s.verifyAndCompleteAttempt(scope, "task", "att", task.Plan.Nodes[0], false, ExecutionStatus{State: "completed", Evidence: []EvidenceInput{{Path: "proof.log"}}}, ExecutionHandle{}, WorktreeAllocation{WorktreePath: root, WorkspacePath: root, BaseRef: base, TaskOwned: true}, nil, false)
	got, err := s.GetTask(t.Context(), scope, "task")
	if err != nil || len(got.Evidence) != 3 || got.Evidence[0].Excerpt != "original" || got.Evidence[1].Origin != "runtime" || !strings.Contains(got.Evidence[1].Excerpt, "new code") || got.Evidence[2].Excerpt != "passed" || got.Evidence[2].Origin != "runtime" {
		t.Fatalf("%v %+v %+v", err, got.Evidence, got.Attempts)
	}
	if slices.Contains(got.Attempts[0].ChangedFiles, "proof.log") {
		t.Fatalf("evidence leaked into ChangedFiles: %+v", got.Attempts[0].ChangedFiles)
	}
	files, err := s.workspace.gitCmd(t.Context(), root, "ls-tree", "--name-only", "HEAD")
	if err != nil || strings.Contains(string(files), "proof.log") {
		t.Fatal(string(files), err)
	}
	if _, err := s.PerformTaskAction(t.Context(), scope, "task", "owner", TaskActionRequest{CommandID: "commit-check", Action: "git_commit", CommitMessage: "owner commit"}); err != nil {
		t.Fatal(err)
	}
	files, err = s.workspace.gitCmd(t.Context(), root, "ls-tree", "--name-only", "HEAD")
	if err != nil || strings.Contains(string(files), "proof.log") {
		t.Fatalf("evidence leaked into explicit git commit: %s %v", string(files), err)
	}
}

type evidencePeer struct {
	PeerTransport
	data []byte
}

func (p evidencePeer) ReadEvidence(context.Context, string, string) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(p.data)), nil
}
func (p evidencePeer) ReleaseEvidence(context.Context, string, string) error { return nil }
func TestEvidenceRemoteChecksum(t *testing.T) {
	s := proofSvc(t, NewAdapterRegistry())
	scope := Scope{Kind: ScopeWorkbench, SpaceID: "notes"}
	a := Attempt{ID: "att", TaskID: "task", NodeID: "w", DeviceID: "peer", LeaseGeneration: 1}
	req := RemoteDispatchRequest{Scope: scope, TaskID: "task", AttemptID: "att", NodeID: "w", WorkspacePath: t.TempDir()}
	execReq := ExecutionRequest{AttemptID: a.ID, TaskID: a.TaskID, NodeID: a.NodeID}
	if err := s.prepareRemoteEvidence(t.Context(), req, &execReq); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(execReq.EvidenceDir, "shot.png"), proofPNG(), 0600); err != nil {
		t.Fatal(err)
	}
	batch := s.remoteEvidence(t.Context(), req, &ExecutionStatus{State: "completed"})
	if len(batch.Items) != 1 {
		t.Fatal(batch.Errors)
	}
	receipt := RemoteAttemptReceipt{ScopeKey: scope.Key(), TaskID: a.TaskID, NodeID: a.NodeID, AttemptID: a.ID, Generation: 1, Evidence: batch.Items, AuthorityDevice: "me", State: "completed"}
	if err := s.store.SaveRemoteReceipt(t.Context(), receipt); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.RemoteEvidence(t.Context(), "wrong", "att", batch.Items[0].ID); err == nil {
		t.Fatal("peer mismatch")
	}
	f, _, err := s.RemoteEvidence(t.Context(), "me", "att", batch.Items[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(f)
	_ = f.Close()
	got := s.receiveEvidence(t.Context(), evidencePeer{data: data}, scope, a, receipt)
	if len(got.Items) != 1 || got.Items[0].SHA256 != batch.Items[0].SHA256 {
		t.Fatal(got.Errors)
	}
	data[len(data)-1] ^= 1
	bad := s.receiveEvidence(t.Context(), evidencePeer{data: data}, scope, a, receipt)
	if len(bad.Items) > 0 || len(bad.Errors) != 1 || !strings.Contains(bad.Errors[0], "checksum") {
		t.Fatal(bad)
	}
}

func TestEvidenceMidRunRequestAndStaleReview(t *testing.T) {
	t.Run("while_worker_running", func(t *testing.T) {
		reg := NewAdapterRegistry()
		started := make(chan struct{})
		release := make(chan struct{})
		var work atomic.Int32
		reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			n := work.Add(1)
			if n == 1 {
				close(started)
				<-release
			} else {
				if err := os.WriteFile(filepath.Join(req.EvidenceDir, "shot.png"), proofPNG(), 0600); err != nil {
					t.Error(err)
				}
			}
			return ExecutionStatus{State: "completed", CandidateRef: "c1", Summary: "done"}, nil
		}))
		reg.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "met", "checked")}, nil
		}))
		s := proofSvc(t, reg)
		scope := Scope{Kind: ScopeProject, ProjectID: "p"}
		task, err := s.CreateTask(t.Context(), scope, "owner", CreateTaskRequest{Title: "Mid-run", Brief: "Work", Plan: proofPlan()})
		if err != nil {
			t.Fatal(err)
		}
		<-started
		_, err = s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{
			CommandID:        "req-mid",
			Action:           "request_evidence",
			EvidenceRequests: []EvidenceRequest{{ID: "shot", Kind: "image", Description: "Screenshot", Required: true}},
		})
		if err != nil {
			t.Fatal(err)
		}
		close(release)
		got := waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return v.State.IsTerminal() })
		if got.State != TaskDone || work.Load() != 2 || !got.EvidenceSatisfied("shot", "c1") {
			t.Fatalf("state=%s work=%d evidence=%+v", got.State, work.Load(), got.Evidence)
		}
	})

	t.Run("while_review_running", func(t *testing.T) {
		reg := NewAdapterRegistry()
		revStarted := make(chan struct{})
		revRelease := make(chan struct{})
		var work, rev atomic.Int32
		reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			n := work.Add(1)
			if n >= 2 {
				if err := os.WriteFile(filepath.Join(req.EvidenceDir, "shot.png"), proofPNG(), 0600); err != nil {
					t.Error(err)
				}
			}
			return ExecutionStatus{State: "completed", CandidateRef: "c1", Summary: "done"}, nil
		}))
		reg.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			n := rev.Add(1)
			if n == 1 {
				close(revStarted)
				<-revRelease
			} else if !strings.Contains(req.Instructions, "read-only:") {
				t.Errorf("second review missing evidence path: %s", req.Instructions)
			}
			return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "met", "checked")}, nil
		}))
		s := proofSvc(t, reg)
		scope := Scope{Kind: ScopeProject, ProjectID: "p"}
		task, err := s.CreateTask(t.Context(), scope, "owner", CreateTaskRequest{Title: "Mid-review", Brief: "Work", Plan: proofPlan()})
		if err != nil {
			t.Fatal(err)
		}
		<-revStarted
		_, err = s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{
			CommandID:        "req-review",
			Action:           "request_evidence",
			EvidenceRequests: []EvidenceRequest{{ID: "shot", Kind: "image", Description: "Screenshot", Required: true}},
		})
		if err != nil {
			t.Fatal(err)
		}
		close(revRelease)
		got := waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return v.State.IsTerminal() })
		if got.State != TaskDone || work.Load() != 2 || rev.Load() != 2 || !got.EvidenceSatisfied("shot", "c1") {
			t.Fatalf("state=%s work=%d rev=%d evidence=%+v", got.State, work.Load(), rev.Load(), got.Evidence)
		}
		superseded := false
		for _, a := range got.Attempts {
			if a.NodeID == "r" && a.State == "superseded" {
				superseded = true
			}
		}
		if !superseded {
			t.Fatalf("expected stale review attempt to be marked superseded: %+v", got.Attempts)
		}
	})

	t.Run("stale_review_older_candidate", func(t *testing.T) {
		now := time.Now().UTC()
		task := Task{
			ID: "t", State: TaskReviewing, Plan: *proofPlan(),
			Attempts: []Attempt{
				{ID: "a1", NodeID: "w", State: "completed", CandidateRef: "c1", StartedAt: now.Add(-2 * time.Second)},
				{ID: "a2", NodeID: "r", State: "running", StartedAt: now.Add(-1 * time.Second)},
			},
		}
		task.Plan.Nodes[0].State = NodePassed
		task.Plan.Nodes[0].CandidateRef = "c2" // candidate changed after review started
		task.Plan.Nodes[1].State = NodeReviewing
		if !task.deferStaleReview(1, &task.Attempts[1]) {
			t.Fatal("expected stale review on older candidate to defer")
		}
		if task.Attempts[1].State != "superseded" || task.Plan.Nodes[1].State != NodePending || task.State != TaskQueued {
			t.Fatalf("unexpected state: att=%+v node=%+v task=%s", task.Attempts[1], task.Plan.Nodes[1], task.State)
		}
	})
}

func TestEvidenceReviewerRejectionAndVerdict(t *testing.T) {
	t.Run("reject_then_repair", func(t *testing.T) {
		reg := NewAdapterRegistry()
		var work, rev atomic.Int32
		reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			n := work.Add(1)
			img := proofPNG()
			if n == 2 {
				img = append(img, byte('2'))
			}
			if err := os.WriteFile(filepath.Join(req.EvidenceDir, "shot.png"), img, 0600); err != nil {
				t.Error(err)
			}
			return ExecutionStatus{State: "completed", CandidateRef: "c1", Summary: "done"}, nil
		}))
		reg.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			if rev.Add(1) == 1 {
				return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "not_met", "shot does not show the export dialog")}, nil
			}
			return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "met", "checked")}, nil
		}))
		s := proofSvc(t, reg)
		scope := Scope{Kind: ScopeProject, ProjectID: "p"}
		task, err := s.CreateTask(t.Context(), scope, "owner", CreateTaskRequest{
			Title: "Reject proof", Brief: "Work",
			EvidenceRequests: []EvidenceRequest{{ID: "shot", Kind: "image", Description: "Export dialog", NodeID: "w", Required: true}},
			Plan:             proofPlan(),
		})
		if err != nil {
			t.Fatal(err)
		}
		got := waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return v.State.IsTerminal() })
		if got.State != TaskDone || work.Load() != 2 || rev.Load() != 2 {
			t.Fatalf("state=%s work=%d rev=%d", got.State, work.Load(), rev.Load())
		}
		if len(got.Evidence) < 2 || got.Evidence[0].Status != "outdated" || got.Evidence[len(got.Evidence)-1].Status != "valid" {
			t.Fatalf("unexpected evidence history: %+v", got.Evidence)
		}
	})

	t.Run("reject_limit_waive_still_reviews", func(t *testing.T) {
		reg := NewAdapterRegistry()
		var work, rev atomic.Int32
		reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			n := work.Add(1)
			img := append(proofPNG(), byte(n))
			if err := os.WriteFile(filepath.Join(req.EvidenceDir, "shot.png"), img, 0600); err != nil {
				t.Error(err)
			}
			return ExecutionStatus{State: "completed", CandidateRef: "c1", Summary: "done"}, nil
		}))
		reg.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			if rev.Add(1) <= 2 {
				return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "not_met", "shot still missing filter state")}, nil
			}
			return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "met", "checked")}, nil
		}))
		s := proofSvc(t, reg)
		scope := Scope{Kind: ScopeProject, ProjectID: "p"}
		task, err := s.CreateTask(t.Context(), scope, "owner", CreateTaskRequest{
			Title: "Reject limit", Brief: "Work",
			EvidenceRequests: []EvidenceRequest{{ID: "shot", Kind: "image", Description: "Export dialog", NodeID: "w", Required: true}},
			Plan:             proofPlan(),
		})
		if err != nil {
			t.Fatal(err)
		}
		wait := func() Task {
			return waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return v.State == TaskNeedsInput || v.State.IsTerminal() })
		}
		needs := wait()
		if needs.State != TaskNeedsInput || work.Load() != 2 || rev.Load() != 2 {
			t.Fatalf("expected Need You after reject limit: state=%s work=%d rev=%d", needs.State, work.Load(), rev.Load())
		}
		dec := needs.Decisions[len(needs.Decisions)-1]
		if dec.Kind != "evidence_missing" {
			t.Fatalf("expected evidence_missing decision, got %+v", dec)
		}
		if _, err := s.ResolveDecision(t.Context(), scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: dec.ID, Response: "waive", Comment: "Confirmed manually"}); err != nil {
			t.Fatal(err)
		}
		got := wait()
		if got.State != TaskDone || rev.Load() != 3 {
			t.Fatalf("expected fresh review verdict after waiver: state=%s rev=%d", got.State, rev.Load())
		}
	})

	t.Run("evidence_alone_never_passes_review", func(t *testing.T) {
		reg := NewAdapterRegistry()
		reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			if err := os.WriteFile(filepath.Join(req.EvidenceDir, "shot.png"), proofPNG(), 0600); err != nil {
				t.Error(err)
			}
			return ExecutionStatus{State: "completed", CandidateRef: "c1", Summary: "done"}, nil
		}))
		reg.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, _ ExecutionRequest) (ExecutionStatus, error) {
			return ExecutionStatus{State: "completed", Summary: "I looked at the screenshot."}, nil
		}))
		s := proofSvc(t, reg)
		scope := Scope{Kind: ScopeProject, ProjectID: "p"}
		task, err := s.CreateTask(t.Context(), scope, "owner", CreateTaskRequest{
			Title: "No verdict", Brief: "Work",
			EvidenceRequests: []EvidenceRequest{{ID: "shot", Kind: "image", Description: "Export dialog", NodeID: "w", Required: true}},
			Plan:             proofPlan(),
		})
		if err != nil {
			t.Fatal(err)
		}
		got := waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return v.State == TaskNeedsInput || v.State.IsTerminal() })
		if got.State != TaskNeedsInput || got.Decisions[len(got.Decisions)-1].Kind != "review_unclear" {
			t.Fatalf("expected review_unclear Need You, got state=%s decisions=%+v", got.State, got.Decisions)
		}
	})

	t.Run("reject_via_blocking_finding", func(t *testing.T) {
		reg := NewAdapterRegistry()
		var work, rev atomic.Int32
		reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			n := work.Add(1)
			img := append(proofPNG(), byte('f'), byte(n))
			if err := os.WriteFile(filepath.Join(req.EvidenceDir, "shot.png"), img, 0600); err != nil {
				t.Error(err)
			}
			return ExecutionStatus{State: "completed", CandidateRef: "c1", Summary: "done"}, nil
		}))
		reg.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			if rev.Add(1) == 1 {
				return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "met", "code ok", Finding{
					Kind:    "bug",
					Title:   "Proof shot is blank",
					File:    "export.go",
					Line:    1,
					Trigger: "open export dialog and inspect shot",
				})}, nil
			}
			return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "met", "checked")}, nil
		}))
		s := proofSvc(t, reg)
		scope := Scope{Kind: ScopeProject, ProjectID: "p"}
		task, err := s.CreateTask(t.Context(), scope, "owner", CreateTaskRequest{
			Title: "Reject proof via finding", Brief: "Work",
			EvidenceRequests: []EvidenceRequest{{ID: "shot", Kind: "image", Description: "Export dialog", NodeID: "w", Required: true}},
			Plan:             proofPlan(),
		})
		if err != nil {
			t.Fatal(err)
		}
		got := waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return v.State.IsTerminal() })
		if got.State != TaskDone || work.Load() != 2 || rev.Load() != 2 {
			t.Fatalf("state=%s work=%d rev=%d decisions=%+v", got.State, work.Load(), rev.Load(), got.Decisions)
		}
		if len(got.Evidence) < 2 || got.Evidence[0].Status != "outdated" || got.Evidence[len(got.Evidence)-1].Status != "valid" {
			t.Fatalf("unexpected evidence history: %+v", got.Evidence)
		}
	})
}

func TestEvidenceInterruptedCleanup(t *testing.T) {
	home := t.TempDir()
	store := NewMemStore()
	s := NewService(ServiceOptions{EvidenceHome: home, Store: store, DisableAutoExec: true})
	defer s.Close()
	scope := Scope{Kind: ScopeWorkbench, SpaceID: "notes"}
	req := ExecutionRequest{Scope: scope, TaskID: "task", NodeID: "w", AttemptID: "att1"}
	if err := s.prepareEvidence(&req, Task{}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(req.EvidenceDir, "shot.png"), proofPNG(), 0600); err != nil {
		t.Fatal(err)
	}
	// Simulate an interrupted collection that left a .pending-att1-* file on disk.
	evDir := s.evidence.path("evidence", "task")
	if err := privateDir(evDir); err != nil {
		t.Fatal(err)
	}
	pendingTmp := filepath.Join(evDir, ".pending-att1-partial")
	if err := os.WriteFile(pendingTmp, []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	// Also simulate an orphaned running attempt whose process disappeared before result.json.
	orphanDir := s.evidence.inbox("att_orphan")
	if err := privateDir(orphanDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphanDir, "leftover.log"), []byte("abandoned"), 0600); err != nil {
		t.Fatal(err)
	}

	st := ExecutionStatus{State: "completed", CandidateRef: "c1", Summary: "done"}
	s.collectLocalEvidence(t.Context(), scope, "task", "att1", "w", &st, "", "")
	task := Task{
		ID: "task", Revision: 1, Scope: scope, PlanRevision: 1, Plan: *proofPlan(), State: TaskRunning,
		Attempts: []Attempt{
			{ID: "att1", NodeID: "w", State: "running", PlanRevision: 1, Executor: "worker"},
			{ID: "att_orphan", NodeID: "w", State: "running", PlanRevision: 1, Executor: "worker"},
		},
	}
	task.Plan.Nodes[0].State = NodeRunning
	if _, err := store.SaveTask(t.Context(), task, 0, nil, nil); err != nil {
		t.Fatal(err)
	}

	reg := NewAdapterRegistry()
	reg.Register(&reconcileStubAdapter{
		id:        "worker",
		reconcile: func(string, string) (ExecutionStatus, bool, error) { return ExecutionStatus{}, false, nil },
	})
	next := NewService(ServiceOptions{EvidenceHome: home, Store: store, Adapters: reg, DisableAutoExec: true})
	defer next.Close()
	if err := next.ReconcileOnStartup(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pendingTmp); !os.IsNotExist(err) {
		t.Fatalf("expected interrupted pending file to be cleaned up, err=%v", err)
	}
	if _, err := os.Stat(s.evidence.path("attempts", "att1")); !os.IsNotExist(err) {
		t.Fatalf("expected completed attempt inbox to be cleaned up, err=%v", err)
	}
	if _, err := os.Stat(s.evidence.path("attempts", "att_orphan")); !os.IsNotExist(err) {
		t.Fatalf("expected abandoned orphan inbox to be cleaned up, err=%v", err)
	}
	got, err := next.GetTask(t.Context(), scope, "task")
	if err != nil || len(got.Evidence) != 1 {
		t.Fatalf("expected 1 evidence item after restart replay, got %+v err=%v", got.Evidence, err)
	}
	if got.Attempts[1].State != "failed" || got.Attempts[1].ReconciliationStatus != "reconciled" {
		t.Fatalf("expected orphan reconciled as failed, got %+v", got.Attempts[1])
	}
}

// fakeKnowledgeSink keeps notes per project, like the shared memory does.
type fakeKnowledgeSink struct {
	mu    sync.Mutex
	notes map[string]map[string]KnowledgeNote
	saves int
}

func (f *fakeKnowledgeSink) KnowledgeNotes(_ context.Context, projectID string) ([]KnowledgeNote, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []KnowledgeNote
	for _, n := range f.notes[projectID] {
		if n.Active {
			n.Body = ""
			out = append(out, n)
		}
	}
	slices.SortFunc(out, func(a, b KnowledgeNote) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

func (f *fakeKnowledgeSink) KnowledgeNote(_ context.Context, projectID, id string) (KnowledgeNote, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, ok := f.notes[projectID][id]
	if !ok {
		return KnowledgeNote{}, ErrNotFound
	}
	return n, nil
}

func (f *fakeKnowledgeSink) SaveKnowledge(_ context.Context, projectID string, n KnowledgeNote) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.notes[projectID][n.ID].Revision != n.Revision {
		return errors.New("the note changed")
	}
	f.saves++
	n.Revision = fmt.Sprint("r", f.saves)
	f.setLocked(projectID, n)
	return nil
}

func (f *fakeKnowledgeSink) setLocked(projectID string, n KnowledgeNote) {
	if f.notes == nil {
		f.notes = map[string]map[string]KnowledgeNote{}
	}
	if f.notes[projectID] == nil {
		f.notes[projectID] = map[string]KnowledgeNote{}
	}
	f.notes[projectID][n.ID] = n
}

// set changes a note the way the owner does it.
func (f *fakeKnowledgeSink) set(projectID string, n KnowledgeNote) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.setLocked(projectID, n)
}

func (f *fakeKnowledgeSink) snapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, notes := range f.notes {
		for _, n := range notes {
			out = append(out, n.Description+"\n"+n.Body)
		}
	}
	return out
}

func TestEvidenceExcludedFromSharedMemory(t *testing.T) {
	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		if err := os.WriteFile(filepath.Join(req.EvidenceDir, "proof_secret_name.log"), []byte("EVIDENCE_EXCERPT_MARKER"), 0600); err != nil {
			t.Error(err)
		}
		return ExecutionStatus{State: "completed", CandidateRef: "c1", Summary: "done\n```lana-result\n" + `{"outcome":"done","learned":[{"topic":"Log format","statement":"The log is written as plain text."}]}` + "\n```"}, nil
	}))
	reg.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "met", "checked")}, nil
	}))
	sink := &fakeKnowledgeSink{}
	s := NewService(ServiceOptions{
		EvidenceHome: t.TempDir(),
		Adapters:     reg,
		Knowledge:    sink,
		Admission:    NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 2}}),
	})
	defer s.Close()
	scope := Scope{Kind: ScopeProject, ProjectID: "proj"}
	enable := true
	if _, err := s.PatchSettings(t.Context(), scope, "owner", SettingsPatch{KnowledgeLearning: &enable}); err != nil {
		t.Fatal(err)
	}
	task, err := s.CreateTask(t.Context(), scope, "owner", CreateTaskRequest{
		Title: "Memory check", Brief: "Work",
		EvidenceRequests: []EvidenceRequest{{ID: "log1", Kind: "text", Description: "EVIDENCE_DESC_MARKER", NodeID: "w", Required: true}},
		Plan:             proofPlan(),
	})
	if err != nil {
		t.Fatal(err)
	}
	got := waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return v.State.IsTerminal() })
	s.wg.Wait()
	entries := sink.snapshot()
	if got.State != TaskDone || len(got.Evidence) != 1 || len(entries) != 1 {
		t.Fatalf("state=%s evidence=%d learnings=%d", got.State, len(got.Evidence), len(entries))
	}
	for _, forbidden := range []string{"EVIDENCE_EXCERPT_MARKER", "EVIDENCE_DESC_MARKER", "proof_secret_name.log", got.Evidence[0].ID, got.Evidence[0].URL} {
		if strings.Contains(entries[0], forbidden) {
			t.Fatalf("evidence leaked into shared memory: %q in %q", forbidden, entries[0])
		}
	}
}

func TestCandidateDiffNotDuplicatedOnReviewOrCheck(t *testing.T) {
	ctx := context.Background()
	root := initTempGitRepo(t)
	reg := NewAdapterRegistry()
	var reviewerPrompt string
	reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		if err := os.WriteFile(filepath.Join(req.WorktreePath, "README.md"), []byte("updated by worker\n"), 0o644); err != nil {
			return ExecutionStatus{}, err
		}
		return ExecutionStatus{State: "completed", Summary: "updated readme"}, nil
	}))
	reg.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		if req.NodeID == "c" {
			return ExecutionStatus{State: "completed", Summary: "check passed"}, nil
		}
		reviewerPrompt = req.Instructions
		return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "met", "diff inspected")}, nil
	}))

	s := proofSvc(t, reg)
	scope := Scope{Kind: ScopeProject, ProjectID: "diff-once"}
	plan := &Plan{
		Nodes: []PlanNode{
			{ID: "w", Title: "Work", Kind: "work", Role: RoleWorker, StageID: StageInProgress, State: NodePending, Assignee: "worker"},
			{ID: "c", Title: "Check", Kind: "check", Role: RoleReviewer, StageID: StageReview, State: NodePending, Assignee: "reviewer", DependsOn: []string{"w"}},
			{ID: "r", Title: "Review", Kind: "review", Role: RoleReviewer, StageID: StageReview, State: NodePending, Assignee: "reviewer", DependsOn: []string{"c"}},
		},
		Edges: []PlanEdge{
			{From: "w", To: "c", Kind: EdgeOrder},
			{From: "c", To: "r", Kind: EdgeOrder},
		},
	}
	task, err := s.CreateTask(ctx, scope, "owner", CreateTaskRequest{
		Title:     "Single diff",
		Brief:     "Update README",
		Workspace: root,
		Autonomy:  AutonomyAuto,
		Plan:      plan,
	})
	if err != nil {
		t.Fatal(err)
	}
	done := waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return v.State == TaskDone })

	// Reviewer must still receive the candidate diff to review.
	if !strings.Contains(reviewerPrompt, "updated by worker") {
		t.Fatalf("reviewer did not receive the diff it reviews: %q", reviewerPrompt)
	}

	// Proof must contain Candidate diff ONLY for the work step, not for check or review.
	var diffNodes []string
	for _, ev := range done.Evidence {
		if ev.Title == "Candidate diff" {
			diffNodes = append(diffNodes, ev.NodeID)
		}
	}
	if !slices.Equal(diffNodes, []string{"w"}) {
		t.Fatalf("expected Candidate diff only for work step [w], got %v (all evidence=%+v)", diffNodes, done.Evidence)
	}

	// A review/check step that DOES change files must still record its own diff.
	reg2 := NewAdapterRegistry()
	reg2.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		if err := os.WriteFile(filepath.Join(req.WorktreePath, "README.md"), []byte("worker edit\n"), 0o644); err != nil {
			return ExecutionStatus{}, err
		}
		return ExecutionStatus{State: "completed", Summary: "edited"}, nil
	}))
	reg2.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		if err := os.WriteFile(filepath.Join(req.WorktreePath, "README.md"), []byte("worker edit\ncheck tweak\n"), 0o644); err != nil {
			return ExecutionStatus{}, err
		}
		return ExecutionStatus{State: "completed", Summary: "checked and tweaked"}, nil
	}))
	s2 := proofSvc(t, reg2)
	plan2 := &Plan{
		Nodes: []PlanNode{
			{ID: "w", Title: "Work", Kind: "work", Role: RoleWorker, StageID: StageInProgress, State: NodePending, Assignee: "worker"},
			{ID: "c", Title: "Check", Kind: "check", Role: RoleReviewer, StageID: StageReview, State: NodePending, Assignee: "reviewer", DependsOn: []string{"w"}},
		},
		Edges: []PlanEdge{{From: "w", To: "c", Kind: EdgeOrder}},
	}
	task2, err := s2.CreateTask(ctx, scope, "owner", CreateTaskRequest{
		Title:     "Check edits file",
		Brief:     "Update README",
		Workspace: root,
		Autonomy:  AutonomyAuto,
		DoneWhen:  []DoneWhenItem{{ID: "dw", Text: "Done", Check: DoneWhenCheck{Kind: "command", Command: "test -f README.md"}}},
		Plan:      plan2,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Wait until check step c completes.
	got2 := waitForTaskState(t, s2, scope, task2.ID, func(v Task) bool {
		return len(v.Plan.Nodes) >= 2 && v.Plan.Nodes[1].State == NodePassed
	})
	var checkDiff string
	for _, ev := range got2.Evidence {
		if ev.Title == "Candidate diff" && ev.NodeID == "c" {
			checkDiff = ev.Excerpt
		}
	}
	if !strings.Contains(checkDiff, "check tweak") {
		t.Fatalf("expected check step that modified files to record its own Candidate diff, got %q (evidence=%+v)", checkDiff, got2.Evidence)
	}
}
