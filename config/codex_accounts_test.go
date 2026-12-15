package config

import (
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
)

// REQ-CDX-001, AC-CDX-001: the built-in codex account exists without a
// [providers.codex] table, and "codex/<model>" is a known address.
func TestCodexBuiltinWithoutTable(t *testing.T) {
	res, err := loadAgentKeys(t, "[agents.a]\nmodel = \"codex/gpt-6.2-sol\"\n")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if _, ok := res.Config.Providers[core.CodexProvider]; ok {
		t.Fatal("the built-in codex account was configured")
	}
}

// REQ-CDX-001: a named codex account loads with an empty home and the Codex
// keys; it never gets a default api_key_env.
func TestCodexAccountConfig(t *testing.T) {
	res, err := loadAgentKeys(t, `[providers.codex-2]
kind = "codex"
label = "Work"
priority = 10
timeout = "5m"
stream_idle_timeout = "1m"
`)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	work := res.Config.Providers["codex-2"]
	if work.Kind != core.CodexKind || work.Home != "" || work.Label != "Work" ||
		work.Priority == nil || *work.Priority != 10 || work.APIKeyEnv != "" {
		t.Fatalf("codex-2 = %+v", work)
	}
}

// REQ-CDX-001: the built-in table may omit kind and holds its label,
// priority, and disabled.
func TestCodexBuiltinTable(t *testing.T) {
	res, err := loadAgentKeys(t, "[providers.codex]\nlabel = \"Mine\"\ndisabled = true\npriority = 5\n")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	builtin := res.Config.Providers[core.CodexProvider]
	if builtin.Kind != "" || builtin.Label != "Mine" || !builtin.Disabled ||
		builtin.Priority == nil || *builtin.Priority != 5 {
		t.Fatalf("built-in = %+v", builtin)
	}
	// An explicit empty kind on the built-in table means codex too.
	if _, err := loadAgentKeys(t, "[providers.codex]\nkind = \"\"\nlabel = \"Mine\"\n"); err != nil {
		t.Fatalf("empty kind: %v", err)
	}
}

// REQ-CDX-001: a codex table rejects every key of another kind, rejects a home
// on the built-in account, and checks the label and home like other accounts.
func TestCodexAccountRules(t *testing.T) {
	account := "[providers.codex-2]\nkind = \"codex\"\n"
	cases := []struct {
		name, table, key, msg string
	}{
		{"api_key_env", account + "api_key_env = \"K\"\n", "providers.codex-2.api_key_env", "not allowed for kind codex"},
		{"api_key_envs", account + "api_key_envs = [\"K\"]\n", "providers.codex-2.api_key_envs", "not allowed for kind codex"},
		{"base_url", account + "base_url = \"https://x\"\n", "providers.codex-2.base_url", "not allowed for kind codex"},
		{"headers", account + "headers = { a = \"b\" }\n", "providers.codex-2.headers", "not allowed for kind codex"},
		{"config_dir", account + "config_dir = \"/x\"\n", "providers.codex-2.config_dir", "not allowed for kind codex"},
		{"binary", account + "binary = \"/bin/codex\"\n", "providers.codex-2.binary", "not allowed for kind codex"},
		{"auth", account + "auth = \"subscription\"\n", "providers.codex-2.auth", "not allowed for kind codex"},
		{"thinking_format", account + "thinking_format = \"none\"\n", "providers.codex-2.thinking_format", "not allowed for kind codex"},
		{"allow_scheduled", account + "allow_scheduled = true\n", "providers.codex-2.allow_scheduled", "not allowed for kind codex"},
		{"unknown key", account + "colour = \"red\"\n", "providers.codex-2.colour", "unknown key"},
		{"label length", account + "label = \"" + strings.Repeat("x", 61) + "\"\n", "providers.codex-2.label", "at most 60 characters"},
		{"label type", account + "label = 3\n", "providers.codex-2.label", "string"},
		{"home relative", account + "home = \"codex/x\"\n", "providers.codex-2.home", "absolute path"},
		{"home type", account + "home = 3\n", "providers.codex-2.home", "string"},
		{"priority negative", account + "priority = -1\n", "providers.codex-2.priority", "0 or more"},
		{"named kind empty", "[providers.codex-2]\nkind = \"\"\n", "providers.codex-2.kind", "invalid value"},
		{"built-in kind", "[providers.codex]\nkind = \"deepseek\"\n", "providers.codex", "codex is built in"},
		{"built-in home", "[providers.codex]\nkind = \"codex\"\nhome = \"/x\"\n", "providers.codex.home", "not allowed for the built-in account"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			errs := agentKeyErrors(t, tc.table)
			e := findError(errs, tc.key)
			if e == nil || !strings.Contains(e.Msg, tc.msg) {
				t.Fatalf("want %s %q, got %v", tc.key, tc.msg, errs)
			}
		})
	}
}
