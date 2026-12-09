package main

import (
	"math"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/routerdb"
	"github.com/ridhomujizat/lana-harness/internal/usage"
	"github.com/ridhomujizat/lana-harness/providers/commandcode"
)

// costClose reports whether two costs are equal within rounding error.
func costClose(a, b float64) bool {
	return math.Abs(a-b) < 1e-9
}

// TestRouterCallRow covers the Call -> Row conversion of REQ-USG-004.
func TestRouterCallRow(t *testing.T) {
	at := time.Date(2026, 12, 9, 14, 37, 12, 0, time.UTC)
	cost := 0.42
	call := routerdb.Call{
		ID: 7, At: at, Provider: "anthropic", Agent: "assistant", SessionID: "sess",
		Model: "claude-opus-5", InputTokens: 100, CachedTokens: 30, OutputTokens: 20, CostUSD: &cost,
	}
	row, ok := routerCallRow(call, "anthropic", nil)
	if !ok {
		t.Fatal("priced call was skipped")
	}
	want := usage.Row{
		Hour:      time.Date(2026, 12, 9, 14, 0, 0, 0, time.UTC).UnixMilli(),
		Source:    usage.SourceLana,
		Session:   "sess",
		Project:   "assistant",
		Model:     "claude-opus-5",
		Input:     70,
		CacheRead: 30,
		Output:    20,
		Calls:     1,
		CostUSD:   0.42,
	}
	if row != want {
		t.Fatalf("row = %+v, want %+v", row, want)
	}
	if row.Priced {
		t.Fatal("a given cost_usd must not be marked Priced")
	}
}

// TestRouterCallRowUnpriced covers a record without a price: it counts its
// tokens and marks the cost partial through Unpriced.
func TestRouterCallRowUnpriced(t *testing.T) {
	call := routerdb.Call{
		ID: 8, At: time.Now(), Provider: "anthropic", SessionID: "sess",
		InputTokens: 50, CachedTokens: 10, OutputTokens: 5,
	}
	row, ok := routerCallRow(call, "anthropic", nil)
	if !ok {
		t.Fatal("unpriced call was skipped")
	}
	if row.CostUSD != 0 || row.Unpriced != 55 {
		t.Fatalf("row = %+v, want cost 0 and unpriced 55", row)
	}
	if row.Input != 40 || row.CacheRead != 10 {
		t.Fatalf("row tokens = %+v", row)
	}
}

// TestRouterCallRowClampsInput covers cached tokens above the input tokens: the
// input never goes negative.
func TestRouterCallRowClampsInput(t *testing.T) {
	call := routerdb.Call{ID: 9, At: time.Now(), Provider: "anthropic", InputTokens: 10, CachedTokens: 40}
	row, ok := routerCallRow(call, "anthropic", nil)
	if !ok {
		t.Fatal("call was skipped")
	}
	if row.Input != 0 || row.CacheRead != 40 {
		t.Fatalf("row = %+v, want input 0 and cache read 40", row)
	}
}

// TestRouterCallRowSkipsLegacyRuntime covers the legacy runtime provider names,
// which the runtime's own history counts instead.
func TestRouterCallRowSkipsLegacyRuntime(t *testing.T) {
	for _, provider := range []string{"claude-agent", "claude-code"} {
		if _, ok := routerCallRow(routerdb.Call{Provider: provider}, "", nil); ok {
			t.Fatalf("provider %q was not skipped", provider)
		}
	}
}

// TestRouterCallRowProxy covers a proxied call (REQ-USG-014): source proxy and
// project = the proxy key's name.
func TestRouterCallRowProxy(t *testing.T) {
	at := time.Date(2026, 12, 9, 14, 37, 12, 0, time.UTC)
	call := routerdb.Call{
		ID: 11, At: at, Source: "proxy", Agent: "proxy:k_1", Provider: "deepseek",
		SessionID: "sess", Model: "deepseek-v4-flash", InputTokens: 10, OutputTokens: 5,
	}
	row, ok := routerCallRow(call, "", map[string]string{"k_1": "pentes"})
	if !ok {
		t.Fatal("proxy call was skipped")
	}
	if row.Source != usage.SourceProxy {
		t.Fatalf("source = %q, want %q", row.Source, usage.SourceProxy)
	}
	if row.Project != "pentes" {
		t.Fatalf("project = %q, want the key name", row.Project)
	}
	if row.Model != "deepseek-v4-flash" {
		t.Fatalf("model = %q, want the call model", row.Model)
	}
}

// TestRouterCallRowProxyFallbacks covers the project fallbacks: the key id when
// the key is gone, and "proxy" when the call has no key id.
func TestRouterCallRowProxyFallbacks(t *testing.T) {
	call := routerdb.Call{ID: 12, At: time.Now(), Source: "proxy", Agent: "proxy:k_gone", InputTokens: 1}
	row, ok := routerCallRow(call, "", map[string]string{})
	if !ok || row.Project != "k_gone" {
		t.Fatalf("missing-key project = %q, ok = %v, want the key id", row.Project, ok)
	}
	for _, agent := range []string{"", "proxy:", "someone"} {
		call.Agent = agent
		row, ok := routerCallRow(call, "", nil)
		if !ok || row.Project != "proxy" {
			t.Fatalf("agent %q project = %q, ok = %v, want proxy", agent, row.Project, ok)
		}
	}
}

