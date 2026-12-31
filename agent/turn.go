package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/agenthome"
	"github.com/ridhomujizat/lana-harness/internal/id"
	"github.com/ridhomujizat/lana-harness/internal/llmcall"
	"github.com/ridhomujizat/lana-harness/internal/models"
	"github.com/ridhomujizat/lana-harness/internal/projectctx"
	"github.com/ridhomujizat/lana-harness/internal/sharedmemory"
)

// Runner holds the state of one session.
type Runner struct {
	reg       *Registry
	sessionID string

	mu      sync.Mutex
	inbox   []inboxItem
	running bool
	cancel  context.CancelCauseFunc
	turnID  string
	// memoryShown holds the memory ids already put in a turn <context> block
	// this session (REQ-ECX-024). It is in memory, so a restart forgets it.
	memoryShown map[int]bool
	// knowledgeShown holds the knowledge paths already put in a turn <context>
	// block this session (REQ-KNW-050). It is in memory, so a restart forgets
	// it.
	knowledgeShown map[string]bool
	// lastShared suppresses repeated project summaries on consecutive turns.
	lastShared string
	// lastProjectRecent does the same for the project's recent work.
	lastProjectRecent string
	// externalRT is the runtime of the running external turn, nil otherwise
	// (ADR 0018). Cancel interrupts it.
	externalRT core.AgentRuntime
}

// inboxItem is one queued owner message: its text, the workspace-relative
// paths of its attachments (REQ-ATT-002), and the automation message it
// replies to, when it is a reply. A background-job notice is queued the same
// way, with job set instead of an owner's message (REQ-JBN-003).
type inboxItem struct {
	text        string
	attachments []string
	replyTo     *core.ReplyRef
	job         *core.JobNotice
	// quiet marks a wake/routine turn whose reply is hidden when there is no
	// update to report (Phase 3 quiet turn).
	quiet bool
	// work marks an assignment that Lana wrote for a worker, not the owner.
	work bool
	// locked marks a message from a device without Workbench control
	// (REQ-WBA-051); it never counts as the owner's quote.
	locked bool
}

// byOwner reports whether the owner wrote the item.
func (item inboxItem) byOwner() bool { return !item.notice() && !item.work }

// isQuietNoUpdate reports whether a quiet wake turn's final text carries no
// meaningful update and should be hidden from the chat surface.
func isQuietNoUpdate(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return true
	}
	switch strings.ToUpper(trimmed) {
	case "NO_UPDATE", "NO_REPLY", "[NO UPDATE]", "[NO_UPDATE]", "NO UPDATE":
		return true
	}
	return false
}

// notice reports whether the item is a background-job notice. A notice is
// delivered as a runtime note (payload Runtime true) but keeps the inbox-claim
// semantics of an owner message: a step cap or halt returns it to the inbox
// front instead of losing it (REQ-JBN-004).
func (item inboxItem) notice() bool { return item.job != nil }

// replyQuoteBlock is the injected text block of a reply: the note naming the
// automation message the owner replied to, then its quoted text. Being a normal
// user-message block, it stays in history for later turns.
func replyQuoteBlock(reply *core.ReplyRef) string {
	via := reply.Source
	if reply.SourceName != "" {
		via = "workflow " + reply.SourceName
	}
	return "[The owner is replying to this message you posted via " + via + "]\n" + reply.Text
}

func (rn *Runner) popInbox() (inboxItem, bool) {
	rn.mu.Lock()
	defer rn.mu.Unlock()
	if len(rn.inbox) == 0 {
		return inboxItem{}, false
	}
	item := rn.inbox[0]
	rn.inbox = rn.inbox[1:]
	return item, true
}

// pushFrontInbox returns item to the front of the inbox, so a message the step
// cap took but did not use still starts the next turn.
func (rn *Runner) pushFrontInbox(item inboxItem) {
	rn.mu.Lock()
	defer rn.mu.Unlock()
	rn.inbox = append([]inboxItem{item}, rn.inbox...)
}

func (rn *Runner) runChain(ctx context.Context, initial inboxItem, turnID, continueReason string) {
	for {
		// turnCancel is the cancel func of the turn about to run. Releasing it
		// once the turn's work is done keeps the per-turn context tree of a
		// long session bounded; the next chained turn gets its own context.
		rn.mu.Lock()
		turnCancel := rn.cancel
		rn.mu.Unlock()
		result := rn.runTurn(ctx, initial, turnID, continueReason)
		if turnCancel != nil {
			turnCancel(context.Canceled)
		}
		// finishedTurnID is the turn whose done channel finishTurn closes. Its
		// signal must wait until the session's next state is set under the
		// locks, so a Wait that returns never sees the session still running
		// (and a Start right after it does not get ErrSessionBusy).
		finishedTurnID := turnID
		// Only the first turn of a chain is a continue; any message that
		// arrives while it runs starts a plain turn.
		continueReason = ""

		rn.reg.mu.Lock()
		if rn.reg.closed {
			rn.mu.Lock()
			rn.running = false
			rn.cancel = nil
			rn.turnID = ""
			rn.mu.Unlock()
			rn.reg.mu.Unlock()
			rn.reg.finishTurn(finishedTurnID, result)
			return
		}
		rn.mu.Lock()
		if len(rn.inbox) == 0 {
			rn.running = false
			rn.cancel = nil
			rn.turnID = ""
			rn.mu.Unlock()
			rn.reg.mu.Unlock()
			rn.reg.finishTurn(finishedTurnID, result)
			return
		}
		next := rn.inbox[0]
		rn.inbox = rn.inbox[1:]
		turnID = id.New()
		nextCtx, cancel := context.WithCancelCause(rn.reg.root)
		rn.cancel = cancel
		rn.turnID = turnID
		rn.running = true
		rn.reg.turns[turnID] = &turnState{done: make(chan struct{})}
		rn.mu.Unlock()
		rn.reg.mu.Unlock()
		// The next turn is already marked running, so closing the finished
		// turn's done channel now cannot make a waiter see an idle session that
		// really has a queued message.
		rn.reg.finishTurn(finishedTurnID, result)
		ctx = nextCtx
		initial = next
	}
}

type resolvedAgent struct {
	name      string
	team      string
	delegates []string
	roster    []agenthome.RosterEntry
	// provider and model are the first target of chain, the primary of
	// lana's loop; empty when chain is empty.
	provider string
	model    string
	// fullChain is the primary followed by the combo's other models or the
	// agent's fallback entries (REQ-RTR-003), external runtime targets
	// included.
	fullChain []core.LLMTarget
	// chain is fullChain without its external runtime targets (Claude Code,
	// Antigravity): the targets lana's own loop calls (ADR 0020, ADR 0022).
	chain []core.LLMTarget
	// cfg is the agent's config, legacy runtime key mapped (API-CCT-002).
	cfg core.AgentConfig
	// runtimeEffort is the reasoning effort of an external runtime turn
	// (Claude Code, Antigravity): the session's, else the agent's, without
	// the catalog default. The runtime keeps it only when the model lists it
	// (spec 76 REQ-MES-003).
	runtimeEffort string
	// requested is the combo or address the agent asked for, recorded by
	// the router.
	requested  string
	promptFile string
	channel    string
	workspace  string
	// info is the session projection the turn resolves, with workspace set to
	// the resolved workspace. The project hooks receive it (spec 94).
	info     core.SessionInfo
	tools    []string
	disabled []string
	// deferred is the turn's deferrable MCP tool names, rendered into the
	// prompt's deferred_tools section (REQ-DTL-003). Empty when deferral is off
	// and for Claude Code turns.
	deferred []string
	mcp      []string
	skills   []string
	maxSteps int
	// maxTokens is the agent's output budget for each model step; 0 means the
	// provider default (REQ-TFB-008 item 6).
	maxTokens int
	child     bool
	// vision reports whether the model can see images. The agent key wins over
	// the catalog (REQ-ATT-003).
	vision bool
	// workspaceOnly keeps the file tools inside the workspace when the agent
	// sets workspace_only = true.
	workspaceOnly bool
	// contextFiles are the project context file names the agent reads: the
	// default list unless the agent set context_files, empty when it turned the
	// feature off (REQ-PCX-001, REQ-PCX-002).
	contextFiles []string
	// reasoningEffort is the thinking effort of every step request; "" means
	// the provider default (REQ-MDL-001).
	reasoningEffort string
}

func (rn *Runner) resolve(ctx context.Context) (resolvedAgent, error) {
	info, err := rn.reg.store.Info(ctx, rn.sessionID)
	if err != nil {
		return resolvedAgent{}, err
	}
	chain, err := rn.reg.store.ChainEvents(ctx, rn.sessionID)
	if err != nil {
		return resolvedAgent{}, err
	}
	agentName := info.Agent
	var selection core.ModelSelection
	hasSelection := false
	for _, event := range chain {
		if event.Kind != core.KindModelSelection {
			continue
		}
		var payload core.ModelSelection
		if err := json.Unmarshal(event.Payload, &payload); err != nil {
			return resolvedAgent{}, err
		}
		if payload.Agent != "" {
			agentName = payload.Agent
		}
		selection = payload
		hasSelection = true
	}
	cfgName := agentName
	teamName := ""
	var team core.TeamConfig
	agents, teams := rn.reg.configSnapshot()
	if teamCfg, ok := teams[agentName]; ok {
		team = teamCfg
		teamName = agentName
		cfgName = team.Lead
	}
	cfg, ok := agents[cfgName]
	if !ok {
		return resolvedAgent{}, fmt.Errorf("%w: %s", ErrUnknownAgent, cfgName)
	}
	cfg = llmcall.NormalizeAgent(cfg)
	provider, model := cfg.Provider, cfg.Model
	if hasSelection && teamName == "" {
		provider, model = llmcall.Select(provider, model, selection)
	}
	if model == "" {
		return resolvedAgent{}, fmt.Errorf("agent %s has no provider or model set", cfgName)
	}
	// REQ-RTR-003: the legacy provider + model, or a combo or address,
	// followed by the agent's fallback entries.
	targets, err := llmcall.Chain(rn.reg.llm, provider, model, cfg.Fallback)
	if err != nil {
		return resolvedAgent{}, fmt.Errorf("agent %s: %w", cfgName, err)
	}
	if projectTask(info) {
		if targets = llmcall.WithoutPaidSwitch(rn.reg.llm, targets); len(targets) == 0 {
			return resolvedAgent{}, fmt.Errorf("agent %s: %w", cfgName, llmcall.ErrOnlyPaid)
		}
	}
	requested := llmcall.Requested(provider, model)
	// ADR 0020, ADR 0022: external runtime targets run in their runtime,
	// never in lana's loop; runTurn dispatches them.
	fullChain := targets
	targets = llmcall.WithoutExternal(rn.reg.llm, fullChain)
	// Spec 78 REQ-RPR-009: a background-work session (a workflow guardian's
	// structured call) runs on the agent's own chain like any turn, in Claude
	// Code or Antigravity when the chain starts there.
	workspace := info.Workspace
	if workspace == "" {
		workspace = cfg.Workspace
	}
	if workspace == "" {
		workspace = rn.reg.defaultWS
	}
	workspace, err = normalizePath(workspace)
	if err != nil {
		return resolvedAgent{}, err
	}
	// REQ-LTC-040: max_steps is opt-in; 0 means no limit for root and child
	// sessions alike.
	maxSteps := cfg.MaxSteps
	// REQ-TFB-008 item 6: max_tokens is opt-in; 0 means the provider default.
	maxTokens := cfg.MaxTokens
	// REQ-MDL-001: the session's reasoning_effort wins, else the agent's, else
	// the catalog's sent default for the resolved model (DefaultEffort, the
	// DeepSeek thinking models), else the provider default (""). A display-only
	// default (spec 76 DisplayDefault) is never sent.
	effort := cfg.ReasoningEffort
	if hasSelection && selection.ReasoningEffort != "" {
		effort = selection.ReasoningEffort
	}
	runtimeEffort := effort
	// The effort default and the vision flag come from the first target.
	known, knownOK := llmcall.Lookup(targets)
	if effort == "" && knownOK {
		effort = known.DefaultEffort
	}
	// REQ-ATT-003: the agent key wins over the catalog flag; an unknown model
	// is not a vision model unless the agent sets vision = true.
	vision := false
	if cfg.Vision != nil {
		vision = *cfg.Vision
	} else if knownOK {
		vision = known.Vision
	}
	delegates := append([]string{}, cfg.Subagents...)
	if teamName != "" {
		delegates = mergeDelegates(team.Members, cfg.Subagents)
	}
	if info.Channel == "orchestration" && info.Project != "" {
		// A worker on a step of a Project task starts no other agents. Lana
		// gives the steps to the workers.
		teamName, delegates = "", nil
	}
	// Every agent with delegates gets the roster, not only a team lead: the
	// model needs the names the task tool accepts and their roles.
	var roster []agenthome.RosterEntry
	if len(delegates) > 0 {
		roster = make([]agenthome.RosterEntry, 0, len(delegates))
		for _, name := range delegates {
			entry := agenthome.RosterEntry{Name: name}
			if delegate, ok := agents[name]; ok {
				entry.Description = delegate.Description
				entry.Can = core.AgentCapabilities(delegate)
			}
			// A team lead picks discussion members by what they know.
			if teamName != "" {
				entry.Knows = rn.reg.knowsSummary(ctx, name)
			}
			roster = append(roster, entry)
		}
	}
	mcpServers := cfg.MCP
	if overlay, ok := rn.reg.agentServers(cfgName); ok {
		mcpServers = overlay
	}
	// Spec 98: the servers the runtime added itself (the owner's Google
	// accounts) are offered to every agent.
	if managed, ok := rn.reg.mcpManager().(interface{ ManagedServers() []string }); ok {
		mcpServers = mergeDelegates(mcpServers, managed.ManagedServers())
	}
	primary := core.LLMTarget{}
	if len(targets) > 0 {
		primary = targets[0]
	}
	// The project hooks see the workspace this turn resolved, so a session
	// without one still names its files consistently (spec 94).
	info.Workspace = workspace
	return resolvedAgent{
		name:            cfgName,
		team:            teamName,
		delegates:       delegates,
		roster:          roster,
		provider:        primary.Provider,
		model:           primary.Model,
		fullChain:       fullChain,
		chain:           targets,
		cfg:             cfg,
		runtimeEffort:   runtimeEffort,
		requested:       requested,
		promptFile:      cfg.PromptFile,
		channel:         info.Channel,
		workspace:       workspace,
		info:            info,
		tools:           core.EffectiveTools(cfg),
		disabled:        cfg.DisabledTools,
		mcp:             mcpServers,
		skills:          cfg.Skills,
		maxSteps:        maxSteps,
		maxTokens:       maxTokens,
		child:           info.ParentSessionID != "",
		vision:          vision,
		workspaceOnly:   cfg.WorkspaceOnly,
		contextFiles:    cfg.ContextFileNames(),
		reasoningEffort: effort,
	}, nil
}

