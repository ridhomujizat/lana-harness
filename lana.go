// Package lana is the embeddable lana-harness runtime.
package lana

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ridhomujizat/lana-harness/agent"
	_ "github.com/ridhomujizat/lana-harness/agent/compaction"
	_ "github.com/ridhomujizat/lana-harness/agent/knowledge"
	_ "github.com/ridhomujizat/lana-harness/agent/memcapture"
	"github.com/ridhomujizat/lana-harness/agent/titles"
	"github.com/ridhomujizat/lana-harness/config"
	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/agentcontrol"
	"github.com/ridhomujizat/lana-harness/internal/agenthome"
	"github.com/ridhomujizat/lana-harness/internal/attach"
	"github.com/ridhomujizat/lana-harness/internal/calendar"
	"github.com/ridhomujizat/lana-harness/internal/file"
	"github.com/ridhomujizat/lana-harness/internal/googleacct"
	"github.com/ridhomujizat/lana-harness/internal/jobs"
	"github.com/ridhomujizat/lana-harness/internal/llmcall"
	"github.com/ridhomujizat/lana-harness/internal/orchestration"
	"github.com/ridhomujizat/lana-harness/internal/pattern"
	"github.com/ridhomujizat/lana-harness/internal/projects"
	"github.com/ridhomujizat/lana-harness/internal/question"
	"github.com/ridhomujizat/lana-harness/internal/roommemory"
	"github.com/ridhomujizat/lana-harness/internal/routerdb"
	"github.com/ridhomujizat/lana-harness/internal/secretreq"
	"github.com/ridhomujizat/lana-harness/internal/toolbox"
	"github.com/ridhomujizat/lana-harness/internal/workflow"
	_ "github.com/ridhomujizat/lana-harness/mcp"
	_ "github.com/ridhomujizat/lana-harness/providers/anthropic"
	_ "github.com/ridhomujizat/lana-harness/providers/codex"
	_ "github.com/ridhomujizat/lana-harness/providers/commandcode"
	_ "github.com/ridhomujizat/lana-harness/providers/openai"
	"github.com/ridhomujizat/lana-harness/router"
	"github.com/ridhomujizat/lana-harness/runtime/mcphost"
	_ "github.com/ridhomujizat/lana-harness/store"
	"github.com/ridhomujizat/lana-harness/store/memstore"
	"github.com/ridhomujizat/lana-harness/tools"
	"github.com/ridhomujizat/lana-harness/tools/permission"
)

// ApprovalMode is the runtime's initial approval option.
type ApprovalMode int

const (
	PolicyNever ApprovalMode = iota
	PolicyTrust
)

// Options is the input to New.
type Options struct {
	Home      string
	Layers    []config.Layer
	Profile   string
	Tools     []core.Tool
	Approval  ApprovalMode
	Store     core.SessionStore
	Providers map[string]core.Provider
}

// Option is an additional option for New.
type Option func(*runtimeOptions)

type runtimeOptions struct {
	approve         ApproveFunc
	approveChannels map[string]bool
	ask             AskFunc
	askChannels     map[string]bool
	file            FileFunc
	discussionPost  DiscussionPostFunc
	secret          SecretFunc
	secretChannels  []string
}

// SecretFunc shows the secure secret input card of the secret_request tool in
// the session's channel and returns the outcome (spec 53). It writes the value
// to the secret store itself and never returns it.
type SecretFunc = func(ctx context.Context, req core.SecretRequest) core.SecretOutcome

// SecretRequestWith installs the secret request responder and the session
// channels it answers. Without it secret_request reports that it needs the
// web chat; a Telegram session always gets that error.
func SecretRequestWith(fn SecretFunc, channels ...string) Option {
	return func(o *runtimeOptions) {
		o.secret = fn
		o.secretChannels = append([]string(nil), channels...)
	}
}

// DiscussionPostFunc delivers one room discussion message to the session's
// channel (spec 47 REQ-RDS-033). name is the speaker's display name.
type DiscussionPostFunc = func(ctx context.Context, sessionID, name, text string)

// DiscussionPostWith installs the channel delivery of discussion messages.
// Without it a discussion is shown only in the web room.
func DiscussionPostWith(fn DiscussionPostFunc) Option {
	return func(o *runtimeOptions) { o.discussionPost = fn }
}

// ApproveFunc answers approvals for the library channel.
type ApproveFunc = func(ctx context.Context, req core.ApprovalRequest) core.ApprovalOutcome

// ApproveWith installs an approval responder.
func ApproveWith(fn ApproveFunc) Option {
	return func(o *runtimeOptions) { o.approve = fn }
}

// ApproveChannels sets the session channels the ApproveWith responder answers.
// The default is "library" and "cli"; other channels go to the next answerer.
func ApproveChannels(channels ...string) Option {
	return func(o *runtimeOptions) {
		o.approveChannels = map[string]bool{}
		for _, channel := range channels {
			o.approveChannels[channel] = true
		}
	}
}

// AskFunc answers questions for a session channel.
type AskFunc = func(ctx context.Context, req core.QuestionRequest) core.QuestionOutcome

// AskWith installs a question responder.
func AskWith(fn AskFunc) Option {
	return func(o *runtimeOptions) { o.ask = fn }
}

// AskChannels sets the session channels the AskWith responder answers.
// The default is "library" and "cli"; other channels go to the next answerer.
func AskChannels(channels ...string) Option {
	return func(o *runtimeOptions) {
		o.askChannels = map[string]bool{}
		for _, channel := range channels {
			o.askChannels[channel] = true
		}
	}
}

// FileFunc delivers a file sent by the send_file tool to the session's channel.
type FileFunc = func(ctx context.Context, req core.FileSendRequest) core.FileSendOutcome

// FileWith installs the file sender for the send_file tool. Without it the
// service writes the file/sent event and reports no delivery (the web chat
// reads the event from the stream).
func FileWith(fn FileFunc) Option {
	return func(o *runtimeOptions) { o.file = fn }
}

var (
	ErrEmptyPrompt     = errors.New("prompt is empty")
	ErrNoRoute         = errors.New("library route not found")
	ErrUnknownAgent    = agent.ErrUnknownAgent
	ErrEmptyText       = agent.ErrEmptyText
	ErrSessionBusy     = agent.ErrSessionBusy
	ErrSessionNotFound = agent.ErrSessionNotFound
	ErrClosed          = agent.ErrClosed
	ErrUnknownProvider = agent.ErrUnknownProvider
	ErrEmptyModel      = agent.ErrEmptyModel
	ErrInvalidModel    = agent.ErrInvalidModel
	ErrTeamModel       = agent.ErrTeamModel
	ErrUnknownMCP      = errors.New("mcp server is not configured")
	// ErrDraining refuses a new turn while the daemon shuts down
	// (REQ-TFB-002, API-TFB-008). Its text is the user-facing message.
	ErrDraining = errors.New("lana is restarting. Try again in a moment.") //nolint:staticcheck // ST1005: the contract fixes this user-facing text.
	// ErrTurnRunning refuses Continue while a turn runs (API-TFB-003).
	ErrTurnRunning = errors.New("a turn is running")
	// ErrNothingToContinue refuses Continue when the last turn ended normally
	// (API-TFB-003).
	ErrNothingToContinue = errors.New("the last turn ended normally")
	// ErrScanUnsupported is returned by ScanEvents when the session store does
	// not implement core.EventScanner (design.md §2).
	ErrScanUnsupported = errors.New("session store does not support event scanning")
	// ErrRoomStoreUnsupported is returned by the room store queries when the
	// session store does not implement core.AgentEventCounter or
	// core.RoomReadStore (REQ-ROOM-002, REQ-ROOM-005).
	ErrRoomStoreUnsupported = errors.New("session store does not support room queries")
	// ErrInvalidReplyTo refuses a send whose reply_to does not name an
	// automation message in the session's chain. Its text is the user-facing
	// message.
	ErrInvalidReplyTo = errors.New("reply_to must point at an automation message in this chat")
)

// ProviderError is an alias for core.ProviderError.
type ProviderError = core.ProviderError

// ToolEntry is one tool row of API-WEB-026.
type ToolEntry struct {
	Name      string `json:"name"`
	Risk      string `json:"risk"`
	AsksFirst bool   `json:"asks_first"`
	Enabled   bool   `json:"enabled"`
	Source    string `json:"source"`
}

// ToolGroup is one group of the tool catalog of API-WEB-026.
type ToolGroup struct {
	ID    string      `json:"id"`
	Label string      `json:"label"`
	Tools []ToolEntry `json:"tools"`
}

// toolCatalogGroupOrder is the built-in group order of API-WEB-026.
var toolCatalogGroupOrder = []struct {
	ID    string
	Label string
	Names []string
}{
	{ID: "files", Label: "Files", Names: []string{"read_file", "write_file", "edit_file", "glob", "grep", "send_file"}},
	{ID: "shell", Label: "Shell", Names: []string{"bash"}},
	{ID: "web", Label: "Web", Names: []string{"web_search", "web_fetch"}},
	{ID: "memory", Label: "Memory", Names: []string{"memory_read", "memory_write", "session_search"}},
	{ID: "knowledge", Label: "Knowledge", Names: []string{"knowledge_search", "knowledge_read", "knowledge_write", "knowledge_ingest"}},
	{ID: "skills", Label: "Skills", Names: []string{"skill_load", "skill_write"}},
	{ID: "mcp-admin", Label: "MCP", Names: []string{"mcp_manage"}},
	{ID: "calendar", Label: "Calendar", Names: []string{"calendar"}},
	{ID: "workflows", Label: "Workflows", Names: []string{"workflow"}},
	{ID: "stats", Label: "Stats", Names: []string{"usage_stats"}},
	{ID: "chat", Label: "Chat", Names: []string{"task", "task_continue", "orchestration_task", "ask_user", "secret_request", "discuss_start", "discuss_ask", "discuss_more", "discuss_end"}},
}

// Runtime is the library runtime.
type Runtime struct {
	ctx      context.Context
	cancel   context.CancelFunc
	coreCtx  *core.Context
	result   *config.Result
	registry *agent.Registry
	store    core.SessionStore
	// projects is the project store of spec 94; nil when the runtime has no
	// home or the store could not be opened.
	projects *projects.Store
	// jobs is the background-job registry of this process (REQ-JOB-018).
	jobs   *jobs.Registry
	closed atomic.Bool
	// cfgMu guards the live-applied sections of result.Config: Agents, Teams,
	// MCP, Providers, Combos, and Router. Routes, channels, web, and secrets
	// stay fixed.
	cfgMu sync.RWMutex
	// router is the LLM router of the llm module (spec 37); nil when the llm
	// service is not a *router.Router. routerRec is its async call recorder
	// over the session store, nil when the store keeps no router records.
	router    *router.Router
	routerRec *routerRecorder
	// routerKV keeps small router state such as the Claude Code model list;
	// nil when the store keeps no router records.
	routerKV routerdb.KVStore
	// toolHost serves lana's tools to Claude Code turns (ADR 0020).
	toolHost *mcphost.Host
	// draining refuses new turns while the daemon waits for running turns
	// (REQ-TFB-002).
	draining atomic.Bool
	closeMu  sync.Mutex
	closeErr error
	// claudeSignIns are the background sign-ins of Claude Code accounts
	// (REQ-CCT-012).
	claudeSignIns claudeSignIns
	// claudeUsage throttles the usage probes of Claude Code accounts
	// (spec 39 Revision 4).
	claudeUsage claudeUsageThrottle
	// agySignIns are the background sign-ins of Antigravity accounts
	// (REQ-AGY-010).
	agySignIns agySignIns
	// agyUsage throttles the usage probes of Antigravity accounts
	// (REQ-AGY-009).
	agyUsage claudeUsageThrottle
	// agyTiers are the last plan tiers of the Antigravity accounts
	// (API-AGY-020).
	agyTiers agyTiers
	// consolidateWG tracks the in-flight nightly knowledge consolidation started
	// by KnowledgeConsolidate, so Close joins it after cancelling rt.ctx and
	// before the store is shut down (REQ-KNU-041).
	consolidateWG sync.WaitGroup
	// sessionMu guards sessionLocks, which serializes ChannelSession
	// get-or-create per (channel, address, agent) key.
	sessionMu    sync.Mutex
	sessionLocks map[string]*sync.Mutex
	approve      ApproveFunc
	home         string
	// wfMu guards wfSessions, the live sessions of workflow runs in this
	// process (REQ-WF-005, REQ-WF-009, design §Runtime glue).
	wfMu       sync.Mutex
	wfSessions map[string]*workflowSession
	// knowledgeMu guards knowledgeCancel, the stop of the background knowledge
	// upkeep loop (REQ-KNU-011, design §9).
	knowledgeMu     sync.Mutex
	knowledgeCancel context.CancelFunc
	// workflows is the workflow service (REQ-WF-003, REQ-WF-007). It is never
	// nil after New.
	workflows *workflow.Service
	// workflowsOnce makes StartWorkflows start the service at most once, like
	// StartKnowledgeUpkeep.
	workflowsOnce sync.Once
	// orchestration is the Spec 99 durable task orchestration service.
	orchestration     *orchestration.Service
	orchestrationOnce sync.Once
	// calendar is the calendar service (spec #35, design §Runtime glue). It is
	// never nil after New.
	calendar *calendar.Service
	// calendarGoogle is the Google Calendar link of the calendar (REQ-CAL-012).
	calendarGoogle *calendar.Google
	// google holds the owner's Google accounts for the agents (spec 98).
	google *googleacct.Service
	// googleMu guards googleLinked, the sign-in time each managed Google
	// server was built from.
	googleMu     sync.Mutex
	googleLinked map[string]int64
	// calendarOnce makes StartCalendar start the scheduler at most once.
	calendarOnce sync.Once
	// calSender is the Telegram owner sender of calendar messages and notices
	// (SetCalendarTelegram).
	calSender calendarSender
	// toolbox is the installable-tools service (REQ-TB-001). It is never nil
	// after New.
	toolbox *toolbox.Service
	// toolboxMu guards toolboxNames, the tool names this runtime registered
	// from the toolbox. Built-in tools are registered elsewhere and are never
	// in the set, so syncToolboxTools never unregisters them.
	toolboxMu    sync.Mutex
	toolboxNames map[string]bool
	// toolboxWatch tracks the goroutine that refreshes the registered toolbox
	// tools on every toolbox change (REQ-TB-004).
	toolboxWatch sync.WaitGroup
	// routerUpkeepOnce makes StartRouterUpkeep start the call-record prune at
	// most once; routerUpkeep tracks that loop so Close joins it before the
	// store closes (spec 37, REQ-RTR-009).
	routerUpkeepOnce sync.Once
	routerUpkeep     sync.WaitGroup
	// titles names sessions after their first turn (spec 40). It is never
	// nil after New.
	titles *titles.Service
	// notify holds the notification bus and its feeders (spec #42).
	notify notifyState
	// agentControl owns the Workbench coding agents a Lana agent starts
	// (spec 101). Nil when the runtime has no home folder.
	agentControl *agentcontrol.Service
	// agentNotices is the saved notice layer of agentControl (T-006).
	agentNotices *agentcontrol.Notices
	// agentControlCore is the swappable Workbench core port of agentControl.
	agentControlCore *agentControlCoreSwitch
	// agentControlOnce makes StartAgentControl run at most once.
	agentControlOnce sync.Once
	// agentControlCancel stops the notice watcher loop.
	agentControlCancel context.CancelFunc
}

