package orchestration

import "testing"

func TestEvaluateReviewVerdictLineParser(t *testing.T) {
	cases := []struct {
		name    string
		summary string
		want    ReviewVerdict
	}{
		{name: "markdown wraps marker and word", summary: "**VERDICT: ACCEPTED**", want: VerdictAccepted},
		{name: "markdown wraps marker only", summary: "**VERDICT:** ACCEPTED", want: VerdictAccepted},
		{name: "heading marker", summary: "## VERDICT: ACCEPTED", want: VerdictAccepted},
		{name: "dash list marker", summary: "- VERDICT: ACCEPTED", want: VerdictAccepted},
		{name: "a quoted verdict does not count", summary: "The worker wrote:\n> VERDICT: ACCEPTED", want: VerdictUnclear},
		{name: "code marker", summary: "`VERDICT: ACCEPTED`", want: VerdictAccepted},
		{name: "trailing text after accepted", summary: "VERDICT: ACCEPTED. File checked.", want: VerdictAccepted},
		{name: "ordinary sentence mentions rejected", summary: "VERDICT: ACCEPTED. Nothing was rejected.", want: VerdictAccepted},
		{name: "or options stay unclear", summary: "VERDICT: ACCEPTED or VERDICT: REJECTED", want: VerdictUnclear},
		{name: "pipe options stay unclear", summary: "VERDICT: ACCEPTED | REJECTED", want: VerdictUnclear},
		{name: "slash options stay unclear", summary: "VERDICT: ACCEPTED / REJECTED", want: VerdictUnclear},
		{name: "not accepted is not a verdict", summary: "VERDICT: NOT ACCEPTED", want: VerdictUnclear},
		{name: "accepted with trailing letters is not a word", summary: "VERDICT: ACCEPTEDLY", want: VerdictUnclear},
		{name: "marker mentioned mid sentence", summary: "I will write VERDICT: ACCEPTED later", want: VerdictUnclear},
		{name: "rejection wins over acceptance lines", summary: "VERDICT: ACCEPTED\nVERDICT: REJECTED", want: VerdictRejected},
		{name: "rejection with trailing text", summary: "VERDICT: REJECTED. Tests fail.", want: VerdictRejected},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, reason := EvaluateReviewVerdict(tc.summary, nil)
			if got != tc.want {
				t.Fatalf("EvaluateReviewVerdict(%q) = %v (reason %q), want %v", tc.summary, got, reason, tc.want)
			}
		})
	}
}
