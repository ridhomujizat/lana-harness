// Package codexchat turns a Codex CLI rollout into the chat items the Workbench
// chat view shows (spec 88 REQ-WCX-005). It mirrors package agychat: the reader
// walks the JSONL rollout incrementally and maps its lines onto the item model
// of package claudechat, and the screen parser in screen.go reads what the file
// does not have yet. Lines the reader does not know are skipped and counted
// rather than failing the read, because the rollout format is not a public API.
package codexchat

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
	"unicode/utf8"

	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

const (
	maxRolloutLine = 8 << 20 // lines larger than this are skipped
	maxResultBytes = 4096    // tool result text cut
	maxResultLines = 60      // tool result lines cut
	maxSummaryRune = 200     // tool summary target cut
)

// SessionMeta is the conversation identity and settings the rollout records
// (spec 88 REQ-WCX-005). session_meta names the session, its folder and the CLI
// version; turn_context or thread_settings_applied names the model.
type SessionMeta struct {
	ID         string `json:"id"`
	CWD        string `json:"cwd"`
	CLIVersion string `json:"cli_version"`
	Model      string `json:"model"`
}

// RateWindow is one Codex rate-limit window.
type RateWindow struct {
	UsedPercent   float64 `json:"used_percent"`
	WindowMinutes int     `json:"window_minutes"`
	ResetsAt      int64   `json:"resets_at"`
}

// RateLimits is the newest primary and secondary rate-limit window of a
// conversation.
type RateLimits struct {
	Primary   *RateWindow `json:"primary,omitempty"`
	Secondary *RateWindow `json:"secondary,omitempty"`
}

// Transcript reads one Codex rollout file incrementally. Only the methods are
// safe for concurrent use; Poll advances the read offset.
type Transcript struct {
	mu sync.Mutex

	path     string
	cwd      string
	offset   int64
	lastInfo os.FileInfo
	seq      int

	items         []claudechat.Item
	index         map[string]int    // item id -> position in items
	calls         map[string]string // call id -> tool item id
	questionCalls map[string]string // call id -> question item id
	skippedCalls  map[string]bool   // call ids whose output the chat hides
	changed       map[int]bool      // positions changed by the current Poll

	execCalls      map[string]execCall   // call id -> exec call commands
	waitCells      map[string]string     // wait call id -> cell id
	cells          map[string]execCall   // cell id -> exec call that yielded it
	completedTasks map[string]bool       // task ids ended before seen running
	completedOrder []string              // completedTasks ids oldest first
	spawnCalls     map[string]*spawnCall // call id -> spawn_agent call
	spawnOrder     []string              // spawn call ids in arrival order

	meta        claudechat.Meta
	session     SessionMeta
	limits      RateLimits
	metaChanged bool
}

