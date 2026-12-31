package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/ridhomujizat/lana-harness/internal/workbench/dshchat"
)

// Tunables of `lana workbench dsh` (API-WBA-010). They are package vars so
// tests can shorten them.
var (
	workbenchDshInitTimeout = 60 * time.Second
	workbenchDshCallTimeout = 30 * time.Second
	workbenchDshCloseCall   = 2 * time.Second
	workbenchDshCloseWait   = 5 * time.Second
)

// workbenchDshOptions is the parsed command line of `lana workbench dsh`.
type workbenchDshOptions struct {
	cwd     string
	model   string
	resume  string
	journal string
}

// cmdWorkbenchDsh runs `lana workbench dsh --cwd <folder> [--model <id>]
// [--resume <session>] --journal <file>` (API-WBA-010): it runs dsh's ACP
// profile as a child, draws the conversation in the simple terminal and
// writes one JSON line per message, tool step, ask and answer to the journal.
func cmdWorkbenchDsh(args []string) int {
	return runWorkbenchDsh(args, os.Stdin, os.Stdout, os.Stderr)
}

// workbenchDshHelpReason is the parse result of -h/--help: print the usage
// line without an error and return 2.
const workbenchDshHelpReason = "help"

// runWorkbenchDsh is cmdWorkbenchDsh with its streams passed in, so tests can
// drive the command without replacing the process's stdio.
func runWorkbenchDsh(args []string, in io.Reader, out, errOut io.Writer) int {
	opts, reason := parseWorkbenchDshArgs(args)
	if reason != "" {
		if reason != workbenchDshHelpReason {
			_, _ = fmt.Fprintf(errOut, "error: %s\n", reason)
		}
		_, _ = fmt.Fprintln(errOut, workbenchDshUsageLine())
		return 2
	}
	journal, err := dshchat.OpenJournal(opts.journal)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "dsh: %v\n", err)
		return 1
	}
	defer func() { _ = journal.Close() }()

	if f, ok := in.(*os.File); ok && term.IsTerminal(f.Fd()) {
		if state, err := term.MakeRaw(f.Fd()); err == nil {
			defer func() { _ = term.Restore(f.Fd(), state) }()
		}
	}

	cli := &dshCLI{
		opts:       opts,
		journal:    journal,
		in:         in,
		errOut:     errOut,
		ui:         newDshTerminal(out, dshTerminalCols(out)),
		msgIndex:   map[string]*dshPendingMessage{},
		toolTitles: map[string]string{},
		toolInputs: map[string]string{},
	}
	if err := cli.startChild(); err != nil {
		_, _ = fmt.Fprintf(errOut, "dsh: %v\n", err)
		return 1
	}
	if err := cli.handshake(); err != nil {
		cli.killChild()
		_, _ = cli.waitExit(workbenchDshCloseWait)
		if tail := cli.tail.String(); tail != "" {
			_, _ = fmt.Fprintln(errOut, tail)
		}
		_, _ = fmt.Fprintf(errOut, "dsh: %v\n", err)
		return 1
	}
	cli.initialized = true
	cli.ui.SetLive(cli.liveLine())
	return cli.loop()
}

// parseWorkbenchDshArgs reads the command line of `lana workbench dsh`. A bad
// command line returns a reason and exit 2 (API-WBA-010).
func parseWorkbenchDshArgs(args []string) (workbenchDshOptions, string) {
	var opts workbenchDshOptions
	set := func(name, value string) string {
		switch name {
		case "--cwd":
			opts.cwd = value
		case "--model":
			opts.model = value
		case "--resume":
			opts.resume = value
		case "--journal":
			opts.journal = value
		}
		return ""
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-h" || arg == "--help":
			return opts, workbenchDshHelpReason
		case arg == "--cwd" || arg == "--model" || arg == "--resume" || arg == "--journal":
			if i+1 >= len(args) {
				return opts, arg + " needs a value"
			}
			i++
			if reason := set(arg, args[i]); reason != "" {
				return opts, reason
			}
		case strings.HasPrefix(arg, "--cwd="), strings.HasPrefix(arg, "--model="),
			strings.HasPrefix(arg, "--resume="), strings.HasPrefix(arg, "--journal="):
			name, value, _ := strings.Cut(arg, "=")
			if reason := set(name, value); reason != "" {
				return opts, reason
			}
		default:
			if strings.HasPrefix(arg, "-") && arg != "-" {
				return opts, "unknown flag " + arg
			}
			return opts, "unexpected argument " + arg
		}
	}
	if strings.TrimSpace(opts.cwd) == "" {
		return opts, "--cwd is required"
	}
	if strings.TrimSpace(opts.journal) == "" {
		return opts, "--journal is required"
	}
	abs, err := filepath.Abs(opts.cwd)
	if err != nil {
		return opts, "invalid --cwd: " + err.Error()
	}
	st, err := os.Stat(abs)
	if err != nil || !st.IsDir() {
		return opts, "--cwd is not a folder: " + opts.cwd
	}
	opts.cwd = abs
	if strings.TrimSpace(opts.resume) == "" {
		opts.resume = ""
	}
	if strings.TrimSpace(opts.model) == "" {
		opts.model = ""
	}
	return opts, ""
}

// workbenchDshUsageLine is the signature line printed for a bad command line
// or help (API-WBA-010).
func workbenchDshUsageLine() string {
	return "error: use lana workbench dsh --cwd <folder> [--model <id>] [--resume <session>] --journal <file>"
}

// ACP configuration option shapes returned by session/new and session/resume
// and changed by session/set_config_option. dsh's model option carries opaque
// values (a JSON array of provider and model id) grouped per provider.
type dshConfigOption struct {
	ID           string           `json:"id"`
	Name         string           `json:"name"`
	CurrentValue string           `json:"currentValue"`
	Options      []dshConfigValue `json:"options"`
}

type dshConfigValue struct {
	Value   string           `json:"value"`
	Name    string           `json:"name"`
	Options []dshConfigValue `json:"options"`
	Group   string           `json:"group"`
}

// modelOption returns the model configuration option, or nil.
func modelOption(options []dshConfigOption) *dshConfigOption {
	for i := range options {
		if options[i].ID == "model" {
			return &options[i]
		}
	}
	return nil
}

