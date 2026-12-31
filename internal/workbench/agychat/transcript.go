// Package agychat turns an Antigravity CLI (agy) transcript into the chat items
// the Workbench chat view shows (spec 71). The reader walks the JSONL transcript
// incrementally and maps the lines agy writes onto the item model of package
// claudechat; lines it does not know are skipped and counted rather than failing
// the read, because the transcript format is not a public API.
//
// The parser of the agy TUI screen lives in screen.go and reuses the same item
// model, so the two halves of the chat view agree on what a transcript and a
// live pane mean.
package agychat

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

const (
	maxTranscriptLine = 8 << 20 // lines larger than this are skipped
	maxInputString    = 4096    // tool input strings longer than this are cut
	maxResultBytes    = 4096    // tool result text cut
	maxResultLines    = 60      // tool result lines cut
	maxDiffLines      = 200     // diff lines cut
	maxImageBytes     = 20 << 20

	maxTasks       = 50  // newest tasks kept
	maxTaskTitle   = 120 // task title cut
	maxTaskSummary = 200 // task summary cut

	backgroundTaskPrefix = "Tool is running as a background task with task id: "
)

// Transcript reads one agy transcript file incrementally. Only the methods are
// safe for concurrent use; Poll advances the read offset.
type Transcript struct {
	mu sync.Mutex

	path           string
	cwd            string
	offset         int64
	lastInfo       os.FileInfo
	fullTranscript bool

	items   []claudechat.Item
	index   map[string]int // item id -> position in items
	pending []string       // tool item ids waiting for a GENERIC result, oldest first
	changed map[int]bool   // positions changed by the current Poll

	// media holds an item's media entries by item id, so ImageBytes can find a
	// ref without re-reading the transcript line.
	media map[string][]mediaRef

	meta        claudechat.Meta
	metaChanged bool
}

// mediaRef is one media entry of a transcript line.
type mediaRef struct {
	mime string
	uri  string
}

// rawLine is the part of an agy transcript line the reader uses. Fields it does
// not know are ignored.
type rawLine struct {
	StepIndex       int           `json:"step_index"`
	Source          string        `json:"source"`
	Type            string        `json:"type"`
	Status          string        `json:"status"`
	CreatedAt       string        `json:"created_at"`
	Content         string        `json:"content"`
	Thinking        string        `json:"thinking"`
	Model           string        `json:"model"`
	InputTokens     int64         `json:"input_tokens"`
	CacheReadTokens int64         `json:"cache_read_tokens"`
	OutputTokens    int64         `json:"output_tokens"`
	ToolCalls       []rawToolCall `json:"tool_calls"`
	Error           string        `json:"error"`
	Media           []rawMedia    `json:"media"`
	TruncatedFields []string      `json:"truncated_fields"`
}

// rawToolCall is one tool call of a PLANNER_RESPONSE. In transcript.jsonl Args
// maps each tool argument name to JSON text held in a string, which
// decodeToolArgs unwraps. In transcript_full.jsonl Args holds native JSON
// values, so a JSON string there is the literal value.
type rawToolCall struct {
	Name string                     `json:"name"`
	Args map[string]json.RawMessage `json:"args"`
}

// rawMedia is one media entry of a USER_INPUT line.
type rawMedia struct {
	MimeType string `json:"mime_type"`
	URI      string `json:"uri"`
}

// Open returns a reader for the transcript at path. cwd is the conversation's
// working directory, used to relativize file paths in tool summaries.
func Open(path, cwd string) *Transcript {
	return &Transcript{
		path:           path,
		cwd:            cwd,
		fullTranscript: filepath.Base(path) == fullTranscriptFile,
		index:          map[string]int{},
		media:          map[string][]mediaRef{},
	}
}

