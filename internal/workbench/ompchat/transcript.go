package ompchat

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

const (
	maxTranscriptLine = 8 << 20 // lines larger than this are skipped
	maxResultBytes    = 4096    // tool result text cut
	maxResultLines    = 60      // tool result lines cut
	maxSummaryRune    = 200     // tool summary target cut
)

// SessionMeta is the conversation identity and settings the session file
// records. The header names the session, its folder and timestamp; model_change
// and thinking_level_change name the model, effort and CLI version.
type SessionMeta struct {
	ID      string `json:"id"`
	CWD     string `json:"cwd"`
	Model   string `json:"model"`
	Version string `json:"version"`
}

// Transcript reads one OMP session JSONL file incrementally. Only the methods
// are safe for concurrent use; Poll advances the read offset.
type Transcript struct {
	mu sync.Mutex

	path     string
	cwd      string
	offset   int64
	lastInfo os.FileInfo
	seq      int

	items   []claudechat.Item
	index   map[string]int    // item id -> position in items
	calls   map[string]string // tool call id -> tool item id
	changed map[int]bool      // positions changed by the current Poll

	meta        claudechat.Meta
	session     SessionMeta
	metaChanged bool
}

// rawLine is the part of a transcript line the reader uses. Message carries the
// nested message object; the other fields belong to the entry itself.
type rawLine struct {
	Type          string      `json:"type"`
	ID            string      `json:"id"`
	Timestamp     string      `json:"timestamp"`
	Cwd           string      `json:"cwd"`
	Model         string      `json:"model"`
	ThinkingLevel string      `json:"thinkingLevel"`
	Mode          string      `json:"mode"`
	CustomType    string      `json:"customType"`
	Runtime       rawRuntime  `json:"runtime"`
	Message       *rawMessage `json:"message"`
}

type rawRuntime struct {
	Version string `json:"version"`
}

type rawMessage struct {
	Role            string          `json:"role"`
	Content         []rawPart       `json:"content"`
	ToolCallID      string          `json:"toolCallId"`
	ToolName        string          `json:"toolName"`
	IsError         bool            `json:"isError"`
	Details         json.RawMessage `json:"details"`
	Model           string          `json:"model"`
	Usage           *rawUsage       `json:"usage"`
	ContextSnapshot *rawContext     `json:"contextSnapshot"`
	StopReason      string          `json:"stopReason"`
}

type rawPart struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type rawUsage struct {
	Input     int64 `json:"input"`
	Output    int64 `json:"output"`
	CacheRead int64 `json:"cacheRead"`
}

type rawContext struct {
	PromptTokens int64 `json:"promptTokens"`
}

