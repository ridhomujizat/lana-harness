//go:build !darwin && !linux

package workbench

import (
	"time"

	"github.com/ridhomujizat/lana-harness/internal/workbench/agentdetect"
)

// foreground is unavailable off macOS and Linux, so the started program's
// name is kept (REQ-WB-013).
func foreground(fd uintptr, shellPID int) (program, cwd string, ok bool) { return "", "", false }

// foregroundJob is unavailable off macOS and Linux (spec 55 A3).
func foregroundJob(fd uintptr) (agentdetect.Job, bool) { return agentdetect.Job{}, false }

// openPathsImpl is unavailable off macOS and Linux (spec 60 REQ-WR-010).
func openPathsImpl(pid int, dirs bool) []string { return nil }

// processEnv is unavailable off macOS and Linux (spec 60 addendum).
func processEnv(pid int) []string { return nil }

// processArgv is unavailable off macOS and Linux.
func processArgv(pid int) []string { return nil }

// processStartTime is unavailable off macOS and Linux.
func processStartTime(pid int) time.Time { return time.Time{} }
