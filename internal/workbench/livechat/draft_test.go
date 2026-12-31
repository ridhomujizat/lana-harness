package livechat

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

const wrappedDraft = "Read the README file in this folder, then summarise what the project does in three short " +
	"sentences, and do not change any file while you do it, thank you."

func longDraft() string {
	var b strings.Builder
	b.WriteString("First line of the assignment for you.\n")
	for i := 1; i <= 12; i++ {
		fmt.Fprintf(&b, "Line number %d explains one more detail of the work that has to be done here in this folder.\n", i)
	}
	return b.String() + "Last line."
}

// The screens are real ones: the text was pasted and Enter was not pressed.
func TestDraftHoldsOnRealScreens(t *testing.T) {
	cases := []struct {
		file, agent, text string
		want              bool
	}{
		{"claude-wrapped", "claude", wrappedDraft, true},
		{"claude-empty", "claude", wrappedDraft, false},
		{"agy-wrapped", "agy", wrappedDraft, true},
		{"agy-lines", "agy", longDraft(), true},
		{"cmd-wrapped", "cmd", wrappedDraft, true},
		{"cmd-paste", "cmd", longDraft(), true},
		{"omp-wrapped", "omp", wrappedDraft, true},
		{"omp-paste", "omp", longDraft(), true},
		// Another text in the box is not the message.
		{"claude-wrapped", "claude", longDraft(), false},
		{"agy-lines", "agy", wrappedDraft, false},
		{"omp-paste", "omp", "short message", false},
	}
	for _, tc := range cases {
		t.Run(tc.file+"/"+tc.agent, func(t *testing.T) {
			b, err := os.ReadFile(filepath.Join("testdata", "drafts", tc.file+".txt"))
			if err != nil {
				t.Fatal(err)
			}
			a, _ := AdapterFor(tc.agent)
			screen := a.Screen(ScreenContext{}, strings.Split(string(b), "\n"))
			if got := DraftHolds(screen.Draft, tc.text); got != tc.want {
				t.Fatalf("DraftHolds = %v, want %v; draft %q", got, tc.want, screen.Draft)
			}
			if tc.want && screen.InputEmpty {
				t.Fatal("InputEmpty = true with text in the box")
			}
		})
	}
}

func TestDraftHoldsText(t *testing.T) {
	cases := []struct {
		name, draft, text string
		want              bool
	}{
		{"empty", "", "do it", false},
		{"whole short text", "do it", "do it", true},
		{"part of a short text", "do", "do it", false},
		{"the owner writes something short", "read", wrappedDraft, false},
		{"a scrolled box", "sentences, and do not change any file", wrappedDraft, true},
		{"the end of a long input in dsh", "…the README file in this folder, then summarise what", wrappedDraft, true},
		{"command code marker", "[First line… +14L]", longDraft(), true},
		{"codex marker", "[Pasted Content 1234 chars]", longDraft(), true},
		{"marker for a short text", "[Pasted text #1 +13 lines]", "do it", false},
	}
	for _, tc := range cases {
		if got := DraftHolds(tc.draft, tc.text); got != tc.want {
			t.Errorf("%s: DraftHolds = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestCountText(t *testing.T) {
	rows := []string{"❯ Read the README file in this", "  folder, then summarise what the project does", "error"}
	if got := CountText(rows, wrappedDraft); got != 1 {
		t.Errorf("wrapped text: CountText = %d, want 1", got)
	}
	if got := CountText([]string{"do it"}, "do it"); got != 0 {
		t.Errorf("short text: CountText = %d, want 0", got)
	}
}

// OMP draws nothing for its first second. Text typed then loses its Enter, so
// that screen must not count as an empty input box.
func TestOMPWithoutComposerIsNotReady(t *testing.T) {
	a, _ := AdapterFor("omp")
	for _, lines := range [][]string{nil, {""}, {"", "  Connecting to MCP servers: demo…"}} {
		if s := a.Screen(ScreenContext{}, lines); s.InputEmpty {
			t.Errorf("%q: InputEmpty = true without a composer", lines)
		}
	}
}

// PressEnter sends Enter alone and never into an open dialog.
func TestPressEnterRefusesAnOpenDialog(t *testing.T) {
	h := &Hub{live: &Live{Dialog: &claudechat.Dialog{Kind: "permission"}}}
	if err := h.PressEnter(); err != ErrDialogOpen {
		t.Fatalf("PressEnter with a dialog = %v, want ErrDialogOpen", err)
	}
}