// TestRouterCallRowCommandCodeModel covers the commandcode model prefix
// (REQ-USG-015), without doubling a prefix that is already there.
func TestRouterCallRowCommandCodeModel(t *testing.T) {
	call := routerdb.Call{ID: 13, At: time.Now(), Provider: "commandcode", Model: "deepseek/deepseek-v4.1-flash"}
	row, ok := routerCallRow(call, commandcode.Kind, nil)
	if !ok {
		t.Fatal("commandcode call was skipped")
	}
	if row.Model != "commandcode/deepseek/deepseek-v4.1-flash" {
		t.Fatalf("model = %q, want the commandcode prefix", row.Model)
	}
	call.Model = "commandcode/deepseek-v4.1-flash"
	row, _ = routerCallRow(call, commandcode.Kind, nil)
	if row.Model != "commandcode/deepseek-v4.1-flash" {
		t.Fatalf("model = %q, want no double prefix", row.Model)
	}
}

// TestRouterCallRowTableCost covers a call without cost_usd (REQ-USG-015): a
// priced model gets a table cost and Priced true, an unknown model stays
// unpriced.
func TestRouterCallRowTableCost(t *testing.T) {
	call := routerdb.Call{
		ID: 14, At: time.Now(), Provider: "deepseek", Model: "deepseek-v4-flash",
		InputTokens: 1_000_000, OutputTokens: 1_000_000,
	}
	row, ok := routerCallRow(call, "", nil)
	if !ok {
		t.Fatal("priced call was skipped")
	}
	if !row.Priced || !costClose(row.CostUSD, 1.20+0.30) || row.Unpriced != 0 {
		t.Fatalf("row = %+v, want Priced and cost %.2f", row, 1.50)
	}
	call.Model = "unknown-model"
	row, _ = routerCallRow(call, "", nil)
	if row.Priced || row.CostUSD != 0 || row.Unpriced != 2_000_000 {
		t.Fatalf("row = %+v, want unpriced tokens", row)
	}
}

// TestRuntimeProviderKind covers the provider kind skip rule of REQ-USG-004.
func TestRuntimeProviderKind(t *testing.T) {
	for _, kind := range []string{core.ClaudeCodeKind, core.AntigravityKind} {
		if !runtimeProviderKind(kind) {
			t.Fatalf("kind %q was not skipped", kind)
		}
	}
	for _, kind := range []string{"", "anthropic", "custom"} {
		if runtimeProviderKind(kind) {
			t.Fatalf("kind %q was skipped", kind)
		}
	}
}

// TestUsageEnvFunc covers every branch of REQ-USG-005 and its precedence.
func TestUsageEnvFunc(t *testing.T) {
	runtimeIDs := map[string]struct{}{"runtime-session": {}}
	workbenchIDs := map[string]struct{}{"wb-session": {}}
	env := usageEnvFunc(runtimeIDs, workbenchIDs)

	cases := []struct {
		name string
		row  usage.Row
		want string
	}{
		{"lana source beats everything", usage.Row{Source: usage.SourceLana, Session: "wb-session"}, usage.EnvLana},
		{"lana home flag is lana", usage.Row{Source: usage.SourceAgy, LanaHome: true, Session: "wb-session"}, usage.EnvLana},
		{"proxy row is terminal", usage.Row{Source: usage.SourceProxy, Session: "ghost"}, usage.EnvTerminal},
		{"proxy beats runtime id", usage.Row{Source: usage.SourceProxy, Session: "runtime-session"}, usage.EnvTerminal},
		{"proxy beats workbench id", usage.Row{Source: usage.SourceProxy, Session: "wb-session"}, usage.EnvTerminal},
		{"runtime id is lana", usage.Row{Source: usage.SourceClaude, Session: "runtime-session"}, usage.EnvLana},
		{"workbench id is workbench", usage.Row{Source: usage.SourceClaude, Session: "wb-session"}, usage.EnvWorkbench},
		{"runtime id beats workbench id", usage.Row{Source: usage.SourceClaude, Session: "runtime-session"}, usage.EnvLana},
		{"unknown session is terminal", usage.Row{Source: usage.SourceClaude, Session: "ghost"}, usage.EnvTerminal},
	}
	for _, c := range cases {
		if got := env(c.row); got != c.want {
			t.Fatalf("%s: env = %q, want %q", c.name, got, c.want)
		}
	}
}

// TestUsageEnvFuncBothIDs covers a session id that is in both maps: the runtime
// id wins.
func TestUsageEnvFuncBothIDs(t *testing.T) {
	both := map[string]struct{}{"shared": {}}
	env := usageEnvFunc(both, both)
	if got := env(usage.Row{Source: usage.SourceClaude, Session: "shared"}); got != usage.EnvLana {
		t.Fatalf("env = %q, want %q", got, usage.EnvLana)
	}
}