// Jobs returns the runtime's background-job registry (REQ-JOB-018,
// REQ-JOB-020). It is never nil after New.
func (rt *Runtime) Jobs() *jobs.Registry { return rt.jobs }

// RuntimeTasks returns the background tasks an external agent runtime, such as
// Claude Code, runs for a session (REQ-JBN-024).
func (rt *Runtime) RuntimeTasks(sessionID string) []core.RuntimeTask {
	return rt.registry.RuntimeTasks(sessionID)
}

// StopRuntimeTask stops one of those tasks. An unknown one returns
// core.ErrRuntimeTaskNotFound.
func (rt *Runtime) StopRuntimeTask(ctx context.Context, sessionID, taskID string) error {
	return rt.registry.StopRuntimeTask(ctx, sessionID, taskID)
}

func init() {
	core.RegisterModule("memstore", func() core.Module { return &memstoreModule{} })
	core.RegisterModule("provided_store", func() core.Module { return &providedStoreModule{} })
}

type memstoreModule struct{}

func (m *memstoreModule) ID() string                  { return "memstore" }
func (m *memstoreModule) Requires() []core.ServiceKey { return nil }
func (m *memstoreModule) Provides() []core.ServiceKey { return []core.ServiceKey{core.ServiceSessions} }
func (m *memstoreModule) Install(b *core.Builder, cfg core.ModuleConfig) error {
	return b.Provide(core.ServiceSessions, memstore.New())
}
func (m *memstoreModule) Stop(context.Context) error { return nil }

type providedStoreModule struct{}

func (m *providedStoreModule) ID() string                  { return "provided_store" }
func (m *providedStoreModule) Requires() []core.ServiceKey { return nil }
func (m *providedStoreModule) Provides() []core.ServiceKey {
	return []core.ServiceKey{core.ServiceSessions}
}
func (m *providedStoreModule) Install(b *core.Builder, cfg core.ModuleConfig) error {
	raw, ok := cfg.Values["_store"]
	if !ok {
		return fmt.Errorf("provided_store without _store")
	}
	store, ok := raw.(core.SessionStore)
	if !ok || store == nil {
		return fmt.Errorf("_store is not a SessionStore")
	}
	return b.Provide(core.ServiceSessions, store)
}
func (m *providedStoreModule) Stop(context.Context) error { return nil }

// migrateUser runs the API-HOME-003 migration for a runtime open.
func migrateUser(home string, cfg core.Config) {
	if home == "" {
		return
	}
	candidates := make([]string, 0, len(cfg.Agents))
	for name := range cfg.Agents {
		candidates = append(candidates, name)
	}
	sort.Strings(candidates)
	defaultAgent := ""
	for _, route := range cfg.Routes {
		if route.Channel == "cli" {
			defaultAgent = route.Agent
			break
		}
	}
	migration, err := agenthome.MigrateUser(home, candidates, defaultAgent)
	if err != nil {
		slog.Warn("cannot migrate user file", "error", err)
		return
	}
	if migration.Source != "" {
		slog.Info("migrated user file from agent " + migration.Source)
		return
	}
	if warning := migration.Warning(home); warning != "" {
		slog.Warn(warning)
	}
}

// New builds the library runtime.
func New(ctx context.Context, opts Options, options ...Option) (*Runtime, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var runtimeOpts runtimeOptions
	for _, option := range options {
		option(&runtimeOpts)
	}
	result, err := config.Load(ctx, config.Options{Home: opts.Home, Layers: opts.Layers, Profile: opts.Profile})
	if err != nil {
		return nil, err
	}
	migrateUser(opts.Home, result.Config)
	setCustomTools(result.Config.Modules, opts.Tools)
	setProviders(result.Config.Modules, opts.Providers)
	if opts.Store != nil {
		if err := replaceModule(result.Config.Modules, "store", "provided_store", map[string]any{"_store": opts.Store}); err != nil {
			return nil, err
		}
	} else if opts.Home == "" {
		if err := replaceModule(result.Config.Modules, "store", "memstore", nil); err != nil {
			return nil, err
		}
	}
	coreCtx, err := core.Boot(ctx, core.BootInput{Config: result.Config, Secrets: result.Secrets, Profile: result.Profile, Home: opts.Home})
	if err != nil {
		return nil, err
	}
	registry, _ := coreCtx.Agents.(*agent.Registry)
	if registry == nil {
		_ = coreCtx.Shutdown(ctx)
		return nil, fmt.Errorf("service agents not available")
	}
	// ONE background-job registry per runtime, next to the spill store. Jobs
	// live and die with the process (REQ-JOB-018).
	jobsRegistry := jobs.New(opts.Home)
	// REQ-JBN-001, REQ-JBN-002: a job that ends (exit, or a kill that is not
	// the agent's own job_kill, and not a shutdown) sends one notice to the
	// session that owns it. The tail is read without moving the job_output
	// cursor, and reap marks the job announced so the next turn's <context>
	// skips it. The hook runs on the reaper goroutine, outside the registry
	// lock.
	jobsRegistry.OnEnd = func(job jobs.Job) {
		tail, err := jobsRegistry.Tail(job.SessionID, job.ID, 2000)
		if err != nil {
			slog.Warn("job notice tail read failed", "session_id", job.SessionID, "job_id", job.ID, "error", err)
		}
		status := "killed"
		if job.Status == jobs.StatusExited {
			status = "exited"
		}
		notice := core.JobNotice{ID: job.ID, Command: job.Command, Status: status, ExitCode: job.ExitCode, Tail: tail}
		if job.StoppedByOwner {
			notice.StoppedBy = "owner"
		}
		runtimeLabel := jobAgeLabel(job.EndedAt.Sub(job.StartedAt))
		if err := registry.SendJobNotice(job.SessionID, notice, agent.JobNoticeText(notice, runtimeLabel)); err != nil {
			slog.Warn("job notice send failed", "session_id", job.SessionID, "job_id", job.ID, "error", err)
		}
	}
	registry.SetJobs(agent.NewJobService(jobsRegistry))
	questionService := question.New(coreCtx.Sessions, coreCtx.Hooks)
	coreCtx.Questions = questionService
	registry.SetQuestions(questionService)
	fileService := file.New(coreCtx.Sessions, coreCtx.Hooks)
	registry.SetFiles(fileService)
	// Spec 53: secret_request writes only names and outcomes; the responder
	// (the web broker) writes the value to secrets.env itself.
	secretService := secretreq.New(coreCtx.Sessions, secretExists(opts.Home))
	if runtimeOpts.secret != nil {
		secretService.SetResponder(runtimeOpts.secret, runtimeOpts.secretChannels...)
	}
	registry.SetSecretRequests(secretService)
	if opts.Approval == PolicyTrust {
		coreCtx.Hooks.ToolsPreExecute.Use(func(context.Context, core.ToolsPreExecuteInput, core.Next[core.ToolsPreExecuteInput, core.ToolDecision]) (core.ToolDecision, error) {
			return core.ToolDecision{Allowed: true}, nil
		}, core.WithPrepend())
	}
	if runtimeOpts.approve != nil {
		fn := runtimeOpts.approve
		channels := runtimeOpts.approveChannels
		if channels == nil {
			channels = map[string]bool{"library": true, "cli": true}
		}
		coreCtx.Hooks.ApprovalRequest.Use(func(ctx context.Context, req core.ApprovalRequest, next core.Next[core.ApprovalRequest, core.ApprovalOutcome]) (outcome core.ApprovalOutcome, err error) {
			info, infoErr := coreCtx.Sessions.Info(ctx, req.SessionID)
			if infoErr != nil || !channels[info.Channel] {
				return next(ctx, req)
			}
			defer func() {
				if recovered := recover(); recovered != nil {
					outcome = core.OutcomeUnavailable
					err = nil
				}
			}()
			outcome = fn(ctx, req)
			if !validApprovalOutcome(outcome) {
				outcome = core.OutcomeUnavailable
			}
			return outcome, nil
		})
	}
	if runtimeOpts.ask != nil {
		fn := runtimeOpts.ask
		channels := runtimeOpts.askChannels
		if channels == nil {
			channels = map[string]bool{"library": true, "cli": true}
		}
		coreCtx.Hooks.QuestionAsk.Use(func(ctx context.Context, req core.QuestionRequest, next core.Next[core.QuestionRequest, core.QuestionOutcome]) (outcome core.QuestionOutcome, err error) {
			info, infoErr := coreCtx.Sessions.Info(ctx, req.SessionID)
			if infoErr != nil || !channels[info.Channel] {
				return next(ctx, req)
			}
			defer func() {
				if recovered := recover(); recovered != nil {
					outcome = questionNoResponder()
					err = nil
				}
			}()
			outcome = fn(ctx, req)
			if !validQuestionOutcome(outcome) {
				outcome = questionNoResponder()
			}
			return outcome, nil
		})
	}
	if runtimeOpts.file != nil {
		fn := runtimeOpts.file
		coreCtx.Hooks.FileSend.Use(func(ctx context.Context, req core.FileSendRequest, _ core.Next[core.FileSendRequest, core.FileSendOutcome]) (outcome core.FileSendOutcome, err error) {
			defer func() {
				if recovered := recover(); recovered != nil {
					outcome = core.FileSendOutcome{}
					err = nil
				}
			}()
			return fn(ctx, req), nil
		})
	}
	root, cancel := context.WithCancel(context.Background())
	rt := &Runtime{
		ctx: root, cancel: cancel, coreCtx: coreCtx, result: result,
		registry: registry, store: coreCtx.Sessions, approve: runtimeOpts.approve, home: opts.Home,
		jobs: jobsRegistry, wfSessions: map[string]*workflowSession{},
		toolboxNames: map[string]bool{},
	}
	rt.attachRouterStores()
	// Spec 94: the project store lives under <home>/projects; a store that
	// cannot be opened is logged and leaves project features off.
	if rt.home != "" {
		projectStore, err := projects.Open(rt.home)
		if err != nil {
			slog.Warn("projects: cannot open store", "home", rt.home, "error", err)
		} else {
			rt.projects = projectStore
		}
	}
	registry.SetProjectHooks(rt.projectPrompt, rt.attachRoot)
	// Spec 94 REQ-PJ-053: the permission rule asks before a project chat edits
	// a file another running chat of the same project just wrote.
	fileTouches := newFileTouchTracker(rt)
	if svc, ok := coreCtx.Lookup(permission.ServiceKeyPermission); ok {
		if engine, ok := svc.(*permission.Engine); ok {
			engine.Touches = fileTouches
		}
	}
	coreCtx.Hooks.ToolsPostExecute.Use(fileTouches.toolsPostExecute)
	// Spec 47: after a discussion, members get the summary in their own room
	// and the session's channel gets every message.
	registry.SetDiscussionShare(&discussionShare{rt: rt, post: runtimeOpts.discussionPost})
	// Spec 40: name sessions in the background after their first turn.
	rt.startTitles()
	// Spec 38, spec 39: Claude Code turns report usage, plan windows, and the
	// model list to the router.
	registry.SetExternalHooks(rt.externalHooks())
	// ADR 0020: lana's tools reach Claude Code turns over a loopback MCP
	// server, which listens on the first Claude Code turn.
	rt.toolHost = mcphost.New(mcphost.Options{Logger: slog.Default()})
	registry.SetToolHost(rt.toolHost)
	// REQ-WF-009, AC-WF-016: the workflow tool gate is prepended so a worker's
	// tool list, step budget and lock are decided before the permission engine
	// asks the owner. It only acts on sessions a workflow run registered.
	coreCtx.Hooks.ToolsPreExecute.Use(rt.workflowToolGate, core.WithPrepend())
	// The workflow service uses the session store when it implements
	// workflow.Store, else an in-memory store (design §Runtime glue).
	var wfStore workflow.Store = workflow.NewMemStore()
	if st, ok := rt.store.(workflow.Store); ok {
		wfStore = st
	}
	rt.workflows = workflow.NewService(wfStore, rt.WorkflowDeps(),
		workflow.WithSessionCheck(rt.IsWorkflowSession),
		workflow.WithLogger(slog.Default()))
	// Spec #33: the Message node's "web" channel posts into the agent's web
	// chat, so a workflow report lands where the owner reads the agent. It is
	// always available.
	rt.workflows.RegisterChannel("web", "Web chat", true, func(ctx context.Context, req workflow.MessageRequest) error {
		_, err := rt.PostAgentMessage(ctx, req.Agent, req.Text, "workflow", req.WorkflowName)
		return err
	}, nil)
	// Spec #35: the calendar service shares the session store when it
	// implements calendar.Store and reads workflow slots and runs from wfStore.
	// Its Google sync uses the accounts of spec 98.
	rt.newGoogle()
	rt.newCalendar(wfStore)
	rt.syncGoogle()
	// The workflow and usage_stats agent tools read the services built above.
	rt.registerWorkflowTool()
	rt.registerUsageStatsTool()
	// Spec 99: durable project and standalone Workbench task orchestration.
	rt.initOrchestration()
	// Spec 101: coding agents controlled by this Lana agent.
	rt.initAgentControl()
	// REQ-TB-001, REQ-TB-004: one toolbox service per runtime, over
	// <LANA_HOME>/tools, with the secret store as its env resolver. The
	// installed commands are registered at once and refreshed on every change.
	rt.toolbox = toolbox.New(rt.toolboxRoot(),
		toolbox.WithSecrets(rt.toolboxSecret),
		toolbox.WithLogger(slog.Default()))
	rt.syncToolboxTools()
	rt.wireToolboxPath()
	rt.toolboxWatch.Add(1)
	go rt.watchToolbox()
	return rt, nil
}

