// Package cmdchat turns a Command Code (cmd) transcript into the chat items the
// Workbench chat view shows, and reads its live screen state and dialogs. The
// reader walks the JSONL transcript incrementally and maps the lines Command
// Code writes onto the item model of package claudechat; lines it does not know
// are skipped and counted rather than failing the read.
package cmdchat

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

const (
	maxTranscriptLine = 8 << 20 // lines larger than this are skipped
	maxInputString    = 4096    // tool input strings longer than this are cut
	maxResultBytes    = 4096    // tool result text cut
	maxResultLines    = 60      // tool result lines cut
	maxDiffLines      = 200     // diff lines cut
	maxSummaryRune    = 200     // tool summary target cut
)

// Transcript reads one Command Code transcript file incrementally. Only the
// methods are safe for concurrent use; Poll advances the read offset.
type Transcript struct {
	mu sync.Mutex

	path     string
	cwd      string
	offset   int64
	lastInfo os.FileInfo

	items       []claudechat.Item
	index       map[string]int   // item id -> position in items
	pending     map[string]int   // tool_use_id -> position of the item awaiting its result
	lineOffsets map[string]int64 // base line id -> byte offset in path (for ImageBytes)
	changed     map[int]bool     // positions changed by the current Poll
	seq         int              // fallback id counter for lines without an id

	meta        claudechat.Meta
	metaChanged bool
}

// rawLine is the part of a Command Code transcript line the reader uses. Fields
// it does not know are ignored.
type rawLine struct {
	Type          string          `json:"type"`
	ID            string          `json:"id"`
	Version       int             `json:"version"`
	Timestamp     string          `json:"timestamp"`
	Cwd           string          `json:"cwd"`
	Model         string          `json:"model"`
	Effort        string          `json:"effort"`
	Summary       string          `json:"summary"`
	Display       bool            `json:"display"`
	CustomContent json.RawMessage `json:"content"`
	Usage         *rawUsage       `json:"usage"`
	Message       *rawMessage     `json:"message"`
}

// rawUsage is the token use of one assistant message.
type rawUsage struct {
	InputTokens      int64 `json:"inputTokens"`
	OutputTokens     int64 `json:"outputTokens"`
	CacheReadTokens  int64 `json:"cacheReadTokens"`
	CacheWriteTokens int64 `json:"cacheWriteTokens"`
}

// rawMessage is the message of a "message" line.
type rawMessage struct {
	Role    string     `json:"role"`
	Content []rawBlock `json:"content"`
	Meta    *struct {
		IsMeta    bool `json:"isMeta"`
		IsSummary bool `json:"isSummary"`
	} `json:"meta"`
}

// rawBlock is one content block of a message.
type rawBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
	Source    *rawImageSource `json:"source"`
}

// rawImageSource is an Anthropic-shaped image block source in a Command Code
// transcript message.
type rawImageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

// rawToolResultBlock is one block inside a tool_result's content.
type rawToolResultBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// rawQuestionArgs is the input of Command Code's ask_user_question tool.
type rawQuestionArgs struct {
	Questions []struct {
		Question    string `json:"question"`
		Header      string `json:"header"`
		MultiSelect bool   `json:"multiSelect"`
		Options     []struct {
			Label       string `json:"label"`
			Description string `json:"description"`
		} `json:"options"`
	} `json:"questions"`
}

// Open returns a reader for the transcript at path. cwd is the conversation's
// working directory, used to relativize file paths in tool summaries.
func Open(path, cwd string) *Transcript {
	return &Transcript{
		path:        path,
		cwd:         cwd,
		index:       map[string]int{},
		pending:     map[string]int{},
		lineOffsets: map[string]int64{},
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
		lineStart := pos
		pos += int64(len(line))
		if len(line) > maxTranscriptLine {
			t.bumpUnknown()
			t.offset = pos
			continue
		}
		t.processLine(bytes.TrimRight(line, "\r\n"), lineStart)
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
	return t.meta
}

// ImageBytes returns the decoded bytes and media type of a base64 image block
// referenced by "<line id>:<block index>". It re-reads that single transcript
// line from disk so image payloads are never kept in memory.
func (t *Transcript) ImageBytes(ref string) (string, []byte, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()

	i := strings.LastIndexByte(ref, ':')
	if i < 0 {
		return "", nil, false
	}
	base := ref[:i]
	blockIdx, err := strconv.Atoi(ref[i+1:])
	if err != nil || blockIdx < 0 {
		return "", nil, false
	}
	off, ok := t.lineOffsets[base]
	if !ok {
		return "", nil, false
	}
	f, err := os.Open(t.path)
	if err != nil {
		return "", nil, false
	}
	defer func() { _ = f.Close() }()
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return "", nil, false
	}
	line, err := bufio.NewReaderSize(f, 64*1024).ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return "", nil, false
	}
	var ln rawLine
	if json.Unmarshal(bytes.TrimRight(line, "\r\n"), &ln) != nil || ln.Message == nil {
		return "", nil, false
	}
	if blockIdx >= len(ln.Message.Content) {
		return "", nil, false
	}
	blk := ln.Message.Content[blockIdx]
	if blk.Type != "image" || blk.Source == nil || blk.Source.Type != "base64" || blk.Source.MediaType == "" {
		return "", nil, false
	}
	data, err := base64.StdEncoding.DecodeString(blk.Source.Data)
	if err != nil {
		return "", nil, false
	}
	return blk.Source.MediaType, data, true
}

