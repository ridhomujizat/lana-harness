package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/workbench/dshchat"
)

const (
	fakeDshEnv           = "LANA_TEST_FAKE_DSH"
	fakeDshScenarioEnv   = "LANA_FAKE_DSH_SCENARIO"
	fakeDshTraceEnv      = "LANA_FAKE_DSH_TRACE"
	fakeDshTestBinEnv    = "LANA_TEST_BIN"
	dshTestSessionID     = "11111111-1111-1111-1111-111111111111"
	dshResumeSessionID   = "22222222-2222-2222-2222-222222222222"
	dshDefaultModelValue = `["deepseek-official","deepseek-v4-flash"]`
	dshProModelValue     = `["deepseek-official","deepseek-v4-pro"]`
)

// TestWorkbenchDshFakeACP is the fake ACP program the CLI tests run as `dsh`.
// A wrapper shell script puts this test binary behind the name dsh and passes
// `--profile acp`; the environment flag marks that invocation, so a normal
// `go test` run returns at once.
func TestWorkbenchDshFakeACP(t *testing.T) {
	if os.Getenv(fakeDshEnv) != "1" {
		return
	}
	os.Exit(runFakeDshACP())
}

// fakeTraceEvent is one line of the fake ACP program's trace file.
type fakeTraceEvent struct {
	Event  string          `json:"event"`
	Method string          `json:"method,omitempty"`
	Args   []string        `json:"args,omitempty"`
	Cwd    string          `json:"cwd,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Detail string          `json:"detail,omitempty"`
}

func argsAfterDashDash(args []string) []string {
	for i, a := range args {
		if a == "--" {
			return args[i+1:]
		}
	}
	return nil
}

func runFakeDshACP() int {
	scenario := os.Getenv(fakeDshScenarioEnv)
	tracePath := os.Getenv(fakeDshTraceEnv)
	args := argsAfterDashDash(os.Args)
	cwd, _ := os.Getwd()

	trace := func(ev fakeTraceEvent) {
		if tracePath == "" {
			return
		}
		line, err := json.Marshal(ev)
		if err != nil {
			return
		}
		f, err := os.OpenFile(tracePath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return
		}
		_, _ = f.Write(append(line, '\n'))
		_ = f.Close()
	}
	trace(fakeTraceEvent{Event: "start", Args: args, Cwd: cwd})
	if len(args) != 2 || args[0] != "--profile" || args[1] != "acp" {
		fmt.Fprintln(os.Stderr, "fake dsh: expected --profile acp")
		return 2
	}
	if scenario == "exit1" {
		fmt.Fprintln(os.Stderr, "fake dsh: start failure")
		return 1
	}

	var writeMu sync.Mutex
	write := func(v any) {
		line, err := json.Marshal(v)
		if err != nil {
			return
		}
		writeMu.Lock()
		_, _ = os.Stdout.Write(append(line, '\n'))
		writeMu.Unlock()
	}
	respond := func(id json.RawMessage, result any) {
		write(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	}
	respondErr := func(id json.RawMessage, code int, message string) {
		write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": message}})
	}
	notifyUpdate := func(sessionID string, update map[string]any) {
		write(map[string]any{
			"jsonrpc": "2.0", "method": "session/update",
			"params": map[string]any{"sessionId": sessionID, "update": update},
		})
	}
	configOptions := func(modelValue string) []map[string]any {
		return []map[string]any{
			{
				"id": "model", "name": "Model", "category": "model", "type": "select",
				"currentValue": modelValue,
				"options": []map[string]any{{
					"group": "deepseek-official", "name": "DeepSeek API",
					"options": []map[string]any{
						{"value": dshDefaultModelValue, "name": "deepseek-v4-flash"},
						{"value": dshProModelValue, "name": "deepseek-v4-pro"},
					},
				}},
			},
			{
				"id": "reasoning_effort", "name": "Reasoning effort", "category": "thought_level", "type": "select",
				"currentValue": "high",
				"options":      []map[string]any{{"value": "high", "name": "High"}},
			},
		}
	}

	var (
		mu         sync.Mutex
		sessionID  = dshTestSessionID
		modelValue = dshDefaultModelValue
		permWait   chan any
		cancelWait chan struct{}
	)
	setPermWait := func(ch chan any) {
		mu.Lock()
		permWait = ch
		mu.Unlock()
	}
	getPermWait := func() chan any {
		mu.Lock()
		defer mu.Unlock()
		return permWait
	}
	setCancelWait := func(ch chan struct{}) {
		mu.Lock()
		cancelWait = ch
		mu.Unlock()
	}
	getCancelWait := func() chan struct{} {
		mu.Lock()
		defer mu.Unlock()
		return cancelWait
	}

	type promptText struct {
		SessionID string `json:"sessionId"`
		Prompt    []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"prompt"`
	}
	handlePrompt := func(id json.RawMessage, params json.RawMessage) {
		var p promptText
		_ = json.Unmarshal(params, &p)
		var text strings.Builder
		for _, block := range p.Prompt {
			text.WriteString(block.Text)
		}
		msg := text.String()
		sid := p.SessionID
		if sid == "" {
			mu.Lock()
			sid = sessionID
			mu.Unlock()
		}
		trace(fakeTraceEvent{Event: "prompt", Detail: msg})
		cancelCh := make(chan struct{}, 1)
		setCancelWait(cancelCh)
		go func() {
			switch scenario {
			case "prompt-error":
				respondErr(id, -32603, "turn failed: no API key")
				return
			case "die-mid-turn":
				os.Exit(1)
			case "cancel":
				select {
				case <-cancelCh:
					respond(id, map[string]any{"stopReason": "cancelled"})
				case <-time.After(20 * time.Second):
					respond(id, map[string]any{"stopReason": "end_turn"})
				}
				return
			}
			if strings.Contains(msg, "permission") {
				rawInput := map[string]any{"command": "ls -la"}
				if scenario == "permission-multiline" {
					rawInput = map[string]any{"command": "go test ./...\nrm -rf ../other-repo"}
				}
				notifyUpdate(sid, map[string]any{
					"sessionUpdate": "tool_call",
					"toolCallId":    "call_1",
					"title":         "bash",
					"kind":          "other",
					"status":        "in_progress",
					"rawInput":      rawInput,
				})
				wait := make(chan any, 1)
				setPermWait(wait)
				write(map[string]any{
					"jsonrpc": "2.0", "id": 900, "method": "session/request_permission",
					"params": map[string]any{
						"sessionId": sid,
						"toolCall":  map[string]any{"toolCallId": "call_1"},
						"options": []map[string]any{
							{"optionId": "allow-once", "name": "Allow once", "kind": "allow_once"},
							{"optionId": "reject-once", "name": "Reject", "kind": "reject_once"},
						},
					},
				})
				var outcome any
				select {
				case outcome = <-wait:
				case <-time.After(20 * time.Second):
					respondErr(id, -32603, "permission timed out")
					return
				}
				setPermWait(nil)
				allowed := false
				if m, ok := outcome.(map[string]any); ok {
					if o, ok := m["outcome"].(map[string]any); ok {
						allowed = o["outcome"] == "selected" && o["optionId"] == "allow-once"
					}
				}
				trace(fakeTraceEvent{Event: "permission-outcome", Detail: fmt.Sprintf("%v", outcome)})
				notifyUpdate(sid, map[string]any{
					"sessionUpdate": "tool_call_update",
					"toolCallId":    "call_1",
					"status":        "completed",
					"content": []map[string]any{{
						"type": "content", "content": map[string]any{"type": "text", "text": "ok"},
					}},
				})
				answer := "Done: rejected."
				if allowed {
					answer = "Done: allowed."
				}
				notifyUpdate(sid, map[string]any{
					"sessionUpdate": "agent_message_chunk", "messageId": "msg_2",
					"content": map[string]any{"type": "text", "text": answer},
				})
				notifyUpdate(sid, map[string]any{"sessionUpdate": "usage_update", "used": 2000, "size": 1000000})
				respond(id, map[string]any{"stopReason": "end_turn"})
				return
			}
			notifyUpdate(sid, map[string]any{
				"sessionUpdate": "agent_thought_chunk", "messageId": "msg_1",
				"content": map[string]any{"type": "text", "text": "thinking about it"},
			})
			notifyUpdate(sid, map[string]any{
				"sessionUpdate": "agent_message_chunk", "messageId": "msg_1",
				"content": map[string]any{"type": "text", "text": "Pong "},
			})
			notifyUpdate(sid, map[string]any{
				"sessionUpdate": "agent_message_chunk", "messageId": "msg_1",
				"content": map[string]any{"type": "text", "text": "from fake."},
			})
			notifyUpdate(sid, map[string]any{"sessionUpdate": "usage_update", "used": 1234, "size": 1000000})
			respond(id, map[string]any{"stopReason": "end_turn"})
		}()
	}

	r := bufio.NewReaderSize(os.Stdin, 64*1024)
	for {
		line, err := r.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			var inc struct {
				JSONRPC string          `json:"jsonrpc"`
				ID      json.RawMessage `json:"id"`
				Method  string          `json:"method"`
				Params  json.RawMessage `json:"params"`
				Result  json.RawMessage `json:"result"`
			}
			if json.Unmarshal(trimmed, &inc) == nil {
				if inc.Method != "" {
					ev := fakeTraceEvent{Event: "method", Method: inc.Method}
					if len(inc.Params) > 0 {
						ev.Params = append(json.RawMessage(nil), inc.Params...)
					}
					trace(ev)
					switch inc.Method {
					case "initialize":
						if scenario == "fail-init" {
							respondErr(inc.ID, -32603, "fake init failed")
						} else {
							respond(inc.ID, map[string]any{
								"protocolVersion": 1,
								"agentInfo":       map[string]any{"name": "fake-dsh-acp", "version": "0.0.1"},
								"agentCapabilities": map[string]any{
									"promptCapabilities":  map[string]any{"image": false, "audio": false, "embeddedContext": false},
									"sessionCapabilities": map[string]any{"resume": map[string]any{}, "close": map[string]any{}},
								},
							})
						}
					case "session/new":
						mu.Lock()
						modelValue = dshDefaultModelValue
						mu.Unlock()
						respond(inc.ID, map[string]any{
							"sessionId":     dshTestSessionID,
							"configOptions": configOptions(dshDefaultModelValue),
						})
					case "session/resume":
						if scenario == "resume-fail" {
							respondErr(inc.ID, -32602, "session is not resumable")
						} else {
							var p struct {
								SessionID string `json:"sessionId"`
							}
							_ = json.Unmarshal(inc.Params, &p)
							mu.Lock()
							sessionID = p.SessionID
							modelValue = dshDefaultModelValue
							mu.Unlock()
							respond(inc.ID, map[string]any{"configOptions": configOptions(modelValue)})
						}
					case "session/set_config_option":
						var p struct {
							ConfigID string `json:"configId"`
							Value    string `json:"value"`
						}
						_ = json.Unmarshal(inc.Params, &p)
						mu.Lock()
						if p.ConfigID == "model" {
							modelValue = p.Value
						}
						current := modelValue
						mu.Unlock()
						respond(inc.ID, map[string]any{"configOptions": configOptions(current)})
					case "session/prompt":
						handlePrompt(append(json.RawMessage(nil), inc.ID...), inc.Params)
					case "session/close":
						respond(inc.ID, map[string]any{})
					case "session/cancel":
						if ch := getCancelWait(); ch != nil {
							select {
							case ch <- struct{}{}:
							default:
							}
						}
					default:
						if len(inc.ID) > 0 {
							respondErr(inc.ID, -32601, "method not found: "+inc.Method)
						}
					}
				} else if len(inc.ID) > 0 {
					if id, ok := rpcIDNumber(inc.ID); ok && id == 900 {
						var parsed any
						_ = json.Unmarshal(inc.Result, &parsed)
						if ch := getPermWait(); ch != nil {
							select {
							case ch <- parsed:
							default:
							}
						}
					}
				}
			}
		}
		if err != nil {
			return 0
		}
	}
}

