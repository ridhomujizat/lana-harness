package codexchat

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

const (
	maxTasks           = 50  // newest tasks kept
	maxTaskTitle       = 120 // task title cut
	maxCompletedTasks  = 500 // completed task ids remembered
	cellYieldPrefix    = "Script running with cell ID "
	backgroundTaskBase = "Background terminal "
)

// execCall is an exec tool call's commands and call id, remembered so an output
// chunk can name the background task it started.
type execCall struct {
	commands []string
	callID   string
}

// execChunk is one exec_command result inside an exec or wait output.
type execChunk struct {
	ChunkID   string          `json:"chunk_id"`
	SessionID json.RawMessage `json:"session_id"`
	ExitCode  *int            `json:"exit_code"`
}

// eventItem is the item of an item_completed event. Only a CommandExecution
// item carries the background shell result the reader uses.
type eventItem struct {
	Type              string                     `json:"type"`
	ProcessID         json.RawMessage            `json:"process_id"`
	Command           []string                   `json:"command"`
	Status            string                     `json:"status"`
	ExitCode          *int                       `json:"exit_code"`
	Duration          *execDuration              `json:"duration"`
	Tool              string                     `json:"tool"`
	ReceiverThreadIDs []string                   `json:"receiver_thread_ids"`
	AgentsStates      map[string]json.RawMessage `json:"agents_states"`
}

// execDuration is a CommandExecution item's elapsed time.
type execDuration struct {
	Secs  int64 `json:"secs"`
	Nanos int64 `json:"nanos"`
}

// rememberExecCall stores the commands of an exec call by its call id.
func (t *Transcript) rememberExecCall(callID string, input string) {
	if callID == "" {
		return
	}
	t.execCalls[callID] = execCall{commands: execCommands(input), callID: callID}
}

// parseWaitCell returns the cell id a wait call's arguments name.
func parseWaitCell(input string) string {
	if input == "" {
		return ""
	}
	var args struct {
		CellID json.RawMessage `json:"cell_id"`
	}
	if json.Unmarshal([]byte(input), &args) != nil {
		return ""
	}
	return parseIDValue(args.CellID)
}

// rememberWaitCall stores the cell id a wait call will read.
func (t *Transcript) rememberWaitCall(callID, input string) {
	if callID == "" {
		return
	}
	if cell := parseWaitCell(input); cell != "" {
		t.waitCells[callID] = cell
	}
}

// recordChunks remembers a cell yield and adds a running task for every chunk
// that left a process running in the background.
func (t *Transcript) recordChunks(ln rawLine, callID string, raw json.RawMessage) {
	parts := outputPartTexts(raw)
	if len(parts) == 0 {
		return
	}
	t.rememberCell(callID, strings.Join(parts, "\n"))
	// A call's output arrives once; a yielded cell keeps its commands in
	// t.cells, so the per-call entries can go after this output.
	defer delete(t.execCalls, callID)
	defer delete(t.waitCells, callID)
	chunks := scanChunks(parts)
	if len(chunks) == 0 {
		return
	}

	ec, ok := t.outputExecCall(callID)
	var commands []string
	var toolCallID string
	if ok {
		commands = ec.commands
		toolCallID = ec.callID
	}
	for i, c := range chunks {
		id := parseIDValue(c.SessionID)
		if id == "" || c.ExitCode != nil {
			continue
		}
		if t.hasTask(id) || t.completedTasks[id] {
			continue
		}
		title := backgroundTaskBase + id
		switch {
		case len(chunks) == len(commands) && i < len(commands):
			title = commands[i]
		case len(commands) == 1:
			title = commands[0]
		}
		toolUseID := ""
		if len(commands) == 1 {
			toolUseID = toolCallID
		}
		t.addTask(claudechat.Task{
			ID:        id,
			Kind:      "shell",
			ToolUseID: toolUseID,
			Title:     firstLine(title, maxTaskTitle),
			Status:    "running",
			Started:   ln.Timestamp,
		})
	}
}

// rememberCell stores the call that yielded a running cell, so a wait call's
// output can name the tasks from the cell's commands.
func (t *Transcript) rememberCell(callID, text string) {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, cellYieldPrefix) {
		return
	}
	rest := strings.TrimSpace(strings.TrimPrefix(trimmed, cellYieldPrefix))
	if i := strings.IndexAny(rest, " \t\r\n"); i >= 0 {
		rest = rest[:i]
	}
	if rest == "" {
		return
	}
	ec, ok := t.execCalls[callID]
	if !ok {
		return
	}
	t.cells[rest] = ec
}

// outputExecCall returns the exec call an output's chunks belong to: the cell a
// wait call reads, or the exec call itself.
func (t *Transcript) outputExecCall(callID string) (execCall, bool) {
	if cellID, ok := t.waitCells[callID]; ok {
		if ec, ok := t.cells[cellID]; ok {
			return ec, true
		}
	}
	ec, ok := t.execCalls[callID]
	return ec, ok
}

// outputPartTexts returns the text of each part of a tool output.
func outputPartTexts(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if s == "" {
			return nil
		}
		return []string{s}
	}
	var parts []contentPart
	if json.Unmarshal(raw, &parts) == nil {
		out := make([]string, 0, len(parts))
		for _, part := range parts {
			if part.Text != "" {
				out = append(out, part.Text)
			}
		}
		return out
	}
	return []string{string(raw)}
}

