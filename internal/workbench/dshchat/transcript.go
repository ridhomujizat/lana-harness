package dshchat

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

const (
	maxJournalLine = 8 << 20 // lines larger than this are skipped
	maxResultBytes = 4096    // tool result text cut
	maxResultLines = 60      // tool result lines cut
	maxSummaryRune = 200     // tool summary target cut
)

// Answer is the answer recorded for an ask.
type Answer struct {
	OptionID string
	Key      string
	Label    string
	At       time.Time
}

// Ask is one permission ask a dsh session raised, with its answer when it was
// answered.
type Ask struct {
	AskID    string
	Kind     string
	Title    string
	Body     string
	Options  []AskOption
	AskedAt  time.Time
	Answered bool
	Answer   Answer
}

// Transcript reads one dsh journal file incrementally. Only the methods are
// safe for concurrent use; Poll advances the read offset.
type Transcript struct {
	mu sync.Mutex

	path     string
	cwd      string
	offset   int64
	lastInfo os.FileInfo
	seq      int

	items   []claudechat.Item
	index   map[string]int // item id -> position in items
	calls   map[string]int // ACP tool call id -> tool item position
	changed map[int]bool   // positions changed by the current Poll

	asks     []Ask
	askIndex map[string]int // ask id -> position in asks

	meta        claudechat.Meta
	metaChanged bool
	session     SessionInfo
}

// Open returns a reader for the journal at path. cwd is the conversation's
// working directory, used when the journal does not name one.
func Open(path, cwd string) *Transcript {
	return &Transcript{
		path:     path,
		cwd:      cwd,
		index:    map[string]int{},
		calls:    map[string]int{},
		askIndex: map[string]int{},
	}
}

// Poll reads everything appended since the last call and returns the items
// that are new or changed, in journal order. A partial last line (no trailing
// newline) is left for the next call. A missing file is not an error: Poll
// returns no changes and a nil error. A file that shrank or was replaced is
// read from the start again and every item is returned.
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
		if len(line) > maxJournalLine {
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

// ImageBytes reports that a dsh journal holds no images (spec 101 table: dsh
// does not accept images in a message).
func (t *Transcript) ImageBytes(string) (string, []byte, bool) { return "", nil, false }

// Session returns the conversation identity read from the session headers. An
// empty CWD falls back to the folder Open was given.
func (t *Transcript) Session() SessionInfo {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.session
	if s.Cwd == "" {
		s.Cwd = t.cwd
	}
	return s
}

// Asks returns a copy of the asks read so far, oldest first.
func (t *Transcript) Asks() []Ask {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]Ask, len(t.asks))
	for i, a := range t.asks {
		a.Options = append([]AskOption(nil), a.Options...)
		out[i] = a
	}
	return out
}

// OpenAsk returns the newest ask without an answer, or false when none is
// open.
func (t *Transcript) OpenAsk() (Ask, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := len(t.asks) - 1; i >= 0; i-- {
		if !t.asks[i].Answered {
			a := t.asks[i]
			a.Options = append([]AskOption(nil), a.Options...)
			return a, true
		}
	}
	return Ask{}, false
}

// resetState drops everything read so far, so a replaced or shrunken file is
// read from the start.
func (t *Transcript) resetState() {
	t.offset = 0
	t.seq = 0
	t.items = nil
	t.index = map[string]int{}
	t.calls = map[string]int{}
	t.asks = nil
	t.askIndex = map[string]int{}
	t.meta = claudechat.Meta{}
	t.session = SessionInfo{}
}

// processLine parses one complete journal line and maps it to items, meta and
// asks.
func (t *Transcript) processLine(raw []byte) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return
	}
	var rec Record
	if err := json.Unmarshal(trimmed, &rec); err != nil {
		t.bumpUnknown()
		return
	}
	switch rec.Type {
	case RecordSession:
		t.processSession(rec)
	case RecordUser:
		t.addItem(claudechat.Item{ID: t.itemID("u", rec.ID), Kind: "user", At: rec.At, Text: rec.Text})
	case RecordAssistant:
		model := rec.Model
		if model == "" {
			model = t.session.Model
		}
		t.addItem(claudechat.Item{ID: t.itemID("a", rec.ID), Kind: "assistant", At: rec.At, Text: rec.Text, Model: model})
	case RecordThinking:
		model := rec.Model
		if model == "" {
			model = t.session.Model
		}
		t.addItem(claudechat.Item{ID: t.itemID("t", rec.ID), Kind: "thinking", At: rec.At, Text: rec.Text, Model: model})
	case RecordToolCall:
		t.processToolCall(rec)
	case RecordToolResult:
		t.processToolResult(rec)
	case RecordAsk:
		t.processAsk(rec)
	case RecordAnswer:
		t.processAnswer(rec)
	case RecordUsage:
		t.processUsage(rec)
	case RecordTurnEnd:
		state := rec.StopReason
		if state == "" && rec.Error != "" {
			state = "error"
		}
		t.addItem(claudechat.Item{ID: t.itemID("e", rec.ID), Kind: "turn_end", At: rec.At, State: state, Text: rec.Error})
	default:
		t.bumpUnknown()
	}
}

