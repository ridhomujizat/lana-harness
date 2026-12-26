package orchestration

import (
	"strings"
	"testing"
)

func TestReassignForgetsTheOldTool(t *testing.T) {
	stages := []Stage{{ID: StageInProgress, RolePolicies: map[string]*RolePolicy{RoleWorker: {Choices: []StageChoice{{ID: "fast", ProfileID: "claude-code", ModelID: "haiku"}}}}}}
	for choice, profile := range map[string]string{"claude-code": "claude-code", "fast": ""} {
		n := PlanNode{ID: "w", Kind: "work", Role: RoleWorker, StageID: StageInProgress, ChoiceID: "codex", ProfileID: "codex", ProviderID: "codex", ModelID: "gpt", Effort: "low", AccountRef: "a", DeviceID: "nixos"}
		n.reassign(choice, stages)
		if n.ChoiceID != choice || !n.Pinned || n.ProfileID != profile || n.ProviderID+n.ModelID+n.Effort+n.AccountRef != "" || n.DeviceID != "nixos" {
			t.Errorf("%s: %+v", choice, n)
		}
	}
}

func TestErrorLines(t *testing.T) {
	prompt := strings.Repeat("the whole prompt ", 500)
	if got := errorLines("OpenAI Codex\n" + prompt + "\nERROR: model not found\nERROR: model not found\n"); got != "ERROR: model not found" {
		t.Errorf("got %q", got)
	}
	if got := errorLines(prompt + "\npermission denied\n"); len(got) > 1600 || !strings.HasSuffix(got, "permission denied") {
		t.Errorf("got %d bytes", len(got))
	}
	if got := errorLines(" short \n"); got != "short" {
		t.Errorf("got %q", got)
	}
}