// rawLine is the part of a rollout line the reader uses. Payload is decoded per
// top-level type. Ordinal is a pointer so a missing ordinal is distinguishable
// from the first line's zero.
type rawLine struct {
	Timestamp string          `json:"timestamp"`
	Ordinal   *int            `json:"ordinal"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

// sessionMetaPayload is the payload of a session_meta line.
type sessionMetaPayload struct {
	ID         string `json:"id"`
	SessionID  string `json:"session_id"`
	CWD        string `json:"cwd"`
	CLIVersion string `json:"cli_version"`
}

// turnContextPayload is the part of a turn_context line the reader uses.
type turnContextPayload struct {
	CWD               string          `json:"cwd"`
	Model             string          `json:"model"`
	Effort            string          `json:"effort"`
	ApprovalsReviewer string          `json:"approvals_reviewer"`
	ApprovalPolicy    json.RawMessage `json:"approval_policy"`
	CollaborationMode *struct {
		Mode string `json:"mode"`
	} `json:"collaboration_mode"`
	SandboxPolicy *struct {
		Type string `json:"type"`
	} `json:"sandbox_policy"`
}

// eventPayload is the payload of an event_msg line.
type eventPayload struct {
	Type           string          `json:"type"`
	Reason         string          `json:"reason"`
	DurationMS     int64           `json:"duration_ms"`
	Info           *tokenInfo      `json:"info"`
	RateLimits     *rawRateLimits  `json:"rate_limits"`
	ThreadSettings *threadSettings `json:"thread_settings"`
	Item           *eventItem      `json:"item"`
	AgentThreadID  string          `json:"agent_thread_id"`
	AgentPath      string          `json:"agent_path"`
	Kind           string          `json:"kind"`
}

// tokenInfo is an event_msg token_count line's info.
type tokenInfo struct {
	TotalTokenUsage    *tokenUsage `json:"total_token_usage"`
	LastTokenUsage     *tokenUsage `json:"last_token_usage"`
	ModelContextWindow int64       `json:"model_context_window"`
}

// tokenUsage is one usage record. cached_input_tokens is part of input_tokens,
// so total_tokens is input_tokens + output_tokens.
type tokenUsage struct {
	InputTokens           int64 `json:"input_tokens"`
	CachedInputTokens     int64 `json:"cached_input_tokens"`
	CacheWriteInputTokens int64 `json:"cache_write_input_tokens"`
	OutputTokens          int64 `json:"output_tokens"`
	ReasoningOutputTokens int64 `json:"reasoning_output_tokens"`
	TotalTokens           int64 `json:"total_tokens"`
}

// rawRateLimits is the rate_limits object of an event_msg token_count line.
type rawRateLimits struct {
	Primary   *rawRateWindow `json:"primary"`
	Secondary *rawRateWindow `json:"secondary"`
}

type rawRateWindow struct {
	UsedPercent   float64 `json:"used_percent"`
	WindowMinutes int     `json:"window_minutes"`
	ResetsAt      int64   `json:"resets_at"`
}

type threadSettings struct {
	Model           string `json:"model"`
	ReasoningEffort string `json:"reasoning_effort"`
	CWD             string `json:"cwd"`
}

// responsePayload is the payload of a response_item line.
type responsePayload struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Role      string          `json:"role"`
	Phase     string          `json:"phase"`
	Content   []contentPart   `json:"content"`
	Name      string          `json:"name"`
	Namespace string          `json:"namespace"`
	CallID    string          `json:"call_id"`
	Input     string          `json:"input"`
	Arguments json.RawMessage `json:"arguments"`
	Output    json.RawMessage `json:"output"`
	Summary   []contentPart   `json:"summary"`
}

// contentPart is one text entry of a message or reasoning summary.
type contentPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// Open returns a reader for the rollout at path. cwd is the conversation's
// working directory; session_meta overrides it once read.
func Open(path, cwd string) *Transcript {
	return &Transcript{
		path:           path,
		cwd:            cwd,
		index:          map[string]int{},
		calls:          map[string]string{},
		questionCalls:  map[string]string{},
		skippedCalls:   map[string]bool{},
		execCalls:      map[string]execCall{},
		waitCells:      map[string]string{},
		cells:          map[string]execCall{},
		completedTasks: map[string]bool{},
		spawnCalls:     map[string]*spawnCall{},
	}
}

// Poll reads everything appended since the last call and returns the items that
// are new or changed, in rollout order. A partial last line (no trailing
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
		if len(line) > maxRolloutLine {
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

// Session returns the conversation identity and settings read so far. Before
// session_meta is read, CWD falls back to the folder Open was given.
func (t *Transcript) Session() SessionMeta {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.session
	if s.CWD == "" {
		s.CWD = t.cwd
	}
	return s
}

// Limits returns the newest rate-limit windows read so far.
func (t *Transcript) Limits() RateLimits {
	t.mu.Lock()
	defer t.mu.Unlock()
	return cloneRateLimits(t.limits)
}

// cloneRateLimits copies a RateLimits so a caller cannot mutate the reader's
// state through the returned pointers.
func cloneRateLimits(l RateLimits) RateLimits {
	out := RateLimits{}
	if l.Primary != nil {
		w := *l.Primary
		out.Primary = &w
	}
	if l.Secondary != nil {
		w := *l.Secondary
		out.Secondary = &w
	}
	return out
}

// resetState drops everything read so far, so a replaced or shrunken file is
// read from the start.
func (t *Transcript) resetState() {
	t.offset = 0
	t.seq = 0
	t.items = nil
	t.index = map[string]int{}
	t.calls = map[string]string{}
	t.questionCalls = map[string]string{}
	t.skippedCalls = map[string]bool{}
	t.execCalls = map[string]execCall{}
	t.waitCells = map[string]string{}
	t.cells = map[string]execCall{}
	t.completedTasks = map[string]bool{}
	t.completedOrder = nil
	t.spawnCalls = map[string]*spawnCall{}
	t.spawnOrder = nil
	t.meta = claudechat.Meta{}
	t.session = SessionMeta{}
	t.limits = RateLimits{}
}

// processLine parses one complete rollout line and maps it to items.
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
	case "session_meta":
		t.processSessionMeta(ln)
	case "turn_context":
		t.processTurnContext(ln)
	case "response_item":
		t.processResponseItem(ln)
	case "event_msg":
		t.processEvent(ln)
	case "compacted":
		t.addItem(claudechat.Item{ID: t.lineID(ln), Kind: "divider", At: ln.Timestamp, Text: "Conversation compacted"})
	case "token_usage_record":
		// The token_count event carries the cumulative usage the chat shows.
	case "world_state":
		// Codex's snapshot of the workspace for the model, not a chat item.
	default:
		t.bumpUnknown()
	}
}

// lineID returns a stable item id for a line: its rollout ordinal, or a
// sequence number for a rollout that does not carry one.
func (t *Transcript) lineID(ln rawLine) string {
	if ln.Ordinal != nil {
		return fmt.Sprintf("o%d", *ln.Ordinal)
	}
	t.seq++
	return fmt.Sprintf("x%d", t.seq)
}

// processSessionMeta reads the conversation identity.
func (t *Transcript) processSessionMeta(ln rawLine) {
	var p sessionMetaPayload
	if err := json.Unmarshal(ln.Payload, &p); err != nil {
		t.bumpUnknown()
		return
	}
	id := p.ID
	if id == "" {
		id = p.SessionID
	}
	before := t.session
	if id != "" {
		t.session.ID = id
	}
	if p.CWD != "" {
		t.session.CWD = p.CWD
	}
	if p.CLIVersion != "" {
		t.session.CLIVersion = p.CLIVersion
	}
	if t.session != before {
		t.metaChanged = true
	}
	if p.CLIVersion != "" && p.CLIVersion != t.meta.Version {
		t.meta.Version = p.CLIVersion
		t.metaChanged = true
	}
}

// processTurnContext reads the model, effort and permission mode Codex applied
// to a turn.
func (t *Transcript) processTurnContext(ln rawLine) {
	var p turnContextPayload
	if err := json.Unmarshal(ln.Payload, &p); err != nil {
		t.bumpUnknown()
		return
	}
	t.applySettings(p.CWD, p.Model, p.Effort)
	if mode := turnContextMode(p); mode != "" && mode != t.meta.Mode {
		t.meta.Mode = mode
		t.metaChanged = true
	}
}

func turnContextMode(p turnContextPayload) string {
	if p.CollaborationMode != nil && strings.EqualFold(strings.TrimSpace(p.CollaborationMode.Mode), "plan") {
		return ModePlan
	}
	if p.SandboxPolicy != nil {
		switch strings.ToLower(strings.TrimSpace(p.SandboxPolicy.Type)) {
		case "danger-full-access":
			return ModeFullAccess
		case "read-only":
			return ModeReadOnly
		}
	}
	if rev := strings.ToLower(strings.TrimSpace(p.ApprovalsReviewer)); rev != "" && rev != "user" {
		return ModeAuto
	}
	var ap string
	if len(p.ApprovalPolicy) > 0 && json.Unmarshal(p.ApprovalPolicy, &ap) == nil {
		if strings.EqualFold(strings.TrimSpace(ap), "never") {
			return ModeAuto
		}
	}
	if p.SandboxPolicy != nil || len(p.ApprovalPolicy) > 0 || p.CollaborationMode != nil {
		return ModeDefault
	}
	return ""
}

// applySettings updates the session folder, model and effort when a line names
// a new value.
func (t *Transcript) applySettings(cwd, model, effort string) {
	if cwd != "" && cwd != t.session.CWD {
		t.session.CWD = cwd
		t.metaChanged = true
	}
	if model != "" && model != t.session.Model {
		t.session.Model = model
		t.metaChanged = true
	}
	if model != "" && model != t.meta.Model {
		t.meta.Model = model
		t.metaChanged = true
	}
	if effort != "" && effort != t.meta.Effort {
		t.meta.Effort = effort
		t.metaChanged = true
	}
}

// processEvent maps an event_msg line to a turn marker or a meta update.
func (t *Transcript) processEvent(ln rawLine) {
	var p eventPayload
	if err := json.Unmarshal(ln.Payload, &p); err != nil {
		t.bumpUnknown()
		return
	}
	switch p.Type {
	case "task_started":
		t.addItem(claudechat.Item{ID: t.lineID(ln), Kind: "turn_start", At: ln.Timestamp})
	case "task_complete":
		t.addItem(claudechat.Item{
			ID: t.lineID(ln), Kind: "turn_end", At: ln.Timestamp,
			State: "completed", DurationMS: p.DurationMS,
		})
	case "turn_aborted":
		t.addItem(claudechat.Item{
			ID: t.lineID(ln), Kind: "turn_end", At: ln.Timestamp,
			State: "aborted", Text: p.Reason, DurationMS: p.DurationMS,
		})
	case "token_count":
		t.applyTokenCount(p)
	case "thread_settings_applied":
		if p.ThreadSettings != nil {
			t.applySettings(p.ThreadSettings.CWD, p.ThreadSettings.Model, p.ThreadSettings.ReasoningEffort)
		}
	case "item_completed":
		// The rollout repeats each message as an event; the response_item line
		// is the one the reader maps, so this line is known and skipped. A
		// CommandExecution item reports a background shell ending, and a
		// CollabAgentToolCall item reports the state of a sub-agent.
		if p.Item != nil {
			switch p.Item.Type {
			case "CommandExecution":
				t.applyCommandCompleted(ln, p.Item)
			case "CollabAgentToolCall":
				t.applyCollabItem(ln, p.Item)
			}
		}
	case "sub_agent_activity":
		t.applySubAgentActivity(ln, p)
	case "raw_response_completed":
		// Per-response usage bookkeeping (response_id, token_usage,
		// usage_metadata, guardian), not a chat item.
	default:
		t.bumpUnknown()
	}
}

// applyTokenCount stores the last call's context usage and newest rate limits.
// total_token_usage accumulates every model call across the thread, so the
// context meter reads last_token_usage first and falls back to
// total_token_usage only when a rollout omits it.
func (t *Transcript) applyTokenCount(p eventPayload) {
	if p.Info != nil {
		u := p.Info.LastTokenUsage
		if u == nil {
			u = p.Info.TotalTokenUsage
		}
		if u != nil {
			used := u.TotalTokens
			if used == 0 {
				used = u.InputTokens + u.OutputTokens
			}
			// Codex's input_tokens includes cached_input_tokens; subtract them
			// so Input reports new (uncached) input like Claude and agy.
			input := max(u.InputTokens-u.CachedInputTokens, 0)
			ctx := claudechat.Context{
				Used:      used,
				Window:    p.Info.ModelContextWindow,
				Input:     input,
				CacheRead: u.CachedInputTokens,
				Output:    u.OutputTokens,
			}
			if ctx != t.meta.Context {
				t.meta.Context = ctx
				t.metaChanged = true
			}
		}
	}
	if p.RateLimits != nil {
		next := RateLimits{}
		if p.RateLimits.Primary != nil {
			next.Primary = &RateWindow{
				UsedPercent:   p.RateLimits.Primary.UsedPercent,
				WindowMinutes: p.RateLimits.Primary.WindowMinutes,
				ResetsAt:      p.RateLimits.Primary.ResetsAt,
			}
		}
		if p.RateLimits.Secondary != nil {
			next.Secondary = &RateWindow{
				UsedPercent:   p.RateLimits.Secondary.UsedPercent,
				WindowMinutes: p.RateLimits.Secondary.WindowMinutes,
				ResetsAt:      p.RateLimits.Secondary.ResetsAt,
			}
		}
		if !equalRateLimits(next, t.limits) {
			t.limits = next
			t.metaChanged = true
		}
	}
}

func equalRateLimits(a, b RateLimits) bool {
	return equalRateWindow(a.Primary, b.Primary) && equalRateWindow(a.Secondary, b.Secondary)
}

func equalRateWindow(a, b *RateWindow) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// processResponseItem maps a response_item line to messages, reasoning and tool
// items.
func (t *Transcript) processResponseItem(ln rawLine) {
	var p responsePayload
	if err := json.Unmarshal(ln.Payload, &p); err != nil {
		t.bumpUnknown()
		return
	}
	switch p.Type {
	case "message":
		t.processMessage(ln, p)
	case "reasoning":
		t.processReasoning(ln, p)
	case "custom_tool_call":
		t.processToolCall(ln, p, false)
	case "function_call":
		if isQuestionTool(p.Name) {
			t.processQuestionCall(ln, p)
			break
		}
		t.processToolCall(ln, p, true)
	case "custom_tool_call_output", "function_call_output":
		t.processToolOutput(ln, p)
	case "additional_tools", "configuration_update", "compaction":
		// Harness bookkeeping (tool lists, mid-thread settings, encrypted
		// compacted context carried into a forked/guardian thread), not a chat
		// item.
	default:
		t.bumpUnknown()
	}
}

// processMessage maps a user or assistant message to an item. Developer
// messages and the harness's injected instruction and context wrappers are
// never shown.
func (t *Transcript) processMessage(ln rawLine, p responsePayload) {
	if p.Role == "developer" {
		return
	}
	switch p.Role {
	case "user":
		text := visibleContentText(p.Content)
		if t.applyQuestionReply(text) {
			return
		}
		if text == "" {
			return
		}
		t.addItem(claudechat.Item{ID: t.lineID(ln), Kind: "user", At: ln.Timestamp, Text: text})
	case "assistant":
		text := contentText(p.Content)
		if text == "" {
			return
		}
		kind := "assistant"
		if p.Phase == "commentary" {
			kind = "commentary"
		}
		t.addItem(claudechat.Item{
			ID: t.lineID(ln), Kind: kind, At: ln.Timestamp,
			Text: text, Model: t.session.Model,
		})
	}
}

// contentText joins the text of a message's content parts.
func contentText(parts []contentPart) string {
	var b strings.Builder
	for _, part := range parts {
		if part.Text == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(part.Text)
	}
	return strings.TrimSpace(b.String())
}

// visibleContentText joins the text of a user message's content parts, dropping
// each harness-injected part before joining so a multi-part message that mixes
// injected context with real text keeps only the real text.
func visibleContentText(parts []contentPart) string {
	var b strings.Builder
	for _, part := range parts {
		text := strings.TrimSpace(part.Text)
		if text == "" || isHarnessPart(text) {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(text)
	}
	return b.String()
}

// isHarnessPart reports whether one content part is a harness block the chat
// never shows: a <..._context> or <..._instructions> wrapper, such as
// <environment_context> or <user_instructions>, or Codex's AGENTS.md
// instructions block.
func isHarnessPart(text string) bool {
	s := strings.TrimSpace(text)
	if s == "" {
		return false
	}
	if isAgentsInstructions(s) {
		return true
	}
	return isContextWrapper(s)
}

// isAgentsInstructions reports whether text is Codex's AGENTS.md instructions
// block: a "# AGENTS.md instructions" heading followed by an <INSTRUCTIONS>
// block.
func isAgentsInstructions(text string) bool {
	s := strings.TrimSpace(text)
	if !strings.HasPrefix(s, "# AGENTS.md instructions") {
		return false
	}
	i := strings.IndexByte(s, '\n')
	if i < 0 {
		return false
	}
	rest := strings.TrimSpace(s[i+1:])
	return strings.HasPrefix(rest, "<INSTRUCTIONS>") && strings.HasSuffix(rest, "</INSTRUCTIONS>")
}

// isContextWrapper reports whether text is a harness block such as
// <environment_context>...</environment_context> or
// <user_instructions>...</user_instructions> that the chat never shows.
func isContextWrapper(text string) bool {
	s := strings.TrimSpace(text)
	if !strings.HasPrefix(s, "<") {
		return false
	}
	end := strings.IndexByte(s, '>')
	if end < 0 {
		return false
	}
	tag := s[1:end]
	if i := strings.IndexAny(tag, " \t"); i >= 0 {
		tag = tag[:i]
	}
	return strings.HasSuffix(tag, "_context") || strings.HasSuffix(tag, "_instructions")
}

// processReasoning maps a reasoning item's summary text to a thinking item.
func (t *Transcript) processReasoning(ln rawLine, p responsePayload) {
	text := reasoningText(p)
	if text == "" {
		return
	}
	t.addItem(claudechat.Item{ID: t.lineID(ln), Kind: "thinking", At: ln.Timestamp, Text: text})
}

// reasoningText joins the text of a reasoning item's summary parts.
func reasoningText(p responsePayload) string {
	var b strings.Builder
	for _, part := range p.Summary {
		s := strings.TrimSpace(part.Text)
		if s == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(s)
	}
	return b.String()
}

// processToolCall adds a running tool item and remembers its call id, so its
// output can find it.
func (t *Transcript) processToolCall(ln rawLine, p responsePayload, function bool) {
	id := t.lineID(ln)
	callID := p.CallID
	if callID == "" {
		callID = p.ID
	}

	if isHiddenTool(p.Name, p.Namespace) {
		// Real Codex 0.172 waits for a queued question answer with clock.sleep;
		// the tool row is noise while the question is on screen (spec 88
		// REQ-WCX-005).
		if callID != "" {
			t.skippedCalls[callID] = true
		}
		return
	}

	var inputText string
	var inputRaw json.RawMessage
	if function {
		inputText, inputRaw = decodeFunctionArguments(p.Arguments)
	} else {
		inputText = p.Input
		inputRaw = objectJSON("input", p.Input)
	}

	switch p.Name {
	case "exec":
		t.rememberExecCall(callID, inputText)
	case "wait":
		t.rememberWaitCall(callID, inputText)
	}

	it := claudechat.Item{
		ID:        id,
		Kind:      "tool",
		At:        ln.Timestamp,
		Name:      p.Name,
		ToolUseID: callID,
		Status:    "running",
		Input:     inputRaw,
	}
	applyToolCall(&it, p.Name, p.Namespace, inputText)
	t.addItem(it)
	if callID != "" {
		t.calls[callID] = id
		t.rememberSpawnCall(callID, id, p.Name, p.Namespace, inputText)
	}
}

// decodeFunctionArguments returns the arguments of a function_call as text and
// as a JSON value. The arguments field is usually JSON text held in a string.
func decodeFunctionArguments(raw json.RawMessage) (string, json.RawMessage) {
	if len(raw) == 0 {
		return "", nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if json.Valid([]byte(s)) {
			return s, json.RawMessage(s)
		}
		return s, objectJSON("input", s)
	}
	if json.Valid(raw) {
		return string(raw), raw
	}
	return string(raw), objectJSON("input", string(raw))
}

// objectJSON marshals a one-field JSON object, or nil for an empty value.
func objectJSON(key, value string) json.RawMessage {
	if value == "" {
		return nil
	}
	b, err := marshalJSON(map[string]any{key: value})
	if err != nil {
		return nil
	}
	return json.RawMessage(b)
}

// applyToolCall fills a tool item's summary from the tool its call runs. An
// "exec" call runs shell commands or applies a patch; the patch's file paths
// become the summary target of an edit.
func applyToolCall(it *claudechat.Item, name, namespace, input string) {
	summary := &claudechat.ToolSummary{}
	switch {
	case isSpawnAgentTool(name, namespace):
		summary.Verb = "Subagent"
		summary.Target = spawnAgentTitle(input)
	case name == "exec" && strings.Contains(input, "tools.apply_patch("):
		summary.Verb = "Edit"
		summary.Target = toolTarget(patchPaths(input), input)
	case name == "exec":
		cmds := execCommands(input)
		if len(cmds) > 0 {
			summary.Verb = "Bash"
			summary.Target = firstLine(strings.Join(cmds, " && "), maxSummaryRune)
		} else {
			summary.Verb = "Exec"
			summary.Target = firstLine(strings.TrimSpace(input), maxSummaryRune)
		}
	case name == "apply_patch":
		summary.Verb = "Edit"
		summary.Target = toolTarget(patchPaths(input), input)
	default:
		summary.Verb = name
		summary.Target = firstLine(strings.TrimSpace(input), maxSummaryRune)
	}
	it.Summary = summary
}

// toolTarget joins patch paths as a summary target, or falls back to the raw
// input.
func toolTarget(paths []string, input string) string {
	if len(paths) > 0 {
		return firstLine(strings.Join(paths, ", "), maxSummaryRune)
	}
	return firstLine(strings.TrimSpace(input), maxSummaryRune)
}

// execCommandMarker is the JS helper Codex's exec tool uses to run a command.
const execCommandMarker = "tools.exec_command("

// ExecCommands returns the cmd string literal of every tools.exec_command call
// in an exec tool input. Escaped quotes and template literals are decoded.
func ExecCommands(input string) []string {
	return execCommands(input)
}

// execCommands returns the cmd string literal of every tools.exec_command call
// in an exec tool input. Escaped quotes and template literals are decoded.
func execCommands(input string) []string {
	var out []string
	rest := input
	for {
		start := strings.Index(rest, execCommandMarker)
		if start < 0 {
			break
		}
		rest = rest[start+len(execCommandMarker):]
		cmdAt := strings.Index(rest, "cmd:")
		if cmdAt < 0 {
			continue
		}
		i := skipSpace(rest, cmdAt+len("cmd:"))
		if i >= len(rest) {
			break
		}
		value, end, ok := parseJSString(rest, i)
		if !ok {
			rest = rest[i:]
			continue
		}
		out = append(out, value)
		rest = rest[end:]
	}
	return out
}

// patchPaths returns the paths named by a unified patch's "*** Add File:",
// "*** Update File:" and "*** Delete File:" lines.
func patchPaths(input string) []string {
	var paths []string
	for _, line := range strings.Split(input, "\n") {
		t := strings.TrimSpace(line)
		for _, prefix := range []string{"*** Add File: ", "*** Update File: ", "*** Delete File: "} {
			if strings.HasPrefix(t, prefix) {
				if p := strings.TrimSpace(strings.TrimPrefix(t, prefix)); p != "" {
					paths = append(paths, p)
				}
				break
			}
		}
	}
	return paths
}

// skipSpace returns the index of the first rune at or after i that is not a
// space or tab.
func skipSpace(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r') {
		i++
	}
	return i
}

// parseJSString reads a quoted JavaScript string literal beginning at i. It
// returns the decoded value and the index after the closing quote.
func parseJSString(s string, i int) (string, int, bool) {
	if i >= len(s) {
		return "", i, false
	}
	quote := s[i]
	if quote != '"' && quote != '\'' && quote != '`' {
		return "", i, false
	}
	var b strings.Builder
	for j := i + 1; j < len(s); j++ {
		c := s[j]
		if c == '\\' {
			if j+1 >= len(s) {
				break
			}
			n := s[j+1]
			switch n {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			case 'b':
				b.WriteByte('\b')
			case 'f':
				b.WriteByte('\f')
			case '\\', '"', '\'', '`':
				b.WriteByte(n)
			default:
				b.WriteByte(n)
			}
			j++
			continue
		}
		if c == quote {
			return b.String(), j + 1, true
		}
		b.WriteByte(c)
	}
	return "", i, false
}

