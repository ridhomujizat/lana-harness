package orchestration

import (
	"syscall"

	"golang.org/x/sys/unix"
)

func sysctlRaw(name string) (string, error) { return syscall.Sysctl(name) }

// kernelAvailRAMMB reads the share of RAM that macOS itself counts as free, the
// same number that memory_pressure prints. It holds the caches that the system
// gives back when a program needs them.
func kernelAvailRAMMB() (int64, bool) {
	total, err := unix.SysctlUint64("hw.memsize")
	if err != nil {
		return 0, false
	}
	percent, err := unix.SysctlUint32("kern.memorystatus_level")
	if err != nil || percent > 100 {
		return 0, false
	}
	return int64(total>>20) * int64(percent) / 100, true
}
