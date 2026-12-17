package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ridhomujizat/lana-harness/core"
)

func TestSmartBashCondensesVerboseGoTestOutput(t *testing.T) {
	tr := newSpillToolRunner(t)
	home := t.TempDir()
	ws := t.TempDir()

	var b strings.Builder
	for i := 1; i <= 120; i++ {
		fmt.Fprintf(&b, "=== RUN   TestCase%03d\n--- PASS: TestCase%03d (0.00s)\n", i, i)
	}
	b.WriteString("=== RUN   TestBroken\n    foo_test.go:42: expected 200 got 500\n--- FAIL: TestBroken (0.01s)\nFAIL\tgithub.com/example/pkg\t0.15s\n")

	script := filepathWriteTemp(t, ws, "out.txt", b.String())
	calls := []core.ToolCall{{CallID: "c1", Name: "bash", Input: json.RawMessage(fmt.Sprintf(`{"command":"cat %s"}`, script))}}
	out := tr.Run(context.Background(), calls, []string{"bash"}, core.ToolCtx{SessionID: "s1", Home: home, Workspace: ws})[0]
	if out.Status != core.ToolStatusSuccess {
		t.Fatalf("out=%+v", out)
	}
	if !strings.Contains(out.Output, "TestBroken") || !strings.Contains(out.Output, "expected 200 got 500") {
		t.Fatalf("failure details lost: %q", out.Output)
	}
	if !strings.Contains(out.Output, "passing test lines omitted") {
		t.Fatalf("verbose passing lines not condensed: %q", out.Output)
	}
	if !strings.Contains(out.Output, "Full output stored at: ") {
		t.Fatalf("spill path notice missing: %q", out.Output)
	}
	if out.SavedChars <= 0 {
		t.Fatalf("SavedChars=%d want > 0", out.SavedChars)
	}
	if utf8.RuneCountInString(out.Output) >= utf8.RuneCountInString(b.String())/2 {
		t.Fatalf("output not significantly reduced: %d vs %d", utf8.RuneCountInString(out.Output), utf8.RuneCountInString(b.String()))
	}
}

func TestSmartBashCondensesLargeGitDiff(t *testing.T) {
	var b strings.Builder
	for f := 1; f <= 5; f++ {
		fmt.Fprintf(&b, "diff --git a/pkg/file%d.go b/pkg/file%d.go\nindex 111..222 100644\n--- a/pkg/file%d.go\n+++ b/pkg/file%d.go\n", f, f, f, f)
		fmt.Fprintf(&b, "@@ -1,3 +1,30 @@ func Example%d() {\n", f)
		for l := 1; l <= 30; l++ {
			fmt.Fprintf(&b, "+    line%d := %q\n", l, strings.Repeat("x", 20))
		}
	}
	condensed, ok := condenseBashOutput(b.String(), "/tmp/spill/diff.txt")
	if !ok {
		t.Fatal("expected large git diff to condense")
	}
	if !strings.Contains(condensed, "Git diff summary (5 files):") {
		t.Fatalf("missing diff summary header: %q", condensed)
	}
	if !strings.Contains(condensed, "diff --git a/pkg/file1.go b/pkg/file1.go (+30/-0)") {
		t.Fatalf("missing per-file stats: %q", condensed)
	}
	if !strings.Contains(condensed, "Full output stored at: /tmp/spill/diff.txt") {
		t.Fatalf("missing spill notice: %q", condensed)
	}
}

