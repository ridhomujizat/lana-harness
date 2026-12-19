package permission

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
)

type fakeFileTouches struct {
	conflict FileConflict
	ok       bool
	calls    int
	lastInfo core.SessionInfo
	lastPath string
}

func (f *fakeFileTouches) CheckFile(_ context.Context, info core.SessionInfo, path string) (FileConflict, bool) {
	f.calls++
	f.lastInfo = info
	f.lastPath = path
	return f.conflict, f.ok
}

// projectSetup creates the existing test setup and a session that belongs to a
// project.
func projectSetup(t *testing.T, agent core.AgentConfig) (*testSetup, core.SessionInfo) {
	t.Helper()
	s := setup(t, agent, false)
	info, err := s.store.Create(context.Background(), core.NewSession{
		Agent: "coder", Channel: "library", Workspace: s.ws, Project: "proj-1", Title: "Fix login",
	})
	if err != nil {
		t.Fatal(err)
	}
	return s, info
}

func TestFileConflictAsksUnderTrust(t *testing.T) {
	for _, tool := range []string{"write_file", "edit_file"} {
		t.Run(tool, func(t *testing.T) {
			s, info := projectSetup(t, core.AgentConfig{Permission: "trust"})
			touches := &fakeFileTouches{
				ok:       true,
				conflict: FileConflict{SessionID: "other", Agent: "writer", Title: "Write docs", RelPath: "src/a.txt", Minutes: 2},
			}
			approval := &fakeApproval{outcome: core.OutcomeAllowedOnce}
			engine := &Engine{Store: s.store, Config: s.config, Approval: approval, Touches: touches}

			input := `{"path":"src/a.txt","content":"x"}`
			if tool == "edit_file" {
				input = `{"path":"src/a.txt","old_string":"a","new_string":"b"}`
			}
			got, err := engine.Handle(context.Background(), callInput(info.ID, tool, input), nil)
			if err != nil || !got.Allowed || got.Outcome != core.OutcomeAllowedOnce {
				t.Fatalf("decision=%+v err=%v", got, err)
			}
			if touches.calls != 1 {
				t.Fatalf("CheckFile calls=%d want 1", touches.calls)
			}
			if want := filepath.Join(info.Workspace, "src", "a.txt"); touches.lastPath != want {
				t.Fatalf("CheckFile path=%q want %q", touches.lastPath, want)
			}
			if approval.calls.Load() != 1 {
				t.Fatalf("approval calls=%d want 1", approval.calls.Load())
			}
			wantReason := `Another agent is editing this file: src/a.txt is being changed by writer in "Write docs" (2 min ago).`
			if approval.last.Label != wantReason {
				t.Fatalf("label=%q want %q", approval.last.Label, wantReason)
			}
			var display map[string]string
			if err := json.Unmarshal(approval.last.Input, &display); err != nil || display["path"] != wantReason {
				t.Fatalf("display input=%s err=%v want path=%q", approval.last.Input, err, wantReason)
			}
			if approval.last.ToolName != tool || approval.last.Risk != core.RiskWrite {
				t.Fatalf("approval=%+v", approval.last)
			}
		})
	}
}

