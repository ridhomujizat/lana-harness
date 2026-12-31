package lana

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/agentcontrol"
	"github.com/ridhomujizat/lana-harness/internal/workbench"
	"github.com/ridhomujizat/lana-harness/tools"
	"github.com/ridhomujizat/lana-harness/tools/permission"
)

// agentControlCoreSwitch is the Workbench core port of the agent control
// service. The daemon installs the real client and hubs after the web server
// exists, so a library runtime without a Workbench core keeps working.
type agentControlCoreSwitch struct {
	mu   sync.RWMutex
	core agentcontrol.Core
}

func (c *agentControlCoreSwitch) swap(core agentcontrol.Core) {
	c.mu.Lock()
	c.core = core
	c.mu.Unlock()
}

func (c *agentControlCoreSwitch) current() agentcontrol.Core {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.core
}

func (c *agentControlCoreSwitch) Create(ctx context.Context, opts workbench.CreateOptions) (workbench.Session, error) {
	if core := c.current(); core != nil {
		return core.Create(ctx, opts)
	}
	return workbench.Session{}, agentcontrol.ErrCoreUnavailable
}

func (c *agentControlCoreSwitch) Get(ctx context.Context, id string) (workbench.Session, error) {
	if core := c.current(); core != nil {
		return core.Get(ctx, id)
	}
	return workbench.Session{}, agentcontrol.ErrCoreUnavailable
}

func (c *agentControlCoreSwitch) List(ctx context.Context) ([]workbench.Session, error) {
	if core := c.current(); core != nil {
		return core.List(ctx)
	}
	return nil, agentcontrol.ErrCoreUnavailable
}

func (c *agentControlCoreSwitch) Kill(ctx context.Context, id string) error {
	if core := c.current(); core != nil {
		return core.Kill(ctx, id)
	}
	return agentcontrol.ErrCoreUnavailable
}

func (c *agentControlCoreSwitch) Restart(ctx context.Context, id string) (workbench.Session, error) {
	if core := c.current(); core != nil {
		return core.Restart(ctx, id)
	}
	return workbench.Session{}, agentcontrol.ErrCoreUnavailable
}

func (c *agentControlCoreSwitch) Screen(ctx context.Context, sessionID string) (agentcontrol.PaneScreen, error) {
	if core := c.current(); core != nil {
		return core.Screen(ctx, sessionID)
	}
	return agentcontrol.PaneScreen{}, agentcontrol.ErrCoreUnavailable
}

func (c *agentControlCoreSwitch) Say(ctx context.Context, sessionID, text string) error {
	if core := c.current(); core != nil {
		return core.Say(ctx, sessionID, text)
	}
	return agentcontrol.ErrCoreUnavailable
}

func (c *agentControlCoreSwitch) Submit(ctx context.Context, sessionID string) error {
	if core := c.current(); core != nil {
		return core.Submit(ctx, sessionID)
	}
	return agentcontrol.ErrCoreUnavailable
}

func (c *agentControlCoreSwitch) WriteAnswer(ctx context.Context, sessionID, agent string, seqs [][]byte) error {
	if core := c.current(); core != nil {
		return core.WriteAnswer(ctx, sessionID, agent, seqs)
	}
	return agentcontrol.ErrCoreUnavailable
}

// Subscribe passes through to the installed core when it can stream events.
func (c *agentControlCoreSwitch) Subscribe(ctx context.Context) (<-chan workbench.Event, error) {
	core := c.current()
	if core == nil {
		return nil, agentcontrol.ErrCoreUnavailable
	}
	sub, ok := core.(interface {
		Subscribe(context.Context) (<-chan workbench.Event, error)
	})
	if !ok {
		return nil, errors.New("agentcontrol: core has no event stream")
	}
	return sub.Subscribe(ctx)
}

// agentControlConfig reads the live config of the runtime so Workbench settings
// apply to the next action (REQ-WBA-004).
type agentControlConfig struct{ rt *Runtime }

func (c *agentControlConfig) Agent(name string) (core.AgentConfig, bool) {
	c.rt.cfgMu.RLock()
	defer c.rt.cfgMu.RUnlock()
	ac, ok := c.rt.result.Config.Agents[name]
	return ac, ok
}

func (c *agentControlConfig) Provider(name string) (core.ProviderConfig, bool) {
	c.rt.cfgMu.RLock()
	defer c.rt.cfgMu.RUnlock()
	p, ok := c.rt.result.Config.Providers[name]
	return p, ok
}

// agentControlOwnerMessages reads the owner's messages of a chat for quote
// checks. Runtime notes and job notices are never owner words.
func (rt *Runtime) agentControlOwnerMessages(ctx context.Context, chatID string) ([]agentcontrol.OwnerMessage, error) {
	if rt.store == nil || chatID == "" {
		return nil, nil
	}
	events, err := rt.store.ChainEvents(ctx, chatID)
	if err != nil {
		return nil, err
	}
	var out []agentcontrol.OwnerMessage
	for _, event := range events {
		if event.Kind != core.KindUserMessage {
			continue
		}
		var msg core.UserMessage
		if json.Unmarshal(event.Payload, &msg) != nil || msg.Runtime || msg.Job != nil || msg.Locked || msg.Continue {
			continue
		}
		at := time.UnixMilli(event.CreatedAt)
		for _, block := range msg.DisplayContent() {
			if block.Kind == core.BlockText && strings.TrimSpace(block.Text) != "" {
				out = append(out, agentcontrol.OwnerMessage{Text: block.Text, At: at})
			}
		}
	}
	return out, nil
}

