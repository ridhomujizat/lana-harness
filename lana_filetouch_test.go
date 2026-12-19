package lana

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/projects"
	"github.com/ridhomujizat/lana-harness/store/memstore"
	"github.com/ridhomujizat/lana-harness/tools/permission"
)

func newFileTouchTestEnv(t *testing.T) (*Runtime, *memstore.Store, projects.Project) {
	t.Helper()
	home := t.TempDir()
	ms := memstore.New()
	ps, err := projects.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	folder := t.TempDir()
	p, err := ps.Create(projects.Project{Name: "Alpha", Lead: "coder", Folder: folder})
	if err != nil {
		t.Fatal(err)
	}
	rt := &Runtime{store: ms, projects: ps}
	return rt, ms, p
}

func createProjectTestSession(t *testing.T, ms *memstore.Store, agent, title, project, folder string) core.SessionInfo {
	t.Helper()
	info, err := ms.Create(context.Background(), core.NewSession{
		Agent: agent, Channel: "web", Address: "owner", Workspace: folder,
		Project: project, Title: title, TitleSource: core.TitleSourceOwner,
	})
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func appendTurnStart(t *testing.T, st core.SessionStore, sessionID, turnID string) {
	t.Helper()
	if _, err := st.Append(context.Background(), sessionID, []core.EventDraft{{
		Kind: core.KindTurnStart, TurnID: turnID,
		Payload: core.TurnStart{V: core.PayloadVersion, TurnID: turnID},
	}}); err != nil {
		t.Fatal(err)
	}
}

func appendTurnEnd(t *testing.T, st core.SessionStore, sessionID, turnID string) {
	t.Helper()
	if _, err := st.Append(context.Background(), sessionID, []core.EventDraft{{
		Kind: core.KindTurnEnd, TurnID: turnID,
		Payload: core.TurnEnd{V: core.PayloadVersion, TurnID: turnID, Reason: "end_turn"},
	}}); err != nil {
		t.Fatal(err)
	}
}

func TestFileTouchTrackerConflict(t *testing.T) {
	ctx := context.Background()
	rt, ms, p := newFileTouchTestEnv(t)
	tracker := newFileTouchTracker(rt)
	base := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	tracker.now = func() time.Time { return base }
	first := createProjectTestSession(t, ms, "coder", "Fix login", p.ID, p.Folder)
	second := createProjectTestSession(t, ms, "writer", "Write tests", p.ID, p.Folder)
	abs := filepath.Join(p.Folder, "src", "a.txt")
	tracker.record(first, abs)

	// Not running yet: no conflict.
	if _, ok := tracker.CheckFile(ctx, second, abs); ok {
		t.Fatal("idle session reported as conflict")
	}
	appendTurnStart(t, ms, first.ID, "t1")

	tracker.now = func() time.Time { return base.Add(2 * time.Minute) }
	conflict, ok := tracker.CheckFile(ctx, second, abs)
	if !ok {
		t.Fatal("expected a file conflict")
	}
	if conflict.SessionID != first.ID || conflict.Agent != "coder" || conflict.Title != "Fix login" ||
		conflict.RelPath != "src/a.txt" || conflict.Minutes != 2 {
		t.Fatalf("conflict=%+v", conflict)
	}

	// Same session, different file, and past the window are not conflicts.
	if _, ok := tracker.CheckFile(ctx, first, abs); ok {
		t.Fatal("same session reported as conflict")
	}
	if _, ok := tracker.CheckFile(ctx, second, filepath.Join(p.Folder, "src", "b.txt")); ok {
		t.Fatal("different file reported as conflict")
	}
	tracker.now = func() time.Time { return base.Add(16 * time.Minute) }
	if _, ok := tracker.CheckFile(ctx, second, abs); ok {
		t.Fatal("touch older than 15 minutes reported as conflict")
	}
}

func TestFileTouchTrackerFinishedAndProjectIsolation(t *testing.T) {
	ctx := context.Background()
	rt, ms, p := newFileTouchTestEnv(t)
	tracker := newFileTouchTracker(rt)
	base := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	tracker.now = func() time.Time { return base }
	first := createProjectTestSession(t, ms, "coder", "Fix login", p.ID, p.Folder)
	second := createProjectTestSession(t, ms, "writer", "Write tests", p.ID, p.Folder)
	appendTurnStart(t, ms, first.ID, "t1")
	abs := filepath.Join(p.Folder, "src", "a.txt")
	tracker.record(first, abs)
	if _, ok := tracker.CheckFile(ctx, second, abs); !ok {
		t.Fatal("expected a conflict while the first session runs")
	}

	// Another project's session does not see the touch.
	otherProject, err := rt.projects.Create(projects.Project{Name: "Beta", Lead: "coder", Folder: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	other := createProjectTestSession(t, ms, "coder", "Beta chat", otherProject.ID, otherProject.Folder)
	if _, ok := tracker.CheckFile(ctx, other, abs); ok {
		t.Fatal("different project reported as conflict")
	}

	// Once the first session finishes, there is no conflict.
	appendTurnEnd(t, ms, first.ID, "t1")
	if _, ok := tracker.CheckFile(ctx, second, abs); ok {
		t.Fatal("finished session reported as conflict")
	}
}

func TestFileTouchTrackerRecordsSuccessfulWrites(t *testing.T) {
	ctx := context.Background()
	rt, ms, p := newFileTouchTestEnv(t)
	tracker := newFileTouchTracker(rt)
	base := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	tracker.now = func() time.Time { return base }
	first := createProjectTestSession(t, ms, "coder", "Fix login", p.ID, p.Folder)
	second := createProjectTestSession(t, ms, "writer", "Write tests", p.ID, p.Folder)
	plain, err := ms.Create(ctx, core.NewSession{
		Agent: "coder", Channel: "web", Address: "owner", Workspace: p.Folder,
		Title: "Plain", TitleSource: core.TitleSourceOwner,
	})
	if err != nil {
		t.Fatal(err)
	}
	appendTurnStart(t, ms, first.ID, "t1")

	next := func(_ context.Context, in core.ToolsPostExecuteInput) (core.ToolOutput, error) {
		return in.Output, nil
	}
	call := func(sessionID, tool, path string, status core.ToolStatus) {
		t.Helper()
		input, _ := json.Marshal(map[string]string{"path": path})
		in := core.ToolsPostExecuteInput{
			Call:   core.ToolCall{SessionID: sessionID, TurnID: "t", CallID: "c", Name: tool, Input: input},
			Output: core.ToolOutput{Status: status, Output: "result"},
		}
		if _, err := tracker.toolsPostExecute(ctx, in, next); err != nil {
			t.Fatal(err)
		}
	}
	conflicts := func(path string) bool {
		_, ok := tracker.CheckFile(ctx, second, filepath.Join(p.Folder, path))
		return ok
	}

	call(first.ID, "write_file", "a.txt", core.ToolStatusSuccess)
	if !conflicts("a.txt") {
		t.Fatal("successful write_file was not recorded")
	}
	call(first.ID, "edit_file", "b.txt", core.ToolStatusSuccess)
	if !conflicts("b.txt") {
		t.Fatal("successful edit_file was not recorded")
	}
	call(first.ID, "write_file", "c.txt", core.ToolStatusError)
	if conflicts("c.txt") {
		t.Fatal("failed write_file was recorded")
	}
	call(first.ID, "read_file", "d.txt", core.ToolStatusSuccess)
	if conflicts("d.txt") {
		t.Fatal("read_file was recorded")
	}
	call(plain.ID, "write_file", "e.txt", core.ToolStatusSuccess)
	if conflicts("e.txt") {
		t.Fatal("session without a project was recorded")
	}
}

func TestRuntimeFileTouchWiring(t *testing.T) {
	rt, _ := newProjectsTestRuntime(t)
	ctx := context.Background()
	p := makeTestProject(t, rt, projects.Project{Members: []string{"member"}})
	first, err := rt.CreateProjectSession(ctx, "web", "owner", "assistant", p.ID)
	if err != nil {
		t.Fatal(err)
	}
	second, err := rt.CreateProjectSession(ctx, "web", "owner", "member", p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if titles, ok := rt.store.(core.SessionTitleStore); ok {
		if _, err := titles.SetSessionTitle(ctx, first.ID, "Fix login", core.TitleSourceOwner, false); err != nil {
			t.Fatal(err)
		}
		if _, err := titles.SetSessionTitle(ctx, second.ID, "Write tests", core.TitleSourceOwner, false); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := rt.coreCtx.Lookup(permission.ServiceKeyPermission); !ok {
		t.Fatal("permission engine service is not exposed")
	}

	writeCall := func(sessionID, callID string) core.ToolCall {
		return core.ToolCall{
			SessionID: sessionID, TurnID: "t", CallID: callID, Name: "write_file",
			Input: json.RawMessage(`{"path":"src/a.txt","content":"x"}`), Risk: core.RiskWrite,
		}
	}
	// Record the first session's successful write through the runtime hook.
	if _, err := rt.coreCtx.Hooks.ToolsPostExecute.Call(ctx, core.ToolsPostExecuteInput{
		Call:   writeCall(first.ID, "c1"),
		Output: core.ToolOutput{Status: core.ToolStatusSuccess, Output: "Created src/a.txt"},
	}); err != nil {
		t.Fatal(err)
	}
	appendTurnStart(t, rt.store, first.ID, "t1")

	var requests []core.ApprovalRequest
	outcome := core.OutcomeAllowedOnce
	rt.coreCtx.Hooks.ApprovalRequest.Use(func(_ context.Context, req core.ApprovalRequest, _ core.Next[core.ApprovalRequest, core.ApprovalOutcome]) (core.ApprovalOutcome, error) {
		requests = append(requests, req)
		return outcome, nil
	})
	preExecute := func() core.ToolDecision {
		t.Helper()
		decision, err := rt.coreCtx.Hooks.ToolsPreExecute.Call(ctx, core.ToolsPreExecuteInput{
			AgentName: "member", Call: writeCall(second.ID, "c2"),
		})
		if err != nil {
			t.Fatal(err)
		}
		return decision
	}

	decision := preExecute()
	if !decision.Allowed {
		t.Fatalf("approved conflict was not allowed: %+v", decision)
	}
	if len(requests) != 1 {
		t.Fatalf("approval requests=%d want 1", len(requests))
	}
	wantReason := `Another agent is editing this file: src/a.txt is being changed by assistant in "Fix login" (0 min ago).`
	if requests[0].Label != wantReason {
		t.Fatalf("reason label=%q want %q", requests[0].Label, wantReason)
	}
	var display map[string]string
	if err := json.Unmarshal(requests[0].Input, &display); err != nil || display["path"] != wantReason {
		t.Fatalf("approval input=%s err=%v", requests[0].Input, err)
	}

	outcome = core.OutcomeRejected
	decision = preExecute()
	if decision.Allowed || decision.Status != core.ToolStatusError ||
		decision.Reason != "Waiting: assistant is editing src/a.txt. Try again after it finishes." {
		t.Fatalf("denied conflict decision=%+v", decision)
	}
	if len(requests) != 2 {
		t.Fatalf("approval requests=%d want 2", len(requests))
	}

	// After the first session finishes, the second session's call runs without asking.
	appendTurnEnd(t, rt.store, first.ID, "t1")
	decision = preExecute()
	if !decision.Allowed {
		t.Fatalf("call after the first session finished was not allowed: %+v", decision)
	}
	if len(requests) != 2 {
		t.Fatalf("approval requests=%d want 2 after first session finished", len(requests))
	}
}