// offeredTools returns the tools a turn of the resolved agent offers, the MCP
// servers that are not available with their reason, and the visible skills.
// Native turns and Claude Code turns share it (REQ-CCT-006).
func (rn *Runner) offeredTools(ctx context.Context, resolved resolvedAgent) ([]string, map[string]string, []agenthome.Skill) {
	// REQ-TB-004, REQ-TB-008: a tool an agent lists but nothing has
	// registered (a command of a package that is not installed) is not
	// offered. A later registration (the toolbox sync) makes it available on
	// the next turn without a restart.
	tools := rn.reg.registeredTools(resolved.tools)
	var unavailable map[string]string
	if len(resolved.mcp) > 0 {
		if mcp := rn.reg.mcpManager(); mcp != nil {
			names, unavail := mcp.Ensure(ctx, resolved.mcp)
			tools = append(tools, names...)
			unavailable = unavail
		}
		// REQ-TFB-008 item 2: every server the runtime does not know is listed
		// as "not loaded".
		unavailable = unknownMCP(resolved.mcp, tools, unavailable)
	}
	var skills []agenthome.Skill
	if rn.reg.home != "" {
		skills, _ = agenthome.VisibleSkills(rn.reg.home, resolved.name, resolved.skills)
	}
	// REQ-AMCP-001: skill_load, mcp_manage, and the team tools are offered
	// without being listed in tools. REQ-CAL-009: so is the calendar tool when
	// it is registered. The dashboard catalog reads the same helper so the two
	// cannot drift.
	_, mcpManageRegistered := rn.reg.tools.Get("mcp_manage")
	_, calendarRegistered := rn.reg.tools.Get(CalendarTool)
	_, sendFileRegistered := rn.reg.tools.Get(SendFileTool)
	_, discussRegistered := rn.reg.tools.Get(DiscussTools[0])
	_, builderRegistered := rn.reg.tools.Get(WorkflowBuilderTool)
	_, orchestrationRegistered := rn.reg.tools.Get(OrchestrationTaskTool)
	orchestrationEligible := SessionHasOrchestrationScope(resolved.info)
	if !orchestrationEligible {
		tools = filterDisabledTools(tools, []string{OrchestrationTaskTool})
	}
	if rn.workbenchAgentEligible(resolved) {
		if _, ok := rn.reg.tools.Get(core.WorkbenchAgentTool); ok && !containsString(tools, core.WorkbenchAgentTool) {
			tools = append(tools, core.WorkbenchAgentTool)
		}
	} else {
		tools = filterDisabledTools(tools, []string{core.WorkbenchAgentTool})
	}
	for _, name := range AutoOfferedTools(AutoOfferState{
		Root:                !resolved.child,
		MCPManageRegistered: mcpManageRegistered,
		VisibleSkills:       len(skills) > 0,
		Team:                resolved.team != "" || len(resolved.delegates) > 0,
		CalendarRegistered:  calendarRegistered,
		SendFileRegistered:  sendFileRegistered,
		Discussion:          resolved.team != "" && !resolved.child && discussRegistered,
		WorkflowBuilder:     resolved.channel == "workflow" && !resolved.child && builderRegistered,
		OrchestrationTask:   orchestrationRegistered && orchestrationEligible,
	}) {
		if !containsString(tools, name) {
			tools = append(tools, name)
		}
	}
	// These tools require both the workspace binding and the named agent's
	// grant, even if listed manually. Child and public channels stay isolated.
	tools = filterDisabledTools(tools, []string{"shared_memory_read", "shared_memory_write"})
	if !resolved.child && (resolved.channel == "cli" || resolved.channel == "web") {
		client := sharedmemory.Client{Home: rn.reg.home, Workspace: resolved.workspace, Reader: "lana:" + resolved.name}
		if project, err := client.Resolve(); err == nil {
			names := []string{"shared_memory_read"}
			if project.CanWrite(client.Reader) {
				names = append(names, "shared_memory_write")
			}
			tools = append(tools, rn.reg.registeredTools(names)...)
		}
	}
	// REQ-JOB-015: an agent offered bash also gets the job tools without
	// listing them. It runs before disabled_tools so a disabled job tool is
	// removed like any other.
	tools = addCompanionTools(tools, resolved.disabled, func(name string) bool {
		_, ok := rn.reg.tools.Get(name)
		return ok
	})
	// disabled_tools removes a name from the offered list. It is applied after
	// the built-in, MCP, skill, and team tools are collected so a disabled
	// team or skill tool is removed as well (AC-WEB-049, Q-024).
	tools = filterDisabledTools(tools, resolved.disabled)
	// REQ-LTC-003: a deterministic tool order keeps the prefix stable.
	sort.Strings(tools)
	return tools, unavailable, skills
}

// workbenchAgentEligible reports whether this turn gets the workbench_agent
// tool (REQ-WBA-010): the agent's Workbench tab is on, the turn is a root chat
// with the owner, and it is not a scheduled run, subagent or task worker.
func (rn *Runner) workbenchAgentEligible(resolved resolvedAgent) bool {
	if resolved.child || resolved.cfg.Workbench == nil || !resolved.cfg.Workbench.Enabled {
		return false
	}
	if rn.reg.isScheduled(rn.sessionID) || rn.reg.isBackground(rn.sessionID) {
		return false
	}
	switch resolved.channel {
	case "web", "cli", "telegram", "library":
		return true
	}
	return false
}

// toolCtx is the tool context of one turn's calls.
func (rn *Runner) toolCtx(ctx context.Context, resolved resolvedAgent, turnID string) core.ToolCtx {
	var mcpAdmin core.MCPAdmin
	if !resolved.child {
		mcpAdmin = rn.reg.mcpAdminFor()
	}
	// REQ-SSR-010: session_search reads the conversation index when the store
	// provides one.
	var sessions core.SessionSearcher
	if searcher, ok := rn.reg.store.(core.SessionSearcher); ok {
		sessions = searcher
	}
	return core.ToolCtx{
		SessionID: rn.sessionID, TurnID: turnID, AgentName: resolved.name, Workspace: resolved.workspace, Home: rn.reg.home,
		WorkspaceOnly:  resolved.workspaceOnly,
		Skills:         resolved.skills,
		SkillWrite:     resolved.cfg.SkillWrite,
		Questions:      rn.reg.questions,
		Files:          rn.reg.files,
		AttachmentRoot: rn.reg.attachmentRoot(resolved.info),
		Secrets:        rn.reg.secretReqs,
		Subagents:      &subagentRunner{reg: rn.reg, allowed: resolved.delegates},
		Discussions:    rn.discussionRunner(resolved),
		MCPAdmin:       mcpAdmin,
		MCPStatus:      rn.reg.ServerStatus,
		AllowedAgents:  resolved.delegates,
		Depth:          sessionDepth(ctx, rn.reg.store, rn.sessionID),
		Jobs:           rn.reg.jobs,
		Sessions:       sessions,
		Knowledge:      rn.reg.knowledgeService(),
	}
}

// discussionRunner is the discussion service of a team lead's root turn
// (REQ-RDS-010); nil for every other turn.
func (rn *Runner) discussionRunner(resolved resolvedAgent) core.DiscussionService {
	if resolved.team == "" || resolved.child {
		return nil
	}
	_, teams := rn.reg.configSnapshot()
	team, ok := teams[resolved.team]
	if !ok || len(team.Members) == 0 {
		return nil
	}
	return &discussionRunner{reg: rn.reg, team: resolved.team, lead: team.Lead, cfg: team, allowed: resolved.delegates}
}