// dshLockedBuffer is a concurrency-safe stdout/stderr capture for the CLI.
type dshLockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *dshLockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *dshLockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func waitForOutput(t *testing.T, out *dshLockedBuffer, sub string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if strings.Contains(out.String(), sub) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %q in output:\n%s", sub, out.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func waitForOutputAfter(t *testing.T, out *dshLockedBuffer, first, second string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		text := out.String()
		if i := strings.Index(text, first); i >= 0 && strings.Contains(text[i+len(first):], second) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %q after %q in output:\n%s", second, first, text)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// setupFakeDsh puts a `dsh` executable on PATH that runs our fake ACP program.
func setupFakeDsh(t *testing.T, scenario string) string {
	t.Helper()
	dir := t.TempDir()
	trace := filepath.Join(dir, "trace.jsonl")
	script := "#!/bin/sh\nexec \"$" + fakeDshTestBinEnv + "\" -test.run=^TestWorkbenchDshFakeACP$ -- \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "dsh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv(fakeDshTestBinEnv, os.Args[0])
	t.Setenv(fakeDshEnv, "1")
	t.Setenv(fakeDshScenarioEnv, scenario)
	t.Setenv(fakeDshTraceEnv, trace)
	t.Setenv("COLUMNS", "120")
	return trace
}

type dshRun struct {
	in     *io.PipeWriter
	out    *dshLockedBuffer
	errOut *dshLockedBuffer
	done   chan int
}

func startDshRun(t *testing.T, args []string) *dshRun {
	t.Helper()
	inR, inW := io.Pipe()
	r := &dshRun{in: inW, out: &dshLockedBuffer{}, errOut: &dshLockedBuffer{}, done: make(chan int, 1)}
	go func() {
		r.done <- runWorkbenchDsh(args, inR, r.out, r.errOut)
	}()
	t.Cleanup(func() { _ = inW.Close() })
	return r
}

func (r *dshRun) write(t *testing.T, s string) {
	t.Helper()
	if _, err := r.in.Write([]byte(s)); err != nil {
		t.Fatalf("write input: %v", err)
	}
}

func (r *dshRun) waitExit(t *testing.T, timeout time.Duration) int {
	t.Helper()
	select {
	case code := <-r.done:
		return code
	case <-time.After(timeout):
		t.Fatalf("CLI did not exit; output:\n%s\nstderr:\n%s", r.out.String(), r.errOut.String())
		return -1
	}
}

func readJournal(t *testing.T, path string) []dshchat.Record {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read journal: %v", err)
	}
	var recs []dshchat.Record
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec dshchat.Record
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("journal line %q: %v", line, err)
		}
		recs = append(recs, rec)
	}
	return recs
}

