//go:build linux

package store

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// readProcessStart reports the start time of pid from /proc, or false when unknown.
func readProcessStart(pid int) (time.Time, bool) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return time.Time{}, false
	}
	// The command name is in parentheses and may contain spaces, so start
	// parsing after the last ')'.
	text := string(data)
	end := strings.LastIndexByte(text, ')')
	if end < 0 {
		return time.Time{}, false
	}
	fields := strings.Fields(text[end+1:])
	// Field 3 (state) is fields[0], so field 22 (starttime) is fields[19].
	if len(fields) <= 19 {
		return time.Time{}, false
	}
	ticks, err := strconv.ParseInt(fields[19], 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	stat, err := os.ReadFile("/proc/stat")
	if err != nil {
		return time.Time{}, false
	}
	btime, ok := readBootTime(string(stat))
	if !ok {
		return time.Time{}, false
	}
	return time.Unix(btime, 0).Add(time.Duration(ticks) * time.Second / 100), true
}

// readBootTime finds "btime N" in /proc/stat.
func readBootTime(text string) (int64, bool) {
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(line, "btime ") {
			continue
		}
		n, err := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(line, "btime")), 10, 64)
		if err != nil {
			return 0, false
		}
		return n, true
	}
	return 0, false
}