func TestFileConflictDenyReturnsWaiting(t *testing.T) {
	s, info := projectSetup(t, core.AgentConfig{Permission: "trust"})
	touches := &fakeFileTouches{
		ok:       true,
		conflict: FileConflict{SessionID: "other", Agent: "writer", Title: "Write docs", RelPath: "src/a.txt", Minutes: 2},
	}
	approval := &fakeApproval{outcome: core.OutcomeRejected}
	engine := &Engine{Store: s.store, Config: s.config, Approval: approval, Touches: touches}

	got, err := engine.Handle(context.Background(), callInput(info.ID, "edit_file", `{"path":"src/a.txt","old_string":"a","new_string":"b"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Allowed {
		t.Fatalf("denied conflict was allowed: %+v", got)
	}
	if got.Status != core.ToolStatusError {
		t.Fatalf("status=%q want %q", got.Status, core.ToolStatusError)
	}
	want := "Waiting: writer is editing src/a.txt. Try again after it finishes."
	if got.Reason != want {
		t.Fatalf("reason=%q want %q", got.Reason, want)
	}
	if approval.calls.Load() != 1 {
		t.Fatalf("approval calls=%d want 1", approval.calls.Load())
	}
}

func TestFileConflictApprovalEventCarriesReason(t *testing.T) {
	s, info := projectSetup(t, core.AgentConfig{Permission: "trust"})
	touches := &fakeFileTouches{
		ok:       true,
		conflict: FileConflict{SessionID: "other", Agent: "writer", Title: "Write docs", RelPath: "src/a.txt", Minutes: 2},
	}
	s.hooks.ApprovalRequest.SetDefault(func(context.Context, core.ApprovalRequest) (core.ApprovalOutcome, error) {
		return core.OutcomeAllowedOnce, nil
	})
	service := NewApprovalService(s.store, s.hooks, s.config)
	engine := &Engine{Store: s.store, Config: s.config, Approval: service, Touches: touches}

	if got, err := engine.Handle(context.Background(), callInput(info.ID, "write_file", `{"path":"src/a.txt","content":"x"}`), nil); err != nil || !got.Allowed {
		t.Fatalf("decision=%+v err=%v", got, err)
	}
	asked, _ := approvalEvents(t, s, info.ID)
	if len(asked) != 1 {
		t.Fatalf("asked=%d want 1", len(asked))
	}
	want := `Another agent is editing this file: src/a.txt is being changed by writer in "Write docs" (2 min ago).`
	if asked[0].Label != want {
		t.Fatalf("asked label=%q want %q", asked[0].Label, want)
	}
}

func TestFileConflictNoConflictUnchanged(t *testing.T) {
	s, info := projectSetup(t, core.AgentConfig{Permission: "trust"})
	touches := &fakeFileTouches{ok: false}
	approval := &fakeApproval{outcome: core.OutcomeRejected}
	engine := &Engine{Store: s.store, Config: s.config, Approval: approval, Touches: touches}

	got, err := engine.Handle(context.Background(), callInput(info.ID, "write_file", `{"path":"src/a.txt","content":"x"}`), nil)
	if err != nil || !got.Allowed {
		t.Fatalf("decision=%+v err=%v", got, err)
	}
	if approval.calls.Load() != 0 {
		t.Fatalf("approval calls=%d want 0", approval.calls.Load())
	}
	if touches.calls != 1 {
		t.Fatalf("CheckFile calls=%d want 1", touches.calls)
	}
}

func TestFileConflictNoProjectUnchanged(t *testing.T) {
	s := setup(t, core.AgentConfig{Permission: "trust"}, false)
	touches := &fakeFileTouches{ok: true, conflict: FileConflict{Agent: "writer", Title: "Write docs", RelPath: "a.txt", Minutes: 1}}
	approval := &fakeApproval{outcome: core.OutcomeRejected}
	engine := &Engine{Store: s.store, Config: s.config, Approval: approval, Touches: touches}

	got, err := engine.Handle(context.Background(), callInput(s.session.ID, "write_file", `{"path":"a.txt","content":"x"}`), nil)
	if err != nil || !got.Allowed {
		t.Fatalf("decision=%+v err=%v", got, err)
	}
	if touches.calls != 0 || approval.calls.Load() != 0 {
		t.Fatalf("tracker calls=%d approval calls=%d want 0", touches.calls, approval.calls.Load())
	}
}

func TestFileConflictPolicyNeverUnchanged(t *testing.T) {
	s, info := projectSetup(t, core.AgentConfig{Permission: "never"})
	touches := &fakeFileTouches{ok: true, conflict: FileConflict{Agent: "writer", Title: "Write docs", RelPath: "src/a.txt", Minutes: 1}}
	approval := &fakeApproval{outcome: core.OutcomeAllowedOnce}
	engine := &Engine{Store: s.store, Config: s.config, Approval: approval, Touches: touches}

	got, err := engine.Handle(context.Background(), callInput(info.ID, "write_file", `{"path":"src/a.txt","content":"x"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Allowed || got.Reason != "policy never" {
		t.Fatalf("decision=%+v want policy never", got)
	}
	if touches.calls != 0 || approval.calls.Load() != 0 {
		t.Fatalf("tracker calls=%d approval calls=%d want 0", touches.calls, approval.calls.Load())
	}
}

func TestFileConflictIgnoresReads(t *testing.T) {
	s, info := projectSetup(t, core.AgentConfig{Permission: "trust"})
	touches := &fakeFileTouches{ok: true, conflict: FileConflict{Agent: "writer", Title: "Write docs", RelPath: "src/a.txt", Minutes: 1}}
	approval := &fakeApproval{outcome: core.OutcomeRejected}
	engine := &Engine{Store: s.store, Config: s.config, Approval: approval, Touches: touches}

	got, err := engine.Handle(context.Background(), callInput(info.ID, "read_file", `{"path":"src/a.txt"}`), nil)
	if err != nil || !got.Allowed {
		t.Fatalf("decision=%+v err=%v", got, err)
	}
	if touches.calls != 0 || approval.calls.Load() != 0 {
		t.Fatalf("tracker calls=%d approval calls=%d want 0", touches.calls, approval.calls.Load())
	}
}