// flattenConfigValues collects the leaf choices of an option, descending into
// provider groups.
func flattenConfigValues(values []dshConfigValue, out *[]dshConfigValue) {
	for _, v := range values {
		if len(v.Options) > 0 {
			flattenConfigValues(v.Options, out)
			continue
		}
		if v.Value != "" {
			*out = append(*out, v)
		}
	}
}

// opaqueModels decodes dsh's opaque model value, a JSON array
// [provider, model], into its parts.
func opaqueModels(value string) []string {
	value = strings.TrimSpace(value)
	if !strings.HasPrefix(value, "[") {
		return nil
	}
	var parts []string
	if json.Unmarshal([]byte(value), &parts) != nil {
		return nil
	}
	return parts
}

// modelFromOpaque returns the model id of an opaque model value.
func modelFromOpaque(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if parts := opaqueModels(value); len(parts) >= 2 {
		return parts[len(parts)-1]
	}
	return value
}

// findModelChoice finds the opaque value of --model among the option's
// choices: exact value, display name, model id, or provider/model.
func findModelChoice(options []dshConfigOption, want string) (value, name string, ok bool) {
	opt := modelOption(options)
	if opt == nil {
		return "", "", false
	}
	want = strings.TrimSpace(want)
	if opt.CurrentValue == want {
		return want, want, true
	}
	var leaves []dshConfigValue
	flattenConfigValues(opt.Options, &leaves)
	for _, v := range leaves {
		if v.Value == want || v.Name == want {
			return v.Value, v.Name, true
		}
	}
	for _, v := range leaves {
		if strings.EqualFold(v.Name, want) {
			return v.Value, v.Name, true
		}
		if parts := opaqueModels(v.Value); len(parts) >= 2 {
			if parts[len(parts)-1] == want || strings.EqualFold(parts[len(parts)-1], want) ||
				parts[0]+"/"+parts[len(parts)-1] == want {
				return v.Value, v.Name, true
			}
		}
	}
	if parts := opaqueModels(opt.CurrentValue); len(parts) >= 2 {
		if parts[len(parts)-1] == want || parts[0]+"/"+parts[len(parts)-1] == want {
			return opt.CurrentValue, modelFromOpaque(opt.CurrentValue), true
		}
	}
	return "", "", false
}

// currentModelName returns the model id the options currently select, falling
// back to fallback.
func currentModelName(options []dshConfigOption, fallback string) string {
	if opt := modelOption(options); opt != nil {
		if name := modelFromOpaque(opt.CurrentValue); name != "" {
			return name
		}
	}
	return fallback
}

// dshACP is the JSON-RPC client over dsh's stdio ACP stream.
type dshACP struct {
	in      io.WriteCloser
	out     io.Reader
	writeMu sync.Mutex

	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan rpcAnswer
	readErr error

	events   chan rpcMessage
	stop     chan struct{}
	stopOnce sync.Once
}

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc,omitempty"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcAnswer struct {
	result json.RawMessage
	err    error
}

func newDshACP(in io.WriteCloser, out io.Reader) *dshACP {
	c := &dshACP{
		in:      in,
		out:     out,
		pending: map[int64]chan rpcAnswer{},
		events:  make(chan rpcMessage, 1024),
		stop:    make(chan struct{}),
	}
	go c.readLoop()
	return c
}

// readLoop reads one JSON-RPC message per line from dsh's stdout and routes
// responses to their waiters and notifications/requests to the event loop.
func (c *dshACP) readLoop() {
	defer close(c.events)
	br := bufio.NewReaderSize(c.out, 64*1024)
	for {
		line, err := br.ReadBytes('\n')
		if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
			var msg rpcMessage
			if json.Unmarshal(trimmed, &msg) == nil {
				c.dispatch(msg)
			}
		}
		if err != nil {
			c.failPending(err)
			return
		}
	}
}

// dispatch hands an agent notification or request to the event loop and a
// response to its pending call.
func (c *dshACP) dispatch(msg rpcMessage) {
	if msg.Method != "" {
		select {
		case c.events <- msg:
		case <-c.stop:
		}
		return
	}
	if len(msg.ID) == 0 {
		return
	}
	id, ok := rpcIDNumber(msg.ID)
	if !ok {
		return
	}
	c.mu.Lock()
	ch := c.pending[id]
	delete(c.pending, id)
	c.mu.Unlock()
	if ch == nil {
		return
	}
	ans := rpcAnswer{result: msg.Result}
	if msg.Error != nil {
		text := strings.TrimSpace(msg.Error.Message)
		if text == "" {
			text = fmt.Sprintf("error %d", msg.Error.Code)
		}
		ans.err = errors.New(text)
	}
	select {
	case ch <- ans:
	default:
	}
}

// failPending fails every call still waiting after the stream ended.
func (c *dshACP) failPending(err error) {
	c.mu.Lock()
	c.readErr = err
	pending := c.pending
	c.pending = map[int64]chan rpcAnswer{}
	c.mu.Unlock()
	for _, ch := range pending {
		select {
		case ch <- rpcAnswer{err: fmt.Errorf("dsh connection closed")}:
		default:
		}
	}
}

// writeMessage writes one JSON line to dsh's stdin.
func (c *dshACP) writeMessage(v any) error {
	line, err := json.Marshal(v)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err = c.in.Write(line)
	return err
}

// begin sends a request and returns its id and answer channel.
func (c *dshACP) begin(method string, params any) (int64, chan rpcAnswer, error) {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	ch := make(chan rpcAnswer, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	msg := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		msg["params"] = params
	}
	if err := c.writeMessage(msg); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return 0, nil, err
	}
	return id, ch, nil
}

// call sends a request and waits up to timeout for its response.
func (c *dshACP) call(timeout time.Duration, method string, params any) (json.RawMessage, error) {
	id, ch, err := c.begin(method, params)
	if err != nil {
		return nil, err
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case ans := <-ch:
		if ans.err != nil {
			return nil, ans.err
		}
		return ans.result, nil
	case <-timer.C:
		c.mu.Lock()
		if cur, ok := c.pending[id]; ok && cur == ch {
			delete(c.pending, id)
		}
		c.mu.Unlock()
		return nil, fmt.Errorf("timed out waiting for dsh to answer %s", method)
	}
}

