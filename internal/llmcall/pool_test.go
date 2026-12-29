package llmcall

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
)

// poolRegistry is a stub registry that knows the subscription pools.
type poolRegistry struct {
	stubRegistry
	pools map[string][]string
}

func (r poolRegistry) PoolAccounts(runtime string) []string { return r.pools[runtime] }

// Spec 75 REQ-PAF-001: a pooled address (the built-in account) expands to one
// target per pooled account with the same model; a pinned account, a native
// target, an empty pool, and a registry without pools stay as they are.
func TestPool(t *testing.T) {
	reg := poolRegistry{pools: map[string][]string{
		Antigravity: {"agy-3", "antigravity", "agy-2", "agy-3"},
		ClaudeCode:  {"claude-code", "claude-b"},
	}}
	got := Pool(reg, core.LLMTarget{Provider: Antigravity, Model: "gemini-4-neon-high"})
	want := []core.LLMTarget{{Provider: "agy-3", Model: "gemini-4-neon-high"}, {Provider: "antigravity", Model: "gemini-4-neon-high"}, {Provider: "agy-2", Model: "gemini-4-neon-high"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("antigravity pool = %+v", got)
	}
	if got := Pool(reg, core.LLMTarget{Provider: ClaudeCode, Model: "opus"}); len(got) != 2 || got[1] != (core.LLMTarget{Provider: "claude-b", Model: "opus"}) {
		t.Fatalf("claude pool = %+v", got)
	}
	for _, target := range []core.LLMTarget{{Provider: "agy-2", Model: "m"}, {Provider: "ds", Model: "deepseek-flash"}} {
		if got := Pool(reg, target); len(got) != 1 || got[0] != target {
			t.Fatalf("Pool(%+v) = %+v", target, got)
		}
	}
	empty := poolRegistry{}
	if got := Pool(empty, core.LLMTarget{Provider: Antigravity, Model: "m"}); len(got) != 1 || got[0].Provider != Antigravity {
		t.Fatalf("empty pool = %+v", got)
	}
	if got := Pool(stubRegistry{}, core.LLMTarget{Provider: ClaudeCode, Model: "m"}); len(got) != 1 || got[0].Provider != ClaudeCode {
		t.Fatalf("no pools = %+v", got)
	}
}

// REQ-AGY-001: a named account's HOME is home with ~ and $LANA_HOME expanded,
// else $LANA_HOME/antigravity/<name>; the built-in account keeps the daemon's.
func TestAntigravityHomeDir(t *testing.T) {
	home := t.TempDir()
	if got := AntigravityHomeDir(home, Antigravity, core.ProviderConfig{Home: "/x"}); got != "" {
		t.Fatalf("built-in = %q", got)
	}
	if got := AntigravityHomeDir(home, "agy-2", core.ProviderConfig{}); got != filepath.Join(home, "antigravity", "agy-2") {
		t.Fatalf("default = %q", got)
	}
	if got := AntigravityHomeDir(home, "agy-2", core.ProviderConfig{Home: "$LANA_HOME/h/2"}); got != filepath.Join(home, "h", "2") {
		t.Fatalf("lana home = %q", got)
	}
	if got := AntigravityHomeDir(home, "agy-2", core.ProviderConfig{Home: "rel"}); got != filepath.Join(home, "rel") {
		t.Fatalf("relative = %q", got)
	}
	if got := AntigravityHomeDir(home, "agy-2", core.ProviderConfig{Home: "/abs/agy"}); got != "/abs/agy" {
		t.Fatalf("absolute = %q", got)
	}
}

// paidRegistry knows the kind of each provider, as the router does.
type paidRegistry struct {
	stubRegistry
	kinds map[string]string
	auth  map[string]string
}

func (r paidRegistry) Kind(name string) (string, bool) { k, ok := r.kinds[name]; return k, ok }

func (r paidRegistry) ClaudeCodeAccount(name string) (core.ProviderConfig, bool) {
	return core.ProviderConfig{Kind: ClaudeCode, Auth: r.auth[name]}, r.kinds[name] == ClaudeCode
}

// A plan never moves to paid credit by itself. Paid work that somebody chose
// keeps its fallbacks.
func TestWithoutPaidSwitch(t *testing.T) {
	reg := paidRegistry{
		kinds: map[string]string{"claude-code": ClaudeCode, "claude-key": ClaudeCode, "codex": CodexProvider, "agy": Antigravity, "ds": "openai_compat"},
		auth:  map[string]string{"claude-key": core.RuntimeAuthAPIKey},
	}
	chain := func(names ...string) []core.LLMTarget {
		out := []core.LLMTarget{}
		for _, n := range names {
			out = append(out, core.LLMTarget{Provider: n, Model: "m"})
		}
		return out
	}
	for _, c := range [][2][]core.LLMTarget{
		{chain("claude-code", "claude-key", "ds", "codex", "agy"), chain("claude-code", "codex", "agy")},
		{chain("ds", "claude-key", "codex"), chain("ds", "claude-key", "codex")},
		{chain("claude-key", "ds"), chain("claude-key", "ds")},
		{chain(), chain()},
	} {
		if got := WithoutPaidSwitch(reg, c[0]); !reflect.DeepEqual(got, c[1]) {
			t.Errorf("%v gives %v", c[0], got)
		}
	}
}

type paidPool struct {
	paidRegistry
	pool []string
}

func (p paidPool) PoolAccounts(string) []string { return p.pool }

// The address of a pool is no consent to pay, whatever account comes first and
// also when the built-in account itself uses a key.
func TestPlanTargetsLeaveOutPaidAccounts(t *testing.T) {
	reg := func(pool ...string) paidPool {
		return paidPool{paidRegistry{
			kinds: map[string]string{"claude-code": ClaudeCode, "metered": ClaudeCode, "plan": ClaudeCode, "ds": "openai_compat"},
			auth:  map[string]string{"metered": core.RuntimeAuthAPIKey},
		}, pool}
	}
	names := func(list []core.LLMTarget) string {
		out := ""
		for _, t := range list {
			out += t.Provider + " "
		}
		return out
	}
	ownKey := reg("claude-code")
	ownKey.auth["claude-code"] = core.RuntimeAuthAPIKey
	both := reg("claude-code", "plan")
	both.auth["claude-code"] = core.RuntimeAuthAPIKey
	for _, c := range []struct {
		reg         paidPool
		head        string
		pool, chain string
		only        bool
	}{
		{reg("metered", "claude-code"), "claude-code", "claude-code ", "claude-code ", false},
		{reg("metered"), "claude-code", "", "", true},
		{reg("metered", "claude-code"), "metered", "metered ", "metered ds ", true},
		{ownKey, "claude-code", "", "", true},
		{both, "claude-code", "plan ", "claude-code ", false},
		{reg(), "ds", "ds ", "ds ds ", true},
	} {
		head := core.LLMTarget{Provider: c.head, Model: "m"}
		if got := names(PlanTargets(c.reg, head)); got != c.pool {
			t.Errorf("%s of %v: %q, want %q", c.head, c.reg.pool, got, c.pool)
		}
		if got := names(WithoutPaidSwitch(c.reg, []core.LLMTarget{head, {Provider: "ds", Model: "m"}})); got != c.chain {
			t.Errorf("chain of %s with %v: %q, want %q", c.head, c.reg.pool, got, c.chain)
		}
		if OnlyPaid(c.reg, head) != c.only {
			t.Errorf("%s of %v: only paid %v", c.head, c.reg.pool, !c.only)
		}
	}
}
