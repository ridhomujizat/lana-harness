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

// meteredLLM has a second account that costs money for each call.
type meteredLLM struct{ poolLLM }

func (meteredLLM) Kind(name string) (string, bool) {
	if name == "mock" || name == "metered" {
		return "openai_compat", true
	}
	return core.AntigravityKind, true
}

// The address of a pool names no account, so it is no consent to pay. Only an
// account that the user chose by its own name may cost money.
func TestProjectTaskNeverTakesAPaidAccountFromThePool(t *testing.T) {
	accounts := map[string]core.ProviderConfig{"metered": {Kind: core.AntigravityKind}}
	for _, c := range []struct {
		name, model, want string
		pool              []string
		project           bool
		fail              string
	}{
		{name: "paid account first", model: "antigravity/m", pool: []string{"metered", "antigravity"}, project: true, want: "reply from antigravity"},
		{name: "plan used up", model: "antigravity/m", pool: []string{"metered", "antigravity"}, project: true, fail: "antigravity"},
		{name: "only paid accounts", model: "antigravity/m", pool: []string{"metered"}, project: true},
		{name: "chosen by name", model: "metered/m", pool: []string{"metered", "antigravity"}, project: true, want: "reply from metered"},
		{name: "chat", model: "antigravity/m", pool: []string{"metered", "antigravity"}, want: "reply from metered"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, rt, s, _ := agyHarness(t, mock.Script{Responses: []mock.Response{textResponse("paid answer")}},
				map[string]core.AgentConfig{"assistant": {Model: c.model}}, accounts, c.pool)
			h.reg.llm = meteredLLM{h.reg.llm.(poolLLM)}
			if c.fail != "" {
				s.setFail(c.fail, core.ErrorClassQuota)
			}
			if c.project {
				info, err := h.store.Create(t.Context(), core.NewSession{Agent: "assistant", Channel: "orchestration", Project: "p", Workspace: h.ws})
				if err != nil {
					t.Fatal(err)
				}
				h.info = info
			}
			got := h.run(t, "hi")
			if got.Text != c.want {
				t.Errorf("answer %q, want %q", got.Text, c.want)
			}
			if c.want == "" && got.Err == nil {
				t.Error("the step must fail and say why")
			}
			for _, turn := range rt.recorded() {
				if turn.Config.Account == "metered" && c.want != "reply from metered" {
					t.Error("the paid account ran")
				}
			}
		})
	}
}