// isQuestionTool reports whether name is one of the function names Codex's
// question tool is exposed under. The async variant is the one codex 0.172
// calls (spec 88 REQ-WCX-005).
func isQuestionTool(name string) bool {
	return name == "request_user_input_async" || name == "request_user_input"
}

// isHiddenTool reports whether a tool call is one the chat never shows. A
// clock.sleep while a question waits is the model idling, not work
// (spec 88 REQ-WCX-005).
func isHiddenTool(name, namespace string) bool {
	return name == "sleep" && (namespace == "" || namespace == "clock")
}

// questionCallArgs is the arguments of a request_user_input(_async) call.
type questionCallArgs struct {
	Questions []questionCallItem `json:"questions"`
}

// questionCallItem is one question of the tool's arguments.
type questionCallItem struct {
	Title       string   `json:"title"`
	Options     []string `json:"options"`
	MultiSelect bool     `json:"multi_select"`
}

// processQuestionCall maps a request_user_input(_async) call to a question item.
// Its output is consumed silently; the answer arrives later as a reply message.
func (t *Transcript) processQuestionCall(ln rawLine, p responsePayload) {
	questions := parseQuestionCalls(p.Arguments)
	if len(questions) == 0 {
		t.bumpUnknown()
		return
	}
	id := t.lineID(ln)
	callID := p.CallID
	if callID == "" {
		callID = p.ID
	}
	t.addItem(claudechat.Item{
		ID:        id,
		Kind:      "question",
		At:        ln.Timestamp,
		ToolUseID: callID,
		Questions: questions,
	})
	if callID != "" {
		t.questionCalls[callID] = id
	}
}

