//go:build linux

package workbench

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/workbench/agentdetect"
	"golang.org/x/sys/unix"
)

// foreground returns the name and working directory of the pty's foreground
// process group (REQ-WB-013). The shell pid is unused: /proc holds the group
// leader's working directory directly.
func foreground(fd uintptr, shellPID int) (program, cwd string, ok bool) {
	if fd == 0 {
		return "", "", false
	}
	pgid, err := unix.IoctlGetInt(int(fd), unix.TIOCGPGRP)
	if err != nil || pgid <= 0 {
		return "", "", false
	}
	dir := "/proc/" + strconv.Itoa(pgid)
	comm, err := os.ReadFile(dir + "/comm")
	if err != nil {
		return "", "", false
	}
	name := strings.TrimSpace(string(comm))
	if name == "" {
		return "", "", false
	}
	if genericProgram(name) {
		if args, err := os.ReadFile(dir + "/cmdline"); err == nil {
			if a := agentArg(args); a != "" {
				name = a
			}
		}
	}
	if target, err := os.Readlink(dir + "/cwd"); err == nil {
		cwd = target
	}
	return name, cwd, true
}

// foregroundJob returns the pty's foreground process group: its id and every
// process in it, with the name, argv0 and argv agent detection needs
// (spec 55 A3).
func foregroundJob(fd uintptr) (agentdetect.Job, bool) {
	if fd == 0 {
		return agentdetect.Job{}, false
	}
	pgid, err := unix.IoctlGetInt(int(fd), unix.TIOCGPGRP)
	if err != nil || pgid <= 0 {
		return agentdetect.Job{}, false
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return agentdetect.Job{}, false
	}
	var processes []agentdetect.Process
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		stat, err := os.ReadFile("/proc/" + entry.Name() + "/stat")
		if err != nil {
			continue
		}
		pgrp, comm, ok := processGroupAndComm(string(stat))
		if !ok || pgrp != pgid || comm == "" {
			continue
		}
		argv := linuxArgv(pid)
		argv0 := ""
		if len(argv) > 0 {
			argv0 = strings.TrimPrefix(filepath.Base(argv[0]), "-")
		}
		processes = append(processes, agentdetect.Process{PID: pid, Name: comm, Argv0: argv0, Argv: argv})
	}
	if len(processes) == 0 {
		return agentdetect.Job{}, false
	}
	sort.Slice(processes, func(i, j int) bool { return processes[i].PID < processes[j].PID })
	return agentdetect.Job{PGID: pgid, Processes: processes}, true
}

// processGroupAndComm reads the process group and comm from /proc/<pid>/stat.
// The (comm) field can hold spaces and parentheses, so the last ')' is found
// first.
func processGroupAndComm(stat string) (pgrp int, comm string, ok bool) {
	close := strings.LastIndexByte(stat, ')')
	open := strings.IndexByte(stat, '(')
	if close < 0 || open < 0 || open > close {
		return 0, "", false
	}
	fields := strings.Fields(stat[close+1:])
	// After (comm): state(0) ppid(1) pgrp(2)
	if len(fields) < 3 {
		return 0, "", false
	}
	pgrp, err := strconv.Atoi(fields[2])
	if err != nil {
		return 0, "", false
	}
	return pgrp, stat[open+1 : close], true
}

// openPathsImpl returns the absolute paths of the regular files pid has open
// and, when dirs is true, also the directories, read from /proc/<pid>/fd. It
// returns nil when the pid is gone or the read is denied (spec 60 REQ-WR-010).
func openPathsImpl(pid int, dirs bool) []string {
	if pid <= 0 {
		return nil
	}
	dir := "/proc/" + strconv.Itoa(pid) + "/fd"
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var paths []string
	seen := map[string]bool{}
	for _, entry := range entries {
		target, err := os.Readlink(filepath.Join(dir, entry.Name()))
		if err != nil || !strings.HasPrefix(target, "/") || seen[target] {
			continue
		}
		st, err := os.Stat(target)
		if err != nil || (!st.Mode().IsRegular() && (!dirs || !st.IsDir())) {
			continue
		}
		seen[target] = true
		paths = append(paths, target)
	}
	return paths
}

// processEnv returns pid's environment as KEY=VALUE strings, read from
// /proc/<pid>/environ. It returns nil when the pid is gone or the read is
// denied (spec 60 addendum: the agent's own CLAUDE_CONFIG_DIR, which the
// session environment does not carry).
func processEnv(pid int) []string {
	if pid <= 0 {
		return nil
	}
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
	if err != nil || len(raw) == 0 {
		return nil
	}
	return splitNul(raw)
}

// linuxArgv returns a process's argv from /proc/<pid>/cmdline.
func linuxArgv(pid int) []string {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil || len(raw) == 0 {
		return nil
	}
	parts := bytes.Split(raw, []byte{0})
	argv := make([]string, 0, len(parts))
	for _, part := range parts {
		if len(part) == 0 {
			continue
		}
		argv = append(argv, string(part))
	}
	return argv
}

// processArgv returns pid's argv from /proc/<pid>/cmdline, or nil when
// unavailable.
func processArgv(pid int) []string {
	if pid <= 0 {
		return nil
	}
	return linuxArgv(pid)
}

// processStartTime returns pid's start time from /proc/<pid>'s modification
// time, or the zero time when unavailable.
func processStartTime(pid int) time.Time {
	if pid <= 0 {
		return time.Time{}
	}
	st, err := os.Stat("/proc/" + strconv.Itoa(pid))
	if err != nil {
		return time.Time{}
	}
	return st.ModTime()
}