// scanChunks extracts the chunk JSON objects from output parts. A part is
// normally one chunk; a part holding several lines is scanned line by line.
func scanChunks(parts []string) []execChunk {
	var out []execChunk
	for _, part := range parts {
		if c, ok := parseChunk(part); ok {
			out = append(out, c)
			continue
		}
		for _, line := range strings.Split(part, "\n") {
			if c, ok := parseChunk(line); ok {
				out = append(out, c)
			}
		}
	}
	return out
}

func parseChunk(s string) (execChunk, bool) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "{") {
		return execChunk{}, false
	}
	var c execChunk
	if json.Unmarshal([]byte(s), &c) != nil || c.ChunkID == "" {
		return execChunk{}, false
	}
	return c, true
}

// parseIDValue reads a JSON number or string as a decimal string.
func parseIDValue(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var s string
	if json.Unmarshal(trimmed, &s) == nil {
		return strings.TrimSpace(s)
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return ""
	}
	if n, ok := v.(json.Number); ok {
		return n.String()
	}
	return ""
}

// hasTask reports whether a task with id exists.
func (t *Transcript) hasTask(id string) bool {
	for _, task := range t.meta.Tasks {
		if task.ID == id {
			return true
		}
	}
	return false
}

// applyCommandCompleted ends the task whose id a CommandExecution item names.
// An id never seen running is remembered so a later running chunk is ignored.
func (t *Transcript) applyCommandCompleted(ln rawLine, item *eventItem) {
	id := parseIDValue(item.ProcessID)
	if id == "" {
		return
	}
	idx := -1
	for i := range t.meta.Tasks {
		if t.meta.Tasks[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		t.markTaskCompleted(id)
		return
	}
	task := &t.meta.Tasks[idx]
	if task.Title == backgroundTaskBase+id && len(item.Command) > 0 {
		title := firstLine(item.Command[len(item.Command)-1], maxTaskTitle)
		if title != task.Title {
			task.Title = title
			t.metaChanged = true
		}
	}
	t.setTaskStatus(id, commandStatus(item), commandSummary(item), ln.Timestamp)
}

// commandStatus maps a CommandExecution item's result to a task status.
func commandStatus(item *eventItem) string {
	if item.Status == "failed" || (item.ExitCode != nil && *item.ExitCode != 0) {
		return "failed"
	}
	if item.Status == "completed" && (item.ExitCode == nil || *item.ExitCode == 0) {
		return "completed"
	}
	return "killed"
}

// commandSummary formats a CommandExecution item's duration and exit code.
func commandSummary(item *eventItem) string {
	var parts []string
	if item.Duration != nil {
		d := time.Duration(item.Duration.Secs)*time.Second + time.Duration(item.Duration.Nanos)*time.Nanosecond
		if d >= time.Second {
			d = d.Round(time.Second)
		} else {
			d = d.Round(time.Millisecond)
		}
		parts = append(parts, d.String())
	}
	if item.ExitCode != nil {
		parts = append(parts, fmt.Sprintf("exit code %d", *item.ExitCode))
	}
	return strings.Join(parts, " · ")
}

// markTaskCompleted remembers an id that ended before its running chunk was
// seen, keeping at most maxCompletedTasks ids.
func (t *Transcript) markTaskCompleted(id string) {
	if id == "" || t.completedTasks[id] {
		return
	}
	t.completedTasks[id] = true
	t.completedOrder = append(t.completedOrder, id)
	if len(t.completedOrder) > maxCompletedTasks {
		oldest := t.completedOrder[0]
		t.completedOrder = t.completedOrder[1:]
		delete(t.completedTasks, oldest)
	}
}

// addTask adds or replaces a task by id and trims the list to the newest
// maxTasks by start time.
func (t *Transcript) addTask(task claudechat.Task) {
	if task.ID != "" {
		for i := range t.meta.Tasks {
			if t.meta.Tasks[i].ID == task.ID {
				if t.meta.Tasks[i] == task {
					return
				}
				t.meta.Tasks[i] = task
				t.metaChanged = true
				return
			}
		}
	}
	t.meta.Tasks = append(t.meta.Tasks, task)
	t.trimTasks()
	t.metaChanged = true
}

// setTaskStatus updates a task the id names, reporting whether it was found.
// An empty summary keeps the current one.
func (t *Transcript) setTaskStatus(id, status, summary, at string) bool {
	if id == "" {
		return false
	}
	for i := range t.meta.Tasks {
		if t.meta.Tasks[i].ID != id {
			continue
		}
		task := &t.meta.Tasks[i]
		if summary != "" && task.Summary != summary {
			task.Summary = summary
			t.metaChanged = true
		}
		if task.Status != status {
			task.Status = status
			t.metaChanged = true
		}
		if task.Ended != at {
			task.Ended = at
			t.metaChanged = true
		}
		return true
	}
	return false
}

// trimTasks drops the oldest tasks (by start time) until at most maxTasks
// remain.
func (t *Transcript) trimTasks() {
	for len(t.meta.Tasks) > maxTasks {
		oldest := 0
		oldestAt := parseTime(t.meta.Tasks[0].Started)
		for i := 1; i < len(t.meta.Tasks); i++ {
			if at := parseTime(t.meta.Tasks[i].Started); at.Before(oldestAt) {
				oldest, oldestAt = i, at
			}
		}
		t.meta.Tasks = append(t.meta.Tasks[:oldest], t.meta.Tasks[oldest+1:]...)
	}
}

// parseTime parses an RFC3339 timestamp, returning the zero time on error.
func parseTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	ts, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return ts
}
