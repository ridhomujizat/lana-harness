package lana

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/claudeshare"
	"github.com/ridhomujizat/lana-harness/internal/llmcall"
	"github.com/ridhomujizat/lana-harness/providers/codex"
)

// Device sign-in of Codex accounts from the dashboard (REQ-CDX-008, API). The
// daemon runs the official `codex login --device-auth` with the account's
// CODEX_HOME; Codex prints the OpenAI link and the one-time code, and lana
// keeps only the state of the last sign-in per account in memory. The code is
// never written to a log or a call record.

// Sign-in states of CodexSignIn.State.
const (
	CodexSignInIdle    = "idle"
	CodexSignInRunning = "running"
	CodexSignInDone    = "done"
	CodexSignInFailed  = "failed"
)

// ErrCodexSignInRunning is returned by a sign-in started while one of the
// same account runs.
var ErrCodexSignInRunning = core.ErrRuntimeSignInRunning

const (
	// codexSignInTimeout bounds one sign-in (REQ-CDX-008).
	codexSignInTimeout = 15 * time.Minute
	// codexCancelWait bounds how long a cancel waits for codex to stop.
	codexCancelWait = 15 * time.Second
	// codexScanDrain bounds how long the output scan waits for EOF after the
	// process exits, before the pipe's read end is closed.
	codexScanDrain = 2 * time.Second
	// codexSignInErrorRunes caps the reported error.
	codexSignInErrorRunes = 240
)

var (
	// codexANSIRe matches ANSI escape sequences, stripped before output is
	// parsed (the real device-auth output is coloured).
	codexANSIRe = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	// codexURLRe matches the OpenAI sign-in link Codex prints.
	codexURLRe = regexp.MustCompile(`https://auth\.openai\.com/\S+`)
	// codexCodeRe matches the one-time code Codex prints on the line after
	// "one-time code".
	codexCodeRe = regexp.MustCompile(`\b[A-Z0-9]{4}-[A-Z0-9]{4,6}\b`)
	// codexTokenRe matches anything that looks like a token, so an error line
	// never carries one.
	codexTokenRe = regexp.MustCompile(`(?i)eyJ[A-Za-z0-9_-]*\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*|sk-[A-Za-z0-9_-]{10,}|[A-Za-z0-9_\-]{40,}`)
)

// CodexSignIn is the state of the last sign-in of one account. URL and Code
// are what Codex printed; Error is set for failed only and never holds a URL,
// code, or token.
type CodexSignIn struct {
	State string
	URL   string
	Code  string
	Error string
}

// codexSignIns holds the last sign-in per account name.
type codexSignIns struct {
	mu   sync.Mutex
	runs map[string]*codexSignInRun
}

type codexSignInRun struct {
	state     CodexSignIn
	cancel    context.CancelFunc
	cmd       *exec.Cmd
	cancelled bool
	done      chan struct{}
}

// codexSignInsByRuntime keeps the sign-in state of each runtime outside the
// Runtime struct, like the web layer keeps its share homes. A runtime's state
// lives for the life of the process.
var (
	codexSignInsMu        sync.Mutex
	codexSignInsByRuntime = map[*Runtime]*codexSignIns{}
)

func (rt *Runtime) codexSignInsState() *codexSignIns {
	codexSignInsMu.Lock()
	defer codexSignInsMu.Unlock()
	s := codexSignInsByRuntime[rt]
	if s == nil {
		s = &codexSignIns{runs: map[string]*codexSignInRun{}}
		codexSignInsByRuntime[rt] = s
	}
	return s
}

