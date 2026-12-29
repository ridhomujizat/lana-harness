package lana

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/llmcall"
	"github.com/ridhomujizat/lana-harness/internal/orchestration"
	"github.com/ridhomujizat/lana-harness/internal/projects"
	"github.com/ridhomujizat/lana-harness/internal/sharedmemory"
	"github.com/ridhomujizat/lana-harness/router"
	"github.com/ridhomujizat/lana-harness/tools"
)

// Orchestration returns the Spec 99 durable task orchestration service.
// It is never nil after New.
func (rt *Runtime) Orchestration() *orchestration.Service { return rt.orchestration }

// SetWorkbenchPaneControl connects the real Workbench pane backend to the
// runtime's orchestration CLI executor adapters (Round 2 Item D).
func (rt *Runtime) SetWorkbenchPaneControl(pane orchestration.WorkbenchPaneControl) {
	if rt.orchestration != nil {
		rt.orchestration.SetWorkbenchPaneControl(pane)
	}
}

// StartOrchestration starts startup reconciliation and the durable background
// orchestration loop once per runtime (REQ-OR-16).
func (rt *Runtime) StartOrchestration(ctx context.Context) {
	if rt.orchestration == nil {
		return
	}
	rt.orchestrationOnce.Do(func() {
		rt.ensureOrchestrationIdentity()
		rt.orchestration.Start(ctx)
	})
}

func (rt *Runtime) initOrchestration() {
	var st orchestration.Store = orchestration.NewMemStore()
	if sqlStore, ok := rt.store.(orchestration.Store); ok {
		st = sqlStore
	}

	adapters := orchestration.NewAdapterRegistry()
	orchestration.RegisterDefaultAdapters(adapters, nil)
	adapters.SetAccountDirectoryResolver(rt.orchestrationAccountDir)
	if lanaAdapter, ok := adapters.Get("lana"); ok {
		if cliAdapter, ok := lanaAdapter.(*orchestration.BuiltinCLIAdapter); ok {
			cliAdapter.SetRunner(rt.runNativeOrchestrationAttempt)
			cliAdapter.SetReconciler(rt.reconcileNativeOrchestrationAttempt)
		}
	}

	orchestration.EndLeftoverTools(filepath.Join(rt.home, "orchestration", "running"))
	rt.orchestration = orchestration.NewService(orchestration.ServiceOptions{
		EvidenceHome: rt.home,
		Store:        st,
		Adapters:     adapters,
		Catalog:      &runtimeOrchestrationCatalog{rt: rt},
		Projects:     &runtimeProjectResolver{rt: rt},
		Workflows:    &runtimeWorkflowBridge{rt: rt},
		Knowledge:    &runtimeKnowledgeSink{rt: rt},
		Logger:       slog.Default(),
		Notify:       rt.sendTaskNotice,
		Heard:        rt.heardTaskNotices,
	})
	rt.orchestration.SetPaused(rt.Draining)

	// Register the managed orchestration agent tool alongside the existing
	// synchronous task and task_continue tools (never replacing them), scoped
	// strictly to the caller's verified runtime session.
	if reg := rt.ToolRegistry(); reg != nil {
		_ = reg.Register(tools.NewOrchestrationTool(rt.orchestration, rt.resolveToolSessionScope, rt.ownerWords))
	}
}

// sendTaskNotice wakes the chat that a task came from, like the end of a
// background job does. A chat that is not a Lana session gets nothing.
func (rt *Runtime) sendTaskNotice(n orchestration.Notice) {
	if rt.registry == nil || rt.Draining() {
		return
	}
	job := core.JobNotice{ID: n.TaskID, Command: n.Title, Status: "exited", Label: n.Label}
	if n.Asks {
		job.Status = "needs_owner"
	}
	if n.Failed {
		job.ExitCode = 1
	}
	if err := rt.registry.SendJobNotice(n.SessionID, job, n.Text); err != nil {
		slog.Warn("task notice send failed", "session_id", n.SessionID, "task", n.Key, "error", err)
	}
}