func recordsOfType(recs []dshchat.Record, typ string) []dshchat.Record {
	var out []dshchat.Record
	for _, rec := range recs {
		if rec.Type == typ {
			out = append(out, rec)
		}
	}
	return out
}

func readTrace(t *testing.T, path string) []fakeTraceEvent {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read trace: %v", err)
	}
	var events []fakeTraceEvent
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var ev fakeTraceEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("trace line %q: %v", line, err)
		}
		events = append(events, ev)
	}
	return events
}

func traceMethods(events []fakeTraceEvent) []string {
	var out []string
	for _, ev := range events {
		if ev.Event == "method" {
			out = append(out, ev.Method)
		}
	}
	return out
}

func TestWorkbenchDshFlagErrors(t *testing.T) {
	cwd := t.TempDir()
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"missing journal", []string{"--cwd", cwd}, "--journal is required"},
		{"missing cwd", []string{"--journal", filepath.Join(cwd, "j.jsonl")}, "--cwd is required"},
		{"unknown flag", []string{"--cwd", cwd, "--journal", filepath.Join(cwd, "j.jsonl"), "--nope"}, "unknown flag"},
		{"positional", []string{"--cwd", cwd, "--journal", filepath.Join(cwd, "j.jsonl"), "extra"}, "unexpected argument"},
		{"no cwd value", []string{"--cwd"}, "--cwd needs a value"},
		{"help", []string{"--help"}, "--cwd <folder>"},
		{"missing folder", []string{"--cwd", filepath.Join(cwd, "does-not-exist"), "--journal", filepath.Join(cwd, "j.jsonl")}, "not a folder"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			code := runWorkbenchDsh(tc.args, strings.NewReader(""), &out, &errOut)
			if code != 2 {
				t.Fatalf("exit = %d, want 2; stderr=%s", code, errOut.String())
			}
			if !strings.Contains(errOut.String(), tc.want) {
				t.Fatalf("stderr = %q, want %q", errOut.String(), tc.want)
			}
		})
	}
}

