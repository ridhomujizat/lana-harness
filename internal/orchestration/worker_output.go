package orchestration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	maxWorkerLog   = 4 << 20
	maxOutputChunk = 256 << 10
	maxToolLines   = 14
)

// ansiCodes matches terminal colour and cursor codes.
var ansiCodes = regexp.MustCompile("\x1b(\\[[0-9;?]*[ -/]*[@-~]|\\][^\x07\x1b]*(\x07|\x1b\\\\)?|[@-Z\\\\-_])")

// workerLog keeps what a background worker shows, for the Terminal of its step.
type workerLog struct {
	mu   sync.Mutex
	f    *os.File
	size int
	part []byte
	seen func(text string) // gets every stored part
}

func (es *evidenceStore) newWorkerLog(attempt string) *workerLog {
	p := es.path("output", attempt)
	if p == "" || privateDir(filepath.Dir(p)) != nil {
		return nil
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return nil
	}
	return &workerLog{f: f}
}

// Write stores whole lines, so a secret is never split between two of them.
func (l *workerLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.part = append(l.part, p...)
	if i := bytes.LastIndexByte(l.part, '\n'); i >= 0 {
		l.store(l.part[:i+1])
		l.part = append([]byte(nil), l.part[i+1:]...)
	}
	return len(p), nil
}

func (l *workerLog) store(p []byte) {
	if len(p) == 0 {
		return
	}
	text := RedactSensitive(string(ansiCodes.ReplaceAll(p, nil)))
	if l.size >= maxWorkerLog {
		if l.seen != nil {
			l.seen(text)
		}
		return
	}
	if l.seen != nil {
		l.seen(text)
	}
	if l.size += len(text); l.size >= maxWorkerLog {
		text += "\n[Lana stopped recording here: the output is too long]\n"
	}
	_, _ = l.f.WriteString(text)
}

func (l *workerLog) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.store(l.part)
	l.part = nil
	_ = l.f.Close()
}

// AttemptOutput is a part of what a worker has shown.
type AttemptOutput struct {
	Available bool   `json:"available"`
	Text      string `json:"text"`
	Next      int64  `json:"next"`
	Running   bool   `json:"running"`
}

// ReadAttemptOutput returns the output of one attempt from a byte offset on.
func (s *Service) ReadAttemptOutput(ctx context.Context, scope Scope, taskID, attemptID string, after int64) (AttemptOutput, error) {
	t, err := s.GetTask(ctx, scope, taskID)
	if err != nil {
		return AttemptOutput{}, err
	}
	out := AttemptOutput{Next: max(0, after)}
	known := false
	for _, a := range t.Attempts {
		if a.ID == attemptID {
			known = true
			out.Running = a.State == "running" || a.State == "queued"
		}
	}
	if !known {
		return AttemptOutput{}, ErrNotFound
	}
	p := s.evidence.path("output", attemptID)
	if p == "" {
		return out, nil
	}
	f, err := os.Open(p)
	if os.IsNotExist(err) {
		return out, nil
	}
	if err != nil {
		return AttemptOutput{}, err
	}
	defer func() { _ = f.Close() }()
	out.Available = true
	if st, err := f.Stat(); err == nil && st.Size() < out.Next {
		out.Next = 0
	}
	buf := make([]byte, maxOutputChunk)
	n, err := f.ReadAt(buf, out.Next)
	if err != nil && err != io.EOF {
		return AttemptOutput{}, err
	}
	// Cut at a line end, so a character is never split.
	if n == len(buf) {
		if i := bytes.LastIndexByte(buf, '\n'); i >= 0 {
			n = i + 1
		}
	}
	out.Text = string(buf[:n])
	out.Next += int64(n)
	return out, nil
}

// eventReader turns the event stream of a coding tool into readable text and
// keeps its last answer. Lines that are no event count as plain output.
type eventReader struct {
	meter     *attemptMeter
	log       io.Writer
	part      []byte
	plain     strings.Builder
	final     string
	done      bool
	open      bool // a line of the answer is still being written
	loop      *loopWatch
	usage     UsageMetrics
	lastRead  string
	readCount int
}