// heardTaskNotices reads which notices about a task the log of a chat has.
func (rt *Runtime) heardTaskNotices(ctx context.Context, sessionID, taskID string) ([]string, bool) {
	if rt.store == nil {
		return nil, false
	}
	if _, err := rt.store.Info(ctx, sessionID); err != nil {
		return nil, false // Not a chat of Lana, or it is gone.
	}
	events, err := rt.store.ChainEvents(ctx, sessionID)
	if err != nil {
		return nil, false
	}
	var texts []string
	for _, e := range events {
		var m core.UserMessage
		if e.Kind != core.KindUserMessage || json.Unmarshal(e.Payload, &m) != nil || m.Job != nil && m.Job.ID != taskID {
			continue
		}
		for _, b := range m.Content {
			// Lana before 0.7.0 saved a notice that woke an idle chat without its mark.
			if m.Job != nil || orchestration.IsNotice(b.Text, taskID) {
				texts = append(texts, b.Text)
			}
		}
	}
	return texts, true
}

// ownerWords reads what the owner wrote or chose in one turn.
func (rt *Runtime) ownerWords(ctx context.Context, sessionID, turnID string) ([]tools.OwnerWords, error) {
	var events []core.SessionEvent
	var err error
	if reader, ok := rt.store.(core.TurnEventReader); ok {
		events, err = reader.TurnEvents(ctx, sessionID, turnID)
	} else {
		events, err = rt.store.ChainEvents(ctx, sessionID)
	}
	if err != nil {
		return nil, err
	}
	var said []tools.OwnerWords
	labels := map[string]string{}
	for _, e := range events {
		if turnID == "" || e.TurnID != turnID || e.SessionID != sessionID {
			continue
		}
		var texts []string
		switch e.Kind {
		case core.KindUserMessage:
			var m core.UserMessage
			if json.Unmarshal(e.Payload, &m) != nil || m.Runtime {
				continue
			}
			for _, b := range m.DisplayContent() {
				if b.Kind == core.BlockText {
					texts = append(texts, b.Text)
				}
			}
		case core.KindQuestionAsked:
			var q core.QuestionAsked
			if json.Unmarshal(e.Payload, &q) == nil && q.Block != nil {
				for _, a := range q.Block.Actions {
					labels[q.RequestID+"/"+a.ID] = a.Label
				}
				for _, a := range q.Block.QuickReplies {
					labels[q.RequestID+"/"+a.ID] = a.Label
				}
			}
		case core.KindQuestionAnswered:
			var a core.QuestionAnswered
			if json.Unmarshal(e.Payload, &a) != nil || a.Outcome != core.QuestionStatusAnswered {
				continue
			}
			for _, one := range a.Answers {
				texts = append(append(texts, one.Selected...), one.Other)
			}
			texts = append(texts, labels[a.RequestID+"/"+a.ActionID])
		}
		for _, text := range texts {
			if strings.TrimSpace(text) != "" {
				said = append(said, tools.OwnerWords{Text: text, At: time.UnixMilli(e.CreatedAt)})
			}
		}
	}
	return said, nil
}