// Poll reads everything appended since the last call and returns the items that
// are new or changed, in transcript order. A partial last line (no trailing
// newline) is left for the next call. A missing file is not an error: Poll
// returns no changes and a nil error. A file that shrank or was replaced is read
// from the start again and every item is returned.
func (t *Transcript) Poll() ([]claudechat.Item, bool, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if claudechat.AtTranscriptEnd(t.path, t.offset, t.lastInfo) {
		return nil, false, nil
	}

	f, err := os.Open(t.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return nil, false, err
	}

	t.metaChanged = false
	t.changed = map[int]bool{}
	if t.lastInfo != nil && (!os.SameFile(t.lastInfo, info) || info.Size() < t.offset) {
		t.resetState()
		t.metaChanged = true
	}
	t.lastInfo = info

	if _, err := f.Seek(t.offset, io.SeekStart); err != nil {
		return nil, false, err
	}

	r := bufio.NewReaderSize(f, 64*1024)
	pos := t.offset
	for {
		line, err := r.ReadBytes('\n')
		if len(line) == 0 {
			if err == nil || err == io.EOF {
				break
			}
			return nil, false, err
		}
		if err != nil && err != io.EOF {
			return nil, false, err
		}
		if line[len(line)-1] != '\n' {
			break // partial last line, leave it for the next call
		}
		pos += int64(len(line))
		if len(line) > maxTranscriptLine {
			t.bumpUnknown()
			t.offset = pos
			continue
		}
		t.processLine(bytes.TrimRight(line, "\r\n"))
		t.offset = pos
	}

	if len(t.changed) == 0 {
		return nil, t.metaChanged, nil
	}
	idxs := make([]int, 0, len(t.changed))
	for i := range t.changed {
		idxs = append(idxs, i)
	}
	sort.Ints(idxs)
	out := make([]claudechat.Item, len(idxs))
	for k, i := range idxs {
		out[k] = t.items[i]
	}
	return out, t.metaChanged, nil
}

// Snapshot returns the last max items. truncatedBefore reports that older items
// exist before the returned window.
func (t *Transcript) Snapshot(max int) ([]claudechat.Item, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if max <= 0 || max >= len(t.items) {
		return append([]claudechat.Item(nil), t.items...), false
	}
	return append([]claudechat.Item(nil), t.items[len(t.items)-max:]...), true
}

// Before returns the n items before the item with id. more reports that older
// items exist before those returned.
func (t *Transcript) Before(id string, n int) ([]claudechat.Item, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	idx, ok := t.index[id]
	if !ok {
		return nil, false
	}
	if n <= 0 {
		return nil, idx > 0
	}
	start := idx - n
	if start < 0 {
		start = 0
	}
	return append([]claudechat.Item(nil), t.items[start:idx]...), start > 0
}

// Meta returns the transcript's current meta state.
func (t *Transcript) Meta() claudechat.Meta {
	t.mu.Lock()
	defer t.mu.Unlock()
	m := t.meta
	if len(t.meta.Tasks) > 0 {
		m.Tasks = append([]claudechat.Task(nil), t.meta.Tasks...)
	}
	return m
}

// ImageBytes returns the bytes and media type of the media entry a ref points
// at ("<item id>:<index>"). Only a file inside the conversation folder is served,
// and only up to maxImageBytes.
func (t *Transcript) ImageBytes(ref string) (string, []byte, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()

	i := strings.LastIndexByte(ref, ':')
	if i < 0 {
		return "", nil, false
	}
	block, err := strconv.Atoi(ref[i+1:])
	if err != nil || block < 0 {
		return "", nil, false
	}
	media := t.media[ref[:i]]
	if block >= len(media) {
		return "", nil, false
	}
	m := media[block]
	p := strings.TrimPrefix(m.uri, "file://")
	if p == "" {
		return "", nil, false
	}
	dir := conversationDir(t.path)
	if dir == "" {
		return "", nil, false
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(dir, p)
	}
	if !withinDir(dir, p) {
		return "", nil, false
	}
	st, err := os.Stat(p)
	if err != nil || st.IsDir() || st.Size() > maxImageBytes {
		return "", nil, false
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return "", nil, false
	}
	return m.mime, data, true
}

// conversationDir is the brain/<conversation id> folder three directories above
// the transcript file (transcript.jsonl or transcript_full.jsonl).
func conversationDir(transcriptPath string) string {
	if transcriptPath == "" {
		return ""
	}
	return filepath.Dir(filepath.Dir(filepath.Dir(transcriptPath)))
}

// withinDir reports whether p resolves inside dir, following symlinks where
// they exist.
func withinDir(dir, p string) bool {
	dir = resolvePath(dir)
	p = resolvePath(p)
	rel, err := filepath.Rel(dir, p)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// resolvePath cleans p and resolves its symlinks when that is possible.
func resolvePath(p string) string {
	clean := filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return resolved
	}
	return clean
}

// resetState drops everything read so far, so a replaced or shrunken file is
// read from the start.
func (t *Transcript) resetState() {
	t.offset = 0
	t.items = nil
	t.index = map[string]int{}
	t.pending = nil
	t.media = map[string][]mediaRef{}
	t.meta = claudechat.Meta{}
}

