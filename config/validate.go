package config

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/agenthome"
	"github.com/ridhomujizat/lana-harness/internal/models"
	"github.com/ridhomujizat/lana-harness/internal/pattern"
)

var topKeys = []string{"agents", "channels", "combos", "devices", "knowledge", "mcp", "modules", "providers", "router", "routes", "teams", "update", "version", "web"}
var devicesKeys = []string{"allow_inbound", "lan_port", "use_linked"}
var providerKeys = []string{"allow_scheduled", "api_key_env", "api_key_envs", "auth", "base_url", "binary", "config_dir", "disabled", "headers", "home", "kind", "label", "pool", "priority", "stream_idle_timeout", "thinking_format", "timeout"}

// claudeAccountKeys are the keys of a [providers.<name>] table of kind
// "claude-code", a Claude Code account (API-CCT-010).
var claudeAccountKeys = []string{"allow_scheduled", "api_key_env", "auth", "binary", "config_dir", "disabled", "kind", "label", "pool", "priority"}

// antigravityAccountKeys are the keys of a [providers.<name>] table of kind
// "antigravity", an Antigravity account (API-AGY-002).
var antigravityAccountKeys = []string{"allow_scheduled", "binary", "disabled", "home", "kind", "label", "pool", "priority"}

// codexAccountKeys are the keys of a [providers.<name>] table of kind
// "codex", a ChatGPT (Codex) account (REQ-CDX-001).
var codexAccountKeys = []string{"disabled", "home", "kind", "label", "pool", "priority", "stream_idle_timeout", "timeout"}

// poolAccountKeys are the pool keys of spec 75 (REQ-PAF-001): allowed for
// every kind, API connections included (spec 80 REQ-ACP-002).
var poolAccountKeys = []string{"pool", "priority"}

// apiKeyPoolKinds are the API kinds that may list backup keys in
// api_key_envs (REQ-PAF-005).
var apiKeyPoolKinds = []string{"anthropic", "commandcode", "deepseek", "openai", "openai_compat", "openrouter"}

// builtinAccountRejectedKeys are the account keys the [providers.claude-code]
// table of the built-in account must not set (spec 39 revision 5,
// API-CCT-027): it always uses the owner's own Claude Code folder and has no
// label.
var builtinAccountRejectedKeys = []string{"config_dir", "label"}

// antigravityBuiltinRejectedKeys are the account keys the
// [providers.antigravity] table of the built-in account must not set
// (API-AGY-003): it always runs agy with the owner's own HOME and login and
// has no label.
var antigravityBuiltinRejectedKeys = []string{"home", "label"}

// antigravityProvider is the built-in account name of Antigravity
// (API-AGY-003): [providers.antigravity] never defines it.
const antigravityProvider = core.AntigravityKind

// codexProvider is the built-in account name of Codex (REQ-CDX-001): the
// account always exists and reads $CODEX_HOME, else ~/.codex.
const codexProvider = core.CodexProvider

var knowledgeKeys = []string{"agent", "auto_recall", "consolidate_at", "embedding_model", "embedding_provider", "journal", "path"}
var agentKeys = []string{"allow_scheduled", "api_key_env", "auth", "binary", "color", "compaction_headroom", "compaction_retain", "compaction_threshold", "context_files", "context_window", "defer_tools", "description", "disabled_tools", "display_name", "fallback", "max_steps", "max_tokens", "mcp", "memory_capture", "model", "permission", "prompt_file", "provider", "reasoning_effort", "rules", "runtime", "skill_write", "skills", "subagents", "title", "tools", "toolset", "vision", "workbench", "workspace", "workspace_only"}

// workbenchKeys are the keys of [agents.<name>.workbench] (API-WBA-001).
var workbenchKeys = []string{"agents", "answers", "enabled", "folders", "max_agents"}

// workbenchAgentKeys are the keys of one [[agents.<name>.workbench.agents]]
// row (API-WBA-001).
var workbenchAgentKeys = []string{"account", "id", "model", "permission"}

// claudeCodeRuntime is the runtime key of a Claude Agent (ADR 0018,
// API-CCR-001).
const claudeCodeRuntime = "claude-code"

// runtimeForbiddenKeys are the agent keys a legacy runtime = "claude-code"
// agent may not set: its model is the Claude Code address (API-CCT-002).
var runtimeForbiddenKeys = []string{"provider"}

// runtimeAuthModes are the accepted agents.<name>.auth values.
var runtimeAuthModes = []string{core.RuntimeAuthAPIKey, core.RuntimeAuthSubscription}

// effortMsg is the problem of a reasoning_effort that is not one token. Spec
// 76 (revision 2026-11-26): the value is the model's own level name, so any
// single token is accepted; a level the model does not list falls back to
// its default at call time.
const effortMsg = "must be one word of letters, digits, '-' or '_' (at most 20 characters)"