func (r *eventReader) Write(p []byte) (int, error) {
	r.part = append(r.part, p...)
	for {
		i := bytes.IndexByte(r.part, '\n')
		if i < 0 {
			return len(p), nil
		}
		r.line(r.part[:i])
		r.part = r.part[i+1:]
	}
}

// text returns the answer of the tool.
func (r *eventReader) text() string {
	if len(r.part) > 0 {
		r.line(r.part)
		r.part = nil
	}
	if r.done {
		return r.final
	}
	return r.plain.String()
}

type toolContent struct {
	Type    string          `json:"type"`
	Text    string          `json:"text"`
	Name    string          `json:"name"`
	Input   map[string]any  `json:"input"`
	Content json.RawMessage `json:"content"`
	IsError bool            `json:"is_error"`
}

type cliUsage struct {
	Input        int64 `json:"input_tokens"`
	Output       int64 `json:"output_tokens"`
	Cached       int64 `json:"cache_read_tokens"`
	ClaudeCached int64 `json:"cache_read_input_tokens"`
	Created      int64 `json:"cache_creation_input_tokens"`
}

func (r *eventReader) recordUsage(u cliUsage) {
	if u != (cliUsage{}) && u.Input >= 0 && u.Output >= 0 && u.Cached >= 0 && u.ClaudeCached >= 0 && u.Created >= 0 {
		r.usage.InputTokens = u.Input + u.Cached + u.ClaudeCached + u.Created
		r.usage.OutputTokens = u.Output
	}
}

func (r *eventReader) line(raw []byte) {
	var e struct {
		Type    string `json:"type"`
		Message struct {
			Usage   cliUsage        `json:"usage"`
			Content json.RawMessage `json:"content"`
		} `json:"message"`
		Result    json.RawMessage `json:"result"`
		Usage     cliUsage        `json:"usage"`
		FinalText *string         `json:"finalText"`
		Error     any             `json:"error"`
		Event     json.RawMessage `json:"event"`
		Step      struct {
			State string `json:"state"`
			Type  string `json:"step_type"`
			Delta string `json:"text_delta"`
			Tool  struct {
				Name       string         `json:"name"`
				Parameters map[string]any `json:"parameters"`
				Output     string         `json:"output"`
			} `json:"tool_info"`
		} `json:"step_update"`
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' || json.Unmarshal(trimmed, &e) != nil {
		r.plain.Write(raw)
		r.plain.WriteByte('\n')
		r.show(string(raw))
		return
	}
	switch {
	case e.Type == "assistant" || e.Type == "user":
		if e.Type == "assistant" {
			u := e.Message.Usage
			r.meter.contextSize(u.Input + u.ClaudeCached + u.Created)
		}
		// Claude Code
		for _, c := range contentOf(e.Message.Content) {
			switch {
			case c.Type == "text" && e.Type == "assistant":
				r.show(c.Text)
			case c.Type == "tool_use":
				r.tool(c.Name, c.Input)
				if r.loop != nil {
					input, _ := json.Marshal(c.Input)
					r.loop.call = c.Name + " " + capRunes(string(input), 300)
				}
			case c.Type == "tool_result":
				r.loop.result(textOf(c.Content), c.IsError)
				r.result(textOf(c.Content))
			}
		}
	case e.Type == "result":
		r.recordUsage(e.Usage)
		r.done = true
		if e.FinalText != nil {
			r.final = *e.FinalText
		} else {
			_ = json.Unmarshal(e.Result, &r.final)
		}
		if msg, ok := e.Error.(string); ok && r.final == "" {
			r.final = msg
			r.show(msg)
		}
	case e.Type == "event":
		r.commandCode(e.Event)
	case len(e.Event) > 0 && e.Event[0] == '"':
		// Antigravity
		var name string
		_ = json.Unmarshal(e.Event, &name)
		if name == "result" {
			var res struct {
				Usage    cliUsage `json:"usage"`
				Response string   `json:"response"`
			}
			_ = json.Unmarshal(e.Result, &res)
			r.recordUsage(e.Usage)
			r.recordUsage(res.Usage)
			r.done, r.final = true, res.Response
			return
		}
		switch {
		case e.Step.Type == "tool" && e.Step.State == "ACTIVE":
			r.tool(e.Step.Tool.Name, e.Step.Tool.Parameters)
		case e.Step.Type == "tool":
			r.result(e.Step.Tool.Output)
		case e.Step.Type == "agent_response" && e.Step.Delta != "":
			r.write(e.Step.Delta)
			r.open = !strings.HasSuffix(e.Step.Delta, "\n")
		}
	}
}

