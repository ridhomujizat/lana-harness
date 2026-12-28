//go:build !darwin

package orchestration

import "errors"

// Other systems read /proc instead.
func sysctlRaw(string) (string, error) { return "", errors.ErrUnsupported }

func kernelAvailRAMMB() (int64, bool) { return 0, false }