// resetState drops everything read so far, so a replaced or shrunken file is
// read from the start.
func (t *Transcript) resetState() {
	t.offset = 0
	t.seq = 0
	t.items = nil
	t.index = map[string]int{}
	t.pending = map[string]int{}
	t.lineOffsets = map[string]int64{}
	t.meta = claudechat.Meta{}
}

// processLine parses one complete transcript line and maps it to items.
func (t *Transcript) processLine(raw []byte, start int64) {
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
	case "session":
		// The header names the conversation and its working folder; the
		// transcript path already located it.
	case "message":
		t.processMessage(ln, start)
	case "model_change":
		if ln.Model != "" && ln.Model != t.meta.Model {
			t.meta.Model = ln.Model
			t.metaChanged = true
		}
	case "effort_change":
		if ln.Effort != "" && ln.Effort != t.meta.Effort {
			t.meta.Effort = ln.Effort
			t.metaChanged = true
		}
	case "compaction":
		base := t.baseID(ln)
		t.addItem(claudechat.Item{
			ID:   base,
			Kind: "divider",
			At:   ln.Timestamp,
			Text: "Conversation compacted",
		})
	case "custom_message":
		if ln.Display {
			if text := customMessageText(ln.CustomContent); text != "" {
				base := t.baseID(ln)
				t.addItem(claudechat.Item{ID: base, Kind: "user", At: ln.Timestamp, Text: text})
			}
		}
	case "branch_summary", "session_info", "label", "custom":
		// Known Command Code V3 metadata entries that have no chat bubble.
	default:
		t.bumpUnknown()
	}
}

// customMessageText extracts plain text from a custom_message entry's content
// (either a string or an array of text blocks).
func customMessageText(raw json.RawMessage) string {
	return toolResultText(raw)
}

// baseID returns the stable item id prefix of a message line: its own line id,
// or a sequence number when the line carries none.
func (t *Transcript) baseID(ln rawLine) string {
	if ln.ID != "" {
		return ln.ID
	}
	t.seq++
	return fmt.Sprintf("x%d", t.seq)
}

// processMessage maps one "message" line onto items. Assistant blocks become
// thinking, text, tool or question items; tool results update the item that
// asked for them.
func (t *Transcript) processMessage(ln rawLine, start int64) {
	if ln.Message == nil {
		t.bumpUnknown()
		return
	}
	base := t.baseID(ln)
	t.lineOffsets[base] = start

	if ln.Message.Role == "assistant" {
		t.applyAssistantMeta(ln)
		t.processAssistantBlocks(ln, base)
		return
	}

	hiddenUser := ln.Message.Meta != nil && (ln.Message.Meta.IsMeta || ln.Message.Meta.IsSummary)
	var (
		userTexts  []string
		userImages []claudechat.ImageRef
		firstText  = -1
	)
	for i, block := range ln.Message.Content {
		switch block.Type {
		case "tool_result":
			t.applyToolResult(block)
		case "text":
			if hiddenUser || block.Text == "" {
				continue
			}
			if firstText < 0 {
				firstText = i
			}
			userTexts = append(userTexts, block.Text)
		case "image":
			if hiddenUser {
				continue
			}
			if block.Source != nil && block.Source.Type == "base64" && block.Source.MediaType != "" {
				if firstText < 0 {
					firstText = i
				}
				userImages = append(userImages, claudechat.ImageRef{
					Ref:       fmt.Sprintf("%s:%d", base, i),
					MediaType: block.Source.MediaType,
				})
			}
		default:
			t.bumpUnknown()
		}
	}
	if len(userTexts) > 0 || len(userImages) > 0 {
		idx := firstText
		if idx < 0 {
			idx = 0
		}
		t.addItem(claudechat.Item{
			ID:     fmt.Sprintf("%s:%d", base, idx),
			Kind:   "user",
			At:     ln.Timestamp,
			Text:   strings.Join(userTexts, "\n\n"),
			Images: userImages,
		})
	}
}