func (rt *Runtime) resolveToolSessionScope(ctx context.Context, sessionID string) (orchestration.Scope, string, error) {
	info, err := rt.store.Info(ctx, sessionID)
	if err != nil {
		return orchestration.Scope{}, "", fmt.Errorf("unknown session %q", sessionID)
	}
	if info.Project != "" {
		folder := info.Workspace
		if rt.projects != nil {
			if p, perr := rt.projects.Get(info.Project); perr == nil && p.Folder != "" {
				folder = p.Folder
			}
		}
		return orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: info.Project}, folder, nil
	}
	if info.Channel == "workbench" && strings.TrimSpace(info.Address) != "" {
		return orchestration.Scope{Kind: orchestration.ScopeWorkbench, SpaceID: strings.TrimSpace(info.Address)}, info.Workspace, nil
	}
	if info.Channel == "orchestration" {
		// Child orchestration session: derive scope strictly from its Address ("<scopeKey>/<taskID>/<nodeID>").
		parts := strings.SplitN(info.Address, "/", 2)
		if len(parts) > 0 {
			if strings.HasPrefix(parts[0], "project:") {
				pid := strings.TrimPrefix(parts[0], "project:")
				if pid != "" {
					return orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: pid}, info.Workspace, nil
				}
			}
			if strings.HasPrefix(parts[0], "workbench:") {
				sid := strings.TrimPrefix(parts[0], "workbench:")
				if sid != "" {
					return orchestration.Scope{Kind: orchestration.ScopeWorkbench, SpaceID: sid}, info.Workspace, nil
				}
			}
		}
	}
	return orchestration.Scope{}, "", errors.New("session is not bound to an authorized project or Workbench space")
}