func TestSmartBashGitDiffPreservesExitCodeAndBuildFailure(t *testing.T) {
	var b strings.Builder
	b.WriteString("exit code 1\n")
	for f := 1; f <= 4; f++ {
		fmt.Fprintf(&b, "diff --git a/pkg/file%d.go b/pkg/file%d.go\nindex 111..222 100644\n--- a/pkg/file%d.go\n+++ b/pkg/file%d.go\n", f, f, f, f)
		fmt.Fprintf(&b, "@@ -1,3 +1,30 @@ func Example%d() {\n", f)
		for l := 1; l <= 30; l++ {
			fmt.Fprintf(&b, "+    line%d := %q\n", l, strings.Repeat("x", 20))
		}
	}
	b.WriteString("# github.com/example/app/cmd\n")
	b.WriteString("cmd/main.go:42:10: undefined: brokenSymbol\n")
	b.WriteString("    detail: indented context line after error\n")
	b.WriteString("FAIL\tgithub.com/example/app/cmd [build failed]\n")

	condensed, ok := condenseBashOutput(b.String(), "/tmp/spill/diff-err.txt")
	if !ok {
		t.Fatal("expected combined git diff + build failure to condense")
	}
	for _, want := range []string{
		"exit code 1",
		"Git diff summary (4 files):",
		"cmd/main.go:42:10: undefined: brokenSymbol",
		"detail: indented context line after error",
		"FAIL\tgithub.com/example/app/cmd [build failed]",
		"Full output stored at: /tmp/spill/diff-err.txt",
	} {
		if !strings.Contains(condensed, want) {
			t.Fatalf("condensed output lost %q:\n%s", want, condensed)
		}
	}
}

// Regression test: an arbitrary long line starting with "exit code " must not
// be treated as a header or cause a negative-slice panic in condenseBashOutput.
func TestSmartBashLongLineStartingWithExitCodeDoesNotPanic(t *testing.T) {
	// Near target length (would previously produce a negative bodyBudget and panic).
	medium := "exit code " + strings.Repeat("x", bashSmartTargetRunes+1000) + "\nsecond line\n"
	_, _ = condenseBashOutput(medium, "/tmp/spill/medium-exit.txt")

	// Well above target length so condensation triggers and returns spill notice.
	text := "exit code " + strings.Repeat("x", inlineRunes+2000) + "\nsecond line\n"
	out, ok := condenseBashOutput(text, "/tmp/spill/long-exit.txt")
	if !ok {
		t.Fatal("expected long output to condense")
	}
	if !strings.Contains(out, "Full output stored at: /tmp/spill/long-exit.txt") {
		t.Fatalf("missing spill notice: %q", out)
	}
	if hdr, _ := splitExitCodeHeader("exit code 127\nrest"); hdr != "exit code 127" {
		t.Fatalf("valid exit code header = %q, want exit code 127", hdr)
	}
	if hdr, _ := splitExitCodeHeader("exit code -1\nrest"); hdr != "exit code -1" {
		t.Fatalf("valid negative exit code header = %q, want exit code -1", hdr)
	}
	if hdr, _ := splitExitCodeHeader("exit code 1 and more text\nrest"); hdr != "" {
		t.Fatalf("invalid header must be rejected, got %q", hdr)
	}
}

// Regression test: Go test failure lines starting with "--- FAIL:" and indented
// details following a git diff must not be swallowed as diff body lines.
func TestSmartBashGitDiffPreservesGoTestFailure(t *testing.T) {
	var b strings.Builder
	for f := 1; f <= 4; f++ {
		fmt.Fprintf(&b, "diff --git a/pkg/file%d.go b/pkg/file%d.go\nindex 111..222 100644\n--- a/pkg/file%d.go\n+++ b/pkg/file%d.go\n", f, f, f, f)
		fmt.Fprintf(&b, "@@ -1,3 +1,30 @@ func Example%d() {\n", f)
		for l := 1; l <= 30; l++ {
			fmt.Fprintf(&b, "+    line%d := %q\n", l, strings.Repeat("x", 20))
		}
	}
	b.WriteString("--- FAIL: TestPayment (0.01s)\n")
	b.WriteString("    payment_test.go:27: wrong amount\n")
	b.WriteString("FAIL\n")

	condensed, ok := condenseBashOutput(b.String(), "/tmp/spill/diff-test.txt")
	if !ok {
		t.Fatal("expected combined git diff + go test failure to condense")
	}
	for _, want := range []string{
		"Git diff summary (4 files):",
		"--- FAIL: TestPayment (0.01s)",
		"payment_test.go:27: wrong amount",
		"FAIL",
		"Full output stored at: /tmp/spill/diff-test.txt",
	} {
		if !strings.Contains(condensed, want) {
			t.Fatalf("condensed output lost %q:\n%s", want, condensed)
		}
	}
}

func filepathWriteTemp(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := dir + "/" + name
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}