// notify sends a notification (no response expected).
func (c *dshACP) notify(method string, params any) error {
	msg := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		msg["params"] = params
	}
	return c.writeMessage(msg)
}

// respond answers an agent request.
func (c *dshACP) respond(id int64, result any) error {
	return c.writeMessage(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

// respondError answers an agent request with a JSON-RPC error.
func (c *dshACP) respondError(id int64, code int, message string) error {
	return c.writeMessage(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": message}})
}

// closeStop unblocks the reader's event send during shutdown.
func (c *dshACP) closeStop() {
	c.stopOnce.Do(func() { close(c.stop) })
}

// rpcIDNumber reads a JSON-RPC id given as a number or a numeric string.
func rpcIDNumber(raw json.RawMessage) (int64, bool) {
	var n int64
	if json.Unmarshal(raw, &n) == nil {
		return n, true
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if v, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil {
			return v, true
		}
	}
	return 0, false
}

// dshTail keeps the last bytes dsh wrote to stderr for a failure message.
type dshTail struct {
	mu  sync.Mutex
	buf []byte
}

const dshTailMax = 4096

func (t *dshTail) add(p []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > dshTailMax {
		t.buf = append([]byte(nil), t.buf[len(t.buf)-dshTailMax:]...)
	}
}

func (t *dshTail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.buf))
}

type dshTailWriter struct{ tail *dshTail }

func (w *dshTailWriter) Write(p []byte) (int, error) {
	w.tail.add(p)
	return len(p), nil
}

// dshTerminal draws the simple terminal `lana workbench dsh` shows: the
// conversation log above a single live status line the chat view parses.
type dshTerminal struct {
	out   io.Writer
	cols  int
	live  string
	shown bool
}

func newDshTerminal(out io.Writer, cols int) *dshTerminal {
	if cols < 20 {
		cols = 20
	}
	return &dshTerminal{out: out, cols: cols}
}

func (t *dshTerminal) SetLive(line string) {
	line = cleanTerminalLine(fitRunes(line, t.cols))
	if line == t.live && t.shown {
		return
	}
	t.live = line
	t.writeLive()
}

func (t *dshTerminal) writeLive() {
	if t.live == "" {
		return
	}
	_, _ = fmt.Fprint(t.out, "\r\x1b[2K"+t.live)
	t.shown = true
}

func (t *dshTerminal) clearLive() {
	if t.shown {
		_, _ = fmt.Fprint(t.out, "\r\x1b[2K")
		t.shown = false
	}
	t.live = ""
}

// Log prints one or more conversation lines above the live status line.
func (t *dshTerminal) Log(text string) {
	if t.shown {
		_, _ = fmt.Fprint(t.out, "\r\x1b[2K")
		t.shown = false
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	for _, line := range strings.Split(text, "\n") {
		_, _ = fmt.Fprint(t.out, cleanTerminalLine(fitRunes(line, t.cols-1))+"\r\n")
	}
	t.writeLive()
}

// Finish clears the live line and prints the final status line, so the shell
// prompt lands below it.
func (t *dshTerminal) Finish(line string) {
	t.clearLive()
	_, _ = fmt.Fprint(t.out, cleanTerminalLine(fitRunes(line, t.cols-1))+"\r\n")
}

// cleanTerminalLine drops control characters so text from the coding agent or
// the owner cannot drive the terminal's escape sequences.
func cleanTerminalLine(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\t':
			b.WriteByte(' ')
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0):
			continue
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// dshTerminalCols reads the terminal width from the output terminal, else
// COLUMNS, else 80.
func dshTerminalCols(out io.Writer) int {
	if f, ok := out.(*os.File); ok && term.IsTerminal(f.Fd()) {
		if width, _, err := term.GetSize(f.Fd()); err == nil && width >= 20 {
			return width
		}
	}
	if raw := strings.TrimSpace(os.Getenv("COLUMNS")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 20 {
			return n
		}
	}
	return 80
}

// dshAsk is one permission request from dsh waiting for the user's answer.
type dshAsk struct {
	reqID   int64
	askID   string
	title   string
	body    string
	options []dshchat.AskOption
}

// dshPendingMessage accumulates streamed chunks of one assistant message or
// one thinking block until it is written to the journal as one line.
type dshPendingMessage struct {
	kind string // "assistant" or "thinking"
	id   string
	at   string
	text strings.Builder
}

// dshExit is the child's exit result.
type dshExit struct {
	code int
	err  error
}

// dshCLI is one `lana workbench dsh` run: the child, the ACP client, the
// journal and the simple terminal.
type dshCLI struct {
	opts     workbenchDshOptions
	journal  *dshchat.Journal
	in       io.Reader
	errOut   io.Writer
	ui       *dshTerminal
	tail     *dshTail
	child    *exec.Cmd
	acp      *dshACP
	exitCh   chan dshExit
	stopCh   chan struct{}
	stopOnce sync.Once

	sessionID   string
	model       string
	initialized bool

	activePrompt bool
	promptResp   chan rpcAnswer
	promptQueue  []string
	resumeNotice string

	buf  string
	esc  int
	csi  []byte
	quit bool

	// pasteMatch is how much of the bracketed paste end marker was matched
	// while inside a paste.
	pasteMatch int

	ask      *dshAsk
	askQueue []*dshAsk

	msgs     []*dshPendingMessage
	msgIndex map[string]*dshPendingMessage

	toolTitles map[string]string
	toolInputs map[string]string

	fatal error
	dirty bool
}

// Escape parser states.
const (
	escNone = iota
	escEsc
	escCSI
	escOSC
	escOSCEsc
	escPaste
)

// startChild starts `dsh --profile acp` in --cwd with its stdio pipes.
func (c *dshCLI) startChild() error {
	bin, err := exec.LookPath("dsh")
	if err != nil {
		return errors.New("dsh is not installed or not in PATH")
	}
	cmd := exec.Command(bin, "--profile", "acp")
	cmd.Dir = c.opts.cwd
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdinPipe.Close()
		return err
	}
	c.tail = &dshTail{}
	cmd.Stderr = &dshTailWriter{tail: c.tail}
	if err := cmd.Start(); err != nil {
		_ = stdinPipe.Close()
		return fmt.Errorf("start dsh: %w", err)
	}
	c.child = cmd
	c.stopCh = make(chan struct{})
	c.acp = newDshACP(stdinPipe, stdoutPipe)
	c.exitCh = make(chan dshExit, 1)
	go func() {
		waitErr := cmd.Wait()
		code := 0
		if waitErr != nil {
			var ee *exec.ExitError
			if errors.As(waitErr, &ee) {
				code = ee.ExitCode()
			} else {
				code = 1
			}
		}
		c.exitCh <- dshExit{code: code, err: waitErr}
	}()
	return nil
}

// handshake runs initialize, opens or resumes the dsh session, applies
// --model and writes the journal's session header.
func (c *dshCLI) handshake() error {
	clientVersion := strings.TrimSpace(version)
	if clientVersion == "" {
		clientVersion = "dev"
	}
	if _, err := c.acp.call(workbenchDshInitTimeout, "initialize", map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": map[string]any{},
		"clientInfo":         map[string]any{"name": "lana", "version": clientVersion},
	}); err != nil {
		return fmt.Errorf("dsh did not initialize: %w", err)
	}

	var (
		resumed bool
		create  struct {
			SessionID     string            `json:"sessionId"`
			ConfigOptions []dshConfigOption `json:"configOptions"`
		}
	)
	if c.opts.resume != "" {
		res, err := c.acp.call(workbenchDshInitTimeout, "session/resume", map[string]any{
			"sessionId":  c.opts.resume,
			"cwd":        c.opts.cwd,
			"mcpServers": []any{},
		})
		if err == nil {
			resumed = true
			c.sessionID = c.opts.resume
			_ = json.Unmarshal(res, &create)
		} else {
			c.resumeNotice = err.Error()
		}
	}
	if !resumed {
		res, err := c.acp.call(workbenchDshInitTimeout, "session/new", map[string]any{
			"cwd":        c.opts.cwd,
			"mcpServers": []any{},
		})
		if err != nil {
			return fmt.Errorf("dsh did not create a session: %w", err)
		}
		if err := json.Unmarshal(res, &create); err != nil {
			return fmt.Errorf("dsh returned an unreadable session: %w", err)
		}
		if strings.TrimSpace(create.SessionID) == "" {
			return errors.New("dsh created a session without an id")
		}
		c.sessionID = create.SessionID
	}
	options := create.ConfigOptions
	if c.opts.model != "" {
		value, _, ok := findModelChoice(options, c.opts.model)
		if !ok {
			return fmt.Errorf("dsh has no model %q", c.opts.model)
		}
		res, err := c.acp.call(workbenchDshCallTimeout, "session/set_config_option", map[string]any{
			"sessionId": c.sessionID,
			"configId":  "model",
			"value":     value,
		})
		if err != nil {
			return fmt.Errorf("dsh could not set model %q: %w", c.opts.model, err)
		}
		var setRes struct {
			ConfigOptions []dshConfigOption `json:"configOptions"`
		}
		if json.Unmarshal(res, &setRes) == nil && len(setRes.ConfigOptions) > 0 {
			options = setRes.ConfigOptions
		}
	}
	c.model = currentModelName(options, c.opts.model)
	if err := c.journal.Write(dshchat.Record{
		Type:      dshchat.RecordSession,
		SessionID: c.sessionID,
		Cwd:       c.opts.cwd,
		Model:     c.model,
		Resume:    resumed,
		At:        dshNow(),
	}); err != nil {
		return err
	}
	if c.resumeNotice != "" {
		c.ui.Log("dsh: could not resume " + c.opts.resume + "; started a new session")
	}
	return nil
}