// runNativeOrchestrationAttempt runs a real native Lana Harness agent session
// for an orchestrated node, preserving the named agent's instructions, tools,
// skills, memory scope and permissions (REQ-OR-28). Global agent configuration
// is never mutated by a per-assignment model override.
func (rt *Runtime) runNativeOrchestrationAttempt(ctx context.Context, req orchestration.ExecutionRequest) (orchestration.ExecutionStatus, error) {
	agentName := strings.TrimSpace(req.AgentName)
	if agentName == "" && strings.HasPrefix(req.ProfileID, "lana-") {
		agentName = strings.TrimPrefix(req.ProfileID, "lana-")
	}
	if agentName != "" {
		// Never silently default a missing/unknown named Lana agent!
		if !rt.AgentExists(agentName) {
			return orchestration.ExecutionStatus{}, fmt.Errorf("unknown native Lana agent %q", agentName)
		}
	} else {
		agentName = rt.DefaultAgentName()
		if agentName == "" {
			return orchestration.ExecutionStatus{}, errors.New("no configured native Lana agent is available")
		}
	}

	workspace := strings.TrimSpace(req.WorktreePath)
	if workspace == "" {
		workspace = strings.TrimSpace(req.Workspace)
	}
	if workspace != "" {
		if abs, err := filepath.Abs(workspace); err == nil {
			workspace = abs
		}
	}

	addr := req.Scope.Key() + "/" + req.TaskID + "/" + req.NodeID
	if req.DispatchKey != "" {
		addr += "/" + req.DispatchKey
	}
	newSess := core.NewSession{
		Agent:     agentName,
		Channel:   "orchestration",
		Address:   addr,
		Workspace: workspace,
	}
	if req.Scope.Kind == orchestration.ScopeProject {
		newSess.Project = req.Scope.ProjectID
	}
	info, err := rt.store.Create(ctx, newSess)
	if err != nil {
		return orchestration.ExecutionStatus{}, err
	}

	// Honor per-assignment provider/model override on THIS execution session
	// only, without mutating global agent config; fail closed if incompatible!
	if modelID := strings.TrimSpace(req.ModelID); modelID != "" {
		modelAddr := modelID
		if prov := strings.TrimSpace(req.ProviderID); prov != "" && !strings.HasPrefix(modelID, prov+"/") && !strings.HasPrefix(modelID, prov+":") {
			modelAddr = prov + "/" + modelID
		}
		if err := rt.registry.SetModel(ctx, info.ID, modelAddr); err != nil {
			return orchestration.ExecutionStatus{}, fmt.Errorf("apply model override %q for %s: %w", modelAddr, agentName, err)
		}
	}
	if req.Effort != "" {
		if err := rt.registry.SetReasoningEffort(ctx, info.ID, req.Effort); err != nil {
			return orchestration.ExecutionStatus{}, fmt.Errorf("apply reasoning effort %q for %s: %w", req.Effort, agentName, err)
		}
	}

	var prompt strings.Builder
	fmt.Fprintf(&prompt, "Task: %s\nNode: %s (%s)\nGoal: %s\n", req.TaskID, req.Title, req.Role, req.Goal)
	defer tools.BindEvidenceDir(info.ID, req.EvidenceDir)()
	defer rt.orchestration.BindEvidenceSession(info.ID, req)()
	if req.Instructions != "" {
		fmt.Fprintf(&prompt, "\nInstructions:\n%s\n", req.Instructions)
	}
	if len(req.ScopePaths) > 0 {
		fmt.Fprintf(&prompt, "\nAllowed scope paths: %s\n", strings.Join(req.ScopePaths, ", "))
	}
	if len(req.ExpectedOutputs) > 0 {
		fmt.Fprintf(&prompt, "\nExpected outputs: %s\n", strings.Join(req.ExpectedOutputs, ", "))
	}
	if len(req.AcceptanceCriteria) > 0 {
		fmt.Fprintf(&prompt, "\nAcceptance criteria:\n- %s\n", strings.Join(req.AcceptanceCriteria, "\n- "))
	}
	if len(req.ContextRefs) > 0 {
		fmt.Fprintf(&prompt, "\nObserved candidate evidence:\n")
		keys := make([]string, 0, len(req.ContextRefs))
		for k := range req.ContextRefs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&prompt, "- %s: %s\n", k, req.ContextRefs[k])
		}
	}
	if req.PriorDiagnostic != "" {
		fmt.Fprintf(&prompt, "\nPrior verification diagnostic to repair:\n%s\n", req.PriorDiagnostic)
	}
	if req.Role == orchestration.RoleReviewer && !req.StructuredReview && !strings.Contains(req.Instructions, "VERDICT:") {
		fmt.Fprintf(&prompt, "\n%s\n", orchestration.ReviewVerdictPromptInstruction)
	}

	started := time.Now()
	turnID, err := rt.registry.StartWork(ctx, info.ID, prompt.String())
	if err != nil {
		return orchestration.ExecutionStatus{}, err
	}
	stopWatch := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = rt.registry.Cancel(context.Background(), info.ID)
		case <-stopWatch:
		}
	}()
	turnRes, err := rt.registry.Wait(context.Background(), turnID)
	close(stopWatch)
	if err != nil {
		return orchestration.ExecutionStatus{}, err
	}
	if turnRes.Err != nil {
		diag := orchestration.RedactSensitive(turnRes.Err.Error())
		if turnRes.Err.Class == core.ErrorClassQuota {
			// The words that a coding tool uses, so that the task waits for the quota.
			diag = agentName + " exited with error: quota exhausted: " + diag
		}
		return orchestration.ExecutionStatus{
			State: "failed",
			Error: diag,
			Usage: orchestration.UsageMetrics{
				Unknown:      turnRes.Usage.InputTokens+turnRes.Usage.OutputTokens == 0,
				InputTokens:  int64(turnRes.Usage.InputTokens),
				OutputTokens: int64(turnRes.Usage.OutputTokens),
				DurationMS:   time.Since(started).Milliseconds(),
			},
		}, nil
	}
	summary := orchestration.RedactSensitive(strings.TrimSpace(turnRes.Text))
	if summary == "" && !req.StructuredReview {
		return orchestration.ExecutionStatus{
			State: "failed",
			Error: fmt.Sprintf("native agent %q produced empty output", agentName),
			Usage: orchestration.UsageMetrics{
				InputTokens:  int64(turnRes.Usage.InputTokens),
				OutputTokens: int64(turnRes.Usage.OutputTokens),
				DurationMS:   time.Since(started).Milliseconds(),
			},
		}, nil
	}
	return orchestration.ExecutionStatus{
		State:   "completed",
		Summary: summary,
		Outputs: map[string]any{
			"session_id": info.ID,
			"agent":      agentName,
			"summary":    summary,
		},
		Usage: orchestration.UsageMetrics{
			InputTokens:  int64(turnRes.Usage.InputTokens),
			OutputTokens: int64(turnRes.Usage.OutputTokens),
			DurationMS:   time.Since(started).Milliseconds(),
		},
	}, nil
}