// Open returns a reader for the transcript at path. cwd is the conversation's
// working directory; the session header overrides it once read.
func Open(path, cwd string) *Transcript {
	return &Transcript{
		path:  path,
		cwd:   cwd,
		index: map[string]int{},
		calls: map[string]string{},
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
	return t.meta
}

// Session returns the conversation identity and settings read so far. Before
// the session header is read, CWD falls back to the folder Open was given.
func (t *Transcript) Session() SessionMeta {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.session
	if s.CWD == "" {
		s.CWD = t.cwd
	}
	return s
}

// ImageBytes reports that an OMP transcript carries no images the chat view
// serves (spec 101: images in a message are terminal only for OMP).
func (t *Transcript) ImageBytes(string) (string, []byte, bool) {
	return "", nil, false
}

// resetState drops everything read so far, so a replaced or shrunken file is
// read from the start.
func (t *Transcript) resetState() {
	t.offset = 0
	t.seq = 0
	t.items = nil
	t.index = map[string]int{}
	t.calls = map[string]string{}
	t.meta = claudechat.Meta{}
	t.session = SessionMeta{}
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
	t.applyVersion(ln.Runtime.Version)
	switch ln.Type {
	case "session":
		t.processSession(ln)
	case "model_change":
		t.processModelChange(ln)
	case "thinking_level_change":
		if ln.ThinkingLevel != "" && ln.ThinkingLevel != t.meta.Effort {
			t.meta.Effort = ln.ThinkingLevel
			t.metaChanged = true
		}
	case "mode_change":
		if ln.Mode != "" && ln.Mode != t.meta.Mode {
			t.meta.Mode = ln.Mode
			t.metaChanged = true
		}
	case "message":
		if ln.Message == nil {
			t.bumpUnknown()
			return
		}
		t.processMessage(ln, *ln.Message)
	case "custom":
		t.processCustom(ln)
	case "title", "title_change", "model_usage", "compaction", "branch_summary",
		"custom_message", "session_init", "sampling_change", "service_tier_change",
		"credential_pin", "label", "reset_boundary":
		// Entries OMP writes beside the conversation; the chat does not show them.
	default:
		t.bumpUnknown()
	}
}

func (t *Transcript) applyVersion(version string) {
	if version == "" {
		return
	}
	if version != t.session.Version {
		t.session.Version = version
		t.metaChanged = true
	}
	if version != t.meta.Version {
		t.meta.Version = version
		t.metaChanged = true
	}
}

func (t *Transcript) processSession(ln rawLine) {
	if ln.ID != "" && ln.ID != t.session.ID {
		t.session.ID = ln.ID
		t.metaChanged = true
	}
	if ln.Cwd != "" && ln.Cwd != t.session.CWD {
		t.session.CWD = ln.Cwd
		t.metaChanged = true
	}
}

func (t *Transcript) processModelChange(ln rawLine) {
	if ln.Model != "" && ln.Model != t.session.Model {
		t.session.Model = ln.Model
		t.metaChanged = true
	}
	if ln.Model != "" && ln.Model != t.meta.Model {
		t.meta.Model = ln.Model
		t.metaChanged = true
	}
}

func (t *Transcript) processCustom(ln rawLine) {
	switch ln.CustomType {
	case "session_activation", "date-cwd-reminder", "system-prompt-digest",
		"session_exit", "tool_execution_start", "tool_approval_requested",
		"tool_approval_resolved", "ttsr-injection", "advisor":
		// Harness and approval bookkeeping, not chat items.
	default:
		t.bumpUnknown()
	}
}

// processMessage maps a user, assistant or toolResult message to items.
func (t *Transcript) processMessage(ln rawLine, msg rawMessage) {
	switch msg.Role {
	case "user":
		text := joinTextParts(msg.Content)
		if text == "" {
			return
		}
		t.addItem(claudechat.Item{ID: t.itemID(ln, 0), Kind: "user", At: ln.Timestamp, Text: text})
	case "assistant":
		t.processAssistant(ln, msg)
	case "toolResult":
		t.processToolResult(ln, msg)
	case "developer", "system":
		// Instructions to the model, never chat items.
	}
}

func (t *Transcript) processAssistant(ln rawLine, msg rawMessage) {
	t.applyContext(msg)
	model := msg.Model
	if model == "" {
		model = t.session.Model
	}
	for i, part := range msg.Content {
		id := t.itemID(ln, i)
		switch part.Type {
		case "thinking":
			text := strings.TrimSpace(part.Thinking)
			if text == "" {
				continue
			}
			t.addItem(claudechat.Item{ID: id, Kind: "thinking", At: ln.Timestamp, Text: text})
		case "text":
			text := strings.TrimSpace(part.Text)
			if text == "" {
				continue
			}
			t.addItem(claudechat.Item{
				ID: id, Kind: "assistant", At: ln.Timestamp, Text: text, Model: model,
			})
		case "toolCall":
			callID := part.ID
			if callID == "" {
				callID = id
			}
			args := decodeArguments(part.Arguments)
			it := claudechat.Item{
				ID:        id,
				Kind:      "tool",
				At:        ln.Timestamp,
				Name:      part.Name,
				ToolUseID: callID,
				Status:    "running",
				Input:     args,
				Summary:   toolSummary(part.Name, args),
			}
			t.addItem(it)
			t.calls[callID] = id
		case "image":
			// Images in a message are terminal-only for OMP (spec 101).
		default:
			t.bumpUnknown()
		}
	}
}

// processToolResult applies a toolResult message to the tool item its call id
// names.
func (t *Transcript) processToolResult(ln rawLine, msg rawMessage) {
	callID := msg.ToolCallID
	id, ok := t.calls[callID]
	if !ok {
		t.bumpUnknown()
		return
	}
	idx, ok := t.index[id]
	if !ok {
		t.bumpUnknown()
		return
	}
	text := joinTextParts(msg.Content)
	text = toolTookRE.ReplaceAllString(text, "")
	out, lines, truncated := cutResult(text)
	it := &t.items[idx]
	if it.Name == "" {
		it.Name = msg.ToolName
	}
	if msg.IsError {
		it.Status = "error"
	} else {
		it.Status = "done"
	}
	it.Result = &claudechat.ToolResult{
		Text: out, Lines: lines, Truncated: truncated, IsError: msg.IsError,
	}
	if diff, ok := toolDiff(msg.Details); ok {
		it.Diff = &diff
	}
	t.changed[idx] = true
}

// toolDiff reads oldText/newText that OMP records for an edit result.
func toolDiff(details json.RawMessage) (claudechat.Diff, bool) {
	if len(details) == 0 {
		return claudechat.Diff{}, false
	}
	var d struct {
		OldText string `json:"oldText"`
		NewText string `json:"newText"`
	}
	if json.Unmarshal(details, &d) != nil || (d.OldText == "" && d.NewText == "") {
		return claudechat.Diff{}, false
	}
	return claudechat.Diff{Old: d.OldText, New: d.NewText}, true
}

// applyContext stores the context use of an assistant message. OMP puts the
// prompt size in contextSnapshot.promptTokens (or usage input + cacheRead).
func (t *Transcript) applyContext(msg rawMessage) {
	var input, cacheRead, output, used int64
	if msg.Usage != nil {
		input, cacheRead, output = msg.Usage.Input, msg.Usage.CacheRead, msg.Usage.Output
	}
	if msg.ContextSnapshot != nil && msg.ContextSnapshot.PromptTokens > 0 {
		used = msg.ContextSnapshot.PromptTokens
	} else {
		used = input + cacheRead
	}
	if used == 0 && input == 0 && cacheRead == 0 && output == 0 {
		return
	}
	ctx := claudechat.Context{Used: used, Input: input, CacheRead: cacheRead, Output: output}
	if ctx != t.meta.Context {
		t.meta.Context = ctx
		t.metaChanged = true
	}
}

// joinTextParts joins the text of a message's text content parts.
func joinTextParts(parts []rawPart) string {
	var b strings.Builder
	for _, part := range parts {
		if part.Type != "text" {
			continue
		}
		text := strings.TrimSpace(part.Text)
		if text == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(text)
	}
	return b.String()
}

// decodeArguments returns the tool call arguments as JSON bytes, or nil when
// there are none.
func decodeArguments(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if !json.Valid(trimmed) {
		return nil
	}
	return append(json.RawMessage(nil), trimmed...)
}

// toolTookRE matches the wall-time notice OMP appends to a slow tool result
// ("\n\n\n[took 10.11s]"). It is display metadata, not part of the output.
var toolTookRE = regexp.MustCompile(`\n{2,}\[took [^\]]+\]\s*$`)

type toolArgs struct {
	Command     string `json:"command"`
	Path        string `json:"path"`
	Pattern     string `json:"pattern"`
	Input       string `json:"input"`
	HTML        string `json:"html"`
	Intent      string `json:"i"`
	Query       string `json:"query"`
	Description string `json:"description"`
}

// toolSummary builds the one-line description of a tool call.
func toolSummary(name string, arguments json.RawMessage) *claudechat.ToolSummary {
	var args toolArgs
	if len(arguments) > 0 {
		_ = json.Unmarshal(arguments, &args)
	}
	summary := &claudechat.ToolSummary{}
	fallback := args.Intent
	if fallback == "" {
		fallback = firstLine(strings.TrimSpace(string(arguments)), maxSummaryRune)
	}
	switch name {
	case "bash":
		summary.Verb = "Bash"
		summary.Target = firstLine(args.Command, maxSummaryRune)
	case "read":
		summary.Verb = "Read"
		summary.Target = firstLine(args.Path, maxSummaryRune)
	case "write":
		summary.Verb = "Write"
		summary.Target = firstLine(args.Path, maxSummaryRune)
	case "edit":
		summary.Verb = "Edit"
		summary.Target = firstLine(editPath(args), maxSummaryRune)
	case "grep":
		summary.Verb = "Grep"
		summary.Target = firstLine(args.Pattern, maxSummaryRune)
		if args.Path != "" && args.Path != "." {
			summary.Meta = firstLine(args.Path, maxSummaryRune)
		}
	case "glob":
		summary.Verb = "Glob"
		summary.Target = firstLine(args.Pattern, maxSummaryRune)
		if args.Path != "" && args.Path != "." {
			summary.Meta = firstLine(args.Path, maxSummaryRune)
		}
	case "find":
		summary.Verb = "Find"
		summary.Target = firstLine(firstNonEmpty(args.Query, args.Intent), maxSummaryRune)
	case "ask":
		summary.Verb = "Ask"
		summary.Target = firstLine(firstNonEmpty(askTitle(args.HTML), args.Intent), maxSummaryRune)
	case "task":
		summary.Verb = "Subagent"
		summary.Target = firstLine(firstNonEmpty(args.Intent, args.Description), maxSummaryRune)
	case "web_search":
		summary.Verb = "Search"
		summary.Target = firstLine(firstNonEmpty(args.Query, args.Intent), maxSummaryRune)
	case "todo":
		summary.Verb = "Todo"
		summary.Target = firstLine(args.Intent, maxSummaryRune)
	case "wait":
		summary.Verb = "Wait"
		summary.Target = firstLine(args.Intent, maxSummaryRune)
	default:
		summary.Verb = name
		summary.Target = firstLine(firstNonEmpty(args.Intent, fallback), maxSummaryRune)
	}
	if summary.Target == "" {
		summary.Target = firstLine(fallback, maxSummaryRune)
	}
	if summary.Target == "" {
		summary.Target = name
	}
	return summary
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// editPath reads the file path of an OMP edit call: its path argument, else
// the first "@@:open <path>" line of a hashline input, else a unified patch's
// "*** Update File:" line.
func editPath(args toolArgs) string {
	if strings.TrimSpace(args.Path) != "" {
		return args.Path
	}
	for _, line := range strings.Split(args.Input, "\n") {
		t := strings.TrimSpace(line)
		if rest, ok := strings.CutPrefix(t, "@@:open "); ok {
			return strings.TrimSpace(rest)
		}
		for _, prefix := range []string{"*** Add File: ", "*** Update File: ", "*** Delete File: "} {
			if rest, ok := strings.CutPrefix(t, prefix); ok {
				return strings.TrimSpace(rest)
			}
		}
	}
	return args.Intent
}

var (
	legendRE = regexp.MustCompile(`(?is)<legend[^>]*>(.*?)</legend>`)
	tagRE    = regexp.MustCompile(`<[^>]*>`)
)

// askTitle reads the question text of an ask tool call's HTML form.
func askTitle(form string) string {
	m := legendRE.FindStringSubmatch(form)
	if m == nil {
		return ""
	}
	text := html.UnescapeString(tagRE.ReplaceAllString(m[1], " "))
	return strings.Join(strings.Fields(text), " ")
}

// itemID returns a stable item id for a message part: the entry id and the part
// index, because one assistant message can hold several items.
func (t *Transcript) itemID(ln rawLine, part int) string {
	base := ln.ID
	if base == "" {
		t.seq++
		base = fmt.Sprintf("x%d", t.seq)
	}
	return base + ":" + strconv.Itoa(part)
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