// parseQuestionCalls reads the questions of a request_user_input call's
// arguments, a JSON object held either as text or as a JSON value.
func parseQuestionCalls(raw json.RawMessage) []claudechat.Question {
	text, _ := decodeFunctionArguments(raw)
	if text == "" {
		return nil
	}
	var args questionCallArgs
	if json.Unmarshal([]byte(text), &args) != nil {
		return nil
	}
	out := make([]claudechat.Question, 0, len(args.Questions))
	for _, q := range args.Questions {
		opts := make([]claudechat.QuestionOption, 0, len(q.Options))
		for _, label := range q.Options {
			opts = append(opts, claudechat.QuestionOption{Label: label})
		}
		out = append(out, claudechat.Question{
			Question:    q.Title,
			MultiSelect: q.MultiSelect,
			Options:     opts,
		})
	}
	return out
}

// questionReplyOpen and questionReplyClose wrap the user message Codex writes
// with the answer to a question (spec 88 REQ-WCX-005).
const (
	questionReplyOpen  = "<send_user_message_question_reply>"
	questionReplyClose = "</send_user_message_question_reply>"
)

// questionReply is one answer of the reply message. questionItemId names the
// call and the question's index as a JSON array string.
type questionReply struct {
	Answer         string `json:"answer"`
	Question       string `json:"question"`
	QuestionItemID string `json:"questionItemId"`
}