func TestWorkbenchDshDispatchedByWorkbench(t *testing.T) {
	stderr, code := captureStderr(t, func() int { return cmdWorkbench([]string{"dsh"}) })
	if code != 2 || !strings.Contains(stderr, "--cwd is required") {
		t.Fatalf("exit = %d, stderr = %q", code, stderr)
	}
}

func TestWorkbenchDshFakeSession(t *testing.T) {
	tracePath := setupFakeDsh(t, "normal")
	cwd := t.TempDir()
	journal := filepath.Join(t.TempDir(), "journal.jsonl")
	run := startDshRun(t, []string{"--cwd", cwd, "--model", "deepseek-v4-flash", "--journal", journal})

	waitForOutput(t, run.out, "[dsh] > ", 10*time.Second)
	if got := run.out.String(); !strings.Contains(got, "[dsh] > ") {
		t.Fatalf("initial output = %q", got)
	}

	run.write(t, "hello\r")
	waitForOutput(t, run.out, "assistant> Pong from fake.", 10*time.Second)
	waitForOutputAfter(t, run.out, "assistant> Pong from fake.", "[dsh] > ", 10*time.Second)

	run.write(t, "permission please\r")
	waitForOutput(t, run.out, "[dsh] permission wait", 10*time.Second)
	waitForOutput(t, run.out, "tool> bash ls -la", 10*time.Second)
	if !strings.Contains(run.out.String(), "Permission requested: bash") ||
		!strings.Contains(run.out.String(), "  1. Allow once") ||
		!strings.Contains(run.out.String(), "  2. Reject") {
		t.Fatalf("permission block missing from output:\n%s", run.out.String())
	}

	run.write(t, "1")
	waitForOutput(t, run.out, "Answered: Allow once", 10*time.Second)
	waitForOutput(t, run.out, "assistant> Done: allowed.", 10*time.Second)
	waitForOutputAfter(t, run.out, "assistant> Done: allowed.", "[dsh] > ", 10*time.Second)

	_ = run.in.Close()
	if code := run.waitExit(t, 15*time.Second); code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%s\noutput:\n%s", code, run.errOut.String(), run.out.String())
	}

	info, err := os.Stat(journal)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("journal mode = %o, want 600", perm)
	}
	recs := readJournal(t, journal)
	sessions := recordsOfType(recs, dshchat.RecordSession)
	if len(sessions) == 0 || sessions[0].SessionID != dshTestSessionID || sessions[0].Cwd != cwd || sessions[0].Model != "deepseek-v4-flash" || sessions[0].Resume {
		t.Fatalf("session record = %+v", sessions)
	}
	users := recordsOfType(recs, dshchat.RecordUser)
	if len(users) != 2 || users[0].Text != "hello" || users[1].Text != "permission please" {
		t.Fatalf("user records = %+v", users)
	}
	assistants := recordsOfType(recs, dshchat.RecordAssistant)
	if len(assistants) != 2 || assistants[0].Text != "Pong from fake." || assistants[1].Text != "Done: allowed." {
		t.Fatalf("assistant records = %+v", assistants)
	}
	if assistants[0].ID != "msg_1" || assistants[0].Model != "deepseek-v4-flash" {
		t.Fatalf("first assistant = %+v", assistants[0])
	}
	thinking := recordsOfType(recs, dshchat.RecordThinking)
	if len(thinking) != 1 || thinking[0].Text != "thinking about it" || thinking[0].ID != "msg_1" {
		t.Fatalf("thinking records = %+v", thinking)
	}
	if thinking[0].ID != assistants[0].ID {
		t.Fatalf("thinking id = %q, want the ACP message id %q", thinking[0].ID, assistants[0].ID)
	}
	toolCalls := recordsOfType(recs, dshchat.RecordToolCall)
	if len(toolCalls) != 1 || toolCalls[0].ID != "call_1" || toolCalls[0].Name != "bash" || !strings.Contains(string(toolCalls[0].Input), "ls -la") {
		t.Fatalf("tool calls = %+v", toolCalls)
	}
	toolResults := recordsOfType(recs, dshchat.RecordToolResult)
	if len(toolResults) != 1 || toolResults[0].ID != "call_1" || toolResults[0].Status != "completed" || toolResults[0].Text != "ok" {
		t.Fatalf("tool results = %+v", toolResults)
	}
	asks := recordsOfType(recs, dshchat.RecordAsk)
	if len(asks) != 1 || asks[0].Kind != "permission" || asks[0].Title != "bash" || asks[0].Body != "ls -la" {
		t.Fatalf("asks = %+v", asks)
	}
	if len(asks[0].Options) != 2 || asks[0].Options[0].Key != "1" || asks[0].Options[0].OptionID != "allow-once" || asks[0].Options[1].OptionID != "reject-once" {
		t.Fatalf("ask options = %+v", asks[0].Options)
	}
	answers := recordsOfType(recs, dshchat.RecordAnswer)
	if len(answers) != 1 || answers[0].AskID != asks[0].AskID || answers[0].Option != "allow-once" || answers[0].Key != "1" || answers[0].Label != "Allow once" {
		t.Fatalf("answers = %+v", answers)
	}
	usages := recordsOfType(recs, dshchat.RecordUsage)
	if len(usages) != 2 || usages[0].Used != 1234 || usages[0].Size != 1000000 || usages[1].Used != 2000 {
		t.Fatalf("usage records = %+v", usages)
	}
	turnEnds := recordsOfType(recs, dshchat.RecordTurnEnd)
	if len(turnEnds) != 2 || turnEnds[0].StopReason != "end_turn" || turnEnds[1].StopReason != "end_turn" {
		t.Fatalf("turn end records = %+v", turnEnds)
	}

	// Writing the journal lets the chat reader show the same conversation.
	tr := dshchat.Open(journal, cwd)
	if _, _, err := tr.Poll(); err != nil {
		t.Fatal(err)
	}
	items, _ := tr.Snapshot(50)
	if len(items) < 6 {
		t.Fatalf("reader items = %+v", items)
	}
	foundTool := false
	for _, it := range items {
		if it.Kind == "tool" && it.Status == "done" && it.Result != nil && it.Result.Text == "ok" {
			foundTool = true
		}
	}
	if !foundTool {
		t.Fatalf("reader items missing finished tool: %+v", items)
	}

	events := readTrace(t, tracePath)
	start := events[0]
	if start.Event != "start" || start.Cwd != cwd || len(start.Args) != 2 || start.Args[0] != "--profile" || start.Args[1] != "acp" {
		t.Fatalf("fake start trace = %+v", start)
	}
	methods := traceMethods(events)
	for _, want := range []string{"initialize", "session/new", "session/set_config_option", "session/prompt", "session/close"} {
		found := false
		for _, m := range methods {
			if m == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("trace methods = %v, missing %s", methods, want)
		}
	}
	if !strings.Contains(strings.Join(methods, ","), "session/set_config_option") {
		t.Fatalf("model was not set: %v", methods)
	}
	foundConfig := false
	for _, ev := range events {
		if ev.Event == "method" && ev.Method == "session/set_config_option" && strings.Contains(string(ev.Params), "deepseek-v4-flash") {
			foundConfig = true
		}
	}
	if !foundConfig {
		t.Fatal("set_config_option did not send the matched model value")
	}
}

