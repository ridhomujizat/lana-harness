package claudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
)

// Statuses of a background task, the same words as lana's own jobs.
const (
	taskRunning = "running"
	taskExited  = "exited"
	taskKilled  = "killed"
)

const (
	// maxKeptTasks is how many tasks of one session are remembered.
	maxKeptTasks = 20
	// taskTailBytes is how much of a task's output SessionTasks returns.
	taskTailBytes = 16000
	stopTaskWait  = 10 * time.Second
)

// task is one background task of Claude Code with the file of its output.
type task struct {
	core.RuntimeTask
	output string
}

// taskBook remembers the background tasks of one lana session. It outlives
// the process, so a task that ended with it is still shown as stopped.
type taskBook struct {
	mu       sync.Mutex
	tasks    []*task           // oldest first
	commands map[string]string // background shell commands by tool call ID
}

// book returns the session's task book, made on first use.
func (r *Runtime) book(sessionID string) *taskBook {
	r.mu.Lock()
	defer r.mu.Unlock()
	b := r.books[sessionID]
	if b == nil {
		b = &taskBook{commands: map[string]string{}}
		r.books[sessionID] = b
	}
	return b
}

// backgroundTasks is a system/background_tasks_changed line: the tasks that
// still run in the background of the process.
type backgroundTasks struct {
	Tasks []struct {
		ID          string `json:"task_id"`
		Description string `json:"description"`
		StartTime   int64  `json:"start_time"`
	} `json:"tasks"`
}

// taskEvent is a system/task_started or system/task_notification line.
type taskEvent struct {
	ID         string `json:"task_id"`
	ToolUseID  string `json:"tool_use_id"`
	Status     string `json:"status"`
	OutputFile string `json:"output_file"`
	Summary    string `json:"summary"`
}

func (b *taskBook) find(id string) *task {
	for _, t := range b.tasks {
		if t.ID == id {
			return t
		}
	}
	return nil
}

func (t *task) end(status string, code int) {
	if t.Status == taskRunning {
		t.Status, t.ExitCode, t.EndedAt = status, code, time.Now()
	}
}

// setOutput keeps the output file. Claude Code names it after the task.
func (t *task) setOutput(path string) {
	if filepath.IsAbs(path) && filepath.Base(path) == t.ID+".output" {
		t.output = path
	}
}

// changed applies the list of running tasks.
func (b *taskBook) changed(list backgroundTasks) {
	b.mu.Lock()
	defer b.mu.Unlock()
	running := map[string]bool{}
	for _, item := range list.Tasks {
		if item.ID == "" {
			continue
		}
		running[item.ID] = true
		if b.find(item.ID) != nil {
			continue
		}
		started := time.Now()
		if item.StartTime > 0 {
			started = time.UnixMilli(item.StartTime)
		}
		b.tasks = append(b.tasks, &task{RuntimeTask: core.RuntimeTask{
			ID: item.ID, Command: item.Description, Status: taskRunning, StartedAt: started,
		}})
	}
	for _, t := range b.tasks {
		if !running[t.ID] {
			t.end(taskKilled, 0)
		}
	}
	for i := 0; len(b.tasks) > maxKeptTasks && i < len(b.tasks); {
		if b.tasks[i].Status == taskRunning {
			i++
			continue
		}
		b.tasks = append(b.tasks[:i], b.tasks[i+1:]...)
	}
}

var exitCodeRe = regexp.MustCompile(`exit code (\d+)`)

// event applies a task_started or task_notification line.
func (b *taskBook) event(ev taskEvent) {
	b.mu.Lock()
	defer b.mu.Unlock()
	t := b.find(ev.ID)
	if t == nil {
		return // a foreground command, or a task of an earlier process
	}
	if command := b.commands[ev.ToolUseID]; command != "" {
		t.Command = command
		delete(b.commands, ev.ToolUseID)
	}
	t.setOutput(ev.OutputFile)
	switch ev.Status {
	case "completed":
		t.end(taskExited, 0)
	case "failed":
		code := 1
		if m := exitCodeRe.FindStringSubmatch(ev.Summary); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil && n != 0 {
				code = n
			}
		}
		t.end(taskExited, code)
	case "stopped", "killed":
		t.end(taskKilled, 0)
	}
}