// processLine parses one complete transcript line and maps it to items.
func (t *Transcript) processLine(raw []byte) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return
	}
	var ln rawLine
	if err := json.Unmarshal(trimmed, &ln); err != nil {
		t.bumpUnknown()
		return
	}
	switch ln.Type {
	case "USER_INPUT":
		t.processUser(ln)
	case "PLANNER_RESPONSE":
		t.processPlanner(ln)
	case "GENERIC":
		t.processResult(ln)
	case "SYSTEM_MESSAGE":
		t.processSystemMessage(ln)
	default:
		t.bumpUnknown()
	}
}

// processUser maps a USER_INPUT line to a user item.
func (t *Transcript) processUser(ln rawLine) {
	id := fmt.Sprintf("s%d", ln.StepIndex)
	text := userText(ln.Content)
	var images []claudechat.ImageRef
	media := make([]mediaRef, 0, len(ln.Media))
	for i, m := range ln.Media {
		media = append(media, mediaRef{mime: m.MimeType, uri: m.URI})
		if strings.HasPrefix(m.MimeType, "image/") {
			images = append(images, claudechat.ImageRef{Ref: fmt.Sprintf("%s:%d", id, i), MediaType: m.MimeType})
		}
	}
	if text == "" && len(images) == 0 {
		return
	}
	if len(media) > 0 {
		t.media[id] = media
	}
	t.addItem(claudechat.Item{ID: id, Kind: "user", At: ln.CreatedAt, Text: text, Images: images})
}

// userText returns the prompt text of a USER_INPUT content: the text inside
// <USER_REQUEST>, or the content without its metadata blocks.
func userText(content string) string {
	if v, ok := extractTag(content, "USER_REQUEST"); ok {
		return strings.TrimSpace(v)
	}
	return strings.TrimSpace(metadataBlockRE.ReplaceAllString(content, ""))
}

// metadataBlockRE matches an <UPPER_SNAKE>…</UPPER_SNAKE> block.
var metadataBlockRE = regexp.MustCompile(`<[A-Z][A-Z0-9_]*>(?s:.*?)</[A-Z][A-Z0-9_]*>`)

// processPlanner maps a PLANNER_RESPONSE line to a thinking item, an assistant
// item and one running tool item per tool call, in that order.
func (t *Transcript) processPlanner(ln rawLine) {
	if ln.Model != "" && ln.Model != t.meta.Model {
		t.meta.Model = ln.Model
		t.metaChanged = true
	}
	if ln.InputTokens != 0 || ln.CacheReadTokens != 0 || ln.OutputTokens != 0 {
		ctx := claudechat.Context{
			Used:      ln.InputTokens + ln.CacheReadTokens,
			Input:     ln.InputTokens,
			CacheRead: ln.CacheReadTokens,
			Output:    ln.OutputTokens,
		}
		if ctx != t.meta.Context {
			t.meta.Context = ctx
			t.metaChanged = true
		}
	}

	base := fmt.Sprintf("s%d", ln.StepIndex)
	if ln.Thinking != "" {
		t.addItem(claudechat.Item{ID: base + "-think", Kind: "thinking", At: ln.CreatedAt, Text: ln.Thinking})
	}
	if ln.Content != "" {
		t.addItem(claudechat.Item{ID: base, Kind: "assistant", At: ln.CreatedAt, Text: ln.Content, Model: ln.Model})
	}
	for i, call := range ln.ToolCalls {
		t.addToolCall(base, i, ln.CreatedAt, call)
	}
}

// addToolCall adds a running tool item for tool_calls[i] and queues it for its
// GENERIC result.
func (t *Transcript) addToolCall(base string, i int, at string, call rawToolCall) {
	id := fmt.Sprintf("%s-t%d", base, i)
	decoded, args := decodeToolArgs(call.Args, t.fullTranscript)
	if isFileTool(call.Name) {
		if abs := absolutePath(args.Path, t.cwd); abs != "" {
			decoded["file_path"] = abs
		}
	}
	var input json.RawMessage
	if len(decoded) > 0 {
		if b, err := marshalJSON(decoded); err == nil {
			input = cutInput(b)
		}
	}

	it := claudechat.Item{
		ID:        id,
		Kind:      "tool",
		At:        at,
		Name:      call.Name,
		ToolUseID: id,
		Status:    "running",
		Input:     input,
	}
	applyToolSummary(&it, call.Name, args, t.cwd)
	t.addItem(it)
	t.pending = append(t.pending, id)
}