// runtimeNames are the accepted agents.<name>.runtime values: claude-code and
// any runtime registered with core.RegisterRuntime.
func runtimeNames() []string {
	names := []string{claudeCodeRuntime}
	for _, name := range core.RuntimeNames() {
		if !contains(names, name) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

var teamKeys = []string{"description", "discuss", "display_name", "extra_rounds", "lead", "learn", "members", "mode", "room_memory", "rounds", "share_summary", "telegram_all"}
var routeKeys = []string{"agent", "channel", "match"}
var mcpKeys = []string{"args", "command", "defer", "env", "headers", "url"}
var moduleKeys = []string{"after", "before", "config", "disabled", "id", "module"}
var webKeys = []string{"addr", "enabled", "open_browser", "remote"}

// webRemoteKeys are the keys of the [web.remote] table (REQ-RA-010).
var webRemoteKeys = []string{"allowed_logins", "confirm_with", "control_minutes", "enabled", "host", "idle_minutes", "max_age_hours", "notify_sign_in", "require_identity", "terminal"}

// webRemoteTerminals are the accepted [web.remote] terminal values
// (REQ-RA-030).
var webRemoteTerminals = []string{core.WebRemoteTerminalView, core.WebRemoteTerminalConfirm, core.WebRemoteTerminalFull}

// webRemoteConfirms are the accepted [web.remote] confirm_with values
// (REQ-RA-032).
var webRemoteConfirms = []string{core.WebRemoteConfirmPassword, core.WebRemoteConfirmPasswordOrTelegram}

// providerKinds are the accepted providers.<name>.kind values (API-RTR-001).
var providerKinds = []string{"anthropic", core.AntigravityKind, core.ClaudeCodeKind, core.CodexKind, "commandcode", "deepseek", "openai", "openai_compat", "openrouter"}

// embeddingKinds are the provider kinds that can serve knowledge embeddings
// (REQ-RTR-007).
var embeddingKinds = []string{"deepseek", "openai", "openai_compat", "openrouter"}

// comboKeys are the keys of [combos.<name>] (API-RTR-002).
var comboKeys = []string{"description", "models"}

// routerKeys are the keys of [router] (API-RTR-004).
var routerKeys = []string{"background_model", "claude_code_models", "cooldown", "proxy"}

// maxClaudeCodeModels is the longest accepted [router] claude_code_models.
const maxClaudeCodeModels = 50

// maxComboModels is the longest accepted combos.<name>.models list.
const maxComboModels = 10

// maxRouterCooldown is the longest accepted [router] cooldown.
const maxRouterCooldown = time.Hour

// comboNameRE is the accepted combo name (API-RTR-002).
var comboNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// updateKeys are the keys of [update] (API-UPD-001).
var updateKeys = []string{"channel", "check"}

// maxAgentDescription is the longest accepted agents.<name>.description, in
// characters (runes).
const maxAgentDescription = 120

// maxAgentTitle is the longest accepted agents.<name>.title, in characters
// (runes) (REQ-ROOM-009, API-ROOM-006).
const maxAgentTitle = 60

// maxAgentDisplayName is the longest accepted agents.<name>.display_name, in
// characters (runes).
const maxAgentDisplayName = 40

// maxTeamDescription is the longest accepted teams.<name>.description, in
// characters (runes).
const maxTeamDescription = 120

// maxTeamMembers is the largest accepted teams.<name>.members list.
const maxTeamMembers = 8

func validateLayer(ld layerData, file string, modules []string) []Error {
	var errs []Error
	m := ld.value
	at := func(key string) pos { return ld.positions[key] }
	add := func(key, msg string) {
		p := at(key)
		errs = append(errs, Error{File: file, Line: p.Line, Col: p.Col, Key: key, Msg: msg})
	}
	for _, key := range sortedKeys(m) {
		if !contains(topKeys, key) {
			add(key, unknownKeyMsg(key, topKeys))
		}
	}
	if v, ok := m["version"]; ok {
		n, ok := asInt(v)
		if !ok {
			add("version", typeMsg("integer", v))
		} else if n > maxSupportedVersion {
			add("version", fmt.Sprintf("config version %d is higher than the supported version (%d)", n, maxSupportedVersion))
		}
	}
	if raw, ok := m["providers"]; ok {
		table, ok := asMap(raw)
		if !ok {
			add("providers", typeMsg("table", raw))
		} else {
			for _, name := range sortedKeys(table) {
				path := "providers." + name
				val, ok := asMap(table[name])
				if !ok {
					add(path, typeMsg("table", table[name]))
					continue
				}
				validateProvider(val, path, add)
			}
		}
	}
	if raw, ok := m["agents"]; ok {
		table, ok := asMap(raw)
		if !ok {
			add("agents", typeMsg("table", raw))
		} else {
			for _, name := range sortedKeys(table) {
				path := "agents." + name
				val, ok := asMap(table[name])
				if !ok {
					add(path, typeMsg("table", table[name]))
					continue
				}
				validateAgent(val, path, add)
			}
		}
	}
	if raw, ok := m["teams"]; ok {
		table, ok := asMap(raw)
		if !ok {
			add("teams", typeMsg("table", raw))
		} else {
			for _, name := range sortedKeys(table) {
				path := "teams." + name
				if !agenthome.ValidName(name) {
					add(path, "name must match [a-z][a-z0-9_-]{0,31}")
				}
				val, ok := asMap(table[name])
				if !ok {
					add(path, typeMsg("table", table[name]))
					continue
				}
				validateTeam(val, path, add)
			}
		}
	}
	if raw, ok := m["routes"]; ok {
		list, ok := asSlice(raw)
		if !ok {
			add("routes", typeMsg("array", raw))
		} else {
			for i, item := range list {
				path := fmt.Sprintf("routes.%d", i)
				val, ok := asMap(item)
				if !ok {
					add(path, typeMsg("table", item))
					continue
				}
				validateRoute(val, path, add)
			}
		}
	}
	if raw, ok := m["mcp"]; ok {
		table, ok := asMap(raw)
		if !ok {
			add("mcp", typeMsg("table", raw))
		} else {
			for _, name := range sortedKeys(table) {
				path := "mcp." + name
				val, ok := asMap(table[name])
				if !ok {
					add(path, typeMsg("table", table[name]))
					continue
				}
				validateMCP(val, path, add)
			}
		}
	}
	if raw, ok := m["channels"]; ok {
		table, ok := asMap(raw)
		if !ok {
			add("channels", typeMsg("table", raw))
		} else {
			for _, name := range sortedKeys(table) {
				if _, ok := asMap(table[name]); !ok {
					add("channels."+name, typeMsg("table", table[name]))
				}
			}
		}
	}
	if raw, ok := m["modules"]; ok {
		list, ok := asSlice(raw)
		if !ok {
			add("modules", typeMsg("array", raw))
		} else {
			seen := map[string]int{}
			for i, item := range list {
				path := "modules." + strconv.Itoa(i)
				val, ok := asMap(item)
				if !ok {
					add(path, typeMsg("table", item))
					continue
				}
				if id, ok := val["id"].(string); ok && id != "" {
					if first, dup := seen[id]; dup {
						add(path+".id", fmt.Sprintf("id '%s' is already used on line %d", id, first))
					} else {
						p := at(path)
						seen[id] = p.Line
					}
				}
				validateModuleRow(val, path, modules, add)
			}
		}
	}
	if raw, ok := m["web"]; ok {
		table, ok := asMap(raw)
		if !ok {
			add("web", typeMsg("table", raw))
		} else {
			validateWeb(table, "web", add)
		}
	}
	if raw, ok := m["knowledge"]; ok {
		table, ok := asMap(raw)
		if !ok {
			add("knowledge", typeMsg("table", raw))
		} else {
			validateKnowledge(table, "knowledge", add)
		}
	}
	if raw, ok := m["update"]; ok {
		table, ok := asMap(raw)
		if !ok {
			add("update", typeMsg("table", raw))
		} else {
			validateUpdate(table, "update", add)
		}
	}
	if raw, ok := m["devices"]; ok {
		table, ok := asMap(raw)
		if !ok {
			add("devices", typeMsg("table", raw))
		} else {
			validateDevices(table, "devices", add)
		}
	}
	if raw, ok := m["combos"]; ok {
		table, ok := asMap(raw)
		if !ok {
			add("combos", typeMsg("table", raw))
		} else {
			for _, name := range sortedKeys(table) {
				path := "combos." + name
				if !comboNameRE.MatchString(name) {
					add(path, "name must match [a-z0-9][a-z0-9_-]{0,63}")
				}
				val, ok := asMap(table[name])
				if !ok {
					add(path, typeMsg("table", table[name]))
					continue
				}
				validateCombo(val, path, add)
			}
		}
	}
	if raw, ok := m["router"]; ok {
		table, ok := asMap(raw)
		if !ok {
			add("router", typeMsg("table", raw))
		} else {
			validateRouter(table, "router", add)
		}
	}
	return errs
}

// validateCombo checks the keys and types of one [combos.<name>] table
// (API-RTR-002). References to providers and combos are checked in
// validateEffective.
func validateCombo(v map[string]any, path string, add func(string, string)) {
	for _, key := range sortedKeys(v) {
		if !contains(comboKeys, key) {
			add(path+"."+key, unknownKeyMsg(key, comboKeys))
		}
	}
	if val, ok := v["description"]; ok {
		if _, ok := val.(string); !ok {
			add(path+".description", typeMsg("string", val))
		}
	}
	if val, ok := v["models"]; ok {
		if _, ok := asStringSlice(val); !ok {
			add(path+".models", typeMsg("array string", val))
		}
	}
}

// validateRouter checks the [router] table (API-RTR-004): proxy is a
// boolean, cooldown a duration from 0s to 1h.
func validateRouter(v map[string]any, path string, add func(string, string)) {
	for _, key := range sortedKeys(v) {
		if !contains(routerKeys, key) {
			add(path+"."+key, unknownKeyMsg(key, routerKeys))
		}
	}
	if val, ok := v["proxy"]; ok {
		if _, ok := val.(bool); !ok {
			add(path+".proxy", typeMsg("boolean", val))
		}
	}
	if val, ok := v["background_model"]; ok {
		if _, ok := val.(string); !ok {
			add(path+".background_model", typeMsg("string", val))
		}
	}
	if val, ok := v["claude_code_models"]; ok {
		list, ok := asStringSlice(val)
		if !ok {
			add(path+".claude_code_models", typeMsg("array string", val))
		} else {
			if len(list) > maxClaudeCodeModels {
				add(path+".claude_code_models", fmt.Sprintf("must list at most %d models", maxClaudeCodeModels))
			}
			seen := map[string]bool{}
			for i, id := range list {
				itemPath := fmt.Sprintf("%s.claude_code_models[%d]", path, i)
				switch {
				case id == "" || strings.TrimSpace(id) != id || strings.ContainsAny(id, " \t\r\n"):
					add(itemPath, fmt.Sprintf("invalid model ID %q", id))
				case strings.HasPrefix(id, "-"):
					add(itemPath, "a claude-code model must not start with '-'")
				case seen[id]:
					add(itemPath, fmt.Sprintf("model %q is listed twice", id))
				}
				seen[id] = true
			}
		}
	}
	if val, ok := v["cooldown"]; ok {
		s, ok := val.(string)
		if !ok {
			add(path+".cooldown", typeMsg("string", val))
			return
		}
		d, err := time.ParseDuration(s)
		switch {
		case err != nil:
			add(path+".cooldown", "invalid duration: "+s)
		case d < 0:
			add(path+".cooldown", "must not be negative, got "+s)
		case d > maxRouterCooldown:
			add(path+".cooldown", "must be at most 1h, got "+s)
		}
	}
}

func validateProvider(v map[string]any, path string, add func(string, string)) {
	kindValue, _ := v["kind"].(string)
	claude := kindValue == core.ClaudeCodeKind
	antigravity := kindValue == core.AntigravityKind
	// REQ-CDX-001: the built-in [providers.codex] table may leave kind empty;
	// its name then means codex.
	codex := kindValue == core.CodexKind || (kindValue == "" && path == "providers."+codexProvider)
	for _, key := range sortedKeys(v) {
		switch {
		case !contains(providerKeys, key):
			add(path+"."+key, unknownKeyMsg(key, providerKeys))
		case claude && !contains(claudeAccountKeys, key):
			add(path+"."+key, "not allowed for kind claude-code")
		case antigravity && !contains(antigravityAccountKeys, key):
			add(path+"."+key, "not allowed for kind antigravity")
		case codex && !contains(codexAccountKeys, key):
			add(path+"."+key, "not allowed for kind codex")
		case key == "api_key_envs" && kindValue != "" && !contains(apiKeyPoolKinds, kindValue):
			add(path+"."+key, "allowed only for API kinds ("+strings.Join(apiKeyPoolKinds, ", ")+")")
		case !claude && !antigravity && !codex && kindValue != "" && contains(claudeAccountKeys, key) && !contains([]string{"api_key_env", "disabled", "kind"}, key) && !contains(poolAccountKeys, key):
			add(path+"."+key, "allowed only for kind claude-code")
		case !claude && !antigravity && !codex && kindValue != "" && contains(antigravityAccountKeys, key) && !contains(claudeAccountKeys, key):
			add(path+"."+key, "allowed only for kind antigravity")
		}
	}
	if claude {
		validateClaudeAccount(v, path, add)
	}
	if antigravity {
		validateAntigravityAccount(v, path, add)
	}
	if codex {
		validateCodexAccount(v, path, add)
	}
	// Spec 80 (REQ-ACP-002): API connections take priority and pool too.
	validatePoolKeys(v, path, add)
	if contains(apiKeyPoolKinds, kindValue) {
		validateAPIKeyEnvs(v, path, add)
	}
	kind, ok := v["kind"]
	switch {
	case !ok && codex:
		// REQ-CDX-001: the built-in table may omit kind.
	case !ok:
		add(path+".kind", "is required")
	default:
		s, isString := kind.(string)
		switch {
		case !isString:
			add(path+".kind", typeMsg("string", kind))
		case s == "" && codex:
			// REQ-CDX-001: an empty kind on the built-in table means codex.
		case !contains(providerKinds, s):
			add(path+".kind", enumMsg(s, providerKinds))
		}
	}
	for _, key := range []string{"base_url", "api_key_env"} {
		if val, ok := v[key]; ok {
			if _, ok := val.(string); !ok {
				add(path+"."+key, typeMsg("string", val))
			}
		}
	}
	if val, ok := v["headers"]; ok {
		table, ok := asMap(val)
		if !ok {
			add(path+".headers", typeMsg("table", val))
		} else {
			for _, key := range sortedKeys(table) {
				if _, ok := table[key].(string); !ok {
					add(path+".headers."+key, typeMsg("string", table[key]))
				}
			}
		}
	}
	if val, ok := v["disabled"]; ok {
		if _, ok := val.(bool); !ok {
			add(path+".disabled", typeMsg("boolean", val))
		}
	}
	if val, ok := v["thinking_format"]; ok {
		s, ok := val.(string)
		if !ok {
			add(path+".thinking_format", typeMsg("string", val))
		} else if s != "" && !contains([]string{"deepseek", "none"}, s) {
			add(path+".thinking_format", enumMsg(s, []string{"deepseek", "none"}))
		}
	}
	for _, key := range []string{"timeout", "stream_idle_timeout"} {
		if val, ok := v[key]; ok {
			s, ok := val.(string)
			if !ok {
				add(path+"."+key, typeMsg("string", val))
			} else if d, err := time.ParseDuration(s); err != nil {
				add(path+"."+key, "invalid duration: "+s)
			} else if d <= 0 {
				add(path+"."+key, "must be greater than 0, got "+s)
			}
		}
	}
}

// validatePoolKeys checks the pool keys of a provider table: a Claude Code
// or Antigravity account (REQ-PAF-001) or an API connection (spec 80
// REQ-ACP-002). priority is an integer >= 0 and pool a boolean.
func validatePoolKeys(v map[string]any, path string, add func(string, string)) {
	if val, ok := v["priority"]; ok {
		n, isInt := asInt(val)
		switch {
		case !isInt:
			add(path+".priority", typeMsg("integer", val))
		case n < 0:
			add(path+".priority", fmt.Sprintf("must be 0 or more, got %d", n))
		case n > math.MaxInt32:
			add(path+".priority", fmt.Sprintf("must be at most %d, got %d", math.MaxInt32, n))
		}
	}
	if val, ok := v["pool"]; ok {
		if _, ok := val.(bool); !ok {
			add(path+".pool", typeMsg("boolean", val))
		}
	}
}

// validateAPIKeyEnvs checks the backup keys of an API provider
// (REQ-PAF-005): an array of secret names, each a valid env name, with no
// name listed twice or equal to api_key_env.
func validateAPIKeyEnvs(v map[string]any, path string, add func(string, string)) {
	val, ok := v["api_key_envs"]
	if !ok {
		return
	}
	list, ok := asSlice(val)
	if !ok {
		add(path+".api_key_envs", typeMsg("array string", val))
		return
	}
	seen := map[string]bool{}
	if first, _ := v["api_key_env"].(string); first != "" {
		seen[first] = true
	}
	for i, item := range list {
		itemPath := fmt.Sprintf("%s.api_key_envs.%d", path, i)
		name, ok := item.(string)
		switch {
		case !ok:
			add(itemPath, typeMsg("string", item))
		case !validEnvName(name):
			add(itemPath, fmt.Sprintf("%q is not a valid secret name (letters, digits, and _, not starting with a digit)", name))
		case seen[name]:
			add(itemPath, fmt.Sprintf("duplicate key %q", name))
		default:
			seen[name] = true
		}
	}
}

// validateClaudeAccount checks the Claude Code keys of a provider of kind
// "claude-code" (API-CCT-010).
func validateClaudeAccount(v map[string]any, path string, add func(string, string)) {
	for _, key := range []string{"auth", "binary", "config_dir"} {
		if val, ok := v[key]; ok {
			if _, ok := val.(string); !ok {
				add(path+"."+key, typeMsg("string", val))
			}
		}
	}
	if val, ok := v["allow_scheduled"]; ok {
		if _, ok := val.(bool); !ok {
			add(path+".allow_scheduled", typeMsg("boolean", val))
		}
	}
	auth, _ := v["auth"].(string)
	if auth != "" && !contains(runtimeAuthModes, auth) {
		add(path+".auth", enumMsg(auth, runtimeAuthModes))
	}
	if keyEnv, _ := v["api_key_env"].(string); auth == core.RuntimeAuthAPIKey && keyEnv == "" {
		add(path+".api_key_env", "required when auth is api_key")
	}
	if dir, ok := v["config_dir"].(string); ok && dir != "" {
		switch {
		case strings.ContainsAny(dir, "\x00\r\n"):
			add(path+".config_dir", "must be one line")
		case !strings.HasPrefix(dir, "/") && dir != "~" && !strings.HasPrefix(dir, "~/") &&
			!strings.HasPrefix(dir, "$LANA_HOME") && !strings.HasPrefix(dir, "${LANA_HOME}"):
			add(path+".config_dir", "must be an absolute path, or start with ~/ or $LANA_HOME")
		}
	}
	if bin, ok := v["binary"].(string); ok && strings.HasPrefix(bin, "-") {
		add(path+".binary", "must not start with '-'")
	}
	// REQ-CCT-012: the display label.
	if val, ok := v["label"]; ok {
		label, ok := val.(string)
		switch {
		case !ok:
			add(path+".label", typeMsg("string", val))
		case strings.ContainsAny(label, "\x00\r\n"):
			add(path+".label", "must be one line")
		case utf8.RuneCountInString(label) > MaxClaudeAccountLabel:
			add(path+".label", fmt.Sprintf("must be at most %d characters (got %d)", MaxClaudeAccountLabel, utf8.RuneCountInString(label)))
		}
	}
}

// validateAntigravityAccount checks the Antigravity keys of a provider of
// kind "antigravity" (API-AGY-002).
func validateAntigravityAccount(v map[string]any, path string, add func(string, string)) {
	for _, key := range []string{"binary", "home"} {
		if val, ok := v[key]; ok {
			if _, ok := val.(string); !ok {
				add(path+"."+key, typeMsg("string", val))
			}
		}
	}
	if val, ok := v["allow_scheduled"]; ok {
		if _, ok := val.(bool); !ok {
			add(path+".allow_scheduled", typeMsg("boolean", val))
		}
	}
	if home, ok := v["home"].(string); ok && home != "" {
		switch {
		case strings.ContainsAny(home, "\x00\r\n"):
			add(path+".home", "must be one line")
		case !strings.HasPrefix(home, "/") && home != "~" && !strings.HasPrefix(home, "~/") &&
			!strings.HasPrefix(home, "$LANA_HOME") && !strings.HasPrefix(home, "${LANA_HOME}"):
			add(path+".home", "must be an absolute path, or start with ~/ or $LANA_HOME")
		}
	}
	if bin, ok := v["binary"].(string); ok && strings.HasPrefix(bin, "-") {
		add(path+".binary", "must not start with '-'")
	}
	// REQ-AGY-001: the display label, as for a Claude Code account.
	if val, ok := v["label"]; ok {
		label, ok := val.(string)
		switch {
		case !ok:
			add(path+".label", typeMsg("string", val))
		case strings.ContainsAny(label, "\x00\r\n"):
			add(path+".label", "must be one line")
		case utf8.RuneCountInString(label) > MaxClaudeAccountLabel:
			add(path+".label", fmt.Sprintf("must be at most %d characters (got %d)", MaxClaudeAccountLabel, utf8.RuneCountInString(label)))
		}
	}
}

// validateCodexAccount checks the Codex keys of a provider of kind "codex"
// (REQ-CDX-001): home is one line and an absolute path, ~, or a $LANA_HOME
// path, and label is one line of at most 60 characters.
func validateCodexAccount(v map[string]any, path string, add func(string, string)) {
	if val, ok := v["home"]; ok {
		home, isString := val.(string)
		switch {
		case !isString:
			add(path+".home", typeMsg("string", val))
		case strings.ContainsAny(home, "\x00\r\n"):
			add(path+".home", "must be one line")
		case home != "" && !strings.HasPrefix(home, "/") && home != "~" && !strings.HasPrefix(home, "~/") &&
			!strings.HasPrefix(home, "$LANA_HOME") && !strings.HasPrefix(home, "${LANA_HOME}"):
			add(path+".home", "must be an absolute path, or start with ~/ or $LANA_HOME")
		}
	}
	if val, ok := v["label"]; ok {
		label, isString := val.(string)
		switch {
		case !isString:
			add(path+".label", typeMsg("string", val))
		case strings.ContainsAny(label, "\x00\r\n"):
			add(path+".label", "must be one line")
		case utf8.RuneCountInString(label) > MaxClaudeAccountLabel:
			add(path+".label", fmt.Sprintf("must be at most %d characters (got %d)", MaxClaudeAccountLabel, utf8.RuneCountInString(label)))
		}
	}
}

// MaxClaudeAccountLabel is the longest label of a Claude Code account
// (REQ-CCT-012).
const MaxClaudeAccountLabel = 60

func validateAgent(v map[string]any, path string, add func(string, string)) {
	for _, key := range sortedKeys(v) {
		if !contains(agentKeys, key) {
			add(path+"."+key, unknownKeyMsg(key, agentKeys))
		}
	}
	for _, key := range []string{"provider", "model", "prompt_file", "workspace", "permission", "runtime", "auth", "api_key_env", "binary"} {
		if val, ok := v[key]; ok {
			if _, ok := val.(string); !ok {
				add(path+"."+key, typeMsg("string", val))
			}
		}
	}
	if val, ok := v["allow_scheduled"]; ok {
		if _, ok := val.(bool); !ok {
			add(path+".allow_scheduled", typeMsg("boolean", val))
		}
	}
	for _, key := range []string{"fallback", "tools", "subagents", "mcp", "skills"} {
		if val, ok := v[key]; ok {
			if _, ok := asStringSlice(val); !ok {
				add(path+"."+key, typeMsg("array string", val))
			}
		}
	}
	if val, ok := v["description"]; ok {
		s, ok := val.(string)
		if !ok {
			add(path+".description", typeMsg("string", val))
		} else {
			if strings.ContainsAny(s, "\n\r") {
				add(path+".description", "must be one line")
			}
			if n := utf8.RuneCountInString(s); n > maxAgentDescription {
				add(path+".description", fmt.Sprintf("must be at most %d characters (got %d)", maxAgentDescription, n))
			}
		}
	}
	if val, ok := v["title"]; ok {
		s, ok := val.(string)
		if !ok {
			add(path+".title", typeMsg("string", val))
		} else {
			if strings.ContainsAny(s, "\n\r") {
				add(path+".title", "must be one line")
			}
			if n := utf8.RuneCountInString(s); n > maxAgentTitle {
				add(path+".title", fmt.Sprintf("must be at most %d characters (got %d)", maxAgentTitle, n))
			}
		}
	}
	if val, ok := v["display_name"]; ok {
		s, ok := val.(string)
		if !ok {
			add(path+".display_name", typeMsg("string", val))
		} else {
			if strings.ContainsAny(s, "\n\r") {
				add(path+".display_name", "must be one line")
			}
			if n := utf8.RuneCountInString(s); n > maxAgentDisplayName {
				add(path+".display_name", fmt.Sprintf("must be at most %d characters (got %d)", maxAgentDisplayName, n))
			}
		}
	}
	if val, ok := v["color"]; ok {
		s, ok := val.(string)
		if !ok {
			add(path+".color", typeMsg("string", val))
		} else if !core.ValidAgentColor(s) {
			// A palette token or a #RRGGBB hex color (API-ROOM-006, spec 43).
			add(path+".color", fmt.Sprintf("%q is not valid: %s", s, core.AgentColorMessage))
		}
	}
	if val, ok := v["disabled_tools"]; ok {
		list, ok := asStringSlice(val)
		if !ok {
			add(path+".disabled_tools", typeMsg("array string", val))
		} else {
			for _, item := range list {
				if !validToolRef(item) {
					add(path+".disabled_tools", fmt.Sprintf("invalid tool '%s': want <tool> or <mcp_server>/<tool>", item))
				}
			}
		}
	}
	// API-PCX-001: context_files is a list of plain file names.
	if val, ok := v["context_files"]; ok {
		list, ok := asStringSlice(val)
		if !ok {
			add(path+".context_files", typeMsg("array string", val))
		} else {
			for i, item := range list {
				itemPath := fmt.Sprintf("%s.context_files[%d]", path, i)
				switch {
				case item == "":
					add(itemPath, "must not be empty")
				case item == "." || item == "..":
					add(itemPath, `must not be "." or ".."`)
				case strings.ContainsAny(item, `/\`):
					add(itemPath, "must be a file name without a path separator")
				}
			}
		}
	}
	for _, key := range []string{"max_steps", "max_tokens", "context_window"} {
		if val, ok := v[key]; ok {
			n, isInt := asInt(val)
			if !isInt {
				add(path+"."+key, typeMsg("integer", val))
				continue
			}
			// REQ-LTC-040: max_steps is opt-in; 0 means no limit and there is
			// no upper bound.
			if key == "max_steps" && n < 0 {
				add(path+"."+key, "must be 0 (no limit) or greater")
			}
			// REQ-TFB-008 item 6: max_tokens is opt-in; 0 means the provider
			// default.
			if key == "max_tokens" && n < 0 {
				add(path+"."+key, "max_tokens must be 0 or greater")
			}
			if key == "context_window" && n <= 0 {
				add(path+"."+key, "must be greater than 0")
			}
		}
	}
	if val, ok := v["compaction_headroom"]; ok {
		n, isInt := asInt(val)
		if !isInt {
			add(path+".compaction_headroom", typeMsg("integer", val))
		} else if n <= 0 {
			add(path+".compaction_headroom", "must be greater than 0")
		}
	}
	for _, key := range []string{"compaction_threshold", "compaction_retain"} {
		val, ok := v[key]
		if !ok {
			continue
		}
		f, isNum := asFloat(val)
		if !isNum {
			add(path+"."+key, typeMsg("float", val))
		} else if f <= 0 || f >= 1 {
			add(path+"."+key, "must be between 0 and 1")
		}
	}
	if val, ok := v["memory_capture"]; ok {
		if _, ok := val.(bool); !ok {
			add(path+".memory_capture", typeMsg("boolean", val))
		}
	}
	if val, ok := v["workspace_only"]; ok {
		if _, ok := val.(bool); !ok {
			add(path+".workspace_only", typeMsg("boolean", val))
		}
	}
	if val, ok := v["vision"]; ok {
		if _, ok := val.(bool); !ok {
			add(path+".vision", typeMsg("boolean", val))
		}
	}
	// API-DTL-001: defer_tools turns deferred MCP tool loading on or off.
	if val, ok := v["defer_tools"]; ok {
		if _, ok := val.(bool); !ok {
			add(path+".defer_tools", typeMsg("boolean", val))
		}
	}
	if val, ok := v["toolset"]; ok {
		if s, ok := val.(string); !ok {
			add(path+".toolset", typeMsg("string", val))
		} else if !contains([]string{"standard", "custom"}, s) {
			add(path+".toolset", enumMsg(s, []string{"standard", "custom"}))
		}
	}
	if val, ok := v["permission"]; ok {
		if s, ok := val.(string); ok && !contains([]string{"ask", "auto", "never", "trust"}, s) {
			add(path+".permission", enumMsg(s, []string{"ask", "auto", "never", "trust"}))
		}
	}
	if val, ok := v["reasoning_effort"]; ok {
		// Spec 76 REQ-MES-001: any model's own level name, one token.
		if s, ok := val.(string); !ok {
			add(path+".reasoning_effort", typeMsg("string", val))
		} else if !models.ValidEffort(s) {
			add(path+".reasoning_effort", effortMsg)
		}
	}
	// API-DKN-002: skill_write is "approve" (the default when empty) or
	// "direct" (REQ-DKN-050).
	if val, ok := v["skill_write"]; ok {
		s, ok := val.(string)
		if !ok {
			add(path+".skill_write", typeMsg("string", val))
		} else if s != "" && s != "approve" && s != "direct" {
			add(path+".skill_write", `want "approve" or "direct"`)
		}
	}
	if raw, ok := v["rules"]; ok {
		table, ok := asMap(raw)
		if !ok {
			add(path+".rules", typeMsg("table", raw))
		} else {
			for _, key := range sortedKeys(table) {
				if key != "allow" && key != "deny" {
					add(path+".rules."+key, unknownKeyMsg(key, []string{"allow", "deny"}))
					continue
				}
				list, ok := asStringSlice(table[key])
				if !ok {
					add(path+".rules."+key, typeMsg("array string", table[key]))
					continue
				}
				for i, item := range list {
					if _, err := pattern.ParsePattern(item); err != nil {
						add(fmt.Sprintf("%s.rules.%s.%d", path, key, i), fmt.Sprintf("invalid pattern '%s': %v", item, err))
					}
				}
			}
		}
	}
	if raw, ok := v["workbench"]; ok {
		table, ok := asMap(raw)
		if !ok {
			add(path+".workbench", typeMsg("table", raw))
		} else {
			validateWorkbench(table, path+".workbench", add)
		}
	}
}

// validateWorkbench checks [agents.<name>.workbench] (API-WBA-001): the keys,
// types, ranges, lists, folder shape and the coding agent choices. The
// never-ask rule that needs answers = "full_auto" is checked in
// validateEffective, where the merged answers value is known.
func validateWorkbench(v map[string]any, path string, add func(string, string)) {
	for _, key := range sortedKeys(v) {
		if !contains(workbenchKeys, key) {
			add(path+"."+key, unknownKeyMsg(key, workbenchKeys))
		}
	}
	if val, ok := v["enabled"]; ok {
		if _, ok := val.(bool); !ok {
			add(path+".enabled", typeMsg("boolean", val))
		}
	}
	if val, ok := v["max_agents"]; ok {
		n, ok := asInt(val)
		if !ok {
			add(path+".max_agents", typeMsg("integer", val))
		} else if n < core.WorkbenchMinMaxAgents || n > core.WorkbenchMaxMaxAgents {
			add(path+".max_agents", fmt.Sprintf("must be between %d and %d", core.WorkbenchMinMaxAgents, core.WorkbenchMaxMaxAgents))
		}
	}
	if val, ok := v["answers"]; ok {
		s, ok := val.(string)
		if !ok {
			add(path+".answers", typeMsg("string", val))
		} else if s != core.WorkbenchAnswersLight && s != core.WorkbenchAnswersFullAuto {
			add(path+".answers", enumMsg(s, []string{core.WorkbenchAnswersLight, core.WorkbenchAnswersFullAuto}))
		}
	}
	if val, ok := v["folders"]; ok {
		list, ok := asStringSlice(val)
		if !ok {
			add(path+".folders", typeMsg("array string", val))
		} else {
			for i, folder := range list {
				if msg := workbenchFolderMsg(folder); msg != "" {
					add(fmt.Sprintf("%s.folders.%d", path, i), msg)
				}
			}
		}
	}
	if val, ok := v["agents"]; ok {
		list, ok := asSlice(val)
		if !ok {
			add(path+".agents", typeMsg("array", val))
			return
		}
		seen := map[string]bool{}
		for i, item := range list {
			rowPath := fmt.Sprintf("%s.agents.%d", path, i)
			row, ok := asMap(item)
			if !ok {
				add(rowPath, typeMsg("table", item))
				continue
			}
			for _, key := range sortedKeys(row) {
				if !contains(workbenchAgentKeys, key) {
					add(rowPath+"."+key, unknownKeyMsg(key, workbenchAgentKeys))
				}
			}
			id := ""
			validID := false
			if raw, ok := row["id"]; !ok {
				add(rowPath+".id", "is required")
			} else if parsed, ok := raw.(string); !ok {
				add(rowPath+".id", typeMsg("string", raw))
			} else if parsed == "" {
				add(rowPath+".id", "is required")
			} else if !core.ValidWorkbenchAgentID(parsed) {
				add(rowPath+".id", fmt.Sprintf("unknown coding agent %q (choices: %s)", parsed, strings.Join(core.WorkbenchAgentIDs(), ", ")))
			} else if seen[parsed] {
				add(rowPath+".id", fmt.Sprintf("coding agent %q is listed twice", parsed))
			} else {
				id, validID = parsed, true
				seen[parsed] = true
			}
			if raw, ok := row["account"]; ok {
				account, ok := raw.(string)
				if !ok {
					add(rowPath+".account", typeMsg("string", raw))
				} else if strings.ContainsAny(account, "\x00\r\n") {
					add(rowPath+".account", "must be one line")
				} else if validID && core.WorkbenchAccountFixed(id) && account != "" {
					add(rowPath+".account", fmt.Sprintf("must be \"\" for %s", id))
				}
			}
			if raw, ok := row["model"]; ok {
				model, ok := raw.(string)
				if !ok {
					add(rowPath+".model", typeMsg("string", raw))
				} else if strings.ContainsAny(model, "\x00\r\n") {
					add(rowPath+".model", "must be one line")
				}
			}
			if raw, ok := row["permission"]; ok {
				permission, ok := raw.(string)
				if !ok {
					add(rowPath+".permission", typeMsg("string", raw))
				} else if validID && permission != "" && !core.ValidWorkbenchPermission(id, permission) {
					add(rowPath+".permission", workbenchPermissionMsg(id, permission))
				}
			}
		}
	}
}

// workbenchFolderMsg checks the shape of one allowed folder of API-WBA-001:
// an absolute path or one starting with ~/, never the root folder and never
// the home folder itself. Whether the folder exists is checked when saved.
func workbenchFolderMsg(folder string) string {
	if folder == "" {
		return "must not be empty"
	}
	if strings.ContainsAny(folder, "\x00\r\n") {
		return "must be one line"
	}
	var full string
	switch {
	case strings.HasPrefix(folder, "~/"):
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			full = filepath.Join(home, folder[2:])
		}
	case filepath.IsAbs(folder):
		full = folder
	default:
		return "must be an absolute path or start with ~/"
	}
	if full == "" {
		return ""
	}
	clean := filepath.Clean(full)
	if clean == string(filepath.Separator) || filepath.Dir(clean) == clean {
		return "must not be the root folder"
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" && clean == filepath.Clean(home) {
		return "must not be the home folder"
	}
	return ""
}

// workbenchPermissionMsg describes an invalid permission mode of coding agent.
func workbenchPermissionMsg(agent, permission string) string {
	options := core.WorkbenchPermissionsFor(agent)
	choices := make([]string, 0, len(options))
	for _, item := range options {
		choices = append(choices, item.ID)
	}
	return enumMsg(permission, choices)
}

// validateTeam checks the keys of one [teams.<name>] table. References to
// agents and teams are checked in validateEffective, where the merged config is
// known.
func validateTeam(v map[string]any, path string, add func(string, string)) {
	for _, key := range sortedKeys(v) {
		if !contains(teamKeys, key) {
			add(path+"."+key, unknownKeyMsg(key, teamKeys))
		}
	}
	lead, hasLead := v["lead"]
	leadName, leadIsString := lead.(string)
	switch {
	case !hasLead:
		add(path+".lead", "is required")
	case !leadIsString:
		add(path+".lead", typeMsg("string", lead))
	}
	members, hasMembers := v["members"]
	list, membersAreStrings := asStringSlice(members)
	switch {
	case !hasMembers:
		add(path+".members", "is required")
	case !membersAreStrings:
		add(path+".members", typeMsg("array string", members))
	default:
		if len(list) == 0 {
			add(path+".members", "must list at least one agent")
		}
		if len(list) > maxTeamMembers {
			add(path+".members", fmt.Sprintf("must list at most %d agents", maxTeamMembers))
		}
		seen := map[string]bool{}
		for i, member := range list {
			itemPath := fmt.Sprintf("%s.members.%d", path, i)
			if leadIsString && member == leadName {
				add(itemPath, "is the lead; the lead is not listed in members")
			}
			if seen[member] {
				add(itemPath, fmt.Sprintf("agent '%s' is listed twice", member))
				continue
			}
			seen[member] = true
		}
	}
	if raw, ok := v["description"]; ok {
		s, ok := raw.(string)
		if !ok {
			add(path+".description", typeMsg("string", raw))
		} else if n := utf8.RuneCountInString(s); n > maxTeamDescription {
			add(path+".description", fmt.Sprintf("must be at most %d characters", maxTeamDescription))
		}
	}
	if raw, ok := v["display_name"]; ok {
		s, ok := raw.(string)
		if !ok {
			add(path+".display_name", typeMsg("string", raw))
		} else if n := utf8.RuneCountInString(s); n > maxAgentDisplayName {
			add(path+".display_name", fmt.Sprintf("must be at most %d characters", maxAgentDisplayName))
		}
	}
	// Spec 47 REQ-RDS-001: discussion settings.
	enum := func(key string, allowed ...string) {
		raw, ok := v[key]
		if !ok {
			return
		}
		s, ok := raw.(string)
		if !ok {
			add(path+"."+key, typeMsg("string", raw))
			return
		}
		if !contains(allowed, s) {
			add(path+"."+key, fmt.Sprintf("must be one of %s", strings.Join(allowed, ", ")))
		}
	}
	enum("discuss", "auto", "ask")
	enum("mode", "group", "lead")
	enum("extra_rounds", "once", "ask", "never")
	if raw, ok := v["rounds"]; ok {
		n, ok := asInt(raw)
		if !ok {
			add(path+".rounds", typeMsg("integer", raw))
		} else if n < 1 || n > 5 {
			add(path+".rounds", "must be between 1 and 5")
		}
	}
	for _, key := range []string{"room_memory", "share_summary", "learn", "telegram_all"} {
		if raw, ok := v[key]; ok {
			if _, ok := raw.(bool); !ok {
				add(path+"."+key, typeMsg("boolean", raw))
			}
		}
	}
}

// validToolRef reports whether s is a tool reference of the form <tool> or
// <mcp_server>/<tool>. The names are not checked against the tool registry:
// an unknown name is kept and has no effect (Q-024).
func validToolRef(s string) bool {
	if s == "" || strings.IndexFunc(s, unicode.IsSpace) >= 0 {
		return false
	}
	parts := strings.Split(s, "/")
	if len(parts) > 2 {
		return false
	}
	for _, part := range parts {
		if part == "" {
			return false
		}
	}
	return true
}

func validateRoute(v map[string]any, path string, add func(string, string)) {
	for _, key := range sortedKeys(v) {
		if !contains(routeKeys, key) {
			add(path+"."+key, unknownKeyMsg(key, routeKeys))
		}
	}
	for _, key := range []string{"channel", "agent"} {
		val, ok := v[key]
		if !ok {
			add(path+"."+key, "is required")
		} else if _, ok := val.(string); !ok {
			add(path+"."+key, typeMsg("string", val))
		}
	}
	if val, ok := v["match"]; ok {
		if _, ok := asMap(val); !ok {
			add(path+".match", typeMsg("table", val))
		}
	}
}

func validateMCP(v map[string]any, path string, add func(string, string)) {
	for _, key := range sortedKeys(v) {
		if !contains(mcpKeys, key) {
			add(path+"."+key, unknownKeyMsg(key, mcpKeys))
		}
	}
	command, hasCommand := v["command"]
	url, hasURL := v["url"]
	if hasCommand {
		if _, ok := command.(string); !ok {
			add(path+".command", typeMsg("string", command))
		}
	}
	if hasURL {
		if _, ok := url.(string); !ok {
			add(path+".url", typeMsg("string", url))
		}
	}
	if hasCommand && hasURL {
		add(path+".url", "command and url cannot both be set")
	}
	if !hasCommand && !hasURL {
		add(path, "command or url is required")
	}
	if val, ok := v["args"]; ok {
		if _, ok := asStringSlice(val); !ok {
			add(path+".args", typeMsg("array string", val))
		}
	}
	// API-DTL-002: defer makes the server's tools deferrable.
	if val, ok := v["defer"]; ok {
		if _, ok := val.(bool); !ok {
			add(path+".defer", typeMsg("boolean", val))
		}
	}
	for _, key := range []string{"env", "headers"} {
		if val, ok := v[key]; ok {
			table, ok := asMap(val)
			if !ok {
				add(path+"."+key, typeMsg("table", val))
				continue
			}
			for _, name := range sortedKeys(table) {
				if _, ok := table[name].(string); !ok {
					add(path+"."+key+"."+name, typeMsg("string", table[name]))
				}
			}
		}
	}
}

func validateModuleRow(v map[string]any, path string, modules []string, add func(string, string)) {
	for _, key := range sortedKeys(v) {
		if !contains(moduleKeys, key) {
			add(path+"."+key, unknownKeyMsg(key, moduleKeys))
		}
	}
	if idRaw, ok := v["id"]; !ok {
		add(path+".id", "is required")
	} else if id, ok := idRaw.(string); !ok {
		add(path+".id", typeMsg("string", idRaw))
	} else if id == "" {
		add(path+".id", "is required")
	}
	module, hasModule := v["module"]
	if hasModule {
		name, ok := module.(string)
		if !ok {
			add(path+".module", typeMsg("string", module))
		} else if name != "" && !contains(modules, name) {
			add(path+".module", fmt.Sprintf("unknown module '%s' (available: %s)", name, strings.Join(modules, ", ")))
		}
	}
	if val, ok := v["disabled"]; ok {
		if _, ok := val.(bool); !ok {
			add(path+".disabled", typeMsg("boolean", val))
		}
	}
	_, hasAfter := v["after"]
	_, hasBefore := v["before"]
	for _, key := range []string{"after", "before"} {
		if val, ok := v[key]; ok {
			if _, ok := val.(string); !ok {
				add(path+"."+key, typeMsg("string", val))
			}
		}
	}
	if hasAfter && hasBefore {
		add(path+".before", "after and before cannot both be set")
	}
	if val, ok := v["config"]; ok {
		if _, ok := asMap(val); !ok {
			add(path+".config", typeMsg("table", val))
		}
	}
}

func validateWeb(v map[string]any, path string, add func(string, string)) {
	for _, key := range sortedKeys(v) {
		if !contains(webKeys, key) {
			add(path+"."+key, unknownKeyMsg(key, webKeys))
		}
	}
	if val, ok := v["enabled"]; ok {
		if _, ok := val.(bool); !ok {
			add(path+".enabled", typeMsg("boolean", val))
		}
	}
	if val, ok := v["open_browser"]; ok {
		if _, ok := val.(bool); !ok {
			add(path+".open_browser", typeMsg("boolean", val))
		}
	}
	if val, ok := v["addr"]; ok {
		if _, ok := val.(string); !ok {
			add(path+".addr", typeMsg("string", val))
		}
	}
	if raw, ok := v["remote"]; ok {
		table, ok := asMap(raw)
		if !ok {
			add(path+".remote", typeMsg("table", raw))
		} else {
			validateWebRemote(table, path+".remote", add)
		}
	}
}

// validateWebRemote checks the [web.remote] table (REQ-RA-010): the keys, the
// types, the terminal and confirm_with enums, the ranges, and the required host
// when remote access is enabled.
func validateWebRemote(v map[string]any, path string, add func(string, string)) {
	for _, key := range sortedKeys(v) {
		if !contains(webRemoteKeys, key) {
			add(path+"."+key, unknownKeyMsg(key, webRemoteKeys))
		}
	}
	for _, key := range []string{"enabled", "notify_sign_in", "require_identity"} {
		if val, ok := v[key]; ok {
			if _, ok := val.(bool); !ok {
				add(path+"."+key, typeMsg("boolean", val))
			}
		}
	}
	if val, ok := v["host"]; ok {
		if _, ok := val.(string); !ok {
			add(path+".host", typeMsg("string", val))
		}
	}
	if val, ok := v["allowed_logins"]; ok {
		list, ok := asStringSlice(val)
		if !ok {
			add(path+".allowed_logins", typeMsg("array string", val))
		} else {
			for i, login := range list {
				if strings.TrimSpace(login) == "" {
					add(fmt.Sprintf("%s.allowed_logins.%d", path, i), "must not be empty")
				}
			}
		}
	}
	if val, ok := v["terminal"]; ok {
		s, ok := val.(string)
		if !ok {
			add(path+".terminal", typeMsg("string", val))
		} else if !contains(webRemoteTerminals, s) {
			add(path+".terminal", enumMsg(s, webRemoteTerminals))
		}
	}
	if val, ok := v["confirm_with"]; ok {
		s, ok := val.(string)
		if !ok {
			add(path+".confirm_with", typeMsg("string", val))
		} else if !contains(webRemoteConfirms, s) {
			add(path+".confirm_with", enumMsg(s, webRemoteConfirms))
		}
	}
	for _, key := range []string{"control_minutes", "idle_minutes", "max_age_hours"} {
		val, ok := v[key]
		if !ok {
			continue
		}
		n, isInt := asInt(val)
		if !isInt {
			add(path+"."+key, typeMsg("integer", val))
			continue
		}
		lo, hi := webRemoteRange(key)
		if n < int64(lo) || n > int64(hi) {
			add(path+"."+key, fmt.Sprintf("must be between %d and %d", lo, hi))
		}
	}
	if enabled, _ := v["enabled"].(bool); enabled {
		if host, _ := v["host"].(string); strings.TrimSpace(host) == "" {
			add(path+".host", "is required when enabled is true")
		}
	}
}

// webRemoteRange returns the accepted range of a [web.remote] minutes or hours
// value (REQ-RA-010).
func webRemoteRange(key string) (int, int) {
	switch key {
	case "control_minutes":
		return core.WebRemoteControlMin, core.WebRemoteControlMax
	case "idle_minutes":
		return core.WebRemoteIdleMin, core.WebRemoteIdleMax
	default:
		return core.WebRemoteMaxAgeMin, core.WebRemoteMaxAgeMax
	}
}

// validateUpdate checks the [update] table (API-UPD-001): channel is "stable"
// or "beta", check is a boolean.
func validateUpdate(v map[string]any, path string, add func(string, string)) {
	for _, key := range sortedKeys(v) {
		if !contains(updateKeys, key) {
			add(path+"."+key, unknownKeyMsg(key, updateKeys))
		}
	}
	if val, ok := v["channel"]; ok {
		if s, ok := val.(string); !ok || (s != "stable" && s != "beta") {
			add(path+".channel", `must be "stable" or "beta"`)
		}
	}
	if val, ok := v["check"]; ok {
		if _, ok := val.(bool); !ok {
			add(path+".check", typeMsg("boolean", val))
		}
	}
}

// validateDevices checks the [devices] table (spec 95 API §1).
func validateDevices(v map[string]any, path string, add func(string, string)) {
	for _, key := range sortedKeys(v) {
		if !contains(devicesKeys, key) {
			add(path+"."+key, unknownKeyMsg(key, devicesKeys))
		}
	}
	for _, key := range []string{"use_linked", "allow_inbound"} {
		if val, ok := v[key]; ok {
			if _, ok := val.(bool); !ok {
				add(path+"."+key, typeMsg("boolean", val))
			}
		}
	}
	if val, ok := v["lan_port"]; ok {
		n, ok := asInt(val)
		if !ok {
			add(path+".lan_port", typeMsg("integer", val))
		} else if n < 1024 || n > 65535 {
			add(path+".lan_port", "must be between 1024 and 65535")
		}
	}
}

// validateKnowledge checks one [knowledge] table's keys and types
// (API-KNW-001, API-KNU-001). The embedding_provider and agent references are
// checked in validateEffective, where the merged config is known.
func validateKnowledge(v map[string]any, path string, add func(string, string)) {
	for _, key := range sortedKeys(v) {
		if !contains(knowledgeKeys, key) {
			add(path+"."+key, unknownKeyMsg(key, knowledgeKeys))
		}
	}
	for _, key := range []string{"path", "embedding_provider", "embedding_model", "agent"} {
		if val, ok := v[key]; ok {
			if _, ok := val.(string); !ok {
				add(path+"."+key, typeMsg("string", val))
			}
		}
	}
	if val, ok := v["auto_recall"]; ok {
		if _, ok := val.(bool); !ok {
			add(path+".auto_recall", typeMsg("boolean", val))
		}
	}
	// API-KNU-001: journal turns the journal pass on or off.
	if val, ok := v["journal"]; ok {
		if _, ok := val.(bool); !ok {
			add(path+".journal", typeMsg("boolean", val))
		}
	}
	// API-KNU-001: consolidate_at is a 24-hour HH:MM local time, or "" to turn
	// nightly runs off.
	if val, ok := v["consolidate_at"]; ok {
		s, ok := val.(string)
		if !ok {
			add(path+".consolidate_at", typeMsg("string", val))
		} else if s != "" {
			if _, err := time.Parse("15:04", s); err != nil {
				add(path+".consolidate_at", `want HH:MM or ""`)
			}
		}
	}
	provider, _ := v["embedding_provider"].(string)
	if provider != "" {
		raw, exists := v["embedding_model"]
		model, isString := raw.(string)
		if !exists || (isString && model == "") {
			add(path+".embedding_model", "required when embedding_provider is set")
		}
	}
}

func validateEffective(m map[string]any, positions map[string]pos, add func(string, string)) {
	agents, _ := asMap(m["agents"])
	teams, _ := asMap(m["teams"])
	providers, _ := asMap(m["providers"])
	mcps, _ := asMap(m["mcp"])
	combos, _ := asMap(m["combos"])
	comboNames := sortedKeys(combos)
	// The built-in claude-code and antigravity tables (API-CCT-027,
	// API-AGY-003) are no configured provider: their addresses are checked as
	// runtime accounts. The built-in codex account is an API connection, so
	// its name is always a provider (REQ-CDX-001).
	providerNames := withoutString(withoutString(sortedKeys(providers), core.ClaudeCodeProvider), antigravityProvider)
	// REQ-CDX-001: the built-in codex account always exists, so its name is a
	// provider even without a [providers.codex] table.
	if !contains(providerNames, codexProvider) {
		providerNames = append(providerNames, codexProvider)
		sort.Strings(providerNames)
	}
	agentNames := sortedKeys(agents)
	teamNames := sortedKeys(teams)
	mcpNames := sortedKeys(mcps)
	if k, ok := asMap(m["knowledge"]); ok {
		if name, ok := k["embedding_provider"].(string); ok && name != "" {
			if raw, ok := providers[name]; ok {
				pm, _ := asMap(raw)
				kind, _ := pm["kind"].(string)
				if kind != "" && !contains(embeddingKinds, kind) {
					add("knowledge.embedding_provider", fmt.Sprintf("provider %q must have kind openai, deepseek, openrouter, or openai_compat", name))
				}
			} else {
				add("knowledge.embedding_provider", fmt.Sprintf("unknown provider %q", name))
			}
		}
		// API-KNU-001: knowledge.agent must name a configured agent.
		if name, ok := k["agent"].(string); ok && name != "" {
			// Spec 78 REQ-RPR-009: a Claude Code agent may run the passes; they
			// use its chain through the router.
			if !contains(agentNames, name) {
				add("knowledge.agent", fmt.Sprintf("unknown agent %q", name))
			}
		}
	}
	// API-CCT-001: claude-code is a built-in provider. Spec 39 revision 5
	// (API-CCT-027): an optional [providers.claude-code] table of kind
	// "claude-code" holds the built-in account's settings only; it never
	// moves the account off the owner's own Claude Code login.
	if raw, ok := providers[core.ClaudeCodeProvider]; ok {
		table, _ := asMap(raw)
		path := "providers." + core.ClaudeCodeProvider
		if kind, _ := table["kind"].(string); kind != core.ClaudeCodeKind {
			add(path, "claude-code is built in")
		} else {
			for _, key := range builtinAccountRejectedKeys {
				if _, ok := table[key]; ok {
					add(path+"."+key, "not allowed for the built-in account: it always uses your normal Claude Code login")
				}
			}
		}
	}
	// API-AGY-001: antigravity is a built-in provider. API-AGY-003: an
	// optional [providers.antigravity] table of kind "antigravity" holds the
	// built-in account's settings only; it never moves the account off the
	// owner's own agy login.
	if raw, ok := providers[antigravityProvider]; ok {
		table, _ := asMap(raw)
		path := "providers." + antigravityProvider
		if kind, _ := table["kind"].(string); kind != core.AntigravityKind {
			add(path, "antigravity is built in")
		} else {
			for _, key := range antigravityBuiltinRejectedKeys {
				if _, ok := table[key]; ok {
					add(path+"."+key, "antigravity is built in")
				}
			}
		}
	}
	// REQ-CDX-001: codex is a built-in provider. An optional
	// [providers.codex] table of kind "codex" (or an empty kind, meaning codex)
	// holds the built-in account's settings only; it never takes a home.
	if raw, ok := providers[codexProvider]; ok {
		table, _ := asMap(raw)
		path := "providers." + codexProvider
		if kind, _ := table["kind"].(string); kind != "" && kind != core.CodexKind {
			add(path, "codex is built in")
		} else if _, ok := table["home"]; ok {
			add(path+".home", "not allowed for the built-in account")
		}
	}
	// REQ-CCT-010: the Claude Code accounts are the built-in claude-code and
	// every provider of kind claude-code.
	accounts := claudeAccounts{core.ClaudeCodeProvider: true}
	// REQ-AGY-001: the Antigravity accounts are the built-in antigravity and
	// every provider of kind antigravity.
	agyAccounts := antigravityAccounts{antigravityProvider: true}
	for _, name := range providerNames {
		provider, _ := asMap(providers[name])
		switch kind, _ := provider["kind"].(string); kind {
		case core.ClaudeCodeKind:
			accounts[name] = true
		case core.AntigravityKind:
			agyAccounts[name] = true
		}
	}
	// API-RTR-001: base_url is required only for openai_compat; the other
	// kinds default to their public API URL.
	for _, name := range providerNames {
		provider, _ := asMap(providers[name])
		kind, _ := provider["kind"].(string)
		if kind != "openai_compat" {
			continue
		}
		if url, _ := provider["base_url"].(string); url == "" {
			add("providers."+name+".base_url", "is required for kind openai_compat")
		}
	}
	// API-RTR-002: combo names do not shadow providers; models are known
	// provider/model addresses, never combos, without duplicates.
	for _, name := range comboNames {
		combo, _ := asMap(combos[name])
		path := "combos." + name
		if contains(providerNames, name) || name == core.ClaudeCodeProvider || name == antigravityProvider {
			add(path, "name is already used by a provider")
		}
		raw, hasModels := combo["models"]
		list, ok := asStringSlice(raw)
		switch {
		case !hasModels:
			add(path+".models", "is required")
			continue
		case !ok:
			continue
		case len(list) == 0:
			add(path+".models", "must list at least one model")
		case len(list) > maxComboModels:
			add(path+".models", fmt.Sprintf("must list at most %d models", maxComboModels))
		}
		seen := map[string]bool{}
		for i, item := range list {
			itemPath := fmt.Sprintf("%s.models[%d]", path, i)
			switch {
			case contains(comboNames, item):
				add(itemPath, fmt.Sprintf("%q is a combo; a combo must not list another combo", item))
			case !isAddress(item):
				add(itemPath, fmt.Sprintf("%q is not a provider/model address", item))
			case accounts.address(item):
				if msg := claudeCodeModelMsg(item); msg != "" {
					add(itemPath, msg)
				} else if seen[item] {
					add(itemPath, fmt.Sprintf("model %q is listed twice", item))
				}
			case agyAccounts.address(item):
				if msg := antigravityModelMsg(item); msg != "" {
					add(itemPath, msg)
				} else if seen[item] {
					add(itemPath, fmt.Sprintf("model %q is listed twice", item))
				}
			case !contains(providerNames, addressProvider(item)):
				add(itemPath, fmt.Sprintf("unknown provider %q", addressProvider(item)))
			case seen[item]:
				add(itemPath, fmt.Sprintf("model %q is listed twice", item))
			}
			seen[item] = true
		}
	}
	for _, name := range agentNames {
		agent, _ := asMap(agents[name])
		path := "agents." + name
		// API-WBA-001, REQ-WBA-005: a never-ask permission mode can be saved
		// only together with answers = "full_auto".
		if wb, ok := asMap(agent["workbench"]); ok {
			answers, _ := wb["answers"].(string)
			if answers == "" {
				answers = core.WorkbenchAnswersLight
			}
			if answers != core.WorkbenchAnswersFullAuto {
				if rows, ok := asSlice(wb["agents"]); ok {
					for i, item := range rows {
						row, _ := asMap(item)
						id, _ := row["id"].(string)
						permission, _ := row["permission"].(string)
						if permission == "" {
							continue
						}
						if core.WorkbenchPermissionNeverAsks(id, permission) {
							add(fmt.Sprintf("%s.workbench.agents.%d.permission", path, i),
								fmt.Sprintf("permission %q needs answers = %q", permission, core.WorkbenchAnswersFullAuto))
						}
					}
				}
			}
		}
		legacy := validateClaudeKeys(agent, path, accounts, add)
		provider, _ := agent["provider"].(string)
		if raw, ok := agent["provider"]; ok {
			if p, ok := raw.(string); ok && p != "" && !contains(providerNames, p) {
				add(path+".provider", fmt.Sprintf("provider '%s' is not registered (available: %s)", p, strings.Join(providerNames, ", ")))
			}
		}
		// API-RTR-003, AC-RTR-005: without provider, a model address must
		// name a known provider. A bare name that is not a combo is left to
		// the turn, which fails with "unknown provider or combo", so configs
		// written before combos keep loading.
		model, _ := agent["model"].(string)
		switch {
		case legacy:
			// API-CCT-002: the model of a legacy runtime agent is the part
			// after "claude-code/"; validateClaudeKeys checked it.
		case provider == "" && accounts.address(model):
			if msg := claudeCodeModelMsg(model); msg != "" {
				add(path+".model", msg)
			}
		case provider == "" && agyAccounts.address(model):
			if msg := antigravityModelMsg(model); msg != "" {
				add(path+".model", msg)
			}
		case provider == "" && isModelRef(model) && !contains(providerNames, addressProvider(model)):
			add(path+".model", fmt.Sprintf("unknown provider or combo %q", model))
		}
		// API-RTR-003: fallback entries are provider:model or provider/model
		// of a known provider; a combo is not allowed.
		fallback, _ := asStringSlice(agent["fallback"])
		for i, item := range fallback {
			itemPath := fmt.Sprintf("%s.fallback.%d", path, i)
			switch {
			case contains(comboNames, item):
				add(itemPath, fmt.Sprintf("%q is a combo; fallback takes provider:model or provider/model", item))
			case !isModelRef(item):
				add(itemPath, fmt.Sprintf("%q is not provider:model or provider/model", item))
			case accounts.address(item):
				if msg := claudeCodeModelMsg(item); msg != "" {
					add(itemPath, msg)
				}
			case agyAccounts.address(item):
				if msg := antigravityModelMsg(item); msg != "" {
					add(itemPath, msg)
				}
			case !contains(providerNames, addressProvider(item)):
				add(itemPath, fmt.Sprintf("unknown provider %q", addressProvider(item)))
			}
		}
		for _, key := range []string{"subagents", "mcp"} {
			list, _ := asStringSlice(agent[key])
			for i, item := range list {
				switch key {
				case "subagents":
					if contains(teamNames, item) {
						add(fmt.Sprintf("%s.subagents.%d", path, i), "is a team; subagents must be agents")
					} else if !contains(agentNames, item) {
						add(fmt.Sprintf("%s.subagents.%d", path, i), fmt.Sprintf("subagent '%s' is not registered", item))
					}
				case "mcp":
					if !contains(mcpNames, item) {
						add(fmt.Sprintf("%s.mcp.%d", path, i), fmt.Sprintf("mcp server '%s' is not registered", item))
					}
				}
			}
		}
	}
	for _, name := range teamNames {
		team, _ := asMap(teams[name])
		path := "teams." + name
		if contains(agentNames, name) {
			add(path, "name is already used by an agent")
		}
		if lead, ok := team["lead"].(string); ok {
			switch {
			case contains(teamNames, lead):
				add(path+".lead", "is a team; a team lead must be an agent")
			case !contains(agentNames, lead):
				add(path+".lead", fmt.Sprintf("agent '%s' is not registered (available: %s)", lead, strings.Join(agentNames, ", ")))
			}
		}
		members, _ := asStringSlice(team["members"])
		for i, member := range members {
			itemPath := fmt.Sprintf("%s.members.%d", path, i)
			switch {
			case contains(teamNames, member):
				add(itemPath, "is a team; teams cannot contain teams")
			case !contains(agentNames, member):
				add(itemPath, fmt.Sprintf("agent '%s' is not registered (available: %s)", member, strings.Join(agentNames, ", ")))
			}
		}
	}
	if routes, ok := asSlice(m["routes"]); ok {
		routable := append([]string{}, agentNames...)
		for _, name := range teamNames {
			if !contains(routable, name) {
				routable = append(routable, name)
			}
		}
		sort.Strings(routable)
		for i, item := range routes {
			route, _ := asMap(item)
			agent, _ := route["agent"].(string)
			if agent != "" && !contains(routable, agent) {
				add(fmt.Sprintf("routes.%d.agent", i), fmt.Sprintf("agent '%s' is not registered (available: %s)", agent, strings.Join(routable, ", ")))
			}
		}
	}
	if router, ok := asMap(m["router"]); ok {
		if background, ok := router["background_model"].(string); ok && background != "" {
			validateBackgroundModel(background, combos, providerNames, accounts, agyAccounts, add)
		}
	}
	rows, _ := asSlice(m["modules"])
	ids := map[string]bool{}
	for _, item := range rows {
		row, _ := asMap(item)
		if id, ok := row["id"].(string); ok {
			ids[id] = true
		}
	}
	for _, item := range rows {
		row, _ := asMap(item)
		id, _ := row["id"].(string)
		disabled, _ := row["disabled"].(bool)
		module, _ := row["module"].(string)
		if module == "" && !disabled {
			add("modules."+id+".module", "is required")
		}
		for _, key := range []string{"after", "before"} {
			if target, ok := row[key].(string); ok && target != "" && !ids[target] {
				add("modules."+id+"."+key, fmt.Sprintf("id '%s' does not exist", target))
			}
		}
	}
	_ = positions
}

// isModelRef reports whether s is "provider/model" or "provider:model",
// split at the first "/" or ":", with both parts non-empty.
func isModelRef(s string) bool {
	i := strings.IndexAny(s, "/:")
	return i > 0 && i < len(s)-1
}

// isAddress reports whether s is a "provider/model" address: the first
// separator is "/".
func isAddress(s string) bool {
	return isModelRef(s) && s[strings.IndexAny(s, "/:")] == '/'
}

// addressProvider returns the provider part of a model reference.
func addressProvider(s string) string {
	if i := strings.IndexAny(s, "/:"); i > 0 {
		return s[:i]
	}
	return s
}

func unknownKeyMsg(key string, known []string) string {
	msg := "unknown key"
	if s := suggest(key, known); s != "" {
		msg += " (did you mean: " + s + "?)"
	}
	return msg
}

func suggest(key string, known []string) string {
	best := ""
	bestDist := 3
	for _, k := range known {
		d := levenshtein(strings.ToLower(key), strings.ToLower(k))
		if d < bestDist || (d == bestDist && (best == "" || k < best)) {
			best = k
			bestDist = d
		}
	}
	if bestDist <= 2 {
		return best
	}
	return ""
}

func levenshtein(a, b string) int {
	ar, br := []rune(a), []rune(b)
	prev := make([]int, len(br)+1)
	cur := make([]int, len(br)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ar); i++ {
		cur[0] = i
		for j := 1; j <= len(br); j++ {
			cost := 1
			if ar[i-1] == br[j-1] {
				cost = 0
			}
			cur[j] = min3(cur[j-1]+1, prev[j]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(br)]
}

func min3(a, b, c int) int {
	if a < b {
		if a < c {
			return a
		}
		return c
	}
	if b < c {
		return b
	}
	return c
}

func contains(list []string, v string) bool {
	for _, item := range list {
		if item == v {
			return true
		}
	}
	return false
}

func asMap(v any) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	return m, ok
}

func asSlice(v any) ([]any, bool) {
	list, ok := v.([]any)
	return list, ok
}

func asStringSlice(v any) ([]string, bool) {
	list, ok := v.([]any)
	if !ok {
		if ss, ok := v.([]string); ok {
			return ss, true
		}
		return nil, false
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		s, ok := item.(string)
		if !ok {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

func asInt(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int:
		return int64(n), true
	case int32:
		return int64(n), true
	}
	return 0, false
}

// asFloat reads a TOML float, accepting an integer value as a float too.
func asFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int64:
		return float64(n), true
	case int:
		return float64(n), true
	case int32:
		return float64(n), true
	}
	return 0, false
}

func typeName(v any) string {
	switch v.(type) {
	case string:
		return "string"
	case int64, int, int32:
		return "integer"
	case float64:
		return "float"
	case bool:
		return "boolean"
	case []any, []string:
		return "array"
	case map[string]any:
		return "table"
	case time.Time:
		return "datetime"
	default:
		return fmt.Sprintf("%T", v)
	}
}

func typeMsg(want string, got any) string {
	return "must be " + want + ", got " + typeName(got)
}

func enumMsg(value string, choices []string) string {
	sorted := append([]string{}, choices...)
	sort.Strings(sorted)
	return fmt.Sprintf("invalid value '%s' (choices: %s)", value, strings.Join(sorted, ", "))
}

// claudeAccounts is the set of Claude Code account names: the built-in
// claude-code and every provider of kind claude-code (REQ-CCT-010).
type claudeAccounts map[string]bool

// address reports whether s is a "<account>/<model>" address of an account.
func (a claudeAccounts) address(s string) bool {
	return isAddress(s) && a[addressProvider(s)]
}

// claudeCodeModelMsg checks the model part of a Claude Code address
// (REQ-CCT-001); "" means valid.
func claudeCodeModelMsg(address string) string {
	model := address
	if i := strings.IndexByte(address, '/'); i >= 0 {
		model = address[i+1:]
	}
	if strings.HasPrefix(model, "-") {
		return "a claude-code model must not start with '-'"
	}
	if strings.TrimSpace(model) != model || model == "" {
		return fmt.Sprintf("invalid claude-code model %q", model)
	}
	return ""
}

// antigravityAccounts is the set of Antigravity account names: the built-in
// antigravity and every provider of kind antigravity (REQ-AGY-001).
type antigravityAccounts map[string]bool

// address reports whether s is a "<account>/<model>" address of an account.
func (a antigravityAccounts) address(s string) bool {
	return isAddress(s) && a[addressProvider(s)]
}

// antigravityModelMsg checks the model part of an Antigravity address
// (REQ-AGY-001): "" means valid. "default" is agy's current model.
func antigravityModelMsg(address string) string {
	model := address
	if i := strings.IndexByte(address, '/'); i >= 0 {
		model = address[i+1:]
	}
	if strings.HasPrefix(model, "-") {
		return "an antigravity model must not start with '-'"
	}
	if model != "default" && (model == "" || strings.IndexFunc(model, unicode.IsSpace) >= 0) {
		return fmt.Sprintf("invalid antigravity model %q", model)
	}
	return ""
}

// validateBackgroundModel checks [router] background_model (API-CCT-003,
// API-AGY-004): a combo or address of a known provider, never with a Claude
// Code or Antigravity target.
func validateBackgroundModel(value string, combos map[string]any, providerNames []string, accounts claudeAccounts, agyAccounts antigravityAccounts, add func(string, string)) {
	const path = "router.background_model"
	if raw, ok := combos[value]; ok {
		combo, _ := asMap(raw)
		list, _ := asStringSlice(combo["models"])
		for _, item := range list {
			switch {
			case accounts.address(item):
				add(path, fmt.Sprintf("combo %q lists %q; background passes cannot use claude-code", value, item))
				return
			case agyAccounts.address(item):
				add(path, fmt.Sprintf("combo %q lists %q; background passes cannot use antigravity", value, item))
				return
			}
		}
		return
	}
	switch {
	case accounts[addressProvider(value)]:
		add(path, "background passes cannot use claude-code")
	case agyAccounts[addressProvider(value)]:
		add(path, "background passes cannot use antigravity")
	case !isModelRef(value):
		add(path, fmt.Sprintf("unknown provider or combo %q", value))
	case !contains(providerNames, addressProvider(value)):
		add(path, fmt.Sprintf("unknown provider %q", addressProvider(value)))
	}
}

// validateClaudeKeys checks the Claude Code keys of one merged agent table
// (API-CCT-002, API-CCR-001): auth, api_key_env, the legacy runtime key, and
// the reasoning_effort of an agent whose model runs in Claude Code. The keys
// auth, api_key_env, binary, and allow_scheduled are accepted on any agent and
// apply to its Claude Code turns. It reports whether the agent uses the
// legacy runtime key.
func validateClaudeKeys(agent map[string]any, path string, accounts claudeAccounts, add func(string, string)) bool {
	auth, _ := agent["auth"].(string)
	if auth != "" && !contains(runtimeAuthModes, auth) {
		add(path+".auth", enumMsg(auth, runtimeAuthModes))
	}
	if keyEnv, _ := agent["api_key_env"].(string); auth == core.RuntimeAuthAPIKey && keyEnv == "" {
		add(path+".api_key_env", "required when auth is api_key")
	}
	model, _ := agent["model"].(string)
	runtime, isString := agent["runtime"].(string)
	legacy := isString && runtime != ""
	if legacy {
		names := runtimeNames()
		if !contains(names, runtime) {
			add(path+".runtime", fmt.Sprintf("unknown runtime %q (available: %s)", runtime, strings.Join(names, ", ")))
		}
		for _, key := range runtimeForbiddenKeys {
			if _, ok := agent[key]; ok {
				add(path+"."+key, fmt.Sprintf("a %s agent cannot set %s", runtime, key))
			}
		}
		if strings.HasPrefix(model, "-") {
			add(path+".model", "must not start with '-'")
		}
	}
	// Spec 76: reasoning_effort is checked per layer as one token; a Claude
	// Code turn sends --effort only for a level Claude Code lists.
	return legacy
}

// withoutString returns list without value.
func withoutString(list []string, value string) []string {
	out := list[:0:0]
	for _, item := range list {
		if item != value {
			out = append(out, item)
		}
	}
	return out
}
