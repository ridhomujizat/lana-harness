package orchestration

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestWorkerEventsBecomeATerminal(t *testing.T) {
	for name, tc := range map[string]struct{ in, answer, shown string }{
		"claude": {`{"type":"system","subtype":"init"}
{"type":"assistant","message":{"content":[{"type":"text","text":"I look first."},{"type":"tool_use","name":"Bash","input":{"command":"cat a.txt"}}]}}
{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"hi"}]}}
{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Edit","input":{"file_path":"b.go"}}]}}
{"type":"result","subtype":"success","result":"All done."}`, "All done.", "I look first.\n$ cat a.txt\n  hi\n> Edit b.go\n"},
		"command-code": {`{"type":"event","event":{"type":"text_delta","delta":"I"}}
{"type":"event","event":{"type":"message_end","content":[{"type":"thinking","thinking":"hm"},{"type":"text","text":"Reading."}]}}
{"type":"event","event":{"type":"tool_queued","toolName":"shell_command","input":{"command":"ls"}}}
{"type":"event","event":{"type":"tool_completed","toolName":"shell_command","result":[{"type":"text","text":"a\nb\n"}]}}
{"type":"result","subtype":"success","finalText":"Two files."}`, "Two files.", "Reading.\n$ ls\n  a\n  b\n"},
		"antigravity": {`{"event":"step_update","step_update":{"state":"ACTIVE","step_type":"tool","tool_info":{"name":"run_command","parameters":{"CommandLine":"ls"}}}}
{"event":"step_update","step_update":{"state":"DONE","step_type":"tool","tool_info":{"name":"run_command","output":"a"}}}
{"event":"step_update","step_update":{"state":"ACTIVE","step_type":"agent_response","text_delta":"One "}}
{"event":"step_update","step_update":{"state":"ACTIVE","step_type":"agent_response","text_delta":"file."}}
{"event":"result","result":{"status":"SUCCESS","response":"One file."}}`, "One file.", "$ ls\n  a\nOne file."},
		"plain": {"done\nVERDICT: ACCEPTED", "done\nVERDICT: ACCEPTED\n", "done\nVERDICT: ACCEPTED\n"},
	} {
		t.Run(name, func(t *testing.T) {
			var log strings.Builder
			r := &eventReader{log: &log}
			for _, b := range []byte(tc.in) {
				_, _ = r.Write([]byte{b})
			}
			if got := r.text(); got != tc.answer {
				t.Fatalf("answer = %q", got)
			}
			if log.String() != tc.shown {
				t.Fatalf("shown = %q", log.String())
			}
		})
	}
}

func TestAttemptOutputIsKeptAndRemovedWithTheTask(t *testing.T) {
	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("maker", fullCaps(false), func(_ context.Context, r ExecutionRequest) (ExecutionStatus, error) {
		_, _ = r.Log.Write([]byte("\x1b[32mline one\x1b[0m\nsecond é line\nlast"))
		return ExecutionStatus{State: "completed", Summary: "done"}, nil
	}))
	s := newTaskActionService(t, reg, true)
	scope := taskActionScope(t, s)
	task, err := s.CreateTask(t.Context(), scope, "owner", CreateTaskRequest{Title: "T", Brief: "Do it", Coordinator: "maker", Autonomy: AutonomyAuto, Workspace: initTempGitRepo(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.wg.Wait)
	answerStages(t, s, scope, task.ID, "maker")
	got := waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return len(v.Attempts) > 0 && v.Attempts[0].State == "completed" })
	id := got.Attempts[0].ID
	first, err := s.ReadAttemptOutput(t.Context(), scope, task.ID, id, 0)
	if err != nil || !first.Available || first.Running || first.Text != "line one\nsecond é line\nlast" {
		t.Fatalf("output = %+v, %v", first, err)
	}
	if next, err := s.ReadAttemptOutput(t.Context(), scope, task.ID, id, 9); err != nil || next.Text != "second é line\nlast" || next.Next != first.Next {
		t.Fatalf("rest = %+v, %v", next, err)
	}
	if _, err := s.ReadAttemptOutput(t.Context(), scope, task.ID, "att_other", 0); err == nil {
		t.Fatal("an attempt of another task was readable")
	}
	s.wg.Wait()
	if err := s.DeleteTaskEvidence(t.Context(), scope, task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.evidence.path("output", id)); !os.IsNotExist(err) {
		t.Fatalf("output still there: %v", err)
	}
}
