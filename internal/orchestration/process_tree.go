package orchestration

import (
	"context"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"sync"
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