// mergeDelegates joins groups in order and drops duplicates.
func mergeDelegates(groups ...[]string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, group := range groups {
		for _, name := range group {
			if seen[name] {
				continue
			}
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

func normalizePath(path string) (string, error) {
	if path == "" {
		return "", nil
	}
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

func (rn *Runner) promptPath(res resolvedAgent) (string, error) {
	if res.promptFile == "" {
		return "", nil
	}
	path := res.promptFile
	if strings.HasPrefix(path, "~") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(path, "~"), "/"))
	} else if !filepath.IsAbs(path) {
		base := rn.reg.home
		if base == "" {
			cwd, err := os.Getwd()
			if err != nil {
				return "", err
			}
			base = cwd
		}
		path = filepath.Join(base, path)
	}
	return path, nil
}

// promptBuild is the result of building one turn's prompt: the full head text,
// its named sections for diffing, the <context> block for the first user
// message, and the context file paths of the project section so the turn's
// tracker can mark them seen (REQ-PCX-002).
type promptBuild struct {
	text         string
	sections     []core.PromptSection
	context      string
	projectFiles []string
	// disableContextFiles reports that the project hook turned context-file
	// discovery off for this turn (REQ-PJ-005): the turn then adds no
	// context-file notes either.
	disableContextFiles bool
}

// buildPrompt assembles the system prompt from the persona, the agent home
// files, the skills, the tool guidance, and the runtime context. ownerText is
// the first user message of the turn: when the memory is indexed it picks the
// relevant entries for the <context> block (REQ-ECX-024). toolNames are the
// tools offered in this turn; they gate per-turn knowledge recall
// (REQ-KNW-050).
func (rn *Runner) buildPrompt(res resolvedAgent, skills []agenthome.Skill, unavailable map[string]string, notes []agenthome.ToolNote, hasMCP bool, ownerText string, toolNames []string) (promptBuild, error) {
	in := agenthome.PromptInput{
		Agent: res.name, Channel: res.channel, Workspace: res.workspace, Now: time.Now(),
		Skills: skills, Roster: res.roster, UnavailableMCP: unavailable, ToolNotes: notes, HasMCP: hasMCP,
		// REQ-DTL-003: the deferred_tools section depends only on the
		// deferrable set, so loading a tool never rewrites the prompt.
		DeferredTools: res.deferred,
	}
	// Spec 47 REQ-RDS-017: a team lead's root turn learns how to discuss.
	if res.team != "" && !res.child {
		if _, teams := rn.reg.configSnapshot(); len(teams) > 0 {
			if team, ok := teams[res.team]; ok {
				d := &agenthome.DiscussionPrompt{Team: res.team, Purpose: team.Description, Mode: team.DiscussMode(), Rounds: team.RoundLimit(), Extra: team.ExtraMode()}
				if team.KeepsRoomMemory() {
					d.Memory = rn.reg.RoomMemory().Prompt(res.team, discussionMemoryLimit)
				}
				in.Discussion = d
			}
		}
	}
	// REQ-JOB-017: the session's jobs go into the turn <context> block. Ended
	// jobs are marked announced so they appear in one turn only.
	if rn.reg.jobs != nil {
		in.Jobs = rn.reg.jobs.ContextLine(rn.sessionID)
	}
	var home agenthome.Home
	if rn.reg.home != "" {
		home = agenthome.Paths(rn.reg.home, res.name)
	}
	path, err := rn.promptPath(res)
	if err != nil {
		return promptBuild{}, err
	}
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return promptBuild{}, fmt.Errorf("prompt_file: %w", err)
		}
		in.Persona = string(data)
	} else if home.Agent != "" {
		data, err := os.ReadFile(home.Agent)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("cannot read persona", "agent", res.name, "error", err)
		}
		in.Persona = string(data)
	}
	if home.Dir != "" {
		if data, err := os.ReadFile(home.Job); err == nil {
			in.Job = string(data)
		} else if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("cannot read agent job", "agent", res.name, "error", err)
		}
		if in.User, err = agenthome.ReadEntries(agenthome.SharedUser(rn.reg.home)); err != nil {
			slog.Warn("cannot read user file", "agent", res.name, "error", err)
		}
		if in.Memory, err = agenthome.ReadEntries(home.Memory); err != nil {
			slog.Warn("cannot read memory file", "agent", res.name, "error", err)
		}
		in.RelevantMemory = rn.relevantMemory(ownerText, in.Memory)
	}
	if containsString(toolNames, "skill_load") {
		in.RelevantSkills = agenthome.MatchingSkills(ownerText, skills)
	}
	in.RelevantKnowledge = rn.relevantKnowledge(ownerText, res.name, toolNames)
	if !res.child && (res.channel == "cli" || res.channel == "web") && !containsString(res.disabled, "shared_memory_read") {
		in.SharedMemory, err = sharedmemory.Recall(rn.reg.home, res.workspace, "lana:"+res.name, ownerText)
		if err != nil {
			slog.Debug("shared memory unavailable", "error", err)
		}
		rn.mu.Lock()
		if rn.lastShared == in.SharedMemory {
			in.SharedMemory = ""
		} else {
			rn.lastShared = in.SharedMemory
		}
		rn.mu.Unlock()
	}
	slog.Debug("system prompt", "agent", res.name, "user_chars", agenthome.Size(in.User), "memory_chars", agenthome.Size(in.Memory))
	// Spec 94 REQ-PJ-005, REQ-PJ-006: the project hook renders the project
	// part of the prompt, and source "lana" turns context-file discovery off.
	project := rn.reg.projectPromptFor(context.Background(), res.info)
	// REQ-PCX-002: the context files of the workspace chain join the prompt as
	// the project section, top-down. Their paths are returned so the turn's
	// tracker can mark them seen.
	var projectFiles []string
	if !project.DisableContextFiles && len(res.contextFiles) > 0 && res.workspace != "" {
		files := projectctx.Discover(res.workspace, userHome(), res.contextFiles)
		in.Project = projectctx.Section(files)
		projectFiles = make([]string, 0, len(files))
		for _, file := range files {
			projectFiles = append(projectFiles, file.Path)
		}
	}
	if !res.child {
		rn.mu.Lock()
		if project.Recent != rn.lastProjectRecent {
			in.ProjectRecent = project.Recent
			rn.lastProjectRecent = project.Recent
		}
		rn.mu.Unlock()
	}
	// REQ-PJ-006: the project section follows the project-context section.
	in.Project = joinNonEmpty(in.Project, project.Section)
	return promptBuild{
		text: agenthome.Build(in), sections: promptSections(in), context: agenthome.ContextBlock(in),
		projectFiles: projectFiles, disableContextFiles: project.DisableContextFiles,
	}, nil
}

// userHome returns the owner's home directory, or "" when it cannot be
// resolved. The project context chain stops before it (REQ-PCX-002).
func userHome() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

// memoryRelevantMax is the most entries put in one turn <context> block
// (REQ-ECX-024).
const memoryRelevantMax = 3

// relevantMemory ranks the indexed memory against the owner's message and
// returns up to memoryRelevantMax entries not shown earlier in this session,
// as formatted "m<n>: <entry>" lines. It records the ids it returns; ids are
// 1-based file positions (REQ-ECX-024).
func (rn *Runner) relevantMemory(ownerText string, entries []string) []string {
	if strings.TrimSpace(ownerText) == "" || len(entries) == 0 {
		return nil
	}
	if _, indexed := agenthome.MemoryView(entries); !indexed {
		return nil
	}
	ranked := agenthome.Rank(ownerText, entries)
	rn.mu.Lock()
	defer rn.mu.Unlock()
	if rn.memoryShown == nil {
		rn.memoryShown = make(map[int]bool, len(ranked))
	}
	out := make([]string, 0, memoryRelevantMax)
	for _, item := range ranked {
		if len(out) == memoryRelevantMax {
			break
		}
		if rn.memoryShown[item.ID] {
			continue
		}
		rn.memoryShown[item.ID] = true
		out = append(out, fmt.Sprintf("m%d: %s", item.ID, entries[item.ID-1]))
	}
	return out
}

// The knowledge recall bounds and line cut (REQ-KNW-050).
const (
	knowledgeRecallMax     = 3
	knowledgeRecallLineMax = 200
	knowledgeRecallTimeout = 2 * time.Second
)

// relevantKnowledge returns up to knowledgeRecallMax knowledge pages relevant
// to ownerText as "<title> (<path>): <description or snippet>" lines. Recall
// runs only for an owner message, when knowledge_search is offered in this
// turn, when auto_recall is not false, and when the knowledge service is
// installed. It searches the caller's domain and the shared wiki, preferring
// the domain on a tie (REQ-KNW-050, REQ-DKN-012). A page already shown in this
// session is skipped, so each appears once per session.
func (rn *Runner) relevantKnowledge(ownerText, agentName string, toolNames []string) []string {
	if strings.TrimSpace(ownerText) == "" || !containsString(toolNames, "knowledge_search") {
		return nil
	}
	if auto := rn.reg.config.Knowledge.AutoRecall; auto != nil && !*auto {
		return nil
	}
	service := rn.reg.knowledgeService()
	if service == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), knowledgeRecallTimeout)
	defer cancel()
	skip := func(path string) bool {
		rn.mu.Lock()
		defer rn.mu.Unlock()
		return rn.knowledgeShown[path]
	}
	scopes, prefer := recallScopes(service, agentName)
	hits, err := service.Recall(ctx, ownerText, knowledgeRecallMax, scopes, prefer, skip)
	if err != nil {
		slog.Debug("knowledge recall", "session_id", rn.sessionID, "error", err)
		return nil
	}
	if len(hits) == 0 {
		return nil
	}
	rn.mu.Lock()
	defer rn.mu.Unlock()
	if rn.knowledgeShown == nil {
		rn.knowledgeShown = make(map[string]bool, len(hits))
	}
	out := make([]string, 0, len(hits))
	for _, hit := range hits {
		if rn.knowledgeShown[hit.Path] {
			continue
		}
		rn.knowledgeShown[hit.Path] = true
		out = append(out, knowledgeRecallLine(hit))
	}
	return out
}

// knowledgeRecallSharedScope is the shared scope of per-turn recall.
const knowledgeRecallSharedScope = "shared"

// recallScopes returns the scopes and the preferred scope of per-turn
// knowledge recall: the caller's domain and the shared wiki when the caller
// owns a domain, else the shared wiki alone. The preferred scope breaks an
// equal-score tie in favour of the domain page (REQ-DKN-012, design §8).
func recallScopes(service core.Knowledge, agentName string) ([]string, string) {
	if domains, ok := service.(core.KnowledgeDomains); ok && agentName != "" && domains.HasDomain(agentName) {
		return []string{agentName, knowledgeRecallSharedScope}, agentName
	}
	return []string{knowledgeRecallSharedScope}, agentName
}

// knowledgeRecallLine renders one recall line: the title, the vault path, and
// the description or, when it is empty, the snippet cut to 200 runes
// (REQ-KNW-050).
func knowledgeRecallLine(hit core.KnowledgeHit) string {
	text := strings.TrimSpace(hit.Description)
	if text == "" {
		text = strings.TrimSpace(hit.Snippet)
	}
	text = strings.Join(strings.Fields(text), " ")
	if runes := []rune(text); len(runes) > knowledgeRecallLineMax {
		text = string(runes[:knowledgeRecallLineMax]) + "…"
	}
	if text == "" {
		return fmt.Sprintf("%s (%s)", hit.Title, hit.Path)
	}
	return fmt.Sprintf("%s (%s): %s", hit.Title, hit.Path, text)
}

// toolNotes collects the prompt guidance of the offered tools in name order.
// A tool that does not implement core.ToolGuidance, or returns an empty text,
// adds no note (REQ-ECX-010).
func (rn *Runner) toolNotes(names []string) []agenthome.ToolNote {
	notes := make([]agenthome.ToolNote, 0, len(names))
	for _, name := range names {
		tool, ok := rn.reg.tools.Get(name)
		if !ok {
			continue
		}
		guidance, ok := tool.(core.ToolGuidance)
		if !ok {
			continue
		}
		if text := strings.TrimSpace(guidance.PromptGuidance()); text != "" {
			notes = append(notes, agenthome.ToolNote{Name: name, Text: text})
		}
	}
	return notes
}

// promptSections converts the agenthome sections to their core form.
func promptSections(in agenthome.PromptInput) []core.PromptSection {
	built := agenthome.BuildSections(in)
	out := make([]core.PromptSection, 0, len(built))
	for _, section := range built {
		out = append(out, core.PromptSection{Name: section.Name, Text: section.Text})
	}
	return out
}

// promptHead is the stable prefix of a session's requests: the latest
// system/message, its section set, and whether a compaction landed after it
// (REQ-LTC-002).
type promptHead struct {
	exists    bool
	text      string
	compacted bool
	effective []core.PromptSection
}

// promptHead reads the head and the effective sections (the head sections
// overlaid with every PromptSections stored on a later user/message).
func (rn *Runner) promptHead(ctx context.Context) (promptHead, error) {
	chain, err := rn.reg.store.ChainEvents(ctx, rn.sessionID)
	if err != nil {
		return promptHead{}, err
	}
	return promptHeadFromEvents(chain)
}