func TestWorkbenchDshFakeResumeAndFallback(t *testing.T) {
	t.Run("resume succeeds", func(t *testing.T) {
		tracePath := setupFakeDsh(t, "normal")
		cwd := t.TempDir()
		journal := filepath.Join(t.TempDir(), "journal.jsonl")
		run := startDshRun(t, []string{
			"--cwd", cwd, "--resume", dshResumeSessionID, "--model", "deepseek-v4-pro", "--journal", journal,
		})
		waitForOutput(t, run.out, "[dsh] > ", 10*time.Second)
		_ = run.in.Close()
		if code := run.waitExit(t, 15*time.Second); code != 0 {
			t.Fatalf("exit = %d, want 0; stderr=%s", code, run.errOut.String())
		}
		recs := readJournal(t, journal)
		sessions := recordsOfType(recs, dshchat.RecordSession)
		if len(sessions) == 0 || sessions[0].SessionID != dshResumeSessionID || !sessions[0].Resume || sessions[0].Model != "deepseek-v4-pro" {
			t.Fatalf("session record = %+v", sessions)
		}
		methods := traceMethods(readTrace(t, tracePath))
		for _, m := range methods {
			if m == "session/new" {
				t.Fatalf("resume succeeded but session/new was called: %v", methods)
			}
		}
		foundResume := false
		for _, m := range methods {
			if m == "session/resume" {
				foundResume = true
			}
		}
		if !foundResume {
			t.Fatalf("session/resume missing from trace %v", methods)
		}
	})

	t.Run("resume falls back to new", func(t *testing.T) {
		tracePath := setupFakeDsh(t, "resume-fail")
		cwd := t.TempDir()
		journal := filepath.Join(t.TempDir(), "journal.jsonl")
		run := startDshRun(t, []string{"--cwd", cwd, "--resume", dshResumeSessionID, "--journal", journal})
		waitForOutput(t, run.out, "[dsh] > ", 10*time.Second)
		if !strings.Contains(run.out.String(), "could not resume") {
			t.Fatalf("output = %q, want a resume notice", run.out.String())
		}
		_ = run.in.Close()
		if code := run.waitExit(t, 15*time.Second); code != 0 {
			t.Fatalf("exit = %d, want 0; stderr=%s", code, run.errOut.String())
		}
		sessions := recordsOfType(readJournal(t, journal), dshchat.RecordSession)
		if len(sessions) == 0 || sessions[0].Resume || sessions[0].SessionID != dshTestSessionID {
			t.Fatalf("session record = %+v", sessions)
		}
		methods := traceMethods(readTrace(t, tracePath))
		joined := strings.Join(methods, ",")
		if !strings.Contains(joined, "session/resume") || !strings.Contains(joined, "session/new") {
			t.Fatalf("trace methods = %v, want resume then new", methods)
		}
	})
}