// loop is the main event loop: ACP events, terminal input, prompt answers and
// the child's exit.
func (c *dshCLI) loop() int {
	inputCh := make(chan []byte, 16)
	go c.pumpInput(inputCh)
	eventCh := c.acp.events
	for {
		select {
		case msg, ok := <-eventCh:
			if !ok {
				eventCh = nil
				continue
			}
			c.handleEvent(msg)
		case chunk, ok := <-inputCh:
			if !ok {
				return c.shutdown()
			}
			c.handleInput(chunk)
		case ans := <-c.promptResp:
			c.drainEvents()
			c.handlePromptResult(ans)
		case ex := <-c.exitCh:
			c.drainEvents()
			return c.childExited(ex)
		}
		if c.fatal != nil {
			return c.failStop(c.fatal)
		}
		if c.quit {
			return c.shutdown()
		}
		if c.dirty {
			c.ui.SetLive(c.liveLine())
			c.dirty = false
		}
	}
}

// pumpInput reads raw stdin bytes and hands them to the event loop.
func (c *dshCLI) pumpInput(ch chan []byte) {
	defer close(ch)
	buf := make([]byte, 256)
	for {
		n, err := c.in.Read(buf)
		if n > 0 {
			chunk := append([]byte(nil), buf[:n]...)
			select {
			case ch <- chunk:
			case <-c.stopCh:
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// drainEvents processes every session/update already buffered before a
// prompt answer or exit is handled, so updates dsh sent first reach the
// journal and the screen before the turn ends.
func (c *dshCLI) drainEvents() {
	if c.acp == nil {
		return
	}
	for {
		select {
		case msg, ok := <-c.acp.events:
			if !ok {
				return
			}
			c.handleEvent(msg)
			if c.fatal != nil {
				return
			}
		default:
			return
		}
	}
}

// handleEvent handles one ACP notification or agent request.
func (c *dshCLI) handleEvent(msg rpcMessage) {
	reqID, hasReqID := rpcIDNumber(msg.ID)
	switch msg.Method {
	case "session/update":
		c.handleUpdate(msg.Params)
	case "session/request_permission":
		if !hasReqID {
			return
		}
		c.handlePermission(reqID, msg.Params)
	case "":
		return
	default:
		if hasReqID {
			_ = c.acp.respondError(reqID, -32601, "method not found: "+msg.Method)
		}
	}
}

// handleUpdate maps one session/update notification onto the journal, the
// terminal and the pending message buffers.
func (c *dshCLI) handleUpdate(raw json.RawMessage) {
	var params struct {
		SessionID string          `json:"sessionId"`
		Update    json.RawMessage `json:"update"`
	}
	if json.Unmarshal(raw, &params) != nil || len(params.Update) == 0 {
		return
	}
	var head struct {
		SessionUpdate string `json:"sessionUpdate"`
	}
	if json.Unmarshal(params.Update, &head) != nil {
		return
	}
	switch head.SessionUpdate {
	case "agent_message_chunk", "agent_thought_chunk":
		var u struct {
			MessageID string `json:"messageId"`
			Content   struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(params.Update, &u) != nil {
			return
		}
		if u.Content.Type != "" && u.Content.Type != "text" {
			return
		}
		if u.Content.Text == "" {
			return
		}
		kind := "assistant"
		if head.SessionUpdate == "agent_thought_chunk" {
			kind = "thinking"
		}
		c.addMessageChunk(kind, u.MessageID, u.Content.Text)
	case "tool_call":
		var u struct {
			ToolCallID string          `json:"toolCallId"`
			Title      string          `json:"title"`
			Kind       string          `json:"kind"`
			Status     string          `json:"status"`
			RawInput   json.RawMessage `json:"rawInput"`
		}
		if json.Unmarshal(params.Update, &u) != nil {
			return
		}
		c.flushMessages()
		name := strings.TrimSpace(u.Title)
		if name == "" {
			name = strings.TrimSpace(u.Kind)
		}
		if name == "" {
			name = "tool"
		}
		status := strings.TrimSpace(u.Status)
		if status == "" {
			status = "in_progress"
		}
		input := bytes.TrimSpace(u.RawInput)
		if len(input) == 0 || bytes.Equal(input, []byte("null")) {
			input = nil
		}
		c.toolTitles[u.ToolCallID] = name
		summary := dshToolInputSummary(input)
		c.toolInputs[u.ToolCallID] = summary
		c.jwrite(dshchat.Record{
			Type: dshchat.RecordToolCall, ID: u.ToolCallID, Name: name,
			Input: input, Status: status, At: dshNow(),
		})
		line := "tool> " + name
		if disp := sanitizeInline(summary); disp != "" {
			line += " " + disp
		}
		c.ui.Log(line)
	case "tool_call_update":
		var u struct {
			ToolCallID string          `json:"toolCallId"`
			Status     string          `json:"status"`
			Content    json.RawMessage `json:"content"`
		}
		if json.Unmarshal(params.Update, &u) != nil {
			return
		}
		c.flushMessages()
		status := strings.TrimSpace(u.Status)
		text := collectRPCContentText(u.Content)
		c.jwrite(dshchat.Record{
			Type: dshchat.RecordToolResult, ID: u.ToolCallID, Status: status,
			Text: text, At: dshNow(),
		})
		verb := "tool done>"
		if isFailedStatus(status) {
			verb = "tool failed>"
		}
		line := verb
		if first := firstLineString(strings.TrimSpace(text), 160); first != "" {
			line += " " + first
		}
		c.ui.Log(line)
	case "usage_update":
		var u struct {
			Used int64 `json:"used"`
			Size int64 `json:"size"`
		}
		if json.Unmarshal(params.Update, &u) != nil {
			return
		}
		c.flushMessages()
		c.jwrite(dshchat.Record{
			Type: dshchat.RecordUsage, Used: u.Used, Size: u.Size, At: dshNow(),
		})
	case "config_option_update":
		var u struct {
			ConfigOptions []dshConfigOption `json:"configOptions"`
		}
		if json.Unmarshal(params.Update, &u) != nil || len(u.ConfigOptions) == 0 {
			return
		}
		c.model = currentModelName(u.ConfigOptions, c.model)
		c.jwrite(dshchat.Record{
			Type: dshchat.RecordSession, SessionID: c.sessionID, Cwd: c.opts.cwd,
			Model: c.model, At: dshNow(),
		})
	}
}

func isFailedStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "failed", "error", "errored":
		return true
	}
	return false
}

// collectRPCContentText joins the text blocks of an ACP tool result content:
// either a content array of {type:"content", content:{type:"text", text:...}}
// or bare text blocks.
func collectRPCContentText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return ""
	}
	var b strings.Builder
	var walk func(any)
	walk = func(x any) {
		switch t := x.(type) {
		case map[string]any:
			if s, ok := t["text"].(string); ok {
				if b.Len() > 0 {
					b.WriteString("\n")
				}
				b.WriteString(s)
				return
			}
			for _, val := range t {
				walk(val)
			}
		case []any:
			for _, val := range t {
				walk(val)
			}
		}
	}
	walk(v)
	return strings.TrimSpace(b.String())
}

// dshToolInputSummary reads the telling argument of a tool input for the
// permission line and the tool> log line. Multi-line input is kept whole (up
// to the rune limit, ending with an ellipsis when cut) so a permission ask
// shows and classes every line of its command.
func dshToolInputSummary(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) == nil {
		for _, key := range []string{"command", "cmd", "file_path", "path", "prompt", "query", "pattern", "url", "description"} {
			if s, ok := obj[key].(string); ok && strings.TrimSpace(s) != "" {
				return fitRunes(strings.TrimSpace(s), 160)
			}
		}
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return fitRunes(strings.TrimSpace(s), 160)
	}
	return fitRunes(strings.TrimSpace(string(raw)), 160)
}