func promptHeadFromEvents(chain []core.SessionEvent) (promptHead, error) {
	head := promptHead{}
	for _, event := range chain {
		switch event.Kind {
		case core.KindSystemMessage:
			var payload core.SystemMessage
			if err := json.Unmarshal(event.Payload, &payload); err != nil {
				return promptHead{}, err
			}
			// An external runtime's session meta and a note are not a prompt
			// head (API-CCR-002, REQ-CCT-006).
			if payload.Subtype != "" {
				continue
			}
			head.exists = true
			head.text = payload.Text
			head.compacted = false
			head.effective = append([]core.PromptSection(nil), payload.Sections...)
		case core.KindCompactionSummary:
			head.compacted = true
		case core.KindUserMessage:
			var payload core.UserMessage
			if err := json.Unmarshal(event.Payload, &payload); err != nil {
				return promptHead{}, err
			}
			if len(payload.PromptSections) > 0 {
				head.effective = append([]core.PromptSection(nil), payload.PromptSections...)
			}
		}
	}
	return head, nil
}

// systemUpdate renders the <system-update> block for the sections that changed
// or were removed since the head. It returns "" when nothing changed
// (REQ-LTC-002).
func systemUpdate(next, prev []core.PromptSection) string {
	prevByName := make(map[string]string, len(prev))
	order := make([]string, 0, len(prev))
	for _, section := range prev {
		if _, ok := prevByName[section.Name]; !ok {
			order = append(order, section.Name)
		}
		prevByName[section.Name] = section.Text
	}
	nextSeen := make(map[string]bool, len(next))
	changed := []string{}
	for _, section := range next {
		nextSeen[section.Name] = true
		if prevByName[section.Name] != section.Text {
			changed = append(changed, section.Text)
		}
	}
	for _, name := range order {
		if nextSeen[name] {
			continue
		}
		changed = append(changed, removedHeading(prevByName[name]))
	}
	if len(changed) == 0 {
		return ""
	}
	lines := []string{
		"<system-update>",
		"The following sections of your instructions changed. They replace the earlier versions.",
	}
	lines = append(lines, changed...)
	lines = append(lines, "</system-update>")
	return strings.Join(lines, "\n")
}

// removedHeading names a section that is no longer present: its heading when it
// has one, else its first line.
func removedHeading(text string) string {
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		text = text[:i]
	}
	return text
}

// scheduledExternalMessage is the turn error of a scheduled run whose chain
// has only external runtime targets on an agent without allow_scheduled
// (REQ-CCT-008, REQ-AGY-008).
func scheduledExternalMessage(runtime, agent string) string {
	return fmt.Sprintf("%s is not allowed for scheduled runs of agent '%s'", runtime, agent)
}

// allowScheduled reports whether a scheduled run may use the external target
// (REQ-CCT-008, REQ-CCT-010, REQ-AGY-008): a Claude Code account's
// allow_scheduled or the agent's legacy key; an Antigravity account's
// allow_scheduled.
func allowScheduled(llm core.LLMRegistry, target core.LLMTarget, cfg core.AgentConfig) bool {
	if account, ok := llmcall.ClaudeCodeAccount(llm, target.Provider); ok {
		return account.AllowScheduled || cfg.AllowScheduled
	}
	account, _ := llmcall.AntigravityAccount(llm, target.Provider)
	return account.AllowScheduled
}

// runTurn picks the engine of one turn (REQ-CCT-003): when the first
// available target of the chain is an external runtime address (Claude Code
// or Antigravity), the turn runs in that runtime; otherwise, or after a
// runtime failure before any output, it runs in lana's own loop with the rest
// of the chain (REQ-CCT-004, REQ-AGY-008).
func (rn *Runner) runTurn(ctx context.Context, initial inboxItem, turnID, continueReason string) TurnResult {
	// Group rooms: everyone talks, @mentions route (owner, 2026-11-11).
	if continueReason == "" {
		if team, room, ok := rn.groupMode(ctx); ok {
			return rn.runGroupTurn(ctx, initial, turnID, team, room)
		}
	}
	resolved, err := rn.resolve(ctx)
	if err == nil && len(resolved.fullChain) > 0 && llmcall.IsExternal(rn.reg.llm, resolved.fullChain[0]) {
		// REQ-CCT-008, REQ-AGY-008: a scheduled run uses an external runtime
		// only with allow_scheduled (the account's, or the agent's for Claude
		// Code); else the next target outside the external runtimes runs.
		head := resolved.fullChain[0]
		if rn.reg.isScheduled(rn.sessionID) && !poolAllowsScheduled(rn.reg.llm, head, resolved.cfg) {
			if len(resolved.chain) == 0 {
				runtime, _ := llmcall.ExternalRuntime(rn.reg.llm, head.Provider)
				return rn.failTurn(ctx, turnID, &core.ProviderError{Class: "client", Message: scheduledExternalMessage(runtime, resolved.name)})
			}
		} else {
			result, fallback := rn.runExternalTurn(ctx, initial, turnID, continueReason, resolved)
			if !fallback {
				return result
			}
			return rn.runNativeTurn(ctx, initial, turnID, continueReason, nativeResume{started: true, userStored: true})
		}
	}
	if err == nil {
		return rn.runNativeTurn(ctx, initial, turnID, continueReason, nativeResume{initialResolved: &resolved})
	}
	return rn.runNativeTurn(ctx, initial, turnID, continueReason, nativeResume{})
}

// failTurn writes a turn that fails before it starts: turn/start and turn/end
// with the error.
func (rn *Runner) failTurn(ctx context.Context, turnID string, pe *core.ProviderError) TurnResult {
	writeCtx := context.WithoutCancel(ctx)
	events := &Events{Store: rn.reg.store, SessionID: rn.sessionID}
	if _, err := events.Append(writeCtx, core.EventDraft{Kind: core.KindTurnStart, TurnID: turnID, Payload: core.TurnStart{V: core.PayloadVersion, TurnID: turnID}}); err != nil {
		slog.Error("failed to write turn/start", "session_id", rn.sessionID, "turn_id", turnID, "error", err)
	}
	end := core.TurnEnd{V: core.PayloadVersion, TurnID: turnID, Reason: "error", Error: &core.PayloadError{Class: pe.Class, Status: pe.Status, Message: pe.Message}}
	if err := writeTurnEnd(writeCtx, events, core.EventDraft{Kind: core.KindTurnEnd, TurnID: turnID, Payload: end}); err != nil {
		slog.Error("failed to write turn/end", "session_id", rn.sessionID, "turn_id", turnID, "error", err)
	}
	return TurnResult{SessionID: rn.sessionID, TurnID: turnID, StopReason: "error", Err: pe}
}

// nativeResume continues a turn in lana's loop after a Claude Code target
// failed before output (REQ-CCT-004): turn/start and the owner message are
// already stored, so the loop starts with a model step over the history.
type nativeResume struct {
	started         bool
	userStored      bool
	initialResolved *resolvedAgent
}

