package orchestration

import "syscall"

func sysctlRaw(name string) (string, error) { return syscall.Sysctl(name) }