// reconcileNativeOrchestrationAttempt inspects the durable session store after
// a daemon restart (when BuiltinCLIAdapter has empty in-memory maps) to recover
// a finished native agent turn result or report that the interrupted turn is
// gone (Round 3 Point 2).
func (rt *Runtime) reconcileNativeOrchestrationAttempt(ctx context.Context, dispatchKey, externalSessionID string) (orchestration.ExecutionStatus, bool, error) {
	if rt.store == nil {
		return orchestration.ExecutionStatus{State: "gone"}, false, nil
	}
	var sess core.SessionInfo
	foundSess := false
	if strings.TrimSpace(externalSessionID) != "" {
		if info, err := rt.store.Info(ctx, externalSessionID); err == nil {
			sess = info
			foundSess = true
		}
	}
	if !foundSess && strings.TrimSpace(dispatchKey) != "" {
		if list, err := rt.store.List(ctx, core.SessionFilter{Channel: "orchestration"}); err == nil {
			suffix := "/" + dispatchKey
			for _, s := range list {
				if strings.HasSuffix(s.Address, suffix) {
					sess = s
					foundSess = true
					break
				}
			}
		}
	}
	if !foundSess {
		return orchestration.ExecutionStatus{State: "gone"}, false, nil
	}
	events, err := rt.store.ChainEvents(ctx, sess.ID)
	if err != nil {
		return orchestration.ExecutionStatus{State: "gone"}, false, nil
	}
	var turnEnd *core.TurnEnd
	var lastText string
	for _, ev := range events {
		switch ev.Kind {
		case core.KindAssistantMessage:
			var msg core.AssistantMessage
			if json.Unmarshal(ev.Payload, &msg) == nil {
				var parts []string
				for _, blk := range msg.Content {
					if blk.Kind == core.BlockText && strings.TrimSpace(blk.Text) != "" {
						parts = append(parts, blk.Text)
					}
				}
				if len(parts) > 0 {
					lastText = strings.Join(parts, "\n")
				}
			}
		case core.KindTurnEnd:
			var te core.TurnEnd
			if json.Unmarshal(ev.Payload, &te) == nil {
				turnEnd = &te
			}
		}
	}
	if turnEnd == nil {
		// Interrupted mid-turn (e.g. SIGTERM before turn/end): process is gone.
		return orchestration.ExecutionStatus{State: "gone"}, false, nil
	}
	if turnEnd.Error != nil && strings.TrimSpace(turnEnd.Error.Message) != "" {
		return orchestration.ExecutionStatus{
			State: "failed",
			Error: orchestration.RedactSensitive(turnEnd.Error.Message),
		}, true, nil
	}
	summary := orchestration.RedactSensitive(strings.TrimSpace(lastText))
	if summary == "" {
		return orchestration.ExecutionStatus{
			State: "failed",
			Error: fmt.Sprintf("native agent %q turn ended with empty output", sess.Agent),
		}, true, nil
	}
	return orchestration.ExecutionStatus{
		State:   "completed",
		Summary: summary,
		Outputs: map[string]any{
			"session_id": sess.ID,
			"agent":      sess.Agent,
			"summary":    summary,
		},
	}, true, nil
}

// DefaultAgentName returns the first configured agent name, preferring the
// default CLI route when present.
func (rt *Runtime) DefaultAgentName() string {
	for _, r := range rt.routes() {
		if r.Channel == "cli" && r.Agent != "" {
			return r.Agent
		}
	}
	names := rt.AgentNames()
	if len(names) > 0 {
		return names[0]
	}
	return ""
}

// AgentExists reports whether name is a configured Lana agent.
func (rt *Runtime) AgentExists(name string) bool {
	return slices.Contains(rt.AgentNames(), name)
}

