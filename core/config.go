package core

// DefaultWebAddr is the web view address used when [web] addr is absent.
const DefaultWebAddr = "127.0.0.1:18300"

// Config is the effective config. Secret values have type Secret.
type Config struct {
	Version   int                       `toml:"version"`
	Providers map[string]ProviderConfig `toml:"providers"`
	Agents    map[string]AgentConfig    `toml:"agents"`
	Teams     map[string]TeamConfig     `toml:"teams"`
	Routes    []RouteConfig             `toml:"routes"`
	MCP       map[string]MCPConfig      `toml:"mcp"`
	Channels  map[string]map[string]any `toml:"channels"`
	Modules   []ModuleRow               `toml:"modules"`
	Web       WebConfig                 `toml:"web"`
	Knowledge KnowledgeConfig           `toml:"knowledge"`
	Update    UpdateConfig              `toml:"update"`
	Combos    map[string]ComboConfig    `toml:"combos"`
	Router    RouterConfig              `toml:"router"`
	Devices   DevicesConfig             `toml:"devices"`
}

// DefaultDevicesLanPort is the default TCP port of the home-network peer
// listener (spec 95 REQ-MDV-092).
const DefaultDevicesLanPort = 18301

// DevicesConfig is the [devices] table (spec 95 API §1).
type DevicesConfig struct {
	// UseLinked gives agents on this laptop the remote tools of linked
	// laptops (REQ-MDV-050).
	UseLinked bool `toml:"use_linked"`
	// AllowInbound lets linked laptops' agents use this laptop's tools
	// (REQ-MDV-055).
	AllowInbound bool `toml:"allow_inbound"`
	// LanPort is the TCP port of the home-network peer listener (1024-65535).
	LanPort int `toml:"lan_port"`
}

// DefaultDevicesConfig returns the [devices] defaults: both toggles on and
// port 18301.
func DefaultDevicesConfig() DevicesConfig {
	return DevicesConfig{
		UseLinked:    true,
		AllowInbound: true,
		LanPort:      DefaultDevicesLanPort,
	}
}

// ComboConfig is one [combos.<name>] table: a named, ordered list of model
// addresses tried in order (API-RTR-002).
type ComboConfig struct {
	Description string   `toml:"description"`
	Models      []string `toml:"models"`
}

// RouterConfig is the [router] table (API-RTR-004).
type RouterConfig struct {
	// Proxy serves the OpenAI-compatible proxy when the web server runs.
	Proxy bool `toml:"proxy"`
	// Cooldown is a duration string; "" means 5m and "0s" turns cooldown off.
	Cooldown string `toml:"cooldown"`
	// BackgroundModel is the address or combo background passes use when an
	// agent's chain has no target outside Claude Code (API-CCT-003). "" means
	// none.
	BackgroundModel string `toml:"background_model"`
	// ClaudeCodeModels are model IDs the owner adds to the Claude Code model
	// list by hand, each usable as "claude-code/<id>".
	ClaudeCodeModels []string `toml:"claude_code_models"`
}

// KnowledgeConfig is the [knowledge] table (API-KNW-001, API-KNU-001).
// AutoRecall nil means on; a non-nil false turns per-turn knowledge recall off.
type KnowledgeConfig struct {
	Path              string `toml:"path"`
	AutoRecall        *bool  `toml:"auto_recall"`
	EmbeddingProvider string `toml:"embedding_provider"`
	EmbeddingModel    string `toml:"embedding_model"`
	// Agent names the agent that runs knowledge upkeep. "" picks the first
	// agent in name order with a knowledge tool (API-KNU-001).
	Agent string `toml:"agent"`
	// Journal turns the journal pass on or off. Nil means on (API-KNU-001).
	Journal *bool `toml:"journal"`
	// ConsolidateAt is the local HH:MM time of the nightly consolidation run.
	// Nil means "03:00"; "" turns nightly runs off (API-KNU-001).
	ConsolidateAt *string `toml:"consolidate_at"`
}

// UpdateConfig is the [update] table (API-UPD-001). config.Load fills the
// defaults: channel "stable" and check true.
type UpdateConfig struct {
	// Channel is "stable" or "beta".
	Channel string `toml:"channel"`
	// Check turns the periodic release check on.
	Check bool `toml:"check"`
}