// applyQuestionReply marks the question item a reply message answers. It reports
// whether text was a question reply, so the wrapper never becomes a user item.
func (t *Transcript) applyQuestionReply(text string) bool {
	s := strings.TrimSpace(text)
	if !strings.HasPrefix(s, questionReplyOpen) {
		return false
	}
	s = strings.TrimSpace(strings.TrimPrefix(s, questionReplyOpen))
	s = strings.TrimSpace(strings.TrimSuffix(s, questionReplyClose))
	var replies []questionReply
	if json.Unmarshal([]byte(s), &replies) != nil {
		return true // the wrapper is harness text either way
	}
	for _, r := range replies {
		callID, _, ok := parseQuestionItemID(r.QuestionItemID)
		if !ok {
			continue
		}
		id, ok := t.questionCalls[callID]
		if !ok {
			continue
		}
		idx, ok := t.index[id]
		if !ok {
			continue
		}
		it := &t.items[idx]
		it.Answered = true
		switch {
		case r.Answer == "":
		case it.Answer == "":
			it.Answer = r.Answer
		default:
			it.Answer += "\n" + r.Answer
		}
		t.changed[idx] = true
	}
	return true
}

// parseQuestionItemID reads the call id and question index out of a
// questionItemId such as ["request_user_input_async","call_…",0].
func parseQuestionItemID(raw string) (callID string, index int, ok bool) {
	if raw == "" {
		return "", 0, false
	}
	var parts []json.RawMessage
	if json.Unmarshal([]byte(raw), &parts) != nil || len(parts) < 2 {
		return "", 0, false
	}
	if json.Unmarshal(parts[1], &callID) != nil || callID == "" {
		return "", 0, false
	}
	if len(parts) >= 3 {
		_ = json.Unmarshal(parts[2], &index)
	}
	return callID, index, true
}

