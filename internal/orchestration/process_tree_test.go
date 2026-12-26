package orchestration

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A coding tool starts its shell commands in process groups of their own.
const ownGroup = `perl -e 'setpgrp(0,0); sleep 4; open(F,">",$ARGV[0])' `

func TestNothingSurvivesACanceledOrFinishedTool(t *testing.T) {
	for name, c := range map[string]struct {
		script string
		cancel bool
	}{
		"canceled":                  {ownGroup + `"$M"; true`, true},
		"finished":                  {ownGroup + `"$M" & sleep 1.5; echo ok`, false},
		"finished, holds no output": {`(` + ownGroup + `"$M" >/dev/null 2>&1 &) ; sleep 1.5; echo ok`, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			mark := filepath.Join(t.TempDir(), "mark")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			cmd := exec.CommandContext(ctx, "/bin/sh", "-c", c.script)
			cmd.Env = append(os.Environ(), "M="+mark)
			var out strings.Builder
			cmd.Stdout = &out
			if c.cancel {
				time.AfterFunc(time.Second, cancel)
			}
			start := time.Now()
			err := runWithTree(cmd, time.Second)
			if (err != nil) != c.cancel || time.Since(start) > 3500*time.Millisecond || !c.cancel && out.String() != "ok\n" {
				t.Errorf("after %s: %v %q", time.Since(start), err, out.String())
			}
			time.Sleep(4500*time.Millisecond - time.Since(start))
			if _, err := os.Stat(mark); err == nil {
				t.Error("a process went on")
			}
		})
	}
}

func TestCancelWorksWithoutPs(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	left := filepath.Join(t.TempDir(), "left")
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", `(/bin/sleep 2; echo x >"$0") & wait`, left)
	t.Setenv("PATH", t.TempDir())
	time.AfterFunc(300*time.Millisecond, cancel)
	if err := runWithTree(cmd, time.Second); err == nil {
		t.Fatal("a canceled command ended well")
	}
	time.Sleep(2500 * time.Millisecond)
	if _, err := os.Stat(left); err == nil {
		t.Fatal("a child kept working")
	}
}

// A crash of Lana leaves its tools alive. The next start ends them.
func TestNextStartEndsLeftoverTools(t *testing.T) {
	dir := t.TempDir()
	start := func(pid int) string { return listProcesses()[pid].start }
	launch := func() *exec.Cmd {
		cmd := exec.Command("/bin/sh", "-c", ownGroup+`/dev/null; true`)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		return cmd
	}
	write := func(pid int, tool, owner string) {
		if err := os.WriteFile(filepath.Join(dir, strconv.Itoa(pid)), []byte(tool+"\n"+owner), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	me := strconv.Itoa(os.Getpid()) + "\n"
	left, reused, watched := launch(), launch(), launch()
	time.Sleep(300 * time.Millisecond)
	write(left.Process.Pid, start(left.Process.Pid), me+"an earlier process")
	write(reused.Process.Pid, "an earlier process", me+"an earlier process")
	write(watched.Process.Pid, start(watched.Process.Pid), me+start(os.Getpid()))
	EndLeftoverTools(dir)
	t.Cleanup(func() { runDir.Store(nil) })
	if err := left.Wait(); err == nil {
		t.Error("the tool that a crash left alive went on")
	}
	if reused.Wait() != nil || watched.Wait() != nil {
		t.Error("ended a process that is not a leftover")
	}
	if files, _ := os.ReadDir(dir); len(files) != 1 {
		t.Errorf("records = %v", files)
	}
	cmd := exec.CommandContext(t.Context(), "/bin/sleep", "1")
	done := make(chan error)
	go func() { done <- runWithTree(cmd, time.Second) }()
	time.Sleep(600 * time.Millisecond)
	if files, _ := os.ReadDir(dir); len(files) != 2 {
		t.Errorf("a running tool has no record: %v", files)
	}
	if err := <-done; err != nil {
		t.Error(err)
	}
	if files, _ := os.ReadDir(dir); len(files) != 1 {
		t.Errorf("a finished tool kept its record: %v", files)
	}
}