// isFileTool reports whether name takes a Path arg that is useful as an absolute
// file_path in the item input.
func isFileTool(name string) bool {
	switch name {
	case "read_file", "write_file", "edit_file":
		return true
	}
	return false
}

// processResult applies a GENERIC line to the oldest tool item waiting for a
// result.
func (t *Transcript) processResult(ln rawLine) {
	if len(t.pending) == 0 {
		t.bumpUnknown()
		return
	}
	id := t.pending[0]
	t.pending = t.pending[1:]
	idx, ok := t.index[id]
	if !ok {
		t.bumpUnknown()
		return
	}
	it := &t.items[idx]

	isError := ln.Status == "ERROR" || ln.Error != ""
	text, exitCode, hasExit := cleanResult(ln.Content, it.Name)
	if it.Name == "Bash" && hasExit && exitCode != 0 {
		isError = true
	}
	if isError && text == "" {
		text = ln.Error
	}
	out, lines, truncated := cutResult(text)
	if containsString(ln.TruncatedFields, "content") {
		truncated = true
	}

	if isError {
		it.Status = "error"
		it.Result = &claudechat.ToolResult{Text: out, Lines: lines, Truncated: truncated, IsError: true}
	} else {
		it.Status = "done"
		it.Result = &claudechat.ToolResult{Text: out, Lines: lines, Truncated: truncated}
		if ln.Status == "RUNNING" && it.Summary != nil {
			it.Summary.Meta = "background"
		}
	}
	t.changed[idx] = true
	t.recordTaskFromResult(ln, id, it, isError)
}

// recordTaskFromResult adds a background task when a tool result announces a
// running background command, timer or subagent.
func (t *Transcript) recordTaskFromResult(ln rawLine, toolItemID string, it *claudechat.Item, isError bool) {
	started := ln.CreatedAt
	if started == "" {
		started = it.At
	}

	if ln.Status == "RUNNING" {
		if taskID, ok := lineWithPrefix(ln.Content, backgroundTaskPrefix); ok && taskID != "" {
			var args toolArgs
			_ = json.Unmarshal(it.Input, &args)
			kind := "other"
			var title string
			if it.Name == "Bash" {
				kind = "shell"
				title = args.ToolSummary
			}
			if title == "" {
				title, _ = lineWithPrefix(ln.Content, "Task Description: ")
			}
			if title == "" && kind == "shell" && it.Summary != nil {
				title = it.Summary.Target
			}
			t.addTask(claudechat.Task{
				ID:        taskID,
				Kind:      kind,
				ToolUseID: toolItemID,
				Title:     firstLine(title, maxTaskTitle),
				Status:    "running",
				Started:   started,
			})
		}
	}

	if it.Name == "invoke_subagent" && !isError {
		if conversationID, ok := subagentConversationID(ln.Content); ok {
			var args toolArgs
			_ = json.Unmarshal(it.Input, &args)
			title := args.Role
			if title == "" {
				title = args.TypeName
			}
			if title == "" {
				title = "Subagent"
			}
			// The row shows the subagent's task status and expands into its
			// own transcript, like Claude Code's Agent row.
			it.Agent = &claudechat.AgentRef{
				AgentID:    conversationID,
				AgentType:  args.TypeName,
				Background: true,
			}
			if idx, ok := t.index[it.ID]; ok {
				t.changed[idx] = true
			}
			t.addTask(claudechat.Task{
				ID:        conversationID,
				Kind:      "agent",
				ToolUseID: toolItemID,
				Title:     firstLine(title, maxTaskTitle),
				AgentType: args.TypeName,
				Status:    "running",
				Started:   started,
			})
		}
	}

	if isError {
		return
	}
	var args toolArgs
	_ = json.Unmarshal(it.Input, &args)
	switch it.Name {
	case "manage_subagents":
		t.applyManageSubagents(args, ln.CreatedAt)
	case "send_message":
		t.reviveAgentTask(args.Recipient)
	}
}

// lineWithPrefix returns the trimmed rest of the first content line that starts
// with prefix.
func lineWithPrefix(content, prefix string) (string, bool) {
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(trimmed, prefix)), true
		}
	}
	return "", false
}

