package agentdetect

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestOMPManifestScreens checks the OMP manifest against the real OMP 19.6.0
// screens recorded for T-008: approval and ask dialogs block the pane, a
// running turn is working, and the idle screens stay idle.
func TestOMPManifestScreens(t *testing.T) {
	cases := []struct {
		name  string
		state string
	}{
		{"approval.txt", StateBlocked},
		{"approval-80.txt", StateBlocked},
		{"question.txt", StateBlocked},
		{"question-80.txt", StateBlocked},
		{"question-down.txt", StateBlocked},
		{"working.txt", StateWorking},
		{"approval-after-enter.txt", StateWorking},
		{"question-answered.txt", StateWorking},
		{"idle-start.txt", StateIdle},
		{"idle-typed.txt", StateIdle},
		{"approval-done.txt", StateIdle},
		{"question-done.txt", StateIdle},
		{"tools-done.txt", StateIdle},
	}
	dir := filepath.Join("..", "ompchat", "testdata", "screens")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join(dir, tc.name))
			if err != nil {
				t.Fatal(err)
			}
			got := Detect(agentOmp, Input{Screen: strings.TrimSuffix(string(data), "\n")})
			if got.State != tc.state || got.Skip {
				t.Fatalf("Detect = %+v, want state %q and no skip", got, tc.state)
			}
		})
	}
}

func TestOMPManifestOSCTitleWorking(t *testing.T) {
	got := Detect(agentOmp, Input{OSCTitle: "⠦ OMP"})
	if got.State != StateWorking || got.Skip {
		t.Fatalf("Detect = %+v, want working and no skip", got)
	}
}