func TestWorkbenchDshFakeBracketedPaste(t *testing.T) {
	setupFakeDsh(t, "normal")
	cwd := t.TempDir()
	journal := filepath.Join(t.TempDir(), "journal.jsonl")
	run := startDshRun(t, []string{"--cwd", cwd, "--journal", journal})
	waitForOutput(t, run.out, "[dsh] > ", 10*time.Second)

	run.write(t, "\x15\x1b[200~line one\nline two\x1b[201~\r")
	waitForOutput(t, run.out, "assistant> Pong from fake.", 10*time.Second)
	_ = run.in.Close()
	if code := run.waitExit(t, 15*time.Second); code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%s", code, run.errOut.String())
	}
	users := recordsOfType(readJournal(t, journal), dshchat.RecordUser)
	if len(users) != 1 || users[0].Text != "line one\nline two" {
		t.Fatalf("user records = %+v", users)
	}
	if !strings.Contains(run.out.String(), "you> line one") {
		t.Fatalf("output = %q", run.out.String())
	}
}

func TestWorkbenchDshFakeCancel(t *testing.T) {
	setupFakeDsh(t, "cancel")
	cwd := t.TempDir()
	journal := filepath.Join(t.TempDir(), "journal.jsonl")
	run := startDshRun(t, []string{"--cwd", cwd, "--journal", journal})
	waitForOutput(t, run.out, "[dsh] > ", 10*time.Second)
	run.write(t, "long task\r")
	waitForOutput(t, run.out, "[dsh] working", 10*time.Second)
	time.Sleep(50 * time.Millisecond)
	run.write(t, "\x03")
	waitForOutput(t, run.out, "cancelled", 10*time.Second)
	waitForOutputAfter(t, run.out, "cancelled", "[dsh] > ", 10*time.Second)
	_ = run.in.Close()
	if code := run.waitExit(t, 15*time.Second); code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%s", code, run.errOut.String())
	}
	turnEnds := recordsOfType(readJournal(t, journal), dshchat.RecordTurnEnd)
	if len(turnEnds) != 1 || turnEnds[0].StopReason != "cancelled" {
		t.Fatalf("turn ends = %+v", turnEnds)
	}
}

