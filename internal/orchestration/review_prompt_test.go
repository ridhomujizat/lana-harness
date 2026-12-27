package orchestration

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Gemini ends a run at the first refused look, so it needs the proof folder,
// and Lana keeps what it says about an empty answer.
func TestAntigravityReviewerReachesTheProof(t *testing.T) {
	reg := NewAdapterRegistry()
	RegisterDefaultAdapters(reg, nil)
	ad, _ := reg.Get("antigravity")
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	fakePrintClient(t, dir, "agy", `printf '%s ' "$@" >args
echo "agy: no output produced: a tool was denied" >&2`)
	handle, err := ad.Start(t.Context(), ExecutionRequest{Role: RoleReviewer, StructuredReview: true, AttemptID: "a", Goal: strings.Repeat("long ", 40000), Workspace: dir, WorktreePath: dir, EvidenceDir: "/proof/att/own"})
	if err != nil {
		t.Fatal(err)
	}
	status, err := ad.Wait(t.Context(), handle)
	if err != nil || status.State != "completed" || !strings.Contains(status.Error, "a tool was denied") {
		t.Fatalf("result = %+v, %v", status, err)
	}
	args, _ := os.ReadFile(filepath.Join(dir, "args"))
	if !strings.HasPrefix(string(args), "--mode plan --add-dir /proof/att ") || !strings.Contains(string(args), "one refused call ends this run") {
		t.Fatalf("args = %.200s", args)
	}
	if len(args) > 128<<10 || !strings.Contains(string(args), "Lana left out a part") {
		t.Fatalf("%d bytes for one command", len(args))
	}
}

func TestUnreadableReviewQuestion(t *testing.T) {
	incomplete := errors.New("invalid lana-review: missing item result")
	for name, tc := range map[string]struct{ answer, failure, want string }{
		"empty with a reason": {"", "antigravity returned empty output: a tool was denied", "The reviewer stopped without an answer: A tool was denied."},
		"empty":               {" ", "", "The reviewer stopped without an answer and gave no reason."},
		"incomplete":          {"```lana-review\n{}\n```", "", "The result of the reviewer is not complete: Missing item result."},
		"only words":          {strings.Repeat("x", 500) + " I think it is fine", "", `holds no result. It ends with: "xxx`},
	} {
		got := unreadableReviewQuestion(tc.answer, tc.failure, incomplete)
		if !strings.Contains(got, tc.want) || !strings.Contains(got, "accept the work without it") {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// Each try of a review adds results. The prompt must not grow with them.
func TestReviewPromptKeepsTheLastResults(t *testing.T) {
	task := Task{}
	add := func(gate, status, out string) {
		task.Checks = append(task.Checks, CheckRecord{NodeID: "review", Kind: "automated_check", GateID: gate, Status: status, Observed: out})
	}
	for range 8 {
		add("a", "failed", "old "+strings.Repeat("o", 8000))
		add("b", "passed", strings.Repeat("p", 8000)+" end")
	}
	add("a", "passed", "new")
	got := task.promptChecks()
	if len(got) != 2 || got[0].GateID != "b" || !strings.HasSuffix(got[0].Observed, " end") || got[1].Observed != "new" {
		t.Fatalf("%d checks", len(got))
	}
	if n := len(task.reviewPrompt()); n > 10_000 {
		t.Fatalf("the prompt has %d bytes", n)
	}
	if len(task.Checks) != 17 || len(task.Checks[1].Observed) < 8000 {
		t.Fatal("the stored results changed")
	}
}