// StartCodexSignIn starts `codex login --device-auth` for the account in the
// background and returns the running state (REQ-CDX-008). A named account
// runs with CODEX_HOME set to its home; the built-in account (`codex`) runs in
// the owner's own home and leaves CODEX_HOME as it is. It returns
// ErrCodexSignInRunning while a sign-in of the account runs.
func (rt *Runtime) StartCodexSignIn(account core.RuntimeAccount) (CodexSignIn, error) {
	if rt.closed.Load() {
		return CodexSignIn{}, errors.New("lana is shutting down")
	}
	name := account.Name
	builtin := name == "" || name == core.CodexProvider
	if builtin {
		name = core.CodexProvider
		account.Home = claudeshare.CodexOwnerHome()
	} else if account.Home == "" {
		account.Home = llmcall.CodexHomeDir(rt.home, name, core.ProviderConfig{})
	}
	if account.Home == "" {
		return CodexSignIn{}, errors.New("the Codex home of this account is not known")
	}
	if !builtin {
		if err := os.MkdirAll(account.Home, 0o700); err != nil {
			return CodexSignIn{}, err
		}
	}

	s := rt.codexSignInsState()
	s.mu.Lock()
	if run := s.runs[name]; run != nil && run.state.State == CodexSignInRunning {
		state := run.state
		s.mu.Unlock()
		return state, ErrCodexSignInRunning
	}
	ctx, cancel := context.WithTimeout(context.Background(), codexSignInTimeout)
	run := &codexSignInRun{
		state:  CodexSignIn{State: CodexSignInRunning},
		cancel: cancel,
		done:   make(chan struct{}),
	}
	s.runs[name] = run
	state := run.state
	s.mu.Unlock()

	go rt.runCodexSignIn(ctx, cancel, s, run, name, account.Home, builtin)
	return state, nil
}

// runCodexSignIn runs the login process, reads its output, and records the
// final state.
func (rt *Runtime) runCodexSignIn(ctx context.Context, cancel context.CancelFunc, s *codexSignIns, run *codexSignInRun, name, home string, builtin bool) {
	defer close(run.done)
	defer cancel()

	pr, pw, err := os.Pipe()
	if err != nil {
		finishCodexSignIn(s, run, CodexSignInFailed, "cannot start codex: "+err.Error())
		return
	}
	cmd := exec.Command("codex", "login", "--device-auth")
	// Stdin stays nil: the child reads /dev/null. stdout and stderr share one
	// pipe, so the link and code are read in the order Codex prints them.
	cmd.Stdout, cmd.Stderr = pw, pw
	// The process runs in its own group so a cancel stops codex and anything
	// it started.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	env := os.Environ()
	if !builtin {
		env = setCodexHomeEnv(env, home)
	}
	cmd.Env = env

	// The command is shared only once it has started: Start writes cmd.Process,
	// which a cancel reads. A cancel that comes before that is seen here.
	startErr := cmd.Start()
	s.mu.Lock()
	if startErr == nil {
		run.cmd = cmd
	}
	cancelled := run.cancelled
	s.mu.Unlock()

	if startErr != nil {
		_ = pw.Close()
		_ = pr.Close()
		if cancelled {
			finishCodexSignIn(s, run, CodexSignInIdle, "")
		} else {
			finishCodexSignIn(s, run, CodexSignInFailed, startErr.Error())
		}
		return
	}
	_ = pw.Close()
	if cancelled {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}

	var lastLine string
	scanDone := make(chan struct{})
	go func() {
		defer close(scanDone)
		scanCodexOutput(pr, s, run, &lastLine)
	}()

	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()

	var waitErr error
	select {
	case waitErr = <-waitCh:
	case <-ctx.Done():
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		waitErr = <-waitCh
	}
	// Give the scanner time to read what the process wrote before closing the
	// read end; the close is only there to unblock a grandchild holding the
	// write end open. Closing first would drop the buffered output.
	drain := time.NewTimer(codexScanDrain)
	select {
	case <-scanDone:
		drain.Stop()
	case <-drain.C:
		_ = pr.Close()
		<-scanDone
	}
	_ = pr.Close()

	s.mu.Lock()
	wasCancelled := run.cancelled
	s.mu.Unlock()
	switch {
	case wasCancelled:
		finishCodexSignIn(s, run, CodexSignInIdle, "")
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		finishCodexSignIn(s, run, CodexSignInFailed, "Codex sign-in timed out. Please try again.")
	case waitErr != nil:
		finishCodexSignIn(s, run, CodexSignInFailed, lastLine)
	case codexSignedIn(home):
		finishCodexSignIn(s, run, CodexSignInDone, "")
	default:
		finishCodexSignIn(s, run, CodexSignInFailed, lastLine)
	}
}