// WebConfig is the [web] table.
type WebConfig struct {
	Enabled     bool   `toml:"enabled"`
	Addr        string `toml:"addr"`
	OpenBrowser bool   `toml:"open_browser"`
	// Remote is the [web.remote] table (spec 57).
	Remote WebRemoteConfig `toml:"remote"`
}

// WebRemoteConfig is the [web.remote] table (spec 57): phone access through
// Tailscale Serve. config.Load fills the defaults with DefaultWebRemoteConfig.
type WebRemoteConfig struct {
	// Enabled allows remote requests.
	Enabled bool `toml:"enabled"`
	// Host is the ts.net name, e.g. "ridho-mbp.tail3f2a1.ts.net".
	Host string `toml:"host"`
	// RequireIdentity requires an allowed Tailscale login (REQ-RA-003).
	RequireIdentity bool `toml:"require_identity"`
	// AllowedLogins are the Tailscale logins allowed to sign in, e.g.
	// "name@github".
	AllowedLogins []string `toml:"allowed_logins"`
	// Terminal is "view", "confirm", or "full" (REQ-RA-030).
	Terminal string `toml:"terminal"`
	// ConfirmWith is "password" or "password_or_telegram" (REQ-RA-032).
	ConfirmWith string `toml:"confirm_with"`
	// ControlMinutes is how long one unlock grants Workbench control
	// (REQ-RA-032).
	ControlMinutes int `toml:"control_minutes"`
	// IdleMinutes ends a remote session after this long without a request
	// (REQ-RA-021).
	IdleMinutes int `toml:"idle_minutes"`
	// MaxAgeHours ends a remote session this long after it started
	// (REQ-RA-021).
	MaxAgeHours int `toml:"max_age_hours"`
	// NotifySignIn sends a notification on a remote sign-in (REQ-RA-070).
	NotifySignIn bool `toml:"notify_sign_in"`
}

// Web remote terminal policies (REQ-RA-030): what a remote browser may do with
// Workbench terminals.
const (
	// WebRemoteTerminalView never allows control.
	WebRemoteTerminalView = "view"
	// WebRemoteTerminalConfirm allows control for a while after an unlock.
	WebRemoteTerminalConfirm = "confirm"
	// WebRemoteTerminalFull always allows control.
	WebRemoteTerminalFull = "full"
)

// Web remote unlock methods (REQ-RA-032).
const (
	// WebRemoteConfirmPassword accepts the Lana password only.
	WebRemoteConfirmPassword = "password"
	// WebRemoteConfirmPasswordOrTelegram accepts the password or a Telegram
	// code.
	WebRemoteConfirmPasswordOrTelegram = "password_or_telegram"
)

// Accepted ranges of the [web.remote] values (REQ-RA-010).
const (
	WebRemoteControlMin = 1
	WebRemoteControlMax = 240
	WebRemoteIdleMin    = 5
	WebRemoteIdleMax    = 1440
	WebRemoteMaxAgeMin  = 1
	WebRemoteMaxAgeMax  = 2160
)

// DefaultWebRemoteConfig returns the [web.remote] defaults (REQ-RA-010):
// remote access off, identity required, control after confirming for 15
// minutes.
func DefaultWebRemoteConfig() WebRemoteConfig {
	return WebRemoteConfig{
		RequireIdentity: true,
		AllowedLogins:   []string{},
		Terminal:        WebRemoteTerminalConfirm,
		ConfirmWith:     WebRemoteConfirmPasswordOrTelegram,
		ControlMinutes:  15,
		IdleMinutes:     60,
		MaxAgeHours:     168,
		NotifySignIn:    true,
	}
}