// processAssistantBlocks maps the content blocks of an assistant message line.
func (t *Transcript) processAssistantBlocks(ln rawLine, base string) {
	for i, block := range ln.Message.Content {
		id := fmt.Sprintf("%s:%d", base, i)
		switch block.Type {
		case "thinking":
			if block.Thinking != "" {
				t.addItem(claudechat.Item{ID: id, Kind: "thinking", At: ln.Timestamp, Text: block.Thinking})
			}
		case "text":
			if block.Text == "" {
				continue
			}
			t.addItem(claudechat.Item{ID: id, Kind: "assistant", At: ln.Timestamp, Text: block.Text, Model: ln.Model})
		case "tool_use":
			t.addToolUse(ln, id, block)
		case "tool_result":
			t.applyToolResult(block)
		default:
			t.bumpUnknown()
		}
	}
}

// applyAssistantMeta updates the model, effort and context use of a message.
func (t *Transcript) applyAssistantMeta(ln rawLine) {
	changed := false
	if ln.Model != "" && ln.Model != t.meta.Model {
		t.meta.Model = ln.Model
		changed = true
	}
	if ln.Effort != "" && ln.Effort != t.meta.Effort {
		t.meta.Effort = ln.Effort
		changed = true
	}
	if ln.Usage != nil {
		input := ln.Usage.InputTokens - ln.Usage.CacheReadTokens
		if input < 0 {
			input = 0
		}
		ctx := claudechat.Context{
			Used:      ln.Usage.InputTokens,
			Input:     input,
			CacheRead: ln.Usage.CacheReadTokens,
			Output:    ln.Usage.OutputTokens,
		}
		if ctx != t.meta.Context {
			t.meta.Context = ctx
			changed = true
		}
	}
	if changed {
		t.metaChanged = true
	}
}

// addToolUse adds a running tool item, or a question item for
// ask_user_question, and remembers it for the tool_result that answers it.
func (t *Transcript) addToolUse(ln rawLine, id string, block rawBlock) {
	if block.Name == "ask_user_question" {
		questions := parseQuestions(block.Input)
		if len(questions) == 0 {
			t.bumpUnknown()
			return
		}
		it := claudechat.Item{
			ID:        id,
			Kind:      "question",
			At:        ln.Timestamp,
			ToolUseID: block.ID,
			Questions: questions,
		}
		t.addItem(it)
		if block.ID != "" {
			t.pending[block.ID] = t.index[it.ID]
		}
		return
	}
	it := claudechat.Item{
		ID:        id,
		Kind:      "tool",
		At:        ln.Timestamp,
		ToolUseID: block.ID,
		Name:      block.Name,
		Input:     cutInput(block.Input),
		Status:    "running",
	}
	applyToolSummary(&it, block.Name, block.Input, t.cwd)
	t.addItem(it)
	if block.ID != "" {
		t.pending[block.ID] = t.index[it.ID]
	}
}

// applyToolResult updates the tool or question item a tool_result answers.
func (t *Transcript) applyToolResult(block rawBlock) {
	if block.ToolUseID == "" {
		return
	}
	idx, ok := t.pending[block.ToolUseID]
	if !ok {
		return
	}
	it := &t.items[idx]
	text := toolResultText(block.Content)
	if it.Kind == "question" {
		it.Answered = true
		it.Answer = text
	} else {
		out, lines, truncated := cutResult(text)
		if block.IsError {
			it.Status = "error"
		} else {
			it.Status = "done"
		}
		it.Result = &claudechat.ToolResult{Text: out, Lines: lines, Truncated: truncated, IsError: block.IsError}
	}
	t.changed[idx] = true
	delete(t.pending, block.ToolUseID)
}

