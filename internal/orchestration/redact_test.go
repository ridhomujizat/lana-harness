package orchestration

import (
	"strings"
	"testing"
)

func TestRedactTakesOnlyTheSecret(t *testing.T) {
	key := "A1b2C3d4E5f6G7h8I9j0"
	for in, want := range map[string]string{
		"class task-card, risk-free disk-usage": "class task-card, risk-free disk-usage",
		"run with sk-" + key + " now":           "run with [REDACTED] now",
		"ghp_" + key:                            "[REDACTED]",
		`{"cmd":"x --token=` + key + `","n":1}`: `{"cmd":"x --token=[REDACTED]","n":1}`,
		"API_KEY=abc PORT=80":                   "API_KEY=[REDACTED] PORT=80",
		`password="hunter2" ok`:                 `password="[REDACTED]" ok`,
		"Authorization: Bearer " + key + "\nok": "Authorization: Bearer [REDACTED]\nok",
		"":                                      "",
	} {
		if got := RedactSensitive(in); got != want {
			t.Errorf("%q\n got %q\nwant %q", in, got, want)
		}
	}
	plan := "Plan:\n```lana-plan\n" + `{"summary":"x","steps":[{"id":"a","title":"A","goal":"style .task-card, use token=abc","profile":"p"}]}` + "\n```"
	d, err := parsePlanDraft(RedactSensitive(plan))
	if err != nil || len(d.Steps) != 1 || !strings.Contains(d.Steps[0].Goal, ".task-card") || strings.Contains(d.Steps[0].Goal, "abc") {
		t.Fatalf("%+v %v", d, err)
	}
}