type ProviderConfig struct {
	Kind              string            `toml:"kind"`
	BaseURL           string            `toml:"base_url"`
	APIKeyEnv         string            `toml:"api_key_env"`
	Headers           map[string]string `toml:"headers"`
	Timeout           string            `toml:"timeout"`
	StreamIdleTimeout string            `toml:"stream_idle_timeout"`
	// ThinkingFormat is "deepseek" or "none"; "" means the format is inferred
	// from the base URL host (REQ-MDL-002).
	ThinkingFormat string `toml:"thinking_format"`
	// Disabled keeps the entry but takes it out of routing: its targets fail
	// with not_found so a chain moves on, and it is left out of model lists
	// and boot key checks (API-RTR-001 revision 2).
	Disabled bool `toml:"disabled"`

	// The keys below belong to kind "claude-code", a Claude Code account
	// (REQ-CCT-010, API-CCT-010). APIKeyEnv and Disabled apply to it too.

	// ConfigDir is the account's CLAUDE_CONFIG_DIR. "" means
	// $LANA_HOME/claude/<name>; a leading ~ and $LANA_HOME are expanded.
	ConfigDir string `toml:"config_dir"`
	// Binary is the claude executable of the account; "" is claude on PATH.
	Binary string `toml:"binary"`
	// Auth is "subscription" (the default when empty) or "api_key".
	Auth string `toml:"auth"`
	// AllowScheduled lets calendar items and workflow nodes run the
	// account's targets (REQ-CCT-008).
	AllowScheduled bool `toml:"allow_scheduled"`
	// Label is the account's display name in the dashboard (REQ-CCT-012),
	// at most 60 characters. "" shows the account's e-mail, else its name.
	Label string `toml:"label"`

	// Home is the account's own HOME, the agy account folder (REQ-AGY-001), or
	// the account's CODEX_HOME (REQ-CDX-001). "" means
	// $LANA_HOME/antigravity/<name> for kind "antigravity" and
	// $LANA_HOME/codex/<name> for kind "codex". It applies to kinds
	// "antigravity" and "codex" only.
	Home string `toml:"home" json:"home"`

	// The keys below belong to spec 75 (account failover inside a provider).

	// Priority orders the accounts of a subscription pool (REQ-PAF-001),
	// lower first, for kind "claude-code" and "antigravity" accounts and the
	// built-in [providers.claude-code] / [providers.antigravity] tables. It is
	// a pointer so an unset priority (nil) differs from 0: nil means the
	// default, 0 for the built-in account and 100 for the others.
	Priority *int `toml:"priority"`
	// Pool is false to keep the account out of pooled addresses
	// (REQ-PAF-001); nil means true.
	Pool *bool `toml:"pool"`
	// APIKeyEnvs are the backup API keys of an API provider (REQ-PAF-005):
	// secret names tried in order after APIKeyEnv.
	APIKeyEnvs []string `toml:"api_key_envs"`
}

// InPool reports whether the account may be used by a pooled address: Pool
// is unset or true (REQ-PAF-001).
func (pc ProviderConfig) InPool() bool { return pc.Pool == nil || *pc.Pool }

// ClaudeCodeKind is the provider kind of a Claude Code account
// (REQ-CCT-010): [providers.<name>] kind = "claude-code". Its targets run in
// the Claude Code runtime, never through the router.
const ClaudeCodeKind = "claude-code"

// AntigravityKind is the provider kind of an Antigravity account
// (REQ-AGY-001): [providers.<name>] kind = "antigravity". Its targets run in
// the Antigravity runtime, never through the router.
const AntigravityKind = "antigravity"

// CodexKind is the provider kind of a ChatGPT (Codex) account (REQ-CDX-001):
// [providers.<name>] kind = "codex". Its targets are API connections called
// through the Codex backend adapter, unlike claude-code and antigravity.
const CodexKind = "codex"

// CodexProvider is the built-in Codex account name (REQ-CDX-001). It always
// exists and reads $CODEX_HOME, else ~/.codex.
const CodexProvider = "codex"

