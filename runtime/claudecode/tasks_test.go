package claudecode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
)

// startTask feeds the lines Claude Code 2.1.358 writes when a background
// command starts, in its order.
func startTask(p *process, id, command, output string) {
	tool := "toolu_" + id
	for _, line := range []string{
		fmt.Sprintf(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":%q,"name":"Bash","input":{"command":%q,"description":"Serve","run_in_background":true}}]}}`, tool, command),
		fmt.Sprintf(`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":%q,"task_type":"local_bash","description":"Serve","start_time":1798293964608}]}`, id),
		fmt.Sprintf(`{"type":"system","subtype":"task_started","task_id":%q,"tool_use_id":%q,"description":"Serve","is_backgrounded":true}`, id, tool),
		fmt.Sprintf(`{"type":"user","message":{"content":[]},"tool_use_result":{"backgroundTaskId":%q,"backgroundOutputPath":%q}}`, id, output),
	} {
		p.dispatch([]byte(line))
	}
}

func taskHarness(t *testing.T) (*harness, *process) {
	t.Helper()
	h := newHarness(t, "hi.jsonl", Options{})
	if _, err := h.run(context.Background(), h.turn("s1")); err != nil {
		t.Fatal(err)
	}
	return h, h.proc("s1")
}

func only(t *testing.T, h *harness) core.RuntimeTask {
	t.Helper()
	tasks := h.rt.SessionTasks("s1")
	if len(tasks) != 1 {
		t.Fatalf("tasks = %+v", tasks)
	}
	return tasks[0]
}

// REQ-JBN-024: command, start, output, and the way a task ended.
func TestSessionTasks(t *testing.T) {
	for _, tc := range []struct {
		name, status, summary, want string
		code                        int
	}{
		{"completed", "completed", "Serve", "exited", 0},
		{"failed", "failed", `Background command "Serve" failed (exit code 7)`, "exited", 7},
		{"failed without a code", "failed", "Serve", "exited", 1},
		{"stopped", "stopped", "Serve", "killed", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, p := taskHarness(t)
			output := filepath.Join(t.TempDir(), "b1.output")
			if err := os.WriteFile(output, []byte(strings.Repeat("x", taskTailBytes)+"ready\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			startTask(p, "b1", "npm run dev", output)
			got := only(t, h)
			if got.ID != "b1" || got.Command != "npm run dev" || got.Status != "running" || got.StartedAt.UnixMilli() != 1798293964608 || !got.EndedAt.IsZero() {
				t.Fatalf("running = %+v", got)
			}
			if len(got.Tail) != taskTailBytes || !strings.HasSuffix(got.Tail, "xready\n") {
				t.Fatalf("tail has %d bytes", len(got.Tail))
			}
			p.dispatch([]byte(fmt.Sprintf(`{"type":"system","subtype":"task_notification","task_id":"b1","status":%q,"summary":%q}`, tc.status, tc.summary)))
			p.dispatch([]byte(noTasksLine))
			if got := only(t, h); got.Status != tc.want || got.ExitCode != tc.code || got.EndedAt.IsZero() {
				t.Fatalf("ended = %+v", got)
			}
		})
	}
}

// A foreground command also sends task lines; it is not a background task. An
// output path that is not the task's own is not read.
func TestSessionTasksIgnoresOtherLines(t *testing.T) {
	h, p := taskHarness(t)
	p.dispatch([]byte(`{"type":"system","subtype":"task_started","task_id":"f1","tool_use_id":"t1","is_backgrounded":false}`))
	p.dispatch([]byte(`{"type":"system","subtype":"task_notification","task_id":"f1","status":"completed"}`))
	if tasks := h.rt.SessionTasks("s1"); len(tasks) != 0 {
		t.Fatalf("tasks = %+v", tasks)
	}
	other := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(other, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	startTask(p, "b1", "ls", other)
	if got := only(t, h); got.Tail != "" {
		t.Fatalf("tail = %q", got.Tail)
	}
}

// The task ends with its process and stays listed as stopped.
func TestSessionTasksEndWithTheProcess(t *testing.T) {
	h, p := taskHarness(t)
	startTask(p, "b1", "npm run dev", "")
	p.stop(0, time.Second)
	<-p.done
	if got := only(t, h); got.Status != "killed" || got.EndedAt.IsZero() {
		t.Fatalf("task = %+v", got)
	}
	h.rt.Close("s1")
	if tasks := h.rt.SessionTasks("s1"); len(tasks) != 0 {
		t.Fatalf("tasks after Close = %+v", tasks)
	}
}

func TestSessionTasksKeepsTheNewest(t *testing.T) {
	h, p := taskHarness(t)
	for i := 0; i < maxKeptTasks+5; i++ {
		startTask(p, fmt.Sprintf("b%d", i), "true", "")
	}
	tasks := h.rt.SessionTasks("s1")
	if len(tasks) != maxKeptTasks || tasks[len(tasks)-1].ID != fmt.Sprintf("b%d", maxKeptTasks+4) || tasks[len(tasks)-1].Status != "running" {
		t.Fatalf("%d tasks, last %+v", len(tasks), tasks[len(tasks)-1])
	}
}

func TestStopTask(t *testing.T) {
	h, p := taskHarness(t)
	startTask(p, "b1", "npm run dev", "")
	for _, id := range [][2]string{{"s1", "nope"}, {"s2", "b1"}} {
		if err := h.rt.StopTask(context.Background(), id[0], id[1]); !errors.Is(err, core.ErrRuntimeTaskNotFound) {
			t.Fatalf("%v: err = %v", id, err)
		}
	}
	for i := 0; i < 2; i++ { // the second stop finds an ended task
		if err := h.rt.StopTask(context.Background(), "s1", "b1"); err != nil {
			t.Fatal(err)
		}
		if got := only(t, h); got.Status != "killed" {
			t.Fatalf("task = %+v", got)
		}
	}
	asked := 0
	for _, line := range h.stdinOf("control_request") {
		if req, _ := line["request"].(map[string]any); req["subtype"] == "stop_task" {
			asked++
			if req["task_id"] != "b1" {
				t.Fatalf("request = %v", req)
			}
		}
	}
	if asked != 1 {
		t.Fatalf("%d stop requests", asked)
	}
}