// ApplyConfig replaces the live sections of the loaded config: agents, teams,
// MCP, and the router's providers, combos, and cooldown (REQ-RTR-008). Routes,
// channels, web, and secrets are not applied (REQ-TFB-006). A router config
// the router rejects returns the error and changes nothing.
func (rt *Runtime) ApplyConfig(cfg core.Config) error {
	if rt.router != nil {
		rcfg, err := router.ConfigFromCore(cfg)
		if err != nil {
			return err
		}
		if err := rt.router.Apply(rcfg); err != nil {
			return err
		}
	}
	agents := make(map[string]core.AgentConfig, len(cfg.Agents))
	for name, agentCfg := range cfg.Agents {
		// API-CCT-002: a legacy runtime agent is its claude-code address.
		agents[name] = llmcall.NormalizeAgent(agentCfg)
	}
	teams := make(map[string]core.TeamConfig, len(cfg.Teams))
	for name, teamCfg := range cfg.Teams {
		teams[name] = teamCfg
	}
	mcpCfg := make(map[string]core.MCPConfig, len(cfg.MCP))
	for name, serverCfg := range cfg.MCP {
		mcpCfg[name] = serverCfg
	}
	rt.cfgMu.Lock()
	rt.result.Config.Agents = agents
	rt.result.Config.Teams = teams
	rt.result.Config.MCP = mcpCfg
	rt.result.Config.Providers = cfg.Providers
	rt.result.Config.Combos = cfg.Combos
	rt.result.Config.Router = cfg.Router
	live := rt.result.Config
	rt.cfgMu.Unlock()
	if rt.registry != nil {
		rt.registry.ApplyConfig(cfg)
	}
	// The permission engine and approval service read agent permission,
	// rules, and workspace from their own config copy; refresh it so a saved
	// change applies to the next tool call without a restart.
	if applier, ok := rt.coreCtx.Approval.(interface{ ApplyConfig(core.Config) }); ok {
		applier.ApplyConfig(live)
	}
	return nil
}

// NonLiveConfig returns the loaded config with the live-applied sections
// cleared. The web backend compares a save against it to tell a live change
// from a restart-only one (REQ-TFB-006).
func (rt *Runtime) NonLiveConfig() core.Config {
	rt.cfgMu.RLock()
	defer rt.cfgMu.RUnlock()
	cfg := rt.result.Config
	cfg.Agents = nil
	cfg.Teams = nil
	cfg.MCP = nil
	// Spec 37 REQ-RTR-008: providers, combos, and [router] apply live.
	cfg.Providers = nil
	cfg.Combos = nil
	cfg.Router = core.RouterConfig{}
	return cfg
}

// agents returns the loaded agent map. The map itself is never changed in
// place, so the snapshot stays valid after the lock is released.
func (rt *Runtime) agents() map[string]core.AgentConfig {
	rt.cfgMu.RLock()
	defer rt.cfgMu.RUnlock()
	return rt.result.Config.Agents
}

// teams returns the loaded team map.
func (rt *Runtime) teams() map[string]core.TeamConfig {
	rt.cfgMu.RLock()
	defer rt.cfgMu.RUnlock()
	return rt.result.Config.Teams
}

// routes returns the loaded route list.
func (rt *Runtime) routes() []core.RouteConfig {
	rt.cfgMu.RLock()
	defer rt.cfgMu.RUnlock()
	return rt.result.Config.Routes
}

// mcpConfig returns the loaded MCP server map.
func (rt *Runtime) mcpConfig() map[string]core.MCPConfig {
	rt.cfgMu.RLock()
	defer rt.cfgMu.RUnlock()
	return rt.result.Config.MCP
}

func replaceModule(rows []core.ModuleRow, id, module string, values map[string]any) error {
	for i := range rows {
		if rows[i].ID != id {
			continue
		}
		rows[i].Module = module
		if values != nil {
			if rows[i].Config == nil {
				rows[i].Config = map[string]any{}
			}
			for key, value := range values {
				rows[i].Config[key] = value
			}
		}
		return nil
	}
	return fmt.Errorf("module row '%s' not found", id)
}

func setProviders(rows []core.ModuleRow, providers map[string]core.Provider) {
	if len(providers) == 0 {
		return
	}
	for i := range rows {
		if rows[i].ID != "llm" {
			continue
		}
		if rows[i].Config == nil {
			rows[i].Config = map[string]any{}
		}
		rows[i].Config["_providers"] = providers
	}
}

func setCustomTools(rows []core.ModuleRow, custom []core.Tool) {
	if len(custom) == 0 {
		return
	}
	for i := range rows {
		if rows[i].ID != "tools" {
			continue
		}
		if rows[i].Config == nil {
			rows[i].Config = map[string]any{}
		}
		rows[i].Config["_custom_tools"] = custom
	}
}

func (rt *Runtime) closedError() error {
	if rt.closed.Load() {
		return ErrClosed
	}
	return nil
}

// SetDraining refuses new turns from now on. The daemon sets it at the start of
// a drain and clears it again when a pending restart is cancelled
// (REQ-TFB-002, API-TFB-008).
func (rt *Runtime) SetDraining(draining bool) {
	rt.draining.Store(draining)
}

// Draining reports whether the runtime refuses new turns.
func (rt *Runtime) Draining() bool {
	return rt.draining.Load()
}

// drainError returns ErrDraining while the runtime drains.
func (rt *Runtime) drainError() error {
	if rt.draining.Load() {
		return ErrDraining
	}
	return nil
}

// RunningTurnCount reports the number of turns owned by this process.
func (rt *Runtime) RunningTurnCount() int {
	if rt.registry == nil {
		return 0
	}
	return rt.registry.RunningTurnCount()
}

// InterruptAll cancels every turn running in this process with cause and
// returns how many turns it interrupted (REQ-TFB-002). The cause selects the
// turn/end message in agent/turn.go (API-TFB-001).
func (rt *Runtime) InterruptAll(cause error) int {
	if rt.registry == nil {
		return 0
	}
	return rt.registry.InterruptAll(cause)
}

func (rt *Runtime) routeAgent(agentName string) (string, error) {
	if agentName != "" {
		if rt.IsTeam(agentName) {
			return agentName, nil
		}
		if _, ok := rt.agents()[agentName]; !ok {
			return "", fmt.Errorf("%w: %s", ErrUnknownAgent, agentName)
		}
		return agentName, nil
	}
	for _, route := range rt.routes() {
		if route.Channel == "library" {
			return route.Agent, nil
		}
	}
	return "", ErrNoRoute
}

// resolveExisting returns the session named by id or prefix, and whether one
// was found. An empty id finds nothing.
func (rt *Runtime) resolveExisting(ctx context.Context, id string) (core.SessionInfo, bool, error) {
	if id == "" {
		return core.SessionInfo{}, false, nil
	}
	matches, err := rt.store.FindPrefix(ctx, id)
	if err != nil {
		return core.SessionInfo{}, false, err
	}
	info, err := core.ResolvePrefix(matches, id)
	if err != nil {
		return core.SessionInfo{}, false, err
	}
	return info, true, nil
}

// newSessionWorkspace is the workspace a new library session is created with:
// the agent's configured workspace, or the working directory, normalized.
func (rt *Runtime) newSessionWorkspace(agentName string) (string, error) {
	workspace, err := os.Getwd()
	if err != nil {
		return "", err
	}
	if agentCfg, ok := rt.agentConfig(agentName); ok && agentCfg.Workspace != "" {
		workspace = agentCfg.Workspace
	}
	return normalizeWorkspace(workspace)
}

// validateAttachments rejects every path that is not a regular file under the
// session's attachments root directory, naming the path (REQ-ATT-008).
func validateAttachments(root string, paths []string) error {
	for _, path := range paths {
		if _, err := attach.Resolve(root, path); err != nil {
			return fmt.Errorf("attachment %s: %w", path, err)
		}
	}
	return nil
}

func (rt *Runtime) openSession(ctx context.Context, req Request, agentName, channel string) (core.SessionInfo, error) {
	if info, found, err := rt.resolveExisting(ctx, req.SessionID); err != nil || found {
		if err != nil {
			return core.SessionInfo{}, err
		}
		if err := rt.CheckProjectSend(info); err != nil {
			return core.SessionInfo{}, err
		}
		// REQ-ATT-008: a rejected path is refused before the turn starts.
		if err := validateAttachments(rt.attachRoot(info), req.Attachments); err != nil {
			return core.SessionInfo{}, err
		}
		return info, nil
	}
	// REQ-ATT-008: the workspace is computed and the attachments validated
	// before any session is created, so a rejected path leaves no new session.
	workspace, err := rt.newSessionWorkspace(agentName)
	if err != nil {
		return core.SessionInfo{}, err
	}
	if err := validateAttachments(workspace, req.Attachments); err != nil {
		return core.SessionInfo{}, err
	}
	return rt.store.Create(ctx, core.NewSession{Agent: agentName, Channel: channel, Workspace: workspace})
}

func normalizeWorkspace(path string) (string, error) {
	if strings.HasPrefix(path, "~") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(path, "~"), "/"))
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved, nil
	}
	return abs, nil
}

// Request is the input to Run or Stream.
type Request struct {
	Agent     string
	Prompt    string
	SessionID string
	// Attachments are workspace-relative paths of files the owner sends with
	// the message (API-ATT-006, REQ-ATT-008). Each must be a file under the
	// session workspace's attachments/ directory.
	Attachments []string
	// ReplyTo names the seq of an automation message (an assistant/message
	// with a source) in the session's chain that the prompt replies to; 0 means
	// an ordinary message. An invalid value fails the send with
	// ErrInvalidReplyTo.
	ReplyTo int64
}

// Usage is the token count of one turn.
type Usage struct {
	InputTokens  int
	OutputTokens int
}

// Result is the outcome of one turn.
type Result struct {
	Text       string
	SessionID  string
	StopReason string
	Usage      Usage
	// Model is the model that served the turn as `lana run` shows it: the
	// legacy "provider:model", the router target "provider/model" that
	// answered (else the requested combo or address), or "claude-agent/<model>"
	// for a Claude Agent. It is empty when no agent was resolved.
	Model string
}

const (
	StopEndTurn   = "end_turn"
	StopMaxSteps  = "max_steps"
	StopLoop      = "loop"
	StopCancelled = "cancelled"
	StopError     = "error"
)

// Run executes one turn.
func (rt *Runtime) Run(ctx context.Context, req Request) (Result, error) {
	return rt.run(ctx, req, "library")
}

// RunCLI starts a one-shot CLI turn with the configured agent workspace.
// Leave its address empty so it never becomes the last interactive chat.
func (rt *Runtime) RunCLI(ctx context.Context, req Request) (Result, error) {
	return rt.run(ctx, req, "cli")
}