// processToolOutput applies a tool output line to the tool item its call id
// names.
func (t *Transcript) processToolOutput(ln rawLine, p responsePayload) {
	callID := p.CallID
	if callID == "" {
		callID = p.ID
	}
	defer t.recordChunks(ln, callID, p.Output)
	if _, ok := t.questionCalls[callID]; ok {
		// The {"accepted":true} output only says the question tool took the
		// prompt; the answer comes later in the reply message, so keep the call
		// mapped until that message is read (spec 88 REQ-WCX-005).
		return
	}
	if t.skippedCalls[callID] {
		delete(t.skippedCalls, callID)
		return
	}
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
	text := outputText(p.Output)
	isError := strings.HasPrefix(strings.TrimSpace(text), "aborted by user")
	out, lines, truncated := cutResult(text)
	it := &t.items[idx]
	if isError {
		it.Status = "error"
	} else {
		it.Status = "done"
	}
	it.Result = &claudechat.ToolResult{Text: out, Lines: lines, Truncated: truncated, IsError: isError}
	if _, ok := t.spawnCalls[callID]; ok {
		t.recordSpawnOutput(callID, text)
	}
	t.changed[idx] = true
}

// outputText reads a tool output that is either a string or an array of text
// parts.
func outputText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []contentPart
	if json.Unmarshal(raw, &parts) == nil {
		var b strings.Builder
		for _, part := range parts {
			if part.Text == "" {
				continue
			}
			if b.Len() > 0 {
				b.WriteString("\n")
			}
			b.WriteString(part.Text)
		}
		return b.String()
	}
	return string(raw)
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