type runtimeOrchestrationCatalog struct {
	rt *Runtime
}

func (c *runtimeOrchestrationCatalog) LocalDeviceID() string {
	if c.rt.orchestration != nil {
		return c.rt.orchestration.LocalDeviceID()
	}
	return "local"
}

func (c *runtimeOrchestrationCatalog) NativeAgents(_ context.Context, scope orchestration.Scope) []orchestration.NativeAgentInfo {
	names := c.rt.AgentNames()
	sort.Strings(names)

	// In project scope, filter to agents authorized for the project when defined (REQ-OR-28).
	var allowedSet map[string]bool
	if scope.Kind == orchestration.ScopeProject && c.rt.projects != nil {
		if p, err := c.rt.projects.Get(scope.ProjectID); err == nil {
			members := p.Agents()
			if len(members) > 0 {
				allowedSet = make(map[string]bool, len(members))
				for _, m := range members {
					allowedSet[m] = true
				}
			}
		}
	}

	c.rt.cfgMu.RLock()
	agentsCfg := c.rt.result.Config.Agents
	c.rt.cfgMu.RUnlock()

	out := make([]orchestration.NativeAgentInfo, 0, len(names))
	for _, name := range names {
		if allowedSet != nil && !allowedSet[name] {
			continue
		}
		modelAddr := c.rt.AgentModel(name)
		prov, mod := splitProviderModel(modelAddr)
		display := name
		var skills, toolsList []string
		if cfg, ok := agentsCfg[name]; ok {
			if cfg.DisplayName != "" {
				display = cfg.DisplayName
			}
			skills = slices.Clone(cfg.Skills)
			toolsList = slices.Clone(cfg.Tools)
		}
		target := core.LLMTarget{Provider: prov, Model: mod}
		unavailable := ""
		if c.rt.router != nil && scope.Kind == orchestration.ScopeProject && len(llmcall.WithoutPaidSwitch(c.rt.router, []core.LLMTarget{target})) == 0 {
			unavailable = display + " cannot start: " + llmcall.ErrOnlyPaid.Error()
		}
		out = append(out, orchestration.NativeAgentInfo{
			Unavailable: unavailable,
			Name:        name,
			DisplayName: display,
			ProviderID:  prov,
			ModelID:     mod,
			Paid:        c.rt.router != nil && llmcall.OnlyPaid(c.rt.router, target),
			Skills:      skills,
			Tools:       toolsList,
		})
	}
	return out
}

func (c *runtimeOrchestrationCatalog) ModelsForExecutor(ctx context.Context, executor, providerID string) []orchestration.ChoiceModelInfo {
	if c.rt.router == nil {
		return nil
	}
	switch executor {
	case "claude-code":
		list, _ := c.rt.router.Models(ctx, core.ClaudeCodeProvider, false)
		return c.models(core.ClaudeCodeProvider, list)
	case "antigravity":
		list, _ := c.rt.router.Models(ctx, core.AntigravityProvider, false)
		return c.models(core.AntigravityProvider, list)
	case "codex":
		list, _ := c.rt.router.Models(ctx, core.CodexProvider, false)
		return c.models(core.CodexProvider, list)
	case "lana":
		if providerID != "" {
			list, _ := c.rt.router.Models(ctx, providerID, false)
			return c.models(providerID, list)
		}
		c.rt.cfgMu.RLock()
		provs := make([]string, 0, len(c.rt.result.Config.Providers))
		for p := range c.rt.result.Config.Providers {
			provs = append(provs, p)
		}
		c.rt.cfgMu.RUnlock()
		sort.Strings(provs)
		var all []orchestration.ChoiceModelInfo
		for _, p := range provs {
			list, _ := c.rt.router.Models(ctx, p, false)
			all = append(all, c.models(p, list)...)
		}
		return all
	}
	return nil
}