// scanCodexOutput reads the process output line by line and records the link
// and the one-time code as Codex prints them.
func scanCodexOutput(r io.Reader, s *codexSignIns, run *codexSignInRun, lastLine *string) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)
	awaitCode := false
	for scanner.Scan() {
		line := stripCodexANSI(scanner.Text())
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		*lastLine = trimmed
		s.mu.Lock()
		if run.state.URL == "" {
			if url := codexURLRe.FindString(line); url != "" {
				run.state.URL = url
			}
		}
		if strings.Contains(strings.ToLower(line), "one-time code") {
			awaitCode = true
		}
		if awaitCode {
			if code := codexCodeRe.FindString(line); code != "" {
				run.state.Code = code
				awaitCode = false
			}
		}
		s.mu.Unlock()
	}
}

// finishCodexSignIn records the final state. A failed sign-in keeps the last
// output line as its error, redacted; an idle (cancelled) sign-in drops the
// link and code.
func finishCodexSignIn(s *codexSignIns, run *codexSignInRun, state, message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	run.state.State = state
	run.state.Error = ""
	switch state {
	case CodexSignInFailed:
		run.state.Error = codexSignInError(message)
	case CodexSignInIdle:
		run.state.URL, run.state.Code = "", ""
	}
}

// CodexSignInState returns the last sign-in of the account; idle when there
// was none.
func (rt *Runtime) CodexSignInState(name string) CodexSignIn {
	if name == "" {
		name = core.CodexProvider
	}
	s := rt.codexSignInsState()
	s.mu.Lock()
	defer s.mu.Unlock()
	if run := s.runs[name]; run != nil {
		return run.state
	}
	return CodexSignIn{State: CodexSignInIdle}
}

// CancelCodexSignIn cancels the running sign-in of the account (its process
// group is killed) and waits for it to end. It returns the state afterwards.
func (rt *Runtime) CancelCodexSignIn(name string) CodexSignIn {
	if name == "" {
		name = core.CodexProvider
	}
	s := rt.codexSignInsState()
	s.mu.Lock()
	run := s.runs[name]
	if run == nil || run.state.State != CodexSignInRunning {
		s.mu.Unlock()
		return rt.CodexSignInState(name)
	}
	run.cancelled = true
	if run.cmd != nil && run.cmd.Process != nil {
		_ = syscall.Kill(-run.cmd.Process.Pid, syscall.SIGKILL)
	}
	run.cancel()
	s.mu.Unlock()
	select {
	case <-run.done:
	case <-time.After(codexCancelWait):
	}
	return rt.CodexSignInState(name)
}

// ForgetCodexAccount cancels a running sign-in of the account and drops its
// state, for an account that is removed.
func (rt *Runtime) ForgetCodexAccount(name string) {
	if name == "" || name == core.CodexProvider {
		return
	}
	rt.CancelCodexSignIn(name)
	s := rt.codexSignInsState()
	s.mu.Lock()
	if run := s.runs[name]; run != nil && run.state.State != CodexSignInRunning {
		delete(s.runs, name)
	}
	s.mu.Unlock()
}

// codexSignedIn reports whether the account's auth.json holds a ChatGPT login
// (REQ-CDX-002).
func codexSignedIn(home string) bool {
	if home == "" {
		return false
	}
	info, err := codex.NewAuth(home, codex.AuthOptions{}).Account()
	return err == nil && info.SignedIn
}

// setCodexHomeEnv returns env with CODEX_HOME set to home.
func setCodexHomeEnv(env []string, home string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if strings.HasPrefix(kv, "CODEX_HOME=") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "CODEX_HOME="+home)
}

// stripCodexANSI removes ANSI escape sequences from a line.
func stripCodexANSI(line string) string { return codexANSIRe.ReplaceAllString(line, "") }

// codexSignInError redacts a sign-in error: URLs become "sign-in link", token
// shapes become "***", control characters spaces, and it keeps at most 240
// runes.
func codexSignInError(text string) string {
	text = stripCodexANSI(text)
	text = codexURLRe.ReplaceAllString(text, "sign-in link")
	text = codexTokenRe.ReplaceAllString(text, "***")
	text = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, text)
	text = strings.Join(strings.Fields(text), " ")
	if text == "" {
		text = "Codex sign-in failed"
	}
	return truncateRunes(text, codexSignInErrorRunes)
}