// addMessageChunk accumulates one streamed chunk of an assistant or thinking
// message. A new message of the same kind flushes the previous buffers so
// journal lines keep their order.
func (c *dshCLI) addMessageChunk(kind, id, text string) {
	key := kind + "\x00" + id
	if m, ok := c.msgIndex[key]; ok {
		m.text.WriteString(text)
		return
	}
	for _, m := range c.msgs {
		if m.kind == kind && m.id != id {
			c.flushMessages()
			break
		}
	}
	m := &dshPendingMessage{kind: kind, id: id, at: dshNow()}
	m.text.WriteString(text)
	c.msgs = append(c.msgs, m)
	c.msgIndex[key] = m
}

// flushMessages writes every buffered message to the journal in arrival
// order and draws assistant text in the terminal.
func (c *dshCLI) flushMessages() {
	if len(c.msgs) == 0 {
		return
	}
	msgs := c.msgs
	c.msgs = nil
	c.msgIndex = map[string]*dshPendingMessage{}
	for _, m := range msgs {
		text := m.text.String()
		if text == "" {
			continue
		}
		switch m.kind {
		case "assistant":
			c.jwrite(dshchat.Record{
				Type: dshchat.RecordAssistant, ID: m.id, Text: text,
				Model: c.model, At: m.at,
			})
			c.ui.Log(prefixLines("assistant> ", "           ", text))
		case "thinking":
			c.jwrite(dshchat.Record{
				Type: dshchat.RecordThinking, ID: m.id, Text: text,
				Model: c.model, At: m.at,
			})
		}
	}
}