func (rn *Runner) runNativeTurn(ctx context.Context, initial inboxItem, turnID, continueReason string, resume nativeResume) (result TurnResult) {
	result = TurnResult{SessionID: rn.sessionID, TurnID: turnID}
	writeCtx := context.WithoutCancel(ctx)
	events := &Events{Store: rn.reg.store, SessionID: rn.sessionID}
	if !resume.started {
		if _, err := events.Append(writeCtx, core.EventDraft{Kind: core.KindTurnStart, TurnID: turnID, Payload: core.TurnStart{V: core.PayloadVersion, TurnID: turnID, Quiet: initial.quiet}}); err != nil {
			slog.Error("failed to write turn/start", "session_id", rn.sessionID, "turn_id", turnID, "error", err)
			result.StopReason = "error"
			result.Err = &core.ProviderError{Class: "runtime", Message: err.Error()}
			return result
		}
	}
	reason := "end_turn"
	var runErr *core.ProviderError
	steps := 0
	hasInitial := true
	pendingTools := false
	continueNext := false
	lastText := ""
	// The empty-answer guard state (REQ-TFB-008 item 4).
	toolCalls := 0
	lastAssistantText := ""
	guarded := false
	// The empty truncated step guard state (REQ-TFB-008 item 5).
	maxTokensGuarded := false
	// lastStop is the stop reason of the last model step. A turn whose last
	// step was cut off by the output limit ends as max_tokens rather than
	// end_turn (REQ-TFB-008 item 5).
	lastStop := ""
	// toolCallTextNudges counts the malformed tool-call nudges done this turn
	// (REQ-MEM-020); at most maxToolCallTextNudges per turn.
	toolCallTextNudges := 0
	// budgetReport marks the final report step a configured step cap adds
	// before the turn ends (REQ-LTC-040). It sends the same tools as the other
	// steps, and a tool call it returns is not run (REQ-LPG-015).
	budgetReport := false
	// halted marks a loop guard halt (REQ-LPG-009) whose final report step is
	// still to run; pendingHaltNote is that step's runtime note and loopReport
	// marks that the report step ran, so a normal end is reason loop rather
	// than max_steps or end_turn. The report step keeps the offered tools and
	// does not run a tool call it returns (REQ-LPG-015).
	halted := false
	pendingHaltNote := ""
	loopReport := false
	prompt := ""
	promptBuilt := false
	// projectTracker is the per-turn seen set of project context files, built
	// once with the prompt and shared by every step's tool calls (REQ-PCX-003,
	// REQ-PCX-004). Nil when the agent has no context files.
	var projectTracker *projectctx.Tracker
	turnTools := []string{}
	// deferrable is the turn's withheld MCP tools, empty when deferral is off
	// (REQ-DTL-001). loadedNames is the subset already loaded, in load order:
	// turnTools is base plus loadedNames, and both grow as tools load
	// (REQ-DTL-002, REQ-DTL-006).
	var deferrable, loadedNames []string
	var totalUsage core.Usage
	// ownerMessage marks that this turn stored at least one message from the
	// owner, not a runtime note. A capture pass needs one (REQ-MEM-010).
	ownerMessage := false
	// lastResolved and lastSpecs carry the last step's resolution and tool
	// declarations to the finished label for the capture pass (REQ-MEM-011).
	var lastResolved resolvedAgent
	var lastSpecs []core.ToolSpec
	var lastToolTokens int64
	// specsDirty triggers rebuilding tool specs only when turnTools changes
	// (first step or after deferred tools are loaded).
	specsDirty := true
	initialResolved := resume.initialResolved
	// pendingReminder is the loop guard's reminder for the next request; it is
	// set after a step's tool results and claimed as the next step input
	// (REQ-TRL-010..014).
	pendingReminder := ""
	// guard tracks this turn's exact-repeat chain and failure streak.
	var guard loopGuard
	// pendingClaim holds the inbox message popInbox took for this step until
	// its user/message event is stored. Every error exit before that event
	// returns it to the inbox at the finished label, so a claimed owner message
	// is never lost; the step cap and halt paths return it explicitly.
	var pendingClaim inboxItem
	claimedPending := false
	if resume.userStored {
		// The owner message is in the history already; the first step only
		// takes an owner message that arrived meanwhile.
		hasInitial = false
		pendingTools = true
		ownerMessage = initial.byOwner()
	}
	for {
		claimedText := ""
		claimed := false
		// claimedItem carries the claimed message and its attachments. Runtime
		// notes leave it zero, so they never add attachment blocks
		// (REQ-ATT-002).
		var claimedItem inboxItem
		// runtimeNote marks the claimed text as a note lana wrote itself, not
		// an owner message (REQ-MEM-021). It is reset every step.
		runtimeNote := false
		// inboxClaim marks the claimed text as a message popInbox took from the
		// inbox, so the step cap can hand it to the next turn instead of losing
		// it (REQ-LTC-040).
		inboxClaim := false
		// continueMsg marks the claimed message as a continue payload.
		continueMsg := false
		switch {
		case hasInitial:
			claimedItem = initial
			claimedText = initial.text
			claimed = true
			hasInitial = false
			continueMsg = continueReason != ""
		case pendingTools:
			var item inboxItem
			item, claimed = rn.popInbox()
			if claimed {
				// An owner message replaces the guard's reminder and resets both
				// chains: repetition across an interjection is not a loop
				// (REQ-TRL-013, REQ-TRL-014).
				claimedItem = item
				claimedText = item.text
				inboxClaim = true
				pendingClaim = item
				claimedPending = true
				guard.reset()
				pendingReminder = ""
			} else if pendingReminder != "" {
				claimedText = pendingReminder
				claimed = true
				runtimeNote = true
				pendingReminder = ""
			}
		case continueNext:
			continueNext = false
			var item inboxItem
			item, claimed = rn.popInbox()
			if claimed {
				claimedItem = item
				claimedText = item.text
				inboxClaim = true
				pendingClaim = item
				claimedPending = true
				guard.reset()
			}
		default:
			var item inboxItem
			var ok bool
			item, ok = rn.popInbox()
			if !ok {
				// REQ-MEM-020: a reply that wrote a tool call as plain text
				// ran nothing. Nudge it to use the native interface, at most
				// maxToolCallTextNudges times per turn.
				if toolCallTextNudges < maxToolCallTextNudges && looksLikeToolCallText(lastAssistantText) {
					toolCallTextNudges++
					claimedText = toolCallTextNote
					runtimeNote = true
				} else if !maxTokensGuarded && lastStop == "max_tokens" && lastAssistantText == "" {
					// REQ-TFB-008 item 5: a step cut off by the output limit
					// before any answer runs exactly one more step asking for a
					// short answer.
					maxTokensGuarded = true
					claimedText = maxTokensNote
					runtimeNote = true
				} else if !guarded && toolCalls > 0 && lastAssistantText == "" {
					// REQ-TFB-008 item 4: a turn that would end with end_turn
					// after a tool call but with no text in its last assistant
					// message runs exactly one more step asking for a report.
					guarded = true
					claimedText = emptyAnswerNote
					runtimeNote = true
				} else {
					goto finished
				}
			} else {
				claimedItem = item
				claimedText = item.text
				inboxClaim = true
				pendingClaim = item
				claimedPending = true
				// A mid-turn owner message resets both guard chains
				// (REQ-TRL-014).
				guard.reset()
			}
			claimed = true
		}

		// A background-job notice is a runtime note, not an owner message, so
		// display, memory capture, titles, and the owner-message rules treat it
		// like other runtime notes (REQ-JBN-004). Its inbox-claim semantics
		// (guard reset, return to the inbox front on a cap or halt) are already
		// those of a popped owner message.
		if claimed && claimedItem.notice() {
			runtimeNote = true
		}

		inputMsg := core.Message{Role: core.RoleUser}
		if claimed {
			text := claimedText
			// REQ-ATT-002: an owner message with attachments and no text is
			// stored with the text "(attachments)".
			if !runtimeNote && text == "" && len(claimedItem.attachments) > 0 {
				text = "(attachments)"
			}
			inputMsg.Content = []core.ContentBlock{{Kind: core.BlockText, Text: text}}
			decision, err := rn.reg.hooks.AgentPreStep.Call(ctx, core.PreStepInput{
				SessionID: rn.sessionID, TurnID: turnID, AgentName: "", Step: steps + 1, Input: inputMsg,
			})
			if err != nil {
				runErr = runtimeError(err)
				reason = "error"
				goto finished
			}
			if decision.Reject {
				slog.Info("agent.pre_step rejected message", "session_id", rn.sessionID, "turn_id", turnID, "reason", decision.Reason)
				// A rejected message is dropped on purpose, not re-queued.
				claimedPending = false
				goto finished
			}
			if len(decision.Input.Content) > 0 {
				inputMsg = decision.Input
			}
		}

		var resolved resolvedAgent
		if initialResolved != nil {
			resolved = *initialResolved
			initialResolved = nil
		} else {
			var rerr error
			resolved, rerr = rn.resolve(ctx)
			if rerr != nil {
				runErr = runtimeError(rerr)
				reason = "error"
				goto finished
			}
		}
		if len(resolved.chain) == 0 {
			// ADR 0020: lana's loop cannot call Claude Code targets.
			runErr = &core.ProviderError{Class: "client", Message: fmt.Sprintf("agent %s has no model for lana's own loop: its chain has only external runtime targets", resolved.name)}
			reason = "error"
			goto finished
		}
		lastResolved = resolved
		// REQ-WS-001: create a missing session workspace before any tool runs.
		// A failure is logged and not fatal; bash, glob, and grep then report a
		// clear workspace error instead of an operating system error.
		if resolved.workspace != "" {
			if _, statErr := os.Stat(resolved.workspace); statErr != nil {
				if mkErr := os.MkdirAll(resolved.workspace, 0o700); mkErr != nil {
					slog.Warn("workspace create failed", "workspace", resolved.workspace, "error", mkErr)
				}
			}
		}
		// REQ-LTC-040: a positive cap runs one final step that asks for a
		// status report, then the turn ends with reason max_steps. The report
		// step sends the same tools as the earlier steps and does not run a
		// tool call it returns (REQ-LPG-015).
		if resolved.maxSteps > 0 && steps >= resolved.maxSteps {
			// A message popInbox already claimed stays for the next turn; the
			// cap replaces the model input, not the owner's queued message.
			if inboxClaim {
				rn.pushFrontInbox(claimedItem)
				claimedPending = false
			}
			if budgetReport {
				reason = "max_steps"
				goto finished
			}
			budgetReport = true
			claimed = true
			runtimeNote = true
			claimedText = stepLimitNote
			inputMsg = core.Message{Role: core.RoleUser, Content: []core.ContentBlock{{Kind: core.BlockText, Text: stepLimitNote}}}
		}
		// REQ-LPG-009: a loop guard halt runs one final step, like the step
		// cap. The halt note is delivered as a runtime note and a message
		// popInbox already claimed stays for the next turn. When the cap is
		// reached as well, the cap wins (first condition reached). The report
		// step keeps the offered tools; a tool call it returns is not run
		// (REQ-LPG-015).
		if halted && !budgetReport && !loopReport {
			if inboxClaim {
				rn.pushFrontInbox(claimedItem)
				claimedPending = false
			}
			budgetReport = true
			loopReport = true
			claimed = true
			runtimeNote = true
			claimedText = pendingHaltNote
			pendingReminder = ""
			inputMsg = core.Message{Role: core.RoleUser, Content: []core.ContentBlock{{Kind: core.BlockText, Text: pendingHaltNote}}}
		}
		// REQ-LPG-009: after the halt report step the turn ends, and an owner
		// message that arrived meanwhile stays for the next turn.
		if loopReport && !pendingTools {
			if inboxClaim {
				rn.pushFrontInbox(claimedItem)
				claimedPending = false
			}
			goto finished
		}
		// REQ-ATT-002: the owner message carries one block per attachment, in
		// order, after the text block and before the <context> prefix the
		// !promptBuilt branch adds. The step-cap and halt notes replaced
		// inputMsg above, so they carry no attachments; the item was pushed
		// back instead.
		if claimed && !runtimeNote && len(claimedItem.attachments) > 0 {
			inputMsg.Content = append(inputMsg.Content, ownerAttachmentBlocks(rn.reg.attachmentRoot(resolved.info), claimedItem.attachments)...)
		}
		var storedSections []core.PromptSection
		// contextBlocks is the number of leading content blocks lana injects
		// into the turn's first user message; it is recorded on the stored
		// payload so display surfaces can hide them (REQ-LTC-001).
		contextBlocks := 0
		if !promptBuilt {
			offered, unavailable, skills := rn.offeredTools(ctx, resolved)
			// REQ-DTL-001: split the offered tools into the ones a step sends
			// and the deferrable ones withheld until a load. The session chain
			// is read once here for loaded tools (REQ-DTL-006), project-context
			// seen files (REQ-PCX-004), and prompt head diffing (REQ-LTC-002).
			chain, cerr := rn.reg.store.ChainEvents(ctx, rn.sessionID)
			if cerr != nil {
				runErr = runtimeError(cerr)
				reason = "error"
				goto finished
			}
			base, deferred := planDeferral(offered, resolved.cfg.DeferTools, rn.reg.mcpServerDeferrable, rn.toolSearchOK(resolved))
			deferrable = deferred
			turnTools = append(turnTools, base...)
			loadedNames = loadedFromEvents(chain, deferrable)
			turnTools = append(turnTools, loadedNames...)
			specsDirty = true
			// REQ-ECX-024: only an owner message can pick relevant memory, and
			// only the first user message of the turn carries it.
			ownerText := ""
			if claimed && !runtimeNote {
				ownerText = claimedText
			}
			// REQ-DTL-003: the deferred_tools section is rendered from the
			// deferrable set, so a load never rewrites the prompt.
			resolved.deferred = deferrable
			// Pass all enabled tools (active + deferred) for knowledge auto-recall
			// so deferring knowledge_search never silently disables per-turn recall.
			built, err := rn.buildPrompt(resolved, skills, unavailable, rn.toolNotes(learningTools(turnTools, deferrable)), len(resolved.mcp) > 0, ownerText, enabledTools(turnTools, deferrable))
			if err != nil {
				runErr = runtimeError(err)
				reason = "error"
				goto finished
			}
			// REQ-PCX-003, REQ-PCX-004: one tracker per turn, seeded with the
			// files already shown in the session since its last compaction and
			// with this turn's prompt section. REQ-PJ-005: the project hook's
			// "lana" source turns the notes off too.
			if len(resolved.contextFiles) > 0 && !built.disableContextFiles {
				var seen []string
				if chain != nil {
					seen = projectctx.SeenFromEvents(chain)
				}
				projectTracker = projectctx.NewTracker(resolved.contextFiles, userHome(), resolved.workspace, seen)
				projectTracker.MarkSeen(built.projectFiles...)
			}
			head, err := promptHeadFromEvents(chain)
			if err != nil {
				runErr = runtimeError(err)
				reason = "error"
				goto finished
			}
			// REQ-LTC-002: rewrite the head only without a head or after a
			// compaction; every other change goes out as a <system-update>.
			prompt = head.text
			update := ""
			if !head.exists || head.compacted || len(head.effective) == 0 { // no sections: a head from before REQ-LTC-002
				if _, err := events.Append(writeCtx, core.EventDraft{Kind: core.KindSystemMessage, TurnID: turnID, Payload: core.SystemMessage{V: core.PayloadVersion, Text: built.text, Sections: built.sections}}); err != nil {
					runErr = runtimeError(err)
					reason = "error"
					goto finished
				}
				prompt = built.text
			} else if update = systemUpdate(built.sections, head.effective); update != "" {
				storedSections = built.sections
			}
			// REQ-LTC-001: the first user message of the turn carries the
			// <context> block, and a <system-update> when sections changed.
			// A reply adds the quoted automation message as one more injected
			// block before the owner's text.
			if claimed {
				prefix := []core.ContentBlock{{Kind: core.BlockText, Text: built.context}}
				if update != "" {
					prefix = append(prefix, core.ContentBlock{Kind: core.BlockText, Text: update})
				}
				if !runtimeNote && claimedItem.replyTo != nil {
					prefix = append(prefix, core.ContentBlock{Kind: core.BlockText, Text: replyQuoteBlock(claimedItem.replyTo)})
				}
				inputMsg.Content = append(prefix, inputMsg.Content...)
				contextBlocks = len(prefix)
			}
			promptBuilt = true
		}
		if claimed {
			payload := core.UserMessage{V: core.PayloadVersion, Content: inputMsg.Content, PromptSections: storedSections, ContextBlocks: contextBlocks, Runtime: runtimeNote, Locked: claimedItem.locked}
			if !runtimeNote && claimedItem.replyTo != nil {
				payload.ReplyTo = claimedItem.replyTo
			}
			if claimedItem.notice() {
				payload.Job = claimedItem.job
			}
			if continueMsg {
				payload.Continue = true
				payload.ContinueReason = continueReason
			}
			if _, err := events.Append(writeCtx, core.EventDraft{Kind: core.KindUserMessage, TurnID: turnID, Payload: payload}); err != nil {
				runErr = runtimeError(err)
				reason = "error"
				goto finished
			}
			// The claimed message is stored now, so it is no longer re-queued.
			claimedPending = false
			if !runtimeNote && !claimedItem.work {
				ownerMessage = true
			}
		}
		step := steps + 1
		if _, err := events.Append(writeCtx, core.EventDraft{Kind: core.KindStepStart, TurnID: turnID, Payload: core.StepStart{V: core.PayloadVersion, Step: step, Provider: resolved.provider, Model: resolved.model, Effort: models.EffortFor(resolved.model, resolved.reasoningEffort, nil)}}); err != nil {
			runErr = runtimeError(err)
			reason = "error"
			goto finished
		}
		steps = step

		// REQ-LPG-015: the report step sends the same tools as the earlier steps
		// so the provider prefix cache stays valid; only the runtime note asks
		// the model for text. Tool specs are cached across steps until a
		// deferred tool loads.
		var specs []core.ToolSpec
		if specsDirty {
			var serr error
			specs, serr = rn.reg.tools.Specs(turnTools)
			if serr != nil {
				runErr = runtimeError(serr)
				reason = "error"
				goto finished
			}
			lastSpecs = specs
			lastToolTokens = estimateToolSpecTokens(specs)
			specsDirty = false
		} else {
			specs = lastSpecs
		}
		control, err := rn.reg.hooks.AgentRequest.Call(ctx, core.RequestControl{})
		if err != nil {
			runErr = runtimeError(err)
			reason = "error"
			goto finished
		}
		// REQ-TFB-008 item 6: a hook that sets max_tokens wins; otherwise the
		// agent's max_tokens is the budget of every step. 0 means the provider
		// default.
		maxTokens := resolved.maxTokens
		if control.MaxTokens > 0 {
			maxTokens = control.MaxTokens
		}
		// REQ-LTC-010: check for context pressure before every model call,
		// including steps that only carry tool results. A failure is logged
		// and the step continues. When compaction did not modify the history,
		// reuse its derived messages to avoid re-reading the event chain.
		var history []core.Message
		if c := rn.reg.compactor(); c != nil {
			if cres, cerr := c.CompactIfNeeded(ctx, core.CompactRequest{
				SessionID: rn.sessionID, TurnID: turnID, AgentName: resolved.name,
				Provider: resolved.provider, Model: resolved.model,
				Targets: resolved.chain, Requested: resolved.requested, System: prompt,
				Tools: specs, MaxTokens: maxTokens,
				ReasoningEffort: resolved.reasoningEffort, Trigger: "pressure",
			}); cerr != nil {
				slog.Warn("compaction failed", "session_id", rn.sessionID, "turn_id", turnID, "error", cerr)
			} else if cres.UptoSeq == 0 && cres.Messages != nil {
				history = cres.Messages
			}
		}
		if history == nil {
			var herr error
			history, herr = rn.reg.store.DeriveMessages(writeCtx, rn.sessionID)
			if herr != nil {
				runErr = runtimeError(herr)
				reason = "error"
				goto finished
			}
		}
		// REQ-ATT-003: a model that cannot see images gets the placeholder text
		// instead of image bytes. The stored events are unchanged.
		if !resolved.vision {
			history = core.TextForImages(history)
		}
		req := core.ChatRequest{Model: resolved.model, System: prompt, Messages: history, Tools: specs}
		req.MaxTokens = maxTokens
		req.Temperature = control.Temperature
		req.ReasoningEffort = resolved.reasoningEffort

		targets := append([]core.LLMTarget(nil), resolved.chain...)
		// served is the target that answered the step; the router may fall
		// back past the primary (AC-RTR-007).
		served := targets[0]
		var (
			text       string
			thinking   string
			toolBlocks []core.ContentBlock
			usage      core.Usage
			childUsage core.Usage
			stop       string
			ordered    []core.ContentBlock
		)
		// REQ-LTC-032: a retryable failure after the first stream event, but
		// before the assistant message is stored, repeats the step. The partial
		// stream is dropped: consumers reset on the step_retry frame.
		for attempt := 1; ; attempt++ {
			stream, err := rn.reg.hooks.LLMStream.Call(ctx, core.LLMStreamInput{
				SessionID: rn.sessionID, TurnID: turnID, Step: step, AgentName: resolved.name, Targets: targets, Request: req,
				Requested: resolved.requested,
				OnServed:  func(target core.LLMTarget) { served = target },
			})
			if err != nil {
				if ctx.Err() != nil {
					reason = rn.writeStoppedAttempt(writeCtx, events, step, resolved, turnID, ctx)
					goto finished
				}
				runErr = providerError(err)
				reason = "error"
				goto finished
			}
			var (
				seen      int
				streamErr error
			)
			text, thinking, toolBlocks, usage, stop, seen, streamErr = rn.consumeStream(ctx, stream, turnID, &ordered)
			if streamErr == nil {
				break
			}
			if ctx.Err() != nil {
				reason = rn.writeStoppedAttempt(writeCtx, events, step, resolved, turnID, ctx)
				goto finished
			}
			pe := providerError(streamErr)
			rn.writeStepAttempt(writeCtx, events, step, served, turnID, attempt, *pe)
			// Only a mid-stream failure is repeated here; a failure before the
			// first event is the router's job (REQ-LTC-031, REQ-RTR-005).
			if seen == 0 || !retryable(pe.Class) || attempt > maxStepRetries {
				runErr = pe
				reason = "error"
				goto finished
			}
			// LiveFrame has no step field, so the step number rides in Text for
			// diagnostics; consumers only act on the kind.
			rn.reg.hub.Publish(rn.sessionID, core.LiveFrame{SessionID: rn.sessionID, TurnID: turnID, Kind: "step_retry", Text: strconv.Itoa(step)})
			if werr := stepRetryWait(ctx, stepRetryDelay(attempt)); werr != nil {
				reason = rn.writeStoppedAttempt(writeCtx, events, step, resolved, turnID, ctx)
				goto finished
			}
		}
		totalUsage.InputTokens += usage.InputTokens
		totalUsage.OutputTokens += usage.OutputTokens
		totalUsage.CachedInputTokens += usage.CachedInputTokens
		// REQ-MDL-003: the thinking block is stored first, then the answer text,
		// then the tool calls. Signed thinking (Anthropic) is stored in response
		// order instead: the API checks it against the exact content around it.
		content := make([]core.ContentBlock, 0, 2+len(toolBlocks))
		if ordered != nil {
			content = ordered
		} else {
			if thinking != "" {
				content = append(content, core.ContentBlock{Kind: core.BlockThinking, Text: thinking})
			}
			if text != "" {
				content = append(content, core.ContentBlock{Kind: core.BlockText, Text: text})
			}
			content = append(content, toolBlocks...)
		}
		if stop == "" {
			stop = "end_turn"
		}
		if _, err := events.Append(writeCtx, core.EventDraft{Kind: core.KindAssistantMessage, TurnID: turnID, Payload: core.AssistantMessage{V: core.PayloadVersion, Content: content, StopReason: stop}}); err != nil {
			runErr = runtimeError(err)
			reason = "error"
			goto finished
		}
		if text != "" {
			lastText = text
		}
		// The empty-answer guard tracks the text of the last assistant message
		// and the tool calls of the whole turn (REQ-TFB-008 item 4).
		lastAssistantText = text
		toolCalls += len(toolBlocks)
		// The stop reason of the last step decides the turn end reason
		// (REQ-TFB-008 item 5).
		lastStop = stop

		if len(toolBlocks) > 0 {
			calls := make([]core.ToolCall, 0, len(toolBlocks))
			for _, block := range toolBlocks {
				call := core.ToolCall{SessionID: rn.sessionID, TurnID: turnID, CallID: block.ID, Name: block.Name, Input: block.Input}
				calls = append(calls, call)
				if _, err := events.Append(writeCtx, core.EventDraft{Kind: core.KindToolCall, TurnID: turnID, Payload: core.ToolCallPayload{V: core.PayloadVersion, CallID: block.ID, Name: block.Name, Input: block.Input}}); err != nil {
					runErr = runtimeError(err)
					reason = "error"
					goto finished
				}
				rn.reg.hub.Publish(rn.sessionID, core.LiveFrame{SessionID: rn.sessionID, TurnID: turnID, Kind: "tool_call", CallID: block.ID, Name: block.Name, Input: block.Input})
			}
			outputs := make([]core.ToolOutput, len(calls))
			// enabled is the tool list this step's calls run against; the run
			// branch sets it and the load collection below reuses it.
			var enabled []string
			if budgetReport {
				// REQ-LPG-015: the report step keeps the offered tools for the
				// provider prefix cache, but a tool call it returns is not run.
				// Each gets an error result and the turn ends after this step.
				for i := range outputs {
					outputs[i] = core.ToolOutput{Status: core.ToolStatusError, Output: reportToolsDisabledText}
				}
			} else {
				toolCtx := rn.toolCtx(ctx, resolved, turnID)
				// REQ-DKN-021, REQ-DKN-032: a tool sees an owner turn only for
				// a root turn that stored an owner message, the same values
				// captureEligible uses (REQ-MEM-010).
				toolCtx.OwnerTurn = !resolved.child && ownerMessage
				// REQ-PCX-003: a successful call appends the project context
				// files of its directory that the session has not seen yet.
				if projectTracker != nil {
					toolCtx.ProjectNote = projectTracker.Note
				}
				// REQ-DTL-004: tool_search reads the specs of the deferred tools.
				toolCtx.DeferredTools = rn.deferredSpecs(deferrable)
				toolCtx.LoadedTools = append([]string(nil), loadedNames...)
				toolCtx.NativeToolLoading = true
				// REQ-DTL-005: a deferred tool may be called directly, so the
				// step runs against the step's tools plus every not-yet-loaded
				// deferrable tool; name repair and validation see them too.
				enabled = enabledTools(turnTools, deferrable)
				// REQ-LPG-008: a call that matches a block rule is not run; its
				// synthetic error result takes its place. The other calls run as
				// usual and every result is stored in call order.
				var runnable []core.ToolCall
				var runnableIndex []int
				// stepKeys counts, per call identity, the identical calls seen
				// earlier in this step. guard.observe only advances the repeat
				// chain after the whole step, so without this count one response
				// with many identical calls would run all of them past the block
				// threshold (REQ-LPG-008).
				stepKeys := map[string]int{}
				for i, call := range calls {
					out, blocked := guard.before(call)
					if !blocked && !loopGuardUntracked[call.Name] {
						key := call.Name + "\x00" + canonicalArgs(call.Input)
						prior := 0
						if key == guard.lastKey {
							prior = guard.repeat
						}
						if prior+stepKeys[key] >= loopGuardStreakLen {
							out = guard.block(call, loopGuardKindIdenticalStreak, prior+stepKeys[key], loopGuardBlockedIdenticalText)
							blocked = true
						}
						stepKeys[key]++
					}
					if blocked {
						outputs[i] = out
						slog.Info("loop guard block", "session_id", rn.sessionID, "turn_id", turnID,
							"kind", guard.lastBlock.kind, "tool", guard.lastBlock.tool, "count", guard.lastBlock.count)
						continue
					}
					runnable = append(runnable, call)
					runnableIndex = append(runnableIndex, i)
				}
				if len(runnable) > 0 {
					ran := rn.reg.pipeline.Run(ctx, runnable, enabled, toolCtx)
					for j, out := range ran {
						outputs[runnableIndex[j]] = out
					}
				}
				// REQ-DTL-005: a call to a not-yet-loaded deferred tool whose
				// input is invalid carries the tool's description and schema.
				for i := range outputs {
					if text := rn.deferInvalidInput(calls[i], outputs[i], enabled, deferrable, loadedNames); text != "" {
						outputs[i].Output = text
					}
				}
			}
			// Child usage from task and task_continue belongs to this step's
			// usage (REQ-TEAM-013, AC-TEAM-031). Nil usage is ignored and the
			// child's own step/end keeps the child's model usage. childUsage is
			// recorded separately so global stats avoid double-counting it.
			for _, output := range outputs {
				if output.Usage == nil {
					continue
				}
				childUsage.InputTokens += output.Usage.InputTokens
				childUsage.OutputTokens += output.Usage.OutputTokens
				childUsage.CachedInputTokens += output.Usage.CachedInputTokens
				usage.InputTokens += output.Usage.InputTokens
				usage.OutputTokens += output.Usage.OutputTokens
				usage.CachedInputTokens += output.Usage.CachedInputTokens
			}
			for i, output := range outputs {
				status := output.Status
				if status == "" {
					status = core.ToolStatusError
				}
				if _, err := events.Append(writeCtx, core.EventDraft{Kind: core.KindToolResult, TurnID: turnID, Payload: core.ToolResultPayload{V: core.PayloadVersion, CallID: calls[i].CallID, Status: status, Output: output.Output, Images: output.Images, SavedChars: output.SavedChars, Meta: output.Meta}}); err != nil {
					runErr = runtimeError(err)
					reason = "error"
					goto finished
				}
				rn.reg.hub.Publish(rn.sessionID, core.LiveFrame{SessionID: rn.sessionID, TurnID: turnID, Kind: "tool_result", CallID: calls[i].CallID, Name: calls[i].Name, Status: string(status), Output: output.Output})
			}
			if !budgetReport {
				// REQ-DTL-002, REQ-DTL-005: record the deferred tools this step
				// loaded and send them on the next step. The report step runs no
				// call, so it loads nothing (REQ-LPG-015). The loaded event
				// follows the step's tool results so replay order is sensible.
				if added := loadedThisStep(calls, outputs, enabled, deferrable, loadedNames); len(added) > 0 {
					if _, err := events.Append(writeCtx, core.EventDraft{Kind: core.KindToolsLoaded, TurnID: turnID, Payload: core.ToolsLoaded{V: core.PayloadVersion, Names: added}}); err != nil {
						runErr = runtimeError(err)
						reason = "error"
						goto finished
					}
					turnTools = append(turnTools, added...)
					loadedNames = append(loadedNames, added...)
					specsDirty = true
				}
				// REQ-TRL-010..014, REQ-LPG-002..007: advance the loop guard
				// over this step's calls and results. The reminder rides the
				// next request, which is claimed in the pendingTools branch or
				// dropped for an owner message. The report step is skipped: its
				// calls were not run (REQ-LPG-015).
				pendingReminder = guard.observe(calls, outputs)
				for _, hit := range guard.hits {
					slog.Info("loop guard reminder", "session_id", rn.sessionID, "turn_id", turnID, "kind", hit.kind, "count", hit.count)
				}
				guard.strike(allUnknownNames(outputs))
				if guard.halt != nil {
					// REQ-LPG-009: a block or a detected loop halts the turn. The
					// halt note replaces the reminder and the next step is the
					// report step.
					slog.Info("loop guard halt", "session_id", rn.sessionID, "turn_id", turnID,
						"kind", guard.halt.kind, "tool", guard.halt.tool, "count", guard.halt.count)
					pendingReminder = loopGuardHaltNote(*guard.halt)
					pendingHaltNote = pendingReminder
					halted = true
				}
			}
		}
		if _, err := events.Append(writeCtx, core.EventDraft{Kind: core.KindStepEnd, TurnID: turnID, Payload: core.StepEnd{V: core.PayloadVersion, Step: step, Provider: served.Provider, Model: served.Model, Usage: usage, ChildUsage: childUsage, Effort: models.EffortFor(served.Model, resolved.reasoningEffort, nil), ToolTokens: lastToolTokens}}); err != nil {
			runErr = runtimeError(err)
			reason = "error"
			goto finished
		}
		// REQ-LTC-005: the step log line reports the cache hit share.
		slog.Info("step finished", "session_id", rn.sessionID, "turn_id", turnID, "step", step,
			"provider", served.Provider, "model", served.Model,
			"input_tokens", usage.InputTokens, "output_tokens", usage.OutputTokens,
			"cached_input_tokens", usage.CachedInputTokens,
			"cache_hit_pct", cacheHitPct(usage.InputTokens, usage.CachedInputTokens))
		if ctx.Err() != nil {
			reason = "cancelled"
			goto finished
		}
		if budgetReport && len(toolBlocks) > 0 {
			// REQ-LPG-015: a tool call in the final report step is not run; the
			// step's text is kept and the turn ends with its usual reason (loop
			// or max_steps).
			goto finished
		}
		pendingTools = len(toolBlocks) > 0
		if pendingTools {
			continue
		}
		votes, err := rn.reg.hooks.AgentTurnStopping.Call(ctx, core.TurnStopInput{
			SessionID: rn.sessionID, TurnID: turnID, AgentName: resolved.name, Steps: steps, StopReason: "end_turn",
		})
		if err != nil {
			runErr = runtimeError(err)
			reason = "error"
			goto finished
		}
		for _, vote := range votes {
			if vote.Continue {
				continueNext = true
				break
			}
		}
	}

finished:
	// A message popInbox claimed but never stored is owed to the inbox: an
	// early error exit (pre-step, resolve, prompt, or event write) must not
	// swallow an owner message.
	if claimedPending {
		rn.pushFrontInbox(pendingClaim)
	}
	// A setup step can fail only because the turn context ended. That is a
	// stop, not a runtime error, so the context mapping below applies
	// (REQ-TFB-001).
	if runErr != nil && ctx.Err() != nil && runErr.Class == "runtime" && runErr.Message == context.Canceled.Error() {
		runErr = nil
		reason = ""
	}
	var payloadErr *core.PayloadError
	if ctx.Err() != nil && reason != "error" {
		if message, ok := interruptedMessage(ctx); ok {
			// API-TFB-001: a shutdown interrupt is not a user cancel.
			reason = "interrupted"
			payloadErr = &core.PayloadError{Message: message}
		} else {
			reason = "cancelled"
		}
	}
	if runErr != nil {
		reason = "error"
		payloadErr = &core.PayloadError{Class: runErr.Class, Status: runErr.Status, Message: runErr.Message}
	} else if budgetReport && reason == "end_turn" {
		// A turn that ran its configured step cap ends as max_steps, not
		// end_turn, even though the report step ended normally (REQ-LTC-040).
		// A loop-guard halt ends as loop instead (REQ-LPG-009).
		if loopReport {
			reason = "loop"
		} else {
			reason = "max_steps"
		}
	} else if lastStop == "max_tokens" && reason == "end_turn" {
		// REQ-TFB-008 item 5: when the final step was cut off by the output
		// limit, the turn ends as max_tokens instead of end_turn. It is
		// sticky: a later normal step overwrites lastStop, and a step-cap or
		// loop-guard end keeps its own reason.
		reason = "max_tokens"
	}
	hidden := initial.quiet && reason == "end_turn" && isQuietNoUpdate(lastText)
	end := core.TurnEnd{V: core.PayloadVersion, TurnID: turnID, Reason: reason, Error: payloadErr, Quiet: initial.quiet, Hidden: hidden}
	if err := writeTurnEnd(writeCtx, events, core.EventDraft{Kind: core.KindTurnEnd, TurnID: turnID, Payload: end}); err != nil {
		slog.Error("failed to write turn/end", "session_id", rn.sessionID, "turn_id", turnID, "error", err)
	}
	// REQ-MEM-010: after a root turn that stored an owner message and had
	// memory_write (active or deferred), run one background capture pass.
	// Capture returns at once, so the turn result is never delayed.
	if cfg, ok := rn.reg.AgentConfig(lastResolved.name); ok && captureEligibleWithDeferred(reason, lastResolved.child, ownerMessage, lastSpecs, deferrable, cfg) {
		if c := rn.reg.memoryCapturer(); c != nil {
			c.Capture(core.CaptureRequest{
				CaptureSkills: reason == "end_turn" && (hasToolSpec(lastSpecs, "skill_write") || containsString(deferrable, "skill_write")),
				SessionID:     rn.sessionID, TurnID: turnID, AgentName: lastResolved.name,
				Home: rn.reg.home, Provider: lastResolved.provider, Model: lastResolved.model,
				Targets: lastResolved.chain, Requested: lastResolved.requested,
				System: prompt, Tools: lastSpecs, ReasoningEffort: lastResolved.reasoningEffort,
			})
		}
	}
	// Spec 40, REQ-TTL-001: name an untitled session in the background.
	rn.reg.titleTurnEnd(reason, lastResolved.child, ownerMessage, core.TitleRequest{
		SessionID: rn.sessionID, AgentName: lastResolved.name,
		Targets: lastResolved.chain, Requested: lastResolved.requested,
	})
	result.StopReason = reason
	result.Text = lastText
	result.Usage = totalUsage
	result.Err = runErr
	return result
}