func TestWorkbenchDshFakePromptError(t *testing.T) {
	setupFakeDsh(t, "prompt-error")
	cwd := t.TempDir()
	journal := filepath.Join(t.TempDir(), "journal.jsonl")
	run := startDshRun(t, []string{"--cwd", cwd, "--journal", journal})
	waitForOutput(t, run.out, "[dsh] > ", 10*time.Second)
	run.write(t, "fail\r")
	waitForOutput(t, run.out, "error: turn failed: no API key", 10*time.Second)
	waitForOutputAfter(t, run.out, "error: turn failed: no API key", "[dsh] > ", 10*time.Second)
	_ = run.in.Close()
	if code := run.waitExit(t, 15*time.Second); code != 0 {
		t.Fatalf("exit = %d, want 0 after a failed turn; stderr=%s", code, run.errOut.String())
	}
	turnEnds := recordsOfType(readJournal(t, journal), dshchat.RecordTurnEnd)
	if len(turnEnds) != 1 || turnEnds[0].StopReason != "error" || !strings.Contains(turnEnds[0].Error, "no API key") {
		t.Fatalf("turn ends = %+v", turnEnds)
	}
}

func TestWorkbenchDshFakeFailures(t *testing.T) {
	t.Run("not installed", func(t *testing.T) {
		empty := t.TempDir()
		t.Setenv("PATH", empty)
		cwd := t.TempDir()
		journal := filepath.Join(t.TempDir(), "journal.jsonl")
		var out, errOut bytes.Buffer
		code := runWorkbenchDsh([]string{"--cwd", cwd, "--journal", journal}, strings.NewReader(""), &out, &errOut)
		if code != 1 {
			t.Fatalf("exit = %d, want 1", code)
		}
		if !strings.Contains(errOut.String(), "not installed") {
			t.Fatalf("stderr = %q", errOut.String())
		}
	})

	t.Run("init error", func(t *testing.T) {
		setupFakeDsh(t, "fail-init")
		cwd := t.TempDir()
		journal := filepath.Join(t.TempDir(), "journal.jsonl")
		var out, errOut bytes.Buffer
		code := runWorkbenchDsh([]string{"--cwd", cwd, "--journal", journal}, strings.NewReader(""), &out, &errOut)
		if code != 1 {
			t.Fatalf("exit = %d, want 1; stderr=%s", code, errOut.String())
		}
		if !strings.Contains(errOut.String(), "did not initialize") {
			t.Fatalf("stderr = %q", errOut.String())
		}
	})

	t.Run("process exits 1 at start", func(t *testing.T) {
		setupFakeDsh(t, "exit1")
		cwd := t.TempDir()
		journal := filepath.Join(t.TempDir(), "journal.jsonl")
		var out, errOut bytes.Buffer
		code := runWorkbenchDsh([]string{"--cwd", cwd, "--journal", journal}, strings.NewReader(""), &out, &errOut)
		if code != 1 {
			t.Fatalf("exit = %d, want 1; stderr=%s", code, errOut.String())
		}
		if !strings.Contains(errOut.String(), "start failure") {
			t.Fatalf("stderr = %q, want dsh stderr tail", errOut.String())
		}
	})

	t.Run("dies mid turn", func(t *testing.T) {
		setupFakeDsh(t, "die-mid-turn")
		cwd := t.TempDir()
		journal := filepath.Join(t.TempDir(), "journal.jsonl")
		run := startDshRun(t, []string{"--cwd", cwd, "--journal", journal})
		waitForOutput(t, run.out, "[dsh] > ", 10*time.Second)
		run.write(t, "die\r")
		if code := run.waitExit(t, 15*time.Second); code != 1 {
			t.Fatalf("exit = %d, want 1; output:\n%s", code, run.out.String())
		}
	})

	t.Run("unknown model", func(t *testing.T) {
		setupFakeDsh(t, "normal")
		cwd := t.TempDir()
		journal := filepath.Join(t.TempDir(), "journal.jsonl")
		var out, errOut bytes.Buffer
		code := runWorkbenchDsh([]string{"--cwd", cwd, "--model", "nope", "--journal", journal}, strings.NewReader(""), &out, &errOut)
		if code != 1 {
			t.Fatalf("exit = %d, want 1; stderr=%s", code, errOut.String())
		}
		if !strings.Contains(errOut.String(), "no model") {
			t.Fatalf("stderr = %q", errOut.String())
		}
	})
}