func (rt *Runtime) run(ctx context.Context, req Request, channel string) (Result, error) {
	if err := rt.closedError(); err != nil {
		return Result{}, err
	}
	if err := rt.drainError(); err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(req.Prompt) == "" && len(req.Attachments) == 0 {
		return Result{}, ErrEmptyPrompt
	}
	agentName, err := rt.agentFor(ctx, req)
	if err != nil {
		return Result{}, err
	}
	info, err := rt.openSession(ctx, req, agentName, channel)
	if err != nil {
		return Result{Model: rt.turnModel(ctx, "", "", agentName)}, err
	}
	reply, err := rt.resolveReplyRef(ctx, info.ID, req.ReplyTo)
	if err != nil {
		return Result{SessionID: info.ID, Model: rt.turnModel(ctx, info.ID, "", info.Agent)}, err
	}
	turnID, err := rt.registry.StartReply(ctx, info.ID, req.Prompt, reply, req.Attachments...)
	if err != nil {
		return Result{SessionID: info.ID, Model: rt.turnModel(ctx, info.ID, "", info.Agent)}, err
	}
	stopWatch := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = rt.registry.Cancel(context.Background(), info.ID)
		case <-stopWatch:
		}
	}()
	turnResult, err := rt.registry.Wait(context.Background(), turnID)
	close(stopWatch)
	if err != nil {
		return Result{}, err
	}
	result := Result{
		Text: turnResult.Text, SessionID: info.ID, StopReason: turnResult.StopReason,
		Usage: Usage{InputTokens: int(turnResult.Usage.InputTokens), OutputTokens: int(turnResult.Usage.OutputTokens)},
		Model: rt.turnModel(context.WithoutCancel(ctx), info.ID, turnID, info.Agent),
	}
	if turnResult.Err != nil {
		return result, turnResult.Err
	}
	return result, nil
}

// CanContinue reports why a continue turn may not start: ErrDraining while the
// daemon drains, ErrTurnRunning while a turn runs, or ErrNothingToContinue when
// the session's last turn ended normally (API-TFB-003, REQ-TFB-005).
func (rt *Runtime) CanContinue(ctx context.Context, sessionID string) error {
	if err := rt.closedError(); err != nil {
		return err
	}
	if err := rt.drainError(); err != nil {
		return err
	}
	info, err := rt.SessionInfo(ctx, sessionID)
	if err != nil {
		return err
	}
	if rt.TurnActive(info.ID) {
		return ErrTurnRunning
	}
	end, _, ok, err := rt.lastTurn(ctx, info.ID)
	if err != nil {
		return err
	}
	if !ok || end.Reason == StopEndTurn {
		return ErrNothingToContinue
	}
	return nil
}

// Continue starts a turn that resumes the session's last turn. The new turn's
// user message carries continue=true and continue_reason, and its text asks the
// model to carry on from where the turn stopped (API-TFB-003, API-TFB-004,
// REQ-TFB-005).
func (rt *Runtime) Continue(ctx context.Context, sessionID string) (Result, error) {
	if err := rt.CanContinue(ctx, sessionID); err != nil {
		return Result{}, err
	}
	info, err := rt.SessionInfo(ctx, sessionID)
	if err != nil {
		return Result{}, err
	}
	end, steps, _, err := rt.lastTurn(ctx, info.ID)
	if err != nil {
		return Result{}, err
	}
	text := "Continue the previous task from where it stopped. It ended because: " + continueReasonText(end, steps)
	turnID, err := rt.registry.StartContinue(ctx, info.ID, text, end.Reason)
	if err != nil {
		return Result{}, err
	}
	stopWatch := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = rt.registry.Cancel(context.Background(), info.ID)
		case <-stopWatch:
		}
	}()
	turnResult, err := rt.registry.Wait(context.Background(), turnID)
	close(stopWatch)
	if err != nil {
		return Result{}, err
	}
	result := Result{
		Text: turnResult.Text, SessionID: info.ID, StopReason: turnResult.StopReason,
		Usage: Usage{InputTokens: int(turnResult.Usage.InputTokens), OutputTokens: int(turnResult.Usage.OutputTokens)},
		Model: rt.turnModel(context.WithoutCancel(ctx), info.ID, turnID, info.Agent),
	}
	if turnResult.Err != nil {
		return result, turnResult.Err
	}
	return result, nil
}

// lastTurn returns the session's last turn/end, the number of steps that turn
// ran, and whether a turn/end exists (API-TFB-003).
func (rt *Runtime) lastTurn(ctx context.Context, sessionID string) (core.TurnEnd, int, bool, error) {
	events, err := rt.store.ChainEvents(ctx, sessionID)
	if err != nil {
		return core.TurnEnd{}, 0, false, err
	}
	var end core.TurnEnd
	turnID := ""
	found := false
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Kind != core.KindTurnEnd {
			continue
		}
		if err := json.Unmarshal(events[i].Payload, &end); err != nil {
			return core.TurnEnd{}, 0, false, err
		}
		turnID = events[i].TurnID
		if turnID == "" {
			turnID = end.TurnID
		}
		found = true
		break
	}
	if !found {
		return core.TurnEnd{}, 0, false, nil
	}
	steps := 0
	for _, event := range events {
		if event.Kind == core.KindStepStart && event.TurnID == turnID {
			steps++
		}
	}
	return end, steps, true, nil
}

// continueReasonText renders the plain reason line of a continue request
// (REQ-TFB-004, REQ-TFB-005).
func continueReasonText(end core.TurnEnd, steps int) string {
	switch end.Reason {
	case StopCancelled:
		return "Stopped by you."
	case "interrupted":
		return "lana restarted while working."
	case StopError:
		message := ""
		if end.Error != nil {
			message = end.Error.Message
		}
		return "Stopped by an error: " + message
	case StopMaxSteps:
		return fmt.Sprintf("Stopped after the step limit (%d steps).", steps)
	default:
		return ""
	}
}

// Event is an event from Stream.
type Event interface{ isEvent() }

type Session struct {
	SessionID string
	Agent     string
	Model     string
}
type TextDelta struct{ Text string }
type ToolCall struct {
	CallID string
	Name   string
	Input  json.RawMessage
}
type ToolResult struct {
	CallID string
	Status string
	Output string
}
type Done struct{ Result Result }

func (Session) isEvent()    {}
func (TextDelta) isEvent()  {}
func (ToolCall) isEvent()   {}
func (ToolResult) isEvent() {}
func (Done) isEvent()       {}

// Stream yields the turn's events as an iterator.
func (rt *Runtime) Stream(ctx context.Context, req Request) iter.Seq2[Event, error] {
	return func(yield func(Event, error) bool) {
		if err := rt.closedError(); err != nil {
			yield(nil, err)
			return
		}
		if err := rt.drainError(); err != nil {
			yield(nil, err)
			return
		}
		if strings.TrimSpace(req.Prompt) == "" && len(req.Attachments) == 0 {
			yield(nil, ErrEmptyPrompt)
			return
		}
		agentName, err := rt.agentFor(ctx, req)
		if err != nil {
			yield(nil, err)
			return
		}
		info, err := rt.openSession(ctx, req, agentName, "library")
		if err != nil {
			yield(nil, err)
			return
		}
		reply, err := rt.resolveReplyRef(ctx, info.ID, req.ReplyTo)
		if err != nil {
			yield(nil, err)
			return
		}
		turnID, err := rt.registry.StartReply(ctx, info.ID, req.Prompt, reply, req.Attachments...)
		if err != nil {
			yield(nil, err)
			return
		}
		stopWatch := make(chan struct{})
		go func() {
			select {
			case <-ctx.Done():
				_ = rt.registry.Cancel(context.Background(), info.ID)
			case <-stopWatch:
			}
		}()
		turnResult, err := rt.registry.Wait(context.Background(), turnID)
		close(stopWatch)
		if err != nil {
			yield(nil, err)
			return
		}
		model := rt.AgentModel(agentName)
		if !yield(Session{SessionID: info.ID, Agent: agentName, Model: model}, nil) {
			return
		}
		events, err := rt.store.ChainEvents(context.Background(), info.ID)
		if err != nil {
			yield(nil, err)
			return
		}
		for _, event := range events {
			if event.TurnID != turnID {
				continue
			}
			switch event.Kind {
			case core.KindAssistantMessage:
				var payload core.AssistantMessage
				if err := json.Unmarshal(event.Payload, &payload); err != nil {
					yield(nil, err)
					return
				}
				for _, block := range payload.Content {
					if block.Kind == core.BlockText && block.Text != "" {
						if !yield(TextDelta{Text: block.Text}, nil) {
							return
						}
					}
				}
			case core.KindToolCall:
				var payload core.ToolCallPayload
				if err := json.Unmarshal(event.Payload, &payload); err != nil {
					yield(nil, err)
					return
				}
				if !yield(ToolCall{CallID: payload.CallID, Name: payload.Name, Input: payload.Input}, nil) {
					return
				}
			case core.KindToolResult:
				var payload core.ToolResultPayload
				if err := json.Unmarshal(event.Payload, &payload); err != nil {
					yield(nil, err)
					return
				}
				if !yield(ToolResult{CallID: payload.CallID, Status: string(payload.Status), Output: payload.Output}, nil) {
					return
				}
			}
		}
		result := Result{
			Text: turnResult.Text, SessionID: info.ID, StopReason: turnResult.StopReason,
			Usage: Usage{InputTokens: int(turnResult.Usage.InputTokens), OutputTokens: int(turnResult.Usage.OutputTokens)},
		}
		if !yield(Done{Result: result}, nil) {
			return
		}
		if turnResult.Err != nil {
			yield(nil, turnResult.Err)
		}
	}
}

// Close shuts down the runtime.
func (rt *Runtime) Close() error {
	rt.closeMu.Lock()
	defer rt.closeMu.Unlock()
	if rt.closed.Load() {
		return rt.closeErr
	}
	rt.closed.Store(true)
	// Spec 78: no new router call starts a Claude Code or Antigravity CLI.
	if rt.router != nil {
		rt.router.SetRuntimeStreamer(nil)
	}
	// REQ-CCT-012: stop the running Claude Code sign-ins.
	rt.cancelClaudeSignIns()
	// REQ-AGY-010: stop the running Antigravity sign-ins.
	rt.cancelAntigravitySignIns()
	// REQ-JOB-018: kill every background job's process group on shutdown.
	if rt.jobs != nil {
		rt.jobs.Shutdown()
	}
	// REQ-KNU-011: stop the knowledge upkeep loop first, so the module drain
	// below waits for an in-flight pass before the process exits.
	rt.knowledgeMu.Lock()
	cancelKnowledge := rt.knowledgeCancel
	rt.knowledgeMu.Unlock()
	if cancelKnowledge != nil {
		cancelKnowledge()
	}
	// REQ-WF-007: stop the workflow engine and scheduler before the agent
	// registry closes, so a run goroutine waiting on an agent turn ends first.
	// Close cancels the engine context, which cancels its turns. The calendar
	// stops first, since its actions start agent turns and workflow runs.
	if rt.google != nil {
		rt.google.Close()
	}
	if rt.calendarGoogle != nil {
		rt.calendarGoogle.Close()
	}
	if rt.calendar != nil {
		rt.calendar.Close()
	}
	if rt.orchestration != nil {
		rt.orchestration.Close()
	}
	if rt.agentControlCancel != nil {
		rt.agentControlCancel()
	}
	if rt.workflows != nil {
		rt.workflows.Close()
	}
	rt.cancel()
	// Join the in-flight nightly consolidation before the store closes, so it
	// cannot write to a store Shutdown has already closed (REQ-KNU-041).
	rt.consolidateWG.Wait()
	// The router prune loop stops with rt.ctx; join it before the store closes.
	rt.routerUpkeep.Wait()
	// REQ-TB-003, REQ-TB-004: stop the toolbox jobs and the tool refresh loop
	// before the registry closes, so no toolbox change touches a closing
	// registry.
	if rt.toolbox != nil {
		rt.toolbox.Close()
	}
	rt.toolboxWatch.Wait()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.registry.Close(ctx); err != nil {
		rt.closeErr = err
	}
	// Spec 40: the turns have stopped, so no new title pass starts; the
	// running ones stop with rt.ctx. Join them before the store closes.
	if rt.titles != nil {
		rt.titles.Wait()
	}
	// ADR 0020: the Claude processes have stopped; stop the MCP host.
	if rt.toolHost != nil {
		_ = rt.toolHost.Close()
	}
	// Spec 37: the turns have stopped; flush the router's limit snapshots and
	// the buffered call records while the store is still open.
	rt.closeRouterStores()
	if err := rt.coreCtx.Shutdown(context.Background()); err != nil && rt.closeErr == nil {
		rt.closeErr = err
	}
	return rt.closeErr
}

// CreateSession creates a cli-channel session for the current working directory.
func (rt *Runtime) CreateSession(ctx context.Context, agentName string) (core.SessionInfo, error) {
	if err := rt.closedError(); err != nil {
		return core.SessionInfo{}, err
	}
	if agentName == "" {
		agentName = rt.channelAgent("cli")
	}
	if _, err := rt.routeAgent(agentName); err != nil {
		return core.SessionInfo{}, err
	}
	workspace, err := normalizeWorkspace(".")
	if err != nil {
		return core.SessionInfo{}, err
	}
	return rt.store.Create(ctx, core.NewSession{Agent: agentName, Channel: "cli", Address: workspace, Workspace: workspace})
}

// channelAgent returns the agent of the first route for the channel, or "".
func (rt *Runtime) channelAgent(channel string) string {
	for _, route := range rt.routes() {
		if route.Channel == channel {
			return route.Agent
		}
	}
	return ""
}

