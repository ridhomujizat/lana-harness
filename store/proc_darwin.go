//go:build darwin

package store

import (
	"time"

	"golang.org/x/sys/unix"
)

// readProcessStart reports the start time of pid, or false when unknown.
func readProcessStart(pid int) (time.Time, bool) {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return time.Time{}, false
	}
	t := info.Proc.P_starttime
	return time.Unix(int64(t.Sec), int64(t.Usec)*1000), true
}
