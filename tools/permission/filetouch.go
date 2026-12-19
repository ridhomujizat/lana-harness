package permission

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/ridhomujizat/lana-harness/core"
)

// FileConflict is another running session of the same project that recently
// wrote or edited the same file (spec 94, REQ-PJ-053).
type FileConflict struct {
	SessionID string
	Agent     string
	Title     string
	RelPath   string
	Minutes   int
}

// FileTouches tracks write/edit calls per project and reports a conflict with
// another running session. It is implemented by the runtime.
type FileTouches interface {
	// CheckFile reports another running session of info's project that touched
	// path within the guard window. path is absolute and cleaned.
	CheckFile(ctx context.Context, info core.SessionInfo, path string) (FileConflict, bool)
}

// fileWriteTools are the tools that write or edit a file.
var fileWriteTools = map[string]bool{"write_file": true, "edit_file": true}

func isFileWriteTool(name string) bool { return fileWriteTools[name] }

// fileConflictReason is the reason text the owner sees in the approval card.
func fileConflictReason(c FileConflict) string {
	return fmt.Sprintf(`Another agent is editing this file: %s is being changed by %s in "%s" (%d min ago).`,
		c.RelPath, c.Agent, c.Title, c.Minutes)
}

// fileConflictWaiting is the tool result the model sees when the owner denies
// the call.
func fileConflictWaiting(c FileConflict) string {
	return fmt.Sprintf("Waiting: %s is editing %s. Try again after it finishes.", c.Agent, c.RelPath)
}

// fileConflictDecision asks the owner before a write/edit of a file another
// running session of the same project just touched, even under trust. It
// returns ok=false when no conflict applies.
func (e *Engine) fileConflictDecision(ctx context.Context, in core.ToolsPreExecuteInput, info core.SessionInfo, agentName, path string, policy core.Policy) (core.ToolDecision, bool) {
	if e.Touches == nil || info.Project == "" || policy == core.PolicyNever || !isFileWriteTool(in.Call.Name) {
		return core.ToolDecision{}, false
	}
	conflict, ok := e.Touches.CheckFile(ctx, info, path)
	if !ok {
		return core.ToolDecision{}, false
	}
	return e.requestFileConflict(ctx, in, agentName, conflict), true
}

func (e *Engine) requestFileConflict(ctx context.Context, in core.ToolsPreExecuteInput, agentName string, c FileConflict) core.ToolDecision {
	reason := fileConflictReason(c)
	if e.Approval == nil {
		return reject("approval is not available")
	}
	// The approval card renders the tool argument; pass the reason text as the
	// argument so the owner sees why the call asks, without a new field.
	display, _ := json.Marshal(map[string]string{"path": reason})
	outcome, err := e.Approval.Request(ctx, core.ApprovalRequest{
		SessionID: in.Call.SessionID, TurnID: in.Call.TurnID, CallID: in.Call.CallID,
		AgentName: agentName, ToolName: in.Call.Name, Input: display, Risk: in.Call.Risk,
		Label: reason,
	})
	if err != nil {
		return reject("approval failed: " + err.Error())
	}
	switch outcome {
	case core.OutcomeAllowedOnce, core.OutcomeAllowedSession, core.OutcomeAllowedVerified:
		return allow(outcome)
	default:
		return core.ToolDecision{Allowed: false, Status: core.ToolStatusError, Reason: fileConflictWaiting(c)}
	}
}