// TestWorkbenchDshRealSession runs one real `dsh --profile acp` session under
// a temporary DSH_HOME. It skips when dsh is not installed; with
// DEEPSEEK_API_KEY in the environment it also sends one prompt.
func TestWorkbenchDshRealSession(t *testing.T) {
	if _, err := exec.LookPath("dsh"); err != nil {
		t.Skip("dsh is not installed")
	}
	dshHome := t.TempDir()
	t.Setenv("DSH_HOME", dshHome)
	work := t.TempDir()
	journal := filepath.Join(t.TempDir(), "real-journal.jsonl")
	run := startDshRun(t, []string{"--cwd", work, "--journal", journal})

	waitForOutput(t, run.out, "[dsh] > ", 90*time.Second)
	recs := readJournal(t, journal)
	sessions := recordsOfType(recs, dshchat.RecordSession)
	if len(sessions) == 0 || !dshchat.ValidID(sessions[0].SessionID) || sessions[0].Cwd != work {
		t.Fatalf("session record = %+v", sessions)
	}
	if info, err := os.Stat(journal); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("journal stat = %v, err=%v", info, err)
	}
	if _, err := os.Stat(dshHome); err != nil {
		t.Fatalf("temporary DSH_HOME missing: %v", err)
	}

	if strings.TrimSpace(os.Getenv("DEEPSEEK_API_KEY")) != "" {
		run.write(t, "Reply with the single word pong. Do not use any tools.\r")
		waitForOutput(t, run.out, "[dsh] working", 30*time.Second)
		deadline := time.Now().Add(120 * time.Second)
		for {
			recs = readJournal(t, journal)
			if len(recordsOfType(recs, dshchat.RecordAssistant)) > 0 && len(recordsOfType(recs, dshchat.RecordTurnEnd)) > 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for the real dsh reply; output:\n%s", run.out.String())
			}
			time.Sleep(100 * time.Millisecond)
		}
		assistants := recordsOfType(recs, dshchat.RecordAssistant)
		if !strings.Contains(strings.ToLower(assistants[0].Text), "pong") {
			t.Fatalf("real assistant reply = %q, want pong", assistants[0].Text)
		}
		turnEnds := recordsOfType(recs, dshchat.RecordTurnEnd)
		if turnEnds[0].StopReason != "end_turn" {
			t.Fatalf("real turn_end = %+v", turnEnds[0])
		}
	} else {
		t.Log("DEEPSEEK_API_KEY is unset; skipping the real prompt, session start and close still verified")
	}

	_ = run.in.Close()
	if code := run.waitExit(t, 30*time.Second); code != 0 {
		t.Fatalf("exit = %d, want 0; stderr:%s\noutput:\n%s", code, run.errOut.String(), run.out.String())
	}
}

func TestDshToolInputSummaryKeepsMultiLine(t *testing.T) {
	raw := json.RawMessage(`{"command":"go test ./...\nrm -rf ../other-repo"}`)
	want := "go test ./...\nrm -rf ../other-repo"
	if got := dshToolInputSummary(raw); got != want {
		t.Fatalf("dshToolInputSummary = %q, want %q", got, want)
	}
	ask := &dshAsk{
		askID: "ask_1", title: "bash", body: dshToolInputSummary(raw),
		options: []dshchat.AskOption{
			{Key: "1", OptionID: "allow-once", Label: "Allow once"},
			{Key: "2", OptionID: "reject-once", Label: "Reject"},
		},
	}
	lines := strings.Split(dshAskBlock(ask), "\n")
	lines = append(lines, "[dsh] permission wait")
	screen := dshchat.ParseScreen(lines)
	if screen.Command != want || screen.CutOff {
		t.Fatalf("parsed dsh command = %q cut=%v, want %q", screen.Command, screen.CutOff, want)
	}
	long := dshToolInputSummary(json.RawMessage(`{"command":"` + strings.Repeat("a b ", 60) + `"}`))
	if !strings.HasSuffix(long, "…") {
		t.Fatalf("long summary = %q, want a cut-off ellipsis", long)
	}
}

func TestWorkbenchDshFakeMultiLinePermission(t *testing.T) {
	setupFakeDsh(t, "permission-multiline")
	cwd := t.TempDir()
	journal := filepath.Join(t.TempDir(), "journal.jsonl")
	run := startDshRun(t, []string{"--cwd", cwd, "--journal", journal})
	waitForOutput(t, run.out, "[dsh] > ", 10*time.Second)
	run.write(t, "permission please\r")
	waitForOutput(t, run.out, "[dsh] permission wait", 10*time.Second)
	wantBlock := "input: go test ./... ⏎ rm -rf ../other-repo"
	if !strings.Contains(run.out.String(), wantBlock) {
		t.Fatalf("output = %q, want the full multi-line input %q", run.out.String(), wantBlock)
	}
	asks := recordsOfType(readJournal(t, journal), dshchat.RecordAsk)
	wantBody := "go test ./...\nrm -rf ../other-repo"
	if len(asks) != 1 || asks[0].Body != wantBody {
		t.Fatalf("asks = %+v, want body %q", asks, wantBody)
	}
	run.write(t, "2")
	waitForOutput(t, run.out, "Done: rejected.", 10*time.Second)
	_ = run.in.Close()
	if code := run.waitExit(t, 15*time.Second); code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%s\noutput:\n%s", code, run.errOut.String(), run.out.String())
	}
}
