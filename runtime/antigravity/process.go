package antigravity

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/agyenv"
)

// acpArgs is the argv after the binary: `agy acp` only. lana never passes
// --dangerously-skip-permissions or --sandbox (REQ-AGY-002, ADR 0022).
var acpArgs = []string{"acp"}

// Re-exported from internal/agyenv, which Workbench and Lana tasks also use.
const (
	FileTokenStorageEnvName  = agyenv.FileTokenStorageName
	FileTokenStorageEnvValue = agyenv.FileTokenStorageValue
)

// buildArgs returns the argv after the binary.
func buildArgs() []string { return append([]string(nil), acpArgs...) }

// buildEnv returns the child environment for the configured account.
func buildEnv(base []string, cfg core.RuntimeConfig) []string { return agyenv.Build(base, cfg.Home) }

// workspaceDir expands a leading ~ and checks that the directory exists.
func workspaceDir(ws string) (string, error) {
	if ws == "" {
		return "", nil
	}
	if ws == "~" || strings.HasPrefix(ws, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("workspace %s: %w", ws, err)
		}
		ws = filepath.Join(home, strings.TrimPrefix(ws, "~"))
	}
	info, err := os.Stat(ws)
	if err != nil {
		return "", fmt.Errorf("workspace %s does not exist", ws)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("workspace %s is not a directory", ws)
	}
	return ws, nil
}

// procState is the ACP session state of one process that outlives a turn.
type procState struct {
	acpSessionID   string
	sessionCreated bool
	mcpServers     []acpMCPServer
	version        string
	tier           string
}

// process is one running `agy acp` child serving one lana session.
type process struct {
	sessionID string
	key       string // config key; a change starts a new process
	dir       string
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	writeMu   sync.Mutex
	stderr    *tailBuffer

	state procState

	done    chan struct{} // closed after the process exited
	exitErr error

	mu       sync.Mutex
	turn     *activeTurn
	pending  map[string]chan rpcResponse
	seq      int
	ready    bool // a session/new or session/load completed
	lastUsed time.Time
	idle     *time.Timer
	stopping bool
}

// activeTurn is the state of the turn a process is serving.
type activeTurn struct {
	lines       chan []byte
	done        chan struct{}
	handlerDone chan struct{}
	interrupted bool // guarded by process.mu
	timers      []*time.Timer
	cancelAsks  context.CancelFunc
}

// startProcess starts the binary and its stdout and stderr readers. onExit runs
// after the process exited and its output was read.
func startProcess(bin string, args, env []string, dir, sessionID, key string, onExit func(*process)) (*process, error) {
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start Antigravity: %w", err)
	}
	p := &process{
		sessionID: sessionID, key: key, dir: dir, cmd: cmd, stdin: stdin,
		stderr: newTailBuffer(8), done: make(chan struct{}),
		pending: map[string]chan rpcResponse{}, lastUsed: time.Now(),
	}
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		p.stderr.readFrom(stderr)
	}()
	go func() {
		p.readLoop(stdout)
		<-stderrDone
		p.exitErr = cmd.Wait()
		close(p.done)
		if onExit != nil {
			onExit(p)
		}
	}()
	return p, nil
}

func (p *process) exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

func (p *process) write(line []byte) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	_, err := p.stdin.Write(line)
	return err
}

// signal sends sig to the process group.
func (p *process) signal(sig syscall.Signal) {
	if p.cmd.Process == nil || p.exited() {
		return
	}
	if err := syscall.Kill(-p.cmd.Process.Pid, sig); err != nil {
		_ = p.cmd.Process.Signal(sig)
	}
}

// stop closes stdin and ends the process group: SIGTERM now, SIGKILL after
// killGrace.
func (p *process) stop(killGrace time.Duration) {
	p.mu.Lock()
	if p.stopping {
		p.mu.Unlock()
		return
	}
	p.stopping = true
	if p.idle != nil {
		p.idle.Stop()
	}
	p.mu.Unlock()
	p.writeMu.Lock()
	_ = p.stdin.Close()
	p.writeMu.Unlock()
	go func() {
		p.signal(syscall.SIGTERM)
		select {
		case <-p.done:
		case <-time.After(killGrace):
			p.signal(syscall.SIGKILL)
		}
	}()
}

// crashText is the turn error for a process that exited mid-turn: the last
// stderr line, cut to 300 characters.
func (p *process) crashText() string {
	line := truncate(p.stderr.lastLine(), 300)
	if line != "" {
		return "Antigravity exited: " + line
	}
	if p.exitErr != nil {
		return "Antigravity exited unexpectedly (" + p.exitErr.Error() + ")"
	}
	return "Antigravity exited unexpectedly"
}

// userError returns an error whose text is shown to the owner as is.
func userError(format string, args ...any) error {
	if len(args) == 0 {
		return &TurnError{Message: format}
	}
	return &TurnError{Message: fmt.Sprintf(format, args...)}
}

// truncate cuts s to at most n runes.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// errNotInstalled is the turn error when the binary is missing.
const errNotInstalled = "Antigravity is not installed or not on PATH"
