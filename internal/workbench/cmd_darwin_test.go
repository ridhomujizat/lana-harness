//go:build darwin

package workbench

import (
	"reflect"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/workbench/agentdetect"
)

// TestParseDarwinArgvProcessTitle covers Node CLIs such as Command Code that
// assign process.title = "command-code", zero-filling the remaining argv slots
// while KERN_PROCARGS2 keeps the original argc > 1.
func TestParseDarwinArgvProcessTitle(t *testing.T) {
	rest := []byte("command-code\x00\x00\x00\x00\x00\x00\x00TERM=xterm-256color\x00")
	argv := parseDarwinArgv(7, rest)
	if !reflect.DeepEqual(argv, []string{"command-code"}) {
		t.Fatalf("parseDarwinArgv = %q, want [\"command-code\"]", argv)
	}
	job := agentdetect.Job{
		PGID: 100,
		Processes: []agentdetect.Process{{
			PID:   100,
			Name:  "node",
			Argv0: darwinArgv0(argv),
			Argv:  argv,
		}},
	}
	label, pid, ok := agentdetect.Identify(job)
	if !ok || label != AgentCmd || pid != 100 {
		t.Fatalf("Identify = %q, %d, %v, want %q, 100, true", label, pid, ok, AgentCmd)
	}

	// A buffer whose very first argument is empty still reports nil.
	if got := parseDarwinArgv(2, []byte("\x00foo\x00")); got != nil {
		t.Fatalf("parseDarwinArgv(leading empty) = %q, want nil", got)
	}
}
