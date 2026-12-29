//go:build !darwin

package orchestration

import (
	"context"
	"errors"
)

// Other systems read /proc instead.
func sysctlRaw(string) (string, error) { return "", errors.ErrUnsupported }

func kernelAvailRAMMB() (int64, bool) { return 0, false }

// Linux counts running and waiting tasks in /proc/loadavg, which serves here.
func measureCPU(context.Context) (float64, error) { return 0, errors.ErrUnsupported }