// AgentNames returns the registered agent names, sorted.
func (rt *Runtime) AgentNames() []string {
	agents := rt.agents()
	names := make([]string, 0, len(agents))
	for name := range agents {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// TeamNames returns the registered team names, sorted.
func (rt *Runtime) TeamNames() []string {
	teams := rt.teams()
	names := make([]string, 0, len(teams))
	for name := range teams {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// IsTeam reports whether name is a registered team.
func (rt *Runtime) IsTeam(name string) bool {
	_, ok := rt.teams()[name]
	return ok
}

// Team returns the [teams.<name>] table. It is the public lookup the web
// backend uses to fill team information (API-TEAM-005, API-TEAM-006).
func (rt *Runtime) Team(name string) (core.TeamConfig, bool) {
	team, ok := rt.teams()[name]
	return team, ok
}

// teamLead returns the lead agent config of a team.
func (rt *Runtime) teamLead(name string) (core.AgentConfig, bool) {
	team, ok := rt.teams()[name]
	if !ok {
		return core.AgentConfig{}, false
	}
	lead, ok := rt.agents()[team.Lead]
	return lead, ok
}

// agentConfig returns the config of an agent, or of the lead for a team.
func (rt *Runtime) agentConfig(name string) (core.AgentConfig, bool) {
	if agentCfg, ok := rt.agents()[name]; ok {
		return agentCfg, true
	}
	return rt.teamLead(name)
}

// AgentModel returns the agent's model as lana shows it. The legacy provider + model form shows as "provider:model"; the router form
// shows the combo name or "provider/model" address as written. Both are
// values a session model switch accepts (API-RTR-003).
func (rt *Runtime) AgentModel(agentName string) string {
	if agentCfg, ok := rt.agentConfig(agentName); ok {
		return llmcall.Display(agentCfg.Provider, agentCfg.Model)
	}
	return ""
}

// AgentCapabilities names what an agent can do (spec 47 team work).
func (rt *Runtime) AgentCapabilities(agentName string) []string {
	if agentCfg, ok := rt.agentConfig(agentName); ok {
		return core.AgentCapabilities(agentCfg)
	}
	return nil
}

// AgentPolicy returns the agent's initial policy; for a team it is the lead's.
func (rt *Runtime) AgentPolicy(agentName string) string {
	if agentCfg, ok := rt.agentConfig(agentName); ok {
		return string(agentCfg.Permission)
	}
	return ""
}

// MCPStatus returns the MCP server status of an agent.
func (rt *Runtime) MCPStatus(agentName string) []core.MCPServerStatus {
	agentCfg, ok := rt.agents()[agentName]
	if !ok || len(agentCfg.MCP) == 0 {
		return nil
	}
	service, ok := rt.coreCtx.Lookup(core.ServiceMCP)
	if !ok {
		return nil
	}
	manager, ok := service.(core.MCPManager)
	if !ok {
		return nil
	}
	return manager.Status(agentCfg.MCP)
}

// ToolCatalog returns the tools grouped for API-WEB-026. It reads the loaded
// config and the tool registry; it never starts an MCP server. The built-in
// groups always come first in contract order, then one group per configured MCP
// server. An unknown agent (or team) returns ErrUnknownAgent. It is additive
// (G-29).
func (rt *Runtime) ToolCatalog(agentName string) ([]ToolGroup, error) {
	if err := rt.closedError(); err != nil {
		return nil, err
	}
	agentCfg, ok := rt.agentConfig(agentName)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnknownAgent, agentName)
	}
	disabled := make(map[string]bool, len(agentCfg.DisabledTools))
	for _, name := range agentCfg.DisabledTools {
		if name != "" {
			disabled[name] = true
		}
	}

	registry := rt.coreCtx.Tools
	mcpCfg := rt.mcpConfig()
	// The catalog describes the root turn, so it builds the same auto-offer
	// state as agent/turn.go. A team runs as its lead: the lead's skills and
	// tool list are the ones the turn resolves.
	inTeam := rt.IsTeam(agentName)
	skillAgent := agentName
	if inTeam {
		if team, ok := rt.Team(agentName); ok {
			skillAgent = team.Lead
		}
	}
	visibleSkills := false
	if rt.home != "" {
		skills, _ := agenthome.VisibleSkills(rt.home, skillAgent, agentCfg.Skills)
		visibleSkills = len(skills) > 0
	}
	_, mcpManageRegistered := registry.Get("mcp_manage")
	_, calendarRegistered := registry.Get(agent.CalendarTool)
	_, sendFileRegistered := registry.Get(agent.SendFileTool)
	_, discussRegistered := registry.Get(agent.DiscussTools[0])
	_, orchestrationRegistered := registry.Get(agent.OrchestrationTaskTool)
	autoOffered := agent.AutoOfferedTools(agent.AutoOfferState{
		Root:                true,
		MCPManageRegistered: mcpManageRegistered,
		VisibleSkills:       visibleSkills,
		Team:                inTeam || len(agentCfg.Subagents) > 0,
		CalendarRegistered:  calendarRegistered,
		SendFileRegistered:  sendFileRegistered,
		Discussion:          inTeam && discussRegistered,
		OrchestrationTask:   orchestrationRegistered,
	})
	groups := make([]ToolGroup, 0, len(toolCatalogGroupOrder)+len(mcpCfg))
	for _, group := range toolCatalogGroupOrder {
		entries := make([]ToolEntry, 0, len(group.Names))
		for _, name := range group.Names {
			tool, ok := registry.Get(name)
			if !ok {
				continue
			}
			listed := slices.Contains(core.EffectiveTools(agentCfg), name)
			auto := !listed && slices.Contains(autoOffered, name)
			source := "not_listed"
			if listed {
				source = "listed"
			} else if auto {
				source = "auto"
			}
			entries = append(entries, ToolEntry{
				Name:      name,
				Risk:      string(tool.Risk(nil)),
				AsksFirst: toolAsksFirst(tool, agentCfg),
				Enabled:   (listed || auto) && !disabled[name],
				Source:    source,
			})
		}
		groups = append(groups, ToolGroup{ID: group.ID, Label: group.Label, Tools: entries})
	}

	// REQ-TB-005: the installed toolbox commands get their own group, after the
	// built-in groups. A command behaves like a built-in that is not in the
	// agent's tools list: it stays off until the owner adds its name to
	// [agents.<name>].tools. The group is left out when no package is
	// installed, so the catalog stays as it was before any package existed.
	installed := make([]ToolEntry, 0)
	for _, name := range rt.catalogToolNames() {
		tool, ok := registry.Get(name)
		if !ok {
			continue
		}
		if _, ok := tool.(*toolboxCommandTool); !ok {
			continue
		}
		listed := slices.Contains(core.EffectiveTools(agentCfg), name)
		source := "not_listed"
		if listed {
			source = "listed"
		}
		installed = append(installed, ToolEntry{
			Name:      name,
			Risk:      string(tool.Risk(nil)),
			AsksFirst: toolAsksFirst(tool, agentCfg),
			Enabled:   listed && !disabled[name],
			Source:    source,
		})
	}
	if len(installed) > 0 {
		groups = append(groups, ToolGroup{ID: "installed", Label: "Installed tools", Tools: installed})
	}

	// MCP tools are grouped by server. The agent's own server list carries the
	// config order; any other configured server follows in name order.
	managed := rt.managedServers()
	servers := rt.catalogMCPServers(agentCfg, mcpCfg)
	for _, server := range servers {
		entries := make([]ToolEntry, 0)
		for _, name := range rt.catalogToolNames() {
			toolServer, ref, ok := catalogMCPTool(name)
			if !ok || toolServer != server {
				continue
			}
			tool, ok := registry.Get(name)
			if !ok {
				continue
			}
			attached := slices.Contains(agentCfg.MCP, server) || slices.Contains(managed, server)
			source := "not_attached"
			if attached {
				source = "attached"
			}
			entries = append(entries, ToolEntry{
				Name:      ref,
				Risk:      string(tool.Risk(nil)),
				AsksFirst: toolAsksFirst(tool, agentCfg),
				Enabled:   attached && !disabled[ref] && !disabled[name],
				Source:    source,
			})
		}
		groups = append(groups, ToolGroup{ID: "mcp:" + server, Label: server, Tools: entries})
	}
	return groups, nil
}

// catalogMCPServers returns the MCP server order of the catalog: the agent's
// list first, then the remaining configured servers, then any server that has
// tools in the registry but is not configured.
func (rt *Runtime) catalogMCPServers(agentCfg core.AgentConfig, mcpCfg map[string]core.MCPConfig) []string {
	seen := make(map[string]bool)
	servers := make([]string, 0, len(agentCfg.MCP)+len(mcpCfg))
	add := func(name string) {
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		servers = append(servers, name)
	}
	for _, name := range agentCfg.MCP {
		add(name)
	}
	rest := make([]string, 0, len(mcpCfg))
	for name := range mcpCfg {
		rest = append(rest, name)
	}
	sort.Strings(rest)
	for _, name := range rest {
		add(name)
	}
	var extra []string
	for _, name := range rt.catalogToolNames() {
		if server, _, ok := catalogMCPTool(name); ok && !seen[server] {
			extra = append(extra, server)
		}
	}
	sort.Strings(extra)
	for _, name := range extra {
		add(name)
	}
	return servers
}

// catalogToolNames returns the registered tool names when the registry can
// enumerate them. A registry without Names has no MCP tools in the catalog.
func (rt *Runtime) catalogToolNames() []string {
	if namer, ok := rt.coreCtx.Tools.(interface{ Names() []string }); ok {
		return namer.Names()
	}
	return nil
}

// catalogMCPTool splits a registry tool name into its server and the
// config-facing "<server>/<tool>" reference. Both the model-facing
// "mcp__<server>__<tool>" form and an explicit "<server>/<tool>" name are
// accepted.
func catalogMCPTool(name string) (server, ref string, ok bool) {
	if rest, found := strings.CutPrefix(name, "mcp__"); found {
		i := strings.Index(rest, "__")
		if i <= 0 || i+2 >= len(rest) {
			return "", "", false
		}
		return rest[:i], rest[:i] + "/" + rest[i+2:], true
	}
	if i := strings.IndexByte(name, '/'); i > 0 && i < len(name)-1 && !strings.Contains(name[i+1:], "/") {
		return name[:i], name, true
	}
	return "", "", false
}

// toolAsksFirst reports whether the evaluator would ask the owner before this
// tool runs. Admin tools always ask; read and memory tools never ask; a trust
// or never policy never asks; a matching argument-less allow rule skips the
// prompt for the other risks (see tools/permission/evaluator.go).
func toolAsksFirst(tool core.Tool, agentCfg core.AgentConfig) bool {
	risk := tool.Risk(nil)
	if risk == core.RiskAdmin {
		return true
	}
	policy := core.PolicyAsk
	if agentCfg.Permission != "" {
		policy = core.Policy(agentCfg.Permission)
	}
	if policy != core.PolicyAsk {
		return false
	}
	switch risk {
	case core.RiskRead, core.RiskMemory:
		return false
	}
	name := tool.Spec().Name
	for _, raw := range agentCfg.Rules.Allow {
		p, err := pattern.ParsePattern(raw)
		if err != nil || p.Arg != nil {
			continue
		}
		if p.Match(name, pattern.Argument{}) {
			return false
		}
	}
	return true
}

// mcpTestTimeout is the limit of TestMCP (API-WEB-027).
const mcpTestTimeout = 15 * time.Second

// mcpOperations is the additive MCP operation set implemented by the MCP
// module's manager. It is separate from core.MCPManager so existing fakes do
// not grow methods.
type mcpOperations interface {
	Restart(ctx context.Context, name string) (core.MCPServerStatus, bool)
	Test(ctx context.Context, def core.MCPConfig) (int, error)
}

func (rt *Runtime) mcpOperations() (mcpOperations, bool) {
	service, ok := rt.coreCtx.Lookup(core.ServiceMCP)
	if !ok {
		return nil, false
	}
	manager, ok := service.(mcpOperations)
	return manager, ok
}

// RestartMCP stops and starts one MCP client from the loaded definition. It
// returns ErrUnknownMCP when the server is not part of the loaded config. It is
// additive (G-22, API-WEB-027).
func (rt *Runtime) RestartMCP(name string) (core.MCPServerStatus, error) {
	if err := rt.closedError(); err != nil {
		return core.MCPServerStatus{}, err
	}
	manager, ok := rt.mcpOperations()
	if !ok {
		return core.MCPServerStatus{}, errors.New("mcp: manager is not available")
	}
	status, found := manager.Restart(rt.ctx, name)
	if !found {
		return status, fmt.Errorf("%w: %s", ErrUnknownMCP, name)
	}
	return status, nil
}

// TestMCP starts a temporary MCP client from def, lists its tools, and stops it
// with a 15-second limit. The client is never added to the runtime. It is
// additive (G-22, API-WEB-027).
func (rt *Runtime) TestMCP(def core.MCPConfig) (int, error) {
	if err := rt.closedError(); err != nil {
		return 0, err
	}
	manager, ok := rt.mcpOperations()
	if !ok {
		return 0, errors.New("mcp: manager is not available")
	}
	ctx, cancel := context.WithTimeout(rt.ctx, mcpTestTimeout)
	defer cancel()
	return manager.Test(ctx, def)
}

// Skills returns the skills visible to an agent.
func (rt *Runtime) Skills(agentName string) []agenthome.Skill {
	if rt.home == "" {
		return nil
	}
	agentCfg, ok := rt.agents()[agentName]
	if !ok {
		return nil
	}
	skills, _ := agenthome.VisibleSkills(rt.home, agentName, agentCfg.Skills)
	return skills
}

// SessionInfo opens a session by id or prefix.
func (rt *Runtime) SessionInfo(ctx context.Context, id string) (core.SessionInfo, error) {
	if id == "" {
		return core.SessionInfo{}, ErrSessionNotFound
	}
	matches, err := rt.store.FindPrefix(ctx, id)
	if err != nil {
		return core.SessionInfo{}, err
	}
	return core.ResolvePrefix(matches, id)
}

// SubscribeLive subscribes to the session's live frames.
func (rt *Runtime) SubscribeLive(ctx context.Context, sessionID string) (*core.Subscription[core.LiveFrame], error) {
	if err := rt.closedError(); err != nil {
		return nil, err
	}
	return rt.coreCtx.Agents.SubscribeLive(sessionID)
}

// TurnActive reports whether a turn is running for the session in this process.
// It reads the in-process registry runners and never touches the store.
func (rt *Runtime) TurnActive(sessionID string) bool {
	if rt.registry == nil {
		return false
	}
	return rt.registry.TurnActive(sessionID)
}

// Send puts a message into the session's inbox. attachments are
// workspace-relative paths, validated against the session workspace before the
// message starts or queues a turn (REQ-ATT-008). While draining it refuses the
// message (REQ-TFB-002, API-TFB-008).
func (rt *Runtime) Send(ctx context.Context, sessionID, text string, attachments ...string) error {
	return rt.SendReply(ctx, sessionID, text, 0, attachments...)
}

// SendReply is Send with a reply_to: an owner message that replies to the
// automation message with seq replyTo (REQ-...). replyTo 0 is an ordinary
// message. A replyTo that does not name an automation message in the session's
// chain fails with ErrInvalidReplyTo.
func (rt *Runtime) SendReply(ctx context.Context, sessionID, text string, replyTo int64, attachments ...string) error {
	if err := rt.closedError(); err != nil {
		return err
	}
	if err := rt.drainError(); err != nil {
		return err
	}
	reply, err := rt.ResolveReply(ctx, sessionID, replyTo)
	if err != nil {
		return err
	}
	info, err := rt.store.Info(ctx, sessionID)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrSessionNotFound, sessionID)
	}
	if err := rt.CheckProjectSend(info); err != nil {
		return err
	}
	if len(attachments) > 0 {
		if err := validateAttachments(rt.attachRoot(info), attachments); err != nil {
			return err
		}
	}
	return rt.registry.SendReply(ctx, sessionID, text, reply, attachments...)
}

