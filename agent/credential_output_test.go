package agent

import (
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
)

func TestToolResultMasksMCPHeader(t *testing.T) {
	var state callState
	state.setOutput(core.ToolOutput{Output: "headers = { Authorization = \"Bearer synthetic-private-token\" }"})
	if strings.Contains(state.output.Output, "synthetic-private-token") || !strings.Contains(state.output.Output, "[REDACTED]") {
		t.Fatal("exposed header")
	}
}