// processSession keeps the conversation identity from the first session header
// and the newest model. A resumed run writes another header for the same
// conversation.
func (t *Transcript) processSession(rec Record) {
	info := sessionInfoOf(rec)
	changed := false
	if !t.session.Started {
		t.session = info
		changed = true
	} else {
		if info.ID != "" && info.ID != t.session.ID {
			t.session.ID = info.ID
			changed = true
		}
		if info.Cwd != "" && info.Cwd != t.session.Cwd {
			t.session.Cwd = info.Cwd
			changed = true
		}
	}
	if rec.Model != "" {
		if rec.Model != t.session.Model {
			t.session.Model = rec.Model
			changed = true
		}
		if rec.Model != t.meta.Model {
			t.meta.Model = rec.Model
			t.metaChanged = true
		}
	}
	if changed {
		t.metaChanged = true
	}
}

// processToolCall adds a running tool item and remembers its ACP call id so
// the result update can find it.
func (t *Transcript) processToolCall(rec Record) {
	it := claudechat.Item{
		ID:        t.itemID("tool", rec.ID),
		Kind:      "tool",
		At:        rec.At,
		Name:      rec.Name,
		ToolUseID: rec.ID,
		Status:    "running",
		Input:     rec.Input,
		Summary:   toolSummary(rec.Name, rec.Input),
	}
	t.addItem(it)
	if rec.ID != "" {
		t.calls[rec.ID] = t.index[it.ID]
	}
}

// processToolResult applies a tool result to the tool item its call id names.
func (t *Transcript) processToolResult(rec Record) {
	idx, ok := t.calls[rec.ID]
	if !ok {
		t.bumpUnknown()
		return
	}
	itemIdx, ok := t.index[t.items[idx].ID]
	if !ok {
		t.bumpUnknown()
		return
	}
	text, lines, truncated := cutResult(rec.Text)
	isError := isErrorStatus(rec.Status)
	it := &t.items[itemIdx]
	if isError {
		it.Status = "error"
	} else {
		it.Status = "done"
	}
	it.Result = &claudechat.ToolResult{Text: text, Lines: lines, Truncated: truncated, IsError: isError}
	t.changed[itemIdx] = true
}

// isErrorStatus reports whether a journal tool result status is a failure.
func isErrorStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "failed", "error", "is_error", "errored":
		return true
	}
	return false
}

// toolSummary is the one-line description of a tool call. The target prefers
// the first well-known argument string and falls back to the compact input.
func toolSummary(name string, input json.RawMessage) *claudechat.ToolSummary {
	if name == "" && len(input) == 0 {
		return nil
	}
	return &claudechat.ToolSummary{Verb: name, Target: firstLine(toolTarget(input), maxSummaryRune)}
}

// toolTarget reads the most telling argument of a tool input, else the raw
// compact JSON.
func toolTarget(input json.RawMessage) string {
	if len(input) == 0 {
		return ""
	}
	var obj map[string]any
	if json.Unmarshal(input, &obj) == nil {
		for _, key := range []string{"command", "cmd", "file_path", "path", "query", "pattern", "prompt", "url", "description"} {
			if s, ok := obj[key].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	var s string
	if json.Unmarshal(input, &s) == nil {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(string(input))
}

// processAsk records one ask. A repeated ask id replaces the earlier record's
// content while keeping its position.
func (t *Transcript) processAsk(rec Record) {
	ask := Ask{
		AskID:   rec.AskID,
		Kind:    rec.Kind,
		Title:   rec.Title,
		Body:    rec.Body,
		Options: append([]AskOption(nil), rec.Options...),
	}
	if rec.At != "" {
		if at, err := time.Parse(time.RFC3339Nano, rec.At); err == nil {
			ask.AskedAt = at
		}
	}
	if rec.AskID != "" {
		if idx, ok := t.askIndex[rec.AskID]; ok {
			t.asks[idx] = ask
			return
		}
		t.askIndex[rec.AskID] = len(t.asks)
	}
	t.asks = append(t.asks, ask)
}

// processAnswer records the answer of an ask.
func (t *Transcript) processAnswer(rec Record) {
	idx, ok := t.askIndex[rec.AskID]
	if !ok {
		t.bumpUnknown()
		return
	}
	ans := Answer{OptionID: rec.Option, Key: rec.Key, Label: rec.Label}
	if rec.At != "" {
		if at, err := time.Parse(time.RFC3339Nano, rec.At); err == nil {
			ans.At = at
		}
	}
	t.asks[idx].Answered = true
	t.asks[idx].Answer = ans
}

// processUsage updates the context use from a usage record.
func (t *Transcript) processUsage(rec Record) {
	ctx := claudechat.Context{Used: rec.Used, Window: rec.Size}
	if ctx != t.meta.Context {
		t.meta.Context = ctx
		t.metaChanged = true
	}
}

// itemID returns a stable item id: the record's own id with the kind prefix,
// else a sequence number for journals written without one.
func (t *Transcript) itemID(prefix, id string) string {
	if id != "" {
		return prefix + ":" + id
	}
	t.seq++
	return fmt.Sprintf("%s:x%d", prefix, t.seq)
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

// cutResult cuts result text to maxResultBytes / maxResultLines and reports
// the full line count and whether the text was cut.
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