type AgentConfig struct {
	Provider   string   `toml:"provider"`
	Model      string   `toml:"model"`
	Fallback   []string `toml:"fallback"`
	PromptFile string   `toml:"prompt_file"`
	Workspace  string   `toml:"workspace"`
	Tools      []string `toml:"tools"`
	// Toolset is "standard" (the default: the standard tools plus Tools) or
	// "custom" (only Tools).
	Toolset       string   `toml:"toolset"`
	DisabledTools []string `toml:"disabled_tools"`
	Subagents     []string `toml:"subagents"`
	MCP           []string `toml:"mcp"`
	Skills        []string `toml:"skills"`
	// ContextFiles are the project context file names the agent reads: nil
	// means DefaultContextFiles, and an empty list turns the feature off
	// (REQ-PCX-001). Read them through ContextFileNames.
	ContextFiles *[]string `toml:"context_files"`
	// SkillWrite selects how skill_write handles a skill: "approve" (the
	// default) stages it for owner review, "direct" writes it at once
	// (spec 46 REQ-DKN-050).
	SkillWrite string `toml:"skill_write"`
	Permission string `toml:"permission"`
	MaxSteps   int    `toml:"max_steps"`
	// MaxTokens caps the output tokens of every model step of the agent's
	// turns. 0 means the provider default (REQ-TFB-008 item 6).
	MaxTokens     int `toml:"max_tokens"`
	ContextWindow int `toml:"context_window"`
	// ReasoningEffort is the model's own level name ("low", "xhigh",
	// "minimal", …; one token) or "off"; "" uses the model's catalog default
	// (REQ-MDL-001, spec 76 REQ-MES-001).
	ReasoningEffort string `toml:"reasoning_effort"`
	// CompactionHeadroom, CompactionThreshold, and CompactionRetain tune the
	// context pressure policy (REQ-LTC-011). Zero means the default is used.
	CompactionHeadroom  int     `toml:"compaction_headroom"`
	CompactionThreshold float64 `toml:"compaction_threshold"`
	CompactionRetain    float64 `toml:"compaction_retain"`
	// MemoryCapture turns the background capture pass on or off. Nil means on
	// (REQ-MEM-010).
	MemoryCapture *bool `toml:"memory_capture"`
	// WorkspaceOnly keeps the file tools and the permission engine inside the
	// session workspace. False (the default) lets them reach any path.
	WorkspaceOnly bool `toml:"workspace_only"`
	// Vision turns image input on or off for the agent. Nil means the catalog
	// flag decides (API-ATT-005).
	Vision *bool `toml:"vision"`
	// DeferTools controls deferred MCP tool loading (API-DTL-001). Nil defers
	// when the agent has more than 15 deferrable tools, true defers whenever
	// it has one, false never defers.
	DeferTools  *bool  `toml:"defer_tools"`
	Description string `toml:"description"`
	// Title is the agent role shown on its profile, at most 60 characters
	// (REQ-ROOM-009, API-ROOM-006).
	Title string `toml:"title"`
	// DisplayName is the human name shown in the UI, one line, at most 40
	// characters; "" means the UI shows the agent name.
	DisplayName string `toml:"display_name"`
	// Color is the avatar color, one of brand, success, warning, error, blue,
	// gray, or a "#RRGGBB" hex color (spec 43); "" derives a stable color
	// from the name (REQ-ROOM-009, API-ROOM-006).
	Color string     `toml:"color"`
	Rules AgentRules `toml:"rules"`
	// Runtime is the deprecated engine key (API-CCT-002): "claude-code" with
	// model "M" means model "claude-code/M". config.Load rewrites it that way,
	// so the effective config leaves it empty.
	Runtime string `toml:"runtime"`
	// Auth is the runtime's credential mode: "subscription" (the default when
	// empty) or "api_key" (REQ-CCR-003).
	Auth string `toml:"auth"`
	// APIKeyEnv names the secret that holds the API key when Auth is
	// "api_key".
	APIKeyEnv string `toml:"api_key_env"`
	// Binary is the runtime executable. Empty looks it up on PATH.
	Binary string `toml:"binary"`
	// AllowScheduled lets calendar items and workflow nodes run the agent's
	// Claude Code targets (REQ-CCT-008). The default is false.
	AllowScheduled bool `toml:"allow_scheduled"`
}

// DefaultContextFiles is the context file list of an agent whose context_files
// setting is absent (REQ-PCX-001).
var DefaultContextFiles = []string{"AGENTS.md", "CLAUDE.md"}

// ContextFileNames returns the agent's context file names: a copy of
// DefaultContextFiles when context_files is absent (nil), and a copy of the
// configured list otherwise. An empty configured list yields an empty,
// non-nil slice, which turns project context off for the agent (REQ-PCX-001).
func (a AgentConfig) ContextFileNames() []string {
	if a.ContextFiles == nil {
		return append([]string{}, DefaultContextFiles...)
	}
	return append([]string{}, (*a.ContextFiles)...)
}