// subagentConversationID reads the conversationId of the JSON object that
// follows the "Created the following subagent:" marker.
func subagentConversationID(content string) (string, bool) {
	const marker = "Created the following subagent:"
	i := strings.Index(content, marker)
	if i < 0 {
		return "", false
	}
	var sub struct {
		ConversationID string `json:"conversationId"`
	}
	dec := json.NewDecoder(strings.NewReader(content[i+len(marker):]))
	if err := dec.Decode(&sub); err != nil || sub.ConversationID == "" {
		return "", false
	}
	return sub.ConversationID, true
}

// processSystemMessage applies a SYSTEM_MESSAGE line that carries a [Message]
// header: a background task or subagent notification, or a server notice. Lines
// without a [Message] header are bookkeeping and are ignored.
func (t *Transcript) processSystemMessage(ln rawLine) {
	i := strings.Index(ln.Content, "[Message] ")
	if i < 0 {
		return
	}
	s := ln.Content[i+len("[Message] "):]
	ts, s, ok := cutField(s, "timestamp=")
	if !ok {
		return
	}
	sender, s, ok := cutField(s, "sender=")
	if !ok {
		return
	}
	if _, s, ok = cutField(s, "priority="); !ok {
		return
	}
	content, ok := strings.CutPrefix(s, "content=")
	if !ok {
		return
	}
	if j := strings.Index(content, "</SYSTEM_MESSAGE>"); j >= 0 {
		content = content[:j]
	}
	ended := ts
	if ended == "" {
		ended = ln.CreatedAt
	}
	t.applySystemMessage(sender, content, ended)
}

// cutField reads a "key=value" field from s and returns its value and the rest
// of s after the following whitespace.
func cutField(s, key string) (value, rest string, ok bool) {
	if !strings.HasPrefix(s, key) {
		return "", s, false
	}
	s = s[len(key):]
	j := strings.IndexAny(s, " \t\r\n")
	if j < 0 {
		return "", s, false
	}
	return s[:j], strings.TrimLeft(s[j:], " \t"), true
}

func (t *Transcript) applySystemMessage(sender, content, ended string) {
	if id, rest, ok := taskIDAndRest(content); ok {
		switch {
		case strings.HasPrefix(rest, "Background command is still running after"):
			return
		case strings.HasPrefix(rest, "finished with result:"):
			status := "completed"
			var parts []string
			for _, line := range strings.Split(content, "\n") {
				trimmed := strings.TrimSpace(line)
				if trimmed == "Command output:" {
					break // the header ends here; output lines never set the status
				}
				if v, ok := strings.CutPrefix(trimmed, "Duration:"); ok {
					if v = strings.TrimSpace(v); v != "" {
						parts = append(parts, v)
					}
					continue
				}
				if code, ok := parseExitCode(trimmed); ok {
					if code != 0 {
						status = "failed"
					}
					parts = append(parts, fmt.Sprintf("exit code %d", code))
				}
			}
			t.setTaskStatus(id, status, strings.Join(parts, " · "), ended)
			return
		case strings.HasPrefix(rest, "finished with error:"):
			summary := firstNonEmptyLine(strings.TrimPrefix(rest, "finished with error:"), maxTaskSummary)
			t.setTaskStatus(id, "failed", summary, ended)
			return
		case strings.HasPrefix(rest, "was canceled"), strings.HasPrefix(rest, "was cancelled"):
			t.setTaskStatus(id, "killed", "canceled", ended)
			return
		default:
			t.setTaskStatus(id, "failed", firstLine(rest, maxTaskSummary), ended)
			return
		}
	}
	if strings.Contains(content, "Background command is still running after") {
		return
	}
	if sender == "system" && strings.Contains(content, "background tasks have been stopped") {
		const summary = "stopped by server restart"
		var ids []string
		for _, task := range t.meta.Tasks {
			if task.Status == "running" {
				ids = append(ids, task.ID)
			}
		}
		for _, id := range ids {
			t.setTaskStatus(id, "killed", summary, ended)
		}
		return
	}
	for _, task := range t.meta.Tasks {
		if task.ID == sender && task.Status == "running" {
			t.setTaskStatus(sender, "completed", firstNonEmptyLine(content, maxTaskSummary), ended)
			return
		}
	}
}

// taskIDAndRest finds `Task id "<id>" <rest>` in content.
func taskIDAndRest(content string) (string, string, bool) {
	// Only a content that starts with the marker is a task notice; a subagent
	// report that quotes one is not.
	const prefix = `Task id "`
	rest, ok := strings.CutPrefix(strings.TrimSpace(content), prefix)
	if !ok {
		return "", "", false
	}
	q := strings.IndexByte(rest, '"')
	if q < 0 {
		return "", "", false
	}
	id := rest[:q]
	rest = rest[q+1:]
	if !strings.HasPrefix(rest, " ") {
		return id, "", false
	}
	return id, strings.TrimPrefix(rest, " "), true
}