func (r *eventReader) commandCode(raw json.RawMessage) {
	var e struct {
		Type    string          `json:"type"`
		Name    string          `json:"toolName"`
		Input   map[string]any  `json:"input"`
		Result  json.RawMessage `json:"result"`
		Error   any             `json:"error"`
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(raw, &e) != nil {
		return
	}
	switch e.Type {
	case "message_end":
		for _, c := range contentOf(e.Content) {
			if c.Type == "text" {
				r.show(c.Text)
			}
		}
	case "tool_queued":
		r.tool(e.Name, e.Input)
	case "tool_completed":
		r.result(textOf(e.Result))
	default:
		if msg, ok := e.Error.(string); ok && msg != "" {
			r.show(msg)
		}
	}
}

func contentOf(raw json.RawMessage) []toolContent {
	var list []toolContent
	if json.Unmarshal(raw, &list) != nil {
		if s := textOf(raw); s != "" {
			return []toolContent{{Type: "text", Text: s}}
		}
	}
	return list
}

// textOf reads a result that is a string or a list of text parts.
func textOf(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(raw, &parts)
	for _, p := range parts {
		s += p.Text
	}
	return s
}

func (r *eventReader) write(s string) {
	if r.log != nil {
		_, _ = io.WriteString(r.log, s)
	}
}

func (r *eventReader) show(s string) {
	if s = strings.TrimSpace(s); s == "" {
		return
	}
	if r.open {
		s, r.open = "\n"+s, false
	}
	r.write(s + "\n")
}

func (r *eventReader) tool(name string, input map[string]any) {
	r.meter.tool(time.Now(), name, input)
	if (name == "read_file" || name == "Read") && len(input) > 0 {
		data, _ := json.Marshal(input)
		if string(data) != r.lastRead {
			r.lastRead, r.readCount = string(data), 0
		}
		r.readCount++
		if r.readCount == 3 {
			r.show("Lana: repeated read of the same file range")
		}
	} else {
		r.lastRead, r.readCount = "", 0
	}
	for _, key := range []string{"command", "CommandLine", "cmd"} {
		if cmd, ok := input[key].(string); ok {
			r.show("$ " + capRunes(cmd, 1000))
			return
		}
	}
	for _, key := range []string{"file_path", "path", "AbsolutePath", "TargetFile", "pattern", "query", "url", "description"} {
		if v, ok := input[key].(string); ok && v != "" {
			r.show("> " + name + " " + capRunes(v, 300))
			return
		}
	}
	r.show("> " + name)
}

func (r *eventReader) result(s string) {
	r.meter.result(time.Now(), s)
	lines := strings.Split(strings.TrimRight(s, "\n "), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return
	}
	more := len(lines) - maxToolLines
	if more > 0 {
		lines = append(lines[:maxToolLines], fmt.Sprintf("[%d more lines]", more))
	}
	for i := range lines {
		lines[i] = "  " + capRunes(lines[i], 400)
	}
	if r.open {
		r.write("\n")
		r.open = false
	}
	r.write(strings.Join(lines, "\n") + "\n")
}