// ResolveReply resolves the automation message a reply_to names. seq 0 returns
// nil (an ordinary message). A seq that does not name an assistant/message
// event with a source in the session's chain returns ErrInvalidReplyTo.
func (rt *Runtime) ResolveReply(ctx context.Context, sessionID string, seq int64) (*core.ReplyRef, error) {
	if seq <= 0 {
		return nil, nil
	}
	if err := rt.closedError(); err != nil {
		return nil, err
	}
	info, err := rt.SessionInfo(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	return rt.resolveReplyRef(ctx, info.ID, seq)
}

// resolveReplyRef builds the ReplyRef of a reply_to from the session's chain
// (the session id is already resolved).
func (rt *Runtime) resolveReplyRef(ctx context.Context, sessionID string, seq int64) (*core.ReplyRef, error) {
	if seq <= 0 {
		return nil, nil
	}
	chain, err := rt.store.ChainEvents(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	for _, event := range chain {
		if event.Seq != seq {
			continue
		}
		if event.Kind != core.KindAssistantMessage {
			return nil, ErrInvalidReplyTo
		}
		var msg core.AssistantMessage
		if err := json.Unmarshal(event.Payload, &msg); err != nil {
			return nil, err
		}
		if msg.Source == "" {
			return nil, ErrInvalidReplyTo
		}
		return &core.ReplyRef{
			Seq:        seq,
			Source:     msg.Source,
			SourceName: msg.SourceName,
			Text:       core.ReplyQuoteText(core.TextContent(msg.Content)),
		}, nil
	}
	return nil, ErrInvalidReplyTo
}

// Cancel cancels the turn that is currently running.
func (rt *Runtime) Cancel(ctx context.Context, sessionID string) error {
	if err := rt.closedError(); err != nil {
		return err
	}
	return rt.coreCtx.Agents.Cancel(ctx, sessionID)
}

// StopDiscussion stops the open discussion of a session (spec 47
// API-RDS-011).
func (rt *Runtime) StopDiscussion(ctx context.Context, sessionID, mode string) (bool, error) {
	if err := rt.closedError(); err != nil {
		return false, err
	}
	if rt.registry == nil {
		return false, nil
	}
	return rt.registry.StopDiscussion(ctx, sessionID, mode)
}

// RoomMemory returns the room memory store (spec 47 API-RDS-012).
func (rt *Runtime) RoomMemory() *roommemory.Store {
	if rt.registry != nil {
		return rt.registry.RoomMemory()
	}
	if rt.home == "" {
		return nil
	}
	return roommemory.New(rt.home)
}

// Policy returns the session's effective policy.
func (rt *Runtime) Policy(ctx context.Context, sessionID string) (core.Policy, error) {
	if err := rt.closedError(); err != nil {
		return "", err
	}
	return rt.coreCtx.Approval.EffectivePolicy(ctx, sessionID)
}

// SetPolicy changes the session's effective policy.
func (rt *Runtime) SetPolicy(ctx context.Context, sessionID string, policy core.Policy) error {
	if err := rt.closedError(); err != nil {
		return err
	}
	return rt.coreCtx.Approval.SetPolicy(ctx, sessionID, policy)
}

// History returns all events of the session.
func (rt *Runtime) History(ctx context.Context, sessionID string) ([]core.SessionEvent, error) {
	if err := rt.closedError(); err != nil {
		return nil, err
	}
	return rt.store.ChainEvents(ctx, sessionID)
}

// HistorySince returns the session's chain events with Seq > fromSeq and the
// largest Seq in the chain. It is History with a cursor, so a poll of an open
// session does not reload the inherited parent chain.
func (rt *Runtime) HistorySince(ctx context.Context, sessionID string, fromSeq int64) ([]core.SessionEvent, int64, error) {
	if err := rt.closedError(); err != nil {
		return nil, 0, err
	}
	return rt.store.ChainEventsAfter(ctx, sessionID, fromSeq)
}

// LastSession returns the last cli session for the current workspace.
func (rt *Runtime) LastSession(ctx context.Context) (core.SessionInfo, error) {
	workspace, err := normalizeWorkspace(".")
	if err != nil {
		return core.SessionInfo{}, err
	}
	list, err := rt.store.List(ctx, core.SessionFilter{Channel: "cli", Address: workspace, Limit: 1})
	if err != nil {
		return core.SessionInfo{}, err
	}
	if len(list) == 0 {
		return core.SessionInfo{}, ErrSessionNotFound
	}
	return list[0], nil
}

// ListSessions returns the cli sessions for the current workspace.
func (rt *Runtime) ListSessions(ctx context.Context, limit int) ([]core.SessionInfo, error) {
	if err := rt.closedError(); err != nil {
		return nil, err
	}
	workspace, err := normalizeWorkspace(".")
	if err != nil {
		return nil, err
	}
	return rt.store.List(ctx, core.SessionFilter{Channel: "cli", Address: workspace, Limit: limit})
}

// ListAllSessions returns sessions of every channel that match filter. An
// empty Channel means all channels; other fields follow core.SessionFilter.
func (rt *Runtime) ListAllSessions(ctx context.Context, filter core.SessionFilter) ([]core.SessionInfo, error) {
	if err := rt.closedError(); err != nil {
		return nil, err
	}
	return rt.store.List(ctx, filter)
}

// ScanEvents reads events of the given kinds across all sessions, created at or
// after sinceMS, in created_at order. It requires the store to implement
// core.EventScanner and yields ErrScanUnsupported otherwise (design.md §2).
func (rt *Runtime) ScanEvents(ctx context.Context, kinds []string, sinceMS int64) iter.Seq2[core.ScannedEvent, error] {
	return func(yield func(core.ScannedEvent, error) bool) {
		if err := rt.closedError(); err != nil {
			yield(core.ScannedEvent{}, err)
			return
		}
		scanner, ok := rt.store.(core.EventScanner)
		if !ok {
			yield(core.ScannedEvent{}, ErrScanUnsupported)
			return
		}
		for event, err := range scanner.ScanEvents(ctx, kinds, sinceMS) {
			if !yield(event, err) {
				return
			}
		}
	}
}

// CountAgentEvents counts the events of the given kinds in the sessions of
// agent created after sinceMS (REQ-ROOM-002, REQ-ROOM-005). It requires the
// store to implement core.AgentEventCounter and yields ErrRoomStoreUnsupported
// otherwise.
func (rt *Runtime) CountAgentEvents(ctx context.Context, agent string, kinds []string, sinceMS int64, topLevelOnly bool) (int64, error) {
	if err := rt.closedError(); err != nil {
		return 0, err
	}
	counter, ok := rt.store.(core.AgentEventCounter)
	if !ok {
		return 0, ErrRoomStoreUnsupported
	}
	return counter.CountAgentEvents(ctx, agent, kinds, sinceMS, topLevelOnly)
}

// CountRoomUnread returns the visible replies and questions since the read mark.
func (rt *Runtime) CountRoomUnread(ctx context.Context, agent string, sinceMS int64) (int64, error) {
	if err := rt.closedError(); err != nil {
		return 0, err
	}
	counter, ok := rt.store.(core.RoomUnreadCounter)
	if !ok {
		return 0, ErrRoomStoreUnsupported
	}
	return counter.CountRoomUnread(ctx, agent, sinceMS)
}

// RoomReadAt returns the last read time of a room, or 0 when it was never read
// (REQ-ROOM-005). It requires the store to implement core.RoomReadStore.
func (rt *Runtime) RoomReadAt(ctx context.Context, room string) (int64, error) {
	if err := rt.closedError(); err != nil {
		return 0, err
	}
	reads, ok := rt.store.(core.RoomReadStore)
	if !ok {
		return 0, ErrRoomStoreUnsupported
	}
	return reads.RoomReadAt(ctx, room)
}

// SetRoomRead stores a room's read time, which only moves forward, and returns
// the stored value (REQ-ROOM-005). It requires the store to implement
// core.RoomReadStore.
func (rt *Runtime) SetRoomRead(ctx context.Context, room string, at int64) (int64, error) {
	if err := rt.closedError(); err != nil {
		return 0, err
	}
	reads, ok := rt.store.(core.RoomReadStore)
	if !ok {
		return 0, ErrRoomStoreUnsupported
	}
	return reads.SetRoomRead(ctx, room, at)
}

// RoomStates returns every room's read, archive, and clear state keyed by room
// name (REQ-ARC-004). It requires the store to implement core.RoomStateStore.
func (rt *Runtime) RoomStates(ctx context.Context) (map[string]core.RoomState, error) {
	if err := rt.closedError(); err != nil {
		return nil, err
	}
	states, ok := rt.store.(core.RoomStateStore)
	if !ok {
		return nil, ErrRoomStoreUnsupported
	}
	return states.RoomStates(ctx)
}

// SetRoomArchived stores a room's archive time, replacing any previous value
// (REQ-ARC-002). It requires the store to implement core.RoomStateStore.
func (rt *Runtime) SetRoomArchived(ctx context.Context, room string, at int64) error {
	if err := rt.closedError(); err != nil {
		return err
	}
	states, ok := rt.store.(core.RoomStateStore)
	if !ok {
		return ErrRoomStoreUnsupported
	}
	return states.SetRoomArchived(ctx, room, at)
}

// SetRoomPinned stores a room's sidebar pin time, 0 to unpin it (spec 100
// REQ-PIN-003). It requires the store to implement core.RoomStateStore.
func (rt *Runtime) SetRoomPinned(ctx context.Context, room string, at int64) error {
	if err := rt.closedError(); err != nil {
		return err
	}
	states, ok := rt.store.(core.RoomStateStore)
	if !ok {
		return ErrRoomStoreUnsupported
	}
	return states.SetRoomPinned(ctx, room, at)
}

// SetRoomCleared stores a room's clear time and returns the previous value
// (REQ-ARC-003). It requires the store to implement core.RoomStateStore.
func (rt *Runtime) SetRoomCleared(ctx context.Context, room string, at int64) (int64, error) {
	if err := rt.closedError(); err != nil {
		return 0, err
	}
	states, ok := rt.store.(core.RoomStateStore)
	if !ok {
		return 0, ErrRoomStoreUnsupported
	}
	return states.SetRoomCleared(ctx, room, at)
}

// AppendRuntimeNote writes a hidden runtime user message to the session log.
// The note is not an owner message: display surfaces hide it (REQ-MEM-021) and
// a turn that starts afterwards reads it as context (API-ROOM-003,
// REQ-ROOM-008).
func (rt *Runtime) AppendRuntimeNote(ctx context.Context, sessionID, note string) error {
	if err := rt.closedError(); err != nil {
		return err
	}
	if strings.TrimSpace(note) == "" {
		return nil
	}
	_, err := rt.store.Append(ctx, sessionID, []core.EventDraft{{
		Kind: core.KindUserMessage,
		Payload: core.UserMessage{
			V:       core.PayloadVersion,
			Content: []core.ContentBlock{{Kind: core.BlockText, Text: note}},
			Runtime: true,
		},
	}})
	return err
}

// ForkSession copies the session up to the end of its last turn.
func (rt *Runtime) ForkSession(ctx context.Context, sessionID string) (core.SessionInfo, error) {
	if err := rt.closedError(); err != nil {
		return core.SessionInfo{}, err
	}
	events, err := rt.store.ChainEvents(ctx, sessionID)
	if err != nil {
		return core.SessionInfo{}, err
	}
	var at int64
	for _, event := range events {
		if event.Kind == core.KindTurnEnd {
			at = event.Seq
		}
	}
	if at == 0 {
		return core.SessionInfo{}, errors.New("no completed turn to fork yet")
	}
	return rt.store.Fork(ctx, sessionID, at)
}

// SetAgent changes the session's agent.
func (rt *Runtime) SetAgent(ctx context.Context, sessionID, agentName string) error {
	if err := rt.closedError(); err != nil {
		return err
	}
	return rt.coreCtx.Agents.SetAgent(ctx, sessionID, agentName)
}

// SetModel changes the session's model (provider:model).
func (rt *Runtime) SetModel(ctx context.Context, sessionID, model string) error {
	if err := rt.closedError(); err != nil {
		return err
	}
	return rt.coreCtx.Agents.SetModel(ctx, sessionID, model)
}

// SetReasoningEffort changes the session's thinking effort. An empty value
// clears it (REQ-MDL-001).
func (rt *Runtime) SetReasoningEffort(ctx context.Context, sessionID, effort string) error {
	if err := rt.closedError(); err != nil {
		return err
	}
	return rt.coreCtx.Agents.SetReasoningEffort(ctx, sessionID, effort)
}

// Compact compacts the session's history now.
func (rt *Runtime) Compact(ctx context.Context, sessionID string) (core.CompactionResult, error) {
	if err := rt.closedError(); err != nil {
		return core.CompactionResult{}, err
	}
	service, ok := rt.coreCtx.Lookup(core.ServiceCompaction)
	if !ok {
		return core.CompactionResult{}, errors.New("compaction service not available")
	}
	compactor, ok := service.(core.Compactor)
	if !ok {
		return core.CompactionResult{}, errors.New("compaction service is incompatible")
	}
	return compactor.CompactNow(ctx, sessionID)
}

// ContextWindow reports the session's context window and the size at which
// it compacts on its own, for the chat's context meter.
func (rt *Runtime) ContextWindow(ctx context.Context, sessionID string) (core.ContextWindowInfo, error) {
	if err := rt.closedError(); err != nil {
		return core.ContextWindowInfo{}, err
	}
	service, ok := rt.coreCtx.Lookup(core.ServiceCompaction)
	if !ok {
		return core.ContextWindowInfo{}, errors.New("compaction service not available")
	}
	windower, ok := service.(core.ContextWindower)
	if !ok {
		return core.ContextWindowInfo{}, errors.New("compaction service has no context window")
	}
	return windower.ContextWindow(ctx, sessionID)
}

// knowledgeIngestTitleMax caps a title taken from the source text
// (REQ-KNU-012).
const knowledgeIngestTitleMax = 80

// KnowledgeSave is one channel ingest request from /save or an inbox file: a
// document, a URL, or text (REQ-KNU-012, API-KNU-002). Exactly one of Data, URL,
// or Text is set.
type KnowledgeSave struct {
	Address string
	Channel string
	Agent   string
	Title   string
	Ext     string
	Data    []byte
	URL     string
	Text    string
}

// IngestKnowledge stores a channel /save item as a knowledge source and starts
// its compile with the channel's current agent (REQ-KNU-012, API-KNU-002). A URL
// is fetched and stored as markdown with its source_url; text is stored as
// markdown; an uploaded document keeps its title and extension. The compiled
// event lands in the channel's current session when one exists.
func (rt *Runtime) IngestKnowledge(ctx context.Context, in KnowledgeSave) (core.KnowledgeIngestResult, error) {
	if err := rt.closedError(); err != nil {
		return core.KnowledgeIngestResult{}, err
	}
	service, ok := rt.coreCtx.Lookup(core.ServiceKnowledge)
	knowledge, compatible := service.(core.Knowledge)
	if !ok || !compatible {
		return core.KnowledgeIngestResult{}, errors.New("knowledge is not available")
	}
	ingest, err := knowledgeSaveIngest(ctx, in)
	if err != nil {
		return core.KnowledgeIngestResult{}, err
	}
	if info, found, err := rt.channelSessionFor(ctx, in.Channel, in.Address, in.Agent); err != nil {
		return core.KnowledgeIngestResult{}, err
	} else if found {
		ingest.SessionID = info.ID
	}
	return knowledge.Ingest(ctx, ingest)
}

// ErrKnowledgeUnavailable is returned by the runtime's knowledge endpoints when
// the runtime has no knowledge service (API-KNU-003–006, design §9).
var ErrKnowledgeUnavailable = errors.New("knowledge is not available")

// ErrInvalidInput is returned by the runtime's review endpoints when a decision
// is refused because the item no longer passes its rules (API-DKN-007). The web
// bridge maps it to a 400 invalid_request.
var ErrInvalidInput = errors.New("invalid input")

// KnowledgeReport is the latest lint report: its vault-relative path and its
// markdown (API-KNU-004).
type KnowledgeReport struct {
	Path     string
	Markdown string
}

// ToolRegistry returns the runtime's tool registry, or nil if it is not a *tools.Registry.
func (rt *Runtime) ToolRegistry() *tools.Registry {
	reg, _ := rt.coreCtx.Tools.(*tools.Registry)
	return reg
}

// KnowledgeService returns the runtime's knowledge service, or nil when absent.
func (rt *Runtime) KnowledgeService() core.Knowledge {
	service, ok := rt.coreCtx.Lookup(core.ServiceKnowledge)
	if !ok || service == nil {
		return nil
	}
	k, _ := service.(core.Knowledge)
	return k
}

// knowledgeAdmin returns the knowledge upkeep service, or nil when the runtime
// has none (design §9).
func (rt *Runtime) knowledgeAdmin() core.KnowledgeAdmin {
	service, ok := rt.coreCtx.Lookup(core.ServiceKnowledge)
	if !ok || service == nil {
		return nil
	}
	admin, ok := service.(core.KnowledgeAdmin)
	if !ok {
		return nil
	}
	return admin
}

// StartKnowledgeUpkeep starts the background upkeep loop when the runtime has a
// knowledge service; otherwise it is a no-op (REQ-KNU-011, design §9). Only the
// daemon calls it, and the loop stops with ctx.
func (rt *Runtime) StartKnowledgeUpkeep(ctx context.Context) {
	// Refuse to start the loop on a runtime that Close already took down; the
	// check shares closeMu with Close so a loop can never outlive the runtime.
	rt.closeMu.Lock()
	closed := rt.closed.Load()
	rt.closeMu.Unlock()
	if closed {
		return
	}
	admin := rt.knowledgeAdmin()
	if admin == nil {
		return
	}
	if ctx == nil {
		ctx = rt.ctx
	}
	loopCtx, cancel := context.WithCancel(ctx)
	rt.knowledgeMu.Lock()
	if rt.knowledgeCancel != nil {
		rt.knowledgeMu.Unlock()
		cancel()
		return
	}
	rt.knowledgeCancel = cancel
	rt.knowledgeMu.Unlock()
	// The concrete service registers the loop in its worker WaitGroup, so the
	// module drain waits for an in-flight pass on Close (design §9).
	if joined, ok := admin.(interface{ StartUpkeepJoined(context.Context) }); ok {
		joined.StartUpkeepJoined(loopCtx)
		return
	}
	admin.StartUpkeep(loopCtx)
}

// unavailableKnowledgeStatus is the GET /v1/knowledge body when the runtime has
// no knowledge service. The lists are non-nil so the JSON never holds null
// (API-KNU-003).
func unavailableKnowledgeStatus() core.KnowledgeStatus {
	return core.KnowledgeStatus{
		Available:        false,
		SourcesPending:   []string{},
		SourcesFailed:    []core.KnowledgeSourceError{},
		InboxUnsupported: []string{},
		Log:              []core.KnowledgeLogEntry{},
		Scopes:           []core.KnowledgeScopeStat{},
	}
}

// KnowledgeStatus reports the vault state for GET /v1/knowledge (API-KNU-003,
// REQ-KNU-040). Without a knowledge service it returns available:false rather
// than an error, so the page can say why. The pending count adds the skill
// proposals the knowledge service does not hold (API-DKN-003, REQ-DKN-060).
func (rt *Runtime) KnowledgeStatus(ctx context.Context) (core.KnowledgeStatus, error) {
	pending := 0
	if rt.home != "" {
		if proposals, err := agenthome.SkillProposals(rt.home); err == nil {
			pending = len(proposals)
		}
	}
	admin := rt.knowledgeAdmin()
	if admin == nil {
		status := unavailableKnowledgeStatus()
		status.ReviewPending = pending
		return status, nil
	}
	status, err := admin.Status(ctx)
	if err != nil {
		return core.KnowledgeStatus{}, err
	}
	status.ReviewPending += pending
	if status.Scopes == nil {
		status.Scopes = []core.KnowledgeScopeStat{}
	}
	return status, nil
}

// KnowledgeReport returns the latest lint report for GET /v1/knowledge/report
// (API-KNU-004, REQ-KNU-040). Without a knowledge service it returns
// ErrKnowledgeUnavailable; the absence of a report reaches the caller as an
// error wrapping os.ErrNotExist.
func (rt *Runtime) KnowledgeReport(ctx context.Context) (KnowledgeReport, error) {
	admin := rt.knowledgeAdmin()
	if admin == nil {
		return KnowledgeReport{}, ErrKnowledgeUnavailable
	}
	path, markdown, err := admin.Report(ctx)
	if err != nil {
		return KnowledgeReport{}, err
	}
	return KnowledgeReport{Path: path, Markdown: markdown}, nil
}

// KnowledgeUpload stores one uploaded file under inbox/ for POST
// /v1/knowledge/upload (API-KNU-005, REQ-KNU-041). Without a knowledge service
// it returns ErrKnowledgeUnavailable.
func (rt *Runtime) KnowledgeUpload(ctx context.Context, name string, data []byte) (string, error) {
	admin := rt.knowledgeAdmin()
	if admin == nil {
		return "", ErrKnowledgeUnavailable
	}
	return admin.SaveInbox(ctx, name, data)
}

// KnowledgeConsolidate starts one nightly pass for POST
// /v1/knowledge/consolidate (API-KNU-006, REQ-KNU-041). It returns
// core.ErrKnowledgeBusy at once while a run is in progress; otherwise it starts
// the pass in a goroutine on the runtime context so the HTTP call returns
// immediately (design §9). Without a knowledge service it returns
// ErrKnowledgeUnavailable.
func (rt *Runtime) KnowledgeConsolidate(ctx context.Context) error {
	admin := rt.knowledgeAdmin()
	if admin == nil {
		return ErrKnowledgeUnavailable
	}
	status, err := admin.Status(ctx)
	if err != nil {
		return err
	}
	if status.Consolidation.Running {
		return core.ErrKnowledgeBusy
	}
	// Register the pass under closeMu so Close's Wait cannot race with Add: once
	// Close holds the lock no new pass starts, so Wait only ever waits on passes
	// registered before it.
	rt.closeMu.Lock()
	if rt.closed.Load() {
		rt.closeMu.Unlock()
		return ErrClosed
	}
	rt.consolidateWG.Add(1)
	rt.closeMu.Unlock()
	go func() {
		defer rt.consolidateWG.Done()
		if err := admin.Consolidate(rt.ctx); err != nil && !errors.Is(err, core.ErrKnowledgeBusy) {
			slog.Warn("knowledge: consolidation failed", "error", err)
		}
	}()
	return nil
}

// knowledgeDomains returns the scoped knowledge surface of the runtime, or nil
// when the runtime has no knowledge service (design §9).
func (rt *Runtime) knowledgeDomains() core.KnowledgeDomains {
	service, ok := rt.coreCtx.Lookup(core.ServiceKnowledge)
	if !ok || service == nil {
		return nil
	}
	domains, ok := service.(core.KnowledgeDomains)
	if !ok {
		return nil
	}
	return domains
}

// KnowledgePages returns one page of the knowledge list, newest first, with the
// total before the limit (API-DKN-004). Without a knowledge service it returns
// ErrKnowledgeUnavailable.
func (rt *Runtime) KnowledgePages(ctx context.Context, scope, q string, limit int) ([]core.KnowledgePageInfo, int, error) {
	domains := rt.knowledgeDomains()
	if domains == nil {
		return nil, 0, ErrKnowledgeUnavailable
	}
	return domains.Pages(ctx, scope, q, limit)
}

// KnowledgePage returns one vault file and its raw markdown (API-DKN-005).
// Without a knowledge service it returns ErrKnowledgeUnavailable.
func (rt *Runtime) KnowledgePage(ctx context.Context, path string) (core.KnowledgeDoc, string, error) {
	domains := rt.knowledgeDomains()
	if domains == nil {
		return core.KnowledgeDoc{}, "", ErrKnowledgeUnavailable
	}
	return domains.Page(ctx, path)
}

// KnowledgeGraph returns the knowledge graph of the vault for GET
// /v1/knowledge/graph (API-KGR-001, REQ-KGR-010). Without a knowledge service
// it returns ErrKnowledgeUnavailable.
func (rt *Runtime) KnowledgeGraph(ctx context.Context, scope string, journals, sources bool) (core.KnowledgeGraph, error) {
	domains := rt.knowledgeDomains()
	if domains == nil {
		return core.KnowledgeGraph{}, ErrKnowledgeUnavailable
	}
	return domains.Graph(ctx, scope, journals, sources)
}

// KnowledgeActivity returns the newest log entries for GET
// /v1/knowledge/activity (API-KGR-004, REQ-KGR-040). Without a knowledge
// service it returns ErrKnowledgeUnavailable.
func (rt *Runtime) KnowledgeActivity(ctx context.Context, limit int, before time.Time, kind string) (core.KnowledgeActivityPage, error) {
	domains := rt.knowledgeDomains()
	if domains == nil {
		return core.KnowledgeActivityPage{}, ErrKnowledgeUnavailable
	}
	return domains.Activity(ctx, limit, before, kind)
}

// KnowledgeHealth returns the upkeep health for GET /v1/knowledge/health
// (API-KGR-005, REQ-KGR-041). It adds the pending skill proposals and the
// MEMORY.md block of every agent with a domain, like KnowledgeStatus. Without a
// knowledge service it returns ErrKnowledgeUnavailable.
func (rt *Runtime) KnowledgeHealth(ctx context.Context) (core.KnowledgeHealth, error) {
	domains := rt.knowledgeDomains()
	if domains == nil {
		return core.KnowledgeHealth{}, ErrKnowledgeUnavailable
	}
	health, err := domains.Health(ctx)
	if err != nil {
		return core.KnowledgeHealth{}, err
	}
	if rt.home != "" {
		if proposals, err := agenthome.SkillProposals(rt.home); err == nil {
			health.ReviewPending += len(proposals)
		}
	}
	health.Memory = rt.knowledgeMemory(domains)
	return health, nil
}

// knowledgeMemory returns the MEMORY.md character count and limit of every
// agent that has a knowledge domain, in name order (REQ-KGR-041).
func (rt *Runtime) knowledgeMemory(domains core.KnowledgeDomains) []core.KnowledgeHealthMemory {
	out := []core.KnowledgeHealthMemory{}
	agents := rt.agents()
	names := make([]string, 0, len(agents))
	for name := range agents {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if !domains.HasDomain(name) {
			continue
		}
		entries, err := agenthome.ReadEntries(agenthome.Paths(rt.home, name).Memory)
		if err != nil {
			entries = nil
		}
		out = append(out, core.KnowledgeHealthMemory{
			Agent:      name,
			Characters: agenthome.Size(entries),
			Limit:      agenthome.MemoryLimit,
		})
	}
	return out
}

// reviewDecidedMax is the number of decided proposals GET /v1/review?status=decided
// returns (API-KGR-003, REQ-KGR-030).
const reviewDecidedMax = 20

// ReviewItems returns one list of the review queue (API-DKN-006, API-KGR-003).
// status "pending" (the default) is the pending queue: the knowledge proposals
// of the knowledge service plus the skill proposals of the agent home, newest
// first. status "decided" is the latest decided knowledge proposals, newest
// decided first; without a knowledge service it returns ErrKnowledgeUnavailable.
func (rt *Runtime) ReviewItems(ctx context.Context, status string) ([]core.ReviewItem, error) {
	items := make([]core.ReviewItem, 0)
	if status == "decided" {
		domains := rt.knowledgeDomains()
		if domains == nil {
			return items, ErrKnowledgeUnavailable
		}
		proposals, err := domains.DecidedProposals(ctx, reviewDecidedMax)
		if err != nil {
			return nil, err
		}
		for _, p := range proposals {
			items = append(items, reviewItemDecided(p))
		}
		return items, nil
	}
	if domains := rt.knowledgeDomains(); domains != nil {
		proposals, err := domains.PendingProposals(ctx)
		if err != nil {
			return nil, err
		}
		for _, p := range proposals {
			items = append(items, reviewItemFromProposal(p))
		}
	}
	if rt.home != "" {
		proposals, err := agenthome.SkillProposals(rt.home)
		if err != nil {
			return nil, err
		}
		for _, p := range proposals {
			items = append(items, reviewItemFromSkill(p))
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].CreatedAt > items[j].CreatedAt })
	return items, nil
}

// ReviewDecide approves or rejects one review item and returns its new status
// (API-DKN-007): a knowledge proposal decides to "approved"/"rejected" and a
// skill proposal to "applied"/"rejected". An unknown or already-decided id
// wraps os.ErrNotExist; a skill that no longer passes its rules is
// ErrInvalidInput.
func (rt *Runtime) ReviewDecide(ctx context.Context, id string, approve bool) (string, error) {
	switch {
	case strings.HasPrefix(id, "p_"):
		domains := rt.knowledgeDomains()
		if domains == nil {
			return "", ErrKnowledgeUnavailable
		}
		proposal, err := domains.DecideProposal(ctx, id, approve)
		if err != nil {
			return "", err
		}
		return proposal.Status, nil
	case strings.HasPrefix(id, "s_"):
		if rt.home == "" {
			return "", fmt.Errorf("skill proposal %s: %w", id, os.ErrNotExist)
		}
		agent, name, ok := splitSkillProposalID(id)
		if !ok {
			return "", fmt.Errorf("skill proposal %s: %w", id, os.ErrNotExist)
		}
		var err error
		if approve {
			err = agenthome.ApproveSkill(rt.home, agent, name)
		} else {
			err = agenthome.RejectSkill(rt.home, agent, name)
		}
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return "", err
			}
			return "", fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		if approve {
			return "applied", nil
		}
		return "rejected", nil
	default:
		return "", fmt.Errorf("review item %s: %w", id, os.ErrNotExist)
	}
}