// firstNonEmptyLine returns the first non-empty line of s, cut to max runes.
func firstNonEmptyLine(s string, max int) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		return firstLine(line, max)
	}
	return ""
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

// applyManageSubagents kills the subagents a manage_subagents result names.
func (t *Transcript) applyManageSubagents(args toolArgs, at string) {
	switch {
	case strings.EqualFold(args.Action, "kill"):
		for _, id := range args.ConversationIds {
			t.setTaskStatus(id, "killed", "killed", at)
		}
	case strings.EqualFold(args.Action, "kill_all"):
		var ids []string
		for _, task := range t.meta.Tasks {
			if task.Kind == "agent" && task.Status == "running" {
				ids = append(ids, task.ID)
			}
		}
		for _, id := range ids {
			t.setTaskStatus(id, "killed", "killed", at)
		}
	}
}

// reviveAgentTask marks a finished agent task running again after its parent
// sends it a message.
func (t *Transcript) reviveAgentTask(id string) {
	if id == "" {
		return
	}
	for i := range t.meta.Tasks {
		task := &t.meta.Tasks[i]
		if task.ID != id {
			continue
		}
		if task.Kind != "agent" || (task.Status != "completed" && task.Status != "failed") {
			return
		}
		task.Status = "running"
		task.Ended = ""
		task.Summary = ""
		t.metaChanged = true
		return
	}
}

