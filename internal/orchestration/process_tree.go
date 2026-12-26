package orchestration

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// processTree knows every process that a command started, also one that moved
// to a process group of its own or that outlived its parent. Coding tools run
// their shell commands that way, so ending only the group leaves them working
// on a canceled task.
type processTree struct {
	root int
	mu   sync.Mutex
	seen map[int]string // process ID and start time, because IDs come back
}

// runDir holds a small file for every running command, so that the next start
// finds the tools that a crash of Lana left alive.
var runDir atomic.Pointer[string]

// EndLeftoverTools ends the tools that an earlier Lana process started and
// could not end, because it crashed. They would write in the same folders as
// the steps that start again. From then on dir records the running tools.
func EndLeftoverTools(dir string) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		slog.Warn("orchestration: cannot record running tools", "error", err)
		return
	}
	runDir.Store(&dir)
	files, _ := os.ReadDir(dir)
	if len(files) == 0 {
		return
	}
	list := listProcesses()
	for _, f := range files {
		file := filepath.Join(dir, f.Name())
		raw, err := os.ReadFile(file)
		pid, perr := strconv.Atoi(f.Name())
		parts := strings.Split(string(raw), "\n")
		if err != nil || perr != nil || len(parts) != 3 {
			_ = os.Remove(file)
			continue
		}
		if owner, _ := strconv.Atoi(parts[1]); list[owner].start == parts[2] {
			continue // Another Lana process that still runs looks after it.
		}
		tree := &processTree{root: pid, seen: map[int]string{pid: parts[0]}}
		if n := len(tree.scan()); n > 0 {
			slog.Info("orchestration: ending a tool that outlived Lana", "pid", pid, "processes", n)
			tree.kill()
		}
		_ = os.Remove(file)
	}
}

// record writes the file for this command. It returns "" when it could not.
func (p *processTree) record() string {
	dir := runDir.Load()
	p.mu.Lock()
	start := p.seen[p.root]
	p.mu.Unlock()
	owner := listProcesses()[os.Getpid()].start
	if dir == nil || start == "" || owner == "" {
		return ""
	}
	file := filepath.Join(*dir, strconv.Itoa(p.root))
	if os.WriteFile(file, []byte(start+"\n"+strconv.Itoa(os.Getpid())+"\n"+owner), 0o600) != nil {
		return ""
	}
	return file
}

type processInfo struct {
	parent int
	start  string
}

func listProcesses() map[int]processInfo {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-axo", "pid=,ppid=,lstart=").Output()
	if err != nil {
		return nil
	}
	list := map[int]processInfo{}
	for line := range strings.Lines(string(out)) {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		parent, err2 := strconv.Atoi(f[1])
		if err1 == nil && err2 == nil {
			list[pid] = processInfo{parent, strings.Join(f[2:], " ")}
		}
	}
	return list
}

// scan remembers new processes below the known ones and returns those alive.
func (p *processTree) scan() []int {
	list := listProcesses()
	p.mu.Lock()
	defer p.mu.Unlock()
	known := func(pid int) bool { start, ok := p.seen[pid]; return ok && start == list[pid].start }
	// The session finds a process whose parent already ended.
	inSession := func(pid int) bool {
		sid, err := unix.Getsid(pid)
		if err != nil || p.seen[sid] == "" {
			return false
		}
		leader, alive := list[sid]
		return !alive || leader.start == p.seen[sid]
	}
	if info, ok := list[p.root]; ok && len(p.seen) == 0 {
		p.seen[p.root] = info.start
	}
	for more := true; more; {
		more = false
		for pid, info := range list {
			if !known(pid) && (known(info.parent) || inSession(pid)) {
				p.seen[pid], more = info.start, true
			}
		}
	}
	var alive []int
	for pid := range p.seen {
		if known(pid) {
			alive = append(alive, pid)
		}
	}
	return alive
}

func (p *processTree) kill() {
	// Look before each kill: the children of a dead process have no parent.
	// One may also start another between the look and the kill.
	for range 5 {
		alive := p.scan()
		if len(alive) == 0 {
			return
		}
		for _, pid := range alive {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		_ = syscall.Kill(-p.root, syscall.SIGKILL)
		time.Sleep(20 * time.Millisecond)
	}
}

// runWithTree runs a command like cmd.Run. When it returns, nothing that the
// command started is alive.
func runWithTree(cmd *exec.Cmd, wait time.Duration) error {
	tree, ready := &processTree{seen: map[int]string{}}, make(chan struct{})
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error {
		<-ready
		tree.kill()
		_ = syscall.Kill(-tree.root, syscall.SIGKILL) // A computer without ps shows no tree.
		return nil
	}
	cmd.WaitDelay = wait
	if err := cmd.Start(); err != nil {
		return err
	}
	tree.root = cmd.Process.Pid
	close(ready)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		tree.scan()
		if file := tree.record(); file != "" {
			defer func() { _ = os.Remove(file) }()
		}
		for {
			tree.scan()
			select {
			case <-stop:
				return
			case <-tick.C:
			}
		}
	}()
	err := cmd.Wait()
	close(stop)
	<-done
	tree.kill()
	if errors.Is(err, exec.ErrWaitDelay) {
		return nil // It ended well. Only something it left behind held the output.
	}
	return err
}