// consumeStream drains one step's stream. thinking is the reasoning text:
// the explicit thinking block when the provider sends one, else the joined
// thinking deltas. seen is the number of events read before a failure, which
// tells a pre-first-event failure from a mid-stream one (REQ-LTC-032).
// ordered is set to the blocks in response order (text deltas joined per
// run) when the stream carried a signed thinking block, else to nil.
func (rn *Runner) consumeStream(ctx context.Context, stream core.ChatStream, turnID string, ordered *[]core.ContentBlock) (string, string, []core.ContentBlock, core.Usage, string, int, error) {
	*ordered = nil
	var inOrder []core.ContentBlock
	var textRun strings.Builder
	signed := false
	flushText := func() {
		if textRun.Len() == 0 {
			return
		}
		inOrder = append(inOrder, core.ContentBlock{Kind: core.BlockText, Text: textRun.String()})
		textRun.Reset()
	}
	appendText := func(s string) {
		if s == "" {
			return
		}
		textRun.WriteString(s)
	}
	defer func() {
		if signed {
			flushText()
			*ordered = inOrder
		}
	}()
	var text strings.Builder
	var reasoning strings.Builder
	thinkingBlock := ""
	var blocks []core.ContentBlock
	var usage core.Usage
	stop := "end_turn"
	seen := 0
	thinking := func() string {
		if thinkingBlock != "" {
			return thinkingBlock
		}
		return reasoning.String()
	}
	for event, err := range stream {
		if err != nil {
			return text.String(), thinking(), blocks, usage, stop, seen, err
		}
		seen++
		switch event.Kind {
		case core.ChatTextDelta:
			text.WriteString(event.Text)
			appendText(event.Text)
			rn.reg.hub.Publish(rn.sessionID, core.LiveFrame{SessionID: rn.sessionID, TurnID: turnID, Kind: "text_delta", Text: event.Text})
		case core.ChatThinkingDelta:
			reasoning.WriteString(event.Text)
			rn.reg.hub.Publish(rn.sessionID, core.LiveFrame{SessionID: rn.sessionID, TurnID: turnID, Kind: "thinking_delta", Text: event.Text})
		case core.ChatBlock:
			switch event.Block.Kind {
			case core.BlockText:
				text.WriteString(event.Block.Text)
				appendText(event.Block.Text)
			case core.BlockThinking:
				thinkingBlock = event.Block.Text
				if event.Block.Signature != "" {
					signed = true
					flushText()
					inOrder = append(inOrder, event.Block)
				}
			default:
				blocks = append(blocks, event.Block)
				flushText()
				inOrder = append(inOrder, event.Block)
			}
		case core.ChatUsage:
			usage = event.Usage
		case core.ChatStop:
			stop = event.StopReason
		}
	}
	if err := ctx.Err(); err != nil {
		return text.String(), thinking(), blocks, usage, stop, seen, err
	}
	return text.String(), thinking(), blocks, usage, stop, seen, nil
}