// trimTasks drops the oldest finished tasks (by start time) until at most
// maxTasks remain, dropping running tasks only when all of them are running.
func (t *Transcript) trimTasks() {
	for len(t.meta.Tasks) > maxTasks {
		drop := -1
		var dropAt time.Time
		for i, task := range t.meta.Tasks {
			if task.Status == "running" {
				continue
			}
			at := parseTime(task.Started)
			if drop < 0 || at.Before(dropAt) {
				drop, dropAt = i, at
			}
		}
		if drop < 0 {
			drop = 0
			dropAt = parseTime(t.meta.Tasks[0].Started)
			for i := 1; i < len(t.meta.Tasks); i++ {
				if at := parseTime(t.meta.Tasks[i].Started); at.Before(dropAt) {
					drop, dropAt = i, at
				}
			}
		}
		t.meta.Tasks = append(t.meta.Tasks[:drop], t.meta.Tasks[drop+1:]...)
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

// cleanResult removes the header agy puts in front of a tool result and keeps
// the body that follows it: the leading "Created At:"/"Completed At:" pair, then
// for Bash a command's exit line, its blank line and its "Command output:"
// marker, or for Read one "Showing lines X-Y of Z" line. Only the header is
// stripped, so a body line that looks like one is kept. The header's exit code
// is reported so a failed command can be marked an error.
func cleanResult(content, tool string) (string, int, bool) {
	if content == "" {
		return "", 0, false
	}
	lines := strings.Split(content, "\n")
	i := 0
	for i < len(lines) {
		trimmed := strings.TrimSpace(lines[i])
		if strings.HasPrefix(trimmed, "Created At:") || strings.HasPrefix(trimmed, "Completed At:") {
			i++
			continue
		}
		break
	}

	exitCode, hasExit := 0, false
	switch tool {
	case "Bash":
		if i < len(lines) {
			if code, ok := parseExitCode(strings.TrimSpace(lines[i])); ok {
				exitCode, hasExit = code, true
				i++
				if i < len(lines) && strings.TrimSpace(lines[i]) == "" {
					i++
				}
				if i < len(lines) && strings.TrimSpace(lines[i]) == "Command output:" {
					i++
				}
			}
		}
	case "Read":
		if i < len(lines) && isShowingLines(strings.TrimSpace(lines[i])) {
			i++
		}
	}

	out := make([]string, 0, len(lines)-i)
	for _, line := range lines[i:] {
		out = append(out, strings.TrimRight(line, " \t\r"))
	}
	return strings.TrimSpace(strings.Join(out, "\n")), exitCode, hasExit
}

// parseExitCode reads a "Command exited with code N." header line.
func parseExitCode(line string) (int, bool) {
	const prefix = "Command exited with code "
	if !strings.HasPrefix(line, prefix) {
		return 0, false
	}
	rest := strings.TrimSpace(strings.TrimPrefix(line, prefix))
	rest = strings.TrimSpace(strings.TrimSuffix(rest, "."))
	code, err := strconv.Atoi(rest)
	if err != nil {
		return 0, false
	}
	return code, true
}

// isShowingLines reports whether a line is a read_file header's "Showing lines
// X-Y of Z".
func isShowingLines(line string) bool {
	return strings.HasPrefix(line, "Showing lines ") && strings.Contains(line, " of ")
}

// cutResult cuts result text to maxResultBytes / maxResultLines and reports the
// full line count and whether the text was cut.
func cutResult(text string) (string, int, bool) {
	lines := countLines(text)
	out := text
	truncated := false
	if countLines(out) > maxResultLines {
		out = firstLines(out, maxResultLines)
		truncated = true
	}
	if len(out) > maxResultBytes {
		out = cutBytes(out, maxResultBytes)
		truncated = true
	}
	return out, lines, truncated
}

// addItem stores a new item or replaces an item with the same id in place, and
// records the position as changed.
func (t *Transcript) addItem(it claudechat.Item) {
	if idx, ok := t.index[it.ID]; ok {
		t.items[idx] = it
		t.changed[idx] = true
		return
	}
	t.changed[len(t.items)] = true
	t.index[it.ID] = len(t.items)
	t.items = append(t.items, it)
}

func (t *Transcript) bumpUnknown() {
	t.meta.UnknownLines++
	t.metaChanged = true
}

// decodeToolArgs decodes a tool call's args. In transcript.jsonl every string
// value holds JSON text, which is decoded when it parses and kept as the raw
// string when it does not; a non-string value is kept as it is. In
// transcript_full.jsonl the values are native JSON, so every value is kept as
// it is and a string value stays a literal string.
func decodeToolArgs(rawArgs map[string]json.RawMessage, fullTranscript bool) (map[string]any, toolArgs) {
	decoded := make(map[string]any, len(rawArgs))
	for key, raw := range rawArgs {
		if fullTranscript {
			var v any
			if json.Unmarshal(raw, &v) == nil {
				decoded[key] = v
			} else {
				decoded[key] = string(raw)
			}
			continue
		}
		var s string
		if json.Unmarshal(raw, &s) == nil {
			var v any
			if json.Unmarshal([]byte(s), &v) == nil {
				decoded[key] = v
			} else {
				decoded[key] = s
			}
			continue
		}
		var v any
		if json.Unmarshal(raw, &v) == nil {
			decoded[key] = v
		} else {
			decoded[key] = string(raw)
		}
	}
	var args toolArgs
	if len(decoded) > 0 {
		if b, err := marshalJSON(decoded); err == nil {
			_ = json.Unmarshal(b, &args)
		}
	}
	return decoded, args
}

// toolArgs is the decoded form of the tool arguments the item summary reads.
type toolArgs struct {
	CommandLine     string    `json:"CommandLine"`
	ToolSummary     string    `json:"toolSummary"`
	Path            string    `json:"Path"`
	StartLine       int       `json:"StartLine"`
	EndLine         int       `json:"EndLine"`
	Content         string    `json:"Content"`
	Target          string    `json:"Target"`
	Replacement     string    `json:"Replacement"`
	Edits           []argEdit `json:"Edits"`
	Role            string    `json:"Role"`
	TypeName        string    `json:"TypeName"`
	Action          string    `json:"Action"`
	ConversationIds []string  `json:"ConversationIds"`
	Recipient       string    `json:"Recipient"`
}

type argEdit struct {
	Target      string `json:"Target"`
	Replacement string `json:"Replacement"`
}

// applyToolSummary fills a tool item's name, summary and diff from its args.
func applyToolSummary(it *claudechat.Item, name string, args toolArgs, cwd string) {
	summary := &claudechat.ToolSummary{}
	switch {
	case name == "run_command":
		it.Name = "Bash"
		summary.Verb = "Bash"
		if args.CommandLine != "" {
			summary.Target = firstLine(args.CommandLine, 200)
		} else {
			summary.Target = args.ToolSummary
		}
	case name == "read_file":
		it.Name = "Read"
		summary.Verb = "Read"
		summary.Target = relativePath(args.Path, cwd)
		if args.StartLine > 0 && args.EndLine > 0 {
			summary.Meta = fmt.Sprintf("lines %d–%d", args.StartLine, args.EndLine)
		}
	case name == "write_file":
		it.Name = "Write"
		summary.Verb = "Write"
		summary.Target = relativePath(args.Path, cwd)
		summary.Meta = fmt.Sprintf("+%d", countLines(args.Content))
		it.Diff = &claudechat.Diff{Old: "", New: cutLines(args.Content, maxDiffLines)}
	case name == "edit_file":
		it.Name = "Edit"
		summary.Verb = "Edit"
		summary.Target = relativePath(args.Path, cwd)
		oldText, newText := args.Target, args.Replacement
		if len(args.Edits) > 0 {
			olds := make([]string, 0, len(args.Edits))
			news := make([]string, 0, len(args.Edits))
			for _, e := range args.Edits {
				olds = append(olds, e.Target)
				news = append(news, e.Replacement)
			}
			oldText = strings.Join(olds, "\n…\n")
			newText = strings.Join(news, "\n…\n")
		}
		summary.Meta = diffMeta(newText, oldText)
		it.Diff = &claudechat.Diff{Old: cutLines(oldText, maxDiffLines), New: cutLines(newText, maxDiffLines)}
	case name == "invoke_subagent":
		it.Name = "invoke_subagent"
		summary.Verb = "Subagent"
		if args.Role != "" {
			summary.Target = args.Role
		} else {
			summary.Target = args.TypeName
		}
	case strings.HasPrefix(name, "mcp_"):
		summary.Verb = "MCP"
		summary.Target = strings.TrimPrefix(name, "mcp_")
	default:
		summary.Verb = name
		summary.Target = args.ToolSummary
	}
	it.Summary = summary
}

// absolutePath returns p as an absolute path, resolving it against cwd when it
// is relative.
func absolutePath(p, cwd string) string {
	if p == "" {
		return ""
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	if cwd == "" {
		return p
	}
	return filepath.Join(cwd, p)
}

// relativePath returns p relative to cwd when p is an absolute path inside cwd,
// else p unchanged.
func relativePath(p, cwd string) string {
	if p == "" || cwd == "" || !filepath.IsAbs(p) {
		return p
	}
	rel, err := filepath.Rel(cwd, p)
	if err != nil || strings.HasPrefix(rel, "..") {
		return p
	}
	return rel
}

// cutInput cuts every string value in a tool input over maxInputString bytes.
func cutInput(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return raw
	}
	b, err := marshalJSON(cutInputValue(v))
	if err != nil {
		return raw
	}
	return json.RawMessage(b)
}

func cutInputValue(v any) any {
	switch x := v.(type) {
	case string:
		if len(x) > maxInputString {
			return cutBytes(x, maxInputString) + "…"
		}
		return x
	case []any:
		for i := range x {
			x[i] = cutInputValue(x[i])
		}
		return x
	case map[string]any:
		for k := range x {
			x[k] = cutInputValue(x[k])
		}
		return x
	default:
		return v
	}
}

func marshalJSON(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}

func firstLine(s string, max int) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if max > 0 {
		if r := []rune(s); len(r) > max {
			s = string(r[:max])
		}
	}
	return s
}

func cutLines(s string, max int) string {
	if max <= 0 {
		return s
	}
	parts := strings.Split(s, "\n")
	if len(parts) <= max {
		return s
	}
	return strings.Join(parts[:max], "\n")
}

func firstLines(s string, n int) string {
	if n <= 0 {
		return ""
	}
	parts := strings.Split(s, "\n")
	if len(parts) <= n {
		return s
	}
	return strings.Join(parts[:n], "\n")
}

func countLines(s string) int {
	if s == "" {
		return 0
	}
	return strings.Count(s, "\n") + 1
}

// cutBytes cuts s to at most max bytes without splitting a rune.
func cutBytes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	b := s[:max]
	for len(b) > 0 && !utf8.ValidString(b) {
		b = b[:len(b)-1]
	}
	return b
}

func diffMeta(newText, oldText string) string {
	return fmt.Sprintf("+%d −%d", countLines(newText), countLines(oldText))
}

// extractTag returns the text between <tag> and </tag>.
func extractTag(s, tag string) (string, bool) {
	open := "<" + tag + ">"
	closeTag := "</" + tag + ">"
	start := strings.Index(s, open)
	if start < 0 {
		return "", false
	}
	start += len(open)
	end := strings.Index(s[start:], closeTag)
	if end < 0 {
		return "", false
	}
	return s[start : start+end], true
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
