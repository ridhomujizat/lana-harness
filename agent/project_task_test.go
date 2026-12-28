package agent

import (
	"slices"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/providers/mock"
)

// kindLLM also knows the kind of the paid API provider, as the router does.
type kindLLM struct{ poolLLM }

func (kindLLM) Kind(name string) (string, bool) {
	if name == "mock" {
		return "openai_compat", true
	}
	return core.AntigravityKind, true
}

// A step of a Project task whose plan is used up fails with the quota error,
// so the task can wait. An ordinary chat keeps its paid fallback.
func TestProjectTaskDoesNotFallBackToPaidCredit(t *testing.T) {
	for _, project := range []bool{true, false} {
		h, _, s, _ := agyHarness(t, mock.Script{Responses: []mock.Response{textResponse("paid answer")}},
			map[string]core.AgentConfig{"assistant": {Model: "antigravity/gemini-4-neon-high", Fallback: []string{"mock:m"}}}, nil, []string{"antigravity"})
		h.reg.llm = kindLLM{h.reg.llm.(poolLLM)}
		s.setFail("antigravity", core.ErrorClassQuota)
		if project {
			info, err := h.store.Create(t.Context(), core.NewSession{Agent: "assistant", Channel: "orchestration", Project: "p", Workspace: h.ws})
			if err != nil {
				t.Fatal(err)
			}
			h.info = info
		}
		got := h.run(t, "hi")
		if project && (got.Text != "" || got.Err == nil || got.Err.Class != core.ErrorClassQuota) {
			t.Errorf("project task: %+v", got)
		}
		if !project && got.Text != "paid answer" {
			t.Errorf("chat: %+v", got)
		}
		if n := slices.Index(kinds(h.events(t)), core.KindTurnEnd); n < 0 {
			t.Error("the turn did not end")
		}
	}
}