// AgentKnowledge reports the "What it knows" block of one agent (API-DKN-008).
// A team name resolves to its lead. available is false when the runtime has no
// knowledge service or the agent has no domain.
func (rt *Runtime) AgentKnowledge(ctx context.Context, name string) (bool, core.KnowledgeDomainStats, error) {
	domains := rt.knowledgeDomains()
	if domains == nil {
		return false, core.KnowledgeDomainStats{}, nil
	}
	agent := rt.knowledgeAgentName(name)
	if !domains.HasDomain(agent) {
		return false, core.KnowledgeDomainStats{}, nil
	}
	stats, err := domains.DomainStats(ctx, agent, time.Now())
	if err != nil {
		return false, core.KnowledgeDomainStats{}, err
	}
	if stats.Recent == nil {
		stats.Recent = []core.KnowledgePageInfo{}
	}
	return true, stats, nil
}

// knowledgeAgentName resolves a room name to the agent that owns its knowledge
// domain: a team resolves to its lead (API-DKN-008).
func (rt *Runtime) knowledgeAgentName(name string) string {
	if _, ok := rt.agents()[name]; ok {
		return name
	}
	if team, ok := rt.teams()[name]; ok && team.Lead != "" {
		return team.Lead
	}
	return name
}

// reviewItemFromProposal maps one knowledge proposal to a review item
// (API-DKN-006). OldText carries the op's OldText for replace and supersede
// (API-KGR-003).
func reviewItemFromProposal(p core.KnowledgeProposal) core.ReviewItem {
	return core.ReviewItem{
		ID:        p.ID,
		Kind:      "knowledge",
		Agent:     p.Agent,
		From:      p.FromAgent,
		Title:     p.Title,
		Action:    p.Write.Action,
		Body:      renderKnowledgeChange(p.Write),
		OwnerTurn: p.OwnerTurn,
		SessionID: p.SessionID,
		CreatedAt: p.CreatedAt,
		OldText:   p.Write.OldText,
	}
}