// writeStepAttempt records one failed stream attempt of a step. attempt counts
// from 1 (REQ-LTC-032).
func (rn *Runner) writeStepAttempt(ctx context.Context, events *Events, step int, target core.LLMTarget, turnID string, attempt int, pe core.ProviderError) {
	payload := core.AssistantAttempt{V: core.PayloadVersion, Step: step, Attempt: attempt, Provider: target.Provider, Model: target.Model, Error: core.PayloadError{Class: pe.Class, Status: pe.Status, Message: pe.Message}}
	_, _ = events.Append(ctx, core.EventDraft{Kind: core.KindAssistantAttempt, TurnID: turnID, Payload: payload})
}

func (rn *Runner) writeCancelledAttempt(ctx context.Context, events *Events, step int, resolved resolvedAgent, turnID string) {
	payload := core.AssistantAttempt{V: core.PayloadVersion, Step: step, Attempt: 1, Provider: resolved.provider, Model: resolved.model, Error: core.PayloadError{Class: "cancelled", Message: "cancelled"}}
	_, _ = events.Append(ctx, core.EventDraft{Kind: core.KindAssistantAttempt, TurnID: turnID, Payload: payload})
}

// writeStoppedAttempt records the attempt of a turn cut by its context and
// returns the turn/end reason. An interrupt cause yields "interrupted"; a user
// cancel yields "cancelled" (REQ-TFB-001, API-TFB-001).
func (rn *Runner) writeStoppedAttempt(ctx context.Context, events *Events, step int, resolved resolvedAgent, turnID string, turnCtx context.Context) string {
	if message, ok := interruptedMessage(turnCtx); ok {
		payload := core.AssistantAttempt{V: core.PayloadVersion, Step: step, Attempt: 1, Provider: resolved.provider, Model: resolved.model, Error: core.PayloadError{Class: "interrupted", Message: message}}
		_, _ = events.Append(ctx, core.EventDraft{Kind: core.KindAssistantAttempt, TurnID: turnID, Payload: payload})
		return "interrupted"
	}
	rn.writeCancelledAttempt(ctx, events, step, resolved, turnID)
	return "cancelled"
}