// observe reads the lines that tell about background tasks.
func (b *taskBook) observe(kind, subtype string, line []byte) {
	switch {
	case kind == "system" && subtype == "background_tasks_changed":
		var list backgroundTasks
		if json.Unmarshal(line, &list) == nil {
			b.changed(list)
		}
	case kind == "system" && (subtype == "task_started" || subtype == "task_notification"):
		var ev taskEvent
		if json.Unmarshal(line, &ev) == nil {
			b.event(ev)
		}
	case kind == "assistant" && bytes.Contains(line, []byte(`"run_in_background"`)):
		var msg assistantLine
		if json.Unmarshal(line, &msg) != nil {
			return
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		for _, block := range msg.Message.Content {
			var input struct {
				Command    string `json:"command"`
				Background bool   `json:"run_in_background"`
			}
			if block.Type == "tool_use" && json.Unmarshal(block.Input, &input) == nil && input.Background && input.Command != "" {
				b.commands[block.ID] = input.Command
			}
		}
	case kind == "user" && bytes.Contains(line, []byte(`"backgroundOutputPath"`)):
		var msg struct {
			Result struct {
				ID   string `json:"backgroundTaskId"`
				Path string `json:"backgroundOutputPath"`
			} `json:"tool_use_result"`
		}
		if json.Unmarshal(line, &msg) != nil {
			return
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		if t := b.find(msg.Result.ID); t != nil {
			t.setOutput(msg.Result.Path)
		}
	}
}

// stopAll marks the running tasks as stopped: they ended with their process.
func (b *taskBook) stopAll() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, t := range b.tasks {
		t.end(taskKilled, 0)
	}
	clear(b.commands)
}

// list returns the tasks, oldest first, with the end of their output.
func (b *taskBook) list() []core.RuntimeTask {
	b.mu.Lock()
	tasks := make([]task, 0, len(b.tasks))
	for _, t := range b.tasks {
		tasks = append(tasks, *t)
	}
	b.mu.Unlock()
	out := make([]core.RuntimeTask, 0, len(tasks))
	for _, t := range tasks {
		t.Tail = fileTail(t.output, taskTailBytes)
		out = append(out, t.RuntimeTask)
	}
	return out
}

// fileTail returns the last n bytes of a regular file, or "".
func fileTail(path string, n int64) string {
	if path == "" {
		return ""
	}
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return ""
	}
	if size := info.Size(); size > n {
		if _, err := f.Seek(size-n, io.SeekStart); err != nil {
			return ""
		}
	}
	data, _ := io.ReadAll(io.LimitReader(f, n))
	return string(data)
}

// SessionTasks returns the background tasks Claude Code started in a lana
// session, oldest first (core.RuntimeTasks).
func (r *Runtime) SessionTasks(sessionID string) []core.RuntimeTask {
	r.mu.Lock()
	b := r.books[sessionID]
	r.mu.Unlock()
	if b == nil {
		return nil
	}
	return b.list()
}

// StopTask asks Claude Code to stop one background task (core.RuntimeTasks).
func (r *Runtime) StopTask(ctx context.Context, sessionID, taskID string) error {
	r.mu.Lock()
	b, p := r.books[sessionID], r.procs[sessionID]
	r.mu.Unlock()
	if b == nil {
		return core.ErrRuntimeTaskNotFound
	}
	b.mu.Lock()
	t := b.find(taskID)
	running := t != nil && t.Status == taskRunning
	b.mu.Unlock()
	switch {
	case t == nil:
		return core.ErrRuntimeTaskNotFound
	case !running || p == nil:
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, stopTaskWait)
	defer cancel()
	if _, err := p.request(ctx, map[string]any{"subtype": "stop_task", "task_id": taskID}); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	t.end(taskKilled, 0)
	return nil
}