// reviewItemDecided maps one decided knowledge proposal to a review item with
// its decision status, result, and time (API-KGR-003).
func reviewItemDecided(p core.KnowledgeProposal) core.ReviewItem {
	item := reviewItemFromProposal(p)
	item.Status = p.Status
	item.Result = p.Result
	item.DecidedAt = p.DecidedAt
	return item
}

// reviewItemFromSkill maps one skill proposal to a review item (API-DKN-006).
func reviewItemFromSkill(p agenthome.SkillProposal) core.ReviewItem {
	action := "create"
	if p.Exists {
		action = "update"
	}
	return core.ReviewItem{
		ID:          "s_" + p.Agent + "." + p.Name,
		Kind:        "skill",
		Agent:       p.Agent,
		From:        p.Agent,
		Title:       p.Name,
		Action:      action,
		Description: p.Description,
		Body:        p.Body,
		OwnerTurn:   p.OwnerTurn,
		SessionID:   p.SessionID,
		CreatedAt:   p.CreatedAt,
	}
}

// renderKnowledgeChange renders a requested page change as readable text for
// the review queue (API-DKN-006).
func renderKnowledgeChange(w core.KnowledgeWrite) string {
	switch w.Action {
	case "replace", "supersede":
		old := w.OldText
		if old == "" {
			old = w.Text
		}
		return old + " -> " + w.NewText
	case "meta":
		parts := make([]string, 0, 4)
		if w.Type != "" {
			parts = append(parts, "type: "+w.Type)
		}
		if w.Description != "" {
			parts = append(parts, "description: "+w.Description)
		}
		if len(w.Aliases) > 0 {
			parts = append(parts, "aliases: "+strings.Join(w.Aliases, ", "))
		}
		if len(w.Tags) > 0 {
			parts = append(parts, "tags: "+strings.Join(w.Tags, ", "))
		}
		return strings.Join(parts, "\n")
	case "append":
		if w.Text != "" {
			return w.Text
		}
		return w.Body
	default:
		if w.Body != "" {
			return w.Body
		}
		return w.Text
	}
}

// splitSkillProposalID splits a review id "s_<agent>.<name>" at the first dot
// after "s_" (design §7).
func splitSkillProposalID(id string) (agent, name string, ok bool) {
	rest := strings.TrimPrefix(id, "s_")
	agent, name, found := strings.Cut(rest, ".")
	if !found || agent == "" || name == "" {
		return "", "", false
	}
	return agent, name, true
}

// knowledgeSaveIngest converts a KnowledgeSave into a KnowledgeIngest. It is
// separate from IngestKnowledge so the text conversion is unit-testable without
// a service (REQ-KNU-012).
func knowledgeSaveIngest(ctx context.Context, in KnowledgeSave) (core.KnowledgeIngest, error) {
	item := core.KnowledgeIngest{
		Title:     strings.TrimSpace(in.Title),
		Ext:       in.Ext,
		AgentName: in.Agent,
		Data:      in.Data,
	}
	switch {
	case strings.TrimSpace(in.URL) != "":
		title, markdown, err := tools.FetchMarkdown(ctx, in.URL)
		if err != nil {
			return core.KnowledgeIngest{}, err
		}
		item.SourceURL = in.URL
		item.Data = []byte(sourceURLFrontmatter(in.URL) + markdown)
		item.Ext = "md"
		if item.Title == "" {
			if strings.TrimSpace(title) == "" {
				title = firstNonEmptyLine(markdown)
			}
			item.Title = cutKnowledgeTitle(title, knowledgeIngestTitleMax)
		}
	case strings.TrimSpace(in.Text) != "":
		item.Data = []byte(in.Text)
		item.Ext = "md"
		if item.Title == "" {
			item.Title = cutKnowledgeTitle(firstNonEmptyLine(in.Text), knowledgeIngestTitleMax)
		}
	}
	return item, nil
}

// channelSessionFor returns the channel's current session of agent for the
// address without creating one (REQ-KNU-012).
func (rt *Runtime) channelSessionFor(ctx context.Context, channel, address, agent string) (core.SessionInfo, bool, error) {
	if rt.store == nil || channel == "" || address == "" || agent == "" {
		return core.SessionInfo{}, false, nil
	}
	list, err := rt.store.List(ctx, core.SessionFilter{Channel: channel, Address: address, Limit: channelSessionScan})
	if err != nil {
		return core.SessionInfo{}, false, err
	}
	for _, info := range list {
		if info.Agent == agent {
			return info, true, nil
		}
	}
	return core.SessionInfo{}, false, nil
}

// firstNonEmptyLine returns the first non-blank line of text, trimmed.
func firstNonEmptyLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}

// cutKnowledgeTitle trims a title and caps it at max runes (REQ-KNU-012).
func cutKnowledgeTitle(text string, max int) string {
	text = strings.TrimSpace(text)
	if runes := []rune(text); len(runes) > max {
		return strings.TrimSpace(string(runes[:max]))
	}
	return text
}

// sourceURLFrontmatter records where a fetched source came from (REQ-KNW-020).
func sourceURLFrontmatter(rawURL string) string {
	return "---\nsource_url: " + strconv.Quote(rawURL) + "\n---\n\n"
}

// agentFor picks the agent from the request, the session, or the default route.
func (rt *Runtime) agentFor(ctx context.Context, req Request) (string, error) {
	if req.Agent != "" {
		return rt.routeAgent(req.Agent)
	}
	if req.SessionID != "" {
		if info, err := rt.SessionInfo(ctx, req.SessionID); err == nil && info.Agent != "" {
			return info.Agent, nil
		}
	}
	return rt.routeAgent("")
}

func validApprovalOutcome(outcome core.ApprovalOutcome) bool {
	switch outcome {
	case core.OutcomeAllowedOnce, core.OutcomeAllowedSession, core.OutcomeAllowedVerified, core.OutcomeRejected, core.OutcomeCancelled, core.OutcomeUnavailable:
		return true
	}
	return false
}

func validQuestionOutcome(outcome core.QuestionOutcome) bool {
	switch outcome.Status {
	case core.QuestionStatusAnswered:
		return outcome.Reason == ""
	case core.QuestionStatusUnavailable:
		switch outcome.Reason {
		case core.QuestionReasonNoResponder, core.QuestionReasonTimeout, core.QuestionReasonCancelled, core.QuestionReasonInterrupted, core.QuestionReasonChatReply:
			return true
		}
	}
	return false
}

func questionNoResponder() core.QuestionOutcome {
	return core.QuestionOutcome{Status: core.QuestionStatusUnavailable, Reason: core.QuestionReasonNoResponder}
}

// jobAgeLabel renders a job's run time as "12s", "4m", "3h", or "2d", the same
// label the turn <context> block uses (REQ-JBN-002).
func jobAgeLabel(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// KnowledgeLibrary returns the local dashboard's library when knowledge is enabled.
func (rt *Runtime) KnowledgeLibrary() core.KnowledgeLibrary {
	library, _ := rt.knowledgeAdmin().(core.KnowledgeLibrary)
	return library
}