// handlePermission turns a session/request_permission request into an ask in
// the journal and the terminal, waiting for the user's answer.
func (c *dshCLI) handlePermission(reqID int64, raw json.RawMessage) {
	var params struct {
		SessionID string `json:"sessionId"`
		ToolCall  struct {
			ToolCallID string `json:"toolCallId"`
		} `json:"toolCall"`
		Options []struct {
			OptionID string `json:"optionId"`
			Name     string `json:"name"`
			Kind     string `json:"kind"`
		} `json:"options"`
	}
	if json.Unmarshal(raw, &params) != nil {
		_ = c.acp.respondError(reqID, -32602, "invalid permission request")
		return
	}
	c.flushMessages()
	title := strings.TrimSpace(c.toolTitles[params.ToolCall.ToolCallID])
	if title == "" {
		title = "permission"
	}
	body := strings.TrimSpace(c.toolInputs[params.ToolCall.ToolCallID])
	askID := dshRandomID("ask_")
	options := make([]dshchat.AskOption, 0, len(params.Options))
	for i, opt := range params.Options {
		label := strings.TrimSpace(opt.Name)
		if label == "" {
			label = opt.OptionID
		}
		options = append(options, dshchat.AskOption{
			Key:      strconv.Itoa(i + 1),
			OptionID: opt.OptionID,
			Label:    label,
			Kind:     opt.Kind,
		})
	}
	ask := &dshAsk{reqID: reqID, askID: askID, title: title, body: body, options: options}
	c.jwrite(dshchat.Record{
		Type: dshchat.RecordAsk, AskID: askID, Kind: "permission",
		Title: title, Body: body, Options: options, At: dshNow(),
	})
	if c.ask != nil {
		c.askQueue = append(c.askQueue, ask)
		return
	}
	c.activateAsk(ask)
}

// activateAsk shows an ask's permission block and makes it the pending ask.
func (c *dshCLI) activateAsk(ask *dshAsk) {
	c.ask = ask
	c.ui.Log(dshAskBlock(ask))
	c.dirty = true
}

// dshAskBlock renders the permission block the screen parser reads.
func dshAskBlock(ask *dshAsk) string {
	lines := []string{"Permission requested: " + sanitizeInline(ask.title)}
	if body := sanitizeInline(ask.body); body != "" {
		lines = append(lines, "  input: "+body)
	}
	for _, opt := range ask.options {
		lines = append(lines, "  "+opt.Key+". "+sanitizeInline(opt.Label))
	}
	return strings.Join(lines, "\n")
}

// chooseAsk answers the current ask with opt.
func (c *dshCLI) chooseAsk(opt dshchat.AskOption) {
	ask := c.ask
	if ask == nil {
		return
	}
	c.jwrite(dshchat.Record{
		Type: dshchat.RecordAnswer, AskID: ask.askID, Option: opt.OptionID,
		Key: opt.Key, Label: opt.Label, At: dshNow(),
	})
	if err := c.acp.respond(ask.reqID, map[string]any{
		"outcome": map[string]any{"outcome": "selected", "optionId": opt.OptionID},
	}); err != nil {
		c.fatal = err
	}
	c.ui.Log("Answered: " + sanitizeInline(opt.Label))
	c.finishAsk()
}

// cancelAsk answers the current ask as cancelled.
func (c *dshCLI) cancelAsk() {
	ask := c.ask
	if ask == nil {
		return
	}
	c.jwrite(dshchat.Record{
		Type: dshchat.RecordAnswer, AskID: ask.askID, Option: "cancelled", Label: "Cancelled", At: dshNow(),
	})
	_ = c.acp.respond(ask.reqID, map[string]any{
		"outcome": map[string]any{"outcome": "cancelled"},
	})
	c.ui.Log("Answered: Cancelled")
	c.finishAsk()
}

// finishAsk clears the pending ask and activates the next queued one, if any.
func (c *dshCLI) finishAsk() {
	c.ask = nil
	if len(c.askQueue) > 0 {
		next := c.askQueue[0]
		c.askQueue = c.askQueue[1:]
		c.activateAsk(next)
		return
	}
	c.dirty = true
}

// chooseAskKind answers the current ask with the first option of kind, else
// the one whose label names it (allow once / reject).
func (c *dshCLI) chooseAskKind(kind, wantLabel string) {
	ask := c.ask
	if ask == nil {
		return
	}
	for _, opt := range ask.options {
		if strings.EqualFold(strings.TrimSpace(opt.Kind), kind) {
			c.chooseAsk(opt)
			return
		}
	}
	for _, opt := range ask.options {
		label := strings.ToLower(strings.TrimSpace(opt.Label))
		if strings.Contains(label, "always") {
			continue
		}
		if wantLabel == "allow" && (label == "allow once" || strings.HasPrefix(label, "yes")) {
			c.chooseAsk(opt)
			return
		}
		if wantLabel == "reject" && (strings.Contains(label, "reject") || strings.HasPrefix(label, "no")) {
			c.chooseAsk(opt)
			return
		}
	}
}

// handlePromptResult turns a session/prompt response into a turn_end journal
// line and the next queued prompt or the idle state.
func (c *dshCLI) handlePromptResult(ans rpcAnswer) {
	c.promptResp = nil
	c.flushMessages()
	if ans.err != nil {
		c.jwrite(dshchat.Record{
			Type: dshchat.RecordTurnEnd, ID: dshRandomID("e_"),
			StopReason: "error", Error: ans.err.Error(), At: dshNow(),
		})
		c.ui.Log("error: " + ans.err.Error())
	} else {
		var res struct {
			StopReason string `json:"stopReason"`
		}
		_ = json.Unmarshal(ans.result, &res)
		c.jwrite(dshchat.Record{
			Type: dshchat.RecordTurnEnd, ID: dshRandomID("e_"),
			StopReason: res.StopReason, At: dshNow(),
		})
		if res.StopReason == "cancelled" {
			c.ui.Log("cancelled")
		}
	}
	c.activePrompt = false
	if len(c.promptQueue) > 0 {
		next := c.promptQueue[0]
		c.promptQueue = c.promptQueue[1:]
		c.sendPrompt(next)
		return
	}
	c.dirty = true
}

