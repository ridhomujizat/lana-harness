//go:build !darwin && !linux

package store

import "time"

// readProcessStart cannot read a start time on this platform.
func readProcessStart(int) (time.Time, bool) { return time.Time{}, false }