// toolResultText flattens a tool_result's content: a plain string or the text
// blocks of its content array.
func toolResultText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []rawToolResultBlock
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	parts := make([]string, 0, len(blocks))
	for _, b := range blocks {
		if b.Type == "text" && b.Text != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// parseQuestions reads Command Code's ask_user_question input.
func parseQuestions(input json.RawMessage) []claudechat.Question {
	var args rawQuestionArgs
	if err := json.Unmarshal(input, &args); err != nil {
		return nil
	}
	out := make([]claudechat.Question, 0, len(args.Questions))
	for _, q := range args.Questions {
		question := claudechat.Question{
			Question:    q.Question,
			Header:      q.Header,
			MultiSelect: q.MultiSelect,
		}
		for _, o := range q.Options {
			question.Options = append(question.Options, claudechat.QuestionOption{
				Label:       o.Label,
				Description: o.Description,
			})
		}
		out = append(out, question)
	}
	return out
}

// applyToolSummary fills a tool item's summary and diff from its input.
func applyToolSummary(it *claudechat.Item, name string, input json.RawMessage, cwd string) {
	var in struct {
		FilePath    string   `json:"file_path"`
		Path        string   `json:"path"`
		Paths       []string `json:"paths"`
		Command     string   `json:"command"`
		Args        []string `json:"args"`
		Description string   `json:"description"`
		Prompt      string   `json:"prompt"`
		OldString   string   `json:"old_string"`
		NewString   string   `json:"new_string"`
		Content     string   `json:"content"`
		Pattern     string   `json:"pattern"`
		Query       string   `json:"query"`
		URL         string   `json:"url"`
	}
	_ = json.Unmarshal(input, &in)

	summary := &claudechat.ToolSummary{Verb: name}
	switch name {
	case "shell_command", "run_command", "powershell":
		summary.Verb = "Exec"
		cmd := in.Command
		if len(in.Args) > 0 {
			cmd = strings.TrimSpace(cmd + " " + strings.Join(in.Args, " "))
		}
		summary.Target = firstLine(cmd, maxSummaryRune)
	case "write_file":
		summary.Verb = "Write"
		path := in.FilePath
		if path == "" {
			path = in.Path
		}
		summary.Target = relativePath(path, cwd)
		summary.Meta = fmt.Sprintf("+%d", countLines(in.Content))
		it.Diff = &claudechat.Diff{Old: "", New: cutLines(in.Content, maxDiffLines)}
	case "edit_file":
		summary.Verb = "Edit"
		path := in.FilePath
		if path == "" {
			path = in.Path
		}
		summary.Target = relativePath(path, cwd)
		summary.Meta = diffMeta(in.NewString, in.OldString)
		it.Diff = &claudechat.Diff{Old: cutLines(in.OldString, maxDiffLines), New: cutLines(in.NewString, maxDiffLines)}
	case "read_file", "read_multiple_files", "read_directory":
		summary.Verb = "Read"
		path := in.FilePath
		if path == "" {
			path = in.Path
		}
		if path == "" && len(in.Paths) > 0 {
			paths := make([]string, 0, len(in.Paths))
			for _, p := range in.Paths {
				paths = append(paths, relativePath(p, cwd))
			}
			path = strings.Join(paths, ", ")
		}
		summary.Target = firstLine(relativePath(path, cwd), maxSummaryRune)
	case "grep":
		summary.Verb = "Grep"
		summary.Target = in.Pattern
		if in.Path != "" {
			summary.Target += " in " + relativePath(in.Path, cwd)
		}
	case "glob":
		summary.Verb = "Glob"
		summary.Target = in.Pattern
	case "web_fetch":
		summary.Verb = "WebFetch"
		summary.Target = in.URL
	case "web_search":
		summary.Verb = "WebSearch"
		summary.Target = in.Query
	case "explore":
		summary.Verb = "Explore"
		target := in.Description
		if target == "" {
			target = in.Query
		}
		if target == "" {
			target = in.Prompt
		}
		summary.Target = firstLine(target, maxSummaryRune)
	case "enter_plan_mode":
		summary.Verb = "Plan"
		summary.Target = "Enter plan mode"
	case "exit_plan_mode", "plan_review":
		summary.Verb = "Plan"
		summary.Target = "Review plan"
	default:
		if in.Description != "" {
			summary.Target = firstLine(in.Description, maxSummaryRune)
		} else {
			summary.Target = name
		}
	}
	it.Summary = summary
}

// relativePath shortens an absolute path inside cwd to a relative one.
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

// firstLine returns the first line of s, cut to max runes.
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

// cutLines cuts s to at most max lines.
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

// firstLines returns the first n lines of s.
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

// countLines counts the lines of s; the empty string has none.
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

// diffMeta is the summary of an edit's size.
func diffMeta(newText, oldText string) string {
	return fmt.Sprintf("+%d −%d", countLines(newText), countLines(oldText))
}

// cutResult cuts a tool result to maxResultLines and maxResultBytes.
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

// cutInput cuts long string values of a tool input for display.
func cutInput(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return raw
	}
	b, err := json.Marshal(cutInputValue(v))
	if err != nil {
		return raw
	}
	return json.RawMessage(b)
}

// cutInputValue walks a decoded input value and cuts long strings.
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

// bumpUnknown records a transcript line or block the reader did not know.
func (t *Transcript) bumpUnknown() {
	t.meta.UnknownLines++
	t.metaChanged = true
}