// runtimeNoticeSender sends a saved coding agent notice through the registry
// job notice path (spec 73).
type runtimeNoticeSender struct{ rt *Runtime }

func (s runtimeNoticeSender) SendJobNotice(sessionID string, notice core.JobNotice, text string) error {
	if s.rt == nil || s.rt.registry == nil {
		return errors.New("notice sender: registry is not available")
	}
	return s.rt.registry.SendJobNotice(sessionID, notice, text)
}

// runtimeNoticeHeard reads the chat log for a coding_agent job notice
// carrying the notice ids, like heardTaskNotices.
type runtimeNoticeHeard struct{ rt *Runtime }

func (h runtimeNoticeHeard) HeardNotices(ctx context.Context, chatID string, ids []string) ([]string, bool, error) {
	if h.rt == nil || h.rt.store == nil {
		return nil, false, nil
	}
	if _, err := h.rt.store.Info(ctx, chatID); err != nil {
		return nil, false, nil
	}
	events, err := h.rt.store.ChainEvents(ctx, chatID)
	if err != nil {
		return nil, true, err
	}
	found := map[string]bool{}
	for _, event := range events {
		if event.Kind != core.KindUserMessage {
			continue
		}
		var msg core.UserMessage
		if json.Unmarshal(event.Payload, &msg) != nil || msg.Job == nil {
			continue
		}
		if msg.Job.Kind != agentcontrol.NoticeKindCodingAgent {
			continue
		}
		for _, id := range msg.Job.Notices {
			found[id] = true
		}
	}
	var heard []string
	for _, id := range ids {
		if found[id] {
			heard = append(heard, id)
		}
	}
	return heard, true, nil
}

// initAgentControl builds the coding agent service, its notice layer and the
// workbench_agent tool. A runtime with no home folder has no coding agent
// store and gets no service.
func (rt *Runtime) initAgentControl() {
	if rt.home == "" {
		return
	}
	coreSwitch := &agentControlCoreSwitch{}
	svc, err := agentcontrol.NewService(agentcontrol.Options{
		Home: rt.home, Core: coreSwitch, Config: &agentControlConfig{rt: rt},
		OwnerMessages: agentcontrol.OwnerMessagesFunc(rt.agentControlOwnerMessages),
		Hardline:      agentcontrol.HardlineFunc(permission.MatchHardline),
		Log:           slog.Default(),
	})
	if err != nil {
		slog.Warn("agentcontrol: service unavailable", "error", err)
		return
	}
	rt.agentControl = svc
	rt.agentControlCore = coreSwitch
	rt.agentNotices = agentcontrol.NewNotices(svc, agentcontrol.NoticesOptions{
		Sender: runtimeNoticeSender{rt: rt},
		Heard:  runtimeNoticeHeard{rt: rt},
		Log:    slog.Default(),
	})
	if reg := rt.ToolRegistry(); reg != nil {
		if err := reg.Register(tools.NewWorkbenchAgent(svc, rt.workbenchAgentChatAllowed)); err != nil {
			slog.Warn("agentcontrol: register workbench_agent", "error", err)
		}
	}
}

// AgentControl returns the coding agent service, or nil when the runtime has
// no home folder.
func (rt *Runtime) AgentControl() *agentcontrol.Service {
	if rt == nil {
		return nil
	}
	return rt.agentControl
}

// SetAgentControlCore installs the Workbench core port the coding agent
// service uses. The daemon calls it with the same core and chat hubs the web
// handlers use.
func (rt *Runtime) SetAgentControlCore(core agentcontrol.Core) {
	if rt == nil || rt.agentControlCore == nil {
		return
	}
	rt.agentControlCore.swap(core)
}

// StartAgentControl compares the stored coding agents with the Workbench core
// at daemon start and runs the notice watcher. It is a no-op after the first
// call.
func (rt *Runtime) StartAgentControl(ctx context.Context) {
	if rt == nil || rt.agentControl == nil || rt.agentNotices == nil {
		return
	}
	if ctx == nil {
		ctx = rt.ctx
	}
	rt.agentControlOnce.Do(func() {
		if _, err := rt.agentControl.Reconcile(ctx); err != nil {
			slog.Warn("agentcontrol: startup reconcile failed", "error", err)
		}
		runCtx, cancel := context.WithCancel(ctx)
		rt.agentControlCancel = cancel
		go rt.agentNotices.Run(runCtx)
	})
}

// workbenchAgentChatAllowed is the tool gate: only a root chat with the owner
// may use workbench_agent (subagents, task workers and scheduled runs never do).
func (rt *Runtime) workbenchAgentChatAllowed(ctx context.Context, tc core.ToolCtx) bool {
	if tc.Depth > 0 || rt.store == nil || tc.SessionID == "" {
		return false
	}
	info, err := rt.store.Info(ctx, tc.SessionID)
	if err != nil {
		return false
	}
	if info.ParentSessionID != "" {
		return false
	}
	switch info.Channel {
	case "web", "cli", "telegram", "library":
		return true
	}
	return false
}