func (c *runtimeOrchestrationCatalog) AccountsForExecutor(ctx context.Context, executor string) []orchestration.CatalogAccount {
	if c.rt.router == nil {
		return nil
	}
	var kind string
	switch executor {
	case "claude-code":
		kind = core.ClaudeCodeKind
	case "antigravity":
		kind = core.AntigravityKind
	case "codex":
		kind = core.CodexKind
	default:
		return nil
	}

	pool := c.rt.router.PoolAccounts(kind)
	inPoolSet := map[string]bool{}
	for _, p := range pool {
		inPoolSet[p] = true
	}

	c.rt.cfgMu.RLock()
	provs := c.rt.result.Config.Providers
	c.rt.cfgMu.RUnlock()

	resting := c.accountsWithoutQuota(ctx)
	seen := map[string]bool{}
	var accounts []orchestration.CatalogAccount
	add := func(name string, pc core.ProviderConfig) {
		if seen[name] {
			return
		}
		seen[name] = true
		prio, _ := c.rt.router.AccountPriority(name)
		accounts = append(accounts, orchestration.CatalogAccount{
			Executor:   executor,
			Ref:        name,
			Label:      name,
			DeviceID:   c.LocalDeviceID(),
			InPool:     inPoolSet[name] || pc.InPool(),
			Priority:   prio,
			Disabled:   pc.Disabled,
			SignedIn:   !pc.Disabled,
			Compatible: true,

			Paid:         llmcall.PaidProvider(c.rt.router, name),
			CoolingUntil: resting[name],
		})
	}
	// Built-in account first, with the owner's settings for it when there are any.
	builtin := provs[kind]
	builtin.Kind = kind
	add(kind, builtin)
	names := make([]string, 0, len(provs))
	for n := range provs {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		pc := provs[n]
		if pc.Kind == kind {
			add(n, pc)
		}
	}
	return accounts
}

// accountsWithoutQuota gives the accounts that rest and until when. It reads
// what Lana already knows and asks no provider.
func (c *runtimeOrchestrationCatalog) accountsWithoutQuota(ctx context.Context) map[string]time.Time {
	out := c.rt.accountCooldowns()
	now := time.Now()
	for _, snap := range c.rt.router.Limits(ctx, false) {
		for _, w := range snap.Windows {
			// A window with a label counts one model only.
			full := w.Status == "rejected" || w.Utilization != nil && *w.Utilization >= 1
			if full && w.Label == "" && w.ResetsAt != nil && w.ResetsAt.After(now) && w.ResetsAt.After(out[snap.Provider]) {
				out[snap.Provider] = *w.ResetsAt
			}
		}
	}
	return out
}

func (c *runtimeOrchestrationCatalog) OnlineDevices(_ context.Context) []string {
	return []string{c.LocalDeviceID()}
}

func (c *runtimeOrchestrationCatalog) models(provider string, in []router.ModelInfo) []orchestration.ChoiceModelInfo {
	paid := llmcall.OnlyPaid(c.rt.router, core.LLMTarget{Provider: provider})
	out := make([]orchestration.ChoiceModelInfo, 0, len(in))
	for _, m := range in {
		out = append(out, orchestration.ChoiceModelInfo{
			ID:         m.ID,
			ProviderID: provider,
			Address:    m.Address,
			Name:       m.Name,
			Available:  true,

			Efforts:       m.Efforts,
			DefaultEffort: m.DefaultEffort,

			Paid: paid,
		})
	}
	return out
}

func splitProviderModel(addr string) (string, string) {
	if i := strings.IndexByte(addr, '/'); i > 0 && i < len(addr)-1 {
		return addr[:i], addr[i+1:]
	}
	if i := strings.IndexByte(addr, ':'); i > 0 && i < len(addr)-1 {
		return addr[:i], addr[i+1:]
	}
	return "", addr
}

type runtimeProjectResolver struct {
	rt *Runtime
}