// interruptedMessage reports the message of an interrupt cancel cause.
func interruptedMessage(ctx context.Context) (string, bool) {
	cause := context.Cause(ctx)
	switch {
	case errors.Is(cause, core.ErrInterruptedRestart), errors.Is(cause, core.ErrInterruptedStop):
		return cause.Error(), true
	default:
		return "", false
	}
}

// stopToolOutput is the result of a tool call cut by ctx ending. An interrupt
// cause reports "interrupted"; a user cancel keeps "cancelled" (REQ-TFB-001).
func stopToolOutput(ctx context.Context) core.ToolOutput {
	if _, ok := interruptedMessage(ctx); ok {
		return core.ToolOutput{Status: core.ToolStatusError, Output: "interrupted"}
	}
	return core.ToolOutput{Status: core.ToolStatusError, Output: "cancelled"}
}

// containsString reports whether list holds name.
func containsString(list []string, name string) bool {
	for _, item := range list {
		if item == name {
			return true
		}
	}
	return false
}

// captureEligible reports whether a finished turn qualifies for a background
// memory-capture pass (REQ-MEM-010).
func captureEligible(reason string, child, ownerMessage bool, specs []core.ToolSpec, cfg core.AgentConfig) bool {
	return captureEligibleWithDeferred(reason, child, ownerMessage, specs, nil, cfg)
}

// captureEligibleWithDeferred extends captureEligible so memory_write qualifies
// whether it is active in specs or deferred for the turn.
func captureEligibleWithDeferred(reason string, child, ownerMessage bool, specs []core.ToolSpec, deferrable []string, cfg core.AgentConfig) bool {
	if reason != "end_turn" && reason != "max_steps" && reason != "max_tokens" {
		return false
	}
	if child || !ownerMessage || (!hasToolSpec(specs, "memory_write") && !containsString(deferrable, "memory_write")) {
		return false
	}
	return cfg.MemoryCapture == nil || *cfg.MemoryCapture
}

// hasToolSpec reports whether specs holds a tool with the given name.
func hasToolSpec(specs []core.ToolSpec, name string) bool {
	for _, spec := range specs {
		if spec.Name == name {
			return true
		}
	}
	return false
}

// emptyAnswerNote is the runtime note of the empty-answer guard (REQ-TFB-008
// item 4). It is the user-role message of the one extra step.
const emptyAnswerNote = "Tell the owner what you did, what failed, and what is still needed."

// maxTokensNote is the runtime note of the empty truncated step guard
// (REQ-TFB-008 item 5). It is the user-role message of the one extra step a
// model step cut off by the output limit before any answer runs.
const maxTokensNote = "Your last reply hit the output limit before any answer. Answer the owner now, briefly; keep reasoning short."

// toolCallTextNote is the runtime note of the malformed tool-call nudge
// (REQ-MEM-020). It is the user-role message of one extra step.
const toolCallTextNote = "Your last reply wrote a tool call as plain text, so nothing ran. Call the tool again through the tool-calling interface, or answer without tools."

// maxToolCallTextNudges caps the malformed tool-call nudges per turn
// (REQ-MEM-020).
const maxToolCallTextNudges = 2

// stepLimitNote is the user text of the final report step a configured step cap
// runs before the turn ends (REQ-LTC-040). The step keeps the offered tools and
// does not run a tool call it returns (REQ-LPG-015).
const stepLimitNote = "You reached the step limit for this turn. Stop working and report: what is done, what remains, and the next step."

// reportToolsDisabledText is the error result of a call made in the final
// report step, which keeps the offered tools but does not run them
// (REQ-LPG-015).
const reportToolsDisabledText = "Tools are disabled for this final report; answer in text."

// maxStepRetries is the number of extra attempts after a mid-stream failure
// (REQ-LTC-032); the first failed stream plus two retries is three calls.
const maxStepRetries = 2

// stepRetryDelays is the backoff between mid-stream step retries. It mirrors
// the first delays of the router's backoff and is a variable so tests can
// replace it and run fast.
var stepRetryDelays = []time.Duration{2 * time.Second, 4 * time.Second}

// stepRetryWait performs one step-retry backoff wait with the retry jitter. It
// is a variable so tests can replace it and avoid wall-clock time.
var stepRetryWait = func(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(jitteredDelay(delay, randomJitter))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// stepRetryDelay returns the backoff before retry attempt (1-based).
func stepRetryDelay(attempt int) time.Duration {
	if len(stepRetryDelays) == 0 {
		return 0
	}
	index := min(len(stepRetryDelays), attempt) - 1
	return stepRetryDelays[index]
}

// cacheHitPct is the percentage of prompt tokens served from the provider cache
// (REQ-LTC-005). It is 0 when the request counted no input tokens.
func cacheHitPct(input, cached int64) int64 {
	if input <= 0 {
		return 0
	}
	return cached * 100 / input
}

// estimateToolSpecTokens estimates the prompt tokens occupied by tool specs
// using the standard 4-chars-per-token heuristic over the serialized JSON.
func estimateToolSpecTokens(specs []core.ToolSpec) int64 {
	if len(specs) == 0 {
		return 0
	}
	raw, err := json.Marshal(specs)
	if err != nil || len(raw) == 0 {
		return 0
	}
	return int64((len(raw) + 3) / 4)
}

// The prompt reasons of the unavailable MCP list (REQ-TFB-008 item 2).
const (
	notLoadedReason     = "not loaded"
	notConfiguredReason = "not configured"
)

// unknownMCP returns the prompt's unavailable MCP list. A listed server the
// runtime does not know is "not loaded"; a listed server that offered no tool
// and has no reason is unknown as well (REQ-TFB-008 item 2, AC-TFB-019).
func unknownMCP(servers, tools []string, unavailable map[string]string) map[string]string {
	out := make(map[string]string, len(servers))
	for _, name := range servers {
		reason, ok := unavailable[name]
		if ok && reason == notConfiguredReason {
			reason = notLoadedReason
		}
		if !ok {
			if mcpServerOffered(tools, name) {
				continue
			}
			reason = notLoadedReason
		}
		out[name] = reason
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// mcpServerOffered reports whether the offered tools include one of an MCP
// server.
func mcpServerOffered(tools []string, server string) bool {
	prefix := "mcp__" + server + "__"
	for _, name := range tools {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

// companionTools are the background-job tools offered with bash (REQ-JOB-015).
var companionTools = []string{"job_kill", "job_list", "job_output"}

// addCompanionTools adds the background-job tools when bash is offered and
// drops them when it is not. A disabled bash or job tool is never added, and a
// tool the registry does not have is skipped (REQ-JOB-015).
func addCompanionTools(tools, disabled []string, registered func(string) bool) []string {
	hasBash := containsString(tools, "bash") && !containsString(disabled, "bash")
	out := make([]string, 0, len(tools)+len(companionTools))
	for _, name := range tools {
		if isCompanionTool(name) && (!hasBash || !registered(name)) {
			continue
		}
		out = append(out, name)
	}
	if !hasBash {
		return out
	}
	for _, name := range companionTools {
		if containsString(out, name) || containsString(disabled, name) || !registered(name) {
			continue
		}
		out = append(out, name)
	}
	return out
}

// isCompanionTool reports whether name is one of the background-job tools.
func isCompanionTool(name string) bool {
	return containsString(companionTools, name)
}

// filterDisabledTools drops every name in disabled from tools. An entry is a
// plain tool name ("bash") or an MCP reference ("github/create_issue"). The
// MCP reference matches the model-facing "mcp__github__create_issue" name.
// Unknown names are ignored and the input order is kept (Q-024).
func filterDisabledTools(tools, disabled []string) []string {
	if len(disabled) == 0 {
		return tools
	}
	blocked := make(map[string]bool, len(disabled))
	for _, name := range disabled {
		if name != "" {
			blocked[name] = true
		}
	}
	out := make([]string, 0, len(tools))
	for _, name := range tools {
		if blocked[name] {
			continue
		}
		if ref, ok := mcpToolRef(name); ok && blocked[ref] {
			continue
		}
		out = append(out, name)
	}
	return out
}

// mcpToolRef turns a model-facing MCP tool name into the config-facing
// "<server>/<tool>" reference. Names that are not MCP tools return false.
func mcpToolRef(name string) (string, bool) {
	rest, ok := strings.CutPrefix(name, "mcp__")
	if !ok {
		return "", false
	}
	i := strings.Index(rest, "__")
	if i <= 0 || i+2 >= len(rest) {
		return "", false
	}
	return rest[:i] + "/" + rest[i+2:], true
}

// registeredTools keeps the names the tool registry knows. A name an agent
// lists but nothing registered yet (for example the command of a package that
// is not installed) is dropped: the turn does not offer it, and a later
// registration makes it available on the next turn without a restart
// (REQ-TB-004, REQ-TB-008).
func (r *Registry) registeredTools(names []string) []string {
	out := make([]string, 0, len(names))
	for _, name := range names {
		if _, ok := r.tools.Get(name); !ok {
			continue
		}
		out = append(out, name)
	}
	return out
}

func runtimeError(err error) *core.ProviderError {
	return &core.ProviderError{Class: "runtime", Message: err.Error()}
}

func providerError(err error) *core.ProviderError {
	var pe *core.ProviderError
	if errors.As(err, &pe) {
		return pe
	}
	return &core.ProviderError{Class: "runtime", Message: err.Error()}
}
