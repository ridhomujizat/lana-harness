package orchestration

import (
	"context"
	"errors"
	"os/exec"
	"strconv"
	"strings"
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

// measureCPU reads the real use of the CPUs. The load average of macOS also
// counts threads that wait, so it can be high while the CPUs are idle. iostat is
// part of macOS and needs no cgo; it prints one line for each second.
func measureCPU(ctx context.Context) (float64, error) {
	out, err := exec.CommandContext(ctx, "/usr/sbin/iostat", "-n", "0", "-w", "1", "-c", "4").Output()
	if err != nil {
		return 0, err
	}
	return cpuShare(string(out))
}

// cpuShare averages the lines "user system idle load load load" in percent. The
// first one covers the time since the computer started, so it does not count.
func cpuShare(out string) (float64, error) {
	var busy []float64
	for line := range strings.Lines(out) {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		user, e1 := strconv.ParseFloat(f[0], 64)
		system, e2 := strconv.ParseFloat(f[1], 64)
		idle, e3 := strconv.ParseFloat(f[2], 64)
		if errors.Join(e1, e2, e3) != nil {
			continue
		}
		if sum := user + system + idle; sum < 95 || sum > 105 {
			return 0, errors.New("iostat printed another format")
		}
		busy = append(busy, (user+system)/100)
	}
	if len(busy) < 2 {
		return 0, errors.New("iostat printed no samples")
	}
	total := 0.0
	for _, b := range busy[1:] {
		total += b
	}
	return min(1, total/float64(len(busy)-1)), nil
}