type AgentRules struct {
	Allow []string `toml:"allow"`
	Deny  []string `toml:"deny"`
}

// TeamConfig is the [teams.<name>] table. Lead and members name agents.
type TeamConfig struct {
	// DisplayName is the room name people see ("Career plan"); "" shows the
	// team name (spec 47 New group room).
	DisplayName string   `toml:"display_name"`
	Description string   `toml:"description"`
	Lead        string   `toml:"lead"`
	Members     []string `toml:"members"`
	// Discussion settings (spec 47 REQ-RDS-001). Empty or nil means the
	// default; read them through the methods below.
	// Mode is "group" (the default: everyone talks, @mentions route) or
	// "lead" (the lead answers and hands off).
	Mode         string `toml:"mode"`
	Discuss      string `toml:"discuss"`
	Rounds       int    `toml:"rounds"`
	ExtraRounds  string `toml:"extra_rounds"`
	RoomMemory   *bool  `toml:"room_memory"`
	ShareSummary *bool  `toml:"share_summary"`
	Learn        *bool  `toml:"learn"`
	TelegramAll  *bool  `toml:"telegram_all"`
}

// Team discussion defaults (REQ-RDS-001).
const (
	TeamDiscussAuto   = "auto"
	TeamDiscussAsk    = "ask"
	TeamExtraOnce     = "once"
	TeamExtraAsk      = "ask"
	TeamExtraNever    = "never"
	TeamRoundsDefault = 3
	TeamRoundsMax     = 5
)

// Team conversation modes.
const (
	TeamModeGroup = "group"
	TeamModeLead  = "lead"
)

// ConversationMode is "group" (default) or "lead".
func (t TeamConfig) ConversationMode() string {
	if t.Mode == TeamModeLead {
		return TeamModeLead
	}
	return TeamModeGroup
}

// DiscussMode is "auto" (the lead decides) or "ask" (only when the owner asks).
func (t TeamConfig) DiscussMode() string {
	if t.Discuss == TeamDiscussAsk {
		return TeamDiscussAsk
	}
	return TeamDiscussAuto
}

// RoundLimit is the normal round limit, 1..5.
func (t TeamConfig) RoundLimit() int {
	if t.Rounds < 1 || t.Rounds > TeamRoundsMax {
		return TeamRoundsDefault
	}
	return t.Rounds
}

// ExtraMode is "once", "ask" or "never".
func (t TeamConfig) ExtraMode() string {
	switch t.ExtraRounds {
	case TeamExtraAsk, TeamExtraNever:
		return t.ExtraRounds
	}
	return TeamExtraOnce
}

func boolDefault(b *bool, def bool) bool {
	if b == nil {
		return def
	}
	return *b
}

// KeepsRoomMemory reports room_memory (default true).
func (t TeamConfig) KeepsRoomMemory() bool { return boolDefault(t.RoomMemory, true) }

// SharesSummary reports share_summary (default true).
func (t TeamConfig) SharesSummary() bool { return boolDefault(t.ShareSummary, true) }

// Learns reports learn (default true).
func (t TeamConfig) Learns() bool { return boolDefault(t.Learn, true) }

// TelegramAllMessages reports telegram_all (default true).
func (t TeamConfig) TelegramAllMessages() bool { return boolDefault(t.TelegramAll, true) }

type RouteConfig struct {
	Channel string         `toml:"channel"`
	Agent   string         `toml:"agent"`
	Match   map[string]any `toml:"match"`
}

type MCPConfig struct {
	Command string            `toml:"command"`
	Args    []string          `toml:"args"`
	URL     string            `toml:"url"`
	Env     map[string]Secret `toml:"env"`
	Headers map[string]Secret `toml:"headers"`
	// Defer makes the server's tools deferrable (API-DTL-002). Nil or true
	// means deferrable; false always sends them and never counts them toward
	// the deferral threshold.
	Defer *bool `toml:"defer"`
}

// ModuleRow is the effective [[modules]] row.
type ModuleRow struct {
	ID       string         `toml:"id"`
	Module   string         `toml:"module"`
	Disabled bool           `toml:"disabled"`
	Config   map[string]any `toml:"config"`
}