func (r *runtimeProjectResolver) GetProject(_ context.Context, projectID string) (orchestration.ProjectInfo, error) {
	if r.rt.projects == nil {
		return orchestration.ProjectInfo{}, orchestration.ErrNotFound
	}
	p, err := r.rt.projects.Get(projectID)
	if err != nil {
		if errors.Is(err, projects.ErrNotFound) {
			return orchestration.ProjectInfo{}, orchestration.ErrNotFound
		}
		return orchestration.ProjectInfo{}, err
	}
	return orchestration.ProjectInfo{
		ID:      p.ID,
		Name:    p.Name,
		Folder:  p.Folder,
		Lead:    p.Lead,
		Members: slices.Clone(p.Members),
	}, nil
}

type runtimeWorkflowBridge struct {
	rt *Runtime
}

func (b *runtimeWorkflowBridge) StartWorkflow(ctx context.Context, workflowID, trigger string, input json.RawMessage) (string, error) {
	if b.rt.workflows == nil {
		return "", errors.New("workflows service is not available")
	}
	run, err := b.rt.workflows.StartRun(ctx, workflowID, trigger, input)
	if err != nil {
		return "", err
	}
	return run.ID, nil
}

type runtimeKnowledgeSink struct {
	rt *Runtime
}

// client opens the shared memory of one project. It is bound to the folder of
// the project, so no other project can read or change these notes.
func (k *runtimeKnowledgeSink) client(projectID string) (sharedmemory.Client, string, error) {
	if k.rt.home == "" || k.rt.projects == nil {
		return sharedmemory.Client{}, "", sharedmemory.ErrUnbound
	}
	p, err := k.rt.projects.Get(projectID)
	if err != nil || p.Folder == "" {
		return sharedmemory.Client{}, "", sharedmemory.ErrUnbound
	}
	c := sharedmemory.Client{Home: k.rt.home, Workspace: p.Folder, Reader: sharedmemory.Owner}
	bound, err := c.Resolve()
	return c, bound.ID, err
}

func (k *runtimeKnowledgeSink) KnowledgeNotes(ctx context.Context, projectID string) ([]orchestration.KnowledgeNote, error) {
	c, id, err := k.client(projectID)
	if errors.Is(err, sharedmemory.ErrUnbound) {
		return nil, nil // The project has no shared memory.
	}
	if err != nil {
		return nil, err
	}
	list, err := sharedmemory.OwnerNotes(ctx, c.Home, id, "")
	if err != nil {
		return nil, err
	}
	out := make([]orchestration.KnowledgeNote, 0, len(list))
	for _, n := range list {
		if n.Active {
			out = append(out, orchestration.KnowledgeNote{ID: n.ID, Description: n.Description, Revision: n.Revision, Active: true})
		}
	}
	return out, nil
}

func (k *runtimeKnowledgeSink) KnowledgeNote(_ context.Context, projectID, id string) (orchestration.KnowledgeNote, error) {
	c, project, err := k.client(projectID)
	if err != nil {
		return orchestration.KnowledgeNote{}, err
	}
	n, archived, err := sharedmemory.ReadAnyNote(c.Home, project, id)
	if errors.Is(err, fs.ErrNotExist) {
		return orchestration.KnowledgeNote{}, orchestration.ErrNotFound
	}
	updated, _ := time.Parse(time.RFC3339, n.Updated) // It also reads fractions. An imported note may have none.
	return orchestration.KnowledgeNote{ID: n.ID, Description: n.Description, Body: n.Body, Revision: n.Revision, Active: n.Active && !archived, Updated: updated}, err
}

func (k *runtimeKnowledgeSink) SaveKnowledge(_ context.Context, projectID string, note orchestration.KnowledgeNote) error {
	c, _, err := k.client(projectID)
	if err != nil {
		return err
	}
	_, err = c.Write(sharedmemory.WriteInput{ID: note.ID, Revision: note.Revision, Description: note.Description, Body: &note.Body})
	return err
}