// submitPrompt records the user's message and sends it to dsh, or queues it
// when a turn is already running.
func (c *dshCLI) submitPrompt(text string) {
	c.jwrite(dshchat.Record{
		Type: dshchat.RecordUser, ID: dshRandomID("u_"), Text: text, At: dshNow(),
	})
	c.ui.Log(prefixLines("you> ", "     ", text))
	if c.activePrompt {
		c.promptQueue = append(c.promptQueue, text)
		return
	}
	c.sendPrompt(text)
}

// sendPrompt starts one session/prompt request.
func (c *dshCLI) sendPrompt(text string) {
	_, ch, err := c.acp.begin("session/prompt", map[string]any{
		"sessionId": c.sessionID,
		"prompt":    []map[string]any{{"type": "text", "text": text}},
	})
	if err != nil {
		c.jwrite(dshchat.Record{
			Type: dshchat.RecordTurnEnd, ID: dshRandomID("e_"),
			StopReason: "error", Error: err.Error(), At: dshNow(),
		})
		c.fatal = err
		return
	}
	c.activePrompt = true
	c.promptResp = ch
	c.dirty = true
}

// handleInput parses one raw stdin chunk and redraws the live line once.
func (c *dshCLI) handleInput(chunk []byte) {
	c.dirty = false
	for _, b := range chunk {
		c.feedByte(b)
		if c.fatal != nil {
			return
		}
	}
	if c.dirty {
		c.ui.SetLive(c.liveLine())
		c.dirty = false
	}
}

// feedByte advances the escape-sequence state machine and dispatches ordinary
// bytes to the normal or ask handler.
func (c *dshCLI) feedByte(b byte) {
	switch c.esc {
	case escNone:
		if b == 0x1b {
			c.esc = escEsc
			return
		}
		c.handleNormalByte(b)
	case escEsc:
		switch b {
		case '[':
			c.esc = escCSI
			c.csi = c.csi[:0]
		case ']':
			c.esc = escOSC
		default:
			c.esc = escNone
		}
	case escCSI:
		if b >= 0x40 && b <= 0x7e {
			params := string(c.csi)
			if b == '~' && params == "200" {
				c.esc = escPaste
				c.pasteMatch = 0
			} else {
				c.esc = escNone
			}
			return
		}
		if b >= 0x20 && b <= 0x3f && len(c.csi) < 64 {
			c.csi = append(c.csi, b)
		}
	case escOSC:
		switch b {
		case 0x07:
			c.esc = escNone
		case 0x1b:
			c.esc = escOSCEsc
		}
	case escOSCEsc:
		if b == '\\' {
			c.esc = escNone
		} else {
			c.esc = escOSC
		}
	case escPaste:
		c.feedPasteByte(b)
	}
}

// feedPasteByte appends bracketed-paste content until the paste end marker
// "\x1b[201~" arrives. Pasted text never submits itself.
func (c *dshCLI) feedPasteByte(b byte) {
	const end = "\x1b[201~"
	if b == end[c.pasteMatch] {
		c.pasteMatch++
		if c.pasteMatch == len(end) {
			c.pasteMatch = 0
			c.esc = escNone
		}
		return
	}
	if c.pasteMatch > 0 {
		c.appendPastedBytes([]byte(end[:c.pasteMatch]))
		c.pasteMatch = 0
	}
	if b == 0x1b {
		c.pasteMatch = 1
		return
	}
	c.appendPastedBytes([]byte{b})
}

func (c *dshCLI) appendPastedBytes(p []byte) {
	if c.ask != nil {
		return
	}
	for _, b := range p {
		if b == '\r' {
			b = '\n'
		}
		switch {
		case b == '\n':
			if !strings.HasSuffix(c.buf, "\n") {
				c.buf += "\n"
			}
		case b == '\t':
			c.buf += " "
		case b < 0x20 || b == 0x7f:
		default:
			c.buf += string([]byte{b})
		}
	}
	c.dirty = true
}

// handleNormalByte handles input when no escape sequence is open.
func (c *dshCLI) handleNormalByte(b byte) {
	if c.ask != nil {
		c.handleAskByte(b)
		return
	}
	switch b {
	case 0x03: // Ctrl+C: cancel a running turn, else end normally
		if c.activePrompt {
			_ = c.acp.notify("session/cancel", map[string]any{"sessionId": c.sessionID})
			c.ui.Log("cancelling...")
			return
		}
		c.quit = true
	case 0x04: // Ctrl+D: end normally
		c.quit = true
	case 0x15: // Ctrl+U: clear the draft
		if c.buf != "" {
			c.buf = ""
			c.dirty = true
		}
	case 0x7f, 0x08: // Backspace
		if c.buf != "" {
			_, size := lastRune(c.buf)
			c.buf = c.buf[:len(c.buf)-size]
			c.dirty = true
		}
	case '\r', '\n':
		text := strings.TrimSpace(normalizeNewlines(c.buf))
		c.buf = ""
		if text == "" {
			c.dirty = true
			return
		}
		c.submitPrompt(text)
	default:
		if b >= 0x20 && b != 0x7f {
			c.buf += string([]byte{b})
			c.dirty = true
		}
	}
}

// handleAskByte handles a key while a permission ask waits: 1..9 pick an
// option, y/a allow once, n/r reject, Enter the first option, Ctrl+C cancels.
func (c *dshCLI) handleAskByte(b byte) {
	ask := c.ask
	if ask == nil {
		return
	}
	switch {
	case b == 0x03:
		c.cancelAsk()
	case b == 0x04:
		c.cancelAsk()
		c.quit = true
	case b == '\r' || b == '\n':
		if len(ask.options) > 0 {
			c.chooseAsk(ask.options[0])
		}
	case b >= '1' && b <= '9':
		idx := int(b - '1')
		if idx < len(ask.options) {
			c.chooseAsk(ask.options[idx])
		}
	case b == 'y' || b == 'Y' || b == 'a' || b == 'A':
		c.chooseAskKind("allow_once", "allow")
	case b == 'n' || b == 'N' || b == 'r' || b == 'R':
		c.chooseAskKind("reject_once", "reject")
	}
}

