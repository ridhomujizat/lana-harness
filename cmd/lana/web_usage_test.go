package main

import (
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/routerdb"
	"github.com/ridhomujizat/lana-harness/internal/usage"
)

// TestRouterCallRow covers the Call -> Row conversion of REQ-USG-004.
func TestRouterCallRow(t *testing.T) {
	at := time.Date(2026, 12, 9, 14, 37, 12, 0, time.UTC)
	cost := 0.42
	call := routerdb.Call{
		ID: 7, At: at, Provider: "anthropic", Agent: "assistant", SessionID: "sess",
		Model: "claude-opus-5", InputTokens: 100, CachedTokens: 30, OutputTokens: 20, CostUSD: &cost,
	}
	row, ok := routerCallRow(call)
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
}

// TestRouterCallRowUnpriced covers a record without a price: it counts its
// tokens and marks the cost partial through Unpriced.
func TestRouterCallRowUnpriced(t *testing.T) {
	call := routerdb.Call{
		ID: 8, At: time.Now(), Provider: "anthropic", SessionID: "sess",
		InputTokens: 50, CachedTokens: 10, OutputTokens: 5,
	}
	row, ok := routerCallRow(call)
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
	row, ok := routerCallRow(call)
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
		if _, ok := routerCallRow(routerdb.Call{Provider: provider}); ok {
			t.Fatalf("provider %q was not skipped", provider)
		}
	}
}

// TestRouterCallRowSkipsProxy covers proxied dsh/cmd calls, whose tokens are
// counted from the source history instead.
func TestRouterCallRowSkipsProxy(t *testing.T) {
	call := routerdb.Call{
		ID: 11, At: time.Now(), Source: routerProxySource, Provider: "deepseek",
		SessionID: "sess", Model: "deepseek-v4-flash", InputTokens: 10, OutputTokens: 5,
	}
	if _, ok := routerCallRow(call); ok {
		t.Fatal("proxied call was counted by the router fold")
	}
	// A normal Lana source is still counted.
	if _, ok := routerCallRow(routerdb.Call{ID: 12, Source: "user", InputTokens: 1}); !ok {
		t.Fatal("non-proxy call was skipped")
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
