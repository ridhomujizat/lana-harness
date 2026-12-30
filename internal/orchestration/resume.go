package orchestration

import (
	"cmp"
	"context"
	"crypto/rand"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// conversations is a tool that can go on in an earlier conversation.
type conversations interface{ ResumesConversation() bool }

// ResumesConversation reports whether the tool takes a name for a new
// conversation and can continue it later. Others get the handover text.
func (a *BuiltinCLIAdapter) ResumesConversation() bool { return a.id == "claude-code" }

func newConversationID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// resumable returns the last attempt of a step when its conversation and its
// work folder can be used again: the same worker, model and account, the same
// assignment and inputs, and a folder that still holds exactly the last files.
func (s *Service) resumable(ctx context.Context, t Task, n PlanNode, att Attempt, adapter Adapter) *Attempt {
	c, ok := adapter.(conversations)
	if !t.project() || n.Kind != "work" || att.ReusedSourceSession || !ok || !c.ResumesConversation() {
		return nil
	}
	var last *Attempt
	for i := range t.Attempts {
		if a := &t.Attempts[i]; a.NodeID == n.ID && a.ID != att.ID {
			last = a
		}
	}
	if last == nil || last.ErrorCode == CodeNoProgress || last.ConversationID == "" || !last.TaskOwnedWorktree || last.WorktreePath == "" ||
		last.Executor != att.Executor || last.ProfileID != att.ProfileID || last.ProviderID != att.ProviderID || last.ModelID != att.ModelID ||
		last.Effort != att.Effort || last.AccountRef != att.AccountRef || cmp.Or(last.DeviceID, "local") != cmp.Or(att.DeviceID, "local") ||
		last.StepKey != att.StepKey {
		return nil
	}
	// The key of the inputs alone: n already carries the text of the prompt.
	if key := inputKey(PlanNode{}, att.Inputs); key == "" || key != inputKey(PlanNode{}, last.Inputs) {
		return nil
	}
	if clean, err := s.workspace.IsClean(ctx, last.WorktreePath); err != nil || !clean {
		return nil
	}
	if head := s.workspace.CommitSHA(ctx, last.WorktreePath); head == "" || head != cmp.Or(n.ResumeRef, last.BaseRef) {
		return nil
	}
	return last
}

// resumePrompt sends the assignment again, because the evidence folder, the
// findings of a review and the reason of the retry can be new.
func resumePrompt(req ExecutionRequest) string {
	return "Go on with your step. Your files are in this folder as you left them, so do not start over. This is the current assignment:\n\n" + formatScopedPrompt(req)
}

// conversationGone reports whether the tool no longer has the conversation.
func conversationGone(st ExecutionStatus) bool {
	return st.State == "failed" && strings.Contains(strings.ToLower(st.Error), "no conversation found")
}

const progressInstructions = `
Do this step yourself. Start no other agents and send them no messages: Lana gives the other steps to other workers.
Batch independent reads and searches. Reuse results unless the file or question changed. Wait for running tests instead of polling in a tight loop.
After edits run focused regression tests for this step and report exact outcomes. Leave duplicate full-suite runs to configured Lana checks on the combined candidate unless explicitly required here. Never skip required checks. If stuck, report the specific blocker and the smallest next check instead of repeating calls.
When a long part of your work can be counted, print a line such as "lana-progress: 12/40 scenes" now and then. Never guess a number.`

var progressLine = regexp.MustCompile(`(?m)^\s*lana-progress:\s*(\d{1,9})\s*/\s*(\d{1,9})(?:[ \t]+(\S.{0,39}))?\s*$`)

// readProgress returns the last measured progress in some output.
func readProgress(text string, now time.Time) *StepProgress {
	found := progressLine.FindAllStringSubmatch(text, -1)
	for _, m := range slices.Backward(found) {
		done, _ := strconv.Atoi(m[1])
		total, _ := strconv.Atoi(m[2])
		if total > 0 && done <= total {
			return &StepProgress{Done: done, Total: total, Unit: strings.TrimSpace(m[3]), At: now}
		}
	}
	return nil
}

// showProgress adds what running workers have measured.
func (s *Service) showProgress(t *Task) {
	for i := range t.Attempts {
		if a := &t.Attempts[i]; a.State == "running" {
			s.observeAttempt(a)
			if p, ok := s.progress.Load(a.ID); ok {
				a.Progress = p.(*StepProgress)
			}
		}
	}
}

// maxSameFailure is how often one tool call may fail in the same way in a row.
// A quiet or slow worker is never stopped for that alone.
const maxSameFailure = 10

// loopWatch finds a worker that repeats a failing tool call.
type loopWatch struct {
	call, last string
	times      int
	stop       func(call string)
}

func (w *loopWatch) result(text string, failed bool) {
	if w == nil {
		return
	}
	key := w.call + "\n" + text
	if !failed {
		w.last, w.times = "", 0
		return
	}
	if key != w.last {
		w.last, w.times = key, 0
	}
	if w.times++; w.times == maxSameFailure {
		w.stop(w.call)
	}
}

// recordConversation saves the name of the conversation before the tool starts,
// so a restart of Lana can still continue it.
func (s *Service) recordConversation(scope Scope, taskID, attemptID, id string) {
	mu := s.scopeMutex(scope.Key())
	mu.Lock()
	defer mu.Unlock()
	ctx := context.Background()
	t, err := s.store.GetTask(ctx, scope.Key(), taskID)
	if err != nil {
		return
	}
	i := slices.IndexFunc(t.Attempts, func(a Attempt) bool { return a.ID == attemptID && a.State == "running" })
	if i < 0 {
		return
	}
	t.Attempts[i].ConversationID = id
	t.Revision++
	t.UpdatedAt = s.now().UTC()
	_, _ = s.store.SaveTask(ctx, t, t.Revision-1, nil, nil)
}