// childExited finishes when dsh ended on its own.
func (c *dshCLI) childExited(ex dshExit) int {
	c.flushMessages()
	if c.activePrompt {
		c.jwrite(dshchat.Record{
			Type: dshchat.RecordTurnEnd, ID: dshRandomID("e_"),
			StopReason: "error", Error: "dsh exited", At: dshNow(),
		})
		c.activePrompt = false
		c.promptResp = nil
	}
	if c.ask != nil {
		c.jwrite(dshchat.Record{
			Type: dshchat.RecordAnswer, AskID: c.ask.askID, Option: "cancelled", Label: "Cancelled", At: dshNow(),
		})
		c.ask = nil
	}
	c.ui.Finish(fmt.Sprintf("[dsh] exited %d", ex.code))
	if ex.code != 0 || !c.initialized {
		if tail := c.tail.String(); tail != "" {
			_, _ = fmt.Fprintln(c.errOut, tail)
		}
		return 1
	}
	return 0
}

// shutdown ends the CLI normally: cancel a running turn, close the session,
// close dsh's stdin and wait for it to exit.
func (c *dshCLI) shutdown() int {
	c.drainEvents()
	c.flushMessages()
	if c.acp != nil {
		if c.activePrompt {
			_ = c.acp.notify("session/cancel", map[string]any{"sessionId": c.sessionID})
		}
		if c.sessionID != "" {
			_, _ = c.acp.call(workbenchDshCloseCall, "session/close", map[string]any{"sessionId": c.sessionID})
		}
		c.acp.closeStop()
		_ = c.acp.in.Close()
	}
	c.stopOnce.Do(func() { close(c.stopCh) })
	code, err := c.waitExit(workbenchDshCloseWait)
	if err != nil {
		c.killChild()
		code, _ = c.waitExit(time.Second)
	}
	c.ui.Finish(fmt.Sprintf("[dsh] exited %d", code))
	if code != 0 {
		if tail := c.tail.String(); tail != "" {
			_, _ = fmt.Fprintln(c.errOut, tail)
		}
		return 1
	}
	return 0
}

// failStop ends the CLI after an I/O or protocol failure.
func (c *dshCLI) failStop(err error) int {
	c.killChild()
	_, _ = c.waitExit(time.Second)
	c.flushMessages()
	c.ui.Finish("[dsh] exited 1")
	_, _ = fmt.Fprintf(c.errOut, "dsh: %v\n", err)
	if tail := c.tail.String(); tail != "" {
		_, _ = fmt.Fprintln(c.errOut, tail)
	}
	return 1
}

// waitExit waits up to timeout for the child's exit result.
func (c *dshCLI) waitExit(timeout time.Duration) (int, error) {
	if c.exitCh == nil {
		return 0, nil
	}
	select {
	case ex := <-c.exitCh:
		c.exitCh = nil
		return ex.code, nil
	case <-time.After(timeout):
		return 0, errors.New("dsh did not exit")
	}
}

func (c *dshCLI) killChild() {
	if c.child != nil && c.child.Process != nil {
		_ = c.child.Process.Kill()
	}
}

// jwrite appends one journal record, remembering the first failure.
func (c *dshCLI) jwrite(rec dshchat.Record) {
	if c.fatal != nil {
		return
	}
	if err := c.journal.Write(rec); err != nil {
		c.fatal = err
	}
}

// liveLine is the bottom status line the screen parser reads.
func (c *dshCLI) liveLine() string {
	switch {
	case c.ask != nil:
		return "[dsh] permission wait"
	case c.activePrompt:
		return "[dsh] working"
	default:
		prefix := "[dsh] > "
		avail := c.ui.cols - len([]rune(prefix))
		if avail < 8 {
			avail = 8
		}
		return prefix + tailRunes(sanitizeInline(c.buf), avail)
	}
}

// dshRandomID returns a short unique id with prefix.
func dshRandomID(prefix string) string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return prefix + strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return prefix + hex.EncodeToString(b[:])
}

func dshNow() string { return time.Now().UTC().Format(time.RFC3339Nano) }

// sanitizeInline turns text into one line for the terminal status, headings
// and summaries. Newlines become dshchat.InlineNewline, which the permission
// reader turns back into newlines.
func sanitizeInline(s string) string {
	s = strings.ReplaceAll(s, "\r\n", dshchat.InlineNewline)
	s = strings.ReplaceAll(s, "\n", dshchat.InlineNewline)
	s = strings.ReplaceAll(s, "\r", dshchat.InlineNewline)
	s = strings.ReplaceAll(s, "\t", " ")
	return s
}

// normalizeNewlines turns CRLF and lone CR into LF.
func normalizeNewlines(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

// prefixLines prefixes the first line and indents the rest.
func prefixLines(firstPrefix, contPrefix, text string) string {
	text = strings.TrimRight(normalizeNewlines(text), "\n")
	lines := strings.Split(text, "\n")
	var b strings.Builder
	for i, line := range lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		if i == 0 {
			b.WriteString(firstPrefix)
		} else {
			b.WriteString(contPrefix)
		}
		b.WriteString(line)
	}
	return b.String()
}

// firstLineString returns the first line of s, cut to max runes.
func firstLineString(s string, max int) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if max > 0 {
		if r := []rune(s); len(r) > max {
			if max > 1 {
				s = string(r[:max-1]) + "…"
			} else {
				s = string(r[:max])
			}
		}
	}
	return s
}

// fitRunes cuts s to at most max runes, adding an ellipsis when it was cut.
func fitRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	return string(r[:max-1]) + "…"
}

// tailRunes keeps the tail of s in at most max runes, prefixing an ellipsis
// when it was cut.
func tailRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	return "…" + string(r[len(r)-(max-1):])
}

// lastRune returns the last rune of s and its byte size.
func lastRune(s string) (rune, int) {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i]&0xC0 != 0x80 {
			return []rune(s[i:])[0], len(s) - i
		}
	}
	return 0, 0
}
